package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (p *chatCLI) proof(id string) agent.HistoryTurn {
	return agent.HistoryTurn{NativeTurn: id, Status: "completed",
		Result: agent.ChatEvent{Session: p.session, NativeTurn: id, Kind: agent.Completed, Text: "recovered"}}
}

func (r *chatRig) inbox(id string) {
	r.Helper()
	cards, err := botrun.ReadInbox(r.Context(), r.Root, func(e error) { r.Error(e) })
	mustChat(r.T, err)
	if len(cards) != 1 || cards[0].Run != id {
		r.Fatal(cards)
	}
}

func TestServeChatRecovery(t *testing.T) {
	for _, fault := range []string{"preparing", "intent", "accepted", "cli", "status", "turn", "session", "child", "ambiguous", "missing"} {
		t.Run(fault, func(t *testing.T) {
			r := newChatRig(t, bot.TrustHome)
			if fault == "preparing" {
				r.adapter.starting = make(chan struct{})
			}
			r.start()
			p := take(t, r.adapter.launches)
			if fault != "preparing" {
				take(t, p.inputs)
			}
			accepted := fault != "preparing" && fault != "intent"
			if accepted {
				p.accept("turn")
				p.emit(agent.ChatEvent{Kind: agent.ToolStart, ItemID: "tool", NativeTurn: "turn"})
				p.ask("turn")
				r.phase("question")
			}
			proof := p.proof("turn")
			switch fault {
			case "status":
				proof.Status = "inProgress"
			case "turn":
				proof = p.proof("previous")
			case "session":
				proof.Result.Session.ID = "another"
			case "child":
				proof.Result.Parent = "parent"
			}
			turns := []agent.HistoryTurn{proof}
			if fault == "ambiguous" {
				turns = append(turns, proof)
			}
			if fault != "missing" {
				r.adapter.history.Store(&agent.HistoryPage{Turns: turns})
			}
			if fault == "cli" {
				p.emit(agent.ChatEvent{Kind: agent.TransportError})
				p.finish()
			} else {
				r.shutdown()
				r.adapter.starting = nil
				r.start()
			}
			if fault != "preparing" {
				h := take(t, r.adapter.launches)
				if !h.HistoryOnly || h.Resume.ID != p.session.ID || len(h.inputs) != 0 {
					t.Fatal(h.Launch)
				}
			}
			success := fault == "accepted" || fault == "cli"
			v := r.view(func(v chatSnapshot) bool {
				return (v.State == "idle" || v.State == "error") && v.Run == p.RunID && v.Status != "running"
			})
			run := r.run(p.RunID)
			if success {
				if run.Status != "done" || run.Result.Text != "recovered" || run.Reconcile || !r.stateFile().Ready["codex"] {
					t.Fatal(run)
				}
			} else {
				if run.Status != "error" || !run.Reconcile || v.Diagnosis.Code != "interrupted" || v.Diagnosis.Action == "" {
					t.Fatal(run, v)
				}
				r.inbox(p.RunID)
			}
			if accepted {
				if !errors.Is(Answer(t.Context(), r.Root, p.address(), "q", map[string][]string{"a": {"A"}, "secret": {"lost"}}), ErrStale) || r.count("question_closed") != 1 || r.count("tool_finished") != 1 {
					t.Fatal(r.events())
				}
				for _, e := range r.events() {
					if e.Event == "tool_finished" && e.Status != "interrupted" {
						t.Fatal(e)
					}
				}
			}
			r.shutdown()
			r.start()
			r.view(func(w chatSnapshot) bool {
				return v.State == w.State && w.Revision != v.Revision && w.Status == run.Status
			})
			if !success {
				r.inbox(p.RunID)
			}
			if r.count("message") != 1 || r.count("final") != 1 || r.stateFile().Introduced != accepted || len(r.adapter.launches) != 0 || len(p.inputs) != 0 {
				t.Fatal(r.events())
			}
		})
	}
}

func TestServeChatWrites(t *testing.T) {
	for _, boundary := range []string{"intent", "accepted", "journal", "run", "state", "retry", "retryJournal"} {
		t.Run(boundary, func(t *testing.T) {
			r := newChatRig(t, bot.TrustHome)
			r.welcome()
			// Hold opening so the intent can fail after its journal write.
			if boundary == "intent" {
				r.shutdown()
				r.adapter.starting = make(chan struct{})
				r.start()
				r.view(func(v chatSnapshot) bool { return Wake(t.Context(), r.Root) == nil })
			}
			id, _, err := botrun.Enqueue(t.Context(), r.Bot, botrun.Request{Bot: r.ID, Conversation: r.stateFile().MainConversation,
				Profile: r.Agent, Via: "panel", UUID: bot.UUID(), Text: "work", Now: r.Now()}.Queue().Run)
			mustChat(t, err)
			mustChat(t, Wake(t.Context(), r.Root))
			p := take(t, r.adapter.launches)
			if boundary != "intent" {
				take(t, p.inputs)
				if boundary != "accepted" {
					p.accept("turn")
					r.view(func(v chatSnapshot) bool { return r.stateFile().Conversations[p.ConversationID].Phase == "accepted" })
				}
			}
			path := filepath.Join(r.Root, "state/runs")
			switch boundary {
			case "journal", "retryJournal":
				path = filepath.Join(r.State, "journal", r.stateFile().Journal.File)
			case "state":
				path = r.State
			}
			info, err := os.Stat(path)
			mustChat(t, err)
			defer os.Chmod(path, info.Mode().Perm())
			mustChat(t, os.Chmod(path, info.Mode().Perm()&^0200))
			switch boundary {
			case "intent":
				close(r.adapter.starting)
			case "accepted":
				p.accept("turn")
			default:
				p.complete("turn", "committed")
			}
			v := r.view(func(v chatSnapshot) bool { return v.Diagnosis.Code == "write" && !v.Diagnosis.Saved })
			if v.CanStop || len(p.inputs) > 0 {
				t.Fatal(v)
			}
			saved := r.run(id)
			switch boundary {
			case "intent":
				if r.count("intent") != 2 || saved.Phase != "preparing" {
					t.Fatal(saved)
				}
			case "accepted":
				if r.count("accepted") != 2 || saved.Phase != "intent" {
					t.Fatal(saved)
				}
			case "journal", "retryJournal":
				if r.count("final") != 1 {
					t.Fatal(r.events())
				}
			case "run", "retry", "state":
				if r.count("final") != 2 || (saved.Status == "done") != (boundary == "state") || r.stateFile().Conversations[p.ConversationID].Phase != "accepted" {
					t.Fatal(saved, r.events())
				}
			}
			if !strings.HasPrefix(boundary, "retry") {
				r.shutdown()
			}
			mustChat(t, os.Chmod(path, info.Mode().Perm()))
			r.adapter.history.Store(&agent.HistoryPage{Turns: []agent.HistoryTurn{p.proof("turn")}})
			if !strings.HasPrefix(boundary, "retry") {
				r.start()
			}
			want := "committed"
			switch boundary {
			case "accepted", "journal", "intent":
				if h := take(t, r.adapter.launches); !h.HistoryOnly || len(h.inputs) != 0 {
					t.Fatal(h.Launch)
				}
				want = "recovered"
			}
			if boundary == "intent" {
				want = ""
				r.view(func(v chatSnapshot) bool { return v.State == "error" && v.Diagnosis.Code == "interrupted" })
			} else {
				r.view(func(v chatSnapshot) bool { return v.Run == id && v.State == "idle" && v.Status == "done" })
			}
			if got := r.run(id); got.Result.Text != want || got.Attempt != 1 {
				t.Fatal(got)
			}
			r.inbox(id)
			last := r.view(func(v chatSnapshot) bool { return v.Run == id })
			r.shutdown()
			r.start()
			r.view(func(v chatSnapshot) bool {
				return v.Run == id && v.Diagnosis.Stage != "checking" && v.Revision != last.Revision
			})
			r.inbox(id)
			if r.count("intent") != 2 || r.count("message") != 2 || r.count("final") != 2 || len(r.adapter.launches) > 0 || len(p.inputs) > 0 {
				t.Fatal(r.events())
			}
		})
	}
}

func TestServeChatSnapshot(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.start()
	p, _ := r.next()
	p.accept("one")
	before := time.Now()
	p.emit(agent.ChatEvent{Kind: agent.TextDelta, ItemID: "a", Text: "draft"})
	tail := r.view(func(v chatSnapshot) bool { return v.Tail != nil })
	if *tail.Tail.Text != "draft" || time.Since(before) > 500*time.Millisecond {
		t.Fatal(tail, time.Since(before))
	}
	output := strings.Repeat("я", 1<<19)
	p.emit(agent.ChatEvent{Kind: agent.ToolStart, ItemID: "tool", Tool: &agent.Tool{Name: "command"}})
	r.view(func(v chatSnapshot) bool { return len(v.Tools) == 1 })
	func() {
		lock, err := r.Lock(t.Context())
		check(t, err)
		defer lock.Close()
		p.emit(agent.ChatEvent{Kind: agent.ToolOutput, ItemID: "tool", Text: output})
		p.emit(agent.ChatEvent{Kind: agent.ToolEnd, ItemID: "tool", Tool: &agent.Tool{Status: "done"}})
		dir := filepath.Join(r.Root, "state/runs", p.RunID, "details")
		r.view(func(chatSnapshot) bool {
			entries, _ := os.ReadDir(dir)
			return len(entries) == 1 && !strings.HasPrefix(entries[0].Name(), ".")
		})
		if r.count("tool_finished") != 0 {
			t.Fatal("tool event bypassed write.lock")
		}
	}()
	p.emit(agent.ChatEvent{Kind: agent.Question, QuestionID: "big", Questions: []agent.QuestionField{{ID: "a", Question: output, Options: []agent.QuestionOption{{Label: "A"}}}}})
	v := r.phase("question")
	if !v.CanStop || len(v.Tools) != 0 || v.Tail != nil || v.Through == tail.Through || len(v.Questions) != 1 || !v.Questions[0].Truncated || v.Questions[0].QuestionID != "big" || v.Warning == "" {
		t.Fatalf("truncated snapshot %.500v", v)
	}
	if !errors.Is(Answer(t.Context(), r.Root, p.address(), "big", map[string][]string{}), ErrInvalidAnswers) {
		t.Fatal("incomplete answer")
	}
	p.complete("one", "result")
	r.phase("idle")
	if r.count("tool_finished") != 1 || r.count("question_closed") != 1 || r.count("text") != 1 {
		t.Fatal("lost events")
	}
	for _, e := range r.events() {
		switch e.Event {
		case "tool_finished":
			data, err := os.ReadFile(filepath.Join(r.Root, "state/runs", p.RunID, e.Detail))
			if err != nil || !e.Truncated || len(e.Output) > 4096 || string(data) != output || strings.Contains(e.Detail, "/files/") {
				t.Fatal(e.Detail, err)
			}
		case "question":
			if e.Fields[0].Question != output {
				t.Fatal("lost question")
			}
		}
	}
}

func TestServeChatCreation(t *testing.T) {
	r := newChatRig(t, bot.NoLaunch)
	// Crash after conversation_created, before either segment or checkpoint.
	b := batch{Bot: r.Bot}
	lock, err := r.Lock(t.Context())
	check(t, err)
	check(t, b.appendChat(t.Context(), botjournal.Event{Event: "conversation_created", At: r.Now(), Bot: r.ID, Conversation: "main", Title: r.Bot.Name, Profile: r.Agent}))
	lock.Close()
	r.start()
	if v := r.phase("error"); v.Conversation != "main" || v.Segment == "" {
		t.Fatal(v)
	}
	run := r.enqueue("first", "id")
	r.Bot, err = r.ConfirmTrust()
	check(t, err)
	p, _ := r.next()
	if p.RunID != run.ID || r.count("conversation_created") != 1 || r.count("segment_started") != 1 {
		t.Fatal(p.Launch)
	}
	p.ask("early")
	r.phase("question")
	check(t, Answer(t.Context(), r.Root, p.address(), "q", map[string][]string{"a": {"A"}, "secret": {"private"}}))
	take(t, p.answers)
	p.emit(agent.ChatEvent{Kind: agent.Rejected, Diagnosis: &agent.Diagnosis{Message: "no input accepted"}})
	v := r.phase("error")
	r.shutdown()
	r.start()
	r.view(func(w chatSnapshot) bool { return w.Revision != v.Revision && w.State == "error" && w.Run == run.ID })
	if s := r.stateFile(); s.Introduced || s.Conversations["main"].StartOutcome != "superseded" || len(r.adapter.launches) > 0 || r.count("message") != 1 || r.count("question_closed") != 1 {
		t.Fatal(s.Conversations, r.events())
	}
}

func TestServeChatReservation(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.shutdown()
	s := r.stateFile()
	seg := s.Conversations[s.MainConversation].CurrentSegment
	req := botrun.Request{Bot: r.ID, Conversation: s.MainConversation, Profile: r.Agent, Text: "one", Now: r.Now(), MessageID: "owner"}
	run := req.Queue().Run
	_, err := botrun.Create(t.Context(), r.Bot, run)
	check(t, err)
	d := run.Admit(botrun.Gate{Now: r.Now(), Segment: seg.ID, Session: seg.SessionID, Trusted: true, Profile: r.Agent})
	d.Number = s.NextRun
	check(t, botrun.Save(t.Context(), r.Bot, d.Run))
	r.start()
	v := r.phase("error")
	if v.Run != run.ID || v.Diagnosis.Code != "interrupted" || r.count("message") != 2 || r.count("intent") != 1 || r.count("final") != 2 || len(r.adapter.launches) != 0 {
		t.Fatal(v, r.events())
	}
}

func (r *chatRig) historyWarning() bool {
	for _, e := range r.events() {
		if e.Event == "warning" && strings.Contains(e.Reason, "index.lock") {
			return true
		}
	}
	return false
}

func TestServeChatHistoryFailure(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.start()
	p, _ := r.next()
	p.accept("first")
	path := filepath.Join(r.Home, "MEMORY.md")
	check(t, os.WriteFile(path, []byte("new"), 0600))
	dir := filepath.Join(r.State, "files.git")
	check(t, os.Chmod(dir, 0500))
	defer os.Chmod(dir, 0700)
	p.complete("first", "Success")
	v := r.phase("idle")
	check(t, os.Chmod(dir, 0700))
	if got := r.run(p.RunID); got.Status != "done" || got.Result.Text != "Success" || v.Warning != "" || !r.historyWarning() {
		t.Fatal(got, v.Warning)
	}
	cards, err := botrun.ReadInbox(t.Context(), r.Root, func(e error) { t.Error(e) })
	check(t, err)
	if len(cards) != 1 || cards[0].Kind != "error" || cards[0].Bot != r.ID || cards[0].Run != p.RunID ||
		cards[0].Title != "File history" || !strings.Contains(cards[0].Body, "index.lock") {
		t.Fatal(cards)
	}
	for _, name := range []string{"index.lock", "HEAD.lock", "refs/heads/stale.lock"} {
		check(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	r.enqueue("next", "key")
	r.next()
	log, err := bothist.List(t.Context(), r.Paths, 1)
	check(t, err)
	if len(log) != 1 || log[0].Author != "owner" || len(log[0].Paths) != 1 || log[0].Paths[0] != "MEMORY.md" {
		t.Fatal(log)
	}
	if _, err := os.Stat(filepath.Join(dir, "refs/heads/stale.lock")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestServeChatOwnerWarning(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.adapter.starting = make(chan struct{})
	r.start()
	p := take(t, r.adapter.launches)
	check(t, os.WriteFile(filepath.Join(r.Home, "MEMORY.md"), []byte("owner edit"), 0600))
	dir := filepath.Join(r.State, "files.git")
	check(t, os.Chmod(dir, 0500))
	defer os.Chmod(dir, 0700)
	close(r.adapter.starting)
	take(t, p.inputs)
	check(t, os.Chmod(dir, 0700))
	p.accept("first")
	p.complete("first", "Success")
	if v := r.phase("idle"); v.Status != "done" || v.Warning != "" || !r.historyWarning() || r.count("warning") != 1 || r.count("intent") != 1 {
		t.Fatal(v, r.events())
	}
	r.inbox(p.RunID)
}
