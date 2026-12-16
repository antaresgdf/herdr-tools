package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (r *chatRig) message(q botrun.Request, files ...string) botrun.Run {
	r.Helper()
	q.Bot, q.Profile, q.Conversation, q.Via, q.Now = r.ID, r.Agent, r.stateFile().MainConversation, "panel", r.Now()
	run := q.Queue().Run
	_, _, err := botrun.Enqueue(r.Context(), r.Bot, run, files...)
	mustChat(r.T, err)
	mustChat(r.T, Wake(r.Context(), r.Root))
	return run
}

func (r *chatRig) last(kind string) botjournal.Event {
	r.Helper()
	rows := r.events()
	for _, e := range slices.Backward(rows) {
		if e.Event == kind {
			return e
		}
	}
	r.Fatal("missing", kind)
	return botjournal.Event{}
}

func (r *chatRig) reload() bot.Bot {
	r.Helper()
	b, err := bot.Load(r.Root, r.Slug)
	mustChat(r.T, err)
	return b
}

func TestServeChatQueue(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.enqueue("First", "1")
	p, _ := r.next()
	p.accept("1")
	dir := t.TempDir()
	note := filepath.Join(dir, "note.md")
	mustChat(t, os.WriteFile(note, []byte("Plan"), 0600))
	second := r.message(botrun.Request{Text: "Second", MessageID: "2"}, note)
	r.enqueue("Third", "3")
	v := r.view(func(v chatSnapshot) bool { return len(v.Queue) == 2 })
	if q := v.Queue[0]; q.Text != "Second" || !q.Editable || q.MessageID != "2" || !slices.Equal(q.Files, []string{"note.md"}) || v.Queued != 2 {
		t.Fatal(v.Queue)
	}
	main := v.Conversation
	mustChat(t, botrun.EditQueued(t.Context(), r.Bot, main, "2", new("Edited")))
	mustChat(t, botrun.EditQueued(t.Context(), r.Bot, main, "3", nil))
	for _, id := range []string{"1", "3", "unknown"} {
		if err := botrun.EditQueued(t.Context(), r.Bot, main, id, new("late")); !errors.Is(err, botrun.ErrTaken) {
			t.Error(id, err)
		}
	}
	if _, _, err := botrun.Enqueue(t.Context(), r.Bot, botrun.Request{Bot: r.ID, Profile: r.Agent, Conversation: main, Via: "panel", Text: "Third", MessageID: "3"}.Queue().Run); !errors.Is(err, botrun.ErrTaken) {
		t.Error("a withdrawn message was confirmed", err)
	}
	// A repeated receipt of the edited message is a conflict, not a second message.
	if _, _, err := botrun.Enqueue(t.Context(), r.Bot, second, note); err == nil {
		t.Error("an edited message accepted its old text")
	}
	p.complete("1", "OK")
	p, in := r.next()
	path := filepath.Join(r.Root, "state/runs", second.ID, "input/note.md")
	if !strings.Contains(in.Message, "Edited") || strings.Contains(in.Message, "Second") || !strings.Contains(in.Message, "Attached files:\n"+path) || len(in.Images) != 0 {
		t.Fatal(in)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	p.accept("2")
	p.complete("2", "OK")
	r.phase("idle")
	if n := r.count("message"); n != 3 || len(r.adapter.launches) != 0 {
		t.Fatal("withdrawn message ran", n)
	}
	if e := r.last("message"); *e.Text != "Edited" || !slices.Equal(e.Files, []string{"note.md"}) {
		t.Fatal(e)
	}
}

func TestServeChatImages(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	dir := t.TempDir()
	small, large := filepath.Join(dir, "a.PNG"), filepath.Join(dir, "b.png")
	mustChat(t, os.WriteFile(small, []byte("png"), 0600))
	mustChat(t, os.WriteFile(large, make([]byte, 3<<20+1), 0600))
	r.adapter.capable.Store(true)
	r.message(botrun.Request{MessageID: "1"}, small, large)
	_, in := r.next()
	if len(in.Images) != 1 || !strings.HasSuffix(in.Images[0], "input/1/a.PNG") || !strings.Contains(in.Message, "input/2/b.png") {
		t.Fatal(in)
	}
}

func TestServeChatSwitch(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	ask := func(id string, q botrun.Request) (*chatCLI, agent.Input) {
		q.MessageID, q.Text = id, "Ask "+id
		r.message(q)
		return r.next()
	}
	p, _ := ask("1", botrun.Request{})
	if p.Profile.Agent != "codex" || p.Resume.ID == "" {
		t.Fatal(p.Launch)
	}
	p.accept("1")
	r.phase("running")
	// The pick belongs to its message. An earlier one keeps the current agent.
	claude := agent.Profile{Agent: "claude", Model: "opus", Effort: "high"}
	r.message(botrun.Request{MessageID: "2", Text: "Ask 2"})
	r.message(botrun.Request{MessageID: "3", Text: "Ask 3", Choice: &claude})
	p.complete("1", "Answer 1")
	p, _ = r.next()
	if p.Profile.Agent != "codex" || r.reload().Agent.Agent != "codex" {
		t.Fatal(p.Profile)
	}
	p.accept("2")
	p.complete("2", "Answer 2")
	p, in := r.next()
	if p.Profile != claude || p.Resume.ID != "" || r.reload().Agent != claude {
		t.Fatal(p.Launch)
	}
	for _, text := range []string{"Ask 1", "Answer 1", "Ask 2", "Codex answered"} {
		if !strings.Contains(in.Context, text) {
			t.Errorf("missing %q in %s", text, in.Context)
		}
	}
	if strings.Contains(in.Context, "Ask 3") || !strings.Contains(in.Message, "Ask 3") {
		t.Error("the request is not separate")
	}
	p.accept("3")
	p.complete("3", "Answer 3")
	r.phase("idle")
	if e := r.last("segment_started"); e.Agent != "claude" || e.Profile != claude {
		t.Fatal(e)
	}
	if h := r.last("accepted").Handoff; h == nil || h.From != "codex" || h.Messages != 5 || h.Omitted {
		t.Fatal(h)
	}
	p, in = ask("4", botrun.Request{})
	if p.Profile != claude || p.Resume.ID == "" || strings.Contains(in.Context, "Answer 1") {
		t.Fatal(p.Launch, in)
	}
	p.accept("4")
	p.complete("4", "Answer 4")
	r.phase("idle")
	p, in = ask("5", botrun.Request{Fresh: true})
	if p.Profile != claude || p.Resume.ID != "" || !strings.Contains(in.Context, "Answer 4") || r.last("segment_started").Reason != "fresh" {
		t.Fatal(p.Launch)
	}
	p.accept("5")
	p.complete("5", "Answer 5")
	r.phase("idle")
	// Settings change the same profile, so they need a new session too.
	_, err := r.Set(bot.Change{Agent: new("codex")})
	mustChat(t, err)
	p, in = ask("6", botrun.Request{})
	if p.Profile.Agent != "codex" || p.Resume.ID != "" || !strings.Contains(in.Context, "Claude Code answered") {
		t.Fatal(p.Launch)
	}
}

func TestServeChatSwitchFromSignedOut(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.adapter.refuse.Store(new("codex"))
	_, err := r.Set(bot.Change{Model: new("other")}) // Force a new check.
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	r.phase("waiting_login")
	waiting := r.message(botrun.Request{MessageID: "1", Text: "Earlier"})
	r.message(botrun.Request{MessageID: "2", Text: "Later", Choice: &agent.Profile{Agent: "claude"}})
	p, in := r.next()
	if p.Profile.Agent != "claude" || p.RunID != waiting.ID || !strings.Contains(in.Message, "Earlier") {
		t.Fatal(p.Launch)
	}
	// The new agent is checked before a turn, and the last pick wins.
	p.accept("1")
	p.complete("1", "OK")
	p, _ = r.next()
	p.accept("2")
	p.complete("2", "OK")
	r.phase("idle")
	r.adapter.refuse.Store(new("codex"))
	r.message(botrun.Request{MessageID: "3", Text: "Back", Choice: &agent.Profile{Agent: "codex"}})
	if v := r.phase("waiting_login"); len(v.Queue) != 1 || v.Queue[0].Choice != nil || len(r.adapter.launches) != 0 {
		t.Fatal(v.Queue)
	}
	_, err = r.Set(bot.Change{Agent: new("claude")})
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	if p, _ = r.next(); p.Profile.Agent != "claude" {
		t.Fatal(p.Profile)
	}
}

func TestServeChatLostSession(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.enqueue("Before", "0")
	p, _ := r.next()
	p.accept("0")
	r.enqueue("Lost request", "1")
	r.enqueue("Held", "held")
	r.view(func(v chatSnapshot) bool { return len(v.Queue) == 2 })
	r.adapter.lost.Store(true)
	p.complete("0", "OK")
	if v := r.phase("error"); v.Reason != "session_lost" || r.count("accepted") != 2 || r.count("segment_started") != 1 {
		t.Fatal(v)
	}
	r.message(botrun.Request{MessageID: "2", Text: "Again", Fresh: true})
	// The messages behind the failed one wait for the owner and then follow in order.
	p, in := r.next()
	if p.Resume.ID != "" || !strings.Contains(in.Message, "Again") || !strings.Contains(in.Context, "Hello") || strings.Contains(in.Context, "Lost request") {
		t.Fatal(p.Launch, in)
	}
	r.adapter.lost.Store(false)
	p.accept("2")
	p.complete("2", "OK")
	if _, in = r.next(); !strings.Contains(in.Message, "Held") {
		t.Fatal(in)
	}
	if n := r.count("final"); n != 4 {
		t.Fatal("a held message ran into the lost session", n)
	}
}

func TestServeChatLostSessionPick(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.adapter.lost.Store(true)
	r.enqueue("Lost request", "1")
	r.phase("error")
	r.enqueue("Held", "held")
	r.view(func(v chatSnapshot) bool { return len(v.Queue) == 1 && v.Reason == "session_lost" })
	r.message(botrun.Request{MessageID: "3", Text: "Switch", Choice: &agent.Profile{Agent: "claude"}})
	if p, in := r.next(); p.Profile.Agent != "claude" || !strings.Contains(in.Message, "Held") {
		t.Fatal(p.Profile, in)
	}
}

func TestValidNumber(t *testing.T) {
	fields := []botjournal.QuestionField{{ID: "n", Free: true, Number: true}}
	if validAnswers(fields, map[string][]string{"n": {"abc"}}) || !validAnswers(fields, map[string][]string{"n": {"2.5"}}) {
		t.Fatal("a number is checked before the answer reaches the agent")
	}
}
