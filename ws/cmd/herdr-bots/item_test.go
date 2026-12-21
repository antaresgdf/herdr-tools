package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/testutil"
)

func m2b(c command) {
	for _, tc := range []struct {
		name string
		test func(command, bot.Bot)
	}{
		{"tools", toolCommands}, {"items", itemActions},
		{"damage", damagedItems},
		{"usage", itemUsage},
		{"answers", answers},
		{"retry", retryAnswer},
		{"owner", ownerActions},
		{"once", itemOnce},
		{"window", itemWindow},
		{"watch-pr", watchPR},
		{"work", workerCommands},
		{"roles", agentRoles},
		{"rm", removeItems},
	} {
		c.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			c := command{t, c.bin, install.BotsDir(os.Getenv("HOME"))}
			c.ok("new", "-trust", "-name", "Demo", "-agent", "codex", "demo")
			b, err := bot.Load(c.root, "demo")
			must(t, err)
			c.active(b)
			tc.test(c, b)
		})
	}
}

func (c command) active(b bot.Bot) {
	c.Helper()
	c.state("bots/"+b.ID+"/state.json", `{"mainConversation":"main","conversations":{"main":{"bot":"`+b.ID+`","id":"main"}}}`)
	c.asBot(b)
	c.create(b, botrun.Run{ID: "r_active_" + b.Slug, Bot: b.ID, Conversation: "main", Attempt: 1, Status: "running", Phase: "accepted", Agent: b.Agent})
}

func (c command) asOwner() {
	for _, key := range []string{"HERDR_BOT_ID", "HERDR_CONVERSATION_ID", "HERDR_RUN_ID", "HERDR_ATTEMPT"} {
		c.Setenv(key, "")
	}
}

func (c command) asBot(b bot.Bot) {
	c.Setenv("HERDR_BOT_ID", b.ID)
	c.Setenv("HERDR_RUN_ID", "r_active_"+b.Slug)
	c.Setenv("HERDR_CONVERSATION_ID", "main")
	c.Setenv("HERDR_ATTEMPT", "1")
}

func (c command) jobs() ([]botrun.Run, error) {
	runs, err := botrun.List(c.root)
	return slices.DeleteFunc(runs, func(r botrun.Run) bool { return strings.HasPrefix(r.ID, "r_active_") }), err
}

func watchPR(c command, b bot.Bot) {
	c.addItem()
	for _, line := range []string{"repo#1", "a/b", "a/b#0", "a/b#1#2", "-for 0 a/b#1", "-for -1s a/b#1", "-for bad a/b#1", "-item 0 a/b#1"} {
		c.problem(2, append([]string{"automations", "watch-pr", "-json"}, strings.Fields(line)...)...)
	}
	c.problem(3, "automations", "watch-pr", "-json", "-item", "2", "a/b#1")
	const ref = "acme/api#87"
	id := strings.TrimSpace(c.ok("automations", "watch-pr", "-item", "1", "-for", "2h", ref))
	r, err := automation.Show(b, id)
	must(c.T, err)
	if !r.Enabled || !r.Trigger.Once || r.Item != 1 || !strings.Contains(encode(c.T, r.Trigger), `"pr":"acme/api#87"`) ||
		r.RunsIn != "new" || r.ResultsTo != "herdr" || time.Until(r.Trigger.By) < 119*time.Minute || time.Until(r.Trigger.By) > 2*time.Hour {
		c.Fatal(r)
	}
	c.ok("item", "set", "-status", "waiting", "-note", "CI", "-wake", id, "1")
	c.ok("automations", "rm", id)
	if c.first(b).Status != "working" {
		c.Fatal(c.first(b))
	}
	id = decode[map[string]string](c.T, c.ok("automations", "watch-pr", "-bot", b.Slug, "-json", ref))["id"]
	r, err = automation.Show(b, id)
	must(c.T, err)
	if !r.Trigger.By.IsZero() || r.Item != 0 || !r.Trigger.Once {
		c.Fatal(r)
	}
	id = strings.TrimSpace(c.ok("automations", "watch-pr", "-item", "1", ref))
	r, err = automation.Show(b, id)
	must(c.T, err)
	must(c.T, automation.FinishOnce(c.Context(), b, r, true))
	c.problem(3, "item", "set", "-json", "-status", "waiting", "-note", "CI", "-wake", id, "1")
	if c.first(b).Status != "working" {
		c.Fatal("PR accepted before -wake left the item waiting")
	}
}

func removeItems(c command, b bot.Bot) {
	c.addItem()
	c.asOwner()
	c.ok("rm", "-bot", b.ID, "-yes")
	if _, err := botitem.Show(c.root, b.ID, 1); !errors.Is(err, os.ErrNotExist) {
		c.Fatal(err)
	}
}

func itemActions(c command, b bot.Bot) {
	c.equal(c.ok("item", "list", "-json"), "[]")
	add := []string{"item", "add", "-json", "-bot", b.Slug, "-title", "Report", "-description", "For Friday", "-done-means", "Published"}
	item := decode[struct {
		N                                          int
		Bot, Title, Description, DoneMeans, Status string
		Chat                                       struct{ Conversation string }
	}](c.T, c.ok(add...))
	if item.N != 1 || item.Bot != b.ID || item.Title != "Report" || item.Description != "For Friday" ||
		item.DoneMeans != "Published" || item.Status != "planned" || item.Chat.Conversation != "main" {
		c.Fatal(item)
	}
	dir := c.TempDir()
	c.Chdir(dir)
	file := filepath.Join(dir, "why now")
	testutil.WriteFile(c.T, "report.md", "report")
	testutil.WriteFile(c.T, "file-ref", "link")
	testutil.WriteFile(c.T, file, "Still waiting\nfor review")
	c.ok("item", "set", "-status", "working", "-comment-file", file, "1")
	c.ok("item", "comment", "-text", "Details", "-file", file, "-file", "report.md", "1")
	for _, kind := range []string{"file", "pr", "url", "run", "automation"} {
		c.ok("item", "link", "-"+kind, kind+"-ref", "1")
	}
	if i := c.first(b); !slices.Equal(i.Events[2].Files, []string{file, filepath.Join(dir, "report.md")}) || i.Links[0].Ref != filepath.Join(dir, "file-ref") {
		c.Fatal(i)
	}
	show := c.ok("item", "show", "-bot", b.ID, "1")
	for _, part := range []string{"Still waiting\nfor review", "Published", "For Friday", "Details", file, "report.md", "file-ref", "pr-ref", "url-ref", "run-ref", "automation-ref"} {
		if !strings.Contains(show, part) {
			c.Error(part, show)
		}
	}
	c.ok("item", "cancel", "-reason", "Superseded", "1")
	c.equal(c.ok("item", "list", "-json"), "[]")
	if !strings.Contains(c.ok("item", "list", "-all"), "canceled") {
		c.Fatal("finished item missing")
	}
	c.asOwner()
	c.problem(6, "item", "set", "-json", "-bot", b.ID, "-status", "planned", "1")
	c.ok("item", "set", "-bot", b.ID, "-status", "working", "1")
	c.problem(6, "item", "set", "-json", "-bot", b.ID, "-status", "working", "1")
	if rows, err := os.ReadDir(filepath.Join(c.root, "state/runs")); len(rows) != 1 || rows[0].Name() != "r_active_demo.json" || err != nil {
		c.Fatal(rows, err)
	}
}

func (c command) addItem() {
	c.Helper()
	c.ok("item", "add", "-title", "Release", "-done-means", "Ready")
}

func damagedItems(c command, b bot.Bot) {
	c.state("items/1.json", "{")
	c.addItem()
	testutil.WriteFile(c.T, filepath.Join(b.Home, "MEMORY.md"), "remember")
	out, err := botjournal.Context(b, "codex", "chat", time.Now())
	if err == nil || !strings.Contains(err.Error(), "#1") {
		c.Fatal(err)
	}
	for _, want := range []string{"Today is", "Address the owner's request first", "remember", "#2 planned Release"} {
		if !strings.Contains(out, want) {
			c.Error(out, want)
		}
	}
	var list, stderr bytes.Buffer
	if code := run(c.Context(), []string{"item", "list", "-json"}, nil, &list, &stderr); code != 0 || !strings.Contains(list.String(), "Release") ||
		!strings.Contains(stderr.String(), "#1") {
		c.Error(code, list.String(), stderr.String())
	}
	c.problem(1, "item", "show", "-json", "1")
	if err := botitem.Remove(c.Context(), c.root, b.ID); err == nil || !strings.Contains(err.Error(), "items/1.json") {
		c.Fatal("missing damaged item path", err)
	}
	c.problem(3, "item", "show", "-json", "2")
	c.problem(1, "item", "show", "-json", "1")
}

func (c command) first(b bot.Bot) botitem.Item {
	c.Helper()
	return decode[botitem.Item](c.T, c.ok("item", "show", "-json", "-bot", b.ID, "1"))
}

func (c command) ask(question string) string {
	c.Helper()
	i := decode[botitem.Item](c.T, c.ok("item", "set", "-json", "-status", "needs-you", "-ask", question,
		"-option", "Yes", "-option", "No", "-recommended", "Yes", "1"))
	if i.Status != "needs_you" || i.Ask.Question != question || i.Ask.Recommended != "Yes" || i.Ask.AskedAt.IsZero() ||
		!slices.Equal(i.Ask.Options, []string{"Yes", "No"}) {
		c.Fatal(i)
	}
	return i.Ask.AskedAt.Format(time.RFC3339Nano)
}

func (c command) owner(b bot.Bot, sub string, flags ...string) botrun.Run {
	c.Helper()
	args := append([]string{"item", sub, "-bot", b.ID, "-json"}, flags...)
	id := decode[map[string]string](c.T, c.ok(append(args, "1")...))["id"]
	r, err := botrun.Load(c.root, id)
	if err != nil || r.Bot != b.ID || r.ID != id || r.Item != 1 || r.Action != sub || r.Source != "owner" ||
		r.Status != "queued" || r.RunsIn != "chat" || r.Terminal != "" || r.Session != "" || r.Agent != b.Agent {
		c.Fatal(args, r, err)
	}
	i := c.first(b)
	e := i.Events[len(i.Events)-1]
	if e.Run != r.ID || e.By != "owner" || e.Kind != sub {
		c.Fatal(e, r)
	}
	return r
}

func itemUsage(c command, b bot.Bot) {
	c.addItem()
	for _, line := range []string{
		"add -title x", "add -done-means y", "add -title x -done-means y extra",
		"show 0", "show x", "list 1", "answer -via telegram -text x 1", "set -status done 1",
		"set -status needs-you -option Yes 1", "set -status needs-you -ask Q 1",
		"set -status needs-you -ask Q -option Yes -recommended Other 1",
		"set -status waiting -note CI 1", "set -status waiting -wake a_1 1",
		"set -status working -ask Q -option Yes 1", "set -status planned -wake x 1",
		"set -status working -comment x -comment-file y 1", "comment -file x 1", "comment -via= -text x 1",
		"set -status working -comment-file= 1", "set -status working -comment= -comment-file file 1",
		"cancel 1", "link 1", "link -pr a -url b 1", "link -run a -run b 1",
		"link -file missing 1", "comment -text ok -file missing 1",
	} {
		args := strings.Fields(line)
		c.problem(2, append([]string{"item", args[0], "-json"}, args[1:]...)...)
	}
	c.problem(3, "item", "show", "-json", "2")
	c.problem(3, "item", "set", "-json", "-status", "working", "-comment-file", "absent", "1")
	c.problem(6, "item", "answer", "-json", "-text", "mine", "1")
	c.Setenv("HERDR_ATTEMPT", "")
	c.problem(6, "item", "add", "-json", "-title", "x", "-done-means", "y")
	c.Setenv("HERDR_ATTEMPT", "1")
	c.asOwner()
	for _, line := range []string{"set -status working 1", "link -pr x 1", "add -title x -done-means y"} {
		args := strings.Fields(line)
		c.problem(6, append([]string{"item", args[0], "-json", "-bot", b.Slug}, args[1:]...)...)
	}
	other := decode[bot.Bot](c.T, c.ok("new", "-trust", "-agent", "codex", "-name", "Other", "-json", "other"))
	c.problem(3, "item", "done", "-json", "-bot", other.ID, "1")
	c.problem(3, "item", "show", "-json", "-bot", other.Slug, "1")
	c.equal(c.ok("item", "list", "-json", "-bot", other.ID), "[]")
	c.Setenv("HERDR_BOT_ID", other.ID)
	c.problem(6, "item", "done", "-json", "-bot", b.ID, "1")
	c.problem(6, "item", "comment", "-json", "-bot", b.Slug, "-text", "foreign", "1")
	if i := c.first(b); i.Status != "planned" || len(i.Events) != 1 {
		c.Fatal(i)
	}
}

func answers(c command, b bot.Bot) {
	c.addItem()
	old := c.ask("First?")
	stamp := c.ask("Second?")
	c.asOwner()
	for _, flag := range []string{"-option", "-text"} {
		if msg := c.problem(2, "item", "answer", "-json", "-via", "panel", "-bot", b.ID, "-asked-at", old, flag, "Yes", "1"); msg != "Question changed" {
			c.Error(msg)
		}
		c.problem(2, "item", "answer", "-json", "-via", "panel", "-bot", b.ID, flag, "Yes", "1")
	}
	c.problem(2, "item", "answer", "-bot", b.ID, "-json", "-option", "unknown", "1")
	c.problem(2, "item", "answer", "-bot", b.ID, "-json", "-option", "No", "-text", "Yes", "1")
	c.problem(2, "item", "answer", "-bot", b.ID, "-json", "-option", "No", "-option", "Yes", "1")
	c.problem(2, "item", "answer", "-bot", b.ID, "-json", "-text", " ", "1")
	if rows, err := c.jobs(); err != nil || len(rows) != 0 {
		c.Fatal(rows, err)
	}
	r := c.owner(b, "answer", "-text", "Please wait")
	i := c.first(b)
	if r.Via != "terminal" || r.ResultsTo != "herdr" || r.Prompt != "Please wait" || r.AskedAt.Format(time.RFC3339Nano) != stamp ||
		i.Status != "working" || i.Ask.Question != "" || i.Events[3].Text != r.Prompt {
		c.Fatal(r, i)
	}
	c.problem(2, "item", "answer", "-bot", b.ID, "-json", "-text", "again", "1")
	c.asBot(b)
	stamp = c.ask("Third?")
	c.asOwner()
	next := c.owner(b, "answer", "-via", "panel", "-asked-at", stamp, "-option", "Yes")
	if next.ID == r.ID || next.Via != "panel" || next.ResultsTo != "none" || next.Prompt != "Yes" ||
		!strings.HasPrefix(next.Message(), "[herdr-bots item: #1 answer via panel · ") {
		c.Fatal(next)
	}
}

func retryAnswer(c command, b bot.Bot) {
	c.addItem()
	stamp := c.ask("Ready?")
	c.asOwner()
	dir := filepath.Join(c.root, "state/items")
	must(c.T, os.Chmod(dir, 0o500))
	defer os.Chmod(dir, 0o700)
	var out, stderr bytes.Buffer
	if code := run(c.Context(), []string{"item", "answer", "-bot", b.ID, "-json", "-via", "panel", "-asked-at", stamp, "-option", "Yes", "1"}, nil, &out, &stderr); code != 0 || !strings.Contains(stderr.String(), "warning:") {
		c.Fatal(code, out.String(), stderr.String())
	}
	must(c.T, os.Chmod(dir, 0o700))
	runs, err := c.jobs()
	if err != nil || len(runs) != 1 || runs[0].Prompt != "Yes" {
		c.Fatal(runs, err)
	}
	before := runs[0]
	before.Status, before.Terminal = "running", "t2"
	must(c.T, botrun.Save(c.Context(), b, before))
	c.problem(2, "item", "answer", "-bot", b.ID, "-json", "-text", "No", "1")
	if i := c.first(b); i.Status != "needs_you" || i.Ask.Question != "Ready?" || len(i.Events) != 2 {
		c.Fatal(i)
	}
	id := strings.TrimSpace(c.ok("item", "answer", "-bot", b.ID, "-text", "Yes", "1"))
	got, err := c.jobs()
	if err != nil || len(got) != 1 || id != before.ID || encode(c.T, got[0]) != encode(c.T, before) {
		c.Fatal(before, got, err)
	}
	if i := c.first(b); i.Status != "working" || len(i.Events) != 3 || i.Events[2].Text != "Yes" || i.Events[2].Run != id ||
		!i.Events[2].At.Equal(before.CreatedAt) || decode[map[string]string](c.T, out.String())["id"] != id {
		c.Fatal(i)
	}
}

func ownerActions(c command, b bot.Bot) {
	c.addItem()
	stamp := c.ask("Release?")
	c.asOwner()
	file := filepath.Join(b.Home, "SOUL.md")
	multiline := filepath.Join(b.Home, "report\nextra.txt")
	testutil.WriteFile(c.T, multiline, "report")
	c.problem(2, "item", "comment", "-bot", b.Slug, "-json", "-text", "Look", "-file", multiline, "1")
	r := c.owner(b, "comment", "-via", "panel", "-text", "Look here", "-file", file)
	i := c.first(b)
	if i.Ask.AskedAt.Format(time.RFC3339Nano) != stamp || i.Status != "needs_you" || i.Chat.Conversation != "main" ||
		r.ResultsTo != "none" || !r.AskedAt.IsZero() || !slices.Equal(i.Events[2].Files, []string{file}) || !strings.Contains(r.Prompt, file) {
		c.Fatal(i, r)
	}
	c.owner(b, "cancel", "-via", "panel", "-reason", "Dropped")
	if i := c.first(b); i.Status != "canceled" || i.CloseNote != "Dropped" || i.ClosedAt.IsZero() || i.Ask.Question != "" {
		c.Fatal(i)
	}
	c.ok("item", "set", "-bot", b.ID, "-status", "working", "1")
	if i := c.first(b); i.Status != "working" || i.CloseNote != "" || !i.ClosedAt.IsZero() || i.Events[4].By != "owner" {
		c.Fatal(i)
	}
	r = c.owner(b, "done")
	if i := c.first(b); i.Status != "done" || r.ResultsTo != "herdr" || !strings.Contains(r.Prompt, "done") {
		c.Fatal(r, i)
	}
	if runs, err := c.jobs(); err != nil || len(runs) != 3 {
		c.Fatal(runs, err)
	}
}

func itemOnce(c command, b bot.Bot) {
	c.addItem()
	c.addItem()
	const by = "2027-01-13T14:30:00+03:00"
	once := func(n int) automation.Rule {
		c.Helper()
		return decode[automation.Rule](c.T, c.ok("automations", "add", "-json", "-name", "Wake", "-prompt", "Check", "-once", "-by", by, "-item", strconv.Itoa(n)))
	}
	wait := func(id string) {
		c.Helper()
		c.ok("item", "set", "-status", "waiting", "-wake", id, "-note", "CI", "1")
		if i := c.first(b); i.Status != "waiting" || i.Waiting.Wake != id || i.Waiting.Note != "CI" {
			c.Fatal(i)
		}
	}
	working := func() {
		c.Helper()
		if i := c.first(b); i.Status != "working" || i.Waiting != (botitem.Waiting{}) || i.Events[len(i.Events)-1].By != "herdr" {
			c.Fatal(i)
		}
	}
	bad := func(code int, id string) {
		c.Helper()
		c.problem(code, "item", "set", "-json", "-status", "waiting", "-wake", id, "-note", "CI", "1")
		if i := c.first(b); i.Status == "waiting" {
			c.Fatal(i)
		}
	}
	other := once(2)
	bad(2, other.ID)
	c.problem(2, "automations", "edit", "-json", "-item", "-1", other.ID)
	c.problem(3, "automations", "edit", "-json", "-item", "3", other.ID)
	c.problem(3, "automations", "add", "-json", "-name", "a", "-prompt", "b", "-once", "-by", by, "-item", "3")
	gone := once(1)
	must(c.T, automation.FinishOnce(c.Context(), b, gone, true))
	bad(3, gone.ID)
	r := once(1)
	c.ok("automations", "edit", "-enabled=false", r.ID)
	bad(2, r.ID)
	c.ok("automations", "edit", "-enabled", r.ID)
	wait(r.ID)
	c.ok("automations", "rm", r.ID)
	working()
	r = once(1)
	wait(r.ID)
	c.ok("automations", "edit", "-item", "0", r.ID)
	working()
	bad(2, r.ID)
	c.ok("automations", "edit", "-item", "1", r.ID)
	wait(r.ID)
	c.ok("automations", "edit", "-item", "2", r.ID)
	working()
	r = once(1)
	wait(r.ID)
	must(c.T, automation.FinishOnce(c.Context(), b, r, true))
	working()
	recurring := decode[automation.Rule](c.T, c.ok("automations", "add", "-json", "-name", "a", "-prompt", "b", "-trigger", "hourly", "-item", "1"))
	bad(2, recurring.ID)
	for _, sub := range []string{"done", "cancel"} {
		r := once(1)
		wait(r.ID)
		args := []string{"item", sub, "-json"}
		if sub == "cancel" {
			args = append(args, "-reason", "Gone")
		}
		var out, stderr bytes.Buffer
		code := run(c.Context(), append(args, "1"), nil, &out, &stderr)
		if code != 0 || !strings.Contains(stderr.String(), r.ID) || !c.first(b).Closed() {
			c.Fatal(code, out.String(), stderr.String())
		}
		if _, err := automation.Show(b, r.ID); !errors.Is(err, os.ErrNotExist) {
			c.Fatal(err)
		}
		c.ok("automations", "show", other.ID)
		c.ok("automations", "show", recurring.ID)
		c.ok("item", "set", "-status", "working", "1")
	}
}

func itemWindow(c command, _ bot.Bot) {
	data := c.fixture("show")
	b := decode[bot.Bot](c.T, data)
	testutil.WriteFile(c.T, filepath.Join(c.root, "bots", b.Slug, "bot.json"), data)
	must(c.T, os.MkdirAll(filepath.Join(c.root, "state/bots", b.ID), 0o700))
	items := decode[[]map[string]any](c.T, c.fixture("item-list"))
	detail := decode[map[string]any](c.T, c.fixture("item-show"))
	for _, item := range append(items, detail) {
		item["chat"] = map[string]string{"conversation": "main"}
		c.state("items/"+encode(c.T, item["n"])+".json", encode(c.T, item))
	}
	c.equal(c.ok("item", "list", "-all", "-json", "-bot", b.Slug), encode(c.T, items))
	c.equal(c.ok("item", "show", "-json", "-bot", b.ID, "41"), encode(c.T, detail))
	for _, sub := range [][]string{{"list", "-all"}, {"show", "41"}} {
		out := c.ok("item", sub[0], "-brief", "-json", "-bot", b.ID, sub[1])
		if !strings.Contains(out, "askedAt") || strings.Contains(out, "Проверки прошли") || strings.Contains(out, `"events":[`) {
			c.Fatal(out)
		}
	}
}
