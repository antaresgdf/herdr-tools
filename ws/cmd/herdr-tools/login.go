package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"

	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/machinelogin"
)

// login logs hc in to a machine again, for the mods' dialog: -check says what
// could be used, the other runs take the passphrase or the password as unlock does.
func (c *cli) login(args []string) error {
	fs := c.flags("login")
	check := fs.Bool("check", false, "connect with the keys here, or say what the machine can be logged in to with")
	key := fs.String("key", "", "the private key file to log in with (default: a password)")
	keychain := fs.Bool("keychain", false, "with -key: keep the passphrase in the macOS Keychain")
	serve := fs.Bool("serve", false, "take the secret itself (login starts this)")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	machine := fs.Arg(0)
	switch {
	case fs.NArg() != 1 || machine == "":
		return c.usageError("login takes one machine (hc machine ls)")
	case *check && (*key != "" || *keychain || *serve):
		return c.usageError("login -check takes no other flag")
	case *key != "" && !filepath.IsAbs(*key):
		return c.usageError("name the key file by its absolute path")
	case *keychain && (*key == "" || runtime.GOOS != "darwin"):
		return c.usageError("-keychain goes with -key, on macOS")
	}
	var hc hcx.Client
	if *check {
		found, err := machinelogin.Look(c.ctx, hc, machine)
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(found)
	}
	if !*serve {
		return c.offer(append([]string{"login", "-serve"}, args...))
	}
	return c.take(func(ctx context.Context, secret []byte) error {
		if *key != "" {
			return machinelogin.WithKey(ctx, hc, machine, *key, *keychain, secret)
		}
		return machinelogin.WithPassword(ctx, hc, machine, secret)
	})
}
