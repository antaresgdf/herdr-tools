// Package unlock takes the passphrase of an SSH key from the mods' dialog to
// ssh-add, here or on another machine. The passphrase is only ever in memory,
// in pipes and in one connection on this computer's loopback: never in a file,
// in a program's arguments or in its environment.
package unlock

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

// AskpassEnv set makes this program ssh-add's askpass program: it prints one line of its stdin (Answer).
const AskpassEnv = "HERDR_TOOLS_ASKPASS"

// maxLine is more than any passphrase.
const maxLine = 4096

// Answer is the askpass program: ssh-add starts it with its own stdin, where
// the passphrase is. Asked again (the passphrase was wrong) it finds nothing
// and fails, which ends ssh-add.
func Answer(stdin io.Reader, stdout io.Writer) int {
	line, err := readLine(stdin)
	if err != nil {
		return 1
	}
	if _, err := stdout.Write(append(line, '\n')); err != nil {
		return 1
	}
	return 0
}

// readLine reads up to a newline and no further: the rest is someone else's.
func readLine(r io.Reader) ([]byte, error) {
	var line []byte
	one := make([]byte, 1)
	for len(line) < maxLine {
		if _, err := io.ReadFull(r, one); err != nil {
			return nil, err
		}
		if one[0] == '\n' {
			return line, nil
		}
		line = append(line, one[0])
	}
	return nil, errors.New("the line is too long")
}

// Key adds key (a file; "" for the ones ssh-add takes by itself) to this
// machine's SSH agent, with the passphrase on stdin, a file ssh-add passes on.
func Key(ctx context.Context, key string, stdin *os.File) error {
	return add(ctx, "ssh-add", nil, key, stdin)
}

// KeyInKeychain is Key on macOS that also keeps the passphrase in the person's Keychain, where
// Apple's ssh finds it after a restart when its configuration has UseKeychain yes.
func KeyInKeychain(ctx context.Context, key string, stdin *os.File) error {
	return add(ctx, "/usr/bin/ssh-add", []string{"--apple-use-keychain"}, key, stdin) // another ssh-add lacks the flag
}

// ErrPassphrase: ssh-add did not open the key with what it was given.
var ErrPassphrase = errors.New("the passphrase is wrong")

func add(ctx context.Context, program string, args []string, key string, stdin *os.File) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if key != "" {
		args = append(args, key)
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdin = stdin
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	display := os.Getenv("DISPLAY")
	if display == "" {
		display = ":0" // ssh-add before OpenSSH 8.4 asks a program only with one set
	}
	cmd.Env = append(os.Environ(), "SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE=force", AskpassEnv+"=1", "DISPLAY="+display)
	err = cmd.Run()
	if err == nil {
		return nil
	}
	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		return err
	}
	text := strings.TrimSpace(said.String())
	if text == "" || strings.Contains(text, "Bad passphrase") || strings.Contains(text, "incorrect passphrase") {
		return ErrPassphrase
	}
	return errors.New(text[strings.LastIndexByte(text, '\n')+1:])
}

// Offer says where one passphrase is taken: the dialog connects to port on
// 127.0.0.1 and sends two lines, the token and the passphrase.
type Offer struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// Reply is the answer on that connection.
type Reply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Listen makes an offer.
func Listen() (net.Listener, Offer, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, Offer{}, err
	}
	return ln, Offer{Port: ln.Addr().(*net.TCPAddr).Port, Token: rand.Text()}, nil
}

// Take gives the passphrase of the first connection with the token to use and
// sends back how that ended. Nobody in wait: an error.
func Take(ctx context.Context, ln net.Listener, token string, wait time.Duration, use func(ctx context.Context, passphrase []byte) error) error {
	defer ln.Close()
	deadline := time.Now().Add(wait)
	if err := ln.(*net.TCPListener).SetDeadline(deadline); err != nil {
		return err
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			return fmt.Errorf("no passphrase came: %w", err)
		}
		passphrase, err := take(conn, token)
		if err != nil {
			_ = conn.Close()
			continue // not the dialog
		}
		reply := Reply{OK: true}
		if err := use(ctx, passphrase); err != nil {
			reply = Reply{Error: err.Error()}
		}
		clear(passphrase)
		err = json.NewEncoder(conn).Encode(reply)
		return errors.Join(err, conn.Close())
	}
}

func take(conn net.Conn, token string) ([]byte, error) {
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, err
	}
	got, err := readLine(conn)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(got, []byte(token)) != 1 {
		return nil, errors.New("another token")
	}
	return readLine(conn)
}
