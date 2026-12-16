package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/herdr"
)

func (f *fixture) published() []byte {
	data, err := os.ReadFile(filepath.Join(f.Root, "state/pub/status.json"))
	check(f.T, err)
	return data
}

func TestStartupPreservesNotices(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	r := f.queue("")
	f.pulse()
	f.complete(r)
	f.d = newServer(f.Config)
	check(t, f.d.publish())
	if !strings.Contains(string(f.published()), r.ID) {
		t.Fatal("forgot unread card before loading homes and Inbox")
	}
	path := filepath.Join(f.Root, "state/inbox.jsonl")
	check(t, os.Rename(path, path+".saved"))
	check(t, os.Mkdir(path, 0700))
	_, f.d.inboxErr = botrun.ReadInbox(t.Context(), f.Root, f.d.warn)
	f.executeBatch(f.planBatch())
	check(t, f.d.publish())
	var view struct{ Daemon struct{ InboxError string } }
	check(t, json.Unmarshal(f.published(), &view))
	if !strings.Contains(view.Daemon.InboxError, path) {
		t.Fatal("missing Inbox read error", view)
	}
	check(t, os.Remove(path))
	check(t, os.Rename(path+".saved", path))
	f.d.inboxErr = nil
	f.pulse()
	if data := string(f.published()); !strings.Contains(data, r.ID) || strings.Contains(data, path) {
		t.Fatal("lost unread card or stale Inbox error after restart", data)
	}
}

func TestPublishedStatus(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	r := f.queue("")
	f.pulse()
	f.respond(r, strings.Repeat("я", 301))
	f.pulse()
	a, next := f.rule("event"), f.rule("hour")
	a.RunsIn = "new"
	next.Trigger = automation.Trigger{Schedule: "hourly"}
	next.Since = f.now
	f.rules(a, next)
	f.event(1)
	f.pulse()
	if len(f.sent) != 2 {
		t.Fatal(f.sent)
	}
	for _, r = range f.runs() {
		if r.Automation == a.ID {
			break
		}
	}
	f.accept(r)
	f.pulse()
	f.d.homes[f.ID].slot(r.Conversation).view.Questions = []botjournal.Event{{QuestionID: "question"}}
	check(t, f.d.publish())
	data := f.published()
	t.Logf("status.json %s", data)
	var view struct {
		Bots  []botView
		Inbox struct {
			Unread int
			Items  []struct{ Preview string }
		}
	}
	check(t, json.Unmarshal(data, &view))
	b := view.Bots[0]
	if !b.Ready || b.Needs != 1 || b.MainConversation != f.state().MainConversation || b.Questions != 1 || b.Next.Name != next.Name ||
		view.Inbox.Unread != 1 || utf8.RuneCountInString(view.Inbox.Items[0].Preview) != 300 {
		t.Fatal(string(data))
	}
	check(t, botrun.Ack(t.Context(), f.Root, f.ID, f.d.warn, f.inbox()[0].ID))
	f.pulse()
	if !strings.Contains(string(f.published()), `"unread":0`) {
		t.Fatal(string(f.published()))
	}
}

func TestRetiredStatus(t *testing.T) {
	f := setup(t, "codex")
	f.pulse()
	f.d.cards = []botrun.Card{{Bot: f.ID, Body: "private"}}
	check(t, os.Rename(f.State, f.State+".removed"))
	check(t, os.WriteFile(filepath.Join(f.Root, "state/pub/status.json"), []byte("{}"), 0600))
	for range 2 {
		check(t, f.d.publish())
		if data := string(f.published()); strings.Contains(data, f.ID) || strings.Contains(data, "private") {
			t.Fatal(data)
		}
		delete(f.d.homes, f.ID)
	}
}

func TestStatusLongRule(t *testing.T) {
	f := setup(t, "codex")
	f.pulse()
	name := strings.Repeat("я", 1<<18)
	b := &f.d.homes[f.ID].view
	b.Next = &slot{Name: name}
	b.Waiting = []waitView{{Name: name}}
	check(t, f.d.publish())
	var v struct{ Bots []botView }
	check(t, json.Unmarshal(f.published(), &v))
	if len(v.Bots) != 1 || len(v.Bots[0].Waiting) != 1 || b.Waiting[0].Name != name {
		t.Fatal("lost the bot, a waiting run or the original name")
	}
	got := v.Bots[0]
	for _, s := range []string{got.Next.Name, got.Waiting[0].Name} {
		if utf8.RuneCountInString(s) != 60 {
			t.Error(len(s))
		}
	}
}

func TestStatusSize(t *testing.T) {
	f := setup(t, "codex")
	f.pulse()
	for i := range 5200 {
		f.d.cards = append(f.d.cards, botrun.Card{ID: fmt.Sprint(i), Bot: f.ID, Kind: "result", Read: i%2 == 1,
			At: f.now.Add(-time.Duration(i) * time.Hour), Title: strings.Repeat("ъ", 88), Body: strings.Repeat("😀", 340)})
	}
	check(t, f.d.publish())
	data := f.published()
	var view struct {
		More  bool
		Inbox struct {
			Unread int
			Items  []struct {
				ID, Preview string
				Read        bool
			}
		}
	}
	check(t, json.Unmarshal(data, &view))
	items := view.Inbox.Items
	if len(data) >= 1<<20 || !view.More || view.Inbox.Unread != 2600 || len(items) == 0 || len(items) > 1000 || items[0].ID != "0" || !utf8.Valid(data) {
		t.Fatal(len(data), len(items), view.More, view.Inbox.Unread)
	}
	for _, row := range items {
		if row.Read || utf8.RuneCountInString(row.Preview) > 300 {
			t.Fatal(row)
		}
	}
}

func TestInboxHistory(t *testing.T) {
	f := setup(t, "codex")
	f.pulse()
	body, title := strings.Repeat("я", 300), strings.Repeat("я", 50000)
	for i := range 10000 {
		f.d.cards = append(f.d.cards, botrun.Card{Bot: f.ID, ID: fmt.Sprint(i), Read: i != 9999, Body: body})
	}
	for i := range 100 {
		f.d.cards[i].Title = title
	}
	check(t, f.d.publish())
	var view struct {
		More  bool
		Inbox struct{ Items []botrun.Card }
	}
	check(t, json.Unmarshal(f.published(), &view))
	items := view.Inbox.Items
	if view.More || len(items) != 101 || items[99].ID != "99" || items[100].ID != "9999" {
		t.Fatal(view.More, len(items))
	}
}

func TestReservations(t *testing.T) {
	f := setup(t, "codex")
	first := f.Bot
	for i := range 4 {
		if i > 0 {
			b, err := bot.New(t.Context(), f.Root, fmt.Sprint("other", i), "Demo", "", f.Agent, bot.TrustHome)
			check(t, err)
			f.Bot, err = b.Set(bot.Change{Setup: new("done"), Tidy: new(false)})
			check(t, err)
			p := batch{Config: f.Config, Bot: f.Bot}
			check(t, p.recoverJournal(t.Context()))
		}
		a := f.rule("probe")
		a.Agent, a.RunsIn = &agent.Profile{Agent: "claude"}, "new"
		f.rules(a)
		for j := range 2 {
			r := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, UUID: fmt.Sprint(j), Job: "run", Now: f.now}.Queue().Run
			_, err := botrun.Create(t.Context(), f.Bot, r)
			check(t, err)
		}
	}
	f.pulse()
	seen := map[string]bool{}
	for _, r := range f.runs() {
		if r.Status == "running" {
			seen[r.Bot] = true
		}
	}
	if len(f.sent) != 3 || len(seen) != 3 {
		t.Fatal(f.sent)
	}
	f.Bot = first
	owner := f.queue("")
	f.pulse()
	if len(f.sent) != 4 || f.load(owner).Status != "running" {
		t.Fatal(f.sent, f.load(owner))
	}
	f.restart()
	f.d.plan(f.d.read())
	slots := 0
	for _, h := range f.d.homes {
		slots += h.slots
	}
	if slots != 3 {
		t.Fatal("lost reservations after restart", slots)
	}
}

func TestOnceWaitingForAgent(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	a := f.rule("once")
	a.RunsIn, a.Agent = "new", &agent.Profile{Agent: "codex"}
	f.rules(a)
	f.event(1)
	f.pulse()
	r, v := f.runs()[1], f.d.homes[f.ID].view
	if !v.Ready || r.Status != "queued" || len(f.sent) != 0 || len(v.Waiting) != 1 || v.Waiting[0].ID != r.ID ||
		v.Waiting[0].Status != "not_ready" || !strings.Contains(string(f.published()), `"agentName":"Codex"`) || dropItems([]botView{v}, false) {
		t.Fatal(r.Status, v.Waiting)
	}
}

func TestReadyAfterWorking(t *testing.T) {
	f := setup(t, "claude")
	r := f.queue("")
	f.pulse()
	f.accept(r)
	f.pulse()
	if f.state().Ready["claude"] {
		t.Fatal("working is not final")
	}
	f.respond(r, "hi")
	f.restart()
	f.pulse()
	if !f.state().Ready["claude"] {
		t.Fatal("lost final")
	}
}

func TestSourceError(t *testing.T) {
	f := setup(t, "codex")
	f.pulse()
	f.d.update(herdr.Update{Err: fmt.Errorf("hc offline")})
	check(t, f.d.publish())
	if !strings.Contains(string(f.published()), `"message":"hc offline"`) {
		t.Fatal(string(f.published()))
	}
	f.pulse()
	if strings.Contains(string(f.published()), "hc offline") {
		t.Fatal(string(f.published()))
	}
}
