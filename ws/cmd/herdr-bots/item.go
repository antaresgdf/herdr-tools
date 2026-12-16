package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
)

func itemFile(name string) (string, error) {
	if _, err := os.Stat(name); err != nil {
		return "", bot.ArgumentError(err.Error())
	}
	return filepath.Abs(name)
}

func (c *cli) item(args []string) error {
	if len(args) == 0 {
		return bot.ArgumentError("expected an item subcommand")
	}
	sub := args[0]
	c.cmd += " " + sub
	fs := c.flags()
	ch := botitem.Change{Event: botitem.Event{Kind: sub, By: "owner"}}
	var all, brief bool
	var file, selected string
	choice := func(name, help string, dst *string) {
		fs.Func(name, help, func(s string) error {
			if selected != "" {
				return fmt.Errorf("already specified -%s", selected)
			}
			if strings.TrimSpace(s) == "" {
				return fmt.Errorf("expected a non-empty %s", name)
			}
			selected, *dst = name, s
			return nil
		})
	}
	count := 1
	switch sub {
	case "add":
		count = 0
		fs.StringVar(&ch.Title, "title", "", "commitment")
		fs.StringVar(&ch.DoneMeans, "done-means", "", "completion criterion")
		fs.StringVar(&ch.Description, "description", "", "context")
	case "set":
		fs.StringVar(&ch.Status, "status", "", "planned, working, waiting or needs-you")
		choice("comment", "reason for the change", &ch.Text)
		choice("comment-file", "file containing the reason", &file)
		fs.StringVar(&ch.Waiting.Note, "note", "", "what the item is waiting for")
		fs.StringVar(&ch.Waiting.Wake, "wake", "", "linked one-shot automation ID")
		fs.StringVar(&ch.Ask.Question, "ask", "", "question for the owner")
		repeated(fs, "option", "answer choice (repeatable)", &ch.Ask.Options)
		fs.StringVar(&ch.Ask.Recommended, "recommended", "", "recommended choice")
	case "link":
		for _, k := range []string{"run", "pr", "url", "automation", "file"} {
			choice(k, k+" reference", &ch.Link.Ref)
		}
	case "comment", "answer", "done", "cancel":
		fs.StringVar(&ch.Via, "via", "terminal", "terminal or panel")
		switch sub {
		case "comment":
			fs.StringVar(&ch.Text, "text", "", "comment")
			repeated(fs, "file", "file path (repeatable)", &ch.Files)
		case "answer":
			fs.StringVar(&ch.AskedAt, "asked-at", "", "question timestamp")
			choice("option", "selected choice", &ch.Option)
			choice("text", "free-form answer", &ch.Text)
		case "cancel":
			fs.StringVar(&ch.Text, "reason", "", "why the item was dropped")
		}
	case "list":
		count = 0
		fs.BoolVar(&all, "all", false, "include finished items")
		fallthrough
	case "show":
		fs.BoolVar(&brief, "brief", false, "omit descriptions, completion details, links and events")
	default:
		return bot.ArgumentError("expected item add, set, link, comment, answer, done, cancel, list or show")
	}
	b, err := c.load(fs, args[1:], count)
	if err != nil {
		return err
	}
	compact := func(i *botitem.Item) {
		i.Links, i.Events = nil, nil
		if brief {
			i.Description, i.DoneMeans, i.CloseNote = "", "", ""
		}
	}
	if sub == "list" {
		items, err := botitem.List(c.root, b.ID, all)
		if items != nil && err != nil {
			c.warn(err)
			err = nil
		}
		var lines []string
		for j, i := range items {
			compact(&items[j])
			lines = append(lines, itemLine(i))
		}
		return c.output(items, err, lines...)
	}
	var n int
	if count == 1 {
		n, err = strconv.Atoi(fs.Arg(0))
		if err != nil || n < 1 {
			return bot.ArgumentError("expected a positive item number")
		}
	}
	if sub == "show" {
		i, err := botitem.Show(c.root, b.ID, n)
		if err != nil {
			return err
		}
		if brief {
			compact(&i)
			return c.output(i, nil, itemLine(i))
		}
		return c.showItem(i)
	}
	if fs.Lookup("via") != nil && ch.Via != "terminal" && ch.Via != "panel" {
		return bot.ArgumentError("use -via terminal or panel")
	}
	if sub == "link" {
		ch.Link.Kind = selected
		if selected == "file" {
			if ch.Link.Ref, err = itemFile(ch.Link.Ref); err != nil {
				return err
			}
		}
	}
	for j, path := range ch.Files {
		if ch.Files[j], err = itemFile(path); err != nil {
			return err
		}
		if strings.ContainsAny(ch.Files[j], "\r\n") {
			return bot.ArgumentError("attachment paths must fit on one line")
		}
	}
	if a, ok := b.Guard.(botrun.Address); ok {
		ch.By = "bot"
		if sub == "add" {
			ch.Chat = botitem.Chat{Conversation: a.Conversation}
		}
	}
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		ch.Text = string(data)
	}
	var accepted string
	var active []string
	i, err := botitem.Update(c.ctx, b, n, func(i *botitem.Item) error {
		if ch.By == "owner" && ch.Via != "" {
			if err := botrun.OwnerAction(c.root, b, i, ch, nil); err != nil {
				return err
			}
			accepted = i.Events[len(i.Events)-1].Run
		} else if err := i.Apply(ch); err != nil {
			return err
		}
		switch sub {
		case "set":
			if i.Status == "waiting" {
				r, err := automation.Show(b, i.Waiting.Wake)
				if err != nil {
					return err
				}
				if !r.Wakes(i.N) {
					return bot.ArgumentError("-wake needs an active one-shot automation for this item")
				}
			}
		case "done", "cancel":
			if accepted != "" {
				active, err = automation.CancelOnce(b, n)
				return err
			}
		}
		return nil
	})
	if err != nil && accepted == "" {
		return err
	}
	if sub == "done" || sub == "cancel" {
		if ch.By == "bot" {
			active, err = automation.CancelClosed(c.ctx, b, n)
		}
		if len(active) > 0 && err == nil {
			c.warn(fmt.Errorf("canceled pending automation: %s", strings.Join(active, ", ")))
		}
		c.warnWorkers(b, i)
	}
	c.warn(err)
	if accepted != "" {
		c.wake()
		return c.output(map[string]string{"id": accepted}, nil, accepted)
	}
	return c.output(i, nil, itemLine(i))
}

func itemLine(i botitem.Item) string {
	return fmt.Sprintf("#%d\t%s\t%s", i.N, i.Status, i.Title)
}

func (c *cli) showItem(i botitem.Item) error {
	lines := []string{itemLine(i), "Done when: " + i.DoneMeans, i.Description}
	if i.Status == "needs_you" {
		lines = append(lines, i.Ask.Question, strings.Join(i.Ask.Options, " | "), "Recommended: "+i.Ask.Recommended, i.Ask.AskedAt.Format(time.RFC3339Nano))
	}
	if i.Status == "waiting" {
		lines = append(lines, i.Waiting.Note+" ("+i.Waiting.Wake+")")
	}
	for _, e := range i.Events {
		lines = append(lines, strings.TrimSpace(fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s", e.At.Format(time.RFC3339), e.By, e.Kind, e.Text, strings.Join(e.Files, "\t"), e.Run)))
	}
	return c.output(i, nil, lines...)
}
