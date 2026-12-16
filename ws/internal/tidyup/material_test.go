package tidyup

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

var day = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func row(n int, turn, event, text string) Row {
	at := day.Add(time.Duration(n) * time.Second)
	return Row{botjournal.Event{At: at, Terminal: "t1", Session: "s1", Turn: turn, Event: event, Origin: "owner", Text: &text},
		botjournal.Position{File: at.Format(time.DateOnly) + ".jsonl", Offset: int64(n * 100)}}
}

func failed(id, status string, n int) botrun.Run {
	end := day.Add(time.Duration(n) * time.Second)
	return botrun.Run{ID: id, Prompt: "build", StartedAt: end.Add(-3 * time.Second), EndedAt: end, Reason: "ERR_IO", Status: status}
}

func undone(n int) Undo {
	u := Undo{Entry: bothist.Entry{Source: bothist.Source{Author: "undo", Undo: "original"}, ID: "undo-id", Time: day.Unix() + int64(n)}}
	change := bothist.Change{Path: "MEMORY.md"}
	change.Lines = []string{"@@ -1 +1 @@", "-REJECTED", "+previous"}
	u.Changes = []bothist.Change{change}
	return u
}

func TestMaterial(t *testing.T) {
	r := botrun.Run{ID: "r_" + strings.Repeat("a", 64), Source: "owner", Via: "panel", CreatedAt: day, Prompt: "my words"}
	owner := row(1, "a", "prompt", r.Message()+"\n"+botrun.Foreign("somebody else's diff"))
	s := Snapshot{Journal: []Row{owner, row(2, "a", "prompt", "clarification"), row(3, "a", "answer", "first stop"),
		row(5, "a", "answer", "reply\n"+botrun.Foreign("quoted reply")), row(6, "b", "prompt", "late question")},
		Runs:  []botrun.Run{failed("r_b", "timeout", 5), failed("r_a", "error", 5), failed("r_skip", "skipped", 3), failed("r_ok", "done", 8)},
		Undos: []Undo{undone(5)}}
	for i, origin := range []string{"agent", "schedule", "event", "job", "worker"} {
		id := fmt.Sprint(i)
		p := row(7, id, "prompt", "hidden")
		p.Origin = origin
		s.Journal = append(s.Journal, p, row(8, id, "answer", "automatic"))
	}
	for i := 0; i < 2; i++ {
		e := row(9, "b", "answer", "other chat")
		if i == 0 {
			e.Terminal = "t2"
		} else {
			e.Session = "s2"
		}
		s.Journal = append(s.Journal, e)
	}
	input, cut := s.material()
	for _, bad := range []string{"somebody", "quoted", "herdr-bots", "first stop", "late question", "other chat", "hidden", "automatic", "r_skip", "r_ok"} {
		if strings.Contains(input, bad) {
			t.Errorf("%q leaked: %s", bad, input)
		}
	}
	tail := input
	for _, want := range []string{"owner: my words", "clarification", "bot: reply", "r_a", "error", "duration 3s", "ERR_IO", "build", "r_b", "timeout", "undo-id", "original", "-REJECTED"} {
		var ok bool
		if _, tail, ok = strings.Cut(tail, want); !ok {
			t.Fatalf("missing or out of order %q: %s", want, input)
		}
	}
	if !strings.HasSuffix(cut.Pair.Key, "500") || cut.Run.Key != "r_b" || cut.Undo.Key != "undo-id" {
		t.Fatal(cut)
	}
	s.Through = cut
	if more, next := s.material(); more != "" || next != cut {
		t.Fatal(more, next)
	}
	s.Journal = append(s.Journal, row(10, "b", "answer", "late reply"))
	more, next := s.material()
	if !strings.Contains(more, "late question") || !strings.Contains(more, "late reply") || strings.Contains(more, "my words") || next.Pair == cut.Pair {
		t.Fatal(more, next)
	}
}

func TestResumedPair(t *testing.T) {
	rows := []Row{row(1, "a", "prompt", "remember"), row(2, "a", "limit", ""),
		row(3, "b", "prompt", "continue"), row(4, "b", "prompt", "continue"), row(5, "b", "answer", "saved")}
	for j := range rows {
		rows[j].Run = "r"
		if j >= 2 {
			rows[j].Terminal, rows[j].Origin = "t2", "job"
		}
	}
	input, _ := (Snapshot{Journal: rows, Runs: []botrun.Run{{ID: "r", Status: "done"}}}).material()
	if !strings.Contains(input, "owner: remember\nbot: saved") || strings.Contains(input, "continue") {
		t.Fatal(input)
	}
}

func TestInterruptedPair(t *testing.T) {
	rows := []Row{row(1, "a", "prompt", "which color?"), row(2, "a", "answer", "red"),
		row(3, "b", "prompt", "continue"), row(4, "b", "answer", "blue")}
	for j := range rows {
		rows[j].Run = "r"
		if j >= 2 {
			rows[j].Terminal, rows[j].Origin = "t2", "job"
		}
	}
	s := Snapshot{Journal: rows[:2], Runs: []botrun.Run{{ID: "r", Source: "owner",
		Interruption: botrun.Interruption{Session: "s1", Turn: "a", At: day}}}}
	for _, status := range []string{"waiting_limit", "queued", "running", "skipped", "error"} {
		s.Runs[0].Status = status
		if input, cut := s.material(); strings.Contains(input, "bot: red") || cut.Pair != (Cursor{}) {
			t.Fatalf("%s: %q, %+v", status, input, cut)
		}
	}
	if input, cut := (Snapshot{Journal: rows[:2]}).material(); input != "" || cut.Pair != (Cursor{}) {
		t.Fatalf("after run cleanup: %q, %+v", input, cut)
	}
	s.Journal, s.Runs[0].Status = rows, "done"
	input, cut := s.material()
	if !strings.Contains(input, "owner: which color?\nbot: blue") || strings.Count(input, "which color?") != 1 {
		t.Fatal(input)
	}
	s.Through = cut
	if s.HasMaterial() {
		t.Fatal("repeated pair")
	}
}

func TestTelegramForward(t *testing.T) {
	for _, action := range []string{"", "answer"} {
		q := botrun.Request{Bot: "bot", Via: "telegram", Action: action, Item: 2, Now: day, Text: botrun.Foreign(">>> forwarded <<<")}
		r := q.Queue().Run
		s := Snapshot{Journal: []Row{row(1, "a", "prompt", r.Message()), row(2, "a", "answer", "reply")}}
		if input, _ := s.material(); input != "" {
			t.Fatal(input)
		}
		s.Journal = append(s.Journal, row(3, "a", "prompt", "my words"))
		if input, _ := s.material(); !strings.Contains(input, "owner: my words\n") || strings.Contains(input, "forwarded") {
			t.Fatal(input)
		}
	}
}

func TestWholeRecords(t *testing.T) {
	pair := Snapshot{Journal: []Row{row(1, "a", "prompt", "ask"), row(2, "a", "answer", "reply")}}
	for _, s := range []Snapshot{{Runs: []botrun.Run{failed("r1", "error", 3)}}, {Runs: []botrun.Run{failed("r1", "timeout", 3)}}, {Undos: []Undo{undone(3)}}} {
		expected, end := s.material()
		if expected == "" {
			t.Fatal("missing isolated source")
		}
		s.Journal = pair.Journal
		total, _ := s.material()
		*pair.Journal[1].Text += strings.Repeat("я", budget-utf8.RuneCountInString(total))
		input, cut := s.material()
		if utf8.RuneCountInString(input) != budget || !strings.HasSuffix(input, expected) {
			t.Fatal(len(input), cut)
		}
		*pair.Journal[1].Text += "я"
		input, cut = s.material()
		if strings.Contains(input, expected) || cut.Undo != (Cursor{}) || cut.Run != (Cursor{}) {
			t.Fatal(cut)
		}
		s.Through = cut
		tail, last := s.material()
		if tail != expected || last.Undo != end.Undo || last.Run != end.Run {
			t.Fatal(tail, last)
		}
		*pair.Journal[1].Text = "reply"
	}
}

func TestFragments(t *testing.T) {
	q := "Request " + strings.Repeat("ж", budget+90) + botrun.Foreign(strings.Repeat("foreign", 500))
	a := strings.Repeat("ю", budget+200)
	s := Snapshot{Journal: []Row{row(1, "unique", "prompt", q), row(2, "unique", "answer", a)}, Undos: []Undo{undone(3)}}
	var all string
	for part := 1; part <= 3; part++ {
		text, next := s.material()
		if !strings.Contains(text, fmt.Sprintf("Part %d, request: Request", part)) || !strings.Contains(text, "unique") ||
			!utf8.ValidString(text) || strings.Contains(text, "foreign") || utf8.RuneCountInString(text) > budget {
			t.Fatal(part, next)
		}
		if part != 3 && (next.Pair.Offset <= s.Through.Pair.Offset || next.Pair.Part != part || next.Undo != (Cursor{})) {
			t.Fatal(next)
		}
		if part == 3 && (!strings.Contains(text, "bot: ю") || !strings.Contains(text, "REJECTED") || next.Pair.Offset != 0) {
			t.Fatal(next)
		}
		for line := range strings.Lines(text) {
			if strings.HasPrefix(line, "owner: ") || strings.HasPrefix(line, "bot: ") {
				all += line
			}
		}
		s.Through = next
	}
	if strings.Count(all, "ж") != budget+90 || strings.Count(all, "ю") != budget+200 {
		t.Fatal("lost or repeated text")
	}
	if more, _ := s.material(); more != "" {
		t.Fatal("replayed")
	}
}
