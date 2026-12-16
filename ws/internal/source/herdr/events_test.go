package herdr

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"herdr-tools/ws/internal/hcx"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../hcx/testdata", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func replay(t *testing.T, input string) []Update {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := strings.NewReader(input)
	client := hcx.Client{Run: func(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
		return read(stream)
	}}
	out := make(chan Update)
	go Watch(ctx, client, out)
	var updates []Update
	for u := range out {
		if u.Err != nil {
			if u.Err != io.EOF {
				t.Fatal(u.Err)
			}
			cancel()
			continue
		}
		updates = append(updates, u)
	}
	if len(updates) == 0 {
		t.Fatal("missing snapshot")
	}
	return updates
}

func collect(t *testing.T, last map[string]State, updates []Update, want ...Candidate) map[string]State {
	t.Helper()
	var got []Candidate
	for _, u := range updates {
		prev := maps.Clone(last)
		next, events := u.Reconcile(last)
		if !maps.Equal(last, prev) {
			t.Fatal("modified saved state")
		}
		if u.Type == "status" && len(events) != 0 {
			t.Fatalf("status triggered %v", events)
		}
		last = next
		got = append(got, events...)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	return last
}

func TestStream(t *testing.T) {
	s := replay(t, fixture(t, "s1")+`
{"method":"event","params":{"seq":15,"terminal":"t2","type":"status","data":{"status":{"app":"m0","state":"blocked"}}}}
{"method":"event","params":{"seq":16,"terminal":"t2","type":"status","data":{"status":{"app":"m0","state":"working"}}}}
{"method":"event","params":{"seq":17,"terminal":"t2","type":"status","data":{"status":{"app":"m0","state":"blocked"}}}}
{"method":"event","params":{"seq":18,"terminal":"t2","type":"turn","data":{"turn":3,"state":"blocked"}}}`)
	last := collect(t, nil, s,
		Candidate{"herdr:t2:1:done", "herdr.agent_done", "t2", "m0", "/work/house", "", 1797092434250},
		Candidate{"herdr:t2:2:blocked", "herdr.agent_blocked", "t2", "m0", "/work/house", "", 1797092445752},
		Candidate{"herdr:t2:3:blocked", "herdr.agent_blocked", "t2", "m0", "/work/house", "", 0})
	if s[0].Terminals["t1"].State != "live" || s[1].Terminals["t1"].State != "finished" ||
		len(s[2].Terminals) != 0 || len(last) != 1 || last["t2"] != (State{3, "blocked"}) {
		t.Fatalf("stream: %+v, last: %v", s, last)
	}
	restart := replay(t, fixture(t, "restart"))
	if restart[0].Terminals["t2"].StatusMS != 1797092446087 || restart[2].Terminals["t2"].StatusMS != 1797092446610 {
		t.Fatal("lost status time across snapshot, status and turn")
	}
	last = collect(t, last, restart, Candidate{"herdr:t2:4:done", "herdr.agent_done", "t2", "m0", "/work/house", "", 1797092446610})
	if last["t2"] != (State{4, "idle"}) {
		t.Fatal(last)
	}
}

func TestSnapshots(t *testing.T) {
	lag := replay(t, fixture(t, "lag"))
	if len(lag) != 2 || lag[1].Type != "missed" {
		t.Fatalf("lag: %+v", lag)
	}
	last := collect(t, nil, lag)
	if last["t2"] != (State{10, "done"}) {
		t.Fatal(last)
	}
	for _, u := range lag {
		prev := map[string]State{"t2": {3, "working"}}
		collect(t, prev, []Update{u, u}, Candidate{"herdr:t2:10:done", "herdr.agent_done", "t2", "m0", "/work/house", "", 1797092518425})
	}
	s := replay(t, fixture(t, "shell"))
	collect(t, last, s)
	if s[2].Type != "lost" || s[2].Terminals["t2"].State != "live" || s[3].Terminals["t4"].State != "live" {
		t.Fatalf("lost: %+v", s[2:4])
	}
	end := s[len(s)-1].Terminals
	if s[1].Terminals["t2"].Status != nil || end["t2"].Turn != 10 || end["t4"].Labels["herdr.bot"] != "demo" ||
		end["t4"].State != "live" || !slices.Equal(end["t4"].Argv, []string{"/bin/zsh", "-l"}) {
		t.Fatalf("shell: %+v", s)
	}
}

func TestSavedBlocked(t *testing.T) {
	s := replay(t, `{"seq":0,"terminals":[{"address":"t1","cwd":"/work","turn":2,"status":{"app":"codex","state":"blocked"}}]}
	{"method":"missed","params":{"seq":50,"terminals":[{"address":"t1","cwd":"/work","turn":3,"status":{"app":"codex","state":"blocked"}}]}}`)
	last := map[string]State{"t1": {2, "blocked"}}
	collect(t, last, s, Candidate{"herdr:t1:3:blocked", "herdr.agent_blocked", "t1", "codex", "/work", "", 0})
}

func TestAncestors(t *testing.T) {
	s := replay(t, `{"seq":10,"terminals":[
		{"address":"t1","parent":"gone","labels":{"herdr.bot":"uuid","herdr.bot.kind":"chat"},"turn":2,"status":{"state":"done"}},
		{"address":"t2","parent":"t1"},
		{"address":"t3","parent":"t2","cwd":"/work","turn":7,"status":{"state":"error","app":"codex"}},
		{"address":"t4","parent":"gone","turn":2,"status":{"state":"done"}},
		{"address":"t5","parent":"t4","turn":2,"status":{"state":"blocked"}},
		{"address":"t6","labels":{"herdr.bots":"daemon"},"turn":2,"status":{"state":"done"}},
		{"address":"t7","labels":{"herdr.bot":"other","herdr.bot.kind":"run"},"turn":2,"status":{"state":"error"}},
		{"address":"t8","labels":{"herdr.bot.worker":"worker"},"turn":1,"status":{"state":"done"}},
		{"address":"t8a","parent":"t8"},
		{"address":"t9","parent":"t8a","turn":2,"status":{"state":"blocked"}},
		{"address":"box/t8","turn":2,"status":{"state":"done"}}
	]}
	{"method":"event","params":{"seq":11,"terminal":"box/t8","type":"turn","data":{"turn":3,"state":"blocked"}}}
	{"method":"event","params":{"seq":12,"terminal":"box/t9","type":"created","data":{"address":"box/t9"}}}
	{"method":"event","params":{"seq":13,"terminal":"t3","type":"foreground","data":{"cwd":"/moved"}}}
	{"method":"event","params":{"seq":14,"terminal":"t3","type":"status","data":{"status":{"state":"blocked","app":"codex"}}}}
	{"method":"event","params":{"seq":15,"terminal":"t3","type":"turn","data":{"turn":8,"state":"blocked"}}}
	{"method":"event","params":{"seq":16,"terminal":"t2","type":"labels","data":{"labels":{"herdr.bot":"nearest"}}}}
	{"method":"event","params":{"seq":17,"terminal":"t3","type":"turn","data":{"turn":9,"state":"done"}}}`)
	if len(s[0].Terminals) != 10 || len(s[len(s)-1].Terminals) != 10 {
		t.Fatalf("terminals: %+v", s)
	}
	prev := make(map[string]State)
	for addr := range s[0].Terminals {
		prev[addr] = State{1, "idle"}
	}
	collect(t, prev, s,
		Candidate{"herdr:t3:7:error", "herdr.agent_error", "t3", "codex", "/work", "uuid", 0},
		Candidate{"herdr:t8:1:done", "herdr.agent_done", "t8", "", "", "worker", 0},
		Candidate{"herdr:t9:2:blocked", "herdr.agent_blocked", "t9", "", "", "worker", 0},
		Candidate{"herdr:t3:8:blocked", "herdr.agent_blocked", "t3", "codex", "/work", "uuid", 0},
		Candidate{"herdr:t3:9:done", "herdr.agent_done", "t3", "codex", "/work", "nearest", 0})
}
