package hcx

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func replay(t *testing.T, input string) []Event {
	t.Helper()
	out := make(chan Event, strings.Count(input, "\n")+1)
	err := reply(t, input, "events", "--json").Events(t.Context(), out)
	if err != io.EOF {
		t.Fatalf("end of events: %v", err)
	}
	var got []Event
	for e := range out {
		got = append(got, e)
	}
	return got
}

func TestEvents(t *testing.T) {
	s := replay(t, fixture(t, "s1.jsonl"))
	if len(s) != 16 || s[0].Method != "snapshot" || s[0].Seq != 2 || len(s[0].Terminals) != 1 || s[0].Terminals[0].Status != nil ||
		s[1].Method != "heartbeat" || s[1].Seq != 2 || s[2].Type != "finished" || s[3].Type != "removed" {
		t.Fatalf("initial events: %+v", s)
	}
	if e := s[4]; e.Method != "event" || e.Type != "created" || e.Terminal != "t2" || e.Data.Labels["herdr.bot.kind"] != "chat" {
		t.Fatalf("created: %+v", e)
	}
	if e := s[9]; e.Type != "status" || e.Data.Status == nil || e.Data.Status.App != "m0" || e.Data.Status.State != "done" {
		t.Fatalf("status: %+v", e)
	}
	if e := s[10]; e.Type != "turn" || e.Data.Turn != 1 || e.Data.State != "done" || e.Data.Status != nil || e.Seq != 10 {
		t.Fatalf("turn: %+v", e)
	}
	if s[14].Data.Status == nil || s[14].Data.Status.Kind != "question" || s[15].Data.State != "blocked" || s[15].Data.Turn != 2 {
		t.Fatalf("blocked: %+v", s[14:])
	}
}

func TestSnapshotsAndLoss(t *testing.T) {
	s := replay(t, fixture(t, "restart.jsonl"))
	if len(s) != 4 || s[0].Method != "snapshot" || s[0].Seq != 0 || s[0].Terminals[0].Turn != 3 || s[2].Data.Turn != 4 {
		t.Fatalf("restart: %+v", s)
	}
	s = replay(t, fixture(t, "lag.jsonl"))
	if len(s) != 4 || s[3].Method != "missed" || s[3].Seq != 4176 || len(s[3].Terminals) != 1 {
		t.Fatalf("missed: %+v", s)
	}
	if term := s[3].Terminals[0]; term.Address != "t2" || term.CWD != "/work/house" || term.Turn != 10 || term.Status == nil || term.Status.State != "done" {
		t.Fatalf("missed terminal: %+v", term)
	}
	s = replay(t, fixture(t, "shell.jsonl"))
	if len(s) != 6 || s[1].Type != "status" || s[1].Data.Status != nil || s[2].Type != "lost" ||
		s[5].Type != "restarted" || s[5].Data.Status != nil || s[5].Data.Labels["herdr.bot"] != "demo" ||
		!slices.Equal(s[5].Data.Argv, []string{"/bin/zsh", "-l"}) {
		t.Fatalf("shell: %+v", s)
	}
}

func TestEventsLargeAndTruncated(t *testing.T) {
	input := `{"channel":null,"seq":0,"terminals":[{"address":"box/t7","title":"` + strings.Repeat("x", 1<<17) + `"}]}`
	if got := replay(t, input); len(got) != 1 || got[0].Terminals[0].Address != "box/t7" {
		t.Fatalf("snapshot: %+v", got)
	}
	out := make(chan Event, 1)
	if err := reply(t, input[:100], "events", "--json").Events(t.Context(), out); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated: %v", err)
	}
}

func TestEventsCancel(t *testing.T) {
	for _, tc := range []struct{ name, next string }{
		{"reading", `{"jsonrpc":`},
		{"sending", `{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":2}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeHC(t, `printf '{"channel":null,"seq":%s,"terminals":[]}\n' "$$"
printf '%s' '`+tc.next+`'
exec /bin/sleep 30`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := make(chan Event)
			done := make(chan error, 1)
			go func() { done <- (Client{}).Events(ctx, out) }()
			var pid int
			select {
			case first := <-out:
				pid = int(first.Seq)
				if pid <= 0 || syscall.Kill(pid, 0) != nil {
					t.Fatalf("no running hc for snapshot %+v", first)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("missing snapshot")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
					t.Fatalf("cancel: %v, hc pid %d", err, pid)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("events did not stop")
			}
		})
	}
}
