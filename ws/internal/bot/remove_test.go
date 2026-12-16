package bot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"herdr-tools/ws/internal/testutil"
)

func TestRemoveWithoutDaemon(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	b := create(t, root)
	t.Setenv("PATH", root)
	t.Setenv("HC_SESSION", "test")
	t.Setenv("STATE", b.State)
	t.Setenv("UUID", b.ID)
	dir := filepath.Join(root, "state")
	hc := filepath.Join(root, "hc")
	testutil.WriteFile(t, hc, `#!/bin/sh
test ! -e "$STATE" && test -d "$STATE.removed" || exit 1
echo "$*" >> "$HOME/calls"
if [ "$1" = connect ]; then
  echo '{"result":{"terminals":[{"address":"t1","state":"live","labels":{"herdr.bot":"'${UUID}'","herdr.bot.kind":"chat"}},{"address":"t2","state":"finished","labels":{"herdr.bot":"'${UUID}'","herdr.bot.kind":"run"}},{"address":"t3","state":"live","labels":{"herdr.bot":"other"}},{"address":"else/t4","state":"live","labels":{"herdr.bot":"'${UUID}'"}},
    {"address":"t5","state":"live","labels":{"herdr.bot.worker":"'${UUID}'"}},
    {"address":"t6","state":"live","labels":{"herdr.bot.worker":"other"}},
    {"address":"else/t7","state":"live","labels":{"herdr.bot.worker":"'${UUID}'"}},
    {"address":"t8","state":"live","labels":{"herdr.bot":"'${UUID}'","herdr.bot.kind":"connect"}},
    {"address":"t9","state":"live","labels":{"herdr.bot":"'${UUID}'","herdr.bot.kind":"connect"}}]}}'
elif [ "$3" = t8 ] || [ "$1 $3" = "rm t9" ]; then
  echo '{"error":{"kind":"not_found","message":"terminal removed"}}' >&2
  exit 3
else
  echo '{}'
fi
`)
	if err := os.Chmod(hc, 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"work.lock", "state.json"} {
		testutil.WriteFile(t, filepath.Join(b.State, file), "{}")
	}
	first, other := `{"id":"r_a","bot":"`+b.ID+`"}`, `{"id":"r_b","bot":"other"}`
	testutil.WriteFile(t, filepath.Join(dir, "runs/r_a.json"), first)
	testutil.WriteFile(t, filepath.Join(dir, "runs/r_b.json"), other)
	testutil.WriteFile(t, filepath.Join(dir, "runs/r_a/files/1/doc"), "1")
	testutil.WriteFile(t, filepath.Join(dir, "runs/r_b/files/1/doc"), "2")
	testutil.WriteFile(t, filepath.Join(dir, "inbox.jsonl"), first+"\n"+other+"\n")
	testutil.WriteFile(t, filepath.Join(dir, "inbox.acked"), "r_a\nr_b\n")
	old := moveToTrash
	defer func() { moveToTrash = old }()
	moveToTrash = func(_ context.Context, home string) error {
		if calls := read(t, root, "calls"); calls != "connect\nkill --json t5\nrm --json t5\nkill --json t8\nkill --json t9\nrm --json t9\n" {
			t.Fatal(calls)
		}
		return os.Rename(home, filepath.Join(root, "trash"))
	}
	if err := b.Retire(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := FinishRemoval(t.Context(), root, b.ID, func(err error) { t.Error(err) }, func(int) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{b.State, b.State + ".removed", filepath.Join(dir, "runs/r_a.json"), filepath.Join(dir, "runs/r_a")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Error(path, err)
		}
	}
	for _, file := range []string{"inbox.jsonl", "inbox.acked", "runs/r_b.json"} {
		if s := read(t, dir, file); strings.Contains(s, "r_a") || !strings.Contains(s, "r_b") {
			t.Error(file, s)
		}
	}
	if read(t, dir, "runs/r_b/files/1/doc") != "2" {
		t.Fatal("lost other bot's file")
	}
}
