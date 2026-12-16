package bothist

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/testutil"
)

const skill = "skills/own/SKILL.md"

type fixture struct {
	*testing.T
	Paths
}

func setup(t *testing.T) fixture {
	testutil.Isolate(t)
	return fixture{t, Paths{Home: t.TempDir(), State: t.TempDir()}}
}

func (f fixture) write(name, data string) {
	f.Helper()
	testutil.WriteFile(f.T, filepath.Join(f.Home, name), data)
}

func (f fixture) remove(name string) {
	f.Helper()
	if err := os.Remove(filepath.Join(f.Home, name)); err != nil {
		f.Fatal(err)
	}
}

func (f fixture) record(author string) string {
	f.Helper()
	id, err := Record(f.Context(), f.Paths, Source{Author: author})
	if err != nil || id == "" {
		f.Fatalf("record: %q, %v", id, err)
	}
	return id
}

func (f fixture) list(n int) []Entry {
	f.Helper()
	entries, err := List(f.Context(), f.Paths, n)
	if err != nil {
		f.Fatal(err)
	}
	return entries
}

func (f fixture) files() map[string]string {
	f.Helper()
	files := map[string]string{}
	err := fs.WalkDir(os.DirFS(f.Home), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(filepath.Join(f.Home, name))
		files[name] = string(b)
		return err
	})
	if err != nil {
		f.Fatal(err)
	}
	return files
}

func (f fixture) checkDiff(id, name, status, line string) {
	f.Helper()
	diff, err := Diff(f.Context(), f.Paths, id)
	if err != nil {
		f.Fatal(err)
	}
	for _, d := range diff {
		if d.Path == name && d.Status == status && len(d.Lines) > 0 && strings.HasPrefix(d.Lines[0], "@@") && slices.Contains(d.Lines, line) {
			return
		}
	}
	f.Fatalf("missing %s %s %q in %+v", name, status, line, diff)
}

func TestRecord(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if got := f.list(0); len(got) != 0 {
		t.Fatal(got)
	}
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	testutil.WriteFile(t, cfg, "[commit]\n gpgSign = true\n[core]\n autocrlf = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "outside"))
	t.Setenv("GIT_AUTHOR_NAME", "unrelated")
	for _, name := range []string{".gitignore", "bot.json", "AGENTS.md", ".mcp.json", "skills/herdr-memory/SKILL.md", "skills/herdr-a/deep/note"} {
		f.write(name, "*\n")
	}
	if id, err := Record(ctx, f.Paths, Source{Author: "owner"}); err != nil || id != "" || len(f.list(0)) != 0 {
		t.Fatalf("untracked: %q, %v", id, err)
	}
	const topic = "memory/sub/два слова.md"
	paths := []string{"MEMORY.md", "SOUL.md", topic, skill}
	for _, name := range paths {
		f.write(name, "before\n")
	}
	first := f.record("owner")
	f.checkDiff(first, topic, "A", "+before")
	f.write(skill, "after\n")
	f.remove(topic)
	f.write("memory/new.md", "new\n")
	source := Source{Author: "bot", Run: "r_test", Number: 7, Session: "session"}
	id, err := Record(ctx, f.Paths, source)
	if err != nil {
		t.Fatal(err)
	}
	f.checkDiff(id, skill, "M", "+after")
	f.checkDiff(id, topic, "D", "-before")
	f.checkDiff(id, "memory/new.md", "A", "+new")
	f.write("skills/herdr-a/deep/note", "ignored\n")
	if got, err := Record(ctx, f.Paths, source); err != nil || got != "" {
		t.Fatalf("no changes: %q, %v", got, err)
	}
	log := f.list(0)
	if len(log) != 2 || log[0].ID != id || log[0].Source != source || log[0].Time == 0 || !log[0].CanUndo ||
		!slices.Equal(log[0].Paths, []string{"memory/new.md", topic, skill}) || log[1].ID != first ||
		log[1].Author != "owner" || log[1].CanUndo || !slices.Equal(log[1].Paths, paths) || len(f.list(1)) != 1 {
		t.Fatalf("log: %+v", log)
	}
	if _, err := os.Lstat(filepath.Join(f.Home, ".git")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf(".git in bot home: %v", err)
	}
	if _, err := os.Stat(os.Getenv("GIT_INDEX_FILE")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("outside index: %v", err)
	}
	if got := testutil.Git(t, f.Home, "--git-dir="+filepath.Join(f.State, "files.git"), "log", "-1", "--format=%an"); got != "bot" {
		t.Errorf("git author: %q", got)
	}
}

func TestCancelIndexUpdate(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "old")
	f.record("owner")
	for i := range 800 {
		f.write(fmt.Sprintf("memory/%d", i), strings.Repeat("archive ", 300)+fmt.Sprint(i))
	}
	f.cancelIndexUpdate()
	f.write("SOUL.md", "after interruption")
	f.record("owner")
}

func TestCancelBeforeGitCleanup(t *testing.T) {
	f := setup(t)
	f.write("MEMORY.md", "old")
	f.record("owner")
	path, dir := os.Getenv("PATH"), t.TempDir()
	// Stop Git after it creates index.lock but before it can clean up on SIGTERM.
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(`#!/bin/sh
if [ "$3" = update-index ]; then
  : > "${1#--git-dir=}/index.lock"
  exec /bin/sleep 10
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	f.cancelIndexUpdate()
	t.Setenv("PATH", path)
	f.write("SOUL.md", "after interruption")
	f.record("owner")
}

func (f fixture) cancelIndexUpdate() {
	t := f.T
	lock := filepath.Join(f.State, "files.git/index.lock")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Record(ctx, f.Paths, Source{Author: "bot"})
		done <- err
	}()
	for ctx.Err() == nil {
		if _, err := os.Stat(lock); err == nil {
			cancel()
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := <-done; err == nil || ctx.Err() != context.Canceled {
		t.Fatal("did not interrupt update-index", err)
	}
}

func TestMissingStateIsNotCreated(t *testing.T) {
	f := setup(t)
	f.State = filepath.Join(f.State, "removed")
	f.write("SOUL.md", "old bot\n")
	if _, err := Record(t.Context(), f.Paths, Source{Author: "bot"}); err == nil {
		t.Fatal("recorded in a missing state directory")
	}
	if _, err := os.Stat(f.State); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestPrivateHistory(t *testing.T) {
	f := setup(t)
	defer syscall.Umask(syscall.Umask(0o022))
	f.write("SOUL.md", "one\n")
	f.record("owner")
	f.write("SOUL.md", "two\n")
	if _, err := Undo(t.Context(), f.Paths, f.record("bot")); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(f.State, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == f.State {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if mode&0o077 != 0 || d.IsDir() && mode != 0o700 || d.Name() == "write.lock" && mode != 0o600 {
			t.Errorf("%s: %o", path, mode)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentRecords(t *testing.T) {
	if state := os.Getenv("BOTHIST_TEST_STATE"); state != "" {
		home, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		f := fixture{t, Paths{Home: home, State: state}}
		name := os.Getenv("BOTHIST_TEST_FILE")
		f.write(name, name+"\n")
		if _, err := os.Stdout.WriteString("."); err != nil {
			t.Fatal(err)
		}
		if _, err := Record(t.Context(), f.Paths, Source{Author: "bot"}); err != nil {
			t.Fatal(err)
		}
		return
	}
	f := setup(t)
	f.write("SOUL.md", "initial\n")
	initial := f.record("owner")
	// Hold both writers at write.lock until both files are on disk.
	lock, err := os.Open(filepath.Join(f.State, "write.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ready, signal, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ready.Close()
	var children []*exec.Cmd
	for _, name := range []string{"memory/one", "memory/two"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConcurrentRecords$")
		cmd.Dir = f.Home
		cmd.Env = append(os.Environ(), "BOTHIST_TEST_STATE="+f.State, "BOTHIST_TEST_FILE="+name)
		cmd.Stdout, cmd.Stderr = signal, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		children = append(children, cmd)
	}
	signal.Close()
	if _, err := io.ReadFull(ready, make([]byte, len(children))); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range children {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}
	log := f.list(0)
	if len(log) != 2 || log[1].ID != initial || !slices.Equal(log[0].Paths, []string{"memory/one", "memory/two"}) {
		t.Fatalf("history: %+v", log)
	}
	for _, name := range []string{"memory/one", "memory/two"} {
		if got := testutil.Git(t, f.Home, "--git-dir="+filepath.Join(f.State, "files.git"), "show", "HEAD:"+name); got != name {
			t.Errorf("HEAD:%s: %q", name, got)
		}
	}
}
