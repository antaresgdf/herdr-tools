package botrun

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"herdr-tools/ws/internal/bot"
)

func copyAttachment(src, dst string, reportKey io.Writer) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return bot.ArgumentError("expected a regular file: " + src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if reportKey == nil {
		_, err = io.Copy(out, in)
	} else {
		const limit = 50 << 20
		h := sha256.New()
		var n int64
		n, err = io.Copy(io.MultiWriter(out, h), io.LimitReader(in, limit+1))
		if n > limit {
			err = bot.ArgumentError("attachment exceeds 50 MiB: " + src)
		}
		fmt.Fprintf(reportKey, "\x00%s\x00%x", filepath.Base(src), h.Sum(nil))
	}
	return errors.Join(err, out.Close())
}

func copyAttachments(dir string, files []string, reportKey io.Writer) ([]string, error) {
	var names []string
	for i, path := range files {
		name := filepath.Base(path)
		if len(files) > 1 {
			sub := strconv.Itoa(i + 1)
			name = filepath.Join(sub, name)
			if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
				return nil, err
			}
		}
		if err := copyAttachment(path, filepath.Join(dir, name), reportKey); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}

func (r Run) inputDir(root string) string { return filepath.Join(root, "state/runs", r.ID, "input") }

// AttachmentPaths are the owner's files as the agent can open them.
func (r Run) AttachmentPaths(root string) []string {
	var paths []string
	for _, name := range r.Attachments {
		paths = append(paths, filepath.Join(r.inputDir(root), name))
	}
	return paths
}

// takeInput copies the owner's files before the run becomes visible.
func (r *Run) takeInput(root string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	dir := r.inputDir(root)
	// An interrupted send can leave a partial copy without a run.
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var err error
	if r.Attachments, err = copyAttachments(dir, files, io.Discard); err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}
	return nil
}

type NoRunError struct{}

func (NoRunError) Error() string {
	return "This command requires an active bot attempt."
}

// Attach publishes one complete reply under files/.
func (r Run) Attach(ctx context.Context, b bot.Bot, files []string) error {
	return r.locked(ctx, b, func(root string, current bot.Bot) error {
		if err := r.Address().Check(current); err != nil {
			return err
		}
		dir := filepath.Join(root, "state/runs", r.ID)
		ready := filepath.Join(dir, "files", r.fileSet())
		if err := os.MkdirAll(ready, 0o700); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(dir, "reply-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if _, err := copyAttachments(tmp, files, nil); err != nil {
			return err
		}
		sets, err := os.ReadDir(ready)
		if err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(ready, strconv.Itoa(len(sets)+1)))
	})
}

// Files returns paths relative to runs/<id>/files for the run result.
func Files(root, id string) ([]string, error) {
	return files(root, id, "")
}

func (r Run) fileSet() string {
	return "attempt-" + strconv.Itoa(r.Attempt)
}

// AttemptFiles takes a snapshot under the same write.lock as the final.
func (r Run) AttemptFiles(root string) ([]string, error) { return files(root, r.ID, r.fileSet()) }

func files(root, id, set string) ([]string, error) {
	var paths []string
	var read func(string) error
	read = func(sub string) error {
		entries, err := os.ReadDir(filepath.Join(root, "state/runs", id, "files", sub))
		if err != nil && (sub != set || !errors.Is(err, os.ErrNotExist)) {
			return err
		}
		for i, entry := range entries {
			if !entry.IsDir() {
				paths = append(paths, filepath.Join(sub, entry.Name()))
			} else if err := read(filepath.Join(sub, strconv.Itoa(i+1))); err != nil {
				return err
			}
		}
		return nil
	}
	err := read(set)
	return paths, err
}
