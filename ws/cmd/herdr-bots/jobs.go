package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
	"herdr-tools/ws/internal/daemon"
	"herdr-tools/ws/internal/schedule"
)

func (c *cli) output(value any, err error, lines ...string) error {
	if err != nil {
		return err
	}
	if c.asJSON {
		return json.NewEncoder(c.stdout).Encode(value)
	}
	_, err = fmt.Fprintln(c.stdout, cmp.Or(strings.Join(lines, "\n"), "No results"))
	return err
}

func repeated(fs *flag.FlagSet, name, help string, dst *[]string) {
	fs.Func(name, help, func(s string) error {
		if s == "" {
			return fmt.Errorf("expected a non-empty %s", name)
		}
		*dst = append(*dst, s)
		return nil
	})
}

func (c *cli) reply(args []string) error {
	fs := c.flags()
	var files []string
	repeated(fs, "file", "file to attach (repeatable)", &files)
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return bot.ArgumentError("reply needs -file PATH")
	}
	if b.ID == "" || os.Getenv("HERDR_BOT_WORKER") != "" {
		return errTerminal
	}
	err = botjournal.Reply(c.ctx, b, os.Getenv, files)
	return c.output(map[string]bool{"ok": true}, err, "Files attached")
}

func (c *cli) request(args []string) error {
	fs := c.flags()
	if c.cmd == "retry" {
		b, err := c.load(fs, args, 1)
		if err != nil {
			return err
		}
		if fs.Arg(0) == "" {
			return bot.ArgumentError("expected a run ID")
		}
		return c.queue(b, botrun.Request{Job: "retry", Text: fs.Arg(0)})
	}
	var req botrun.Request
	var text, file *string
	var files []string
	var choice agent.Profile
	if c.cmd == "send" {
		fs.StringVar(&req.Conversation, "conversation", "", "target chat ID")
		fs.StringVar(&req.MessageID, "message-id", "", "stable message ID for retries")
		fs.StringVar(&req.Via, "via", "terminal", "terminal or panel")
		fs.IntVar(&req.Item, "item", 0, "worker's item number")
		repeated(fs, "file", "file to attach (repeatable)", &files)
		fs.BoolVar(&req.Fresh, "fresh", false, "continue from the journal in a new agent session")
		fs.StringVar(&choice.Agent, "agent", "", "switch the chat to this agent when the message is next, in Home Chat also the bot")
		fs.StringVar(&choice.Model, "model", "", "model for -agent (empty for the agent's default)")
		fs.StringVar(&choice.Effort, "effort", "", "effort for -agent (empty for the agent's default)")
		fs.Func("text", "message", func(s string) error { text = &s; return nil })
		fs.Func("text-file", "file containing the message", func(s string) error { file = &s; return nil })
	}
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	if c.cmd == "tidy" {
		return c.queue(b, botrun.Request{Job: "tidy"})
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if (b.Project != "" || set["conversation"] || set["message-id"]) && (set["item"] || req.Conversation == "" || strings.TrimSpace(req.MessageID) == "") {
		return bot.ArgumentError("use -conversation and -message-id together, without -item")
	}
	if set["item"] && (req.Item < 1 || set["via"]) {
		return bot.ArgumentError("a worker report needs a positive -item number and does not accept -via")
	}
	if (text == nil) == (file == nil) || file != nil && *file == "" {
		return bot.ArgumentError("send needs exactly one of -text or -text-file")
	}
	if req.Via != "terminal" && req.Via != "panel" {
		return bot.ArgumentError("send accepts -via terminal or panel")
	}
	if set["item"] && (choice != (agent.Profile{}) || req.Fresh) {
		return bot.ArgumentError("a worker report does not choose the bot's agent")
	}
	if choice.Agent != "" {
		req.Choice = &choice
	} else if choice != (agent.Profile{}) {
		return bot.ArgumentError("-model and -effort need -agent")
	}
	if !set["item"] && fromTool() {
		return errOwner
	}
	if file != nil {
		data, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		req.Text = string(data)
	} else {
		req.Text = *text
	}
	if strings.TrimSpace(req.Text) == "" && (set["item"] || len(files) == 0) {
		return bot.ArgumentError("send needs a non-empty message")
	}
	if set["item"] {
		return c.report(b, req.Item, req.Text, files)
	}
	return c.queue(b, req, files...)
}

// waiting changes messages the agent has not taken yet, hands one to the running turn or resumes a paused queue.
func (c *cli) waiting(args []string) error {
	if len(args) == 0 || !slices.Contains([]string{"edit", "rm", "move", "now", "resume"}, args[0]) {
		return bot.ArgumentError("expected queue edit, rm, move, now or resume")
	}
	sub := args[0]
	c.cmd += " " + sub
	fs := c.flags()
	conversation := fs.String("conversation", "", "conversation ID")
	var message, before, text *string
	var a botrun.Address
	if sub != "resume" {
		message = fs.String("message-id", "", "message ID")
	}
	switch sub {
	case "edit":
		fs.Func("text", "new text", func(s string) error { text = &s; return nil })
	case "now":
		fs.StringVar(&a.Run, "run", "", "running run ID")
		fs.IntVar(&a.Attempt, "attempt", 0, "active attempt number")
	case "move":
		before = fs.String("before", "", "ID of the message to go before (empty for the end of the queue)")
	}
	b, err := c.load(fs, args[1:], 0)
	if err != nil {
		return err
	}
	if *conversation == "" || message != nil && *message == "" {
		return bot.ArgumentError("queue " + sub + " needs -conversation and, except for resume, -message-id")
	}
	if sub == "edit" && (text == nil || strings.TrimSpace(*text) == "") {
		return bot.ArgumentError("queue edit needs a non-empty -text")
	}
	if sub == "now" && (a.Run == "" || a.Attempt < 1) {
		return bot.ArgumentError("queue now needs -run and -attempt of the running turn")
	}
	switch sub {
	case "now":
		a.Bot, a.Conversation = b.ID, *conversation
		err = daemon.Add(c.ctx, c.root, a, *message)
	case "resume":
		err = daemon.ResumeQueue(c.ctx, c.root, b, *conversation)
	case "move":
		err = botrun.MoveQueued(c.ctx, b, *conversation, *message, *before)
	default:
		err = botrun.EditQueued(c.ctx, b, *conversation, *message, text)
	}
	if err == nil {
		c.wake()
	}
	return c.output(map[string]bool{"ok": true}, err, "OK")
}

func (c *cli) queue(b bot.Bot, req botrun.Request, files ...string) error {
	req.Bot, req.Profile, req.UUID, req.Now = b.ID, b.Agent, bot.UUID(), time.Now()
	if req.Job == "" || req.Job == "run" {
		chat, err := daemon.ResolveConversation(c.ctx, c.root, b, req.Conversation)
		if err != nil {
			return err
		}
		if req.Choice != nil && chat.Dedicated {
			return bot.ArgumentError("this chat keeps the agent of its automation")
		}
		req.Conversation = chat.ID
	}
	return c.enqueue(b, req.Queue().Run, files...)
}

func (c *cli) enqueue(b bot.Bot, r botrun.Run, files ...string) error {
	id, _, err := botrun.Enqueue(c.ctx, b, r, files...)
	if err != nil {
		return err
	}
	c.wake()
	reply := map[string]string{"id": id}
	if c.cmd == "send" {
		reply["conversation"], reply["messageId"] = r.Conversation, r.MessageID
	}
	return c.output(reply, nil, id)
}

func runLine(id, status, reason string, resumeAt time.Time, p botrun.Precheck) string {
	line := id + "\t" + status + "\t" + reason
	if !resumeAt.IsZero() {
		line += "\treset " + resumeAt.Format(time.RFC3339Nano)
	}
	if p.TimedOut {
		line += "\tprecheck timed out"
	} else if p.Code != nil {
		line += fmt.Sprintf("\tprecheck exit %d", *p.Code)
	}
	return strings.TrimSuffix(line+"\n"+p.Output, "\n")
}

func runLines(runs []botrun.Summary) []string {
	var lines []string
	for _, r := range runs {
		if r.Count != 0 && r.ID == "" {
			lines = append(lines, fmt.Sprintf("%s\tskipped\t%s\t%d total", r.LastAt.Format(time.RFC3339), r.Reason, r.Count))
		} else {
			line := r.CreatedAt.Format(time.RFC3339) + "\t" + runLine(r.ID, r.Status, r.Reason, r.ResumeAt, r.Precheck)
			if r.Count > 1 {
				line += fmt.Sprintf("\t%d total", r.Count)
			}
			lines = append(lines, line)
		}
	}
	return lines
}

// conversation creates a chat or changes which one is Home Chat or who answers in it.
func (c *cli) conversation(sub string, args []string) error {
	c.cmd += " " + sub
	if fromTool() {
		return errOwner
	}
	fs := c.flags()
	var id string
	var profile agent.Profile
	if sub != "new" {
		fs.StringVar(&id, "conversation", "", "conversation ID")
	}
	if sub == "set" {
		fs.StringVar(&profile.Agent, "agent", "", "agent that answers in this chat")
		fs.StringVar(&profile.Model, "model", "", "model (empty for the agent's default)")
		fs.StringVar(&profile.Effort, "effort", "", "effort (empty for the agent's default)")
	}
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	if sub != "new" && id == "" || sub == "set" && profile.Agent == "" {
		return bot.ArgumentError("chats main needs -conversation, chats set also needs -agent")
	}
	switch sub {
	case "new":
		id, err = daemon.NewConversation(c.ctx, c.root, b)
	case "main":
		err = daemon.SelectMain(c.ctx, c.root, b, id)
	case "set":
		err = daemon.SelectAgent(c.ctx, c.root, b, id, profile)
	}
	if err != nil {
		return err
	}
	c.wake()
	return c.output(map[string]string{"bot": b.ID, "conversation": id}, nil, id)
}

func (c *cli) chats(args []string) error {
	if len(args) > 0 && slices.Contains([]string{"new", "main", "set"}, args[0]) {
		return c.conversation(args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "show" {
		c.cmd += " show"
		fs := c.flags()
		var page botjournal.PageRequest
		fs.StringVar(&page.Conversation, "conversation", "", "conversation ID")
		fs.IntVar(&page.Limit, "limit", 0, "maximum page size")
		fs.StringVar(&page.Before, "before", "", "read before cursor")
		fs.StringVar(&page.After, "after", "", "read from cursor")
		fs.StringVar(&page.Through, "through", "", "upper bound")
		session := fs.String("session", "", "session ID")
		id := fs.String("run", "", "run ID")
		view := fs.String("view", "", "conversation feed or journal, run summary or journal")
		b, err := c.load(fs, args[1:], 0)
		if err != nil {
			return err
		}
		if page != (botjournal.PageRequest{}) {
			if page.Conversation == "" || *session != "" || *id != "" || page.Limit < 0 {
				return bot.ArgumentError("use page flags only with -conversation, without -session or -run")
			}
			if *view != "" && (*view != "feed" && *view != "journal" || page.Before != "" || !c.asJSON) {
				return bot.ArgumentError("use -view feed or journal with -conversation and -json, without -before")
			}
			page.View = *view
			return c.page(b, page)
		}
		if (*session == "") == (*id == "") {
			return bot.ArgumentError("specify -conversation, -session or -run")
		}
		if *view != "" && (*id == "" || *view != "summary" && *view != "journal") {
			return bot.ArgumentError("use -view summary or -view journal with -run")
		}
		detail, err := botjournal.Show(c.root, b, *session, *id, *view, c.warn)
		var lines []string
		if r := detail.Run; r != nil {
			lines = append(lines, runLine(r.ID, r.Status, r.Reason, r.ResumeAt, r.Precheck))
		}
		for _, e := range detail.Journal {
			if e.Text != nil {
				lines = append(lines, e.Event+"\t"+*e.Text)
			} else if e.Event == "turn_failed" && e.Run == "" {
				lines = append(lines, e.Event+"\t"+e.Reason)
			}
		}
		return c.output(detail, err, lines...)
	}
	fs := c.flags()
	all := fs.Bool("all", false, "include past sessions and completed runs")
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	chats, err := botjournal.List(c.root, b, *all, c.warn)
	var lines []string
	for _, row := range chats.Conversations {
		line := row.At.Format(time.RFC3339) + "\t" + row.ID + "\t" + row.Agent + "\t" + row.Title
		if row.Main {
			line += "\tHome Chat"
		}
		lines = append(lines, line)
	}
	for _, row := range chats.Sessions {
		lines = append(lines, row.At.Format(time.RFC3339)+"\t"+row.Session)
	}
	return c.output(chats, err, append(lines, runLines(chats.Runs)...)...)
}

func ruleFlags(fs *flag.FlagSet, ch *automation.Change) {
	field := func(name, help string, dst **string) {
		fs.Func(name, help, func(s string) error { *dst = &s; return nil })
	}
	field("name", "automation name", &ch.Name)
	field("prompt", "request to the agent", &ch.Prompt)
	field("trigger", "cron schedule or preset", &ch.Trigger)
	field("by", "one-shot deadline with time zone", &ch.By)
	field("precheck", "command before a scheduled run", &ch.Precheck)
	field("runs-in", "new or chat", &ch.RunsIn)
	field("results-to", "herdr, telegram or none", &ch.ResultsTo)
	field("agent", "bot agent key from ws agent ls -json (empty for the bot's own)", &ch.Agent)
	field("model", "model (empty to reset)", &ch.Model)
	field("effort", "effort (empty to reset)", &ch.Effort)
	fs.Func("item", "item number (0 to unlink)", func(s string) error {
		n, err := strconv.Atoi(s)
		ch.Item = &n
		return err
	})
	repeated(fs, "on", "event [app=application] [project=/path] (repeatable)", &ch.On)
	for name, dst := range map[string]**bool{"once": &ch.Once, "enabled": &ch.Enabled} {
		fs.BoolFunc(name, "true or false", func(s string) error {
			v, err := strconv.ParseBool(s)
			*dst = &v
			return err
		})
	}
}

type ruleView struct {
	automation.Rule
	NextAt time.Time `json:"nextAt,omitzero"`
}

func viewRule(r automation.Rule) ruleView { return ruleView{r, r.Next(time.Now())} }

func (c *cli) automations(args []string) error {
	if len(args) == 0 {
		return bot.ArgumentError("expected an automations subcommand")
	}
	sub := args[0]
	count, ok := map[string]int{"list": 0, "add": 0, "edit": 1, "show": 1, "rm": 1, "run": 1, "runs": 1, "watch-pr": 1, "next": 0}[sub]
	if !ok {
		return bot.ArgumentError("expected automations list, add, edit, next, watch-pr, show, rm, run or runs")
	}
	c.cmd += " " + sub
	fs := c.flags()
	var ch automation.Change
	if sub == "add" || sub == "edit" {
		ruleFlags(fs, &ch)
	}
	var spec string
	if sub == "next" {
		fs.StringVar(&spec, "trigger", "", "cron schedule or preset to check")
	}
	if sub == "watch-pr" {
		fs.Func("item", "linked item number", func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return errors.New("expected a positive item number")
			}
			ch.Item = &n
			return nil
		})
		fs.Func("for", "time to wait, e.g. 2h", func(s string) error {
			d, err := time.ParseDuration(s)
			if err != nil || d <= 0 {
				return errors.New("expected a positive duration")
			}
			ch.By = new(time.Now().Add(d).Format(time.RFC3339Nano))
			return nil
		})
	}
	b, err := c.load(fs, args[1:], count)
	if err != nil {
		return err
	}
	id := fs.Arg(0)
	if count == 1 && id == "" {
		return bot.ArgumentError("expected an automation ID")
	}
	var r automation.Rule
	switch sub {
	case "next":
		s, err := schedule.Parse(spec, time.Local)
		if err != nil {
			return bot.ArgumentError("-trigger: " + err.Error())
		}
		var times []time.Time
		var lines []string
		for at := time.Now(); len(times) < 3; times = append(times, at) {
			at = s.Next(at)
			lines = append(lines, at.Format(time.RFC3339))
		}
		return c.output(map[string][]time.Time{"next": times}, nil, lines...)
	case "list":
		list, err := automation.List(b)
		rules := []ruleView{}
		var lines []string
		for _, r := range list {
			rules = append(rules, viewRule(r))
			lines = append(lines, fmt.Sprintf("%s\t%s\tenabled=%t", r.ID, r.Name, r.Enabled))
		}
		return c.output(rules, err, lines...)
	case "add":
		r, err = automation.Add(c.ctx, b, ch)
	case "watch-pr":
		ch.Once, ch.PR, ch.Name = new(true), id, new("PR "+id)
		ch.Prompt = new("Review " + id + " and report the outcome and next steps.")
		r, err = automation.Add(c.ctx, b, ch)
		return c.output(map[string]string{"id": r.ID}, err, r.ID)
	case "edit":
		r, err = automation.Edit(c.ctx, b, id, ch)
	case "rm":
		err = automation.Remove(c.ctx, b, id)
	case "runs":
		runs, err := botrun.List(c.root)
		if runs != nil && err != nil {
			c.warn(err)
			err = nil
		}
		rows := botrun.History(runs, b.ID, id, true)
		if err == nil && len(rows) == 0 {
			_, err = automation.Show(b, id)
		}
		return c.output(rows, err, runLines(rows)...)
	default:
		r, err = automation.Show(b, id)
	}
	if _, saved := errors.AsType[*automation.ResumeError](err); saved {
		c.warn(err)
		err = nil
	}
	if sub == "rm" {
		return c.output(map[string]bool{"ok": true}, err, "Removed "+id)
	}
	if err == nil && sub == "run" {
		req := botrun.Request{Job: "run", Rule: &r}
		if b.Template == "agent-watch" {
			t, err := bot.ReadTemplate(b.Template)
			if err != nil {
				return err
			}
			if id == t.Rule {
				project := watchProject(b, r)
				if project == "" {
					return bot.ArgumentError("set the project folder in Home Chat before the trial")
				}
				req.Text = "Trial only. No event occurred. Check this project:" + botrun.Foreign(project)
			}
		}
		return c.queue(b, req)
	}
	trigger, _ := json.Marshal(r.Trigger)
	return c.output(viewRule(r), err, fmt.Sprintf("%s\t%s\tenabled=%t\t%s\t%s → %s\n%s", r.ID, r.Name, r.Enabled, trigger, r.RunsIn, r.ResultsTo, r.Prompt))
}

type inboxItem struct {
	botrun.Card
	Read      bool    `json:"read"`
	Body      *string `json:"body,omitempty"`
	Preview   *string `json:"preview,omitempty"`
	Question  string  `json:"question,omitempty"`
	Answer    string  `json:"answer,omitempty"`
	Retryable *bool   `json:"retryable,omitempty"`
}

func (c *cli) inbox(args []string) error {
	var ack []string
	var unread, recent bool
	count := 0
	if len(args) > 0 && args[0] == "show" {
		c.cmd, args, count = "inbox show", args[1:], 1
	}
	fs := c.flags()
	if count == 0 {
		repeated(fs, "ack", "mark this ID read (repeatable)", &ack)
		fs.BoolVar(&unread, "unread", false, "only unread messages")
		fs.BoolVar(&recent, "recent", false, "the most recent 1000 unread and 100 read messages")
	}
	b, err := c.load(fs, args, count)
	if err != nil {
		return err
	}
	if len(ack) != 0 {
		if fromTool() {
			return errOwner
		}
		// ReadInbox reports the same damaged lines below.
		if err := botrun.Ack(c.ctx, c.root, b.ID, func(error) {}, ack...); err != nil {
			return err
		}
	}
	cards, err := botrun.ReadInbox(c.ctx, c.root, c.warn)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if b.ID != "" {
		cards = slices.DeleteFunc(cards, func(c botrun.Card) bool { return c.Bot != b.ID })
	}
	if recent {
		cards = botrun.RecentInbox(cards)
	}
	rows := []inboxItem{}
	var lines []string
	for _, v := range cards {
		if unread && v.Read {
			continue
		}
		row := inboxItem{Card: v, Read: v.Read}
		if count != 0 {
			if v.ID == fs.Arg(0) {
				row.Body = &v.Body
				if v.Kind == "delivery_failed" {
					r, err := botrun.Load(c.root, v.Run)
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						return err
					}
					row.Retryable = new(r.RetryCard(c.root, b) == v.ID)
					if r.Delivery != nil {
						row.Question, row.Answer = r.Delivery.Question, r.DeliveryText()
						return c.output(row, nil, v.Title, row.Question, row.Answer, v.Body)
					}
				}
				return c.output(row, nil, v.Title, v.Body)
			}
			continue
		}
		row.Card.Tidy = records.Tidy{}
		body := []rune(v.Body)
		row.Preview = new(string(body[:min(300, len(body))]))
		rows = append(rows, row)
		lines = append(lines, fmt.Sprintf("%s\t%s\t%s\tread=%t\t%s\t%s", v.ID, v.Bot, v.Kind, v.Read, v.Title, *row.Preview))
	}
	if count != 0 {
		return fmt.Errorf("inbox item %q: %w", fs.Arg(0), os.ErrNotExist)
	}
	return c.output(rows, nil, lines...)
}
