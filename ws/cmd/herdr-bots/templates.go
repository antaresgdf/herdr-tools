package main

import (
	"os"
	"strings"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
)

type requirement struct {
	Bot  string `json:"bot,omitempty"`
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Hint string `json:"hint"`
}

func (r requirement) line() string {
	name := strings.TrimSpace(r.Bot + " " + r.Name)
	if r.OK {
		return name + " OK"
	}
	return name + " — " + r.Hint
}

func (c *cli) requirements(t bot.Template, b bot.Bot, checked map[string]bool) []requirement {
	var out []requirement
	for _, r := range t.Requirements {
		if _, ok := checked[r.Check]; !ok {
			checked[r.Check] = agent.ProbeCommand(c.ctx, strings.Fields(r.Check)).Run() == nil
		}
		out = append(out, requirement{b.Slug, r.Name, checked[r.Check], r.Hint})
	}
	return out
}

func (c *cli) templates(args []string) error {
	if err := c.parse(c.flags(), args, 0); err != nil {
		return err
	}
	var entries []map[string]any
	var lines []string
	checked := map[string]bool{}
	for _, id := range bot.TemplateIDs() {
		t, err := bot.ReadTemplate(id)
		if err != nil {
			return err
		}
		reqs := c.requirements(t, bot.Bot{}, checked)
		entries = append(entries, map[string]any{"id": id, "name": t.Name, "description": t.Description, "requirements": reqs})
		lines = append(lines, id+"\t"+t.Name+"\t"+t.Description)
		for _, r := range reqs {
			line := r.line()
			if !r.OK {
				line = "FAIL " + line
			}
			lines = append(lines, "  "+line)
		}
	}
	return c.output(entries, nil, lines...)
}

func (c *cli) botRequirements(b bot.Bot, checked map[string]bool, used map[string][]bot.Bot) ([]requirement, error) {
	agents := map[string]bool{}
	if b.Tidy.On {
		agents[b.Agent.Agent] = true
		agents[b.Tidy.Review.Agent] = true
	}
	rules, err := automation.List(b)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if r.Agent != nil {
			agents[r.Agent.Agent] = true
		}
	}
	for key := range agents {
		used[key] = append(used[key], b)
	}
	if b.Template == "" {
		return nil, nil
	}
	t, err := bot.ReadTemplate(b.Template)
	if err != nil {
		return nil, err
	}
	out := c.requirements(t, b, checked)
	if t.ID == "agent-watch" {
		for _, r := range rules {
			if r.ID == t.Rule {
				project := watchProject(b, r)
				info, err := os.Stat(project)
				name := strings.TrimSpace("Project folder " + project)
				out = append(out, requirement{b.Slug, name, err == nil && info.IsDir(), "Set an accessible project folder in Home Chat."})
			}
		}
	}
	return out, nil
}

func watchProject(b bot.Bot, r automation.Rule) string {
	for _, f := range r.Trigger.On {
		if f.Event == "herdr.agent_done" && f.Project != "" && f.Project != b.UnsetProject() {
			return f.Project
		}
	}
	return ""
}
