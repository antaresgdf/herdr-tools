// Command herdr-bots manages bots, chats, automations and file history.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/daemon"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/source/telegram"
	"herdr-tools/ws/internal/tidyup"
	"herdr-tools/ws/internal/version"
)

const usage = `usage: herdr-bots <command> [flags] [args]

  templates
  new -trust -name NAME -agent KEY [-template ID] [flags] SLUG
  list
  show -bot SLUG
  set -bot SLUG [-paused=true|false] [-setup done] [-telegram-tidy=true|false] [flags]
  set -bot SLUG -telegram-tidy=true|false -binding UUID
  connect telegram -bot SLUG [-owner USER_ID]
  disconnect telegram -bot SLUG [-binding UUID]
  retry -bot SLUG RUN
  rm -bot UUID -yes
  history -bot SLUG [-limit N]
  history diff -bot SLUG COMMIT
  undo -bot SLUG COMMIT
  serve
  chat -bot SLUG [-trust]
  project open -dir DIR -agent KEY [-conversation UUID]
  project set -bot UUID -permissions ask|full
  stop -bot SLUG -conversation ID -run RUN -attempt N
  answer -bot SLUG -conversation ID -run RUN -attempt N -question ID (-answers JSON | -answers-file PATH)
  tidy -bot SLUG
  chats -bot SLUG [-all]
  chats new -bot SLUG
  chats main -bot SLUG -conversation ID
  chats set -bot SLUG -conversation ID -agent KEY [-model M] [-effort E]
  chats show -bot SLUG (-session SESSION | -run RUN [-view summary|journal])
  chats show -bot SLUG -conversation ID [-limit N] [-before P | -after P] [-through P]
  chats show -bot SLUG -conversation ID -view feed|journal [-limit N] [-after P] [-through P] -json
  send -bot SLUG [-conversation ID -message-id ID] [-via terminal|panel] (-text TEXT | -text-file FILE) [-file PATH]... [-agent KEY [-model M] [-effort E]] [-fresh]
  queue edit -bot SLUG -conversation ID -message-id ID -text TEXT
  queue rm -bot SLUG -conversation ID -message-id ID
  queue move -bot SLUG -conversation ID -message-id ID [-before MESSAGE-ID]
  queue now -bot SLUG -conversation ID -message-id ID -run RUN -attempt N
  queue resume -bot SLUG -conversation ID
  send -bot SLUG -item N (-text TEXT | -text-file FILE) [-file PATH]...
  reply -bot SLUG -file PATH [-file PATH]...
  automations list -bot SLUG
  automations add -bot SLUG -name NAME -prompt TEXT [-item N] [flags]
  automations watch-pr -bot SLUG [-item N] [-for 2h] owner/repo#n
  automations next -bot SLUG -trigger SPEC
  automations show|edit|rm|run|runs -bot SLUG [flags] ID
  item add -bot SLUG -title TEXT -done-means TEXT [-description TEXT]
  item list -bot SLUG [-all] [-brief]
  item show -bot SLUG [-brief] N
  item set|comment|link|answer|done|cancel -bot SLUG [flags] N
  work start -bot SLUG -item N -cwd DIR -spec-file FILE [-agent A] [-model M] [-effort E] [-name NAME]
  work list -bot SLUG [-all]
  work stop -bot SLUG TERMINAL
  status
  inbox [-bot SLUG] [-unread] [-recent] [-ack ID]...
  inbox show -bot SLUG ID
  doctor [-fix] [-bot SLUG]
  doctor -agent KEY
  version

Use a slug or UUID for -bot SLUG. Omit it in a bot tool.
Put -json before positional arguments.
Run herdr-bots <command> -h for its flags. Serve and version take no flags.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type cli struct {
	ctx            context.Context
	stdin          io.Reader
	stdout, stderr io.Writer
	root, cmd      string
	asJSON         bool
	binding        string
	warnings       error
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	c := &cli{ctx: ctx, stdin: stdin, stdout: stdout, stderr: stderr}
	if len(args) == 0 {
		return c.fail(bot.ArgumentError("expected a command, see herdr-bots -h"))
	}
	c.cmd, args = args[0], args[1:]
	switch c.cmd {
	case "-h", "--help", "help":
		fmt.Fprint(stderr, usage)
		return 0
	case "version":
		if len(args) != 0 {
			return c.fail(bot.ArgumentError("version takes no arguments"))
		}
		return c.fail(json.NewEncoder(stdout).Encode(version.Get()))
	}

	// Errors before the command's flag set is available also honor -json.
	c.asJSON = slices.Contains(args, "-json")
	home, err := os.UserHomeDir()
	if err != nil {
		return c.fail(err)
	}
	c.root = install.BotsDir(home)
	if fromTool() && slices.Contains([]string{"serve", "new", "rm", "undo", "connect", "disconnect", "tidy", "retry", "chat", "stop", "answer", "queue", "project"}, c.cmd) {
		return c.fail(errOwner)
	}
	if c.cmd == "serve" {
		if len(args) != 0 {
			return c.fail(bot.ArgumentError("serve takes no arguments"))
		}
		cfg := daemon.Config{Root: c.root, Link: filepath.Join(home, ".local/bin/herdr-bots")}
		pid, err := cfg.Serve(ctx)
		if pid != 0 {
			return c.fail(fmt.Errorf("daemon.lock held by pid %d", pid))
		}
		return c.fail(err)
	}
	commands := map[string]func([]string) error{
		"new": c.configure, "list": c.list, "show": c.show, "set": c.configure, "templates": c.templates,
		"rm": c.remove, "history": c.history, "undo": c.undo,
		"chat": c.chat, "stop": c.control, "answer": c.control, "chats": c.chats, "send": c.request, "queue": c.waiting, "reply": c.reply,
		"automations": c.automations, "status": c.status, "inbox": c.inbox, "doctor": c.doctor,
		"item": c.item, "tidy": c.request, "work": c.work, "project": c.project,
		"connect": c.telegram, "disconnect": c.telegram, "retry": c.request,
	}
	cmd := commands[c.cmd]
	if cmd == nil {
		return c.fail(bot.ArgumentError(fmt.Sprintf("unknown command %q", c.cmd)))
	}
	return c.fail(cmd(args))
}

var (
	errTerminal = botitem.ErrTerminal
	errOwner    = errors.New("this action requires the owner outside bot tools and workers")
	errStopped  = errors.New("Bots daemon unavailable.")
)

func (c *cli) warn(err error) { c.warnings = errors.Join(c.warnings, err) }

func (c *cli) fail(err error) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		if c.warnings != nil {
			fmt.Fprintln(c.stderr, "herdr-bots: warning:", strings.Join(strings.Fields(c.warnings.Error()), " "))
		}
		return 0
	}
	var argument bot.ArgumentError
	var conflict *bothist.ConflictError
	code, kind, hint := 1, "execution", "Check the bot's files and Git installation."
	switch {
	case errors.As(err, &argument), errors.Is(err, daemon.ErrInvalidAnswers):
		code, kind, hint = 2, "usage", "Run herdr-bots -h for usage."
	case errors.Is(err, daemon.ErrStale), errors.Is(err, botrun.ErrTaken):
		code, kind, hint = 4, "stale", "Refresh the conversation before acting."
	case errors.Is(err, daemon.ErrUnavailable), errors.Is(err, errStopped):
		code, kind, hint = 7, "daemon_unavailable", "Open Herdr and start Bots."
	case errors.Is(err, botjournal.ErrRunNotFound):
		code, kind, hint = 3, "not_found", "Check the run in Chats."
	case errors.Is(err, os.ErrNotExist):
		code, kind, hint = 3, "not_found", "Check the bot, identifier or file path."
	case errors.As(err, &conflict):
		code, kind, hint = 4, "conflict", "Review the files with herdr-bots history diff."
	case errors.Is(err, bot.ErrTelegramBinding):
		code, kind, hint = 4, "conflict", "Review the current connection in Channels."
	case errors.Is(err, errTerminal), errors.Is(err, errOwner), errors.Is(err, botrun.ErrWorker), errors.Is(err, botitem.ErrOwner), errors.Is(err, botjournal.NoRunError{}):
		code, kind, hint = 6, "terminal", "Check the caller and the active bot attempt."
	}
	message := strings.NewReplacer("\n", " ", "\r", " ").Replace(err.Error())
	if c.asJSON {
		_ = json.NewEncoder(c.stderr).Encode(map[string]any{"error": map[string]string{
			"kind": kind, "message": message, "hint": hint,
		}})
	} else if errors.Is(err, errStopped) {
		fmt.Fprintln(c.stderr, "herdr-bots:", message, hint)
	} else {
		fmt.Fprintln(c.stderr, "herdr-bots:", message)
	}
	return code
}

func (c *cli) flags() *flag.FlagSet {
	fs := flag.NewFlagSet("herdr-bots "+c.cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&c.asJSON, "json", false, "print JSON")
	if c.cmd == "set" || c.cmd == "disconnect telegram" {
		fs.Func("binding", "require this Telegram connection UUID", func(s string) error {
			if s == "" {
				return errors.New("expected a Telegram connection UUID")
			}
			c.binding = s
			return nil
		})
	}
	return fs
}

func (c *cli) parse(fs *flag.FlagSet, args []string, count int) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(c.stderr)
			fs.Usage()
			return err
		}
		// Parse stops at the first bad flag.
		c.asJSON = c.asJSON || slices.Contains(fs.Args(), "-json")
		return bot.ArgumentError(err.Error())
	}
	// Go accepts two dashes. Check only flag names, leaving values untouched.
	for i := 0; i < len(args)-fs.NArg(); i++ {
		if strings.HasPrefix(args[i], "--") {
			return bot.ArgumentError("use one dash before flags")
		}
		name, _, inline := strings.Cut(args[i][1:], "=")
		if _, boolean := fs.Lookup(name).Value.(interface{ IsBoolFlag() bool }); !inline && !boolean {
			i++
		}
	}
	if fs.NArg() != count {
		c.asJSON = c.asJSON || slices.Contains(fs.Args(), "-json")
		return bot.ArgumentError(fmt.Sprintf("%s expects %d positional arguments after flags", c.cmd, count))
	}
	return nil
}

func (c *cli) load(fs *flag.FlagSet, args []string, count int) (bot.Bot, error) {
	slug, err := c.parseBot(fs, args, count)
	if err != nil {
		return bot.Bot{}, err
	}
	b, err := c.resolveBot(fs, slug)
	if err == nil && b.Project != "" && !projectCommand(c.cmd) {
		return bot.Bot{}, errProject
	}
	if err != nil || !fromTool() {
		return b, err
	}
	switch c.cmd {
	case "item add", "item set", "item comment", "item link", "item done", "item cancel", "item answer",
		"work start", "work stop", "set", "automations add", "automations edit", "automations rm", "automations watch-pr", "automations run":
		a, err := botrun.ToolAddress(os.Getenv)
		if err != nil || a.Bot != b.ID || os.Getenv("HERDR_BOT_WORKER") != "" {
			return bot.Bot{}, botrun.NoRunError{}
		}
		b.Guard = a
	}
	return b, nil
}

func (c *cli) parseBot(fs *flag.FlagSet, args []string, count int) (*string, error) {
	var slug *string
	fs.Func("bot", "bot slug or UUID (defaults to the current bot)", func(s string) error { slug = &s; return nil })
	err := c.parse(fs, args, count)
	return slug, err
}

func (c *cli) resolveBot(fs *flag.FlagSet, slug *string) (bot.Bot, error) {
	if slug != nil {
		if uuid.MatchString(*slug) {
			return bot.ByID(c.root, *slug)
		}
		return bot.Load(c.root, *slug)
	}
	id := os.Getenv("HERDR_BOT_ID")
	if id == "" {
		if c.cmd == "inbox" || c.cmd == "doctor" || c.cmd == "reply" {
			return bot.Bot{}, nil
		}
		if c.cmd == "work start" || c.cmd == "set" && fs.Lookup("setup").Value.String() == "done" {
			return bot.Bot{}, errTerminal
		}
		return bot.Bot{}, bot.ArgumentError("specify -bot SLUG outside a bot tool")
	}
	return bot.ByID(c.root, id)
}

func (c *cli) configure(args []string) error {
	fs := c.flags()
	var change bot.Change
	field := func(name, help string, dst **string) {
		fs.Func(name, help, func(s string) error { *dst = &s; return nil })
	}
	field("name", "bot name", &change.Name)
	const piNotice = "Pi — No usage checks or automatic resume."
	field("agent", "bot agent key from ws agent ls -json. "+piNotice, &change.Agent)
	field("model", "model (empty for the agent's default)", &change.Model)
	field("effort", "effort (empty for the agent's default)", &change.Effort)
	field("review-agent", "reviewer key from ws agent ls -json", &change.ReviewAgent)
	field("review-model", "reviewer's model", &change.ReviewModel)
	field("review-effort", "reviewer's effort", &change.ReviewEffort)
	fs.BoolFunc("tidy", "enable nightly tidy-up (new bots default to on with a writer and reviewer)", func(s string) error {
		on, err := strconv.ParseBool(s)
		change.Tidy = &on
		return err
	})
	if c.cmd == "new" {
		trust := fs.Bool("trust", false, trustHelp)
		purpose := fs.String("purpose", "", "purpose for SOUL.md")
		var t bot.Template
		fs.Func("template", "template ID from herdr-bots templates", func(id string) error {
			var err error
			t, err = bot.ReadTemplate(id)
			return err
		})
		if err := c.parse(fs, args, 1); err != nil {
			return err
		}
		if !*trust {
			return bot.ArgumentError("new requires -trust to grant the bot full access to this computer")
		}
		if !c.asJSON && change.Agent != nil && *change.Agent == "pi" {
			fmt.Fprintln(c.stderr, piNotice)
		}
		return c.printBot(bot.Create(c.ctx, c.root, fs.Arg(0), *purpose, change, t, bot.TrustHome))
	}
	paused := fs.Bool("paused", false, "pause automations")
	telegramTidy := fs.Bool("telegram-tidy", false, "send nightly tidy-up summaries to Telegram")
	setup := fs.String("setup", "", "finish the introduction (done)")
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "telegram-tidy":
			change.TelegramTidy = telegramTidy
		case "paused":
			change.Paused = paused
		case "setup":
			change.Setup = setup
		}
	})
	if c.binding != "" && change != (bot.Change{TelegramTidy: telegramTidy}) {
		return bot.ArgumentError("use -binding with -telegram-tidy alone")
	}
	b.ExpectedBinding = c.binding
	if change.Setup != nil {
		if *setup != "done" {
			return bot.ArgumentError("expected -setup done")
		}
		if b.Guard == nil {
			return errTerminal
		}
	}
	if b.Guard != nil && change != (bot.Change{Setup: setup}) {
		return errOwner
	}
	updated, err := b.Set(change)
	if err == nil && updated.TidyDisabled {
		notice := "Nightly tidy-up was turned off. " + agent.Writer.Reason()
		if c.asJSON {
			return c.output(struct {
				bot.Bot
				Notice string `json:"notice"`
			}{updated, notice}, nil)
		}
		if err := c.printBot(updated, nil); err != nil {
			return err
		}
		_, err = fmt.Fprintln(c.stdout, notice)
		return err
	}
	return c.printBot(updated, err)
}

func (c *cli) show(args []string) error {
	b, err := c.load(c.flags(), args, 0)
	if err != nil || !c.asJSON {
		return c.printBot(b, err)
	}
	var state struct{ Tidy tidyup.State }
	data, err := os.ReadFile(filepath.Join(b.State, "state.json"))
	if err == nil {
		err = json.Unmarshal(data, &state)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !b.Tidy.On || state.Tidy.NextAt.Before(b.Tidy.Since) {
		_, state.Tidy.NextAt = b.Tidy.Slots(time.Now())
	}
	size, err := tidyup.Measure(filepath.Join(b.Home, "MEMORY.md"))
	type night struct {
		bot.Tidy
		NextAt      time.Time     `json:"nextAt,omitzero"`
		Last        tidyup.Result `json:"last,omitzero"`
		Unavailable string        `json:"unavailable,omitempty"`
	}
	return c.output(struct {
		bot.Info
		Memory   tidyup.Size  `json:"memory"`
		Tidy     night        `json:"tidy"`
		Telegram bot.Telegram `json:"telegram,omitzero"`
	}{b.Info, size, night{b.Tidy, state.Tidy.NextAt, state.Tidy.Result, b.TidyReason()}, b.Telegram}, err)
}

func (c *cli) printBot(b bot.Bot, err error) error {
	if err != nil {
		return err
	}
	if c.asJSON {
		if c.cmd == "new" {
			return json.NewEncoder(c.stdout).Encode(b.Info)
		}
		return json.NewEncoder(c.stdout).Encode(b)
	}
	_, err = fmt.Fprintf(c.stdout, "%s\t%s\t%s\t%s\t%s\t%s\n", b.Slug, b.ID, b.Name, b.Agent.Agent, b.Agent.Model, b.Agent.Effort)
	return err
}

func (c *cli) list(args []string) error {
	if err := c.parse(c.flags(), args, 0); err != nil {
		return err
	}
	bots, err := bot.List(c.root)
	if bots == nil {
		return err
	}
	bots = slices.DeleteFunc(bots, func(b bot.Bot) bool { return b.Project != "" })
	if c.asJSON {
		return errors.Join(err, json.NewEncoder(c.stdout).Encode(bots))
	}
	for _, b := range bots {
		if err := c.printBot(b, nil); err != nil {
			return err
		}
	}
	return err
}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (c *cli) remove(args []string) error {
	fs := c.flags()
	id := fs.String("bot", "", "bot UUID from herdr-bots list")
	yes := fs.Bool("yes", false, "move the home to the Trash and permanently delete private state and history")
	if err := c.parse(fs, args, 0); err != nil {
		return err
	}
	if !*yes || !uuid.MatchString(*id) {
		return bot.ArgumentError("rm requires -bot UUID -yes")
	}
	b, err := bot.ByID(c.root, *id)
	if err == nil {
		if err := b.Retire(*id); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	slug, err := daemon.FinishRemoval(c.ctx, c.root, *id, c.warn)
	if err != nil {
		return err
	}
	if c.asJSON {
		return json.NewEncoder(c.stdout).Encode(map[string]bool{"ok": true})
	}
	_, err = fmt.Fprintf(c.stdout, "Moved %s to the Trash and deleted its state and history.\n", slug)
	return err
}

type publicBot struct {
	ChatState        string
	Action           string
	ID               string
	Error            string
	MainConversation string
	Warnings         []string
	Telegram         telegram.State
}

type snapshot struct {
	Daemon struct {
		version.Info
		PID        int
		TickAt     time.Time
		InboxError string
	}
	Bots []publicBot
}

func (s snapshot) bot(id string) publicBot {
	for _, b := range s.Bots {
		if b.ID == id {
			return b
		}
	}
	return publicBot{}
}

func (s snapshot) fresh() bool { return time.Since(s.Daemon.TickAt) <= 90*time.Second }

func (c *cli) snapshot() (snapshot, json.RawMessage, error) {
	var s snapshot
	data, err := os.ReadFile(filepath.Join(c.root, "state/pub/status.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil, errStopped
	}
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		return s, nil, fmt.Errorf("status.json: %w", err)
	}
	if c.cmd == "chat" && !s.fresh() {
		return s, nil, errStopped
	}
	return s, data, nil
}

func (c *cli) status(args []string) error {
	if err := c.parse(c.flags(), args, 0); err != nil {
		return err
	}
	s, data, err := c.snapshot()
	d := s.Daemon
	return c.output(data, err, fmt.Sprintf("Daemon %s (pid %d), tick %s, %d bots", d.Version, d.PID, d.TickAt.Format(time.RFC3339), len(s.Bots)))
}

func (c *cli) doctor(args []string) error {
	fs := c.flags()
	fix := fs.Bool("fix", false, "repair safe issues and check again")
	var key *string
	fs.Func("agent", "check sign-in only for this agent", func(s string) error { key = &s; return nil })
	slug, err := c.parseBot(fs, args, 0)
	if err != nil {
		return err
	}
	if *fix && fromTool() {
		return errOwner
	}
	if key != nil {
		if *fix {
			return bot.ArgumentError("use -agent without -fix")
		}
		if slug != nil {
			return bot.ArgumentError("use -agent without -bot")
		}
		s, ok := agent.Lookup(*key)
		if !ok {
			return bot.ArgumentError("expected -agent KEY from ws agent ls")
		}
		ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
		defer cancel()
		var r struct {
			agent.LoginStatus
			Action string `json:"action,omitempty"`
		}
		if s.Chat == nil {
			r.LoginStatus = s.CheckLogin(ctx)
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			d := s.Chat.Probe(ctx, agent.Launch{Dir: home, Path: os.Getenv("PATH"), Profile: agent.Profile{Agent: s.Key}})
			r.LoginStatus = agent.LoginStatus{Agent: s.Key, Status: d.Login}
			switch d.Code {
			case "":
			case "not_installed":
				r.Status = d.Code
			case "signed_out":
				r.Action = d.Action
			default:
				r.Status, r.Error = "error", d.Message
			}
		}
		line := s.Name + ": " + strings.ReplaceAll(r.Status, "_", " ")
		if r.Status == "unavailable" && r.Login != "" {
			line = "Sign-in status unavailable. Sign in with " + r.Login + " in " + s.Name + "."
		} else if r.Action != "" {
			line += ". " + r.Action
		} else if r.Login != "" {
			line += ". Sign in with " + r.Login + "."
		}
		return c.output(r, nil, cmp.Or(r.Error, line))
	}
	b, err := c.resolveBot(fs, slug)
	if err != nil {
		return err
	}
	return c.diagnose(b, *fix)
}
