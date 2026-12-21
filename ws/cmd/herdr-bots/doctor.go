package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/daemon"
)

type finding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Bot      string `json:"bot"`
	Slug     string `json:"slug"`
	Message  string `json:"message"`
	Action   string `json:"action"`
	Fixable  bool   `json:"fixable"`
}

type repair struct {
	Code    string `json:"code"`
	Bot     string `json:"bot"`
	Slug    string `json:"slug"`
	Message string `json:"message"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

type report struct {
	Message      string        `json:"message"`
	Requirements []requirement `json:"requirements,omitempty"`
	Warnings     []string      `json:"warnings,omitempty"`
	Findings     []finding     `json:"findings"`
	Repairs      []repair      `json:"repairs,omitzero"`
	lines        []string
}

func (r *report) add(b bot.Bot, code, severity, msg, action string, fixable bool) {
	msg = strings.Join(strings.Fields(msg), " ")
	action = strings.Join(strings.Fields(action), " ")
	r.Findings = append(r.Findings, finding{code, severity, b.ID, b.Slug, msg, action, fixable})
	line := msg
	if b.Slug != "" {
		line = b.Slug + " · " + msg
	}
	if severity == "warning" {
		r.Warnings = append(r.Warnings, line)
		line = "Warning: " + line
	} else {
		line = strings.TrimSpace(b.Slug + " " + msg)
		if strings.HasPrefix(code, "agent_") {
			line = msg + " · " + b.Slug
		}
		line = "FAIL " + line
		r.Message = cmp.Or(r.Message, fmt.Sprintf("%.300s", line))
	}
	r.lines = append(r.lines, line+" — "+action)
}

func (c *cli) diagnose(selected bot.Bot, fix bool) error {
	bots := []bot.Bot{selected}
	if selected.ID == "" {
		var err error
		bots, err = bot.List(c.root)
		bots = slices.DeleteFunc(bots, func(b bot.Bot) bool { return b.Project != "" })
		c.warn(err)
	}
	r, err := c.checkDoctor(bots)
	if err != nil {
		return err
	}
	if fix {
		repairs := c.repairDoctor(bots, r.Findings)
		for i, b := range bots {
			current, err := bot.ByID(c.root, b.ID)
			if err != nil {
				return err
			}
			bots[i] = current
		}
		r, err = c.checkDoctor(bots)
		if err != nil {
			return err
		}
		r.Repairs = repairs
	}
	fixed, manual := 0, 0
	for _, a := range r.Repairs {
		if a.Outcome == "fixed" {
			fixed++
		}
		r.lines = append(r.lines, strings.Join(strings.Fields(a.Outcome+" "+a.Slug+" "+a.Message+" · "+a.Reason), " "))
	}
	for _, f := range r.Findings {
		if !f.Fixable {
			manual++
		}
	}
	summary := fmt.Sprintf("Fixed %d · Remaining %d · Manual steps %d", fixed, len(r.Findings), manual)
	if selected.ID != "" && fix {
		summary += " · Daemon shared by all bots"
	}
	if fix {
		r.Message = summary
	} else if len(r.Findings) > 0 {
		r.Message = cmp.Or(r.Message, summary)
	} else {
		r.Message = "All checks passed"
	}
	return c.output(r, nil, append(r.lines, summary)...)
}

func (c *cli) checkDoctor(bots []bot.Bot) (report, error) {
	r := report{Findings: []finding{}}
	runs, err := botrun.List(c.root)
	if err != nil {
		return r, err
	}
	s, _ := c.checkDaemon(&r, runs)
	var cards []botrun.Card
	if _, err := os.Stat(filepath.Join(c.root, "state/inbox.jsonl")); err == nil {
		ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
		cards, err = botrun.ReadInbox(ctx, c.root, c.warn)
		cancel()
		c.warn(err)
	}
	used := map[string][]bot.Bot{}
	checked := map[string]bool{}
	for _, b := range bots {
		var view publicBot
		if s.fresh() {
			view = s.bot(b.ID)
		}
		r.checkHome(c.ctx, b, view, runs, cards)
		reqs, err := c.botRequirements(b, checked, used)
		if err != nil {
			return r, err
		}
		r.Requirements = append(r.Requirements, reqs...)
		for _, req := range reqs {
			if req.OK {
				r.lines = append(r.lines, req.line())
				continue
			}
			code := "requirement"
			switch {
			case req.Name == "Git":
				code = "git"
			case req.Name == "GitHub CLI":
				code = "github_cli"
			case strings.HasPrefix(req.Name, "Project folder"):
				code = "project_folder"
			}
			r.add(b, code, "error", req.Name, req.Hint, false)
		}
		for _, run := range runs {
			if run.Bot == b.ID && run.Reason == "precheck_error" && time.Since(run.EndedAt) < 24*time.Hour {
				r.add(b, "precheck_error", "error", "precheck errors in 24h: "+run.AutomationName+" "+run.ID+" "+run.EndedAt.Format(time.RFC3339), "Check the precheck in Automations. Inspect the run with herdr-bots chats show -bot "+b.Slug+" -run "+run.ID+" -view summary", false)
			}
		}
	}
	if !slices.ContainsFunc(r.Findings, func(f finding) bool { return f.Code == "precheck_error" }) {
		r.lines = append(r.lines, "precheck errors in 24h: none")
	}
	for _, spec := range agent.Registry {
		if len(used[spec.Key]) == 0 {
			continue
		}
		p := spec.Probe(c.ctx)
		code, msg := "", ""
		switch {
		case !p.Installed:
			code, msg = "agent_missing", p.Key+" not installed"
		case p.Err != nil:
			code, msg = "agent_help", p.Err.Error()
		case len(p.Missing) > 0:
			code, msg = "agent_flags", p.Key+" missing flags: "+strings.Join(p.Missing, ", ")
		default:
			r.lines = append(r.lines, p.Key+" missing flags: none")
			continue
		}
		for _, b := range used[p.Key] {
			r.add(b, code, "error", msg, "Install or update "+spec.Name+", or change the agent in Memory or Automations. Select Run doctor to verify.", false)
		}
	}
	return r, nil
}

const defaults = "Open Settings → Overview → Session defaults."

func (r *report) checkHome(ctx context.Context, b bot.Bot, view publicBot, runs []botrun.Run, cards []botrun.Card) {
	var d agent.Diagnosis
	unsupported := b.Agent.Require(agent.Bot)
	switch {
	case !b.Trusted():
		r.add(b, "trust", "error", bot.ErrTrust.Error()+" · "+b.Home, "Open chat → Allow and start", false)
	case unsupported != nil:
		r.add(b, "unsupported", "error", unsupported.Error(), defaults+" Choose an agent with bot chat.", false)
	default:
		spec, _ := agent.Lookup(b.Agent.Agent)
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		d = spec.Chat.Probe(probe, agent.Launch{Dir: b.Home, Path: os.Getenv("PATH"), Profile: b.Agent})
		cancel()
		line := strings.Join(strings.Fields(strings.Join([]string{"trusted", spec.Key, d.Stage, d.Provider, d.Login, d.Message}, " ")), " ")
		if d.Code == "" {
			r.lines = append(r.lines, b.Slug+" "+line)
		} else {
			action := cmp.Or(d.Action, "Run doctor again.")
			switch d.Code {
			case "unknown_model", "unknown_effort":
				action = defaults + " " + action
			case "launch", "incompatible":
				action += " Check " + spec.Program + " --version"
			}
			r.add(b, d.Code, "error", line, action, false)
		}
		for _, msg := range view.Warnings {
			if !strings.HasPrefix(msg, "Codex does not trust hook ") && !strings.HasPrefix(msg, "Project-local config, hooks, and exec policies") {
				d.Warnings = append(d.Warnings, msg)
			}
		}
		for i, msg := range d.Warnings {
			if slices.Contains(d.Warnings[:i], msg) {
				continue
			}
			code, action := "warning", "Check bot settings and select Run doctor."
			switch {
			case strings.HasPrefix(msg, "Codex does not trust hook "):
				code, action = "hook_untrusted", "Show in Finder → review your Codex hooks."
			case strings.Contains(msg, "Codex questions"):
				code, action = "questions", "Update Codex CLI and select Run doctor."
			case strings.HasPrefix(msg, "Codex did not list model"):
				code, action = "unlisted_model", defaults+" Verify the model ID."
			}
			r.add(b, code, "warning", msg, action, false)
		}
	}
	main, busy, err := daemon.ChatState(b)
	if err != nil {
		r.add(b, "bot_state", "error", err.Error(), "Show in Finder → check access to the bot state.", false)
		return
	}
	busy = busy || running(runs, b.ID)
	if b.Trusted() {
		files, err := b.GeneratedHooks(false)
		if err != nil {
			r.add(b, "hooks", "error", err.Error(), "Show in Finder → check hook file access.", false)
		}
		if len(files) > 0 {
			action := "Fix removes only these generated files."
			if busy {
				action = waitTurn
			}
			r.add(b, "generated_hooks", "warning", "Obsolete hooks in "+strings.Join(files, ", "), action, !busy)
		}
	}
	reason := view.Error
	if reason == d.Message || !b.Trusted() && reason == "Confirm full access to this bot home." {
		reason = ""
	}
	startFailed := main.Run != "" && main.StartRun == main.Run && (main.Status == "error" || main.Status == "timeout")
	stale := staleCards(b.ID, main, runs, cards)
	for _, card := range cards {
		if card.Bot != b.ID || (card.Kind != "error" && card.Kind != "delivery_failed") {
			continue
		}
		if reason == card.Body && (view.ChatState != "error" && view.ChatState != "waiting_login" || !card.Read) {
			reason = ""
		}
		if card.Read {
			continue
		}
		if slices.Contains(stale, card.ID) {
			action := "Fix marks the old error as read. It stays in Inbox."
			if busy {
				action = waitTurn
			}
			r.add(b, "stale_inbox", "error", "A later chat turn succeeded · "+card.Body, action, !busy)
			continue
		}
		if startFailed && card.ID == main.Run {
			continue
		}
		action := "Open Inbox and review the error."
		for _, run := range runs {
			if run.Bot == b.ID && chatError(run, card, main.ID) {
				action = sendMessage
			}
		}
		r.add(b, "inbox_error", "error", card.Body, action, false)
	}
	if startFailed {
		r.add(b, "start_failed", "error", "Introduction failed · "+main.Reason+" · "+main.Run, sendMessage, false)
		if reason == main.Reason {
			reason = ""
		}
	}
	if reason != "" {
		r.add(b, "bot_error", "error", reason, cmp.Or(view.Action, "Open chat to review the error."), false)
	}
}

const sendMessage = "Open chat, check the failed turn and send a message. The turn will not retry automatically."
const waitTurn = "Wait for the active turn to finish, then run Fix."

func running(runs []botrun.Run, id string) bool {
	return slices.ContainsFunc(runs, func(run botrun.Run) bool { return (id == "" || run.Bot == id) && run.Status == "running" })
}

func chatError(run botrun.Run, card botrun.Card, main string) bool {
	return card.ID == run.ID && card.Run == run.ID && card.Kind == "error" &&
		(run.Status == "error" || run.Status == "timeout") && run.Automation == "" &&
		(run.StartJob() || run.Source == "owner" && run.Item == 0 && run.Action == "") &&
		(run.Conversation == "" || run.Conversation == main)
}

func staleCards(id string, main botjournal.Conversation, runs []botrun.Run, cards []botrun.Card) []string {
	var success time.Time
	failed := map[string]botrun.Run{}
	for _, run := range runs {
		if run.Bot != id {
			continue
		}
		if main.ID != "" && run.Conversation == main.ID && run.Status == "done" && run.EndedAt.After(success) {
			success = run.EndedAt
		}
		if run.Status == "error" || run.Status == "timeout" {
			failed[run.ID] = run
		}
	}
	var ids []string
	for _, card := range cards {
		if card.Bot != id || card.Read || !success.After(card.At) {
			continue
		}
		if run, ok := failed[card.Run]; ok && chatError(run, card, main.ID) && success.After(run.EndedAt) {
			ids = append(ids, card.ID)
		}
	}
	return ids
}
