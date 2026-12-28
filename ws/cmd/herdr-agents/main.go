// Command herdr-agents is what the herdr-agents mod asks of the computer:
// the plan limits of the coding agents, the tokens Claude Code and Codex
// used, and Herdr's skills for the coding agents. It prints JSON for the mod.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/pricing"
	"herdr-tools/ws/internal/sessions"
	"herdr-tools/ws/internal/skills"
	"herdr-tools/ws/internal/tokens"
	"herdr-tools/ws/internal/trash"
	"herdr-tools/ws/internal/version"
)

const usage = `usage: herdr-agents <command> [flags]

commands:
  limits detect               which agents keep a sign-in with plan limits here (no network)
  limits -providers LIST      plan limits of those agents (claude,codex,opencode)
  tokens                      tokens used by day, model and folder (-days N, 0: all; -cost=false)
  sessions list [-limit N]    conversations with Claude Code and Codex, newest first, where each is open,
                              and whether the agents name theirs on the terminal (the hook)
  sessions hook -agent KEY on|off
                              put that hook into the agent's settings or take it away
  skills status -agents LIST  where the agents read skills and what Herdr's skills are there
  skills install -skill NAME -target ID [-force]
  skills remove -skill NAME -target ID
  version                     the build and the API it offers the mod

Every command prints JSON. Run herdr-agents <command> -h for its flags.
`

var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type cli struct {
	ctx    context.Context
	stdout io.Writer
	stderr io.Writer
	client *http.Client
	cache  string // this command's cache folder
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(stderr, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "herdr-agents:", err)
		return 1
	}
	c := &cli{ctx: ctx, stdout: stdout, stderr: stderr, client: &http.Client{Timeout: 20 * time.Second},
		cache: filepath.Join(cacheRoot, "herdr-agents")}
	var cmdErr error
	switch args[0] {
	case "limits":
		cmdErr = c.limits(args[1:])
	case "tokens":
		cmdErr = c.tokens(args[1:])
	case "sessions":
		cmdErr = c.sessions(args[1:])
	case "skills":
		cmdErr = c.skills(args[1:])
	case "version":
		cmdErr = c.printJSON(version.Get())
	default:
		_, _ = fmt.Fprintf(stderr, "herdr-agents: unknown command %q\n%s", args[0], usage)
		return 2
	}
	switch {
	case cmdErr == nil:
		return 0
	case errors.Is(cmdErr, errUsage):
		return 2
	case errors.Is(cmdErr, flag.ErrHelp):
		return 0
	default:
		_, _ = fmt.Fprintln(stderr, "herdr-agents:", cmdErr)
		return 1
	}
}

func (c *cli) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("herdr-agents "+name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	return fs
}

func (c *cli) parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(c.stderr, "herdr-agents: unexpected argument %q\n", fs.Arg(0))
		fs.Usage()
		return errUsage
	}
	return nil
}

func (c *cli) printJSON(v any) error {
	enc := json.NewEncoder(c.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (c *cli) limits(args []string) error {
	all := limits.All(c.client)
	known := make([]string, len(all))
	for i, p := range all {
		known[i] = p.Name()
	}
	if len(args) > 0 && args[0] == "detect" {
		if err := c.parse(c.flags("limits detect"), args[1:]); err != nil {
			return err
		}
		return c.printJSON(map[string]any{"providers": limits.Detect(c.ctx, all)})
	}
	fs := c.flags("limits")
	names := fs.String("providers", "", "agents to ask, comma-separated: "+strings.Join(known, ", "))
	if err := c.parse(fs, args); err != nil {
		return err
	}
	var providers []limits.Provider
	for _, name := range split(*names) {
		p, ok := limits.Lookup(all, name)
		if !ok {
			_, _ = fmt.Fprintf(c.stderr, "herdr-agents: unknown provider %q (%s)\n", name, strings.Join(known, ", "))
			return errUsage
		}
		if slices.Contains(providers, p) {
			continue
		}
		if claude, ok := p.(*limits.Claude); ok {
			claude.OnExpired = c.claudeUsage
		}
		providers = append(providers, p)
	}
	if len(providers) == 0 {
		_, _ = fmt.Fprintln(c.stderr, "herdr-agents: -providers names no agent")
		return errUsage
	}
	return c.printJSON(map[string]any{"reports": limits.Fetch(c.ctx, providers)})
}

// claudeGrace is how long Claude Code may finish a renewal after the limits check gives up.
const claudeGrace = 5 * time.Second

// Only one panel on this machine may start Claude Code for limits at a time.
func (c *cli) claudeUsage(ctx context.Context, result any) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.cache, 0700); err != nil {
		return err
	}
	lock, err := os.Open(c.cache)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("another panel is checking Claude Code limits")
		}
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, c.client.Timeout)
	defer cancel()
	err = agent.ClaudeUsage(ctx, claudeGrace, home, result)
	if errors.Is(err, agent.ErrNotInstalled) {
		return errors.New("claude is not installed or not on PATH")
	}
	return err
}

func (c *cli) tokens(args []string) error {
	fs := c.flags("tokens")
	days := fs.Int("days", 90, "days to report, today included; 0 reports every day")
	withCost := fs.Bool("cost", true, "estimate API list prices (fetches LiteLLM's price table once a day)")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if *days < 0 {
		_, _ = fmt.Fprintln(c.stderr, "herdr-agents: -days must not be negative")
		return errUsage
	}
	sources, err := tokens.DefaultSources()
	if err != nil {
		return err
	}
	since := ""
	if *days > 0 {
		since = time.Now().AddDate(0, 0, 1-*days).Format(time.DateOnly)
	}
	out := struct {
		Since        string       `json:"since"`
		Rows         []tokens.Row `json:"rows"`
		Files        int          `json:"files"`
		ReadBytes    int64        `json:"read_bytes"`
		PricingError *string      `json:"pricing_error"`
	}{Since: since}
	var cost tokens.CostFunc
	if *withCost {
		l := &pricing.Loader{Client: c.client, URL: pricing.URL, Cache: filepath.Join(c.cache, "prices-v2.json"), Now: time.Now}
		table, err := l.Load(c.ctx)
		if err != nil {
			msg := err.Error()
			out.PricingError = &msg
		} else {
			cost = func(r tokens.Record) (float64, bool) {
				p, ok := table.Lookup(r.Model)
				if !ok {
					return 0, false
				}
				return p.Cost(pricing.Usage{Input: r.Input, Output: r.Output, CacheRead: r.CacheRead,
					CacheWrite: r.CacheWrite, CacheWrite1h: r.CacheWrite1h, Prompt: r.Prompt})
			}
		}
	}
	s := &tokens.Scanner{Sources: sources, Cache: filepath.Join(c.cache, "tokens.gob")}
	res, err := s.Scan(c.ctx, since, cost)
	if err != nil {
		return err
	}
	out.Rows, out.Files, out.ReadBytes = res.Rows, res.Files, res.ReadBytes
	return c.printJSON(out)
}

func (c *cli) sessions(args []string) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(c.stderr, usage)
		return errUsage
	}
	h, err := sessions.DefaultHomes()
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		fs := c.flags("sessions list")
		limit := fs.Int("limit", 50, "the most sessions to list")
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		if *limit < 1 {
			_, _ = fmt.Fprintln(c.stderr, "herdr-agents: -limit must be positive")
			return errUsage
		}
		hooks, err := h.Hooks()
		if err != nil {
			return err
		}
		list, more, problems, err := sessions.List(c.ctx, h, hcx.Client{}, *limit)
		if err != nil {
			return err
		}
		return c.printJSON(map[string]any{"sessions": list, "more": more, "problems": problems, "hooks": hooks})
	case "hook":
		fs := c.flags("sessions hook")
		key := fs.String("agent", "", "claude or codex")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return err
			}
			return errUsage
		}
		if fs.NArg() != 1 || fs.Arg(0) != "on" && fs.Arg(0) != "off" {
			_, _ = fmt.Fprintln(c.stderr, "herdr-agents: sessions hook takes on or off after its flags")
			return errUsage
		}
		if err := h.SetHook(c.ctx, *key, fs.Arg(0) == "on"); err != nil {
			return err
		}
		return c.printJSON(map[string]bool{"ok": true})
	default:
		_, _ = fmt.Fprintf(c.stderr, "herdr-agents: unknown sessions command %q\n", args[0])
		return errUsage
	}
}

func (c *cli) skills(args []string) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(c.stderr, usage)
		return errUsage
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	h := skills.Home{Dir: home, Trash: trash.Move}
	switch args[0] {
	case "status":
		fs := c.flags("skills status")
		agents := fs.String("agents", "", "agent keys, comma-separated (Herdr's program keys)")
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		r, err := h.Status(split(*agents))
		if err != nil {
			return err
		}
		return c.printJSON(r)
	case "install", "remove":
		fs := c.flags("skills " + args[0])
		name := fs.String("skill", "", "the skill: "+names())
		target := fs.String("target", "", "the folder: "+skills.CanonicalID+" or an agent's key")
		force := false
		if args[0] == "install" {
			fs.BoolVar(&force, "force", false, "move what is there to the Trash, even a skill Herdr did not write")
		}
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		if *name == "" || *target == "" {
			_, _ = fmt.Fprintln(c.stderr, "herdr-agents: -skill and -target are required")
			return errUsage
		}
		s, err := skills.Find(*name)
		if err != nil {
			return err
		}
		if args[0] == "install" {
			err = h.Install(c.ctx, *target, s, force)
		} else {
			err = h.Remove(c.ctx, *target, s)
		}
		if err != nil {
			return err
		}
		return c.printJSON(map[string]bool{"ok": true})
	default:
		_, _ = fmt.Fprintf(c.stderr, "herdr-agents: unknown skills command %q\n", args[0])
		return errUsage
	}
}

func names() string {
	var out []string
	for _, s := range skills.Herdr {
		out = append(out, s.Name)
	}
	return strings.Join(out, ", ")
}

func split(list string) []string {
	var out []string
	for _, s := range strings.Split(list, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
