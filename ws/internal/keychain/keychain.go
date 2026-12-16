// Package keychain stores a Telegram token outside the bot's home.
package keychain

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"herdr-tools/ws/internal/botrun/records"
)

var security = "/usr/bin/security"
var useFile = runtime.GOOS == "linux"

func Storage() string {
	if useFile {
		return "file"
	}
	return "keychain"
}

func run(ctx context.Context, state, action, options string) (string, error) {
	cmd := exec.CommandContext(ctx, security, "-i")
	cmd.Stdin = strings.NewReader(action + "-generic-password -s herdr-bots.telegram -a " + filepath.Base(state) + options + "\n")
	out, err := cmd.Output()
	value := strings.TrimSpace(string(out))
	if err != nil || action == "find" && value == "" {
		return "", errors.New("cannot " + action + " Telegram token in Keychain")
	}
	return value, nil
}

func Write(ctx context.Context, state, token string) error {
	if useFile {
		return records.Replace(filepath.Join(state, "telegram.token"), []byte(token))
	}
	_, err := run(ctx, state, "add", " -U -X "+hex.EncodeToString([]byte(token)))
	return err
}

func Read(ctx context.Context, state string) (string, error) {
	if useFile {
		data, err := os.ReadFile(filepath.Join(state, "telegram.token"))
		return string(data), err
	}
	return run(ctx, state, "find", " -w")
}

func Delete(ctx context.Context, state string) error {
	if useFile {
		return os.Remove(filepath.Join(state, "telegram.token"))
	}
	_, err := run(ctx, state, "delete", "")
	return err
}
