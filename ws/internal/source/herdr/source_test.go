package herdr

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"herdr-tools/ws/internal/hcx"
)

func TestReconnect(t *testing.T) {
	streams := []string{
		fixture(t, "s1"),
		fixture(t, "restart"),
		fixture(t, "lag") + `
{"method":"event","params":{"seq":4176,"terminal":"t2","type":"turn","data":{"turn":8,"state":"error"}}}`,
		`{"seq":1,"terminals":[{"address":"t2","turn":10,"status":{"app":"m0","state":"done"}}]}
{"method":"event","params":{"seq":1,"terminal":"t2","type":"turn","data":{"turn":9,"state":"error"}}}
{"method":"event","params":{"seq":2,"terminal":"t2","type":"status","data":{"status":{"state":"idle"}}}}
{"method":"event","params":{"seq":3,"terminal":"t2","type":"turn","data":{"turn":11,"state":"idle"}}}`,
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		client := hcx.Client{Run: func(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
			s := streams[calls]
			calls++
			return read(strings.NewReader(s))
		}}
		out := make(chan Update)
		go Watch(ctx, client, out)
		var updates []Update
		ends := 0
		for u := range out {
			updates = append(updates, u)
			if u.Err != nil {
				if u.Err != io.EOF {
					t.Fatal(u.Err)
				}
				ends++
				if ends == 3 {
					cancel()
				}
			}
		}
		if calls != 4 || ends != 3 {
			t.Fatalf("subscriptions: %d, EOFs: %d", calls, ends)
		}
		last := collect(t, nil, updates,
			Candidate{"herdr:t2:1:done", "herdr.agent_done", "t2", "m0", "/work/house", "", 1797092434250},
			Candidate{"herdr:t2:2:blocked", "herdr.agent_blocked", "t2", "m0", "/work/house", "", 1797092445752},
			Candidate{"herdr:t2:4:done", "herdr.agent_done", "t2", "m0", "/work/house", "", 1797092446610},
			Candidate{"herdr:t2:10:done", "herdr.agent_done", "t2", "m0", "/work/house", "", 1797092518425})
		if last["t2"] != (State{11, "idle"}) {
			t.Fatal(last)
		}
	})
}

func TestSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		client := hcx.Client{Run: func(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
			calls++
			if err := read(strings.NewReader(`{"seq":0,"terminals":[]}`)); err != io.EOF {
				return err
			}
			if calls == 1 {
				time.Sleep(40 * time.Second)
				if err := read(strings.NewReader(`{"method":"heartbeat","params":{"seq":0}}`)); err != io.EOF {
					return err
				}
			}
			<-ctx.Done()
			return ctx.Err()
		}}
		out := make(chan Update)
		start := time.Now()
		go Watch(ctx, client, out)
		if u := <-out; u.Type != "snapshot" {
			t.Fatalf("initial: %+v", u)
		}
		if u := <-out; u.Err == nil || time.Since(start) != 85*time.Second {
			t.Fatalf("after %s: %+v", time.Since(start), u)
		}
		if u := <-out; u.Type != "snapshot" {
			t.Fatalf("reconnect: %+v", u)
		}
		cancel()
		if _, ok := <-out; ok || calls != 2 {
			t.Fatalf("closed: %t, calls: %d", !ok, calls)
		}
	})
}

func TestCancel(t *testing.T) {
	for _, tc := range []struct{ name, next string }{
		{"reading", `{"method":`},
		{"sending", `{"method":"event","params":{"seq":1,"terminal":"t1","type":"status","data":{"status":null}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("PATH", dir)
			t.Setenv("HC_SESSION", "source-test")
			script := `#!/bin/sh
printf '{"seq":0,"terminals":[{"address":"t1","name":"%s"}]}\n' "$$"
printf '%s' '` + tc.next + `'
exec /bin/sleep 30`
			if err := os.WriteFile(filepath.Join(dir, "hc"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := make(chan Update)
			done := make(chan struct{})
			go func() {
				Watch(ctx, hcx.Client{}, out)
				close(done)
			}()
			first := <-out
			pid, err := strconv.Atoi(first.Terminals["t1"].Name)
			if err != nil || pid <= 0 || syscall.Kill(pid, 0) != nil {
				t.Fatalf("missing process: %+v", first)
			}
			cancel()
			select {
			case <-done:
				if _, ok := <-out; ok || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
					t.Fatalf("cancel: output open: %t, pid: %d", ok, pid)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("watch did not return")
			}
		})
	}
}
