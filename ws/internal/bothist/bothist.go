// Package bothist keeps a bot's file history outside its home.
package bothist

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/gitx"
)

// Paths are the absolute paths of the bot home and its existing state directory.
type Paths struct {
	Home, State string
}

// Source identifies the author and the available links back to the change.
type Source struct {
	Author  string `json:"author"`
	Run     string `json:"run,omitempty"`
	Number  int    `json:"number,omitempty"`
	Session string `json:"session,omitempty"`
	Undo    string `json:"undo,omitempty"`
}

type Entry struct {
	Source
	ID       string   `json:"id"`
	Time     int64    `json:"time"` // Unix seconds
	Paths    []string `json:"paths"`
	CanUndo  bool     `json:"canUndo"`
	UndoneAt int64    `json:"undoneAt,omitempty"`
}

type repo struct {
	Paths
	index string // temporary index for the reviewed copy or the final check
}

func (r repo) git(ctx context.Context, input string, args ...string) (string, error) {
	// The umask belongs to Git alone, even when other goroutines write files.
	prefix := []string{"-c", `umask 077; exec git "$@"`, "git",
		"--git-dir=" + filepath.Join(r.State, "files.git"), "--work-tree=" + r.Home}
	cmd := exec.CommandContext(ctx, "/bin/sh", append(prefix, args...)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.Dir = r.Home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1"}
	// Keep the spelling from disk, including decomposed names on macOS.
	cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.precomposeUnicode", "GIT_CONFIG_VALUE_0=false")
	if r.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+r.index)
	}
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	out, err := cmd.Output()
	if e, ok := err.(*exec.ExitError); ok {
		return "", &gitx.Error{Dir: r.Home, Args: args, ExitCode: e.ExitCode(), Stderr: string(e.Stderr), Err: e}
	}
	return string(out), err
}

// Lock serializes changes to bot.json and history. Close the file to unlock.
func (p Paths) Lock(ctx context.Context) (*os.File, error) {
	f, err := p.LockState(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := p.Recover(ctx); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// LockState takes write.lock without touching an interrupted transfer.
func (p Paths) LockState(ctx context.Context) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(p.State, "write.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = Flock(ctx, f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// Flock includes time spent waiting for another writer in the hook deadline.
func Flock(ctx context.Context, f *os.File) error {
	if _, timed := ctx.Deadline(); !timed {
		return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	}
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != syscall.EWOULDBLOCK {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

var tracked = []string{"MEMORY.md", "memory/", "SOUL.md", "skills/", ":(exclude)skills/herdr-*"}

func (r repo) stage(ctx context.Context, paths []string) error {
	// Include deletions and untracked files even when a path has never existed.
	names, err := r.git(ctx, "", append([]string{"ls-files", "-z", "--cached", "--others", "--"}, paths...)...)
	if err != nil {
		return err
	}
	return r.update(ctx, names)
}

func (r repo) update(ctx context.Context, names string) error {
	_, err := r.git(ctx, names, "update-index", "--add", "--remove", "-z", "--stdin")
	return err
}

// Record returns the new commit ID, or "" when nothing changed.
func Record(ctx context.Context, p Paths, source Source) (string, error) {
	lock, err := p.Lock(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	r := repo{Paths: p}
	if _, err := os.Stat(filepath.Join(p.State, "files.git")); errors.Is(err, fs.ErrNotExist) {
		if _, err := r.git(ctx, "", "init", "--quiet", "--template="); err != nil {
			return "", err
		}
	}
	return r.record(ctx, source)
}

func (r repo) record(ctx context.Context, source Source) (string, error) {
	if err := r.stage(ctx, tracked); err != nil {
		return "", err
	}
	changed, err := r.git(ctx, "", "diff", "--cached", "--name-only", "-z")
	if err != nil || changed == "" {
		return "", err
	}
	return r.commit(ctx, source)
}

func (r repo) commit(ctx context.Context, source Source) (string, error) {
	body, err := json.Marshal(source)
	if err != nil {
		return "", err
	}
	if _, err := r.git(ctx, "", "-c", "user.name="+source.Author, "-c", "user.email=bots@herdr.local",
		"commit", "--quiet", "-m", source.Author, "-m", string(body)); err != nil {
		return "", err
	}
	id, err := r.git(ctx, "", "rev-parse", "HEAD")
	return strings.TrimSpace(id), err
}

// List returns the newest entries first. A zero limit reads the whole history.
func List(ctx context.Context, p Paths, limit int) ([]Entry, error) {
	if _, err := os.Stat(filepath.Join(p.State, "pending")); err == nil {
		lock, err := p.Lock(ctx)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
	}
	entries := []Entry{}
	if _, err := os.Stat(filepath.Join(p.State, "files.git")); errors.Is(err, fs.ErrNotExist) {
		return entries, nil
	}
	args := []string{"log", "--all", "--no-renames", "--name-only", "-z", "--format=%x00%H %P %at%x00%b"}
	if limit > 0 {
		args = append(args, "--max-count="+strconv.Itoa(limit))
	}
	out, err := (repo{Paths: p}).git(ctx, "", args...)
	if err != nil || out == "" {
		return entries, err
	}
	undone := map[string]int64{}
	// Git separates paths with NUL. The extra NUL before each hash starts a record.
	for rec := range strings.SplitSeq(strings.Trim(out, "\x00"), "\x00\x00") {
		fields := strings.SplitN(rec, "\x00", 3)
		head := strings.Split(fields[0], " ")
		e := Entry{ID: head[0], UndoneAt: undone[head[0]]}
		if e.Time, err = strconv.ParseInt(head[2], 10, 64); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(fields[1]), &e.Source); err != nil {
			return nil, err
		}
		e.Paths = strings.Split(strings.TrimPrefix(fields[2], "\n"), "\x00")
		e.CanUndo = head[1] != "" && e.Undo == "" && e.UndoneAt == 0
		if e.Undo != "" {
			undone[e.Undo] = e.Time
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// MemoryAt returns empty text when the revision has no MEMORY.md.
func MemoryAt(ctx context.Context, p Paths, rev string) (string, error) {
	r := repo{Paths: p}
	name, err := r.git(ctx, "", "ls-tree", "--name-only", rev, "--", "MEMORY.md")
	if err != nil || name == "" {
		return "", err
	}
	return r.git(ctx, "", "cat-file", "blob", rev+":MEMORY.md")
}

// Checkout pins the revision under write.lock and populates the copy independently.
func Checkout(ctx context.Context, p Paths, dir string) (string, error) {
	lock, err := p.Lock(ctx)
	if err != nil {
		return "", err
	}
	r := repo{Paths: p}
	if _, err := r.record(ctx, Source{Author: "owner"}); err != nil {
		lock.Close()
		return "", err
	}
	base, err := r.git(ctx, "", "rev-parse", "HEAD")
	lock.Close()
	if err != nil {
		return "", err
	}
	base = strings.TrimSpace(base)
	r.index = dir + ".index"
	defer os.Remove(r.index)
	if _, err := r.git(ctx, "", "read-tree", base); err != nil {
		return "", err
	}
	_, err = r.git(ctx, "", "checkout-index", "--all", "--prefix="+dir+"/")
	return base, err
}

// DraftDiff includes new files without touching the home index.
func DraftDiff(ctx context.Context, p Paths, base, draft string) (string, error) {
	r := repo{Paths: Paths{Home: draft, State: p.State}, index: draft + ".index"}
	defer os.Remove(r.index)
	if err := r.stage(ctx, tracked); err != nil {
		return "", err
	}
	return r.git(ctx, "", "diff", "--cached", "--no-renames", base, "--")
}
