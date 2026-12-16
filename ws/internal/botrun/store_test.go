package botrun

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun/records"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLocalResultAfterMissingTelegram(t *testing.T) {
	q := event()
	q.Rule.ResultsTo = "telegram"
	r := q.Queue().Run
	r.route(bot.Telegram{})
	q.Rule.ResultsTo = "herdr"
	r = r.Rebuild(q.Rule, q.Profile, bot.Telegram{}, false).Run
	r.Status, r.Result.Text = "done", "Local report"
	r.prepareDelivery("", bot.Telegram{})
	if r.Delivery == nil || !r.Delivery.Canceled || len(r.Delivery.Parts) != 0 {
		t.Fatal(r.Delivery)
	}
}

func home(t *testing.T, root, slug string) bot.Bot {
	t.Helper()
	b, err := bot.New(t.Context(), root, slug, slug, "", codex, bot.NoLaunch)
	check(t, err)
	return b
}

func TestSaveLockedWaitsForCleanup(t *testing.T) {
	root := t.TempDir()
	b := home(t, root, "demo")
	r := Request{Bot: b.ID, Now: now, UUID: "test"}.Queue().Run
	_, err := Create(t.Context(), b, r)
	check(t, err)
	lock, err := b.Lock(t.Context())
	check(t, err)
	defer lock.Close()
	done := make(chan error, 1)
	check(t, records.Guard(root, syscall.LOCK_EX, func() error {
		go func() { done <- r.SaveLocked(root, b, nil) }()
		select {
		case err := <-done:
			t.Fatal("run saved during cleanup", err)
		case <-time.After(50 * time.Millisecond):
		}
		return nil
	}))
	check(t, <-done)
}

func TestConcurrentCreate(t *testing.T) {
	if root := os.Getenv("BOTRUN_TEST_ROOT"); root != "" {
		b, err := bot.Load(root, "demo")
		check(t, err)
		q := job("start")
		q.Bot = b.ID
		r := q.Queue().Run
		r.Number = 1
		if os.Getenv("BOTRUN_SECOND") == "yes" {
			r.Number = 2
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, err := Create(ctx, b, r); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("write.lock: %v", err)
		}
		fmt.Println("waiting")
		won, err := Create(t.Context(), b, r)
		check(t, err)
		fmt.Println(won, r.Number)
		return
	}
	root := t.TempDir()
	b := home(t, root, "demo")
	lock, err := b.Lock(t.Context())
	check(t, err)
	defer lock.Close()
	var children []*exec.Cmd
	var reads []*bufio.Reader
	for _, second := range []string{"no", "yes"} {
		c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConcurrentCreate$")
		c.Env = append(os.Environ(), "BOTRUN_TEST_ROOT="+root, "BOTRUN_SECOND="+second)
		c.Stderr = os.Stderr
		out, err := c.StdoutPipe()
		check(t, err)
		rd := bufio.NewReader(out)
		check(t, c.Start())
		if s, err := rd.ReadString('\n'); err != nil || s != "waiting\n" {
			t.Fatal(s, err)
		}
		children = append(children, c)
		reads = append(reads, rd)
	}
	lock.Close()
	results := map[bool]int{}
	for i, c := range children {
		var won bool
		var n int
		if _, err := fmt.Fscanln(reads[i], &won, &n); err != nil {
			t.Fatal(err)
		}
		check(t, c.Wait())
		results[won] = n
	}
	rows, err := List(root)
	if err != nil || len(rows) != 1 || len(results) != 2 || rows[0].Number != results[true] {
		t.Fatal(rows, results, err)
	}
	r := rows[0]
	path := filepath.Join(root, "state/runs", r.ID+".json")
	before, err := os.ReadFile(path)
	check(t, err)
	r.Status = "done"
	if created, err := Create(t.Context(), b, r); err != nil || created {
		t.Fatal(created, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal(string(after), err)
	}
}

func TestInbox(t *testing.T) {
	warn := func(err error) { t.Error(err) }
	root, ctx := t.TempDir(), t.Context()
	a, b := home(t, root, "demo"), home(t, root, "other")
	if cards, err := ReadInbox(ctx, root, warn); err != nil || len(cards) != 0 {
		t.Fatal(cards, err)
	}
	finish := func(b bot.Bot, answer string) Run {
		t.Helper()
		q := event()
		q.Bot = b.ID
		r, o := sent(q)
		if created, err := Create(ctx, b, q.Queue().Run); err != nil || !created {
			t.Fatal(err)
		}
		o.At = now
		r = r.AdvanceAttempt(o).Run
		o.Kind, o.Text = "completed", answer
		d := r.AdvanceAttempt(o)
		check(t, Save(ctx, b, d.Run))
		got, err := Load(root, r.ID)
		if err != nil || got.Bot != b.ID || got.Result.Text != answer || !got.StartedAt.Equal(now) || !got.Trigger.Equal(r.Trigger) {
			t.Fatal(got, err)
		}
		expect(t, got.Replay(time.Time{}), d.Status, d.Reason, PostCard)
		for range 2 {
			check(t, Deliver(ctx, b, got, warn))
		}
		return got
	}
	first := finish(a, strings.Repeat("界", 70000))
	second := finish(b, "")
	check(t, Ack(ctx, root, a.ID, warn, first.ID, second.ID))
	check(t, Deliver(ctx, a, first, warn))
	cards, err := ReadInbox(ctx, root, warn)
	if err != nil || len(cards) != 2 || cards[0].Kind != "error" || cards[0].Body != "empty_answer" || cards[0].Read ||
		cards[1].Title != "News" || cards[1].ID != first.ID || !cards[1].Read || cards[1].Run != first.ID || cards[1].Body != first.Result.Text {
		t.Fatal(len(cards), err)
	}
	for _, name := range []string{"inbox.lock", "inbox.jsonl", "inbox.acked", "runs", "runs/" + first.ID + ".json"} {
		info, err := os.Stat(filepath.Join(root, "state", name))
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatal(name, err)
		}
	}
	unread, err := records.RemoveInbox(ctx, root, a.ID, warn)
	check(t, err)
	cards, err = ReadInbox(ctx, root, warn)
	if err != nil || unread != 1 || len(cards) != 1 || cards[0].ID != second.ID {
		t.Fatal(unread, cards, err)
	}
	for _, path := range []string{"inbox.jsonl", "inbox.acked"} {
		data, err := os.ReadFile(filepath.Join(root, "state", path))
		if err != nil || bytes.Contains(data, []byte(first.ID)) {
			t.Fatal(path, err)
		}
	}
	check(t, Ack(ctx, root, "", warn, second.ID))
	old := b
	old.ID = a.ID
	if err := Deliver(ctx, old, first, warn); err == nil {
		t.Fatal("accepted stale home")
	}
	check(t, os.Rename(b.State, b.State+".removed"))
	if _, err := Create(ctx, b, second); err == nil {
		t.Fatal("recreated removed state")
	}
	if err := Save(ctx, b, second); err == nil {
		t.Fatal("saved after removal")
	}
	if _, err := os.Stat(b.State); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	after, err := ReadInbox(ctx, root, warn)
	cards[0].Read = true
	if err != nil || !reflect.DeepEqual(after, cards) {
		t.Fatal(after, err)
	}
}

func TestOnceRecovery(t *testing.T) {
	root, ctx := t.TempDir(), t.Context()
	b := home(t, root, "demo")
	a, err := automation.Add(ctx, b, automation.Change{Name: new("News"), Prompt: new("Report"), Once: new(true), By: new(now.Format(time.RFC3339Nano))})
	check(t, err)
	q := once()
	q.Bot, q.Rule, q.Event = b.ID, &a, Event{}
	r, o := sent(q)
	d := r.AdvanceAttempt(Fact{Kind: "lost", Address: r.Address(), At: now})
	expect(t, d, "error", "delivery_unknown", WriteFinal, SaveRecord, DisableOnce, PostCard)
	check(t, automation.FinishOnce(ctx, b, d.Snapshot(), false))
	if got, err := automation.Show(b, a.ID); err != nil || got.Enabled {
		t.Fatal(got, err)
	}
	if _, err := automation.Edit(ctx, b, a.ID, automation.Change{Enabled: new(true), By: new(now.Add(time.Hour).Format(time.RFC3339)), Once: new(true)}); err != nil {
		t.Fatal(err)
	}
	accepted := r.AdvanceAttempt(o)
	expect(t, accepted.Run.Replay(time.Time{}), "running", "", RemoveOnce)
	for _, ok := range []bool{true, false} {
		check(t, automation.FinishOnce(ctx, b, d.Snapshot(), ok))
		if got, err := automation.Show(b, a.ID); err != nil || !got.Enabled {
			t.Fatal(got, err)
		}
	}
}

func TestListPartial(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state/runs")
	check(t, os.MkdirAll(dir, 0o700))
	check(t, os.Symlink("gone", filepath.Join(dir, "r_gone.json")))
	check(t, os.WriteFile(filepath.Join(dir, "r_ok.json"), []byte(`{"id":"r_ok"}`), 0o600))
	if rows, err := List(root); err != nil || len(rows) != 1 || rows[0].ID != "r_ok" {
		t.Errorf("missing: %v, %v", rows, err)
	}
	check(t, os.WriteFile(filepath.Join(dir, "r_bad.json"), []byte("{"), 0o600))
	if rows, err := List(root); err == nil || !strings.Contains(err.Error(), "r_bad") || errors.Is(err, os.ErrNotExist) || len(rows) != 1 || rows[0].ID != "r_ok" {
		t.Errorf("damaged: %v, %v", rows, err)
	}
}

func TestTornInbox(t *testing.T) {
	var warnings []string
	warn := func(err error) { warnings = append(warnings, err.Error()) }
	root, ctx := t.TempDir(), t.Context()
	b := home(t, root, "demo")
	file := filepath.Join(root, "state/inbox.jsonl")
	check(t, os.WriteFile(file, []byte("{\"id\":\"old\",\"bot\":\"other\"}\n{\n{\"id\":\"torn"), 0o600))
	cards, err := ReadInbox(ctx, root, warn)
	if err != nil || len(cards) != 1 || cards[0].ID != "old" || len(warnings) != 1 || !strings.Contains(warnings[0], "inbox.jsonl:2") {
		t.Fatal(cards, err, warnings)
	}
	check(t, Ack(ctx, root, "", warn, "old"))
	r := Run{Bot: b.ID, ID: "new", Status: "done", EndedAt: now, Prompt: "Report"}
	check(t, Deliver(ctx, b, r, warn))
	warnings = nil
	cards, err = ReadInbox(ctx, root, warn)
	if err != nil || len(cards) != 2 || cards[0].ID != r.ID || !cards[1].Read || len(warnings) != 2 || !strings.Contains(warnings[1], "inbox.jsonl:3") {
		t.Fatal(cards, err, warnings)
	}
	data, err := os.ReadFile(file)
	check(t, err)
	check(t, os.WriteFile(file, bytes.TrimSuffix(data, []byte("\n")), 0o600))
	check(t, Deliver(ctx, b, r, warn))
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(after, data) {
		t.Fatal(string(after), err)
	}
	check(t, os.WriteFile(file, bytes.TrimSuffix(data, []byte("\n")), 0o600))
	warnings = nil
	_, err = records.RemoveInbox(ctx, root, "other", warn)
	check(t, err)
	if cards, err := ReadInbox(ctx, root, warn); err != nil || len(cards) != 1 || cards[0].ID != r.ID || len(warnings) != 2 {
		t.Fatal(cards, err, warnings)
	}
}

func TestCardTitle(t *testing.T) {
	warn := func(err error) { t.Error(err) }
	root, ctx := t.TempDir(), t.Context()
	b := home(t, root, "demo")
	for _, tc := range []struct{ source, prompt, want string }{
		{"owner", " \n\t First line  \r\nSecond", "First line"},
		{"job", "start\n\nStart the introduction.\nNext", "Start the introduction."},
	} {
		r := Run{Bot: b.ID, ID: tc.source, Source: tc.source, Prompt: tc.prompt, Status: "error", Reason: "not_ready", EndedAt: now}
		check(t, Deliver(ctx, b, r, warn))
		cards, err := ReadInbox(ctx, root, warn)
		if err != nil || len(cards) == 0 || cards[0].Title != tc.want {
			t.Errorf("%s: %+v, %v", tc.source, cards, err)
		}
	}
}
