package bothist

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/gitx"
	"herdr-tools/ws/internal/patch"
)

type Change struct {
	Path   string `json:"path"`
	Status string `json:"status"` // A, M, D or T
	patch.Patch
	textEdit bool
}

// Diff compares id with its parent, or the empty tree for the first record.
func Diff(ctx context.Context, p Paths, id string) ([]Change, error) {
	r := repo{Paths: p}
	return r.diff(ctx, []string{"diff-tree", "--root", "-r", "--no-commit-id"}, []string{id}, nil)
}

func (r repo) diff(ctx context.Context, cmd, revs, paths []string) ([]Change, error) {
	cmd = append(cmd, "--no-renames")
	revs = append(append([]string{"--end-of-options"}, revs...), "--")
	names, err := r.git(ctx, "", slices.Concat(cmd, []string{"--name-status", "-z"}, revs, paths)...)
	if err != nil || names == "" {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(names, "\x00"), "\x00")
	var changes []Change
	for i := 0; i < len(fields); i += 2 {
		c := Change{Status: fields[i], Path: fields[i+1]}
		args := slices.Concat([]string{"--literal-pathspecs"}, cmd, []string{"-p"})
		raw, err := r.git(ctx, "", append(append(args, revs...), c.Path)...)
		if err != nil {
			return nil, err
		}
		c.Patch = hunks(raw)
		c.textEdit = c.Status == "M" && len(c.Lines) > 0 && !strings.Contains(raw, "\nold mode ")
		changes = append(changes, c)
	}
	return changes, nil
}

func hunks(raw string) patch.Patch {
	if _, body, ok := strings.Cut(raw, "\n@@ "); ok {
		return patch.Patch{Lines: strings.Split("@@ "+strings.TrimSuffix(body, "\n"), "\n")}
	}
	return patch.Patch{Lines: []string{}, Binary: strings.Contains(raw, "\nBinary files ")}
}

type ConflictError struct {
	Paths []string
}

func (e *ConflictError) Error() string {
	return "conflicting changes in " + strings.Join(e.Paths, ", ")
}

// Undo records the inverse of id as a new change.
func Undo(ctx context.Context, p Paths, id string) (string, error) {
	return apply(ctx, p, id, "", Source{Author: "undo", Undo: id})
}

// Apply transfers memory changes from the reviewed copy relative to base.
func Apply(ctx context.Context, p Paths, base, draft string, source Source) (string, error) {
	return apply(ctx, p, base, draft, source)
}

func apply(ctx context.Context, p Paths, base, draft string, source Source) (id string, err error) {
	lock, err := p.Lock(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	r := repo{Paths: p}
	tmp, err := os.MkdirTemp(p.State, "apply-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	proposal := repo{Paths: p, index: filepath.Join(tmp, "index")}
	var paths []string
	var undoNight bool
	if draft == "" {
		log, err := List(ctx, p, 0)
		if err != nil {
			return "", err
		}
		i := slices.IndexFunc(log, func(e Entry) bool { return e.ID == base })
		if i == -1 {
			return "", fmt.Errorf("record %q: %w", base, os.ErrNotExist)
		}
		if !log[i].CanUndo {
			return "", fmt.Errorf("cannot undo %s", base)
		}
		undoNight = log[i].Author == "tidy-up"
		if _, err := proposal.git(ctx, "", "read-tree", base+"^"); err != nil {
			return "", err
		}
	} else {
		entries, err := os.ReadDir(draft)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.IsDir() && strings.EqualFold(e.Name(), "memory") }) {
			return "", &ConflictError{Paths: []string{"memory"}}
		}
		proposal.Home, paths = draft, []string{":(icase)MEMORY.md", ":(icase)memory/"}
		if err := proposal.stage(ctx, paths); err != nil {
			return "", err
		}
	}
	changes, err := proposal.diff(ctx, []string{"diff", "--cached", "-U0"}, []string{base}, paths)
	if err != nil {
		return "", err
	}
	if _, err := r.record(ctx, Source{Author: "owner"}); err != nil || len(changes) == 0 {
		return "", err
	}
	if _, err := r.git(ctx, "", "checkout-index", "--all", "--prefix="+tmp+"/"); err != nil {
		return "", err
	}
	owner, err := r.diff(ctx, []string{"diff", "--cached", "-U0"}, []string{base}, paths)
	if err != nil {
		return "", err
	}
	work := repo{Paths: Paths{Home: tmp, State: p.State}}
	var conflicts []string
	for _, c := range changes {
		if name := obstruction(p.Home, c.Path); name != "" {
			return "", &ConflictError{Paths: []string{name}}
		}
		if i := slices.IndexFunc(owner, func(o Change) bool { return o.Path == c.Path }); i >= 0 {
			ok, err := work.mergeFile(ctx, proposal, base, c, owner[i])
			if err != nil {
				return "", err
			}
			if !ok {
				conflicts = append(conflicts, c.Path)
			}
		} else if c.Status == "D" {
			if err := os.Remove(filepath.Join(tmp, c.Path)); err != nil {
				return "", err
			}
		} else if _, err := proposal.git(ctx, "", "checkout-index", "--force", "--prefix="+tmp+"/", "--", c.Path); err != nil {
			return "", err
		}
	}
	if len(conflicts) != 0 {
		return "", &ConflictError{Paths: conflicts}
	}
	if undoNight {
		changes, err = archiveUndo(p.Home, tmp, changes)
		if err != nil {
			return "", err
		}
	}
	paths = make([]string, len(changes))
	for i, c := range changes {
		paths[i] = c.Path
	}
	if err := r.verify(ctx, tmp, base, paths); err != nil {
		return "", err
	}
	head, err := r.git(ctx, "", "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	tx := transfer{Home: p.Home, Head: head, Tmp: tmp}
	for i, c := range changes {
		dest := filepath.Join(p.Home, c.Path)
		before, beforeErr := fingerprint(dest)
		after, afterErr := fingerprint(filepath.Join(tmp, c.Path))
		if err := errors.Join(beforeErr, afterErr); err != nil {
			return "", err
		}
		saved := c.Path
		if before == "" {
			for dir := filepath.Dir(dest); dir != p.Home; dir = filepath.Dir(dir) {
				if _, e := os.Stat(dir); !errors.Is(e, os.ErrNotExist) {
					break
				}
				tx.Dirs = append(tx.Dirs, dir)
			}
		} else if after != "" {
			saved = fmt.Sprintf("old-%d", i)
			if err := os.Link(dest, filepath.Join(tmp, saved)); err != nil {
				return "", err
			}
		}
		tx.Files = append(tx.Files, transferFile{c.Path, saved, before, after})
	}
	data, _ := json.Marshal(tx)
	if err := os.WriteFile(filepath.Join(tmp, "transfer"), data, 0600); err != nil {
		return "", err
	}
	pending := filepath.Join(p.State, "pending")
	if err := os.Rename(tmp, pending); err != nil {
		return "", err
	}
	defer func() {
		if err == nil {
			os.Rename(pending, tmp)
			return
		}
		committed, e := p.Recover(context.WithoutCancel(ctx))
		if committed != "" {
			id, err = committed, nil
		}
		err = errors.Join(err, e)
	}()
	for _, c := range changes {
		from, dest := filepath.Join(pending, c.Path), filepath.Join(p.Home, c.Path)
		if c.Status == "D" {
			from, dest = dest, from
		}
		if err = os.MkdirAll(filepath.Dir(dest), 0o700); err == nil {
			err = rename(from, dest)
		}
		if err != nil {
			return "", err
		}
	}
	if err := r.update(ctx, strings.Join(paths, "\x00")+"\x00"); err != nil {
		return "", err
	}
	return r.commit(ctx, source)
}

type transfer struct {
	Home, Head, Tmp string
	Files           []transferFile
	Dirs            []string
}

type transferFile struct{ Path, Saved, Before, After string }

// Return the directory at a file path or the file blocking a parent directory.
func obstruction(root, path string) string {
	for name := path; name != "."; name = filepath.Dir(name) {
		if info, err := os.Lstat(filepath.Join(root, name)); err == nil {
			if info.IsDir() == (name == path) {
				return name
			}
			break
		}
	}
	return ""
}

func fingerprint(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		target, err := os.Readlink(path)
		return "link:" + target, err
	}
	data, err := os.ReadFile(path)
	return fmt.Sprintf("%o:%x", info.Mode(), sha256.Sum256(data)), err
}

// Recover must hold write.lock. Only this transfer could have advanced HEAD.
func (p Paths) Recover(ctx context.Context) (string, error) {
	// Only the holder of write.lock can create locks in this private repository.
	gitDir := filepath.Join(p.State, "files.git")
	err := filepath.WalkDir(gitDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if filepath.Dir(path) == gitDir && d.Name() != "refs" && d.Name() != "logs" {
				return filepath.SkipDir
			}
		} else if strings.HasSuffix(d.Name(), ".lock") {
			return os.Remove(path)
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	dir := filepath.Join(p.State, "pending")
	data, err := os.ReadFile(filepath.Join(dir, "transfer"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	var tx transfer
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(data, &tx); err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Join(dir, "transfer"), err)
	}
	p.Home = tx.Home
	r := repo{Paths: p}
	head, err := r.git(ctx, "", "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	var conflicts []string
	if head == tx.Head {
		head = ""
		for _, f := range tx.Files {
			if name := obstruction(p.Home, f.Path); name != "" {
				conflicts = append(conflicts, name)
				continue
			}
			dest, saved := filepath.Join(p.Home, f.Path), filepath.Join(dir, f.Saved)
			current, readErr := fingerprint(dest)
			staged, stageErr := fingerprint(filepath.Join(dir, f.Path))
			original, saveErr := fingerprint(saved)
			if err := errors.Join(readErr, stageErr, saveErr); err != nil {
				return "", err
			}
			// A deletion moves into pending. A replacement moves out of it.
			moved := (f.Before == "" || original != "") && (f.After == "" || staged == "")
			if moved && current == f.After {
				if f.Before == "" {
					saved, dest = dest, saved
				}
				err = errors.Join(err, os.Rename(saved, dest))
			} else if moved || current != f.Before {
				conflicts = append(conflicts, f.Path)
			}
		}
		for _, path := range tx.Dirs {
			syscall.Rmdir(path)
		}
		_, resetErr := r.git(ctx, "", "read-tree", "HEAD")
		if err := errors.Join(err, resetErr); err != nil {
			return "", err
		}
	}
	if err := os.Rename(dir, tx.Tmp); err != nil {
		return "", err
	}
	os.RemoveAll(tx.Tmp)
	if len(conflicts) > 0 {
		return "", &ConflictError{Paths: conflicts}
	}
	return strings.TrimSpace(head), nil
}

// In the reverse patch, deletions are the night's rejected lines.
func archiveUndo(home, tmp string, changes []Change) ([]Change, error) {
	const archive = "memory/archive.md"
	restored := map[string]bool{}
	var rejected []string
	for _, c := range changes {
		for _, line := range c.Lines {
			switch line[0] {
			case '+':
				restored[line[1:]] = true
			case '-':
				rejected = append(rejected, line[1:])
			}
		}
	}
	var text strings.Builder
	date := time.Now().Format(time.DateOnly)
	for _, line := range rejected {
		if !restored[line] && strings.TrimSpace(line) != "" {
			fmt.Fprintf(&text, "\n- %s undone by owner: %s\n", date, line)
		}
	}
	if text.Len() == 0 {
		return changes, nil
	}
	if name := obstruction(home, archive); name != "" {
		return nil, &ConflictError{Paths: []string{name}}
	}
	path := filepath.Join(tmp, archive)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(changes, func(c Change) bool { return c.Path == archive })
	if i < 0 {
		changes = append(changes, Change{Path: archive, Status: "M"})
	} else if changes[i].Status == "D" {
		changes[i].Status = "M"
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(text.String())
	return changes, errors.Join(err, f.Close())
}

var rename = os.Rename

func (r repo) mergeFile(ctx context.Context, proposal repo, base string, change, owner Change) (bool, error) {
	if !change.textEdit || !owner.textEdit {
		return false, nil
	}
	info, err := os.Lstat(filepath.Join(r.Home, change.Path))
	if err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	original, err := r.git(ctx, "", "cat-file", "blob", base+":"+change.Path)
	if err != nil {
		return false, err
	}
	if ext := strings.ToLower(filepath.Ext(change.Path)); ext == ".md" || ext == ".markdown" {
		rows := strings.Split(original, "\n")
		if editsStructure(rows, change.Lines) || editsStructure(rows, owner.Lines) {
			return false, nil
		}
	}
	if err := os.WriteFile(filepath.Join(r.Home, "base"), []byte(original), 0600); err != nil {
		return false, err
	}
	if _, err := proposal.git(ctx, "", "checkout-index", "--prefix="+r.Home+"/next/", "--", change.Path); err != nil {
		return false, err
	}
	if _, err := r.git(ctx, "", "merge-file", change.Path, "base", "next/"+change.Path); err != nil {
		if ge, ok := err.(*gitx.Error); ok && ge.ExitCode > 0 && ge.ExitCode <= 127 {
			return false, nil
		}
		return false, err
	}
	raw, err := r.git(ctx, "", "--literal-pathspecs", "diff", "-U0", "--", change.Path)
	return raw != "", err
}

var markdownBlock = regexp.MustCompile("^ {0,3}(#{1,6}([ \t\r]|$)|```|~~~)")
var underline = regexp.MustCompile("^ {0,3}(=+|-+)[ \t\r]*$")

func editsStructure(rows, lines []string) bool {
	for _, line := range lines {
		if line[0] == '@' {
			// A zero-context hunk can touch any line of an underlined heading.
			start, count := 0, 1
			fmt.Sscanf(line, "@@ -%d,%d", &start, &count)
			for _, row := range rows[start+max(0, count-1):] {
				if strings.TrimSpace(row) == "" {
					break
				}
				if underline.MatchString(row) {
					return true
				}
			}
		} else if markdownBlock.MatchString(line[1:]) || underline.MatchString(line[1:]) {
			return true
		}
	}
	return false
}

func (r repo) verify(ctx context.Context, tmp, base string, paths []string) error {
	// An empty index with --with-tree lists the base, including files since deleted.
	r.index = filepath.Join(tmp, "verify")
	tree, err := r.git(ctx, "", "ls-files", "-z", "--with-tree="+base)
	if err != nil {
		return err
	}
	targets := map[string]string{}
	for _, file := range paths {
		for path := file; path != "."; path = filepath.Dir(path) {
			targets[strings.ToLower(path)] = path
		}
	}
	names := append(strings.Split(tree, "\x00"), paths...)
	err = fs.WalkDir(os.DirFS(r.Home), ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && path != "." && d.IsDir() && targets[strings.ToLower(path)] == "" {
			return fs.SkipDir
		}
		names = append(names, path)
		return err
	})
	if err != nil {
		return err
	}
	for _, file := range names {
		for path := file; path != "."; path = filepath.Dir(path) {
			if other := targets[strings.ToLower(path)]; other != "" && other != path {
				return &ConflictError{Paths: []string{other, path}}
			}
		}
	}
	// A fresh index compares content with the snapshot, without cached file stats.
	if _, err := r.git(ctx, "", "read-tree", "HEAD"); err != nil {
		return err
	}
	if err := r.update(ctx, strings.Join(paths, "\x00")+"\x00"); err != nil {
		return err
	}
	diff, err := r.git(ctx, "", "diff", "--cached", "--name-only", "--no-renames", "-z")
	if err != nil {
		return err
	}
	if diff != "" {
		return &ConflictError{Paths: strings.Split(strings.TrimSuffix(diff, "\x00"), "\x00")}
	}
	return nil
}
