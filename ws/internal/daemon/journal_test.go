package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"herdr-tools/ws/internal/bothist"
)

func TestStopDuringCheckout(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	r := f.queue("")
	f.pulse()
	f.accept(r)
	file := filepath.Join(f.Home, "MEMORY.md")
	check(t, os.WriteFile(file, []byte("base"), 0600))
	git := filepath.Join(f.Root, "git")
	check(t, os.WriteFile(git, []byte(`#!/bin/sh
if [ "$3" = checkout-index ]; then
  : > "$0.busy"
  while [ ! -f "$0.resume" ]; do sleep 0.02; done
fi
PATH=${PATH#*:} exec git "$@"
`), 0700))
	copy := t.TempDir()
	done := make(chan error, 1)
	go func() {
		_, err := bothist.Checkout(t.Context(), f.Paths, copy)
		done <- err
	}()
	eventually(t, func() bool { _, err := os.Stat(git + ".busy"); return err == nil })
	check(t, os.WriteFile(file, []byte("agent"), 0600))
	f.respond(r, "saved")
	check(t, os.WriteFile(git+".resume", nil, 0600))
	check(t, <-done)
	check(t, os.WriteFile(file, []byte("owner"), 0600))
	_, err := bothist.Record(t.Context(), f.Paths, bothist.Source{Author: "owner"})
	check(t, err)
	log, err := bothist.List(t.Context(), f.Paths, 2)
	check(t, err)
	if len(log) != 2 || log[0].Author != "owner" || log[1].Author != "bot" || log[1].Run != r.ID {
		t.Fatal(log)
	}
	edited, err := bothist.MemoryAt(t.Context(), f.Paths, log[1].ID)
	check(t, err)
	base, err := os.ReadFile(filepath.Join(copy, "MEMORY.md"))
	check(t, err)
	if string(base) != "base" || edited != "agent" {
		t.Fatal(string(base), edited)
	}
}
