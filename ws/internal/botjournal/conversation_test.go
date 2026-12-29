package botjournal

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
)

func appendChat(t *testing.T, b bot.Bot, s *Snapshot, e Event) {
	t.Helper()
	next, err := s.Append(t.Context(), b, e)
	if err != nil {
		t.Fatal(e.Event, err)
	}
	*s = next
}

func TestChatJournal(t *testing.T) {
	f := setup(t)
	var s Snapshot
	at := time.Now().UTC()
	g := botrun.Gate{Now: at, Profile: f.Agent, Session: "s", Segment: "seg", Trusted: true}
	q := botrun.Request{Bot: f.ID, Now: at, Profile: f.Agent, Conversation: "A", MessageID: "m", Via: "panel", Text: "точный текст "}
	prep := q.Queue().Admit(g).Run
	event := func(kind string) Event { return RunEvent(prep, kind, at) }
	add := func(e Event) { t.Helper(); appendChat(t, f.Bot, &s, e) }
	created := event("conversation_created")
	created.Profile, created.Run, created.Attempt = f.Agent, "", 0
	add(created)
	start := event("segment_started")
	start.Run, start.Attempt = "", 0
	add(start)
	add(event("message"))
	intent := prep.Intent(g).Run
	add(RunEvent(intent, "intent", at))
	fact := botrun.Fact{Kind: "accepted", Session: "s", Turn: "t", At: at, Address: intent.Address(), ActualProfile: f.Agent}
	accepted := intent.AdvanceAttempt(fact).Run
	receipt := RunEvent(accepted, "accepted", at)
	receipt.ContextDigest = "digest"
	add(receipt)
	if seg := s.Conversations["A"].CurrentSegment; seg.NeedsContext || seg.ContextDigest != "digest" || seg.LastNativeTurn != "t" {
		t.Fatal(seg)
	}
	for _, kind := range []string{"text", "tool_started", "tool_finished", "question", "question_answered", "question_closed", "compacted"} {
		e := RunEvent(accepted, kind, at)
		switch kind {
		case "text":
			e.Partial, e.Text, e.ItemID = true, new("черновик"), "i"
		case "tool_started", "tool_finished":
			e.ItemID, e.Name, e.Kind, e.Output = "tool", "cmd", "command", "вывод"
			if kind == "tool_finished" {
				path, err := ToolDetail(f.root, prep.ID, []byte(e.Output))
				if err != nil || !strings.HasPrefix(path, "details/") || f.read(filepath.Join(f.root, "state/runs", prep.ID, path)) != e.Output {
					t.Fatal(path, err)
				}
				e.Detail = path
			}
		case "question", "question_answered":
			e.QuestionID = "0"
			e.Fields = []QuestionField{{ID: "secret", Secret: true, Answers: []string{"SECRET"}}, {ID: "public", Question: "?", Answers: []string{"yes"}}}
			e.Text = new("SECRET")
		case "question_closed":
			e.QuestionID = "0"
		}
		add(e)
	}
	fact.Kind = "stop"
	stopped := accepted.AdvanceAttempt(fact).Run
	add(RunEvent(stopped, "stop_requested", at))
	before := s
	fact.Kind, fact.Text, fact.Files = "completed", "готово", []string{"attempt-1/1/out"}
	done := stopped.AdvanceAttempt(fact).Run
	final := RunEvent(done, "final", at)
	add(final)
	for _, old := range []Snapshot{before, s} {
		if _, err := old.Append(t.Context(), f.Bot, final); !errors.Is(err, ErrJournalChanged) {
			t.Fatal("duplicate final", err)
		}
	}
	add(event("warning"))
	rows, end, err := Read(f.State, Position{}, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), "SECRET") || !strings.Contains(string(raw), "yes") {
		t.Fatal("secret leak or answer lost")
	}
	if got := (Snapshot{}).Advance(rows, end); !reflect.DeepEqual(got, s) || got.MainConversation != "A" || !got.Conversations["A"].CurrentSegment.NeedsContext {
		t.Fatal(got)
	}
	r := prep
	for _, e := range rows {
		r = e.Restore(r)
		r = e.Restore(r)
		switch e.Event {
		case "intent", "accepted", "stop_requested":
			if d := r.AdvanceAttempt(botrun.Fact{Address: r.Address(), Kind: "recover"}); len(d.Actions) != 2 || d.Actions[1] != botrun.CheckHistory || len(d.Intent(g).Actions) != 0 {
				t.Fatal("replay sent input", e.Event, d)
			}
		case "final":
			if len(r.AdvanceAttempt(fact).Actions) != 0 {
				t.Fatal("repeated final")
			}
		}
	}
	if !reflect.DeepEqual(r, done) {
		t.Fatalf("replay mismatch\n%+v\n%+v", r, done)
	}
	page, err := ReadPage(f.Bot, PageRequest{Conversation: "A"})
	if err != nil || len(page.Events) != len(rows) || !page.Events[len(rows)-2].FilesUnavailable || *page.Events[len(rows)-2].Event.Text != "готово" || *page.Events[2].Event.Text != q.Text || !page.Events[5].Event.Partial {
		t.Fatal("journal without run", err)
	}
	add(event("segment_ended"))
	start.Session, start.Segment = "s2", "new"
	add(start)
	if seg := s.Conversations["A"].CurrentSegment; seg.SessionID != "s2" || !seg.NeedsContext || seg.ContextDigest != "" {
		t.Fatal(seg)
	}
}

// After run cleanup, the same window key hashes to the same ID.
func TestChatExpiredKey(t *testing.T) {
	f := setup(t)
	var s Snapshot
	at := time.Now()
	r := botrun.Run{Bot: f.ID, Conversation: "A", ID: "id", Number: 1, Attempt: 1, Status: "done", Result: botrun.Result{Text: "NO_REPLY"}}
	appendChat(t, f.Bot, &s, Event{Bot: f.ID, Conversation: "A", Event: "conversation_created", At: at})
	appendChat(t, f.Bot, &s, RunEvent(r, "message", at))
	old := RunEvent(r, "final", at)
	appendChat(t, f.Bot, &s, old)
	r.Number, r.Phase, r.Status, r.Result = 2, "preparing", "running", botrun.Result{}
	appendChat(t, f.Bot, &s, RunEvent(r, "message", at))
	if _, err := s.Append(t.Context(), f.Bot, old); !errors.Is(err, ErrJournalChanged) {
		t.Fatal("old final passed", err)
	}
	if got := old.Restore(r); got.Status != "running" {
		t.Fatal("old final restored", got.Status)
	}
}

func TestChatPages(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	var s Snapshot
	add := func(id, kind, text string) {
		t.Helper()
		appendChat(t, f.Bot, &s, Event{Event: kind, At: at, Bot: f.ID, Conversation: id, Dedicated: id == "B", Text: &text})
	}
	add("A", "conversation_created", "a")
	first := s.Journal
	add("B", "conversation_created", "other")
	at = at.Add(time.Second)
	body := strings.Repeat("ж💬字", 30000)
	add("A", "warning", body)
	at = at.Add(-time.Second)
	add("A", "warning", "end")
	if first.File == s.Journal.File || s.Journal.File != "2027-01-01.jsonl" || s.MainConversation != "A" {
		t.Fatal(s)
	}
	read := func(q PageRequest) Page {
		t.Helper()
		q.Conversation, q.Limit = "A", 1
		page, err := ReadPage(f.Bot, q)
		if err != nil || len(page.Events) != 1 || page.HistoryTruncated {
			t.Fatal(err, page.HistoryTruncated)
		}
		return page
	}
	page := read(PageRequest{})
	if page.HasMore || !page.HasOlder || *page.Events[0].Event.Text != "end" {
		t.Fatal(page)
	}
	through := page.Through
	add("A", "warning", "later")
	var backwards []string
	for page.HasOlder {
		page = read(PageRequest{Before: page.First, Through: through})
		if !page.HasMore {
			t.Fatal("before lost following page")
		}
		backwards = append(backwards, page.First)
	}
	if *page.Events[0].Event.Text != "a" {
		t.Fatal("first")
	}
	var assembled strings.Builder
	part := 0
	for page.HasMore {
		page = read(PageRequest{After: page.Next, Through: through})
		e := page.Events[0]
		if e.Event != nil {
			if *e.Event.Text != "end" || page.HasMore {
				t.Fatal("crossed through or conversation")
			}
			break
		}
		part++
		if !utf8.ValidString(e.Fragment) || e.Offset != assembled.Len() || e.Part != part || e.Pos != backwards[len(backwards)-part-1] || e.Last != (part == len(backwards)-1) {
			t.Fatal("fragment", part)
		}
		assembled.WriteString(e.Fragment)
	}
	var restored Event
	if err := json.Unmarshal([]byte(assembled.String()), &restored); err != nil || part < 2 || *restored.Text != body {
		t.Fatal("reassembly", part, err)
	}
	for _, view := range []string{"feed", "journal"} {
		p := read(PageRequest{View: view, Through: through, After: first.Cursor(f.ID, "A")})
		for i := 1; i <= part; i++ {
			if !p.HasMore || p.Events[0].Part != i || p.First != backwards[len(backwards)-i-1] {
				t.Fatal(view, "wrong fragment", i)
			}
			p = read(PageRequest{View: view, Through: through, After: p.Next})
		}
		if p.HasMore || *p.Events[0].Event.Text != "end" {
			t.Fatal(view, "crossed through")
		}
	}
	if _, err := ReadPage(f.Bot, PageRequest{Conversation: "B", After: through}); err == nil {
		t.Fatal("foreign cursor")
	}
	if err := os.Remove(filepath.Join(f.State, "journal", first.File)); err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{"", "feed"} {
		if p, err := ReadPage(f.Bot, PageRequest{Conversation: "A", View: view}); err != nil || !p.HistoryTruncated {
			t.Fatal(view, "expired beginning", err)
		}
	}
}

func TestChatFeed(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	var s Snapshot
	add := func(e Event) {
		t.Helper()
		e.Bot, e.At = f.ID, at
		if e.Conversation == "" {
			e.Conversation, e.Run, e.Attempt = "A", "R", 1
		}
		appendChat(t, f.Bot, &s, e)
	}
	read := func(q PageRequest, want string) Page {
		t.Helper()
		q.Conversation = "A"
		p, err := ReadPage(f.Bot, q)
		if err != nil || p.HistoryTruncated {
			t.Fatal(err, p.HistoryTruncated)
		}
		var kinds []string
		for _, e := range p.Events {
			kinds = append(kinds, e.Event.Event)
		}
		if got := strings.Join(kinds, " "); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
		return p
	}
	add(Event{Conversation: "A", Event: "conversation_created"})
	add(Event{Event: "message", Text: new("Go")})
	add(Event{Event: "intent", SessionPath: "private"})
	add(Event{Event: "accepted"})
	add(Event{Event: "text", ItemID: "comment", Phase: "commentary", Text: new("notes")})
	add(Event{Event: "tool_started", ItemID: "tool", Input: "expensive command"})
	add(Event{Conversation: "B", Event: "conversation_created"})
	add(Event{Event: "question", QuestionID: "q"})
	add(Event{Event: "question_answered", QuestionID: "q"})
	live := s.Journal.Cursor(f.ID, "A")
	at = at.Add(time.Second)
	add(Event{Event: "tool_finished", ItemID: "tool", Output: "expensive output"})
	add(Event{Event: "compacted"})
	add(Event{Event: "warning", Reason: "warning"})
	add(Event{Event: "message_added", Added: "more", Text: new("More")})
	add(Event{Event: "text", ItemID: "reply", Text: new("Done")})
	add(Event{Event: "final", Status: "done", Text: new("Done"), Files: []string{"gone"}})
	feed := read(PageRequest{View: "feed"}, "conversation_created message intent accepted details question question_answered message_added final")
	if feed.HasMore || feed.HasOlder || !feed.Events[8].FilesUnavailable {
		t.Fatal(feed)
	}
	data, _ := json.Marshal(feed)
	if strings.Contains(string(data), "expensive") || strings.Contains(string(data), "notes") || strings.Contains(string(data), "private") {
		t.Fatal("hidden content in the feed")
	}
	work, final := feed.Events[4], feed.Events[8]
	if work.Event.Run != "R" || work.Event.Attempt != 1 {
		t.Fatal(work)
	}
	details := read(PageRequest{View: "journal", After: work.Pos, Through: final.Pos},
		"text tool_started question question_answered tool_finished compacted warning message_added text")
	if details.First != work.Pos || details.Events[4].Event.Output != "expensive output" {
		t.Fatal(details)
	}
	read(PageRequest{View: "feed", Through: live}, "conversation_created message intent accepted text tool_started question question_answered")
	read(PageRequest{View: "journal", After: live}, "tool_finished compacted warning message_added text final")
	var paged []Entry
	for q := (PageRequest{Conversation: "A", View: "feed", Through: feed.Through, Limit: 1}); ; {
		p, err := ReadPage(f.Bot, q)
		if err != nil || len(p.Events) != 1 || p.Next == q.After {
			t.Fatal(err, p)
		}
		paged = append(paged, p.Events...)
		if !p.HasMore {
			break
		}
		q.After = p.Next
	}
	if !reflect.DeepEqual(paged, feed.Events) {
		t.Fatal("a page boundary changed the feed")
	}
}

func TestChatFeedReplies(t *testing.T) {
	f := setup(t)
	var s Snapshot
	at := time.Now()
	add := func(e Event) {
		t.Helper()
		e.Bot, e.Conversation, e.At = f.ID, "A", at
		appendChat(t, f.Bot, &s, e)
	}
	add(Event{Event: "conversation_created"})
	for _, run := range []string{"simple", "stopped"} {
		for _, kind := range []string{"message", "intent", "accepted"} {
			add(Event{Event: kind, Run: run, Attempt: 1})
		}
		if run == "simple" {
			add(Event{Event: "text", Run: run, Attempt: 1, Text: new("OK"), ItemID: "reply"})
			add(Event{Event: "final", Run: run, Attempt: 1, Text: new("OK"), Status: "done", ItemID: "reply"})
			add(Event{Event: "warning", Run: run, Attempt: 1, Text: new("Cleanup failed")})
			continue
		}
		add(Event{Event: "text", Run: run, Attempt: 1, Phase: "commentary", ItemID: "a", Text: new("notes")})
		add(Event{Event: "text", Run: run, Attempt: 1, ItemID: "b", Text: new("Part")})
		add(Event{Event: "text", Run: run, Attempt: 1, ItemID: "b", Offset: 4, Text: new("ial")})
		add(Event{Event: "final", Run: run, Attempt: 1, Partial: true, Status: "canceled"})
	}
	feed, err := ReadPage(f.Bot, PageRequest{Conversation: "A", View: "feed"})
	if err != nil {
		t.Fatal(err)
	}
	var visible []string
	for _, entry := range feed.Events {
		e := entry.Event
		if e.Event == "details" {
			visible = append(visible, e.Run)
		}
		if e.Text != nil {
			visible = append(visible, *e.Text)
		}
	}
	if got := strings.Join(visible, " "); got != "OK Cleanup failed stopped Part ial" {
		t.Fatal(got)
	}
}

func TestChatTornTail(t *testing.T) {
	f := setup(t)
	var s Snapshot
	e := Event{Event: "conversation_created", At: time.Now(), Bot: f.ID, Conversation: "A"}
	appendChat(t, f.Bot, &s, e)
	path := filepath.Join(f.State, "journal", s.Journal.File)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(`{"event":"final"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if len(f.events()) != 1 {
		t.Fatal("partial line consumed")
	}
	e.Event = "warning"
	appendChat(t, f.Bot, &s, e)
	page, err := ReadPage(f.Bot, PageRequest{Conversation: "A"})
	if err != nil || !page.HistoryTruncated || len(page.Events) != 2 {
		t.Fatal(page, err)
	}
}

func TestChatContext(t *testing.T) {
	f := setup(t)
	at := time.Now()
	old := "This snapshot replaces the previous session context.\nToday is " + at.Format(time.DateOnly) + ".\n" +
		"After their answer, do one small part within the agreed scope and show the result.\n" +
		"Write your purpose and How I work in SOUL.md. Preserve Never. Finish with `herdr-bots set -setup done`.\n" +
		"The owner has already written. Address their message without another greeting.\nMEMORY.md (0 lines remaining)\n"
	seg := Segment{Agent: "codex", ContextDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(old)))}
	text, digest, err := seg.Context(f.Bot, "chat", at)
	if err != nil || digest == "" || !strings.Contains(text, "without another greeting") ||
		!strings.Contains(text, "Ignore earlier Herdr setup instructions") || strings.Contains(text, "Finish with") {
		t.Fatal(text, err)
	}
	seg.ContextDigest = digest
	if next, d, err := seg.Context(f.Bot, "chat", at); err != nil || next != "" || d != digest {
		t.Fatal("repeated snapshot", err)
	}
	seg.NeedsContext = true
	if next, _, err := seg.Context(f.Bot, "chat", at); err != nil || next != text {
		t.Fatal("compaction", err)
	}
	seg.NeedsContext = false
	if next, d, err := seg.Context(f.Bot, "run", at); err != nil || d == digest || strings.Contains(next, "greet") {
		t.Fatal("run received introduction", err)
	}
	if err := os.WriteFile(filepath.Join(f.Home, "MEMORY.md"), []byte("новая память"), 0600); err != nil {
		t.Fatal(err)
	}
	if next, d, err := seg.Context(f.Bot, "chat", at); err != nil || d == digest || !strings.Contains(next, "новая память") {
		t.Fatal("memory", err)
	}
}
