package agent

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func claudeFixture(t *testing.T, mode string) (ChatAdapter, Launch) {
	t.Helper()
	dir := t.TempDir()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("testdata/claude.py")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "claude"), fmt.Appendf(nil, "#!/bin/sh\nexec %q -IS %q \"$@\"\n", py, script), 0700); err != nil {
		t.Fatal(err)
	}
	s, _ := Lookup("claude")
	return s.Chat, Launch{Dir: dir, Path: dir, Profile: Profile{Agent: "claude"}, BotID: "bot", ConversationID: "chat", RunID: "run", Attempt: 1,
		Env: []string{"HOME=" + dir, "CASE=" + mode, "HERDR_RUN_ID=foreign"}}
}

func TestClaudeProbe(t *testing.T) {
	for mode, code := range map[string]string{"probe": "", "login": "signed_out", "missing": "not_installed"} {
		a, l := claudeFixture(t, mode)
		if mode == "missing" {
			l.Path = t.TempDir()
		}
		d := a.Probe(t.Context(), l)
		if d.Code != code || code != "" && (d.Action == "" || d.Message == "") {
			t.Errorf("%s: %+v", mode, d)
		}
		if code == "" && (d.ModelName != "Lab 1" || d.ActualProfile != (Profile{"claude", "claude-lab-1", "high"}) || d.Login != "signed_in" ||
			d.Version != "2.1.347" || !slices.Contains(d.Capabilities, "image")) {
			t.Errorf("%+v", d)
		}
	}
}

func claudeTurnEvents(t *testing.T, mode string, act func(Process, ChatEvent)) (Process, []ChatEvent) {
	t.Helper()
	a, l := claudeFixture(t, mode)
	if mode == "permissions" {
		l.Project, l.Ask = true, true
	}
	p := openChat(t, t.Context(), a, l)
	in := Input{Message: "message", Context: "context", Profile: l.Profile}
	if mode == "exchange" {
		in.Images = []string{filepath.Join(l.Dir, "dot.png")}
		if err := os.WriteFile(in.Images[0], []byte("png"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var events []ChatEvent
	deadline := time.After(15 * time.Second)
	for {
		select {
		case e, ok := <-p.Events():
			if !ok {
				return p, events
			}
			events = append(events, e)
			if act != nil {
				act(p, e)
			}
			if e.Kind == Opened {
				if err := p.Send(in); err != nil {
					t.Fatal(err)
				}
				if p.Send(in) == nil {
					t.Fatal("sent twice")
				}
			}
		case <-deadline:
			t.Fatalf("no end of turn: %+v", events)
		}
	}
}

func TestClaudeExchange(t *testing.T) {
	for _, mode := range []string{"exchange", "late"} {
		_, events := claudeTurnEvents(t, mode, nil)
		var log []string
		tools := map[string]*Tool{}
		for _, e := range events {
			log = append(log, strings.TrimSpace(string(e.Kind)+" "+e.ItemID+" "+e.Text))
			if e.Kind == ToolStart {
				tools[e.ItemID] = e.Tool
			}
			if e.Kind == ToolEnd {
				tools[e.ItemID].Status, tools[e.ItemID].Output = e.Tool.Status, e.Tool.Output
			}
		}
		want := []string{"opened", "accepted", "textDelta m1/0 Ch", "textDelta m1/0 ecking", "textComplete m1/0 Checking",
			"toolStart t1", "toolEnd t1", "toolStart t2", "toolEnd t2", "toolStart t3", "toolEnd t3",
			"textDelta m2/1 An", "textDelta m2/1 swer", "textComplete m2/1 Answer", "completed m2/1 Answer"}
		if !slices.Equal(log, want) {
			t.Fatalf("%s:\n%q\n%q", mode, log, want)
		}
		if b := tools["t1"]; b.Name != "commandExecution" || b.Command != "make test" || b.Output != "done" || b.Status != "completed" {
			t.Error(*b)
		}
		if f := tools["t2"]; f.Name != "fileChange" || f.Changes[0].Path != "/a.go" || f.Output != "-a\n+b\n+c\n" {
			t.Error(*f)
		}
		if r := tools["t3"]; r.Name != "Read" || r.Command != "/b.go" || r.Status != "failed" {
			t.Error(*r)
		}
	}
}

func TestClaudeQuestions(t *testing.T) {
	answers := []map[string][]string{{"0": {"blue", "red"}}, {"0": {"Deny"}}, {"n": {"3"}, "ok": {"Yes"}}}
	var asked []ChatEvent
	_, events := claudeTurnEvents(t, "question", func(p Process, e ChatEvent) {
		if e.Kind != Question {
			return
		}
		asked = append(asked, e)
		if p.Answer(e.QuestionID, map[string][]string{}) == nil {
			t.Error("accepted an empty answer")
		}
		if err := p.Answer(e.QuestionID, answers[len(asked)-1]); err != nil {
			t.Error(err)
		}
		if p.Answer(e.QuestionID, answers[len(asked)-1]) == nil {
			t.Error("answered twice")
		}
	})
	if len(asked) != 3 || !asked[0].Questions[0].MultiSelect || !asked[0].Questions[0].IsOther || asked[1].Questions[0].IsOther {
		t.Fatalf("%+v", asked)
	}
	last := events[len(events)-1]
	if last.Kind != Completed || !last.Silent || last.Text != "" {
		t.Fatalf("%+v", last)
	}
	if !slices.ContainsFunc(events, func(e ChatEvent) bool { return e.Kind == Warning && strings.Contains(e.Text, "Open it") }) {
		t.Error("the owner did not learn about the refused form")
	}
}

// In a project folder Claude asks by the person's own settings. The card shows
// the command or the change, and what Claude would remember.
func TestClaudePermissions(t *testing.T) {
	want := []QuestionField{
		{Question: "Allow Bash?", Detail: "npm test", Options: []QuestionOption{{Label: allow}, {Label: allowRule, Description: "Bash(npm test:*)"}, {Label: deny}}},
		{Question: "Allow Edit?", Detail: "/a.go\n-a\n-b\n+c", Options: []QuestionOption{{Label: allow}, {Label: allowTurn, Description: "All file edits"}, {Label: deny}}},
		// What the card cannot describe is not offered.
		{Question: "Allow Edit?", Detail: "/a.go\n-a\n-b\n+c", Options: []QuestionOption{{Label: allow}, {Label: deny}}},
	}
	answers := []string{allowRule, allowTurn, allow}
	_, events := claudeTurnEvents(t, "permissions", func(p Process, e ChatEvent) {
		if e.Kind != Question {
			return
		}
		f, w := e.Questions[0], want[0]
		if f.Question != w.Question || f.Detail != w.Detail || !slices.Equal(f.Options, w.Options) {
			t.Errorf("%+v", f)
		}
		if err := p.Answer(e.QuestionID, map[string][]string{"0": {answers[0]}}); err != nil {
			t.Error(err)
		}
		want, answers = want[1:], answers[1:]
	})
	if last := events[len(events)-1]; len(want) != 0 || last.Kind != Completed || last.Text != "Done" {
		t.Fatalf("%+v", last)
	}
	if got := claudeDetail("mcp__lab__run", []byte(`{"x":1}`)) + claudeDetail("Bash", []byte(`{"command":"`+strings.Repeat("я", 30000)+`"}`)); !strings.HasPrefix(got, `{"x":1}`) || !strings.HasSuffix(got, "not shown.") || len(got) > 41000 {
		t.Fatal(len(got))
	}
}

func TestClaudeEndings(t *testing.T) {
	for mode, want := range map[string]struct {
		kind EventKind
		code string
	}{"stop": {Interrupted, ""}, "limit": {Failed, "limit"}, "undated": {Failed, "agent_error"}, "refused": {Failed, "server_refused"}} {
		p, events := claudeTurnEvents(t, mode, func(p Process, e ChatEvent) {
			if e.Kind == Question {
				if err := p.Interrupt(e.NativeTurn); err != nil {
					t.Error(err)
				}
			}
		})
		last := events[len(events)-1]
		code := ""
		if last.Diagnosis != nil {
			code = last.Diagnosis.Code
		}
		if last.Kind != want.kind || code != want.code || (mode == "limit") != !last.ResetAt.IsZero() {
			t.Errorf("%s: %+v %s", mode, last, code)
		}
		if exit := p.Wait(); exit.Err != nil {
			t.Error(mode, "reported the exit status of a finished turn", exit.Err)
		}
	}
}

func TestClaudeAdd(t *testing.T) {
	for mode, want := range map[string][]string{
		"add_step":   {"added id", "textComplete m1/0 Both", "completed m1/0 Both"},
		"add_answer": {"textComplete m1/0 First", "added id", "textComplete m2/0 Second", "completed m2/0 Second"},
		"add_failed": {"failed"},
		"add_stop":   {"interrupted"},
	} {
		t.Run(mode, func(t *testing.T) {
			more := Input{Message: "more"}
			p, events := claudeTurnEvents(t, mode, func(p Process, e ChatEvent) {
				switch {
				case e.Kind == Opened:
					if p.(*claudeProcess).sent {
						t.Fatal("handled Opened after Send")
					}
					if err := p.Add(t.Context(), "id", more); !errors.Is(err, ErrNotTaken) {
						t.Error("added before the turn", err)
					}
				case e.Kind == ToolEnd:
					if err := p.Add(t.Context(), "id", more); err != nil {
						t.Error(err)
					}
					if mode == "add_stop" {
						if err := p.Interrupt(e.NativeTurn); err != nil {
							t.Error(err)
						}
						if err := p.Add(t.Context(), "late", more); !errors.Is(err, ErrNotTaken) {
							t.Error("added after Stop", err)
						}
					}
				}
			})
			var log []string
			turn := ""
			for _, e := range events {
				turn = cmp.Or(turn, e.NativeTurn)
				if turn != e.NativeTurn {
					t.Error("the turn changed its ID", e)
				}
				if slices.Contains([]EventKind{Added, TextComplete, Completed, Failed, Interrupted}, e.Kind) {
					log = append(log, strings.TrimSpace(string(e.Kind)+" "+e.ItemID+" "+e.Text))
				}
			}
			if !slices.Equal(log, want) {
				t.Errorf("%q", log)
			}
			p.Wait()
			if _, err := os.Stat(filepath.Join(p.(*claudeProcess).launch.Dir, "went on")); err == nil {
				t.Error("Claude went on with a message that stays in the queue")
			}
		})
	}
}

func saveTranscript(t *testing.T, l Launch, id string, rows ...string) {
	t.Helper()
	dir := filepath.Join(l.Dir, ".claude/projects/bot")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(strings.Join(rows, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeResume(t *testing.T) {
	a, l := claudeFixture(t, "gone")
	l.Resume, l.NativeTurn = SessionRef{Agent: "claude", ID: "s"}, "u1"
	code := func() string {
		_, err := a.Start(t.Context(), l)
		var d *Diagnosis
		if !errors.As(err, &d) {
			t.Fatal(err)
		}
		return d.Code
	}
	if got := code(); got != "history_mismatch" {
		t.Fatal("missing transcript:", got)
	}
	saveTranscript(t, l, "s", `{"type":"user","uuid":"other","message":{"content":"Hi"}}`)
	if got := code(); got != "history_mismatch" {
		t.Fatal("foreign transcript:", got)
	}
	saveTranscript(t, l, "s", `{"type":"user","uuid":"u1","message":{"content":"Hi"}}`)
	if got := code(); got != "resume_failed" {
		t.Fatal("refused resume:", got)
	}
	l.OnStart = func(int) error { return errors.New("locked") }
	if got := code(); got != "incompatible" {
		t.Fatal("a local failure lost the session:", got)
	}
	l.OnStart = nil
	l.Resume.Provider = "bedrock"
	if got := code(); got != "session_mismatch" {
		t.Fatal("another provider:", got)
	}
}

func TestClaudeHistory(t *testing.T) {
	a, l := claudeFixture(t, "history")
	l.HistoryOnly, l.Resume = true, SessionRef{Agent: "claude", ID: "s"}
	user := `{"type":"user","uuid":"u1","message":{"content":[{"type":"text","text":"Do"}]}}`
	tool := `{"type":"assistant","message":{"content":[{"type":"text","text":"Wait"}]}}` + "\n" + `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t"}]}}`
	result := `{"type":"user","toolUseResult":"x","message":{"content":[{"type":"tool_result","tool_use_id":"t","content":"ok"}]}}`
	answer := `{"type":"assistant","message":{"content":[{"type":"text","text":"Done"}]}}`
	next := `{"type":"user","uuid":"u2","message":{"content":"Next"}}` + "\n" + `{"type":"assistant","message":{"content":[{"type":"text","text":"Other"}]}}`
	for name, c := range map[string]struct {
		rows []string
		kind EventKind
		text string
	}{
		"done":        {[]string{user, tool, result, answer, next}, Completed, "Done"},
		"tool":        {[]string{user, tool, result}, "", ""},
		"empty":       {[]string{user}, "", ""},
		"interrupted": {[]string{user, tool, `{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`}, Interrupted, ""},
		"refused":     {[]string{user, `{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"Limit"}]}}`}, Failed, ""},
	} {
		saveTranscript(t, l, "s", c.rows...)
		p, err := a.Start(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		page, err := p.History(t.Context(), l.Resume, "u1", "")
		if err != nil || len(page.Turns) != 1 {
			t.Fatal(name, page, err)
		}
		if got := page.Turns[0].Result; got.Kind != c.kind || got.Text != c.text {
			t.Errorf("%s: %+v", name, got)
		}
		if _, err := p.History(t.Context(), l.Resume, "absent", ""); err == nil {
			t.Error(name, "confirmed an unknown turn")
		}
		p.CloseInput()
	}
	// Messages added to the turn, read at a step or answered after the first answer.
	l.Added = []string{"u2", "u3", "u4"}
	step := `{"type":"attachment","uuid":"a","attachment":{"type":"queued_command","source_uuid":"u3"}}`
	for _, c := range []struct {
		rows  []string
		added []string
		text  string
	}{
		{[]string{user, tool, result, step, answer}, []string{"u3"}, "Done"},
		{[]string{user, tool, result, step}, []string{"u3"}, ""},
		{[]string{user, answer, next}, []string{"u2"}, "Other"},
		{[]string{user, answer}, nil, "Done"},
	} {
		saveTranscript(t, l, "s", c.rows...)
		p, err := a.Start(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		page, err := p.History(t.Context(), l.Resume, "u1", "")
		if err != nil || !slices.Equal(page.Turns[0].Added, c.added) || page.Turns[0].Result.Text != c.text {
			t.Errorf("%+v %v, want %v %q", page, err, c.added, c.text)
		}
		p.CloseInput()
	}
	if _, err := os.Stat(filepath.Join(l.Dir, "inspected")); !os.IsNotExist(err) {
		t.Error("history started the CLI")
	}
}
