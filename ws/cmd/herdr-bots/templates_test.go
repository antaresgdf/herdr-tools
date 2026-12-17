package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/testutil"
)

func TestBotInstructionCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HERDR_BOT_ID", "missing")
	b, err := bot.New(t.Context(), install.BotsDir(os.Getenv("HOME")), "demo", "Demo", "", agent.Profile{Agent: "codex"}, bot.TrustHome)
	must(t, err)
	must(t, b.PrepareChat())
	files, err := filepath.Glob(filepath.Join(b.Home, "skills/herdr-*/SKILL.md"))
	must(t, err)
	if len(files) != 4 {
		t.Fatal(files)
	}
	for _, path := range append(files, filepath.Join(b.Home, "AGENTS.md")) {
		data, err := os.ReadFile(path)
		must(t, err)
		for _, example := range strings.Split(string(data), "herdr-bots ")[1:] {
			line, _, ok := strings.Cut(example, "`")
			if !ok || strings.Contains(line, "\n") {
				t.Fatalf("%s: expected inline command", path)
			}
			args := strings.Fields(line)
			for i, arg := range args {
				if arg == "N" {
					args[i] = "1"
				}
			}
			// Bot lookup follows flag parsing and positional argument checks.
			var stderr bytes.Buffer
			if code := run(t.Context(), args, nil, io.Discard, &stderr); code != 3 || !strings.Contains(stderr.String(), "missing") {
				t.Errorf("%s: %s: exit %d, %s", path, line, code, stderr.String())
			}
		}
	}
}

func probeScript(c command, mode string) string { return fakeAgent(c, "codex", mode) }

// fakeAgent starts Python once itself and names the interpreter that ran: the
// first start can take seconds (/usr/bin/python3 of macOS looks for Xcode's),
// and the CLI gives an agent five to answer.
func fakeAgent(c command, name, mode string) string {
	out, err := exec.CommandContext(c.Context(), "python3", "-ISc", "import json, pathlib, sys; print(sys.executable)").Output()
	must(c.T, err)
	py := strings.TrimSpace(string(out))
	path, err := filepath.Abs("../../internal/agent/testdata/" + name + ".py")
	must(c.T, err)
	return "CASE=" + mode + " exec '" + py + "' -IS " + path + " \"$@\""
}

func signIn(c command) {
	bin := c.TempDir()
	c.Setenv("HOME", bin)
	c.Setenv("HERDR_BOT_ID", "absent")
	c.Setenv("PATH", bin+":/usr/bin:/bin")
	c.Setenv("SHELL", filepath.Join(bin, "shell"))
	stub := func(name, script string) {
		must(c.T, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0700))
	}
	stub("shell", `shift
exec /bin/sh -c "$@"`)
	check := func(key, want string) {
		c.Helper()
		c.equal(c.ok("doctor", "-agent", key, "-json"), want)
	}
	check("claude", `{"agent":"claude","status":"not_installed"}`)
	stub("claude", fakeAgent(c, "claude", "login"))
	check("claude", `{"agent":"claude","status":"signed_out","action":"Run claude auth login."}`)
	stub("claude", fakeAgent(c, "claude", "probe"))
	check("claude", `{"agent":"claude","status":"signed_in"}`)
	stub("codex", probeScript(c, "login"))
	check("codex", `{"agent":"codex","status":"signed_out","action":"Run codex login."}`)
	stub("codex", probeScript(c, "probe"))
	check("codex", `{"agent":"codex","status":"not_required"}`)
	stub("codex", probeScript(c, "key"))
	check("codex", `{"agent":"codex","status":"signed_out","action":"Set LAB_KEY for the bot."}`)
	stub("codex", "echo PRIVATE >&2; exit 1")
	if got := decode[agent.LoginStatus](c.T, c.ok("doctor", "-agent", "codex", "-json")); got.Status != "error" || got.Error == "" || strings.Contains(got.Error, "PRIVATE") {
		c.Fatal(got)
	}
	stub("claude", "echo PRIVATE; exit 9")
	check("claude", `{"agent":"claude","status":"error","error":"Claude Code exited before replying."}`)
	c.problem(2, "doctor", "-json", "-agent", "unknown")
	c.problem(2, "doctor", "-json", "-agent", "")
	c.problem(2, "doctor", "-json", "-agent", "codex", "-bot", "absent")
}

func templateCLI(c command) {
	home := filepath.Join(c.TempDir(), "owner's home")
	c.Setenv("HOME", home)
	c.root = install.BotsDir(home)
	bin := c.TempDir()
	c.Setenv("PATH", bin+":/usr/bin:/bin")
	c.Setenv("SIGNED_IN", "")
	c.Setenv("SHELL", filepath.Join(bin, "shell"))
	stub := func(name, script string) {
		must(c.T, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0700))
	}
	stub("shell", "shift\nexec /bin/sh -c \"$@\"")
	stub("hc", `echo '{"result":{"terminals":[]}}'`)
	for _, app := range []string{"codex", "claude", "gh"} {
		stub(app, `case "${0##*/} $*" in
  "codex "*app-server*) exit 1 ;;
  "codex --help"|"codex exec --help") echo 'resume --model --config --no-daemon --dangerously-bypass-approvals-and-sandbox --disable --ephemeral --sandbox --skip-git-repo-check --color --output-last-message --output-schema'; exit 0 ;;
  "claude --help") echo '--print --model --effort --tools --no-session-persistence --output-format --system-prompt --permission-mode --json-schema'; exit 0 ;;
  "gh pr list "*)
    test "$#" = 12 && test "$3 $4 $5 $6 $7 $8" = "--repo acme/api --state open --search user-review-requested:@me" &&
    test "$9 ${10} ${11}" = "--json number,url,headRefOid --jq" && test "${12}" = '.[] | [.number,.url,.headRefOid] | @tsv' || exit 98
    case "$PRS" in
      open) printf '42\thttps://github.com/acme/api/pull/42\tabc\n' ;;
      error) echo 'request failed' >&2; exit 9 ;;
    esac
    exit 0 ;;
esac
echo PRIVATE
echo PRIVATE >&2
echo "${0##*/} $*" >> "$HOME/checks"
case "${0##*/} $*" in
  "gh auth status") test "$SIGNED_IN" = yes; exit $? ;;
  *) exit 99 ;;
esac`)
	}
	must(c.T, os.MkdirAll(home, 0700))
	c.equal(c.ok("templates", "-json"), c.fixture("templates"))
	checks := filepath.Join(home, "checks")
	if got := c.read(checks); got != "gh auth status\n" {
		c.Fatal(got)
	}
	out := c.ok("templates")
	if !strings.Contains(out, "agent-watch") || !strings.Contains(out, "pr-review") || !strings.Contains(out, "standup") ||
		!strings.Contains(out, "FAIL") || !strings.Contains(out, "gh auth login") || strings.Contains(out, "PRIVATE") {
		c.Fatal(out)
	}
	c.problem(2, "templates", "-json", "extra")
	c.problem(2, "new", "-trust", "-json", "-name", "X", "-agent", "codex", "-template", "missing", "test")
	for _, id := range []string{"agent-watch", "pr-review", "standup"} {
		c.Run(id, func(t *testing.T) {
			c := command{t, c.bin, c.root}
			must(t, os.WriteFile(checks, nil, 0600))
			introduce(c, id)
			if got := c.read(checks); strings.Contains(got, "claude") || strings.Contains(got, "codex") {
				t.Fatal(got)
			}
		})
	}
	if got := c.ok("doctor"); !strings.Contains(got, "agent-watch Git OK") || !strings.Contains(got, "pr-review GitHub CLI") {
		c.Fatal(got)
	}
	c.ok("automations", "rm", "-bot", "agent-watch", "a_agentwatch")
	if got := c.ok("doctor", "-bot", "agent-watch"); !strings.Contains(got, "Git OK") || strings.Contains(got, "Project folder") {
		c.Fatal(got)
	}
	c.ok("new", "-trust", "-template", "pr-review", "-agent", "claude", "-name", "Test", "other")
	data := c.ok("doctor", "-bot", "other", "-json")
	if strings.Contains(data, `"agent"`) || strings.Contains(data, "codex") || strings.Contains(data, "PRIVATE") {
		c.Fatal(data)
	}
	if soul := c.read(filepath.Join(c.root, "bots/other/SOUL.md")); !strings.Contains(soul, "owner.\n\n## How I work") {
		c.Fatal(soul)
	}
}

func introduce(c command, id string) {
	const purpose = "Обзор {{.Name}}"
	got := c.ok("new", "-trust", "-json", "-template", id, "-purpose", purpose, "-agent", "codex", "-name", "My bot", "-review-agent", "claude", id)
	b, err := bot.Load(c.root, id)
	must(c.T, err)
	if b.Setup != "pending" || b.Tidy.Review.Agent != "claude" || decode[map[string]any](c.T, got)["template"] != id {
		c.Fatal(got)
	}
	c.Setenv("HERDR_BOT_ID", b.ID)
	skill := "skills/" + id + "/SKILL.md"
	soul := c.read(filepath.Join(b.Home, "SOUL.md"))
	if !strings.Contains(soul, "# My bot") || !strings.Contains(soul, purpose) || !strings.Contains(soul, "## Never") ||
		!strings.Contains(soul, id) || !strings.Contains(c.read(filepath.Join(b.Home, skill)), "name: "+id) {
		c.Fatal(soul)
	}
	log := decode[[]record](c.T, c.ok("history", "-json"))
	if len(log) != 1 || !slices.Contains(log[0].Paths, skill) || !slices.Contains(log[0].Paths, "SOUL.md") {
		c.Fatal(log)
	}
	rules := decode[[]automation.Rule](c.T, c.ok("automations", "list", "-json"))
	if len(rules) != 1 || rules[0].Enabled || rules[0].RunsIn != "new" || rules[0].ResultsTo != "herdr" || rules[0].Agent != nil {
		c.Fatal(rules)
	}
	a := rules[0]
	doctor := func(ok bool) {
		c.Helper()
		data := c.ok("doctor", "-json")
		d := decode[struct{ Requirements []requirement }](c.T, data)
		want := 1
		if id == "agent-watch" {
			want++
		}
		if len(d.Requirements) != want {
			c.Fatal(data)
		}
		last := d.Requirements[len(d.Requirements)-1]
		if strings.Contains(data, `"agent"`) || last.OK != ok || last.Hint == "" ||
			strings.Contains(data+c.ok("doctor"), "PRIVATE") || strings.Contains(data, "claude") {
			c.Fatal(data)
		}
	}
	doctor(false)
	b, err = b.ConfirmTrust()
	must(c.T, err)
	c.active(b)
	if id == "agent-watch" {
		if len(a.Trigger.On) != 1 || a.Trigger.On[0].Project != b.UnsetProject() || a.Trigger.On[0].Event != "herdr.agent_done" {
			c.Fatal(a)
		}
		c.problem(2, "automations", "run", "-json", a.ID)
	} else {
		if a.Trigger.Schedule != map[string]string{"pr-review": "hourly", "standup": "weekdays@09:00"}[id] {
			c.Fatal(a)
		}
		scheduledTrial(c, b, a, "unset", 1, "precheck_error")
	}
	testutil.WriteFile(c.T, filepath.Join(b.Home, "MEMORY.md"), strings.Repeat("я", 8000))
	for _, path := range []string{skill, "SOUL.md"} {
		testutil.WriteFile(c.T, filepath.Join(b.Home, path), "owner's edits")
	}
	err = b.PrepareChat()
	must(c.T, err)
	for _, path := range []string{skill, "SOUL.md"} {
		if c.read(filepath.Join(b.Home, path)) != "owner's edits" {
			c.Fatal(path)
		}
	}
	start := func(kind string) string {
		current, err := bot.Load(c.root, b.Slug)
		must(c.T, err)
		out, err := botjournal.Context(current, "codex", kind, time.Now())
		must(c.T, err)
		if !utf8.ValidString(out) || len(out) > 10000 || utf8.RuneCountInString(out) > 9000 || !strings.Contains(out, "я") {
			c.Fatal(kind, len(out))
		}
		return out
	}
	if run := start("run"); strings.Contains(run, "herdr-bots doctor") || strings.Contains(run, "set -setup") {
		c.Fatal("introduced in the trial terminal")
	}
	chat := start("chat")
	if !strings.Contains(chat, "trial in a separate conversation") {
		c.Error("missing separate trial conversation")
	}
	if strings.Contains(chat, "first completed exchange") || strings.Contains(chat, "Greet your owner") ||
		!strings.Contains(chat, "Address the owner's request first") || !strings.Contains(chat, "only with explicit owner consent to finish setup") {
		c.Errorf("unexpected owner instructions: %.1200s", chat)
	}
	welcome := start("start")
	if !strings.Contains(welcome, "greet your owner") || !strings.Contains(welcome, "ask ") {
		c.Errorf("missing template greeting or question: %.400s", welcome)
	}
	for _, text := range []string{"herdr-bots doctor", "herdr-bots automations run " + a.ID, "chats show -json -run R",
		"NO_REPLY", "precheck, exit 0", "Only after a successful trial and explicit owner consent to enable the rule", "automations edit -enabled=true " + a.ID, "set -setup done"} {
		if !strings.Contains(chat, text) {
			c.Fatalf("missing %q in %.1200s", text, chat)
		}
	}
	project := filepath.Join(c.TempDir(), "user's \"new project\"")
	must(c.T, os.Mkdir(project, 0700))
	c.Setenv("project", project)
	c.Setenv("repo", "acme/api")
	c.Setenv("SIGNED_IN", "yes")
	if id == "standup" {
		c.Setenv("PATH", filepath.Dir(c.bin)+":"+os.Getenv("PATH"))
	}
	_, rest, _ := strings.Cut(chat, "`herdr-bots automations edit ")
	filter, _, _ := strings.Cut(rest, "`")
	edit := func() {
		c.Helper()
		cmd := exec.CommandContext(c.Context(), "/bin/sh", "-c", `exec "$0" automations edit `+filter, c.bin)
		if out, err := cmd.CombinedOutput(); err != nil {
			c.Fatal(filter, string(out), err)
		}
		a = decode[automation.Rule](c.T, c.ok("automations", "show", "-json", a.ID))
		if a.Enabled {
			c.Fatal("enabled during edit")
		}
	}
	edit()
	doctor(true)
	if id == "agent-watch" {
		r := trial(c, b, a)
		if !a.Trigger.Match("herdr.agent_done", "codex", project+".tasks/task") || r.Event != (botrun.Event{}) ||
			!strings.Contains(r.Message(), a.Prompt+"\nTrial only. No event occurred. Check this project:"+botrun.Foreign(project)) {
			c.Fatal(a, r.Message())
		}
		r.Status, r.EndedAt, r.Result.Text = "done", time.Now(), project+": clean diff, make lint passed"
		must(c.T, botrun.Save(c.Context(), b, r))
		if !strings.Contains(c.ok("chats", "show", "-json", "-run", r.ID), "clean diff") {
			c.Fatal("missing trial report")
		}
	} else if id == "standup" {
		standupTrials(c, b, a, project)
	} else {
		scheduledTrial(c, b, a, "error", 9, "precheck_error")
		scheduledTrial(c, b, a, "open", 0, "", "42\thttps://github.com/acme/api/pull/42\tabc")
		scheduledTrial(c, b, a, "empty", 0, "precheck")
	}
	if r := decode[automation.Rule](c.T, c.ok("automations", "edit", "-enabled=true", "-json", a.ID)); !r.Enabled {
		c.Fatal(r)
	}
	edit()
	c.ok("set", "-setup", "done")
	if strings.Contains(start("chat"), "herdr-bots doctor") {
		c.Fatal("repeated introduction")
	}
}

func trial(c command, b bot.Bot, a automation.Rule) botrun.Run {
	c.Helper()
	id := strings.TrimSpace(c.ok("automations", "run", a.ID))
	r, err := botrun.Load(c.root, id)
	must(c.T, err)
	if r.Bot != b.ID || r.Source != "job" || r.RunsIn != "new" || r.Automation != a.ID || r.AutomationName != a.Name || r.Status != "queued" {
		c.Fatal(r)
	}
	return r
}

func standupTrials(c command, b bot.Bot, a automation.Rule, project string) {
	testutil.Isolate(c.T)
	testutil.WriteFile(c.T, filepath.Join(project, ".ws.json"), `{"repos":{"api":{}}}`)
	scheduledTrial(c, b, a, "empty", 0, "precheck")

	tasks := project + ".tasks"
	broken := filepath.Join(tasks, "broken")
	must(c.T, os.MkdirAll(broken, 0700))
	scheduledTrial(c, b, a, "broken", 1, "precheck_error", "ws: skipped:", "[]")

	dir := filepath.Join(tasks, "fix")
	testutil.WriteFile(c.T, filepath.Join(dir, ".ws-task.json"),
		`{"version":2,"task":"fix","project_root":`+encode(c.T, project)+`,"repos":{"api":{"base":"main"}}}`)
	scheduledTrial(c, b, a, "partial", 1, "precheck_error", "ws: skipped:", `"task": "fix"`)
	must(c.T, os.Remove(broken))
	scheduledTrial(c, b, a, "incomplete", 0, "", `"task": "fix"`, `"errors": 1`)
	testutil.Git(c.T, dir, "init", "--quiet", "api")
	scheduledTrial(c, b, a, "task", 0, "", `"task": "fix"`, `"errors": 0`)
}

func scheduledTrial(c command, b bot.Bot, a automation.Rule, scenario string, code int, reason string, want ...string) {
	c.Helper()
	c.Setenv("PRS", scenario)
	r := trial(c, b, a)
	g := botrun.Gate{Trusted: true, Segment: "s", Rule: &a, Now: time.Now(), Ready: true, Profile: b.Agent}
	if !slices.Contains(r.Admit(g).Actions, botrun.CheckCommand) {
		c.Fatal(r)
	}
	cmd := exec.CommandContext(c.Context(), "/bin/sh", "-c", r.Precheck.Command)
	cmd.Dir = b.Home
	out, _ := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != code {
		c.Fatal(scenario, cmd.ProcessState, string(out))
	}
	for _, text := range want {
		if !strings.Contains(string(out), text) {
			c.Fatal(scenario, text, string(out))
		}
	}
	r.Precheck.Code, r.Precheck.Output = &code, string(out)
	d := r.Admit(g)
	if reason == "" {
		if !slices.Contains(d.Actions, botrun.OpenProcess) || !strings.Contains(r.Message(), string(out)) {
			c.Fatal(d, r.Message())
		}
	} else {
		must(c.T, botrun.Save(c.Context(), b, d.Run))
		detail := decode[botjournal.Detail](c.T, c.ok("chats", "show", "-json", "-run", r.ID))
		if detail.Run.Status != "skipped" || detail.Run.Reason != reason || (code == 0) != (detail.Run.Precheck.Output == "") {
			c.Fatal(detail.Run)
		}
	}
	if got := decode[automation.Rule](c.T, c.ok("automations", "show", "-json", a.ID)); got.Enabled {
		c.Fatal("enabled before approval in Home Chat", got)
	}
}
