package keychain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorage(t *testing.T) {
	original, fileMode := security, useFile
	defer func() { security, useFile = original, fileMode }()
	dir := t.TempDir()
	state := filepath.Join(dir, "9f633410-ed44-4990-b05f-9df58e241529")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	const token = "123456:mock_S-ECRET"
	file := filepath.Join(state, "telegram.token")
	fake := filepath.Join(dir, "security")
	t.Setenv("ACCOUNT", filepath.Base(state))
	t.Setenv("STORE", filepath.Join(dir, "mock"))
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
test "$#" = 1 && test "$1" = -i || exit 1
read -r line
set -- $line
test "$2 $3 $4 $5" = "-s herdr-bots.telegram -a $ACCOUNT" || exit 2
case "$1" in
  add-generic-password) test "$6 $7" = "-U -X" && printf %s "$8" > "$STORE" ;;
  find-generic-password) test "$6" = "-w" && /usr/bin/xxd -r -p "$STORE" ;;
  delete-generic-password) /bin/rm "$STORE" ;;
  *) exit 3 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	security = fake
	for _, useFile = range []bool{true, false} {
		if err := Write(t.Context(), state, token); err != nil {
			t.Fatal(err)
		}
		if useFile {
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
				t.Fatal(info, err)
			}
		} else if data, err := os.ReadFile(os.Getenv("STORE")); err != nil || string(data) != fmt.Sprintf("%x", token) {
			t.Fatal("expected hex on stdin", err)
		}
		if got, err := Read(t.Context(), state); err != nil || got != token {
			t.Fatal("read", err)
		}
		if err := Delete(t.Context(), state); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(t.Context(), state); err == nil {
			t.Fatal("token still present")
		}
	}
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(t.Context(), state); err == nil {
		t.Fatal("accepted empty Keychain output")
	}
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ncat >&2\necho "+token+" >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := Write(t.Context(), state, token); err == nil || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), fmt.Sprintf("%x", token)) {
		t.Fatal("unsafe Keychain error")
	}
}
