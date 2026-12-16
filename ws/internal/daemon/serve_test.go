package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/source/herdr"
)

type fakeHC struct {
	sync.Mutex
	terms       map[string]hcx.Terminal
	starts      []hcx.StartOptions
	next        int
	calls, sent []string
	refusal     error
	notStarted  bool
	onSend      func(context.Context) error
	block       string
	wait        chan struct{}
}

func (h *fakeHC) run(ctx context.Context, stdin io.Reader, read func(io.Reader) error, args ...string) error {
	if args[0] == "events" {
		h.Lock()
		body, _ := json.Marshal(map[string]any{"terminals": slices.Collect(maps.Values(h.terms))})
		h.Unlock()
		r, w := io.Pipe()
		go func() {
			w.Write(append(body, '\n'))
			<-ctx.Done()
			w.Close()
		}()
		defer r.Close()
		return read(r)
	}
	h.Lock()
	defer h.Unlock()
	h.calls = append(h.calls, args[0])
	var reply any = struct{}{}
	switch args[0] {
	case "connect":
		var req struct {
			Method string
			Params struct {
				hcx.StartOptions
				Terminal, Text, If string
			}
		}
		if err := json.NewDecoder(stdin).Decode(&req); err != nil {
			return err
		}
		if req.Method == "terminal.send" {
			if h.onSend != nil {
				h.Unlock()
				defer h.Lock()
				return h.onSend(ctx)
			}
			if h.refusal != nil {
				return h.refusal
			}
			h.sent = append(h.sent, strings.TrimPrefix(req.Params.If+" "+req.Params.Terminal+" "+req.Params.Text, " "))
			reply = map[string]any{"result": map[string]bool{"started": !h.notStarted}}
			break
		}
		o := req.Params.StartOptions
		h.starts = append(h.starts, o)
		h.next++
		t := hcx.Terminal{Address: fmt.Sprint("t", h.next), State: "live", Argv: o.Argv, Name: o.Name, Labels: o.Labels, CWD: o.CWD}
		h.terms[t.Address] = t
		reply = map[string]any{"result": t}
		if o.Name == h.block {
			h.Unlock()
			select {
			case <-h.wait:
			case <-ctx.Done():
			}
			h.Lock()
		}
	case "get":
		reply = h.terms[args[2]]
	case "wait":
	case "kill", "rm":
		delete(h.terms, args[2])
	case "interrupt":
	default:
		return fmt.Errorf("unexpected hc %q", args)
	}
	data, _ := json.Marshal(reply)
	return read(bytes.NewReader(data))
}

type fixture struct {
	*testing.T
	bot.Bot
	Config
	h            *fakeHC
	now          time.Time
	d            *server
	sent         []string
	beforeIntent func()
	adapter      *chatAdapter
}

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLocalZoneChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "localtime")
	t.Setenv("TZ", path)
	set := func(zone string) {
		data, err := os.ReadFile(filepath.Join("/usr/share/zoneinfo", zone))
		check(t, err)
		check(t, os.WriteFile(path, data, 0600))
	}
	set("UTC")
	f := setup(t, "codex")
	a := f.rule("daily")
	a.Trigger = automation.Trigger{Schedule: "daily@03:00"}
	f.rules(a)
	f.Config.Now = nil
	d := newServer(f.Config)
	for _, zone := range []string{"UTC", "Europe/Moscow"} {
		set(zone)
		rows := d.read()
		for _, p := range d.plan(rows) {
			d.finish(p, p.execute(t.Context()))
		}
		loc, err := time.LoadLocation(zone)
		check(t, err)
		_, next := (bot.Tidy{On: true}).Slots(rows[0].Now())
		at := rows[0].h.view.Next.At
		if next.In(loc).Hour() != 3 || !at.Equal(next) {
			t.Errorf("expected 03:00 in %s, got tidy %v, schedule %v", zone, next.In(loc), at.In(loc))
		}
	}
}

func TestInboxRefresh(t *testing.T) {
	f := setup(t, "codex")
	var logs bytes.Buffer
	f.d.logger = log.New(&logs, "", 0)
	path := filepath.Join(f.Root, "state/inbox.jsonl")
	check(t, os.WriteFile(path, []byte("invalid\n"), 0600))
	ctx, cancel := context.WithCancel(t.Context())
	tick := time.NewTicker(20 * time.Millisecond)
	done := make(chan struct{})
	go func() { defer close(done); f.d.loop(ctx, tick.C) }()
	defer func() { cancel(); tick.Stop(); <-done }()
	eventually(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(f.Root, "state/pub/status.json"))
		return bytes.Contains(data, []byte(`"slug":"demo"`))
	})
	time.Sleep(150 * time.Millisecond)
	check(t, botrun.Post(ctx, f.Bot, botrun.Card{ID: "msg", Bot: f.ID, Kind: "result", At: f.now}, func(error) {}))
	eventually(t, func() bool { return bytes.Contains(f.published(), []byte(`"unread":1`)) })
	check(t, botrun.Ack(ctx, f.Root, f.ID, func(error) {}, "msg"))
	eventually(t, func() bool { return bytes.Contains(f.published(), []byte(`"read":true`)) })
	cancel()
	<-done
	if n := strings.Count(logs.String(), "inbox.jsonl:1:"); n != 3 {
		t.Fatal("inbox reads", n, logs.String())
	}
}

func testRoot(t *testing.T) string {
	t.Helper()
	// Canonical reads every ancestor. macOS user temp directories can have tens of thousands of entries.
	if runtime.GOOS == "darwin" {
		t.Setenv("TMPDIR", "/tmp")
	}
	return t.TempDir()
}

func setup(t *testing.T, app string) *fixture {
	t.Helper()
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = agenttest.ChatRoles("claude", "pi")
	a := &chatAdapter{launches: make(chan *chatCLI, 64)}
	for i, s := range agent.Registry {
		if s.Chat != nil {
			agent.Registry[i].Chat = a
			agent.Registry[i].WorkerFlags = nil
		}
	}
	root := testRoot(t)
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	check(t, os.WriteFile(filepath.Join(root, "caffeinate"), []byte("#!/bin/sh\nexec /bin/sleep 120\n"), 0700))
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	check(t, os.MkdirAll(filepath.Join(root, "state/pub"), 0700))
	b, err := bot.New(t.Context(), root, "demo", "Demo", "", agent.Profile{Agent: app}, bot.TrustHome)
	check(t, err)
	b, err = b.Set(bot.Change{Tidy: new(false), Setup: new("done")})
	check(t, err)
	h := &fakeHC{terms: map[string]hcx.Terminal{}}
	exe, err := os.Executable()
	check(t, err)
	link := filepath.Join(root, "herdr-bots")
	check(t, os.Symlink(exe, link))
	f := &fixture{T: t, Bot: b, adapter: a, h: h, now: time.Now().Add(-time.Minute)}
	f.Config = Config{Root: root, Link: link, Now: func() time.Time { return f.now }, HC: hcx.Client{Run: h.run}}
	f.Config.fetch = func(context.Context, string) limits.Report { return limits.Report{} }
	p := batch{Config: f.Config, Bot: f.Bot}
	check(t, p.recoverJournal(t.Context()))
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.d = newServer(f.Config)
	f.d.homes = map[string]*home{f.ID: {attempts: map[string]*attempt{}, chats: map[string]*chatSlot{}, profile: f.Agent, access: agent.Diagnosis{Stage: "ready"}}}
	for _, app := range []string{"codex", "claude"} {
		f.d.limits[app] = botrun.Limit{Until: f.now.Add(5 * time.Minute)}
	}
}

func (f *fixture) pulse() {
	f.Helper()
	f.d.update(herdr.Update{Type: "snapshot", Terminals: maps.Clone(f.h.terms)})
	for range 12 {
		f.d.cards = f.inbox()
		work := f.d.plan(f.d.read())
		check(f.T, f.d.publishChats())
		check(f.T, f.d.publish())
		again := false
		for _, p := range work {
			for _, ref := range p.poll {
				f.d.pollPR(f.Context(), p, ref)()
				again = true
			}
			err := p.execute(f.Context())
			check(f.T, err)
			again = f.d.finish(p, err) || again
			if p.probe {
				p.h.access = agent.Diagnosis{Stage: "ready"}
				p.h.probing = false
				again = true
			}
			if p.err == nil {
				for _, turn := range p.launch {
					f.launch(turn)
					again = true
				}
			}
			if p.night != nil && p.night == f.d.night {
				draft := p.prepareNight(f.Context())
				p.night.draft = &draft
			}
		}
		if !again {
			return
		}
	}
	f.Fatal("queue did not settle")
}

func (f *fixture) status(addr, state string) {
	t := f.h.terms[addr]
	spec, _ := agent.Lookup(t.Argv[0])
	t.Status = &hcx.Status{App: spec.App, State: state}
	f.h.terms[addr] = t
}

func (f *fixture) launch(t *chatTurn) {
	f.Helper()
	if t.run.Phase == "final" {
		check(f.T, t.cleanupChat(f.Context()))
		f.d.homes[t.ID].slot(t.run.Conversation).turn = nil
		return
	}
	if t.recover {
		f.commit(t, botrun.Fact{Kind: "lost"})
		return
	}
	seg := t.conversation.CurrentSegment
	t.ref = agent.SessionRef{Agent: t.run.Agent.Agent, ID: seg.SessionID}
	if t.ref.ID == "" {
		t.ref.ID = "session-" + t.run.Conversation
	}
	if f.beforeIntent != nil {
		f.beforeIntent()
	}
	d, err := t.transition(f.Context(), botrun.Fact{Kind: "intent"})
	check(f.T, err)
	if d.Phase == "final" {
		check(f.T, t.effects(f.Context(), d))
		check(f.T, t.cleanupChat(f.Context()))
		f.d.homes[t.ID].slot(t.run.Conversation).turn = nil
		return
	}
	if !slices.Contains(d.Actions, botrun.Send) {
		f.Fatal("missing send", d)
	}
	f.sent = append(f.sent, t.run.Message())
}

func (f *fixture) commit(t *chatTurn, fact botrun.Fact) botrun.Run {
	f.Helper()
	fact.Session = t.run.Session
	d, err := t.transition(f.Context(), fact)
	check(f.T, err)
	if len(d.Actions) == 0 {
		f.Fatal("ignored fact", fact, d)
	}
	check(f.T, t.effects(f.Context(), d))
	if d.Phase == "final" {
		check(f.T, t.cleanupChat(f.Context()))
		f.d.homes[t.ID].slot(t.run.Conversation).turn = nil
	}
	return d.Run
}

func (f *fixture) accept(r botrun.Run) *chatTurn {
	f.Helper()
	t := f.d.homes[r.Bot].slot(r.Conversation).turn
	if t == nil || t.run.ID != r.ID {
		f.Fatal("missing active turn", r)
	}
	if t.run.Phase == "intent" {
		f.commit(t, botrun.Fact{Kind: "accepted", Turn: fmt.Sprintf("turn-%d-%d", t.run.Number, t.run.Attempt), ActualProfile: t.run.Agent})
	}
	return t
}

func (f *fixture) respond(r botrun.Run, text string) {
	f.Helper()
	t := f.accept(r)
	f.commit(t, botrun.Fact{Kind: "completed", Turn: t.run.Turn, Text: text})
}

func (f *fixture) occupy(busy bool) {
	s := f.d.homes[f.ID].slot(f.state().MainConversation)
	if busy {
		s.turn = &chatTurn{}
	} else {
		s.turn = nil
	}
}

func (f *fixture) queue(job string) botrun.Run {
	f.Helper()
	conversation := f.state().MainConversation
	if job == "tidy" {
		conversation = ""
	}
	r := botrun.Request{Bot: f.ID, Conversation: conversation, UUID: fmt.Sprint(len(f.runs())), Now: f.now, Via: "panel", Profile: f.Agent, Job: job, Text: "question"}.Queue().Run
	created, err := botrun.Create(f.Context(), f.Bot, r)
	check(f.T, err)
	if !created {
		f.Fatal("duplicate", r)
	}
	return r
}

func (f *fixture) runs() []botrun.Run {
	r, err := botrun.List(f.Root)
	check(f.T, err)
	return r
}

func (f *fixture) inbox() []botrun.Card {
	c, err := botrun.ReadInbox(f.Context(), f.Root, func(err error) { f.Error(err) })
	check(f.T, err)
	return c
}

func (f *fixture) load(r botrun.Run) botrun.Run {
	f.Helper()
	got, err := botrun.Load(f.Root, r.ID)
	check(f.T, err)
	return got
}

func (f *fixture) state() state {
	data, err := os.ReadFile(filepath.Join(f.State, "state.json"))
	check(f.T, err)
	var s state
	check(f.T, json.Unmarshal(data, &s))
	return s
}

func TestStopAndLock(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) { stopDaemon(t, sig) })
	}
}

func stopDaemon(t *testing.T, sig syscall.Signal) {
	f := setup(t, "codex")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	ch := make(chan error, 1)
	go func() { _, err := f.Serve(ctx); ch <- err }()
	path := filepath.Join(f.Root, "state/pub/status.json")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no status")
		}
	}
	if pid, err := f.Serve(ctx); pid != os.Getpid() || err != nil {
		t.Fatal(pid, err)
	}
	check(t, syscall.Kill(os.Getpid(), sig))
	select {
	case err := <-ch:
		check(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop")
	}
	f.Link = path
	if _, err := f.Serve(t.Context()); err == nil {
		t.Fatal("stale release")
	}
}
