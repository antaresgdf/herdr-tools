package agent

import (
	"context"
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

func chatFixture(t *testing.T, mode string) (ChatAdapter, Launch) {
	t.Helper()
	dir := t.TempDir()
	s, _ := Lookup("codex")
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("testdata/codex.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd := fmt.Sprintf("#!/bin/sh\nexec %q -IS %q \"$@\"\n", py, script)
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(cmd), 0700); err != nil {
		t.Fatal(err)
	}
	return s.Chat, Launch{Dir: dir, Path: dir, Profile: Profile{Agent: "codex"}, BotID: "bot", ConversationID: "chat", RunID: "run", Attempt: 2,
		Env: []string{"HOME=" + dir, "CASE=" + mode, "HC_TERMINAL_ID=t1", "HERDR_BOT_WORKER=other", "HERDR_BOT_WORK_ID=foreign", "HERDR_BOT_BG=tidy", "HERDR_ATTEMPT=5"}}
}

func TestChatProbe(t *testing.T) {
	for mode, code := range map[string]string{"probe": "", "login": "signed_out", "bad_effort": "unknown_effort", "missing": "not_installed", "unknown": "", "key": "signed_out"} {
		t.Run(mode, func(t *testing.T) {
			a, l := chatFixture(t, mode)
			if mode == "missing" {
				l.Path = t.TempDir()
			}
			if mode == "unknown" {
				l.Profile.Model = "absent"
			}
			if mode == "bad_effort" {
				l.Profile.Effort = "low"
			}
			d := a.Probe(t.Context(), l)
			if d.Code != code || code != "" && (d.Action == "" || d.Message == "") {
				t.Fatal(d)
			}
			if mode == "unknown" && !strings.Contains(strings.Join(d.Warnings, " "), "absent") {
				t.Fatal(d)
			}
			if mode == "probe" && (!slices.Contains(d.Warnings, "project settings disabled") || d.ModelName != "Lab Model" || d.ActualProfile != (Profile{"codex", "model", "high"})) {
				t.Fatal(d)
			}
			if mode == "probe" && (d.Version != "0.177.4" || d.Provider != "lab" || d.Login != "not_required" || !slices.Contains(d.Capabilities, "questions") || !slices.Contains(d.Warnings, "Codex does not trust hook sessionStart")) {
				t.Fatal(d)
			}
			if _, err := os.Stat(filepath.Join(l.Dir, "opened")); !os.IsNotExist(err) {
				t.Fatal("probe opened a thread")
			}
		})
	}
}

func TestCodexWorkerEnvironment(t *testing.T) {
	s, _ := Lookup("codex")
	fields := map[string]string{"HERDR_BOT_WORKER": "bot", "HERDR_BOT_WORK_ID": "job"}
	for _, mode := range []string{"worker", "worker_alias", "worker_other_cli", "worker_other_home", "worker_wrong", "worker_rpc"} {
		t.Run(mode, func(t *testing.T) {
			_, l := chatFixture(t, mode)
			bin := filepath.Join(l.Dir, `a "quoted" path\bin`)
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "herdr-bots"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
				t.Fatal(err)
			}
			l.Path += ":" + bin
			flags, err := s.WorkerFlags(t.Context(), l, fields)
			if mode == "worker_rpc" {
				var d *Diagnosis
				if !errors.As(err, &d) || d.Code != "command_exec" || !strings.Contains(d.Message, "command/exec: sandbox unavailable") {
					t.Fatal(err)
				}
				return
			}
			if mode == "worker_wrong" || mode == "worker_other_cli" || mode == "worker_other_home" {
				var d *Diagnosis
				if !errors.As(err, &d) || d.Code != "shell_environment_policy" || !strings.Contains(d.Message, "HERDR_*") {
					t.Fatal(err)
				}
				return
			}
			if err != nil || !slices.Equal(flags, []string{"-c", `shell_environment_policy.set.HERDR_BOT_WORKER="bot"`,
				"-c", `shell_environment_policy.set.HERDR_BOT_WORK_ID="job"`}) {
				t.Fatal(flags, err)
			}
		})
	}
}

func openChat(t *testing.T, ctx context.Context, a ChatAdapter, l Launch) Process {
	t.Helper()
	p, err := a.Start(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.CloseInput(); p.Wait() })
	return p
}

func sendChat(t *testing.T, p Process, l Launch) {
	t.Helper()
	in := Input{Message: "message", Context: "context", Profile: l.Profile}
	if err := p.Send(in); err != nil {
		t.Fatal(err)
	}
	if p.Send(in) == nil {
		t.Fatal("sent twice")
	}
}

func TestChatExchange(t *testing.T) {
	for _, mode := range []string{"exchange", "early_question", "stop", "race"} {
		t.Run(mode, func(t *testing.T) {
			a, l := chatFixture(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			p := openChat(t, ctx, a, l)
			sendChat(t, p, l)
			command := make(chan error, 1)
			if mode == "exchange" {
				go func() {
					var result struct{ ExitCode int }
					command <- p.(*codexProcess).call(ctx, "command/exec", params{"command": []string{"/bin/sleep", "1"}}, &result)
				}()
			}
			var kinds []EventKind
			var delta, id string
			var last ChatEvent
			answer := map[string][]string{"color": {"custom"}}
			for e := range p.Events() {
				last = e
				kinds = append(kinds, e.Kind)
				if e.Session.ID != "thread" || e.Kind != Opened && e.NativeTurn != "turn" {
					t.Fatal(e)
				}
				switch e.Kind {
				case Opened:
					if e.Actual != (Profile{"codex", "model", "high"}) {
						t.Fatal(e)
					}
				case TextDelta:
					if e.Phase == "final_answer" {
						delta += e.Text
					}
				case Question:
					id = e.QuestionID
					if id == "" || len(e.Questions) != 1 || e.Questions[0].Options[1].Label != "red" || !e.Questions[0].IsOther {
						t.Fatal(e)
					}
					if mode == "stop" || mode == "race" {
						if err := p.Interrupt(e.NativeTurn); err != nil {
							t.Fatal(err)
						}
					} else if err := p.Answer(id, answer); err != nil {
						t.Fatal(err)
					}
					if p.Answer(id, answer) == nil {
						t.Fatal("duplicate answer")
					}
				case Resolved:
					if e.QuestionID != id || p.Answer(id, answer) == nil {
						t.Fatal(e)
					}
				case ToolEnd:
					if e.Tool.Output != "hello" || *e.Tool.ExitCode != 0 || e.Tool.Command == "" {
						t.Fatal(e)
					}
				}
			}
			if exit := p.Wait(); exit.Err != nil || !slices.Contains(kinds, Resolved) {
				t.Fatal(exit, kinds)
			}
			if mode == "exchange" {
				if err := <-command; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "exchange" && (delta != "MAIN" || !slices.Equal(kinds, []EventKind{Opened, Accepted, TextDelta, TextDelta, TextComplete, Question, Resolved, ToolStart, ToolEnd, TextDelta, TextDelta, TextComplete, Completed})) {
				t.Fatal(kinds, delta)
			}
			if mode == "early_question" && slices.Index(kinds, Question) >= slices.Index(kinds, Accepted) {
				t.Fatal(kinds)
			}
			if mode == "stop" {
				if last.Kind != Interrupted || last.Text != "" || !slices.Contains(kinds, TextComplete) {
					t.Fatal(kinds, last)
				}
			} else if last.Kind != Completed || last.Text != "MAIN" {
				t.Fatal(kinds, last)
			}
		})
	}
}

// In a project folder Codex asks before it leaves its sandbox.
func TestCodexApprovals(t *testing.T) {
	for _, mode := range []string{"approve", "approve_own"} {
		a, l := chatFixture(t, mode)
		l.Project, l.Ask = true, true
		p := openChat(t, t.Context(), a, l)
		sendChat(t, p, l)
		want := []struct {
			question, detail, answer string
			options                  []QuestionOption
		}{
			{"Run this command? It needs the network.", "npm test\n\nin /other", allowRule, []QuestionOption{{Label: allow}, {Label: allowTurn}, {Label: allowRule, Description: "Commands that start with npm test"}, {Label: deny}}},
			{"Allow network access to lab.test?", "curl", allow, []QuestionOption{{Label: allow}, {Label: deny}}},
			{"Apply these changes?", "/a.go\n+b", allowTurn, []QuestionOption{{Label: allow}, {Label: allowTurn}, {Label: deny}}},
			{"Allow more access for this turn?", "{\n  \"network\": {\n    \"enabled\": true\n  }\n}", allow, []QuestionOption{{Label: allow}, {Label: deny}}},
			{"Allow more access for this turn?", "{\n  \"network\": {\n    \"enabled\": true\n  }\n}", deny, []QuestionOption{{Label: allow}, {Label: deny}}},
			{"lab asks for permission Delete it?", "", allow, []QuestionOption{{Label: allow}, {Label: deny}}},
		}
		resolved, warned := 0, false
		var last ChatEvent
		for e := range p.Events() {
			last = e
			switch e.Kind {
			case Question:
				f, w := e.Questions[0], want[0]
				if f.Question != w.question || f.Detail != w.detail || !slices.Equal(f.Options, w.options) {
					t.Errorf("%+v", f)
				}
				if p.Answer(e.QuestionID, map[string][]string{"0": {"Maybe"}}) == nil {
					t.Error("took an answer the card does not offer")
				}
				if err := p.Answer(e.QuestionID, map[string][]string{"0": {w.answer}}); err != nil {
					t.Error(err)
				}
				want = want[1:]
			case Resolved:
				resolved++
			case Warning:
				warned = warned || strings.Contains(e.Text, "Who?")
			}
		}
		if last.Kind != Completed || len(want) != 0 || resolved != 6 || !warned {
			t.Fatalf("%s: %+v %v, %d left, %d resolved", mode, last, last.Diagnosis, len(want), resolved)
		}
	}
}

func TestChatResults(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		kind       EventKind
		text, code string
	}{
		{"early", Completed, "MAIN", ""}, {"compaction", Completed, "MAIN", ""},
		{"silent", Completed, "", ""}, {"space", Completed, "NO_REPLY ", ""},
		{"empty", Failed, "", "empty_answer"},
		{"reject", Rejected, "", "rejected"}, {"unknown_rpc", Failed, "", "incompatible"},
		{"disconnect", TransportError, "", "disconnected"}, {"other_turn", TransportError, "", "disconnected"},
		{"401", Failed, "", "server_refused"}, {"limit", Failed, "", "limit"}, {"undated", Failed, "", "limit"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			a, l := chatFixture(t, tc.mode)
			reset := time.Unix(1234567890, 0)
			l.ReadReset = func(path, turn string) time.Time {
				if tc.mode == "undated" {
					return time.Time{}
				}
				if path != "/lab/rollout" || turn != "turn" || tc.mode != "limit" {
					t.Errorf("wrong rollout: %q %q", path, turn)
				}
				return reset
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			p := openChat(t, ctx, a, l)
			sendChat(t, p, l)
			var kinds []EventKind
			var last ChatEvent
			for e := range p.Events() {
				last = e
				kinds = append(kinds, e.Kind)
			}
			if last.Kind != tc.kind || last.Text != tc.text || last.Silent != (tc.mode == "silent") || tc.code != "" && (last.Diagnosis == nil || last.Diagnosis.Code != tc.code) {
				t.Fatal(kinds, last, last.Diagnosis)
			}
			if slices.Contains(kinds, Accepted) == (tc.mode == "reject") {
				t.Fatal(kinds)
			}
			if tc.mode == "limit" && !last.ResetAt.Equal(reset) || tc.mode == "undated" && !last.ResetAt.IsZero() {
				t.Fatal(last)
			}
			if tc.mode == "unknown_rpc" && p.Wait().Err != nil {
				t.Fatal("did not reject RPC")
			}
			if tc.mode == "compaction" && !slices.Equal(kinds, []EventKind{Opened, Accepted, Compacted, ToolOutput, TextComplete, Completed}) {
				t.Fatal(kinds)
			}
		})
	}
}

func TestChatAdd(t *testing.T) {
	for mode, added := range map[string]bool{"add": true, "add_refused": false, "add_unread": false} {
		t.Run(mode, func(t *testing.T) {
			a, l := chatFixture(t, mode)
			p := openChat(t, t.Context(), a, l)
			more := Input{Message: "more"}
			if err := p.Add(t.Context(), "id", more); !errors.Is(err, ErrNotTaken) {
				t.Fatal("added before the turn", err)
			}
			sendChat(t, p, l)
			var kinds []EventKind
			result := make(chan error, 1)
			for e := range p.Events() {
				if e.Kind == Accepted {
					go func() { result <- p.Add(t.Context(), "id", more) }()
				}
				if e.Kind == Added && e.ItemID != "id" {
					t.Error(e)
				}
				kinds = append(kinds, e.Kind)
			}
			if err := <-result; errors.Is(err, ErrNotTaken) != (mode == "add_refused") {
				t.Error(err)
			}
			if slices.Contains(kinds, Added) != added || kinds[len(kinds)-1] != Completed {
				t.Error(kinds)
			}
			if err := p.Add(t.Context(), "late", more); !errors.Is(err, ErrNotTaken) {
				t.Error("added after the turn", err)
			}
		})
	}
}

func TestChatHistory(t *testing.T) {
	for _, mode := range []string{"history", "resume", "mismatch", "wrong_item", "lost", "effort"} {
		t.Run(mode, func(t *testing.T) {
			a, l := chatFixture(t, mode)
			l.Resume = SessionRef{Agent: "codex", ID: "thread", Provider: "lab"}
			l.NativeTurn = "new"
			l.HistoryOnly = mode == "history"
			if mode == "lost" {
				l.NativeTurn = "missing"
			}
			ctx := t.Context()
			if !l.HistoryOnly && mode != "resume" {
				_, err := a.Start(ctx, l)
				var d *Diagnosis
				if !errors.As(err, &d) || d.Stage != "history" && d.Code != "session_mismatch" {
					t.Fatal(err)
				}
				return
			}
			p := openChat(t, ctx, a, l)
			opened := <-p.Events()
			if mode == "resume" {
				if opened.History == nil || opened.History.Turns[0].Result.Kind != Interrupted {
					t.Fatal(opened)
				}
				sendChat(t, p, l)
				if (<-p.Events()).Kind != Accepted {
					t.Fatal("resume not accepted")
				}
				return
			}
			if p.Send(Input{Profile: l.Profile}) == nil {
				t.Fatal("sent during recovery")
			}
			page, err := p.History(ctx, l.Resume, "old", "")
			if err != nil || len(page.Turns) != 1 || page.Turns[0].Result.Text != "same" || len(page.Turns[0].Items) != 2 || !slices.Equal(page.Turns[0].Added, []string{"id"}) || page.Turns[0].NativeTurn != "old" {
				t.Fatal(page, err)
			}
		})
	}
}

func TestChatSlowConsumer(t *testing.T) {
	a, l := chatFixture(t, "slow")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := openChat(t, ctx, a, l)
	sendChat(t, p, l)
	deadline := time.After(4 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(l.Dir, "drained")); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("reader stalled")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-p.(*codexProcess).eof:
	case <-time.After(time.Second):
		t.Fatal("reader did not stop")
	}
	if _, ok := <-p.Events(); ok {
		t.Fatal("publisher still sending after cancellation")
	}
}

func TestChatShutdown(t *testing.T) {
	for _, mode := range []string{"held", "stall", "hang"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			a, l := chatFixture(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p := openChat(t, ctx, a, l)
			sendChat(t, p, l)
			var start time.Time
			var last EventKind
			for e := range p.Events() {
				last = e.Kind
				if e.Kind == Question {
					start = time.Now()
					if err := p.Interrupt(e.NativeTurn); err != nil {
						t.Fatal(err)
					}
				}
				if e.Kind == Completed {
					start = time.Now()
					if e.Text != "MAIN" {
						t.Fatal(e)
					}
					if mode == "held" {
						if exit := p.Wait(); exit.Err != nil || !exit.GroupAlive || time.Since(start) > time.Second {
							t.Fatal(exit)
						}
					}
				}
			}
			exit := p.Wait()
			if since := time.Since(start); since < 4500*time.Millisecond || since > 6500*time.Millisecond || ctx.Err() != nil {
				t.Fatal(since, exit)
			}
			if mode == "hang" && last != TransportError || mode != "hang" && last != Completed {
				t.Fatal(last)
			}
		})
	}
}

func TestChatOptionalCapabilities(t *testing.T) {
	for mode, effort := range map[string]string{"feature": "high", "feature_error": "high", "manual_config": "high", "manual_profile": "low", "manual_actual": "medium", "manual_null": "", "manual_refused": "high"} {
		t.Run(mode, func(t *testing.T) {
			a, l := chatFixture(t, mode)
			manual := strings.HasPrefix(mode, "manual")
			if manual {
				l.Profile.Model = "manual"
			}
			if mode == "manual_profile" {
				l.Profile.Effort = "low"
			}
			p := openChat(t, t.Context(), a, l)
			e := <-p.Events()
			if e.Kind != Opened || e.Actual.Effort != effort {
				t.Fatal(e)
			}
			d := e.Diagnosis
			warnings := strings.Join(d.Warnings, " ")
			if manual {
				if e.Actual.Model != "manual" || !strings.Contains(warnings, "manual") {
					t.Fatal(e, d)
				}
			} else if slices.Contains(d.Capabilities, "questions") || !strings.Contains(warnings, "question") {
				t.Fatal(d)
			}
			sendChat(t, p, l)
			for event := range p.Events() {
				e = event
			}
			if mode == "manual_refused" {
				if e.Kind != Failed || e.Diagnosis.Code != "server_refused" || e.Diagnosis.Message != "Model not found" {
					t.Fatal(e, e.Diagnosis)
				}
			} else if e.Kind != Completed || e.Text != "MAIN" {
				t.Fatal(e)
			}
		})
	}
}

func TestChatAnswer(t *testing.T) {
	for _, mode := range []string{"several", "unphased", "comments", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			a, l := chatFixture(t, mode)
			l.Resume = SessionRef{Agent: "codex", ID: "thread"}
			l.NativeTurn = "new"
			p := openChat(t, t.Context(), a, l)
			opened := <-p.Events()
			saved := opened.History.Turns[0].Result
			sendChat(t, p, l)
			var live ChatEvent
			for e := range p.Events() {
				live = e
			}
			for _, answer := range []ChatEvent{saved, live} {
				if mode == "comments" || mode == "mixed" {
					if answer.Kind != Failed || answer.Diagnosis.Code != "empty_answer" {
						t.Fatal(answer)
					}
				} else if answer.Kind != Completed || answer.ItemID != "1" || answer.Text != "answer 1" {
					t.Fatal(answer, answer.Diagnosis)
				}
			}
		})
	}
}
