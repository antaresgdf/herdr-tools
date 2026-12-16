package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunGroupTTY(t *testing.T) {
	if os.Getenv("WRITE_TTY") == "1" {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "dd if=/dev/zero bs=4096 count=256 >/dev/tty")
		if err := RunGroup(ctx, cmd); err != nil || ctx.Err() != nil {
			t.Fatal(err, ctx.Err())
		}
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRunGroupTTY$")
	cmd.Env = append(os.Environ(), "WRITE_TTY=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
}

func TestRunGroupDetachedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", `import os,time
if os.fork() == 0:
    os.setsid()
    print("ready", flush=True)
    time.sleep(3)
else:
    time.sleep(.2)`)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	err := RunGroup(ctx, cmd)
	if !errors.Is(err, context.DeadlineExceeded) || out.String() != "ready\n" || time.Since(start) > 2*time.Second {
		t.Fatal(err, out.String(), time.Since(start))
	}
}

func TestRun(t *testing.T) {
	const schema = `{"type":"object"}`
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for _, app := range []string{"claude", "codex"} {
		program := `#!/bin/sh
[ "$TIDY_TEST" = 'a b' ] && [ "$(cat)" = 'ask $HOME' ] || exit 3
printf '%s\n' "$@" > args
if [ "$(basename "$0")" = claude ]; then
  [ "$CLAUDE_CODE_DISABLE_AUTO_MEMORY" = 1 ] || exit 4
  echo 'from shell'
  echo '[{"type":"result","result":"account","structured_output":{"ok":true}}]'
else
  prev=""
  for a in "$@"; do
    [ "$prev" = "--output-schema" ] && cp "$a" schema
    [ "$prev" = "-o" ] && out=$a
    prev=$a
  done
  echo "ignore this"
  if [ -e schema ]; then printf '{"ok":true}'; else printf account; fi > "$out"
fi
`
		if err := os.WriteFile(filepath.Join(dir, app), []byte(program), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, shape := range []string{"", schema} {
			p := Profile{Agent: app, Model: "model", Effort: "high"}
			got, err := Run(t.Context(), p, dir, "ask $HOME", []string{"TIDY_TEST=a b"}, shape)
			want := "account"
			args, _ := os.ReadFile(filepath.Join(dir, "args"))
			argv := strings.Split(strings.TrimSuffix(string(args), "\n"), "\n")
			expected := []string{"-p", "--permission-mode", "bypassPermissions", "--output-format", "json", "--model", "model", "--effort", "high"}
			if app == "codex" {
				expected = []string{"--no-daemon", "--disable", "memories", "-c", "memories.generate_memories=false",
					"exec", "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check", "-m", "model", "-c", `model_reasoning_effort="high"`}
			}
			if shape != "" {
				want = `{"ok":true}`
				if app == "codex" {
					data, _ := os.ReadFile(filepath.Join(dir, "schema"))
					if string(data) != schema {
						t.Fatal("schema:", string(data), err)
					}
					expected = append(expected, "--output-schema", argv[len(expected)+1])
				} else {
					expected = append(expected, "--json-schema", schema)
				}
			}
			if app == "codex" {
				expected = append(expected, "-o", argv[len(argv)-2], "-")
			}
			if err != nil || got != want || !slices.Equal(argv, expected) {
				t.Fatalf("%s: %q %v, args %q, want %q", app, got, err, argv, expected)
			}
		}
	}
}

func TestRunErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	for _, c := range []struct{ body, want string }{
		{`echo '{"type":"result","result":"denied","is_error":true}'`, "denied"},
		{`echo '{"type":"result","result":"no JSON"}'`, "empty answer"},
		{`echo failed-login >&2; exit 1`, "failed-login"},
		{`echo warning >&2; echo '{"type":"result","result":"session expired","is_error":true}'; exit 1`, "Claude Code failed: exit status 1: session expired"},
		{`(sleep 2; echo leaked > escaped) & wait`, "deadline exceeded"},
		{`trap '' HUP; (sleep 2; echo leaked > escaped) &`, "deadline exceeded"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"+c.body), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := Run(ctx, Profile{Agent: "claude"}, dir, "test", nil, "{}")
		cancel()
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Claude") {
			t.Fatalf("want %s: %v", c.want, err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if _, err := os.Stat(filepath.Join(dir, "escaped")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("surviving child")
			}
		}
	}
}
