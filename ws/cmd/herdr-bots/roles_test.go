package main

import (
	"bytes"
	"path/filepath"
	"strings"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
	"herdr-tools/ws/internal/bot"

	"herdr-tools/ws/internal/testutil"
)

func agentRoles(c command, b bot.Bot) {
	c.equal(c.ok("doctor", "-agent", "pi", "-json"), `{"agent":"pi","status":"unavailable","login":"/login"}`)
	c.asOwner()
	before := agent.Registry
	c.Cleanup(func() { agent.Registry = before })
	agent.Registry = agenttest.ChatRoles("pi")
	const notice = "No usage checks or automatic resume."
	for _, args := range [][]string{{"new", "-h"}, {"new", "-trust", "-name", "Pi", "-agent", "pi", "pi"}} {
		var out, stderr bytes.Buffer
		if code := run(c.Context(), args, nil, &out, &stderr); code != 0 || !strings.Contains(stderr.String(), notice) {
			c.Fatal(args, code, out.String(), stderr.String())
		}
	}
	if got := decode[bot.Bot](c.T, c.ok("show", "-bot", "pi", "-json")); got.Agent.Agent != "pi" {
		c.Fatal(got)
	}
	c.ok("set", "-bot", b.ID, "-review-agent", "pi", "-tidy=true")
	c.ok("set", "-bot", b.ID, "-review-agent", "codex")
	c.equal(c.ok("doctor", "-agent", "nova", "-json"), `{"agent":"nova","status":"unavailable"}`)
	c.ok("new", "-trust", "-agent", "nova", "-name", "Test", "sample")
	if got := decode[bot.Bot](c.T, c.ok("show", "-bot", "sample", "-json")); got.Tidy.On {
		c.Fatal(got)
	}
	if msg := c.problem(2, "new", "-trust", "-json", "-name", "X", "-agent", "nova", "-tidy=true", "x"); !strings.Contains(msg, agent.Writer.Reason()) {
		c.Fatal(msg)
	}
	c.ok("set", "-bot", b.ID, "-review-model", "saved", "-review-effort", "high")
	got := decode[struct {
		bot.Bot
		Notice string
	}](c.T, c.ok("set", "-bot", b.ID, "-json", "-agent", "nova"))
	want := agent.Profile{Agent: "codex", Model: "saved", Effort: "high"}
	if got.Tidy.On || got.Tidy.Review != want || !strings.Contains(got.Notice, agent.Writer.Reason()) {
		c.Fatal(got)
	}
	for _, args := range [][]string{{"tidy", "-bot", b.ID, "-json"}, {"set", "-bot", b.ID, "-tidy=true", "-json"}} {
		if msg := c.problem(2, args...); !strings.Contains(msg, agent.Writer.Reason()) {
			c.Fatal(msg)
		}
	}
	c.ok("set", "-bot", b.ID, "-agent", "claude", "-tidy=true")
	if out := c.ok("set", "-bot", b.ID, "-agent", "nova"); !strings.Contains(out, "Nightly tidy-up was turned off") {
		c.Fatal(out)
	}
	if got := decode[bot.Bot](c.T, c.ok("show", "-bot", b.ID, "-json")); got.Tidy.On || got.Tidy.Review != want {
		c.Fatal(got)
	}
	c.ok("set", "-bot", b.ID, "-agent", "codex", "-review-agent", "nova", "-tidy=true")
	c.asBot(b)
	c.addItem()
	dir := c.TempDir()
	spec := filepath.Join(dir, "job")
	testutil.WriteFile(c.T, spec, "Test")
	testutil.WriteFile(c.T, filepath.Join(dir, ".ws.json"), `{"root":{},"agents":{"task":{"agent":"nova"}}}`)
	args := []string{"work", "start", "-json", "-cwd", dir, "-item", "1", "-spec-file", spec}
	for _, a := range [][]string{args, append(args, "-agent", "nova")} {
		if msg := c.problem(2, a...); !strings.Contains(msg, agent.Worker.Reason()) {
			c.Fatal(msg)
		}
	}
	if runs, err := c.jobs(); err != nil || len(runs) != 0 {
		c.Fatal(runs, err)
	}
	c.ok(append(args, "-agent", "claude")...)
	c.ok("automations", "add", "-agent", "nova", "-name", "Test", "-trigger", "hourly", "-prompt", "Check")
}
