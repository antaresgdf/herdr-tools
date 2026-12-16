package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/pathx"
	"herdr-tools/ws/internal/task"
)

func (c *cli) work(args []string) error {
	if len(args) == 0 || !slices.Contains([]string{"start", "list", "stop"}, args[0]) {
		return bot.ArgumentError("expected work start, list or stop")
	}
	c.cmd += " " + args[0]
	if args[0] == "start" {
		return c.startWorker(args[1:])
	}
	fs := c.flags()
	count, all := 1, false
	if args[0] == "list" {
		count = 0
		fs.BoolVar(&all, "all", false, "include completed workers")
	}
	b, err := c.load(fs, args[1:], count)
	if err != nil {
		return err
	}
	if args[0] == "stop" {
		address := fs.Arg(0)
		t, err := c.workerTerminal(address)
		if err != nil {
			return err
		}
		r, err := botrun.Load(c.root, t.Labels["herdr.bot.run"])
		if err != nil {
			return err
		}
		valid := func() bool { return r.Bot == b.ID && r.OwnsWorker(t) && (t.State != "live" || r.MatchesAgent(t)) }
		if t.State == "live" && valid() {
			if r.EndedAt.IsZero() {
				if err := r.CancelWork(c.ctx, b); err != nil {
					return err
				}
			}
			t, err = c.workerTerminal(address)
			if err != nil {
				return err
			}
		}
		if !valid() {
			return fmt.Errorf("worker %q: %w", address, os.ErrNotExist)
		}
		remove := func(bot.Bot) error { return bot.RemoveTerminal(c.ctx, hcx.Client{}, t) }
		return c.output(map[string]bool{"ok": true}, b.Locked(remove), "Stopped "+address)
	}
	rows, err := c.workers(b, all)
	var lines []string
	for _, w := range rows {
		status, age := "unknown", ""
		if w.Status != nil {
			status = *w.Status
		}
		if !w.StartedAt.IsZero() {
			age = time.Since(w.StartedAt).Round(time.Second).String()
		}
		lines = append(lines, fmt.Sprintf("%s\t#%d\t%s\t%s\t%s\t%s\t%s\tItem PRs: %s",
			w.Terminal, w.Item, w.Name, status, w.CWD, w.Task, age, strings.Join(w.PRs, ", ")))
	}
	return c.output(rows, err, lines...)
}

func (c *cli) workerTerminal(address string) (hcx.Terminal, error) {
	if address == "" || strings.Contains(address, "/") {
		return hcx.Terminal{}, fmt.Errorf("local worker %q: %w", address, os.ErrNotExist)
	}
	t, err := (hcx.Client{}).Get(c.ctx, address)
	if err == nil && t.Address != address {
		err = fmt.Errorf("worker %q: %w", address, os.ErrNotExist)
	}
	return t, err
}

func (c *cli) report(b bot.Bot, n int, text string, files []string) error {
	if hasAttempt() || os.Getenv("HERDR_BOT_WORKER") != b.ID {
		return botrun.ErrWorker
	}
	workID := os.Getenv("HERDR_BOT_WORK_ID")
	work, err := botrun.Load(c.root, workID)
	if err != nil || work.ID != workID || work.Bot != b.ID || work.Item != n {
		return botrun.ErrWorker
	}
	t, err := c.workerTerminal(work.Worker)
	if err != nil {
		return fmt.Errorf("%w: %v", botrun.ErrWorker, err)
	}
	if t.Labels["herdr.bot.run"] != workID {
		return botrun.ErrWorker
	}
	id, err := botrun.SubmitReport(c.ctx, b, t, n, text, files)
	if err == nil {
		c.wake()
	}
	return c.output(map[string]string{"id": id}, err, id)
}

func (c *cli) workers(b bot.Bot, all bool) ([]botrun.Worker, error) {
	runs, err := botrun.List(c.root)
	if err != nil {
		return nil, err
	}
	items, err := botitem.List(c.root, b.ID, true)
	if err != nil {
		return nil, err
	}
	terms, err := (hcx.Client{}).List(c.ctx)
	byAddress := map[string]hcx.Terminal{}
	for _, t := range terms {
		byAddress[t.Address] = t
	}
	return botrun.Workers(b.ID, runs, byAddress, items, all), err
}

func (c *cli) warnWorkers(b bot.Bot, i botitem.Item) {
	if !slices.ContainsFunc(i.Links, func(l botitem.Link) bool { return l.Kind == "worker" }) {
		return
	}
	rows, err := c.workers(b, false)
	c.warn(err)
	for _, w := range rows {
		if w.Item == i.N {
			c.warn(fmt.Errorf("worker %s is still live", w.Terminal))
		}
	}
}

func (c *cli) startWorker(args []string) error {
	fs := c.flags()
	n := fs.Int("item", 0, "item number")
	dir := fs.String("cwd", "", "working directory")
	file := fs.String("spec-file", "", "file containing the assignment")
	name := fs.String("name", "", "assignment label")
	var app, model, effort *string
	fs.Func("agent", "worker key from ws agent ls -json", func(s string) error { app = &s; return nil })
	fs.Func("model", "model (empty to reset)", func(s string) error { model = &s; return nil })
	fs.Func("effort", "effort (empty to reset)", func(s string) error { effort = &s; return nil })
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	if b.Guard == nil {
		return errTerminal
	}
	if *n < 1 || *dir == "" || *file == "" {
		return bot.ArgumentError("work start needs -item N -cwd DIR -spec-file FILE")
	}
	i, err := botitem.Show(c.root, b.ID, *n)
	if err != nil {
		return err
	}
	if i.Closed() {
		return bot.ArgumentError("reopen the item before starting a worker")
	}
	cwd, err := pathx.Canonical(*dir)
	if err != nil {
		return err
	}
	homes, err := pathx.Canonical(filepath.Dir(b.Home))
	if err != nil {
		return err
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() || pathx.Within(cwd, homes) {
		return bot.ArgumentError("-cwd must be a directory outside bot homes")
	}
	project, work, err := task.Resolve(cwd)
	if err != nil && !errors.Is(err, task.ErrOutside) {
		return err
	}
	var p agent.Profile
	if project != nil && project.Config.Agents != nil && project.Config.Agents.Task != nil {
		p = *project.Config.Agents.Task
	}
	p = bot.Profile(p, app, model, effort)
	if err := p.Require(agent.Worker); err != nil {
		return bot.ArgumentError(err.Error())
	}
	spec, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(spec)) == "" {
		return bot.ArgumentError("provide a non-empty assignment")
	}
	text := fmt.Sprintf("%s\nDo not delegate. Commit, publish or open a PR only when explicitly requested by the owner.\n"+
		"Submit one final report covering changes, checks and remaining work. Replace FILE with your report path, append -file PATH for each attachment and wait for the report ID.\n"+
		"herdr-bots send -bot %s -item %d -text-file FILE", spec, b.Slug, i.N)
	r := botrun.Request{Bot: b.ID, UUID: bot.UUID(), Now: time.Now(), Job: "work", Profile: p, Item: i.N, Text: text}.Queue().Run
	r.CWD, r.Name = cwd, *name
	if work != nil {
		r.Task = work.Dir
	}
	return c.enqueue(b, r)
}
