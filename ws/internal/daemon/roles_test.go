package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
)

func addChatAgent(t *testing.T, s agent.Spec) {
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = append(before, s)
	agent.Registry = agenttest.ChatRoles(s.Key)
}

func TestQueueAgentRoles(t *testing.T) {
	s := agenttest.Nova()
	addChatAgent(t, s)
	f := setup(t, s.Key)
	f.d.fetch = func(_ context.Context, key string) limits.Report {
		t.Fatalf("unexpected limit request for %s", key)
		return limits.Report{}
	}
	f.ready()
	r := f.trial("")
	if r.Status != "running" || r.Agent != f.Agent || r.Terminal != "" || len(f.sent) != 1 || r.CanContinue() {
		t.Fatal(r, f.sent)
	}
	worker := botrun.Request{Bot: f.ID, Profile: f.Agent, Now: f.now, Job: "work", UUID: "worker"}.Queue().Run
	if _, _, err := botrun.Enqueue(t.Context(), f.Bot, worker); err == nil || !strings.Contains(err.Error(), agent.Worker.Reason()) {
		t.Fatal(err)
	}
	got := worker.Admit(botrun.Gate{Now: f.now, Profile: f.Agent})
	if got.Status != "error" || !strings.Contains(got.Reason, agent.Worker.Reason()) {
		t.Fatal(got)
	}
	cfg := f.Config
	cfg.fetch = nil
	newServer(cfg).fetch(t.Context(), s.Key)
}

func TestNightAgentRoles(t *testing.T) {
	s := agenttest.Nova()
	s.Writer = agenttest.Run
	addChatAgent(t, s)
	for _, pair := range []struct{ writer, reviewer string }{{"nova", "nova"}, {"nova", "claude"}, {"claude", "nova"}} {
		t.Run(pair.writer+"-"+pair.reviewer, func(t *testing.T) {
			f := setup(t, pair.writer)
			b, err := f.Set(bot.Change{ReviewAgent: &pair.reviewer, Tidy: new(true)})
			check(t, err)
			f.Bot = b
			_, f.now = b.Tidy.Slots(time.Now())
			f.nightAgents()
			f.pair("a", "remember")
			clear(f.d.limits)
			var requests []string
			f.d.fetch = func(_ context.Context, key string) limits.Report {
				requests = append(requests, key)
				return limits.Report{}
			}
			f.pulse()
			want := []string{}
			if pair.writer == "claude" || pair.reviewer == "claude" {
				want = []string{"claude"}
			}
			if result := f.state().Tidy; result.Status != "unchanged" || result.Review.Summary != "checked" || !slices.Equal(requests, want) {
				t.Fatal(requests, result)
			}
			writer, _ := agent.Lookup(pair.writer)
			reviewer, _ := agent.Lookup(pair.reviewer)
			if calls := f.file("calls"); calls != writer.Program+" writer\n"+reviewer.Program+" reviewer\n" {
				t.Fatal(calls)
			}
		})
	}
}

func TestDeferredRuleChangesAgent(t *testing.T) {
	addChatAgent(t, agenttest.Nova())
	f := setup(t, "claude")
	f.ready()
	a := f.rule("edit")
	a.RunsIn = "new"
	f.rules(a)
	reset := f.now.Add(time.Hour)
	f.d.limits["claude"] = botrun.Limit{Until: reset, Reset: reset}
	f.event(1)
	f.pulse()
	r := f.runs()[1]
	if r.Status != "deferred_limit" {
		t.Fatal(r)
	}
	_, err := automation.Edit(t.Context(), f.Bot, a.ID, automation.Change{Agent: new("nova")})
	check(t, err)
	f.pulse()
	if got := f.load(r); got.Agent.Agent != "nova" || got.Status != "queued" || !got.WaitUntil().IsZero() {
		t.Fatal(got)
	}
}

func TestQueuedTidyAfterAgentChange(t *testing.T) {
	addChatAgent(t, agenttest.Nova())
	f := setup(t, "codex")
	r := f.queue("tidy")
	_, err := f.Set(bot.Change{Agent: new("nova")})
	check(t, err)
	f.pulse()
	if got := f.load(r); got.Status != "skipped" || !strings.Contains(got.Reason, agent.Writer.Reason()) {
		t.Fatal(got)
	}
	if !strings.Contains(string(f.published()), agent.Writer.Reason()) {
		t.Fatal(string(f.published()))
	}
}

func TestBotAndReviewerRoles(t *testing.T) {
	s := agenttest.Nova()
	s.Interactive, s.Reviewer = []agent.Role{agent.Worker}, nil
	before := agent.Registry
	t.Cleanup(func() { agent.Registry = before })
	agent.Registry = append(before, s)
	f := setup(t, "codex")
	p := agent.Profile{Agent: s.Key}
	reject := func(err error, role agent.Role) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), role.Reason()) {
			t.Fatalf("want %s refusal, got %v", role, err)
		}
	}
	_, err := bot.New(t.Context(), f.Root, "x", "Test", "", p, bot.NoLaunch)
	reject(err, agent.Bot)
	_, err = f.Set(bot.Change{Agent: &s.Key})
	reject(err, agent.Bot)
	_, err = automation.Add(t.Context(), f.Bot, automation.Change{
		Agent: &s.Key, Name: new("News"), Prompt: new("Summarize"), Trigger: new("hourly")})
	reject(err, agent.Bot)
	chat := botrun.Request{Bot: f.ID, Profile: p, Now: f.now, Conversation: f.state().MainConversation, Text: "hi"}.Queue().Run
	_, _, err = botrun.Enqueue(t.Context(), f.Bot, chat)
	reject(err, agent.Bot)
	if d := chat.Admit(botrun.Gate{Now: f.now, Profile: p, Trusted: true, Segment: "seg"}); d.Status != "error" || !strings.Contains(d.Reason, agent.Bot.Reason()) {
		t.Fatal(d)
	}
	b, err := f.Set(bot.Change{ReviewAgent: &s.Key})
	check(t, err)
	if b.Tidy.On || b.Tidy.Review != p {
		t.Fatal(b.Tidy)
	}
	_, err = b.Set(bot.Change{Tidy: new(true)})
	reject(err, agent.Reviewer)
	tidy := botrun.Request{Bot: f.ID, Profile: b.Agent, Now: f.now, Job: "tidy"}.Queue().Run
	_, _, err = botrun.Enqueue(t.Context(), b, tidy)
	reject(err, agent.Reviewer)
	if len(f.runs()) != 0 {
		t.Fatal(f.runs())
	}
}

func TestWriterNeedsReviewer(t *testing.T) {
	s := agenttest.Nova()
	s.Writer, s.Reviewer = agenttest.Run, nil
	addChatAgent(t, s)
	b, err := bot.New(t.Context(), t.TempDir(), "test", "Test", "", agent.Profile{Agent: s.Key}, bot.NoLaunch)
	check(t, err)
	if b.Tidy.On || b.Tidy.Review.Agent != "" || !strings.Contains(b.TidyReason(), agent.Reviewer.Reason()) {
		t.Fatal(b.Tidy)
	}
	b, err = b.Set(bot.Change{ReviewAgent: new("claude"), Tidy: new(true)})
	check(t, err)
	if !b.Tidy.On || b.Tidy.Review.Agent != "claude" {
		t.Fatal(b.Tidy)
	}
}
