package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
)

type chatAdapter struct {
	diagnosis   atomic.Pointer[agent.Diagnosis]
	probes      atomic.Int32
	launches    chan *chatCLI
	history     atomic.Pointer[agent.HistoryPage]
	starting    chan struct{}
	blockAnswer bool
	capable     atomic.Bool
	lost, deaf  atomic.Bool
	refuse      atomic.Pointer[string]
}

func (a *chatAdapter) Probe(_ context.Context, l agent.Launch) agent.Diagnosis {
	a.probes.Add(1)
	if key := a.refuse.Load(); key != nil && *key == l.Profile.Agent {
		return agent.Diagnosis{Stage: "account", Code: "signed_out", Message: "sign in"}
	}
	if d := a.diagnosis.Load(); d != nil {
		return *d
	}
	return agent.Diagnosis{Stage: "ready", Login: "not_required"}
}

func (a *chatAdapter) Start(ctx context.Context, l agent.Launch) (agent.Process, error) {
	if l.Resume.ID != "" && a.lost.Load() {
		return nil, &agent.Diagnosis{Stage: "open", Code: "resume_failed", Message: "no such session"}
	}
	p := &chatCLI{Launch: l, adapter: a, ctx: ctx, events: make(chan agent.ChatEvent, 64), inputs: make(chan agent.Input, 4),
		added: make(chan [2]string, 4), answers: make(chan string, 4), interrupt: make(chan string, 4), exit: make(chan struct{}), closed: make(chan struct{})}
	p.session = l.Resume
	if p.session.ID == "" {
		p.session = agent.SessionRef{Agent: l.Profile.Agent, ID: "s-" + l.ConversationID, Provider: "local"}
	}
	opened := agent.ChatEvent{Kind: agent.Opened, Actual: l.Profile}
	if a.capable.Load() {
		opened.Diagnosis = &agent.Diagnosis{Stage: "ready", Capabilities: []string{"image", "add"}}
	}
	p.emit(opened)
	a.launches <- p
	if a.starting != nil {
		select {
		case <-a.starting:
		case <-ctx.Done():
			p.finish()
			return nil, ctx.Err()
		}
	}
	return p, nil
}

type chatCLI struct {
	agent.Launch
	adapter              *chatAdapter
	session              agent.SessionRef
	ctx                  context.Context
	events               chan agent.ChatEvent
	inputs               chan agent.Input
	answers, interrupt   chan string
	added                chan [2]string
	exit, closed         chan struct{}
	once                 sync.Once
	hang, stopped, group atomic.Bool
}

func (p *chatCLI) emit(e agent.ChatEvent) {
	e.Session = p.session
	p.events <- e
}

func (p *chatCLI) accept(id string) { p.emit(agent.ChatEvent{Kind: agent.Accepted, NativeTurn: id}) }
func (p *chatCLI) complete(id, text string) {
	p.emit(agent.ChatEvent{Kind: agent.Completed, NativeTurn: id, Text: text})
}
func (p *chatCLI) ask(id string) {
	p.emit(agent.ChatEvent{Kind: agent.Question, QuestionID: "q", NativeTurn: id, Questions: []agent.QuestionField{
		{ID: "a", Question: "Which?", Options: []agent.QuestionOption{{Label: "A"}, {Label: "B"}}},
		{ID: "secret", IsSecret: true, IsOther: true},
	}})
}
func (p *chatCLI) Events() <-chan agent.ChatEvent { return p.events }
func (p *chatCLI) History(ctx context.Context, ref agent.SessionRef, turn, cursor string) (agent.HistoryPage, error) {
	if h := p.adapter.history.Load(); h != nil {
		return *h, nil
	}
	return agent.HistoryPage{}, errors.New("no history")
}
func (p *chatCLI) Send(in agent.Input) error { p.inputs <- in; return nil }
func (p *chatCLI) Add(_ context.Context, id string, in agent.Input) error {
	p.added <- [2]string{id, in.Message}
	if p.adapter.deaf.Load() {
		return agent.ErrNotTaken
	}
	return nil
}
func (p *chatCLI) Answer(id string, answers map[string][]string) error {
	p.answers <- id
	if p.adapter.blockAnswer {
		<-p.exit
		return errors.New("closed input")
	}
	return nil
}
func (p *chatCLI) Interrupt(turn string) error { p.interrupt <- turn; return nil }
func (p *chatCLI) finish()                     { p.once.Do(func() { close(p.exit) }) }
func (p *chatCLI) CloseInput() error {
	if !p.hang.Load() {
		p.finish()
	}
	return nil
}
func (p *chatCLI) CloseReaders() error { close(p.closed); return nil }
func (p *chatCLI) Wait() agent.Exit    { <-p.exit; return agent.Exit{GroupAlive: p.group.Load()} }
func (p *chatCLI) StopGroup() error {
	p.stopped.Store(true)
	p.group.Store(false)
	p.finish()
	return nil
}

type chatRig struct {
	*testing.T
	bot.Bot
	Config
	adapter *chatAdapter
	cancel  context.CancelFunc
	done    chan error
	offset  atomic.Int64
}

func mustChat(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func take[T any](t testing.TB, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(25 * time.Second):
		t.Fatal("timed out waiting for chat")
	}
	return *new(T)
}

func newChatRig(t *testing.T, consent bot.Consent) *chatRig {
	t.Helper()
	root := testRoot(t)
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", root+":/bin:/usr/bin")
	mustChat(t, os.WriteFile(filepath.Join(root, "caffeinate"), []byte("#!/bin/sh\nexec /bin/sleep 90\n"), 0700))
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	a := &chatAdapter{launches: make(chan *chatCLI, 32)}
	agent.Registry = slices.Clone(before)
	for i, s := range agent.Registry {
		if s.Key == "codex" || s.Key == "claude" {
			agent.Registry[i].Chat = a
		}
	}
	b, err := bot.New(t.Context(), root, "demo", "Demo", "", agent.Profile{Agent: "codex"}, consent)
	mustChat(t, err)
	b, err = b.Set(bot.Change{Tidy: new(false)})
	mustChat(t, err)
	exe, err := os.Executable()
	mustChat(t, err)
	r := &chatRig{T: t, Bot: b, adapter: a}
	r.Config = Config{Root: root, Link: exe, Now: func() time.Time { return time.Now().Add(time.Duration(r.offset.Load())) },
		HC: hcx.Client{Run: func(ctx context.Context, _ io.Reader, _ func(io.Reader) error, args ...string) error {
			if args[0] != "events" {
				t.Errorf("unexpected hc command: %v", args)
			}
			<-ctx.Done()
			return ctx.Err()
		}}, fetch: func(context.Context, string) limits.Report { return limits.Report{} }}
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := os.ReadFile(filepath.Join(root, "state/log/daemon.log"))
			t.Logf("daemon %.700s, state %+v", log, r.stateFile().Conversations)
		}
	})
	t.Cleanup(r.shutdown)
	return r
}

func (r *chatRig) start() {
	r.Helper()
	var ctx context.Context
	ctx, r.cancel = context.WithCancel(r.Context())
	r.done = make(chan error, 1)
	go func() { _, err := r.Serve(ctx); r.done <- err }()
}
func (r *chatRig) shutdown() {
	r.Helper()
	if r.cancel == nil {
		return
	}
	r.cancel()
	r.cancel = nil
	mustChat(r.T, take(r.T, r.done))
}

func (r *chatRig) stateFile() state {
	var s state
	data, _ := os.ReadFile(filepath.Join(r.State, "state.json"))
	json.Unmarshal(data, &s)
	return s
}
func (r *chatRig) view(want func(chatSnapshot) bool) chatSnapshot {
	r.Helper()
	var data []byte
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		id := r.stateFile().MainConversation
		data, _ = os.ReadFile(filepath.Join(r.Root, "state/pub", "chat-"+r.ID+"-"+id+".json"))
		var v chatSnapshot
		if json.Unmarshal(data, &v) == nil && want(v) {
			if len(data) >= 1<<20 || v.Revision == "" || v.Through == "" || v.Bot != r.ID {
				r.Fatalf("invalid snapshot %.600s", data)
			}
			return v
		}
	}
	log, _ := os.ReadFile(filepath.Join(r.Root, "state/log/daemon.log"))
	r.Fatalf("missing snapshot, last %.700s, log %.600s", data, log)
	return chatSnapshot{}
}
func (r *chatRig) phase(want string) chatSnapshot {
	r.Helper()
	return r.view(func(v chatSnapshot) bool { return v.State == want })
}
func (r *chatRig) next() (*chatCLI, agent.Input) {
	r.Helper()
	p := take(r.T, r.adapter.launches)
	if p.HistoryOnly {
		r.Fatal("unexpected history")
	}
	return p, take(r.T, p.inputs)
}
func (r *chatRig) enqueue(text, key string) botrun.Run {
	r.Helper()
	req := botrun.Request{Bot: r.ID, Profile: r.Agent, Conversation: r.stateFile().MainConversation, Via: "panel", Text: text, MessageID: key, Now: r.Now()}
	run := req.Queue().Run
	id, _, err := botrun.Enqueue(r.Context(), r.Bot, run)
	mustChat(r.T, err)
	if id != run.ID {
		r.Fatal(id, run.ID)
	}
	mustChat(r.T, Wake(r.Context(), r.Root))
	return run
}
func (r *chatRig) events() []botjournal.Event {
	r.Helper()
	rows, _, err := botjournal.Read(r.State, botjournal.Position{}, func(err error) { r.Error(err) })
	mustChat(r.T, err)
	return rows
}
func (r *chatRig) count(kind string) int {
	n := 0
	for _, e := range r.events() {
		if e.Event == kind {
			n++
		}
	}
	return n
}

func (r *chatRig) welcome() {
	r.Helper()
	r.start()
	r.phase("running")
	p, in := r.next()
	if !strings.Contains(in.Message, "job: start") || !strings.Contains(in.Context, "greet your owner") {
		r.Fatal(in)
	}
	p.accept("hello")
	p.complete("hello", "Hello")
	r.phase("idle")
}

func TestServeChatAccess(t *testing.T) {
	r := newChatRig(t, bot.NoLaunch)
	r.start()
	v := r.phase("error")
	if v.Diagnosis.Code != "trust" || v.Diagnosis.Trusted || r.adapter.probes.Load() != 0 || len(r.adapter.launches) > 0 {
		t.Fatal(v)
	}
	info, err := os.Stat(filepath.Join(r.Root, "state/daemon.sock"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	r.adapter.diagnosis.Store(&agent.Diagnosis{Stage: "cli", Code: "not_installed", Message: "missing"})
	r.Bot, err = r.ConfirmTrust()
	mustChat(t, err)
	r.view(func(v chatSnapshot) bool { return v.Diagnosis.Code == "not_installed" })
	r.adapter.diagnosis.Store(&agent.Diagnosis{Stage: "account", Code: "signed_out", Message: "sign in"})
	mustChat(t, Wake(t.Context(), r.Root))
	if v := r.phase("waiting_login"); v.Diagnosis.Code != "signed_out" || len(r.adapter.launches) != 0 {
		t.Fatal(v)
	}
	checked := r.adapter.probes.Load()
	for range 3 {
		mustChat(t, Ping(t.Context(), r.Root))
	}
	time.Sleep(100 * time.Millisecond)
	if r.adapter.probes.Load() != checked {
		t.Fatal("ping retried login")
	}
	mustChat(t, Wake(t.Context(), r.Root))
	r.view(func(v chatSnapshot) bool { return v.State == "waiting_login" && r.adapter.probes.Load() > checked })
	if len(r.adapter.launches) > 0 || r.count("message") != 0 {
		t.Fatal("started before login")
	}
	r.adapter.diagnosis.Store(nil)
	p, in := r.next()
	if !strings.Contains(in.Message, "job: start") {
		t.Fatal(in)
	}
	p.accept("1")
	p.complete("1", "Hello")
	done := r.phase("idle")
	r.shutdown()
	r.start()
	r.view(func(s chatSnapshot) bool {
		return s.Revision != done.Revision && s.State == "idle" && s.Status == "done"
	})
	r.shutdown()
	if !errors.Is(Wake(t.Context(), r.Root), ErrUnavailable) {
		t.Fatal("wake succeeded after shutdown")
	}
	if r.count("conversation_created") != 1 || r.count("message") != 1 || r.count("final") != 1 || len(r.adapter.launches) != 0 {
		t.Fatal(r.events())
	}
}

func TestServeChatFirstMessage(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.adapter.starting = make(chan struct{})
	r.start()
	welcome := take(t, r.adapter.launches)
	const question = "Что ты умеешь?"
	run := r.enqueue(question, "first")
	r.enqueue(question, "first")
	close(r.adapter.starting)
	p, in := r.next()
	if p.RunID != run.ID || !strings.Contains(in.Message, question) || strings.Contains(in.Context, "greet your owner") ||
		!strings.Contains(in.Context, "Address the owner's request first") || strings.Contains(in.Context, "Finish with") || len(welcome.inputs) != 0 {
		t.Fatal(in)
	}
	p.accept("1")
	p.complete("1", "OK")
	r.phase("idle")
	if r.count("intent") != 1 || r.count("accepted") != 1 || len(r.adapter.launches) > 0 || !r.stateFile().Introduced {
		t.Fatal(r.events())
	}
}

func TestChatSetupSources(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	turn := chatTurn{batch: batch{Bot: r.Bot, Config: r.Config}, conversation: botjournal.Conversation{ID: "main"}}
	ready := make(chan inputResult, 1)
	for _, run := range []botrun.Run{
		{Source: "job", Prompt: "start\nWelcome"},
		{Source: "worker", Item: 1},
		{Source: "schedule"},
		{Source: "event"},
		{Source: "owner", Interruption: botrun.Interruption{Turn: "previous"}},
	} {
		turn.run = run
		turn.prepare(t.Context(), ready)
		in := <-ready
		mustChat(t, in.err)
		if run.Source == "job" {
			if !strings.Contains(in.text, "greet your owner") || !strings.Contains(in.text, "ask what to work on first") {
				t.Error(in.text)
			}
		} else if strings.Contains(in.text, "greet your owner") || strings.Contains(in.text, "set -setup") {
			t.Errorf("%s received setup instructions: %s", run.Source, in.text)
		}
	}
}

func TestChatWarningsAndProfile(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.start()
	for _, id := range []string{"first", "second"} {
		if id == "second" {
			r.enqueue("again", id)
		}
		p, _ := r.next()
		p.emit(agent.ChatEvent{Kind: agent.Warning, Text: "project settings disabled"})
		p.emit(agent.ChatEvent{Kind: agent.Accepted, NativeTurn: id, Actual: agent.Profile{Agent: "codex", Model: "m", Effort: "high"}})
		p.emit(agent.ChatEvent{Kind: agent.Warning, NativeTurn: id, Text: "during turn"})
		p.complete(id, "ok")
		v := r.phase("idle")
		if n := r.count("warning"); n != 1 || v.Warning != "" {
			t.Errorf("%s: %d journal warnings, footer %q", id, n, v.Warning)
		}
		if v.ActualProfile.Model != "m" || v.ActualProfile.Effort != "high" || !slices.Contains(v.Diagnosis.Warnings, "project settings disabled") {
			t.Errorf("missing profile or startup diagnostics: %+v", v)
		}
		if id == "first" {
			r.shutdown()
			r.start()
			r.view(func(s chatSnapshot) bool { return s.Revision != v.Revision && s.State == "idle" })
		}
	}
}

func TestServeChatExchange(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	memory := filepath.Join(r.Home, "MEMORY.md")
	mustChat(t, os.WriteFile(memory, []byte("owner edit"), 0600))
	// Place the input just after the 2 s poll, while the next one is still far away.
	after := r.Now().Add(30 * time.Second)
	r.offset.Store(int64(time.Minute))
	r.view(func(v chatSnapshot) bool {
		var s struct{ Daemon struct{ TickAt time.Time } }
		data, _ := os.ReadFile(filepath.Join(r.Root, "state/pub/status.json"))
		return json.Unmarshal(data, &s) == nil && s.Daemon.TickAt.After(after)
	})
	time.Sleep(100 * time.Millisecond)
	at := time.Now()
	msg := r.enqueue("Work", "m")
	r.view(func(v chatSnapshot) bool { return v.Run == msg.ID && v.State == "running" })
	if elapsed := time.Since(at); elapsed > 1500*time.Millisecond {
		t.Fatalf("wake took %s", elapsed)
	}
	p, in := r.next()
	if p.NativeTurn != "hello" || !strings.Contains(in.Context, "owner edit") {
		t.Fatal(in)
	}
	mustChat(t, os.WriteFile(memory, []byte("bot edit"), 0600))
	p.accept("1")
	for range 100 {
		p.emit(agent.ChatEvent{Kind: agent.TextDelta, NativeTurn: "1", ItemID: "answer", Text: "Я"})
	}
	tail := r.view(func(v chatSnapshot) bool { return v.Tail != nil && v.Tail.Text != nil && len(*v.Tail.Text) == 200 })
	if !tail.CanStop || tail.Run != p.RunID || r.count("text") != 0 {
		t.Fatal(tail)
	}
	p.ask("1")
	q := r.phase("question")
	if len(q.Questions) != 1 || q.MessageID != msg.MessageID || q.Diagnosis.Code != "" {
		t.Fatal(q)
	}
	addr := botrun.Address{Bot: q.Bot, Conversation: q.Conversation, Run: q.Run, Attempt: q.Attempt}
	answer := func(a botrun.Address, v string) error {
		return Answer(t.Context(), r.Root, a, "q", map[string][]string{"a": {v}, "secret": {"dont-log"}})
	}
	foreign := addr
	foreign.Attempt++
	if !errors.Is(answer(foreign, "A"), ErrStale) || !errors.Is(answer(addr, "C"), ErrInvalidAnswers) {
		t.Fatal("invalid answer")
	}
	wrong := addr
	wrong.Conversation = "another"
	if !errors.Is(answer(wrong, "A"), ErrStale) || !errors.Is(Stop(t.Context(), r.Root, wrong), ErrStale) {
		t.Fatal("wrong conversation")
	}
	mustChat(t, answer(addr, "A"))
	if take(t, p.answers) != "q" || !errors.Is(answer(addr, "A"), ErrStale) {
		t.Fatal("repeat")
	}
	p.emit(agent.ChatEvent{Kind: agent.Resolved, QuestionID: "q"})
	p.emit(agent.ChatEvent{Kind: agent.Compacted})
	p.hang.Store(true)
	p.complete("1", "result")
	final := r.phase("draining")
	if final.Status != "done" || final.CanStop || len(final.Questions) > 0 || !errors.Is(Stop(t.Context(), r.Root, addr), ErrStale) {
		t.Fatal(final)
	}
	next := r.enqueue("more", "m2")
	r.view(func(v chatSnapshot) bool { return v.State == "draining" && v.Queued == 1 })
	if len(r.adapter.launches) != 0 {
		t.Fatal("overlapped groups")
	}
	p.finish()
	second, in := r.next()
	if second.RunID != next.ID || !strings.Contains(in.Context, "bot edit") {
		t.Fatal(in)
	}
	if !errors.Is(answer(addr, "A"), ErrStale) {
		t.Fatal("late")
	}
	second.accept("2")
	second.emit(agent.ChatEvent{Kind: agent.Compacted})
	second.complete("2", "ok")
	r.phase("idle")
	if r.count("question_answered") != 1 || r.count("question_closed") != 1 || r.count("text") != 1 || r.count("final") != 3 {
		t.Fatal(r.events())
	}
	for _, key := range []string{"after-compaction", "unchanged"} {
		r.enqueue("next", key)
		proc, input := r.next()
		if (input.Context != "") != (key == "after-compaction") {
			t.Fatalf("%s context %q", key, input.Context)
		}
		proc.accept(key)
		proc.complete(key, "ok")
		r.phase("idle")
	}
	data, err := json.Marshal(r.events())
	if err != nil || strings.Contains(string(data), "dont-log") {
		t.Fatal(err, "secret answer persisted")
	}
	log, err := bothist.List(t.Context(), r.Paths, 2)
	if err != nil || len(log) != 2 || log[0].Author != "bot" || log[0].Run != msg.ID || log[1].Author != "owner" {
		t.Fatal(log, err)
	}
}

func (p *chatCLI) address() botrun.Address {
	return botrun.Address{Bot: p.BotID, Conversation: p.ConversationID, Run: p.RunID, Attempt: p.Attempt}
}

func (r *chatRig) run(id string) botrun.Run {
	r.Helper()
	v, err := botrun.Load(r.Root, id)
	mustChat(r.T, err)
	return v
}

func TestServeChatUnsupported(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	for i, s := range agent.Registry {
		if s.Key == "codex" {
			agent.Registry[i].Chat = nil
		}
	}
	r.start()
	v := r.phase("error")
	if v.Diagnosis.Code != "unsupported" || r.count("message") != 0 || v.Diagnosis.Action == "" {
		t.Fatal(v)
	}
}

func TestServeChatStop(t *testing.T) {
	for _, phase := range []string{"preparing", "intent", "question", "answered", "race", "timeout", "hung"} {
		t.Run(phase, func(t *testing.T) {
			r := newChatRig(t, bot.TrustHome)
			if phase == "preparing" {
				r.adapter.starting = make(chan struct{})
			}
			r.start()
			p := take(t, r.adapter.launches)
			if phase != "preparing" {
				take(t, p.inputs)
			}
			switch phase {
			case "question", "answered", "race", "timeout", "hung":
				p.accept("one")
				p.ask("one")
				r.phase("question")
			}
			stop := func() error { return Stop(t.Context(), r.Root, p.address()) }
			answer := func() error {
				return Answer(t.Context(), r.Root, p.address(), "q", map[string][]string{"a": {"A"}, "secret": {"password"}})
			}
			if phase == "answered" {
				mustChat(t, answer())
				take(t, p.answers)
			}
			if phase == "hung" {
				p.hang.Store(true)
			}
			before := time.Now()
			if phase == "timeout" {
				r.offset.Store(int64(30 * time.Minute))
			} else if phase == "race" {
				result := make(chan error, 1)
				go func() { result <- answer() }()
				mustChat(t, stop())
				err := take(t, result)
				if err != nil && !errors.Is(err, ErrStale) {
					t.Fatal(err)
				}
				if err == nil && take(t, p.answers) != "q" {
					t.Fatal("missing answer")
				}
			} else {
				mustChat(t, stop())
			}
			if phase == "preparing" {
				v := r.phase("idle")
				if v.Status != "canceled" || r.count("intent") != 0 || len(p.inputs) != 0 || r.stateFile().Introduced {
					t.Fatal(v)
				}
				return
			}
			v := r.phase("stopping")
			if v.CanStop || len(v.Questions) != 0 || !errors.Is(answer(), ErrStale) || !errors.Is(stop(), ErrStale) {
				t.Fatal(v)
			}
			if phase != "intent" && r.count("question_closed") != 1 {
				t.Fatal("Stop left a live question", r.events())
			}
			if phase == "intent" {
				if len(p.interrupt) != 0 {
					t.Fatal("interrupt before receipt")
				}
				p.accept("one")
			}
			if id := take(t, p.interrupt); id != "one" {
				t.Fatal(id)
			}
			if phase == "hung" {
				take(t, p.exit)
				if !p.stopped.Load() || time.Since(before) > 6500*time.Millisecond || time.Since(before) < 4800*time.Millisecond {
					t.Fatal("stop deadline", time.Since(before))
				}
				v = r.phase("error")
				if v.Diagnosis.Code != "interrupted" {
					t.Fatal(v)
				}
			} else {
				want := "canceled"
				if phase == "answered" {
					p.complete("one", "won")
					want = "done"
				} else {
					p.emit(agent.ChatEvent{Kind: agent.Interrupted, NativeTurn: "one"})
				}
				state := "idle"
				if phase == "timeout" {
					state, want = "error", "timeout"
				}
				v = r.view(func(s chatSnapshot) bool { return s.State == "idle" || s.State == "error" })
				if v.State != state || v.Status != want || want == "done" && r.run(p.RunID).Result.Text != "won" {
					t.Fatal(v)
				}
			}
			if r.count("stop_requested") != 1 || r.count("final") != 1 || len(p.interrupt) != 0 || len(p.answers) != 0 {
				t.Fatal(r.events())
			}
		})
	}
}

func TestServeChatDraining(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	_, _, err := botrun.Enqueue(t.Context(), r.Bot, botrun.Request{Bot: r.ID, Conversation: r.stateFile().MainConversation, Profile: r.Agent, Via: "panel", UUID: bot.UUID(), Text: "work", Now: r.Now()}.Queue().Run)
	check(t, err)
	check(t, Wake(t.Context(), r.Root))
	p, _ := r.next()
	p.group.Store(true)
	p.accept("msg")
	p.complete("msg", "done")
	v := r.phase("draining")
	before := time.Now()
	next := r.enqueue("next", "id")
	take(t, p.exit)
	r.view(func(s chatSnapshot) bool { return s.Queued == 1 && s.State == "draining" })
	r.view(func(v chatSnapshot) bool {
		cards, err := botrun.ReadInbox(t.Context(), r.Root, func(e error) { t.Error(e) })
		return err == nil && len(cards) == 1 && v.State == "draining"
	})
	r.inbox(p.RunID)
	if v.Status != "done" || len(r.adapter.launches) > 0 {
		t.Fatal(v)
	}
	proc := take(t, r.adapter.launches)
	if !p.stopped.Load() || time.Since(before) < 4500*time.Millisecond || time.Since(before) > 8*time.Second || proc.RunID != next.ID {
		t.Fatal(p.stopped.Load(), time.Since(before))
	}
	if r.run(p.RunID).Status != "done" || r.count("warning") != 1 {
		t.Fatal(r.events())
	}
}

func TestServeChatLimit(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	run := r.enqueue("unique-owner-instruction", "task")
	p, _ := r.next()
	p.accept("limit")
	reset := r.Now().Add(time.Hour)
	limit := agent.ChatEvent{Kind: agent.Failed, Diagnosis: &agent.Diagnosis{Code: "limit"}, NativeTurn: "limit", ResetAt: reset}
	p.emit(limit)
	v := r.phase("waiting_limit")
	if v.Run != run.ID || !v.ResetAt.Equal(reset) || r.run(run.ID).Attempt != 1 || len(r.adapter.launches) > 0 {
		t.Fatal(v)
	}
	r.shutdown()
	r.offset.Store(int64(time.Hour))
	r.start()
	next, in := r.next()
	if next.RunID != run.ID || next.Attempt != 2 || p.session != next.Resume || next.NativeTurn != "limit" || !strings.Contains(in.Message, "job: continue") || strings.Contains(in.Message, "unique-owner-instruction") {
		t.Fatal(next.Launch, in)
	}
	next.accept("again")
	limit.NativeTurn, limit.ResetAt = "again", time.Time{}
	next.emit(limit)
	v = r.phase("error")
	r.shutdown()
	r.offset.Store(int64(3 * time.Hour))
	r.start()
	r.view(func(s chatSnapshot) bool { return s.State == "error" && s.Revision != v.Revision })
	if got := r.run(run.ID); got.Continuations != 1 || got.Status != "error" || !strings.Contains(got.Reason, "unknown") || len(r.adapter.launches) != 0 {
		t.Fatal(got)
	}
}

func TestServeChatParallel(t *testing.T) {
	var polls, delivered atomic.Int32
	mockSignals(t, func(ctx context.Context, method string, _ signalRequest) string {
		switch method {
		case "getUpdates":
			if polls.Add(1) == 1 {
				return `{"ok":true,"result":[` + message(7, 29, "telegram", "") + `]}`
			}
			<-ctx.Done()
		case "sendMessage":
			delivered.Add(1)
			return `{"ok":true,"result":{"message_id":30}}`
		}
		return `{"ok":true,"result":true}`
	})
	r := newChatRig(t, bot.TrustHome)
	h := &fakeHC{terms: map[string]hcx.Terminal{}}
	r.HC = hcx.Client{Run: h.run}
	now := time.Now().Truncate(time.Hour).Add(time.Minute)
	r.Now = func() time.Time { return now }
	r.welcome()
	r.enqueue("long", "one")
	main, _ := r.next()
	main.accept("one")
	main.ask("one")
	r.phase("question")

	f := fixture{T: t, Bot: r.Bot, Config: r.Config, h: h, now: now}
	f.channel("one")
	work := f.worker(f.item("").N, "claude")
	a := f.rule("parallel")
	a.Trigger, a.RunsIn, a.ResultsTo = automation.Trigger{Schedule: "hourly"}, "new", "none"
	f.rules(a)
	check(t, Wake(t.Context(), r.Root))
	other, _ := r.next()
	if other.ConversationID == main.ConversationID || !r.stateFile().Conversations[other.ConversationID].Dedicated || r.run(other.RunID).Source != "schedule" {
		t.Fatal(other.Launch)
	}
	other.accept("two")
	other.ask("two")
	r.view(func(v chatSnapshot) bool {
		var s struct{ Bots []botView }
		return json.Unmarshal(f.published(), &s) == nil && len(s.Bots) == 1 && s.Bots[0].Questions == 2 &&
			slices.Contains(s.Bots[0].QuestionChats, other.ConversationID) && slices.Contains(s.Bots[0].QuestionChats, main.ConversationID)
	})
	other.complete("two", "done")
	r.view(func(v chatSnapshot) bool {
		if v.State != "question" || v.Queued != 1 || polls.Load() < 2 || r.run(other.RunID).Status != "done" {
			return false
		}
		var s struct{ Bots []botView }
		if json.Unmarshal(f.published(), &s) != nil || len(s.Bots) != 1 || s.Bots[0].Questions != 1 || s.Bots[0].ChatState != "question" || len(s.Bots[0].Items) != 1 {
			return false
		}
		h.Lock()
		defer h.Unlock()
		return len(h.starts) == 1 && h.starts[0].Labels["herdr.bot.run"] == work.ID
	})
	main.complete("one", "done")
	tg, in := r.next()
	if tg.ConversationID != main.ConversationID || !strings.Contains(in.Message, "telegram") || r.run(tg.RunID).Via != "telegram" {
		t.Fatal(in)
	}
	tg.accept("three")
	tg.complete("three", "sent")
	r.view(func(v chatSnapshot) bool {
		return v.State == "idle" && delivered.Load() == 1 && !r.run(tg.RunID).Delivery.Pending()
	})
	r.shutdown()
	r.start()
	r.view(func(v chatSnapshot) bool { return v.State == "idle" && polls.Load() > 2 })
	if delivered.Load() != 1 || r.count("conversation_created") != 2 || r.count("final") != 4 || len(r.adapter.launches) > 0 {
		t.Fatal(delivered.Load(), r.events())
	}
}

func TestServeChatBlockedAnswer(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.adapter.blockAnswer = true
	r.start()
	p, _ := r.next()
	p.accept("one")
	p.ask("one")
	r.phase("question")
	result := make(chan error, 1)
	go func() {
		result <- Answer(t.Context(), r.Root, p.address(), "q", map[string][]string{"a": {"A"}, "secret": {"private"}})
	}()
	take(t, p.answers)
	check(t, Stop(t.Context(), r.Root, p.address()))
	take(t, p.interrupt)
	p.emit(agent.ChatEvent{Kind: agent.Interrupted, NativeTurn: "one"})
	if err := take(t, result); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if v := r.phase("idle"); v.Status != "canceled" || r.count("question_answered") != 1 || r.count("question_closed") != 1 {
		t.Fatal(v)
	}
}

func TestOwnerCanAnswerAfterThirtyMinutes(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.enqueue("long", "owner")
	p, _ := r.next()
	p.accept("long")
	p.ask("long")
	r.phase("question")
	r.offset.Store(int64(time.Hour))
	time.Sleep(300 * time.Millisecond)
	mustChat(t, Answer(t.Context(), r.Root, p.address(), "q", map[string][]string{"a": {"A"}, "secret": {"long"}}))
	take(t, p.answers)
	p.complete("long", "done")
	if v := r.phase("idle"); v.Status != "done" || r.count("stop_requested") != 0 {
		t.Fatal(v)
	}
}
