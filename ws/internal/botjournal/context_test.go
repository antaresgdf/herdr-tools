package botjournal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/testutil"
)

type fixture struct {
	*testing.T
	bot.Bot
	root string
}

func setup(t *testing.T) fixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "herdr-bots")
	t.Setenv("HOME", t.TempDir())
	b, err := bot.New(t.Context(), root, "demo", "Demo", "Обзор", agent.Profile{Agent: "codex"}, bot.TrustHome)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PrepareChat(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_BOT_ID", b.ID)
	return fixture{t, b, root}
}

func (f fixture) read(name string) string {
	f.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		f.Fatal(err)
	}
	return string(data)
}

func (f fixture) events() []Event {
	f.Helper()
	rows, _, err := Read(f.State, Position{}, func(err error) { f.Error(err) })
	if err != nil {
		f.Fatal(err)
	}
	return rows
}

func TestMidnight(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	var end Position
	add := func(delta time.Duration, text string) {
		t.Helper()
		e := Event{At: at.Add(delta), Bot: f.ID, Conversation: "A", Turn: delta.String(), Event: "text", Text: &text}
		var err error
		if end, err = appendJournal(t.Context(), f.Bot, end, e); err != nil {
			t.Fatal(err)
		}
	}
	add(0, strings.Repeat("ж", 40000))
	rows, pos, err := Read(f.State, Position{}, func(err error) { t.Fatal(err) })
	if err != nil || len(rows) != 1 || pos.File != "2026-12-31.jsonl" || pos.Offset <= 80000 {
		t.Fatal(pos, err)
	}
	path := filepath.Join(f.State, "journal", pos.File)
	testutil.WriteFile(t, path, f.read(path)+"{")
	add(time.Millisecond, "до")
	add(time.Second, "после")
	var warning error
	rows, pos, err = Read(f.State, pos, func(err error) { warning = err })
	if warning == nil || !strings.Contains(warning.Error(), "2026-12-31.jsonl") ||
		err != nil || len(rows) != 2 || *rows[0].Text != "до" || *rows[1].Text != "после" || pos.File != "2027-01-01.jsonl" {
		t.Fatal(rows, pos, err, warning)
	}
	if rows, last, err := Read(f.State, pos, func(err error) { t.Fatal(err) }); err != nil || len(rows) != 0 || last != pos {
		t.Fatal(rows, last, err)
	}
}

func TestJournalFlightWest(t *testing.T) {
	f := setup(t)
	at := time.Date(2026, 12, 13, 1, 0, 0, 0, time.FixedZone("east", 14*3600))
	warn := func(err error) { t.Fatal(err) }
	e := Event{At: at, Bot: f.ID, Conversation: "A", Event: "conversation_created"}
	if _, err := appendJournal(t.Context(), f.Bot, Position{}, e); err != nil {
		t.Fatal(err)
	}
	rows, pos, err := Read(f.State, Position{}, warn)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}

	e.At = at.Add(time.Hour).In(time.FixedZone("west", -11*3600))
	e.Event, e.Turn, e.Text = "text", "after", new("hello")
	if _, err := appendJournal(t.Context(), f.Bot, pos, e); err != nil {
		t.Fatal(err)
	}
	rows, _, err = Read(f.State, pos, warn)
	if err != nil || len(rows) != 1 || rows[0].Turn != e.Turn {
		t.Fatal(rows, err)
	}
}

func TestMissingMemory(t *testing.T) {
	f := setup(t)
	path := filepath.Join(f.Home, "MEMORY.md")
	if err := os.Rename(path, filepath.Join(f.Home, "memory/prior.md")); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(f.root, "state/items/1.json"), fmt.Sprintf(`{"bot":%q,"n":1,"status":"working","title":"Release"}`, f.ID))
	for _, app := range []string{"claude", "codex"} {
		out, err := Context(f.Bot, app, "chat", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Today is ", introduction, "#1 working Release", "MEMORY.md (0 lines remaining)"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing %q in %q", app, want, out)
			}
		}
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if text, err := Context(f.Bot, "claude", "chat", time.Now()); err == nil || text != "" {
		t.Fatal("ignored a read error", text, err)
	}
}

func TestRecord100Files(t *testing.T) {
	f := setup(t)
	testutil.WriteFile(t, filepath.Join(f.root, "bots/broken/bot.json"), "{")
	for i := range 100 {
		testutil.WriteFile(t, filepath.Join(f.Home, "memory", fmt.Sprintf("%d.md", i)), "новая запись\n")
	}
	start := time.Now()
	if _, err := bothist.Record(t.Context(), f.Paths, bothist.Source{Author: "owner"}); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	t.Logf("prompt with 100 changed memory files: %s", elapsed)
	log, err := bothist.List(t.Context(), f.Paths, 1)
	if elapsed >= 2*time.Second || err != nil || len(log) != 1 || len(log[0].Paths) != 100 {
		t.Fatal(log, err)
	}
}

func TestContext2000Items(t *testing.T) {
	f := setup(t)
	testutil.WriteFile(t, filepath.Join(f.Home, "MEMORY.md"), strings.Repeat("я", 8000)+"\nending")
	dir := filepath.Join(f.root, "state/items")
	for n := 1; n <= 2000; n++ {
		id, status, extra := f.ID, "planned", ""
		switch n {
		case 2:
			status = "working"
		case 3:
			status, extra = "waiting", `,"waiting":{"note":"Жду CI","wake":"a_5"}`
		case 4:
			status, extra = "needs_you", `,"ask":{"question":"Можно\nвыпускать?"}`
		case 5:
			id = "other"
			status = "needs_you"
		case 6:
			status = "done"
		}
		data := fmt.Sprintf(`{"bot":%q,"n":%d,"status":%q,"title":"Проверить выпуск 😁","events":[{"kind":"add","by":"bot"}]%s}`, id, n, status, extra)
		testutil.WriteFile(t, filepath.Join(dir, fmt.Sprint(n)+".json"), data)
	}
	for _, app := range []string{"codex", "claude"} {
		start := time.Now()
		out, err := Context(f.Bot, app, "chat", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		t.Logf("%s context with 2000 items: %s", app, elapsed)
		if elapsed >= 2*time.Second || !utf8.ValidString(out) || utf8.RuneCountInString(out) > 9000 ||
			app == "codex" && len(out) > 10000 || app == "claude" && strings.Count(out, "я") != 6000 ||
			!strings.Contains(out, "2 lines remaining") || !strings.Contains(out, introduction) {
			t.Fatal(elapsed, len(out), strings.Count(out, "я"))
		}
		i, j, k, l := strings.Index(out, "#4 needs_you"), strings.Index(out, "#3 waiting"), strings.Index(out, "#2 working"), strings.Index(out, " planned ")
		if i < 0 || j <= i || k <= j || l <= k || strings.Contains(out, "#5 ") || strings.Contains(out, "#6 ") ||
			!strings.Contains(out, "Можно выпускать?") || !strings.Contains(out, "Жду CI") || !strings.Contains(out, "a_5") ||
			!strings.Contains(out, "herdr-bots item show N") || !strings.Contains(out, fmt.Sprintf("and %d more", 1998-strings.Count(out, "\n#"))) {
			t.Fatalf("%.1800s", out)
		}
		if end := strings.Index(out[i:], " more"); end < 0 || utf8.RuneCountInString(out[i:i+end+5]) > 1500 {
			t.Error("items exceed 1500 characters")
		}
	}
}
