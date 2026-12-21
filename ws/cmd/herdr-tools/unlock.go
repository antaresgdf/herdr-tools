package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/unlock"
)

// offerWait is how long an offer waits for the dialog, which connects at once.
const offerWait = 30 * time.Second

// secretRun bounds what is done with the secret: ssh-add, a login and round trips to the machine.
const secretRun = time.Minute

// unlock adds an SSH key to the agent. On this machine the passphrase comes on
// stdin. With -on it comes from the mods' dialog: exec gives a mod no stdin, so
// this prints where a process left behind (-serve) takes it, once, and ends.
func (c *cli) unlock(args []string) error {
	fs := c.flags("unlock")
	on := fs.String("on", "", "the machine (hc machine ls) whose key to unlock")
	serve := fs.Bool("serve", false, "with -on: take the passphrase itself (unlock -on starts this)")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 1 || (*serve && *on == "") {
		return c.usageError("unlock takes -on MACHINE and one key file")
	}
	key := fs.Arg(0)
	if key != "" && !strings.HasPrefix(key, "/") {
		return c.usageError("name the key file by its absolute path")
	}
	if *on == "" {
		return unlock.Key(c.ctx, key, os.Stdin)
	}
	st, err := install.ReadState(c.paths)
	if err != nil {
		return err
	}
	if st.Version == "" {
		return errors.New("install herdr-tools here first")
	}
	if !*serve {
		args := []string{"unlock", "-serve", "-on", *on}
		if key != "" {
			args = append(args, key)
		}
		return c.offer(args)
	}
	return c.take(func(ctx context.Context, passphrase []byte) error {
		return install.UnlockOn(ctx, *on, st.Version, key, passphrase)
	})
}

// take prints where one secret of the mods' dialog is taken, waits for it and gives it to use.
func (c *cli) take(use func(ctx context.Context, secret []byte) error) error {
	ln, offer, err := unlock.Listen()
	if err != nil {
		return err
	}
	if err := json.NewEncoder(c.stdout).Encode(offer); err != nil {
		return err
	}
	return unlock.Take(c.ctx, ln, offer.Token, offerWait, func(ctx context.Context, secret []byte) error {
		ctx, cancel := context.WithTimeout(ctx, secretRun)
		defer cancel()
		return use(ctx, secret)
	})
}

// offer starts this program with args, a -serve run that uses take, on its own
// and passes on the line it prints.
func (c *cli) offer(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // it outlives this run
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		return fmt.Errorf("the secret cannot be taken: %w", errors.Join(err, cmd.Wait()))
	}
	if _, err := fmt.Fprint(c.stdout, line); err != nil {
		return err
	}
	return cmd.Process.Release()
}
