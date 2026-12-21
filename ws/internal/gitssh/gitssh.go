// Package gitssh is the ssh git runs for ws on a machine where nobody sits:
// the mods run ws there from another computer. A passphrase or a host key is
// not asked for, and an agent that asks for one on that machine's own screen
// (gnome-keyring lists a locked key as ready and opens a dialog when it must
// sign) does not hold git forever: the run ends and says which key waits.
package gitssh

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Unattended is the environment variable the mods set for their runs on
// another machine (shared/tools.js PINNED).
const Unattended = "WS_UNATTENDED"

// Command is the ws command that runs Run; git starts it, people do not.
const Command = "git-ssh"

// given carries the person's own GIT_SSH_COMMAND to Run.
const given = "WS_GIT_SSH_COMMAND"

// SignLimit is how long an agent may take to sign in for a key the server accepted.
const SignLimit = 10 * time.Second

// Env is what git's environment gets besides this process's: nothing where a
// person may answer.
func Env() []string {
	if os.Getenv(Unattended) == "" {
		return nil
	}
	// Set and empty: git runs no askpass program, which would open a window there.
	env := []string{"GIT_ASKPASS="}
	if _, ok := os.LookupEnv(given); ok {
		return env // ws run by a git of ws (a hook): its GIT_SSH_COMMAND is this already
	}
	exe, err := os.Executable()
	if err != nil || os.Getenv("GIT_SSH_VARIANT") != "" {
		return env // another kind of ssh, with options of its own
	}
	return append(env, "GIT_SSH_VARIANT=ssh", given+"="+os.Getenv("GIT_SSH_COMMAND"),
		"GIT_SSH_COMMAND='"+strings.ReplaceAll(exe, "'", `'\''`)+"' "+Command)
}

// Run runs ssh with args as git gives them and returns its exit code: the
// person's own ssh command where they set one, as git chooses it.
func Run(ctx context.Context, args []string, limit time.Duration, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// -v says when the server accepted a key and waits for its signature.
	args = append([]string{"-v", "-o", "BatchMode=yes"}, args...)
	program := os.Getenv("GIT_SSH")
	if program == "" {
		program = "ssh"
	}
	cmd := exec.CommandContext(ctx, program, args...)
	if own := ownCommand(ctx); own != "" {
		cmd = exec.CommandContext(ctx, "sh", append([]string{"-c", own + ` "$@"`, "ssh"}, args...)...)
	}
	w := &watch{out: stderr, limit: limit, stop: cancel}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, w
	cmd.WaitDelay = time.Second // a connection kept for later runs (ControlPersist) holds stderr
	err := cmd.Run()
	if key, waited := w.end(); waited {
		_, _ = fmt.Fprintf(stderr, "the SSH key %s was not unlocked within %s: its agent asks for the passphrase on this machine's own screen\n", key, limit)
		return 255
	}
	if cmd.ProcessState == nil {
		_, _ = fmt.Fprintln(stderr, "ssh:", err)
		return 255
	}
	if code := cmd.ProcessState.ExitCode(); code >= 0 {
		return code
	}
	return 255 // a signal
}

// ownCommand is the ssh command the person set for git, "" for none.
func ownCommand(ctx context.Context) string {
	if own := os.Getenv(given); own != "" {
		return own
	}
	// git runs ssh in the repository, or with GIT_DIR set.
	out, err := exec.CommandContext(ctx, "git", "config", "--get", "core.sshCommand").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// watch takes ssh -v's stderr: it passes on what ssh prints without -v, and
// calls stop when a key the server accepted is not signed for within limit.
type watch struct {
	out   io.Writer
	limit time.Duration
	stop  func()

	mu     sync.Mutex
	line   []byte
	key    string // the accepted key
	timer  *time.Timer
	waited bool
}

// Accepted begins the line of ssh -v that names a key the server accepted.
const Accepted = "debug1: Server accepts key: "

func (w *watch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.line = append(w.line, p...)
	for {
		i := bytes.IndexByte(w.line, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := w.line[:i+1]
		w.line = w.line[i+1:]
		if err := w.take(line); err != nil {
			return 0, err
		}
	}
}

func (w *watch) take(line []byte) error {
	// Whatever ssh says next, it goes on.
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	text := strings.TrimRight(string(line), "\r\n")
	if key, ok := strings.CutPrefix(text, Accepted); ok {
		w.key, _, _ = strings.Cut(key, " ")
		var t *time.Timer
		t = time.AfterFunc(w.limit, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.timer == t {
				w.waited = true
				w.stop()
			}
		})
		w.timer = t
	}
	if Verbose(text) {
		return nil
	}
	_, err := w.out.Write(line)
	return err
}

// end passes on a last line without its newline, and says whether, and for which key, the limit passed.
func (w *watch) end() (key string, waited bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.line) > 0 {
		_ = w.take(w.line)
		w.line = nil
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	return w.key, w.waited
}

// Verbose says whether ssh prints line only with -v.
func Verbose(line string) bool {
	for _, p := range []string{"debug1: ", "debug2: ", "debug3: ", "OpenSSH_", "Authenticated to ", "Transferred: sent ", "Bytes per second: sent "} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}
