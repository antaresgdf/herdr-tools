package botjournal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/testutil"
)

func (f fixture) sent() botrun.Run {
	f.Helper()
	r := botrun.Request{Bot: f.ID, Profile: f.Agent, Now: time.Now(), Conversation: "A", Via: "panel", Text: "task"}.Queue().Run
	r.Number, r.Attempt, r.Phase, r.Status, r.Session, r.Turn = 1, 1, "accepted", "running", "s", "p"
	if _, err := botrun.Create(f.Context(), f.Bot, r); err != nil {
		f.Fatal(err)
	}
	f.Setenv("HERDR_CONVERSATION_ID", r.Conversation)
	f.Setenv("HERDR_RUN_ID", r.ID)
	f.Setenv("HERDR_ATTEMPT", "1")
	return r
}

func TestIntroduction(t *testing.T) {
	f := setup(t)
	testutil.WriteFile(t, filepath.Join(f.Home, "MEMORY.md"), strings.Repeat("я", 8000))
	for _, app := range []string{"claude", "codex"} {
		out, err := Context(f.Bot, app, "chat", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "without another greeting") || strings.Contains(out, "greet your owner") ||
			!strings.Contains(out, "Preserve Never") || !strings.Contains(out, "only with explicit owner consent to finish setup") ||
			!strings.Contains(out, "herdr-bots set -setup done") || strings.Contains(out, "After their answer") {
			t.Errorf("%s during setup: %.400s", app, out)
		}
	}
	var err error
	if f.Bot, err = f.Set(bot.Change{Setup: new("done")}); err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{"claude", "codex"} {
		out, err := Context(f.Bot, app, "chat", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "start job") || strings.Contains(out, "set -setup") || !strings.Contains(out, "я") {
			t.Errorf("%s after setup: %.400s", app, out)
		}
	}
}

func TestSetupOffer(t *testing.T) {
	f := setup(t)
	const offer = "offer setup only once per conversation"
	for _, tc := range []struct{ kind, template string }{
		{"chat", ""}, {"start", ""}, {"chat", "agent-watch"},
	} {
		f.Bot.Template = tc.template
		out, err := Context(f.Bot, "codex", tc.kind, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if tc.kind != "chat" || tc.template != "" {
			if strings.Contains(out, offer) {
				t.Errorf("unexpected offer on %s %s", tc.kind, tc.template)
			}
			continue
		}
		if strings.Contains(out, "Skip setup") {
			t.Error("setup requires the owner to ask first")
		}
		for _, want := range []string{"After answering or completing the request, " + offer,
			"exact text for your purpose and How I work", "what the owner told you", "keep existing meaningful text",
			"save it and finish setup", "The offer itself changes nothing", "Never remind them after refusal or silence"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q", want)
			}
		}
	}
}

func (f fixture) reply(want bool) {
	f.Helper()
	err := Reply(f.Context(), f.Bot, os.Getenv, []string{filepath.Join(f.Home, "SOUL.md")})
	if want && err != nil || !want && !errors.As(err, &NoRunError{}) {
		f.Fatalf("reply allowed %v, got %v", want, err)
	}
}

func TestReplyPipe(t *testing.T) {
	f := setup(t)
	f.sent()
	path := filepath.Join(f.root, "stream")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	fd, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	done := make(chan error, 1)
	go func() { done <- Reply(t.Context(), f.Bot, os.Getenv, []string{path}) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		fd.Close()
		t.Fatal("reply blocked reading a pipe", <-done)
	}
}

func TestReplySets(t *testing.T) {
	f := setup(t)
	f.reply(false)
	r := f.sent()
	t.Setenv("HERDR_BOT_ID", "another")
	f.reply(false)
	t.Setenv("HERDR_BOT_ID", f.ID)
	dir := filepath.Join(f.root, "state/runs", r.ID)
	testutil.WriteFile(t, filepath.Join(dir, "reply-orphan", "partial"), "unfinished")
	a, b := filepath.Join(f.root, "a/report.txt"), filepath.Join(f.root, "b/report.txt")
	testutil.WriteFile(t, a, "first")
	if err := Reply(t.Context(), f.Bot, os.Getenv, []string{a, b}); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if files, err := r.AttemptFiles(f.root); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	testutil.WriteFile(t, b, "second")
	f.reply(true)
	want := []string{"attempt-1/1/SOUL.md"}
	for n := 2; n <= 10; n++ {
		want = append(want, fmt.Sprintf("attempt-1/%d/1/report.txt", n), fmt.Sprintf("attempt-1/%d/2/report.txt", n))
		if err := Reply(t.Context(), f.Bot, os.Getenv, []string{a, b}); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WriteFile(t, a, "changed")
	files, err := r.AttemptFiles(f.root)
	if err != nil || !slices.Equal(files, want) {
		t.Fatal(files, err)
	}
	for i, path := range files[1:] {
		file := filepath.Join(dir, "files", path)
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0o600 || f.read(file) != []string{"first", "second"}[i%2] {
			t.Fatal(file, info, err)
		}
	}
	r.Attempt++
	if err := botrun.Save(t.Context(), f.Bot, r); err != nil {
		t.Fatal(err)
	}
	f.reply(false)
}

func TestRollout(t *testing.T) {
	const event = `{"timestamp":"1970-01-01T00:01:40Z","type":"event_msg","payload":{`
	const done = event + `"type":"task_complete","turn_id":"p"`
	const limit = done + `,"error":{"codex_error_info":"usage_limit_exceeded","message":"You’ve hit your usage limit. Try again later."}}}` + "\n"
	const first = `"primary":{"used_percent":101,"resets_at":200}`
	const second = `"secondary":{"used_percent":100,"resets_at":300}`
	const model = `"limit_id":"codex_other","limit_name":"gpt-5.2",`
	modelEnd := strings.Replace(limit, "limit.", "limit for gpt-5.2. Switch to another model now,", 1)
	count := func(s string) string { return event + `"type":"token_count","rate_limits":{` + s + "}}}\n" }
	path := filepath.Join(t.TempDir(), "rollout")
	for _, tc := range []struct {
		data, status string
		reset        int64
	}{
		{done + "}}\n", "done", 0},
		{strings.Replace(limit, `"p"`, `"q"`, 1), "", 0},
		{strings.Replace(limit, "usage_limit_exceeded", "rate_limit_exceeded", 1), "error", 0},
		{strings.Replace(limit, "You’ve hit your usage limit.", "Quota exceeded.", 1), "error", 0},
		{strings.Replace(limit, "limit.", "limit for model.", 1), "error", 0},
		{count(second) + count(model+first) + modelEnd, "limit", 200},
		{count(second) + count(model+`"primary":null`) + modelEnd, "error", 0},
		{count(model+first) + strings.Replace(modelEnd, "5.2", "5.3", 1), "error", 0},
		{count(`"spend_control_reached":true`) + limit, "error", 0},
		{count(`"rate_limit_reached_type":"workspace_owner_credits_depleted"`) + limit, "error", 0},
		{limit, "limit", 0},
		{count(first+","+second) + limit + count(`"secondary":null`), "limit", 300},
		{count(first) + count(`"secondary":{"used_percent":100}`) + limit, "limit", 0},
		{count(first) + count(`"limit_id":"codex","primary":null`) + limit, "limit", 0},
		{count(first) + count(`"limit_id":"model",`+second) + limit, "limit", 200},
		{count(`"primary":{"used_percent":100,"resets_at":100},"secondary":{"used_percent":90,"resets_at":201}`) + limit, "limit", 201},
		{count(`"primary":{"used_percent":89,"resets_at":200}`) + limit, "limit", 0},
	} {
		testutil.WriteFile(t, path, tc.data)
		r, err := (Rollout{Path: path, Turn: "p"}).Read()
		if err != nil || r.Status != tc.status || !(r.ResetAt.IsZero() && tc.reset == 0 || r.ResetAt.Unix() == tc.reset) {
			t.Error(tc.data, r, err)
		}
	}
	f := setup(t)
	run := f.sent()
	testutil.WriteFile(t, filepath.Join(f.Home, "MEMORY.md"), "no Stop")
	prefix := count(first) + count(model+second) + `{"type":"response_item","text":"` + strings.Repeat("x", 130000) + "\"}\n"
	testutil.WriteFile(t, path, prefix+limit[:50])
	r, err := (Rollout{Path: path, Turn: "p"}).Read()
	if err != nil || r.Status != "" || r.offset != int64(len(prefix)) {
		t.Fatal(r, err)
	}
	for completion, reset := range map[string]int64{limit: 200, modelEnd: 300} {
		testutil.WriteFile(t, path, prefix+completion)
		if end, err := r.Read(); err != nil || end.Status != "limit" || end.ResetAt.Unix() != reset {
			t.Fatal(end, err)
		}
	}
	if err := RunEvent(run, "final", time.Now()).RecordBotEdits(t.Context(), f.Paths); err != nil {
		t.Fatal(err)
	}
	if log, err := bothist.List(t.Context(), f.Paths, 1); err != nil || len(log) != 1 || log[0].Run != run.ID || log[0].Author != "bot" {
		t.Fatal(log, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
