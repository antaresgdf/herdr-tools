package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/pathx"
	"herdr-tools/ws/internal/testutil"
)

func workerCommands(c command, b bot.Bot) {
	c.addItem()
	root, err := pathx.Canonical(c.TempDir())
	must(c.T, err)
	project := filepath.Join(root, "api")
	task := project + ".tasks/fix"
	dir := filepath.Join(task, "src")
	must(c.T, os.MkdirAll(dir, 0700))
	link := filepath.Join(root, "link")
	must(c.T, os.Symlink(dir, link))
	spec := filepath.Join(root, "spec")
	testutil.WriteFile(c.T, spec, "Fix the build\nRun tests")
	testutil.WriteFile(c.T, filepath.Join(task, ".ws-task.json"), fmt.Sprintf(`{"version":2,"project_root":%q,"task":"fix"}`, project))
	config := filepath.Join(project, ".ws.json")
	testutil.WriteFile(c.T, config, `{"root":{},"agents":{"task":{"agent":"claude","model":"opus","effort":"high"}}}`)
	args := func(cwd string, flags ...string) []string {
		return append([]string{"work", "start", "-json", "-bot", b.Slug, "-item", "1", "-spec-file", spec, "-cwd", cwd, "-name", "Build"}, flags...)
	}
	c.asOwner()
	c.problem(6, args(project)...)
	c.problem(6, "work", "start", "-json")
	c.Setenv("HERDR_BOT_WORKER", b.ID)
	c.problem(6, "send", "-bot", b.Slug, "-json", "-text", "worker")
	c.problem(6, "item", "answer", "-bot", b.Slug, "-json", "-text", "yes", "1")
	c.Setenv("HERDR_BOT_WORKER", "")
	c.asBot(b)
	must(c.T, os.Symlink(os.Getenv("HOME"), filepath.Join(root, "home")))
	c.Setenv("HOME", filepath.Join(root, "home"))
	c.problem(2, args(b.Home, "-agent", "codex")...)
	other, err := bot.New(c.Context(), c.root, "other", "Other", "", b.Agent, bot.NoLaunch)
	must(c.T, err)
	c.problem(2, args(filepath.Join(other.Home, "memory"), "-agent", "codex")...)
	c.problem(2, "item", "link", "-worker", "t2", "-json", "1")
	c.problem(3, args(project, "-item", "2")...)
	c.problem(2, args(project, "-effort", "?")...)
	for _, tc := range []struct {
		cwd, work, task string
		flags           []string
		want            agent.Profile
	}{
		{link, dir, task, nil, agent.Profile{Agent: "claude", Model: "opus", Effort: "high"}},
		{project, project, "", []string{"-agent", "claude", "-model", "sonnet"}, agent.Profile{Agent: "claude", Model: "sonnet"}},
		{project, project, "", []string{"-model", "sonnet", "-effort", "max"}, agent.Profile{Agent: "claude", Model: "sonnet", Effort: "max"}},
		{project, project, "", []string{"-model=", "-effort="}, agent.Profile{Agent: "claude"}},
		{dir, dir, task, []string{"-agent", "codex"}, agent.Profile{Agent: "codex"}},
		{root, root, "", []string{"-agent", "claude", "-effort", "low"}, agent.Profile{Agent: "claude", Effort: "low"}},
	} {
		id := decode[map[string]string](c.T, c.ok(args(tc.cwd, tc.flags...)...))["id"]
		r, err := botrun.Load(c.root, id)
		must(c.T, err)
		if r.Bot != b.ID || r.Status != "queued" || r.Source != "job" || r.Item != 1 || r.Agent != tc.want ||
			r.Name != "Build" || r.CWD != tc.work || r.Task != tc.task {
			c.Fatal(r)
		}
	}
	testutil.WriteFile(c.T, config, `{"root":{},"agents":{"task":{"agent":"pi","model":"lab/plain"}}}`)
	id := decode[map[string]string](c.T, c.ok(args(project)...))["id"]
	if r, err := botrun.Load(c.root, id); err != nil || r.Agent != (agent.Profile{Agent: "pi", Model: "lab/plain"}) {
		c.Fatal(r, err)
	}
	for _, cfg := range []string{`{"root":{}}`, `{"root":{},"agents":{"task":{"agent":"other"}}}`} {
		testutil.WriteFile(c.T, config, cfg)
		for _, a := range [][]string{args(root), args(project), args(project, "-agent", "other")} {
			if msg := c.problem(2, a...); !strings.Contains(msg, "-agent") {
				c.Fatal(msg)
			}
		}
		c.ok(args(project, "-agent", "codex")...)
	}
	testutil.WriteFile(c.T, config, "{")
	c.problem(1, args(project, "-agent", "codex")...)
	c.ok("item", "done", "1")
	c.problem(2, args(root, "-agent", "codex")...)
	must(c.T, os.Remove(spec))
	runs, err := c.jobs()
	must(c.T, err)
	if len(runs) != 9 {
		c.Fatal(runs)
	}
	for _, r := range runs {
		message := r.Message()
		h, ok := botrun.ParseHeader(strings.SplitN(message, "\n", 2)[0])
		if !ok || h.Name != "work" || !strings.Contains(message, "Fix the build\nRun tests") ||
			!strings.Contains(message, "herdr-bots send -bot demo -item 1 -text-file") {
			c.Fatal(message)
		}
	}
	workerStop(c, b, runs[0])
}

func workerStop(c command, b bot.Bot, r botrun.Run) {
	c.ok("item", "set", "-status", "working", "1")
	c.ok("item", "link", "-pr", "acme/api#4", "1")
	r.Status, r.Terminal, r.Worker, r.K, r.StartedAt = "running", "t2", "t2", 1, r.CreatedAt
	r.SendingAt = r.StartedAt
	must(c.T, botrun.Save(c.Context(), b, r))
	_, err := botitem.Update(c.Context(), b, r.Item, r.Bind)
	must(c.T, err)
	dir := c.TempDir()
	hc := filepath.Join(dir, "hc")
	c.Setenv("PATH", dir)
	c.Setenv("UUID", b.ID)
	c.Setenv("RUN", r.ID)
	c.Setenv("WORKER_STATE", "live")
	c.Setenv("PROGRAM", r.Agent.Agent)
	testutil.WriteFile(c.T, hc, `#!/bin/sh
if [ "$1" = "$FAIL" ]; then echo "failed $1" >&2; exit 1; fi
if [ "$1" = get ] && [ "$LEAVE" = yes ]; then
  if [ -f "$HOME/leaving" ]; then PROGRAM=/bin/zsh; fi
  : > "$HOME/leaving"
fi
t='{"address":"t2","name":"renamed","state":"'${WORKER_STATE}'","argv":["'${PROGRAM}'"],"status":{"state":"working","app":"claude-code"},"labels":{"herdr.bot.worker":"'${UUID}'","herdr.bot.item":"'${ITEM}'","herdr.bot.run":"'${RUN}'"}}'
case "$1" in
connect) echo '{"result":{"terminals":['"$t"']}}';;
get) echo "$t";;
*) echo "$*" >> "$HOME/actions"; echo '{}';;
esac
`)
	must(c.T, os.Chmod(hc, 0700))
	c.Setenv("ITEM", "2")
	c.run(3, "", "work", "stop", "t2")
	c.Setenv("ITEM", "1")
	c.run(3, "", "work", "stop", "t3")
	c.run(3, "", "work", "stop", "else/t2")
	c.Setenv("UUID", "other")
	c.run(3, "", "work", "stop", "t2")
	c.Setenv("UUID", b.ID)
	c.Setenv("RUN", "other")
	c.run(3, "", "work", "stop", "t2")
	c.Setenv("RUN", r.ID)
	c.Setenv("PROGRAM", "/bin/zsh")
	c.run(3, "", "work", "stop", "t2")
	c.Setenv("PROGRAM", r.Agent.Agent)
	if rows := decode[[]struct{ Terminal, Status string }](c.T, c.ok("work", "list", "-json")); len(rows) != 1 || rows[0].Terminal != "t2" || rows[0].Status != "working" {
		c.Fatal(rows)
	}
	line := c.ok("work", "list")
	for _, part := range []string{"t2", "working", "Build", "acme/api#4", "api.tasks/fix/src"} {
		if !strings.Contains(line, part) {
			c.Fatal(line)
		}
	}
	var out, stderr bytes.Buffer
	if code := run(c.Context(), []string{"item", "done", "1"}, nil, &out, &stderr); code != 0 || !strings.Contains(stderr.String(), "t2") || !c.first(b).Closed() {
		c.Fatal(code, out.String(), stderr.String())
	}
	c.Setenv("LEAVE", "yes")
	c.run(3, "", "work", "stop", "t2")
	c.Setenv("LEAVE", "")
	must(c.T, botrun.Save(c.Context(), b, r))
	c.Setenv("FAIL", "kill")
	c.run(1, "", "work", "stop", "t2")
	if v, err := botrun.Load(c.root, r.ID); err != nil || v.Reason != "stopped" || v.EndedAt.IsZero() {
		c.Fatal(v, err)
	}
	c.Setenv("FAIL", "rm")
	c.run(1, "", "work", "stop", "t2")
	if v, err := botrun.Load(c.root, r.ID); err != nil || v.Reason != "stopped" || v.EndedAt.IsZero() {
		c.Fatal(v, err)
	}
	c.Setenv("FAIL", "")
	must(c.T, botrun.Save(c.Context(), b, r))
	c.ok("work", "stop", "t2")
	stopped, err := botrun.Load(c.root, r.ID)
	if err != nil || stopped.Status != "skipped" || stopped.Reason != "stopped" || stopped.EndedAt.IsZero() {
		c.Fatal(stopped, err)
	}
	if calls := c.read(filepath.Join(os.Getenv("HOME"), "actions")); calls != "kill --json t2\nkill --json t2\nrm --json t2\n" {
		c.Fatal(calls)
	}
	workerReport(c, b, r)
}

func workerReport(c command, b bot.Bot, work botrun.Run) {
	c.Setenv("HERDR_BOT_WORKER", b.ID)
	c.Setenv("HERDR_BOT_WORK_ID", work.ID)
	c.Setenv("HC_TERMINAL_ID", "t3")
	send := []string{"send", "-bot", b.Slug, "-json", "-text", "fixed"}
	for _, flags := range []string{"-item 0", "-item -1", "-item 1 -via terminal", "-item 1 -via panel", "-item 1 -text-file x"} {
		c.problem(2, append(send, strings.Fields(flags)...)...)
	}
	c.problem(6, append(send, "-file", "x")...)
	c.problem(2, append(send, "-item", "1", "-agent", "claude")...)
	args := append(send, "-item", "1")
	c.asOwner()
	c.problem(6, args...) // Explicitly stopped.
	early := work
	early.SendingAt = time.Time{}
	must(c.T, botrun.Save(c.Context(), b, early))
	c.problem(6, args...)
	early.SendingAt, early.K = work.SendingAt, 2
	must(c.T, botrun.Save(c.Context(), b, early))
	c.problem(6, args...)
	must(c.T, botrun.Save(c.Context(), b, work))
	other := work
	other.ID = "r_other"
	must(c.T, botrun.Save(c.Context(), b, other))
	for key, value := range map[string]string{"HERDR_BOT_WORK_ID": other.ID, "RUN": other.ID, "HERDR_BOT_ID": b.ID, "HERDR_BOT_WORKER": "other",
		"WORKER_STATE": "finished", "ITEM": "2", "UUID": "other"} {
		old := os.Getenv(key)
		c.Setenv(key, value)
		if msg := c.problem(6, args...); !strings.Contains(msg, "worker") {
			c.Fatal(msg)
		}
		c.Setenv(key, old)
	}
	c.Setenv("HERDR_BOT_WORK_ID", "")
	c.problem(6, args...)
	c.Setenv("HERDR_BOT_WORK_ID", work.ID)
	c.problem(6, append(send, "-item", "2")...)
	c.problem(6, append(args, "-bot", "other")...)
	c.problem(3, append(args, "-bot", "gone")...)
	c.Chdir(c.TempDir())
	testutil.WriteFile(c.T, "FILE", "fixed")
	_, example, _ := strings.Cut(work.Message(), "\nherdr-bots ")
	line, _, _ := strings.Cut(example, "\n")
	id := strings.TrimSpace(c.ok(strings.Fields(line)...))
	if got := decode[map[string]string](c.T, c.ok(args...))["id"]; got != id {
		c.Fatal(id, got)
	}
	r, err := botrun.Load(c.root, id)
	must(c.T, err)
	if r.Source != "worker" || r.Worker != work.Worker || r.Via != "" || r.Item != 1 || r.RunsIn != "chat" || r.ResultsTo != "none" {
		c.Fatal(r)
	}
	testutil.WriteFile(c.T, "other/FILE", "second")
	withFiles := append(args, "-file", "FILE", "-file", "other/FILE")
	small := decode[map[string]string](c.T, c.ok(withFiles...))["id"]
	must(c.T, os.Remove(filepath.Join(c.root, "state/runs", small+".json")))
	if retry := decode[map[string]string](c.T, c.ok(withFiles...))["id"]; retry != small {
		c.Fatal("retry after publishing copies", retry, small)
	}
	before, err := os.ReadDir(filepath.Join(c.root, "state/runs"))
	must(c.T, err)
	must(c.T, os.Truncate("other/FILE", 50<<20+1))
	if msg := c.problem(2, withFiles...); !strings.Contains(msg, "50 MiB") {
		c.Fatal(msg)
	}
	after, err := os.ReadDir(filepath.Join(c.root, "state/runs"))
	must(c.T, err)
	if len(after) != len(before) {
		c.Fatal(after)
	}
	must(c.T, os.Truncate("other/FILE", 50<<20))
	withID := decode[map[string]string](c.T, c.ok(withFiles...))["id"]
	must(c.T, os.Remove("FILE"))
	must(c.T, os.Remove("other/FILE"))
	report, err := botrun.Load(c.root, withID)
	must(c.T, err)
	if withID == small {
		c.Fatal("different attachment contents have the same report ID")
	}
	if withID == id || report.WorkID != work.ID || report.Report == nil || len(report.Report.Files) != 2 {
		c.Fatal(report)
	}
	paths := report.Report.Files
	info, err := os.Stat(paths[1])
	if err != nil || info.Size() != 50<<20 || c.read(paths[0]) != "fixed" || !strings.HasSuffix(paths[0], withID+"/report/1/FILE") {
		c.Fatal(paths, err)
	}
	if files, err := botrun.Files(c.root, withID); err != nil || len(files) != 0 {
		c.Fatal(files, err)
	}
	c.Setenv("HERDR_BOT_WORKER", "")
	c.problem(6, "new", "-json")
	c.Setenv("HERDR_BOT_WORK_ID", "")
	c.ok("work", "stop", "-bot", b.Slug, "t2")
	if w, err := botrun.Load(c.root, work.ID); err != nil || w.Status != "running" {
		c.Fatal(w, err)
	}
}
