package machinelogin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/creack/pty"

	"herdr-tools/ws/internal/unlock"
)

// WithKey gives the key to this computer's SSH agent, with its passphrase if
// it has one, and lets hc connect: hc takes it from the agent now and at every
// reconnect until the agent ends. keep also puts the passphrase in the macOS Keychain.
func WithKey(ctx context.Context, hc Connector, machine, key string, keep bool, passphrase []byte) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = w.Write(append(passphrase, '\n')) // less than a pipe holds
	if err = errors.Join(err, w.Close()); err != nil {
		return err
	}
	add := unlock.Key
	if keep {
		add = unlock.KeyInKeychain
	}
	if err := add(ctx, key, r); err != nil {
		if errors.Is(err, unlock.ErrPassphrase) && len(passphrase) == 0 {
			return errors.New("the key has a passphrase: enter it")
		}
		return err
	}
	return connected(ctx, hc, machine, "the server does not accept this key: add its .pub to ~/.ssh/authorized_keys there, or log in with a password")
}

func connected(ctx context.Context, hc Connector, machine, refused string) error {
	m, err := hc.ConnectMachine(ctx, machine)
	switch {
	case err != nil:
		return err
	case m.State == "connected":
		return nil
	case m.State == "needs_login":
		return errors.New(refused)
	case m.Why != "":
		return fmt.Errorf("%s is not connected: %s", machine, m.Why)
	}
	return fmt.Errorf("%s is not connected (%s)", machine, m.State)
}

// WithPassword runs hc machine login and answers ssh's question for the
// password. hc takes that answer from a terminal only, so it gets one that
// nobody sees. The connection it opens is hc's until it breaks.
func WithPassword(ctx context.Context, hc Connector, machine string, password []byte) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hc", "machine", "login", machine)
	cmd.WaitDelay = time.Second
	tty, err := pty.Start(cmd)
	if err != nil {
		return fmt.Errorf("hc: %w", err)
	}
	defer tty.Close() // ends an ssh that still asks
	out := make(chan []byte)
	go func() {
		defer close(out)
		for {
			b := make([]byte, 4096)
			n, err := tty.Read(b)
			if n > 0 {
				select {
				case out <- b[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return // EIO on Linux, EOF on macOS: the program ended
			}
		}
	}()
	said, sent, err := converse(ctx, out, tty, password)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	if err := cmd.Wait(); err != nil {
		if sent && denied.MatchString(said) {
			return errPassword
		}
		return errors.New(reason(said, err))
	}
	return connected(ctx, hc, machine, "hc logged in, but its connection asks again: log in in a terminal")
}

// questionWait is how long a line without its end stays before it is a question.
const questionWait = 2 * time.Second

var (
	// ssh's own question, or one of the server's, which ssh marks with (user@host).
	asksPassword   = regexp.MustCompile(`(?i)('s password|^\([^)]*@[^)]*\) .*password[^:]*): ?$`)
	asksPassphrase = regexp.MustCompile(`^Enter passphrase for .*: ?$`)
	asksHostKey    = regexp.MustCompile(`\(yes/no(/\[fingerprint\])?\)\? ?$`)
)

// ErrTerminal: ssh asks something a form cannot answer.
var ErrTerminal = errors.New("log in in a terminal")

var errPassword = errors.New("the password is wrong")

// converse answers the password once (sent: it was asked for) and nothing else. A host key is never
// accepted here: that is the person's decision, with the fingerprint in view.
func converse(ctx context.Context, out <-chan []byte, in io.Writer, password []byte) (said string, sent bool, err error) {
	var all, line []byte
	reply := func(text []byte) error {
		all, line = append(all, '\n'), nil
		_, err := in.Write(append(text, '\n'))
		return err
	}
	for {
		var silence <-chan time.Time
		if len(bytes.TrimSpace(line)) > 0 {
			silence = time.After(questionWait)
		}
		select {
		case <-ctx.Done():
			return "", sent, errors.New("the server did not finish the login in time")
		case <-silence:
			return "", sent, fmt.Errorf("the server asks %q: %w", strings.TrimSpace(string(line)), ErrTerminal)
		case b, ok := <-out:
			if !ok {
				return string(all), sent, nil
			}
			all = append(all, b...)
			line = append(line, b...)
			if i := bytes.LastIndexByte(line, '\n'); i >= 0 {
				line = line[i+1:]
			}
			line = bytes.TrimLeft(line, "\r")
			switch {
			case asksPassphrase.Match(line):
				if err := reply(nil); err != nil { // ssh goes on to the password
					return "", sent, err
				}
			case asksHostKey.Match(line):
				return "", sent, fmt.Errorf("this computer does not know the server's key: %w", ErrTerminal)
			case asksPassword.Match(line):
				if sent {
					return "", sent, errPassword
				}
				sent = true
				if err := reply(bytes.Clone(password)); err != nil {
					return "", sent, err
				}
			}
		}
	}
}

// reason is what ssh printed before hc's own "error: logging in … failed".
func reason(said string, err error) string {
	var last string
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "error: ") {
			if last == "" {
				return strings.TrimPrefix(line, "error: ")
			}
			break
		}
		if line != "" {
			last = line
		}
	}
	if last == "" {
		return "hc machine login: " + err.Error()
	}
	if m := denied.FindStringSubmatch(last); m != nil && !strings.Contains(m[1], "password") && !strings.Contains(m[1], "keyboard-interactive") {
		return "the server takes no password, only: " + m[1]
	}
	return last
}
