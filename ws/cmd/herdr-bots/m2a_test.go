package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/testutil"
	"herdr-tools/ws/internal/version"
)

func m2a(c command) {
	for _, tc := range []struct {
		name string
		test func(command, bot.Bot)
	}{
		{"chat-commands", chatCommands}, {"usage", m2Usage}, {"serve", serve}, {"setup", setup}, {"send", messages}, {"chat", chatJob},
		{"automations", rules}, {"telegram", telegramJobs}, {"runs", runHistory}, {"chats", chats},
		{"inbox", inbox}, {"doctor", diagnostics}, {"doctor-fix", doctorFix}, {"empty", empty}, {"damaged", damaged}, {"tidy", tidy},
	} {
		c.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			c := command{t, c.bin, install.BotsDir(home)}
			data := c.fixture("show")
			b := decode[bot.Bot](t, data)
			b.Home = filepath.Join(c.root, "bots", b.Slug)
			b.State = filepath.Join(c.root, "state/bots", b.ID)
			testutil.WriteFile(t, filepath.Join(b.Home, "bot.json"), data)
			testutil.WriteFile(t, filepath.Join(b.Home, "automations.json"), "[]")
			must(t, os.MkdirAll(filepath.Join(b.State, "journal"), 0o700))
			tc.test(c, b)
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (c command) fixture(name string) string {
	c.Helper()
	return c.read("../../../mods/herdr-bots/fixtures/" + name + ".json")
}

func (c command) equal(got, want string) {
	c.Helper()
	if !reflect.DeepEqual(decode[any](c.T, got), decode[any](c.T, want)) {
		c.Fatalf("got %s, want %s", got, want)
	}
}

func encode(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	must(t, err)
	return string(data)
}

func (c command) state(path, data string) {
	c.Helper()
	testutil.WriteFile(c.T, filepath.Join(c.root, "state", path), data)
}

func (c command) create(b bot.Bot, r botrun.Run) {
	c.Helper()
	if ok, err := botrun.Create(c.Context(), b, r); !ok || err != nil {
		c.Fatal(r.ID, err)
	}
}

func serve(c command, _ bot.Bot) {
	c.run(2, "", "serve", "extra")
	c.run(2, "", "serve", "-json")
	c.state("daemon.lock", "12345\n")
	f, err := os.Open(filepath.Join(c.root, "state/daemon.lock"))
	must(c.T, err)
	defer f.Close()
	must(c.T, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	if msg := c.run(1, "", "serve"); !strings.Contains(msg, "pid 12345") {
		c.Fatal(msg)
	}
}

func m2Usage(c command, b bot.Bot) {
	c.Setenv("SHELL", filepath.Join(c.TempDir(), "no-shell"))
	c.Setenv("PATH", c.TempDir())
	for _, line := range []string{
		"set -paused=bad", "set -setup pending", "set -setup bad", "chat extra", "chat --bot invalid",
		"chats -run id", "chats show", "chats show -session s -run r", "chats show -all",
		"send", "send -text x -text-file y", "send -via telegram -text x", "reply", "reply -file x y",
		"automations", "automations other", "automations -bot x list", "automations list id",
		"automations show", "automations add id", "automations edit -name Name", "automations rm",
		"automations run", "automations runs", "automations show -enabled id", "status -bot s",
		"inbox extra", "inbox show", "inbox show -unread id", "doctor extra",
	} {
		c.problem(2, append(strings.Fields(line), "-json")...)
	}
	for _, cmd := range []string{"chat", "chats", "chats show", "send", "reply", "automations list",
		"automations show", "automations add", "automations edit", "automations rm", "automations run",
		"automations runs", "inbox", "inbox show", "doctor", "set", "status"} {
		args := strings.Fields(cmd)
		c.run(2, "", append(args, "id", "-json")...)
		c.problem(2, append(args, "-json", "-bad")...)
		if cmd != "status" {
			c.run(2, "", append(args, "-bot", "", "-json")...)
		}
	}
	for _, sub := range []string{"show", "edit", "rm", "run", "runs"} {
		c.problem(3, "automations", sub, "-bot", b.Slug, "-json", "gone")
	}
	c.problem(2, "inbox", "-json", "-ack")
	c.problem(2, "inbox", "show", "-json", "id")
	c.problem(2, "chat", "-json")
	c.problem(2, "send", "-json", "-text", "x")
	c.problem(2, "send", "-bot", b.Slug, "-json", "-text", "  ")
	c.problem(2, "send", "-bot", b.Slug, "-json", "-text-file", "")
	c.problem(2, "send", "-bot", b.Slug, "-json", "-text", "x", "-text-file", "y")
	c.problem(2, "send", "-bot", b.Slug, "-json", "-via", "telegram", "-text", "x")
	c.problem(2, "set", "-bot", b.Slug, "-json", "-setup", "pending")
	c.problem(2, "chats", "show", "-bot", b.Slug, "-json", "-run", "r", "-session", "s")
	c.problem(2, "chats", "show", "-bot", b.Slug, "-json")
	c.problem(2, "reply", "-bot", b.Slug, "-json", "-file", "")
	c.problem(3, "send", "-json", "-bot", b.Slug, "-text-file", "absent")
	c.problem(3, "doctor", "-json", "-bot", "absent")
}

func setup(c command, b bot.Bot) {
	show := decode[map[string]any](c.T, c.fixture("show"))
	night := show["tidy"].(map[string]any)
	last := night["last"].(map[string]any)
	last["nextAt"] = night["nextAt"]
	c.state("bots/"+b.ID+"/state.json", encode(c.T, map[string]any{"tidy": last}))
	testutil.WriteFile(c.T, filepath.Join(b.Home, "MEMORY.md"), strings.Repeat("я", 3828-41)+strings.Repeat("\n", 41))
	c.equal(c.ok("show", "-bot", b.Slug, "-json"), c.fixture("show"))
	ver := decode[version.Info](c.T, c.fixture("version"))
	ver.Version, ver.API = version.Version, version.API
	c.equal(c.ok("version"), encode(c.T, ver))
	scout := decode[bot.Bot](c.T, c.fixture("new"))
	args := []string{"new", "-trust", "-json", "-agent", scout.Agent.Agent, "-name", scout.Name, scout.Slug}
	got := c.ok(args...)
	id := decode[bot.Bot](c.T, got).ID
	c.equal(got, strings.ReplaceAll(c.fixture("new"), scout.ID, id))
	c.problem(6, "set", "-setup", "done", "-json")
	c.problem(6, "set", "-bot", scout.Slug, "-json", "-setup", "done", "-paused")
	c.problem(6, "reply", "-file", "x", "-json")
	c.Setenv("HERDR_BOT_ID", id)
	c.problem(6, "set", "-setup", "done", "-json", "-bot", b.Slug)
	c.problem(6, "reply", "-file", "x", "-json", "-bot", b.Slug)
	c.problem(6, "send", "-bot", b.Slug, "-via", "panel", "-text", "Hi", "-json")
	c.Setenv("HC_TERMINAL_ID", "")
	c.problem(6, "set", "-json", "-setup", "done")
	if got := decode[bot.Bot](c.T, c.ok("show", "-json")); got.Paused || got.Setup != "pending" {
		c.Fatal(got)
	}
	home, err := bot.Load(c.root, scout.Slug)
	must(c.T, err)
	c.active(home)
	c.problem(6, "set", "-json", "-paused", "-setup", "done", "-name", "Новый")
	c.ok("set", "-setup", "done")
	c.asOwner()
	got = c.ok("set", "-bot", id, "-json", "-paused", "-name", "Новый")
	if s := decode[bot.Bot](c.T, got); !s.Paused || s.Setup != "done" || s.Name != "Новый" {
		c.Fatal(got)
	}
	c.ok("set", "-bot", id, "-paused=false")
	if s := decode[bot.Bot](c.T, c.ok("show", "-bot", id, "-json")); s.Paused || s.Setup != "done" {
		c.Fatal(s)
	}
}

func tidy(c command, b bot.Bot) {
	type config struct {
		Tidy struct {
			On     bool
			Since  time.Time
			Review struct{ Agent, Model, Effort string }
			NextAt time.Time
		}
	}
	c.ok("new", "-trust", "-agent", "codex", "-model", "gpt-5", "-effort", "low", "-name", "A", "a")
	show := func() config { return decode[config](c.T, c.ok("show", "-bot", "a", "-json")) }
	first := show().Tidy
	if !first.On || first.Since.IsZero() || first.NextAt.Hour() != 3 || first.Review.Agent != "codex" || first.Review.Model != "gpt-5" || first.Review.Effort != "" {
		c.Fatal(first)
	}
	c.ok("new", "-trust", "-agent", "codex", "-model", "gpt-5", "-review-model", "", "-review-effort", "", "-name", "Default", "default")
	if got := decode[config](c.T, c.ok("show", "-bot", "default", "-json")).Tidy.Review; got.Agent != "codex" || got.Model != "" || got.Effort != "" {
		c.Fatal(got)
	}
	c.ok("set", "-bot", "a", "-review-effort", "max")
	c.ok("set", "-bot", "a", "-tidy", "-review-effort", "")
	if got := show().Tidy; got.Since != first.Since || got.Review.Model != "gpt-5" || got.Review.Effort != "" {
		c.Fatal(got)
	}
	c.ok("set", "-bot", "a", "-review-effort", "max")
	got := decode[config](c.T, c.ok("set", "-json", "-bot", "a", "-tidy=false", "-review-agent", "claude")).Tidy
	if got.On || !show().Tidy.NextAt.IsZero() || got.Review.Agent != "claude" || got.Review.Model != "" || got.Review.Effort != "" {
		c.Fatal(got)
	}
	c.ok("set", "-bot", "a", "-tidy", "-review-model", "opus", "-review-effort", "high")
	if got := show().Tidy; !got.Since.After(first.Since) || got.Review.Model != "opus" || got.Review.Effort != "high" {
		c.Fatal(got)
	}
	c.ok("set", "-bot", "a", "-review-model", "sonnet")
	if got := show().Tidy.Review; got.Model != "sonnet" || got.Effort != "" {
		c.Fatal(got)
	}
	c.ok("new", "-trust", "-agent", "codex", "-name", "B", "-tidy=false", "-review-agent", "claude", "-review-model", "sonnet", "-review-effort", "low", "b")
	if got := decode[config](c.T, c.ok("show", "-bot", "b", "-json")).Tidy; got.On || got.Review.Agent != "claude" || got.Review.Model != "sonnet" || got.Review.Effort != "low" {
		c.Fatal(got)
	}
	for _, flag := range []string{"-review-agent", "-review-model", "-review-effort"} {
		if !strings.HasPrefix(c.problem(2, "new", "-trust", "-json", "-agent", "codex", "-name", "C", flag, "?", "c"), "review") {
			c.Fatal(flag)
		}
		c.problem(2, "set", "-bot", "b", "-json", flag, "?")
	}
	id := decode[map[string]string](c.T, c.ok("tidy", "-json", "-bot", b.Slug))["id"]
	r, err := botrun.Load(c.root, id)
	must(c.T, err)
	if r.Source != "job" || r.Status != "queued" || r.Prompt != "tidy\n" || r.Bot != b.ID || !r.Slot.IsZero() || id == strings.TrimSpace(c.ok("tidy", "-bot", b.Slug)) {
		c.Fatal(r)
	}
}

func messages(c command, b bot.Bot) {
	text := strings.Repeat("Длинная строка\n", 20000)
	file := filepath.Join(c.TempDir(), "длинный текст")
	testutil.WriteFile(c.T, file, text)
	id := strings.TrimSpace(c.ok("send", "-bot", b.Slug, "-text-file", file))
	r, err := botrun.Load(c.root, id)
	if err != nil || r.Prompt != text || r.Source != "owner" || r.Via != "terminal" ||
		r.RunsIn != "chat" || r.ResultsTo != "herdr" || r.Status != "queued" || r.Bot != b.ID {
		c.Fatal(id, r.Source, r.Via, err)
	}
	send := func() string {
		return decode[map[string]string](c.T, c.ok("send", "-json", "-via", "panel", "-bot", b.Slug, "-text", "Отчёт"))["id"]
	}
	id = send()
	r, err = botrun.Load(c.root, id)
	if err != nil || r.Prompt != "Отчёт" || !strings.HasPrefix(r.Message(), "[herdr-bots owner: panel · ") || r.ResultsTo != "herdr" || id == send() {
		c.Fatal(r, err)
	}
	c.Setenv("HERDR_BOT_ID", b.ID)
	c.problem(6, "send", "-text", "Hi", "-json")
	c.problem(6, "reply", "-json", "-file", file)
	b, err = b.ConfirmTrust()
	must(c.T, err)
	c.Setenv("HERDR_RUN_ID", r.ID)
	c.Setenv("HERDR_CONVERSATION_ID", "main")
	c.Setenv("HERDR_ATTEMPT", "1")
	r.Status, r.SendingAt, r.Session, r.Turn, r.Phase, r.Attempt, r.Conversation = "running", time.Now(), "s", "turn", "accepted", 1, "main"
	must(c.T, botrun.Save(c.Context(), b, r))
	c.Chdir(filepath.Dir(file))
	base := filepath.Base(file)
	other := filepath.Join("other", base)
	testutil.WriteFile(c.T, other, "второй")
	c.problem(3, "reply", "-file", file, "-file", "absent", "-json")
	c.equal(c.ok("reply", "-json", "-file", base, "-file", other), `{"ok":true}`)
	c.ok("reply", "-bot", b.Slug, "-file", other)
	files, err := r.AttemptFiles(c.root)
	if err != nil || len(files) != 3 {
		c.Fatal(files, err)
	}
	for i, want := range []string{text, "второй", "второй"} {
		if c.read(filepath.Join(c.root, "state/runs", id, "files", files[i])) != want {
			c.Fatal(files)
		}
	}
	r.Phase = "final"
	must(c.T, botrun.Save(c.Context(), b, r))
	c.problem(6, "reply", "-json", "-file", base)
}

func (c command) publish(at time.Time) {
	data := decode[map[string]any](c.T, c.fixture("status"))
	daemon := data["daemon"].(map[string]any)
	daemon["tickAt"], daemon["version"], daemon["api"] = at, version.Version, version.API
	data["bots"].([]any)[0].(map[string]any)["mainConversation"] = "main"
	c.state("pub/status.json", encode(c.T, data))
}

func chatJob(c command, b bot.Bot) {
	c.problem(7, "status", "-json")
	for i := range 2 {
		if i == 1 {
			c.publish(time.Now().Add(-91 * time.Second))
		}
		msg := c.run(7, "", "chat", "-bot", b.Slug, "-json")
		plain := c.run(7, "", "chat", "-bot", b.Slug)
		if strings.Count(msg, "Herdr") != 1 || !strings.Contains(plain, "Open Herdr") {
			c.Fatal(msg, plain)
		}
	}
	if rows, err := botrun.List(c.root); err != nil || len(rows) != 0 {
		c.Fatal(rows, err)
	}
	c.publish(time.Now())
	c.problem(7, "chat", "-bot", b.ID, "-json")
	c.acceptWake()
	if got := strings.TrimSpace(c.ok("chat", "-bot", b.Slug)); got != "main" {
		c.Fatal(got)
	}
	c.equal(c.ok("chat", "-bot", b.ID, "-json"), encode(c.T, map[string]string{"bot": b.ID, "conversation": "main"}))
	if rows, err := botrun.List(c.root); err != nil || len(rows) != 0 {
		c.Fatal(rows, err)
	}

}

func telegramJobs(c command, b bot.Bot) {
	r := decode[botjournal.Detail](c.T, c.fixture("chats-delivery")).Run
	b.Telegram = bot.Telegram{Binding: r.Delivery.Binding, Owner: 12, Chat: r.Delivery.Chat}
	must(c.T, b.WriteJSON("bot.json", b))
	add := c.ok("automations", "add", "-json", "-bot", b.Slug, "-name", "Report", "-prompt", "News?",
		"-trigger", "hourly", "-results-to", "telegram")
	a := decode[automation.Rule](c.T, add)
	for _, target := range []string{"none", "telegram"} {
		r := c.ok("automations", "edit", "-json", "-bot", b.Slug, "-results-to", target, a.ID)
		if decode[automation.Rule](c.T, r).ResultsTo != target {
			c.Fatal(r)
		}
	}
	id := decode[struct{ ID string }](c.T, c.ok("automations", "run", "-json", "-bot", b.Slug, a.ID)).ID
	row := c.ok("chats", "show", "-bot", b.Slug, "-run", id, "-json")
	if d := decode[botjournal.Detail](c.T, row).Run.Delivery; d == nil || d.Binding != b.Telegram.Binding || d.Chat != b.Telegram.Chat || d.Question != a.Prompt {
		c.Fatal(row)
	}
	c.create(b, *r)
	c.equal(c.ok("chats", "show", "-bot", b.Slug, "-run", r.ID, "-json"), c.fixture("chats-delivery"))
	card := r.DeliveryFailure(0, decode[botrun.Card](c.T, c.fixture("inbox-delivery")).At)
	must(c.T, botrun.Post(c.Context(), b, card, func(err error) { c.Error(err) }))
	show := func() string { return c.ok("inbox", "show", "-bot", b.Slug, "-json", card.ID) }
	c.equal(show(), c.fixture("inbox-delivery"))
	retry := []string{"retry", "-bot", b.Slug, "-json"}
	c.problem(2, append(retry, id)...)
	c.problem(2, append(retry, "")...)
	job := decode[struct{ ID string }](c.T, c.ok(append(retry, r.ID)...))
	queued := decode[botjournal.Detail](c.T, c.ok("chats", "show", "-bot", b.Slug, "-run", job.ID, "-json")).Run
	if queued.Source != "job" || queued.RetryOf != r.ID || queued.Status != "queued" || queued.Delivery != nil {
		c.Fatal(queued)
	}
	c.problem(2, append(retry, r.ID)...)
	b.Telegram.Binding = "other"
	must(c.T, b.WriteJSON("bot.json", b))
	if decode[struct{ Retryable bool }](c.T, show()).Retryable {
		c.Fatal("offered retry after a new connection")
	}
}

func rules(c command, b bot.Bot) {
	var err error
	b, err = b.ConfirmTrust()
	must(c.T, err)
	c.active(b)
	add := []string{"automations", "add", "-json", "-name", "Отчёт", "-prompt", "Что нового?"}
	const event = "herdr.agent_done app=codex project=/work/a project"
	for _, flags := range [][]string{
		{"-on", event, "-trigger", "hourly"}, {"-once"}, {"-on", "herdr.agent_error"},
		{"-trigger", "hourly", "-runs-in", "chat", "-agent", "codex"}, {"-by", "wrong"},
		{"-on", "herdr.agent_done project=relative"}, {"-on", event, "-precheck", "cmd"},
	} {
		c.problem(2, append(add, flags...)...)
	}
	r := decode[automation.Rule](c.T, c.ok(append(add, "-trigger", "hourly", "-precheck", "check")...))
	if !r.Enabled || r.Agent != nil || r.RunsIn != "new" || r.ResultsTo != "herdr" || r.Precheck != "check" {
		c.Fatal(r)
	}
	id := r.ID
	edit := func(flags ...string) automation.Rule {
		c.Helper()
		return decode[automation.Rule](c.T, c.ok(append(append([]string{"automations", "edit", "-json"}, flags...), id)...))
	}
	r = edit("-enabled=false", "-model", "gpt", "-effort", "high", "-results-to", "none")
	if r.Enabled || r.Agent.Model != "gpt" || r.Agent.Effort != "high" || r.ResultsTo != "none" {
		c.Fatal(r)
	}
	r = edit("-agent", "claude")
	if r.Agent.Agent != "claude" || r.Agent.Model != "" || r.Agent.Effort != "" {
		c.Fatal(r)
	}
	c.problem(2, "automations", "edit", "-json", "-agent", "", "-model", "opus", id)
	if r = edit("-agent", "", "-model", ""); r.Agent != nil {
		c.Fatal(r)
	}
	// A paused rule has no next run, an enabled one shows its nearest slot.
	if row := c.ok("automations", "list", "-json"); strings.Contains(row, "nextAt") {
		c.Fatal(row)
	}
	edit("-enabled", "-agent", "claude")
	at := decode[[]struct{ NextAt time.Time }](c.T, c.ok("automations", "list", "-json"))[0].NextAt
	if wait := time.Until(at); wait <= 0 || wait > time.Hour || at.Minute() != 0 {
		c.Fatal(at)
	}
	next := decode[struct{ Next []time.Time }](c.T, c.ok("automations", "next", "-json", "-trigger", "daily@09:30")).Next
	if len(next) != 3 || next[0].Local().Format("15:04") != "09:30" || !next[1].After(next[0]) {
		c.Fatal(next)
	}
	for _, spec := range []string{"", "61 * * * *", "0 0 31 2 *"} {
		c.problem(2, "automations", "next", "-json", "-trigger", spec)
	}
	edit("-enabled=false")
	edit("-model", "opus", "-effort", "max")
	r = edit("-model", "", "-once", "-by", "2027-01-13T14:30:00+03:00")
	if !r.Trigger.Once || r.Trigger.By.IsZero() || r.Trigger.Schedule != "" || r.Precheck != "" || r.Agent.Model != "" || r.Agent.Effort != "" {
		c.Fatal(r)
	}
	r = edit("-runs-in", "chat", "-on", event, "-on", "herdr.agent_error app=claude-code")
	if r.Agent != nil || !r.Trigger.By.IsZero() || r.Trigger.Once || len(r.Trigger.On) != 2 ||
		!r.Trigger.Match("herdr.agent_done", "codex", "/work/a project.tasks/X") ||
		!r.Trigger.Match("herdr.agent_done", "codex", "/work/a project") || r.Trigger.Match("herdr.agent_done", "codex", "/work/a project2") {
		c.Fatal(r)
	}
	c.problem(2, "automations", "edit", "-json", "-agent", "claude", id)
	done := make(chan int, 2)
	for _, args := range [][]string{{"-enabled"}, {"-name", "Проверка"}} {
		go func() {
			var out, stderr bytes.Buffer
			done <- run(c.Context(), append(append([]string{"automations", "edit"}, args...), id), nil, &out, &stderr)
		}()
	}
	if a, b := <-done, <-done; a != 0 || b != 0 {
		c.Fatal(a, b)
	}
	r = decode[automation.Rule](c.T, c.ok("automations", "show", "-json", id))
	if !r.Enabled || r.Name != "Проверка" || !strings.Contains(c.ok("automations", "list"), r.Name) || !strings.Contains(c.ok("automations", "show", id), r.Prompt) {
		c.Fatal(r)
	}
	c.equal(c.ok("automations", "runs", "-json", id), "[]")
	c.equal(c.ok("automations", "rm", "-json", id), `{"ok":true}`)
	c.problem(3, "automations", "show", "-json", id)
	if out := c.ok("automations", "add", "-name", "Планы", "-prompt", "Обзор", "-trigger", "hourly"); !strings.Contains(out, "Планы") {
		c.Fatal(out)
	}
}

func runHistory(c command, b bot.Bot) {
	testutil.WriteFile(c.T, filepath.Join(b.Home, "automations.json"), c.fixture("automations-list"))
	c.Setenv("HERDR_BOT_ID", b.ID)
	next := regexp.MustCompile(`,"nextAt":"[^"]+"`)
	listed := c.ok("automations", "list", "-json")
	if n := len(next.FindAllString(listed, -1)); n != 1 {
		c.Fatal(n, listed)
	}
	c.equal(next.ReplaceAllString(listed, ""), c.fixture("automations-list"))
	rule := decode[automation.Rule](c.T, c.fixture("automations-show"))
	c.equal(next.ReplaceAllString(c.ok("automations", "show", "-json", rule.ID), ""), c.fixture("automations-show"))
	rows := decode[[]botrun.Run](c.T, c.fixture("automations-runs"))
	first := decode[struct{ Run botrun.Run }](c.T, c.fixture("chats-show")).Run
	c.create(b, first)
	for _, r := range rows[2:] {
		c.create(b, r)
	}
	skip := botrun.Run{ID: "paused", Bot: b.ID, Source: "schedule", Automation: rule.ID, Status: "skipped", Reason: "paused",
		Count: 3, FirstAt: first.CreatedAt.AddDate(0, 0, -9), EndedAt: first.CreatedAt.AddDate(0, 0, -7)}
	skip.CreatedAt = skip.EndedAt
	c.create(b, skip)
	c.equal(c.ok("automations", "runs", "-json", rule.ID), c.fixture("automations-runs"))
	skip.ID, skip.Reason, skip.Count = "empty2", "precheck", 2
	skip.Precheck = botrun.Precheck{Command: "check", Code: new(0)}
	c.create(b, skip)
	if out := c.ok("chats", "-all"); !strings.Contains(out, "empty2\tskipped\tprecheck\tprecheck exit 0\t2 total") {
		c.Fatal(out)
	}
	for _, r := range rows[3:] {
		for _, line := range []string{c.ok("automations", "runs", rule.ID), c.ok("chats"), c.ok("chats", "show", "-run", r.ID)} {
			if !strings.Contains(line, r.Status) || !strings.Contains(line, r.ResumeAt.Format(time.RFC3339Nano)) {
				c.Fatal(line)
			}
		}
	}
	b, err := b.ConfirmTrust()
	must(c.T, err)
	c.active(b)
	c.ok("automations", "edit", "-enabled=false", "-precheck", "check", rule.ID)
	id := decode[map[string]string](c.T, c.ok("automations", "run", "-json", rule.ID))["id"]
	trial, err := botrun.Load(c.root, id)
	if err != nil || trial.Automation != rule.ID || trial.Via != "" || !trial.Slot.IsZero() || trial.Status != "queued" ||
		trial.Precheck.Command != "check" || !strings.HasPrefix(trial.Message(), "[herdr-bots job: run · ") || !strings.HasSuffix(trial.Message(), rule.Prompt) {
		c.Fatal(trial, err)
	}
	trial.Status, trial.EndedAt, trial.Reason = "skipped", time.Now(), "precheck_error"
	trial.Precheck.Code, trial.Precheck.Output = new(42), "Ошибка проверки"
	must(c.T, botrun.Save(c.Context(), b, trial))
	for i, out := range []string{c.ok("chats", "show", "-run", id), c.ok("automations", "runs", rule.ID), c.ok("chats", "-all", "-json")} {
		if !strings.Contains(out, "42") || strings.Contains(out, trial.Precheck.Output) != (i == 0) || !strings.Contains(out, trial.Reason) {
			c.Fatal(out)
		}
	}
	trial.Precheck.Output = strings.Repeat("я", 5<<20)
	must(c.T, botrun.Save(c.Context(), b, trial))
	for _, view := range []string{"summary", "journal"} {
		out := c.ok("chats", "show", "-run", id, "-view", view, "-json")
		if len(out) > 1<<16 || !strings.Contains(out, trial.Reason) {
			c.Fatal(view, len(out))
		}
	}
	c.ok("automations", "edit", "-once", "-by", "2027-01-13T14:30:00+03:00", rule.ID)
	onceID := strings.TrimSpace(c.ok("automations", "run", rule.ID))
	once, err := botrun.Load(c.root, onceID)
	if err != nil || !once.Trigger.Once || once.Precheck.Command != "" || once.Source != "job" {
		c.Fatal(once, err)
	}
	c.ok("automations", "show", rule.ID)
	c.ok("automations", "rm", rule.ID)
	if !strings.Contains(c.ok("automations", "runs", "-json", rule.ID), onceID) {
		c.Fatal("lost history of a removed rule")
	}
}

func chats(c command, b bot.Bot) {
	c.Setenv("HERDR_BOT_ID", b.ID)
	c.state("pub/status.json", c.fixture("status"))
	c.equal(c.ok("status", "-json"), c.fixture("status"))
	if !strings.Contains(c.ok("status"), "4182") {
		c.Fatal("missing daemon pid")
	}
	list := decode[struct {
		Sessions []botjournal.Event
		Runs     []botrun.Run
	}](c.T, c.fixture("chats"))
	detail := decode[struct {
		Run     botrun.Run
		Journal []botjournal.Event
	}](c.T, c.fixture("chats-show"))
	list.Runs[1] = detail.Run
	for _, r := range list.Runs {
		c.create(b, r)
	}
	events := list.Sessions
	for i := range events {
		events[i].Event, events[i].Conversation, events[i].Terminal = "segment_started", events[i].Session, ""
	}
	events[1].Dedicated = true
	past := events[1]
	past.Event, past.Text = "prompt", new(strings.Repeat("Длинный текст\n", 10000))
	failed := events[1]
	failed.Event, failed.Reason = "turn_failed", "canceled"
	end := events[1]
	end.Event = "session_end"
	log := ""
	for _, e := range append(append([]botjournal.Event{events[1], past, failed, end}, detail.Journal...), events[0]) {
		log += encode(c.T, e) + "\n"
	}
	testutil.WriteFile(c.T, filepath.Join(b.State, "journal/2026-12-12.jsonl"), log)
	expected := decode[map[string]any](c.T, c.fixture("chats"))
	// The saved state lists every chat, also those whose journal files are gone.
	saved := botjournal.Snapshot{Conversations: map[string]botjournal.Conversation{"auto": {Dedicated: true}}}
	for _, row := range decode[botjournal.Chats](c.T, c.fixture("chats")).Conversations {
		if row.Main {
			saved.MainConversation = row.ID
		}
		saved.Conversations[row.ID] = botjournal.Conversation{Title: row.Title, Profile: agent.Profile{Agent: row.Agent}, LastActivityAt: row.At}
	}
	c.state("bots/"+b.ID+"/state.json", encode(c.T, saved))
	expected["sessions"] = []botjournal.Session{{Session: events[0].Session, At: events[0].At}}
	c.equal(c.ok("chats", "-json", "-all"), encode(c.T, expected))
	c.equal(c.ok("chats", "show", "-json", "-run", detail.Run.ID), c.fixture("chats-show"))
	for _, view := range []string{"summary", "journal"} {
		got := decode[botjournal.Detail](c.T, c.ok("chats", "show", "-json", "-run", detail.Run.ID, "-view", view))
		if got.Run.ID != detail.Run.ID || (len(got.Journal) == 0) != (view == "summary") {
			c.Fatal(view, got)
		}
	}
	if got := c.ok("chats"); !strings.Contains(got, events[0].Session) || !strings.Contains(got, list.Runs[0].ID) || strings.Contains(got, detail.Run.ID) || strings.Contains(got, past.Session) {
		c.Fatal(got)
	}
	if out := c.ok("chats", "show", "-session", past.Session); !strings.Contains(out, *past.Text) || !strings.Contains(out, "turn_failed\tcanceled") || strings.Contains(out, detail.Run.Prompt) {
		c.Fatal("wrong session text")
	}
	show := decode[map[string]any](c.T, c.ok("chats", "show", "-session", events[0].Session, "-json"))
	if _, ok := show["journal"].([]any); !ok || show["run"] != nil {
		c.Fatal(show)
	}
	c.problem(3, "chats", "show", "-json", "-session", "gone")
	c.equal(c.run(3, "", "chats", "show", "-run", "gone", "-json"), c.fixture("error"))
	foreign := detail.Run
	foreign.Bot = "other"
	c.state("runs/"+foreign.ID+".json", encode(c.T, foreign))
	c.problem(3, "chats", "show", "-json", "-run", foreign.ID)
}

func inbox(c command, b bot.Bot) {
	data := decode[[]map[string]any](c.T, c.fixture("inbox"))
	log := ""
	for _, card := range data {
		card["body"] = card["preview"]
		delete(card, "preview")
		if card["kind"] == "tidy" {
			card = decode[map[string]any](c.T, c.fixture("inbox-tidy"))
		}
		log += encode(c.T, card) + "\n"
	}
	c.state("inbox.jsonl", log)
	c.state("inbox.acked", data[1]["id"].(string)+"\n")
	id := data[0]["id"].(string)
	night := data[4]["id"].(string)
	c.equal(c.ok("inbox", "show", "-json", "-bot", b.Slug, night), c.fixture("inbox-tidy"))
	all := decode[[]any](c.T, c.fixture("inbox"))
	c.equal(c.ok("inbox", "-json", "-bot", b.Slug), encode(c.T, []any{all[0], all[1], all[4]}))
	c.equal(c.ok("inbox", "show", "-json", "-bot", b.Slug, id), c.fixture("inbox-show"))
	c.problem(3, "inbox", "show", "-bot", b.Slug, "-json", data[2]["id"].(string))
	if !strings.Contains(c.ok("inbox", "show", "-bot", b.Slug, id), data[0]["body"].(string)) {
		c.Fatal("missing body")
	}
	if got := decode[[]botrun.Card](c.T, c.ok("inbox", "-unread", "-json")); len(got) != 4 {
		c.Fatal(got)
	}
	if !json.Valid([]byte(c.ok("inbox", "-ack", id, "-ack", data[2]["id"].(string), "-json"))) {
		c.Fatal("ack needs a JSON reply")
	}
	if got := c.ok("inbox", "-unread"); !strings.Contains(got, data[3]["id"].(string)) || strings.Contains(got, id) {
		c.Fatal(got)
	}
	c.ok("inbox", "-bot", b.Slug, "-ack", data[3]["id"].(string), "-ack", night)
	if got := decode[[]botrun.Card](c.T, c.ok("inbox", "-unread", "-json")); len(got) != 1 || got[0].ID != data[3]["id"] {
		c.Fatal("ack crossed bot boundary", got)
	}
	c.Setenv("HERDR_BOT_ID", b.ID)
	c.equal(c.ok("inbox", "-unread", "-json"), "[]")
	long := strings.Repeat("я", 70001)
	c.state("inbox.jsonl", strings.Replace(log, data[0]["body"].(string), long, 1))
	list := decode[[]struct{ Preview string }](c.T, c.ok("inbox", "-json"))
	if list[0].Preview != long[:600] || !strings.Contains(c.ok("inbox", "show", "-json", id), long) {
		c.Fatal("truncated or split UTF-8")
	}
	var history, marks strings.Builder
	for n := range 105 {
		key := fmt.Sprint(n)
		history.WriteString(encode(c.T, botrun.Card{Bot: b.ID, ID: key, Title: long[:602], At: time.Unix(int64(n), 0)}) + "\n")
		if n > 0 && n != 103 {
			marks.WriteString(key + "\n")
		}
	}
	c.state("inbox.jsonl", history.String())
	c.state("inbox.acked", marks.String())
	recent := decode[[]botrun.Card](c.T, c.ok("inbox", "-json", "-recent"))
	if len(recent) != 102 || recent[0].ID != "104" || recent[100].ID != "4" || recent[101].ID != "0" || recent[0].Title != long[:600] {
		c.Fatal("wrong recent cards or title preview")
	}
	c.asOwner()
	if len(decode[[]botrun.Card](c.T, c.ok("inbox", "-json", "-recent", "-ack", "0"))) != 101 ||
		len(decode[[]botrun.Card](c.T, c.ok("inbox", "-json"))) != 105 {
		c.Fatal("ack or full history")
	}
	for n := 105; n < 1200; n++ {
		history.WriteString(encode(c.T, botrun.Card{Bot: b.ID, ID: fmt.Sprint(n), At: time.Unix(int64(n), 0)}) + "\n")
	}
	c.state("inbox.jsonl", history.String())
	recent = decode[[]botrun.Card](c.T, c.ok("inbox", "-json", "-recent", "-unread"))
	if len(recent) != 1000 || recent[999].ID != "200" || len(decode[[]botrun.Card](c.T, c.ok("inbox", "-json", "-unread"))) != 1096 {
		c.Fatal("wrong unread window", len(recent))
	}
}

func diagnostics(c command, b bot.Bot) {
	dirBefore, err := os.Getwd()
	must(c.T, err)
	c.acceptWake()
	c.Chdir(dirBefore)
	dir := c.TempDir()
	c.Setenv("SHELL", filepath.Join(dir, "shell"))
	probe := probeScript(c, "probe")
	c.Setenv("PATH", dir)
	stub := func(file, script string) {
		must(c.T, os.WriteFile(filepath.Join(dir, file), []byte("#!/bin/sh\n"+script+"\n"), 0o700))
	}
	stub("shell", `shift 3
exec /bin/sh "$@"`)
	stub("hc", `echo '{"result":{"terminals":[]}}'`)
	stub("codex", `case "$*" in *app-server*) `+probe+` ;; esac
 echo 'resume --model --config --no-daemon --dangerously-bypass-approvals-and-sandbox --disable --ephemeral --sandbox --skip-git-repo-check --color --output-last-message --output-schema'`)
	b, err = b.ConfirmTrust()
	must(c.T, err)
	c.publish(time.Now())
	c.ok("set", "-bot", b.Slug, "-review-agent", "codex")
	if got := c.ok("doctor"); strings.Contains(got, "claude") {
		c.Fatal(got)
	}
	c.equal(c.ok("doctor", "-bot", b.Slug, "-json"), c.fixture("doctor"))
	c.ok("set", "-bot", b.Slug, "-review-agent", "claude")
	if got := c.ok("doctor"); !strings.Contains(got, "FAIL claude not installed") {
		c.Fatal(got)
	}
	c.ok("set", "-bot", b.Slug, "-review-agent", "codex")
	c.ok("automations", "add", "-bot", b.Slug, "-name", "Check", "-prompt", "Review", "-trigger", "hourly", "-agent", "claude")
	if got := c.ok("doctor"); !strings.Contains(got, "FAIL claude not installed") {
		c.Fatal(got)
	}
	status := decode[map[string]any](c.T, c.read(filepath.Join(c.root, "state/pub/status.json")))
	daemon := status["daemon"].(map[string]any)
	path := filepath.Join(c.root, "state/inbox.jsonl")
	daemon["inboxError"] = "read " + path + ": permission denied"
	c.state("pub/status.json", encode(c.T, status))
	for _, msg := range []string{c.ok("doctor"), c.ok("doctor", "-json", "-bot", b.Slug)} {
		if !strings.Contains(msg, path) {
			c.Fatal(msg)
		}
	}
	delete(daemon, "inboxError")
	c.state("pub/status.json", encode(c.T, status))
	out := c.ok("doctor")
	for _, what := range []string{"hc", "codex", "precheck", version.Version} {
		if !strings.Contains(out, what) {
			c.Fatal(what, out)
		}
	}
	c.state("pub/status.json", c.fixture("status"))
	if got := c.ok("doctor"); !strings.Contains(got, "0.9.1") {
		c.Fatal(got)
	}
	stop := decode[bot.Bot](c.T, c.fixture("show"))
	stop.Slug, stop.ID = "docs", "41620000-d23b-4a36-a629-d7fce83501b6"
	testutil.WriteFile(c.T, filepath.Join(c.root, "bots/docs/bot.json"), encode(c.T, stop))
	testutil.WriteFile(c.T, filepath.Join(c.root, "bots/docs/automations.json"), "[]")
	must(c.T, os.MkdirAll(filepath.Join(c.root, "state/bots", stop.ID), 0o700))
	c.publish(time.Now())
	if got := c.ok("doctor", "-bot", "docs"); strings.Contains(got, "last_assistant_message") || strings.Contains(got, "last hook") {
		c.Fatal(got)
	}
	c.publish(time.Now().Add(-91 * time.Second))
	stub("codex", "echo --model")
	stub("hc", "echo 'hc unavailable' >&2\nexit 1")
	r := botrun.Run{Bot: b.ID, Status: "skipped", Reason: "precheck_error", EndedAt: time.Now(), ID: "recent", AutomationName: "Сегодня"}
	c.create(b, r)
	r.ID, r.AutomationName, r.EndedAt = "old", "Вчера", r.EndedAt.Add(-25*time.Hour)
	c.create(b, r)
	got := c.ok("doctor", "-bot", b.Slug)
	if !strings.Contains(got, "Сегодня") || strings.Contains(got, "Вчера") || !strings.Contains(got, "--no-daemon") ||
		!strings.Contains(got, "hc unavailable") || !strings.Contains(got, "tick") || strings.Contains(got, "last_assistant_message") {
		c.Fatal(got)
	}
	if msg := decode[report](c.T, c.ok("doctor", "-json")).Message; msg == "" || msg == "All checks passed" || strings.Contains(msg, "\n") {
		c.Fatal(msg)
	}
}

func empty(c command, b bot.Bot) {
	c.equal(c.ok("chats", "-bot", b.Slug, "-all", "-json"), `{"conversations":[],"sessions":[],"runs":[]}`)
	c.equal(c.ok("automations", "list", "-json", "-bot", b.Slug), "[]")
	c.equal(c.ok("inbox", "-json"), "[]")
	for _, args := range [][]string{{"inbox"}, {"chats", "-bot", b.Slug}, {"automations", "list", "-bot", b.Slug}} {
		if strings.TrimSpace(c.ok(args...)) == "" {
			c.Fatal(args)
		}
	}
}

func damaged(c command, b bot.Bot) {
	c.Setenv("HERDR_BOT_ID", b.ID)
	for _, tc := range []struct {
		path, line string
	}{
		{"pub/status.json", "status -json"}, {"pub/status.json", "chat -bot " + b.ID + " -json"},
		{"runs/r_1.json", "chats show -run r_1 -json"},
	} {
		c.asOwner()
		c.state(tc.path, "{\n")
		if !strings.HasPrefix(tc.line, "chat -") {
			c.Setenv("HERDR_BOT_ID", b.ID)
		}
		if msg := c.problem(1, strings.Fields(tc.line)...); !strings.Contains(msg, filepath.Base(tc.path)) {
			c.Fatal(tc, msg)
		}
		must(c.T, os.Remove(filepath.Join(c.root, "state", tc.path)))
	}
	testutil.WriteFile(c.T, filepath.Join(b.Home, "automations.json"), "[")
	c.asOwner()
	c.problem(1, "automations", "edit", "-bot", b.ID, "-json", "-name", "Demo", "id")
	c.create(b, botrun.Run{Bot: b.ID, ID: "r_2", Status: "running", Automation: "rule", AutomationName: "Readable"})
	c.state("runs/r_1.json", "{")
	c.state("bots/"+b.ID+"/journal/2026-12-12.jsonl", "{\n"+`{"event":"prompt","session":"s","run":"r_2","text":"Readable"}`+"\n")
	c.state("inbox.jsonl", "{\n"+encode(c.T, botrun.Card{Bot: b.ID, ID: "i", Body: "Readable"})+"\n")
	for line, file := range map[string]string{
		"chats -json": "r_1.json", "chats show -json -run r_2": "2026-12-12.jsonl", "chats show -json -session s": "2026-12-12.jsonl",
		"inbox -json": "inbox.jsonl", "inbox -json -ack i": "inbox.jsonl", "inbox show -json i": "inbox.jsonl", "automations runs -json rule": "r_1.json",
	} {
		var out, stderr bytes.Buffer
		code := run(c.Context(), strings.Fields(strings.Replace(line, "-json", "-json -bot "+b.ID, 1)), nil, &out, &stderr)
		if code != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "Readable") || !strings.Contains(stderr.String(), file) || strings.Count(stderr.String(), "\n") != 1 {
			c.Errorf("%s: exit %d, stdout %q, stderr %q", line, code, out.String(), stderr.String())
		}
	}
}
