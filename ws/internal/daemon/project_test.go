package daemon

import (
	"errors"
	"os"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func TestServeProject(t *testing.T) {
	r := newChatRig(t, bot.NoLaunch)
	dir, first, second := t.TempDir(), bot.UUID(), bot.UUID()
	open := func(id, key string) bot.Bot {
		t.Helper()
		b, err := OpenProject(t.Context(), r.Root, dir, id, agent.Profile{Agent: key})
		mustChat(t, err)
		mustChat(t, Wake(t.Context(), r.Root))
		return b
	}
	b, err := OpenProject(t.Context(), r.Root, dir, first, agent.Profile{Agent: "claude"})
	mustChat(t, err)
	r.Bot = b // The rig follows the folder instead of its bot.
	r.start()
	if v := r.state(first, "error"); v.Diagnosis.Code != "trust" || v.Diagnosis.Home != b.Project || v.Diagnosis.Permissions != bot.Ask || r.adapter.probes.Load() != 0 {
		t.Fatalf("%+v", v.Diagnosis)
	}
	_, err = b.ConfirmTrust()
	mustChat(t, err)
	mustChat(t, Wake(t.Context(), r.Root))
	r.state(first, "idle")
	if open(first, "claude").ID != b.ID {
		t.Fatal("the folder got another owner")
	}
	main := r.stateFile().MainConversation
	if _, err := ResolveConversation(t.Context(), r.Root, b, main); !errors.Is(err, ErrStale) {
		t.Fatal("addressed the folder's hidden chat", err)
	}
	if _, err := OpenProject(t.Context(), r.Root, dir, main, b.Agent); !errors.Is(err, ErrStale) {
		t.Fatal("opened the folder's hidden chat", err)
	}

	// Each chat keeps its agent, works in the folder and asks by the person's settings.
	open(second, "codex")
	r.say(first, "Fix it", &agent.Profile{Agent: "claude"})
	p, in := r.next()
	if p.Dir != b.Project || !p.Project || !p.Ask || p.Profile.Agent != "claude" || in.Context != "" {
		t.Fatalf("%+v %+v", p.Launch, in)
	}
	p.accept("one")
	r.say(second, "Look", &agent.Profile{Agent: "codex"})
	q := r.turn(second, "codex", "Look")
	p.emit(agent.ChatEvent{Kind: agent.Question, QuestionID: "q", NativeTurn: "one", Questions: []agent.QuestionField{
		{ID: "0", Question: "Allow Bash?", Detail: "npm test", Options: []agent.QuestionOption{{Label: "Allow"}, {Label: "Deny"}}},
	}})
	if v := r.state(first, "question"); len(v.Questions) != 1 || v.Questions[0].Fields[0].Detail != "npm test" {
		t.Fatalf("%+v", v)
	}
	address := botrun.Address{Bot: b.ID, Conversation: first, Run: p.RunID, Attempt: p.Attempt}
	mustChat(t, Answer(t.Context(), r.Root, address, "q", map[string][]string{"0": {"Allow"}}))
	p.emit(agent.ChatEvent{Kind: agent.Resolved, QuestionID: "q", NativeTurn: "one"})
	p.complete("one", "Done")
	q.complete("Look", "Seen")
	r.state(first, "idle")
	r.state(second, "idle")
	chats := r.stateFile().Chats(b)
	if len(chats) != 2 || chats[0].Main || chats[1].Main {
		t.Fatal(chats)
	}
	if _, usage := errors.AsType[bot.ArgumentError](SelectMain(t.Context(), r.Root, b, first)); !usage {
		t.Fatal("a folder got a Home Chat")
	}

	// Full permissions start with the next turn.
	_, err = b.SetPermissions(bot.Full)
	mustChat(t, err)
	r.say(first, "Again", nil)
	p = r.turn(first, "claude", "Again")
	if p.Ask || !p.Project || p.Resume.ID != "s-"+first {
		t.Fatalf("%+v", p.Launch)
	}
	p.complete("Again", "OK")
	if v := r.state(first, "idle"); v.Diagnosis.Permissions != bot.Full {
		t.Fatal(v.Diagnosis)
	}

	// A lost sign-in concerns only its own agent.
	r.shutdown()
	r.adapter.refuse.Store(new("claude"))
	r.start()
	r.say(first, "Waits", nil)
	r.state(first, "waiting_login")
	r.say(second, "Works", nil)
	r.turn(second, "codex", "Works").complete("Works", "OK")
	r.state(second, "idle")

	// Nothing runs while the folder is away.
	mustChat(t, os.Rename(dir, dir+".away"))
	r.say(second, "Later", nil)
	if v := r.state(second, "error"); v.Diagnosis.Code != "folder" || len(r.adapter.launches) != 0 {
		t.Fatalf("%+v", v.Diagnosis)
	}
	mustChat(t, os.Rename(dir+".away", dir))
	mustChat(t, Wake(t.Context(), r.Root))
	r.turn(second, "codex", "Later").complete("Later", "OK")
	r.state(second, "idle")
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if s := (botjournal.Snapshot{}).Advance(r.events(), botjournal.Position{}); len(s.Chats(b)) != 2 {
		t.Fatal(s.Chats(b))
	}
}

func TestProjectFailureStaysInChat(t *testing.T) {
	r := newChatRig(t, bot.NoLaunch)
	id := bot.UUID()
	b, err := OpenProject(t.Context(), r.Root, t.TempDir(), id, agent.Profile{Agent: "codex"})
	mustChat(t, err)
	r.Bot, err = b.ConfirmTrust()
	mustChat(t, err)
	r.start()
	r.state(id, "idle")
	r.say(id, "Check", nil)
	p := r.turn(id, "codex", "Check")
	p.emit(agent.ChatEvent{Kind: agent.Failed, NativeTurn: "Check", Text: "failed"})
	r.state(id, "error")
	r.shutdown()

	run := r.run(p.RunID)
	q := batch{Config: r.Config, Bot: r.Bot, h: &home{}, runs: []botrun.Run{run}, now: r.Now().Add(31 * 24 * time.Hour)}
	q.apply(run.Replay(time.Time{}))
	q.cleanup(nil)
	mustChat(t, q.execute(t.Context()))
	cards, err := botrun.ReadInbox(t.Context(), r.Root, func(e error) { t.Error(e) })
	mustChat(t, err)
	if len(cards) != 0 {
		t.Fatal("project error in Inbox", cards)
	}
	if _, err := botrun.Load(r.Root, run.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("project error blocked cleanup", err)
	}
}
