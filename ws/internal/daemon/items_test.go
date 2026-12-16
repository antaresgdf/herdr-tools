package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/install"
)

func (f *fixture) item(conversation string) botitem.Item {
	if conversation == "" {
		conversation = f.state().MainConversation
	}
	f.Helper()
	i, err := botitem.Update(f.Context(), f.Bot, 0, func(i *botitem.Item) error {
		return i.Apply(botitem.Change{Event: botitem.Event{Kind: "add", By: "bot"}, Title: "Release", DoneMeans: "Published",
			Chat: botitem.Chat{Conversation: conversation}})
	})
	check(f.T, err)
	return i
}

func (f *fixture) request(i botitem.Item, action, via string) botrun.Run {
	f.Helper()
	r := botrun.Request{Bot: f.ID, Conversation: i.Chat.Conversation, UUID: bot.UUID(), Profile: f.Agent, Now: f.now, Text: "Yes", Item: i.N,
		Action: action, Via: via, AskedAt: i.Ask.AskedAt}.Queue().Run
	_, err := botitem.Update(f.Context(), f.Bot, i.N, func(i *botitem.Item) error {
		e := botitem.Event{By: "owner", Kind: action, Run: r.ID, Text: r.Prompt}
		if err := i.Apply(botitem.Change{Event: e, Via: via, AskedAt: r.AskedAt.Format(time.RFC3339Nano)}); err != nil {
			return err
		}
		return e.WriteRun(f.Root, r)
	})
	check(f.T, err)
	return r
}

func TestItemWriteFailure(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "herdr-bots")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/herdr-bots").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, tc := range []struct{ action, blocked, status, by string }{
		{"done", "runs", "done", "owner"}, {"cancel", "rules", "canceled", "owner"}, {"done", "items", "done", "owner"},
		{"comment", "items", "planned", "owner"}, {"answer", "items", "working", "owner"},
		{"done", "items", "done", "bot"}, {"done", "rules", "done", "bot"},
		{"rm", "rules", "working", "herdr"}, {"rm", "items", "working", "herdr"}, {"edit", "items", "working", "herdr"},
	} {
		t.Run(tc.by+"/"+tc.action+"/"+tc.blocked, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			i := f.item("")
			home := t.TempDir()
			root := install.BotsDir(home)
			check(t, os.MkdirAll(filepath.Dir(root), 0700))
			check(t, os.Symlink(f.Root, root))
			file := filepath.Join(f.Home, "SOUL.md")
			args := []string{"item", tc.action, "-bot", f.ID, "-via", "panel"}
			a := f.rule("wake")
			a.Item = i.N
			switch tc.action {
			case "answer":
				i = f.ask(i.N, "Ready?")
				args = append(args, "-asked-at", i.Ask.AskedAt.Format(time.RFC3339Nano), "-option", "No")
			case "comment":
				args = append(args, "-text", "See\n"+file, "-file", file)
			default:
				f.rules(a)
				f.changeItem(i.N, botitem.Change{Status: "waiting", Waiting: botitem.Waiting{Wake: a.ID, Note: "CI"}})
				i = f.show(i.N)
				switch tc.action {
				case "cancel":
					args = append(args, "-reason", "Later")
				case "rm":
					args = []string{"automations", "rm", "-bot", f.ID, a.ID}
				case "edit":
					args = []string{"automations", "edit", "-bot", f.ID, "-item", "0", a.ID}
				}
			}
			if tc.by != "herdr" {
				args = append(args, "1")
			}
			dir := filepath.Join(f.Root, "state", tc.blocked)
			if tc.blocked == "rules" {
				dir = f.Home
			}
			var address botrun.Address
			if tc.by == "bot" {
				r := f.queue("")
				f.pulse()
				address = f.accept(r).address
				f.sent = nil
			}
			nruns := len(f.runs())
			call := func() (int, string, string) {
				cmd := exec.CommandContext(t.Context(), bin, args...)
				cmd.Env = []string{"HOME=" + home}
				if tc.by == "bot" {
					cmd.Env = append(cmd.Env, "HERDR_BOT_ID="+f.ID, "HERDR_CONVERSATION_ID="+address.Conversation, "HERDR_RUN_ID="+address.Run, fmt.Sprint("HERDR_ATTEMPT=", address.Attempt))
				}
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				out, _ := cmd.Output()
				return cmd.ProcessState.ExitCode(), strings.TrimSpace(string(out)), stderr.String()
			}
			check(t, os.Chmod(dir, 0500))
			defer os.Chmod(dir, 0700)
			code, id, warning := call()
			first := f.show(i.N)
			rejected := tc.blocked == "runs" || tc.by == "bot" && tc.blocked == "items" || tc.action == "rm" && tc.blocked == "rules"
			if rejected {
				_, err := automation.Show(f.Bot, a.ID)
				if code != 1 || len(f.runs()) != nruns || !reflect.DeepEqual(first, i) || err != nil {
					t.Fatal(code, first, err)
				}
				check(t, os.Chmod(dir, 0700))
				code, id, warning = call()
			} else {
				p := f.d.plan(f.d.read())[0]
				err := p.execute(t.Context())
				f.d.finish(p, err)
				if err == nil || len(f.sent) != 0 {
					t.Fatal("did not wait for repair", err, f.sent)
				}
				check(t, os.Chmod(dir, 0700))
			}
			if code != 0 || !(rejected && tc.action == "rm") && !strings.Contains(warning, "warning:") {
				t.Fatal(code, id, warning)
			}
			if tc.by == "bot" {
				f.respond(f.runs()[1], "NO_REPLY")
			}
			f.restart()
			if tc.action != "edit" {
				f.event(1)
			}
			f.pulse()
			got := f.show(i.N)
			if got.Status != tc.status || len(got.Events) != len(i.Events)+1 || got.Waiting.Wake != "" {
				t.Fatal(got)
			}
			e := got.Events[len(i.Events)]
			if tc.by != "owner" {
				if e.By != tc.by || len(f.runs()) != nruns || len(f.sent) != 0 {
					t.Fatal(e, f.runs())
				}
			} else if e.By != "owner" || e.Kind != tc.action || e.Run != id || len(f.runs()) != 2 || len(f.sent) != 1 ||
				!e.At.Equal(f.runs()[1].CreatedAt) || f.runs()[1].ID != id || f.runs()[1].Status != "running" {
				t.Fatal(e, f.runs(), f.sent)
			}
			if tc.action == "comment" && (e.Text != "See\n"+file || !slices.Equal(e.Files, []string{file})) ||
				tc.action == "cancel" && got.CloseNote != "Later" || tc.action == "answer" && e.Text != "No" {
				t.Fatal(e)
			}
			if got.Closed() {
				if rules, err := automation.List(f.Bot); err != nil || len(rules) != 0 {
					t.Fatal(rules, err)
				}
				f.changeItem(i.N, botitem.Change{Status: "working"})
				f.rules(a)
				f.pulse()
				if _, err := automation.Show(f.Bot, a.ID); err != nil || f.show(i.N).Status != "working" {
					t.Fatal("replayed a close after reopen", err)
				}
			}
		})
	}
}

func TestItemTarget(t *testing.T) {
	for _, tc := range []struct{ state, via, action string }{
		{"live", "panel", "comment"}, {"expired", "panel", "comment"},
		{"restart", "terminal", "comment"}, {"restart", "panel", "done"}, {"live", "panel", "cancel"},
	} {
		t.Run(tc.state+"/"+tc.action, func(t *testing.T) {
			f := setup(t, "codex")
			f.ready()
			a := f.rule("new")
			a.RunsIn, a.Agent = "new", &agent.Profile{Agent: "claude", Model: "other"}
			f.rules(a)
			original := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Job: "run", Now: f.now, UUID: "trial"}.Queue().Run
			_, createErr := botrun.Create(t.Context(), f.Bot, original)
			check(t, createErr)
			f.pulse()
			f.respond(original, "NO_REPLY")
			original = f.load(original)
			i := f.item(original.Conversation)
			if tc.state == "expired" {
				check(t, original.Remove(t.Context(), f.Bot))
			}
			if tc.state != "live" {
				f.restart()
			}
			_, err := f.Set(bot.Change{Paused: new(true)})
			check(t, err)
			r := f.request(i, tc.action, tc.via)
			f.pulse()
			got := f.load(r)
			if got.Status != "running" || got.Conversation != original.Conversation || got.Session != original.Session || got.Agent != original.Agent {
				t.Fatal(got)
			}
			f.accept(r)
			check(t, got.Attach(t.Context(), f.Bot, []string{filepath.Join(f.Home, "SOUL.md")}))
			f.respond(r, "Noted")
			f.pulse()
			path := filepath.Join(f.Root, "state/items/1.json")
			before, err := os.Stat(path)
			check(t, err)
			f.restart()
			f.pulse()
			after, err := os.Stat(path)
			check(t, err)
			if !os.SameFile(before, after) {
				t.Error("replayed a delivered comment")
			}
			i, err = botitem.Show(f.Root, f.ID, i.N)
			check(t, err)
			if len(i.Events) != 3 || i.Events[1].Run != r.ID || i.Events[2].Run != r.ID || i.Events[2].By != "bot" ||
				i.Events[2].Text != "Noted" || i.Events[2].Kind != "comment" || len(i.Events[2].Files) != 1 ||
				(len(f.inbox()) == 1) != (tc.via == "terminal") {
				t.Fatal(i.Events, f.inbox())
			}
			_, err = os.Stat(i.Events[2].Files[0])
			check(t, err)
		})
	}
}

func TestItemDuringTrial(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	a := f.rule("new")
	a.RunsIn, a.Agent = "new", &agent.Profile{Agent: "claude"}
	f.rules(a)
	probe := botrun.Request{Bot: f.ID, Conversation: f.state().MainConversation, Rule: &a, Job: "run", Now: f.now, UUID: "probe"}.Queue().Run
	_, err := botrun.Create(t.Context(), f.Bot, probe)
	check(t, err)
	f.pulse()
	f.accept(probe)
	f.now = f.now.Add(time.Second)
	r := f.request(f.item(probe.Conversation), "comment", "panel")
	f.pulse()
	if len(f.sent) != 1 || f.load(r).Status != "queued" {
		t.Fatal("did not wait for the item's busy conversation", f.sent)
	}
	check(t, automation.Remove(t.Context(), f.Bot, a.ID))
	f.respond(probe, "ok")
	f.pulse()
	if got := f.load(r); got.Conversation != probe.Conversation || got.Agent != *a.Agent || got.Status != "running" {
		t.Fatal(got)
	}
}

func TestItemSummary(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	r := f.queue("")
	f.pulse()
	f.accept(r)
	f.d.homes[f.ID].slot(r.Conversation).view.Questions = []botjournal.Event{{QuestionID: "q"}}
	dir := filepath.Join(f.Root, "state/items")
	check(t, os.MkdirAll(dir, 0700))
	write := func(i botitem.Item) {
		i.Bot = f.ID
		data, err := json.Marshal(i)
		check(t, err)
		check(t, os.WriteFile(filepath.Join(dir, fmt.Sprint(i.N, ".json")), data, 0600))
	}
	var list []botitem.Item
	var fixture struct{ Bots []struct{ Items []any } }
	for name, dst := range map[string]any{"item-list": &list, "status": &fixture} {
		data, err := os.ReadFile("../../../mods/herdr-bots/fixtures/" + name + ".json")
		check(t, err)
		check(t, json.Unmarshal(data, dst))
	}
	for _, i := range list {
		write(i)
		if i.Status == "waiting" {
			a := f.rule("wake")
			a.ID, a.Item = i.Waiting.Wake, i.N
			f.rules(a)
		}
	}
	var s struct {
		Bots []struct {
			Items []any
			Needs int `json:"needsYou"`
		}
		More  bool
		Inbox struct {
			Unread int
			Items  []any
		}
	}
	f.pulse()
	check(t, json.Unmarshal(f.published(), &s))
	if s.More || s.Bots[0].Needs != 2 || !reflect.DeepEqual(s.Bots[0].Items, fixture.Bots[0].Items) || len(f.inbox()) != 0 {
		t.Fatal(string(f.published()))
	}
	question := strings.Repeat("я", 1100)
	for j := range 500 {
		i := list[0]
		i.N, i.Ask.Question = j+1, question
		write(i)
	}
	f.pulse()
	data := f.published()
	check(t, json.Unmarshal(data, &s))
	if len(data) >= 1<<20 || !s.More || s.Bots[0].Needs != 501 || len(s.Bots[0].Items) != 500 {
		t.Fatal(len(data), s.More, s.Bots[0].Needs, len(s.Bots[0].Items))
	}
	all, err := botitem.List(f.Root, f.ID, true)
	check(t, err)
	if len(all) != 500 || slices.ContainsFunc(all, func(i botitem.Item) bool { return i.Ask.Question != question }) {
		t.Fatal("lost full questions")
	}
	t.Logf("status.json %d bytes, %d full questions", len(data), len(all))
	b := &f.d.homes[f.ID].view
	b.Items = append(b.Items, itemView{N: 501, Status: "working", Title: "Build"})
	long := strings.Repeat("😀", 300)
	for n := range 3000 {
		id := fmt.Sprintf("r_%064d", n)
		f.d.cards = append(f.d.cards, botrun.Card{Bot: f.ID, ID: id, Run: id, Body: long, Title: long})
	}
	check(t, f.d.publish())
	data = f.published()
	check(t, json.Unmarshal(data, &s))
	if len(data) >= 1<<20 || !s.More || s.Bots[0].Needs != 501 || len(s.Bots[0].Items) != 500 ||
		s.Inbox.Unread != 3000 || len(s.Inbox.Items) >= 1000 || len(b.Items) != 501 {
		t.Fatal(len(data), s.More, s.Bots[0].Needs, len(s.Bots[0].Items), s.Inbox.Unread, len(s.Inbox.Items))
	}
}
