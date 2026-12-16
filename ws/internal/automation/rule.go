// Package automation manages a bot's scheduled, event and one-shot rules.
package automation

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/pathx"
	"herdr-tools/ws/internal/schedule"
)

type Rule struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Enabled   bool           `json:"enabled"`
	Since     time.Time      `json:"since"`
	Prompt    string         `json:"prompt"`
	Trigger   Trigger        `json:"trigger"`
	Precheck  string         `json:"precheck,omitempty"`
	RunsIn    string         `json:"runsIn"`
	Agent     *agent.Profile `json:"agent,omitempty"` // nil inherits the bot profile
	ResultsTo string         `json:"resultsTo"`
	Item      int            `json:"item,omitempty"`
}

type Trigger struct {
	Schedule string    `json:"schedule,omitempty"`
	On       []Filter  `json:"on,omitempty"`
	Once     bool      `json:"once,omitempty"`
	PR       string    `json:"pr,omitempty"`
	By       time.Time `json:"by,omitzero"`
}

type Filter struct {
	Event   string `json:"event"`
	App     string `json:"app,omitempty"`
	Project string `json:"project,omitempty"`
}

func (t Trigger) Equal(other Trigger) bool {
	return t.Schedule == other.Schedule && t.Once == other.Once && t.PR == other.PR && t.By.Equal(other.By) && slices.Equal(t.On, other.On)
}

// Next is the first run by time after now, zero for a disabled rule or one that waits for events.
func (r Rule) Next(now time.Time) time.Time {
	at := r.Trigger.By
	if r.Trigger.Schedule != "" {
		s, err := schedule.Parse(r.Trigger.Schedule, now.Location())
		if err != nil {
			return time.Time{}
		}
		at = s.Next(now)
	}
	if !r.Enabled || !at.After(now) {
		return time.Time{}
	}
	return at
}

// Match uses the terminal's launch directory.
func (t Trigger) Match(event, app, cwd string) bool {
	for _, f := range t.On {
		if f.Event != event || f.App != "" && f.App != app {
			continue
		}
		if f.Project == "" {
			return true
		}
		project := filepath.Clean(f.Project)
		for _, root := range []string{project, project + ".tasks"} {
			if pathx.Within(cwd, root) {
				return true
			}
			for dir := filepath.Clean(cwd); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
				if strings.EqualFold(dir, root) && pathx.Same(dir, root) && (project == f.Project || pathx.Same(project, f.Project)) {
					return true
				}
			}
		}
	}
	return false
}

// Nil fields mean the flag was omitted. A new trigger replaces the entire old one.
type Change struct {
	Name, Prompt, Trigger, By, Precheck, RunsIn, ResultsTo *string
	Agent, Model, Effort                                   *string
	Once, Enabled                                          *bool
	On                                                     []string
	Item                                                   *int
	PR                                                     string
}

var onPattern = regexp.MustCompile(`^(\S+)(?:\s+app=(\S+))?(?:\s+project=(.+))?$`)
var prPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+#[1-9][0-9]*$`)
var errPrecheck = errors.New("use -precheck only with a -trigger schedule")

func (c Change) trigger() (Trigger, error) {
	t := Trigger{PR: c.PR}
	set(&t.Schedule, c.Trigger)
	set(&t.Once, c.Once)
	if c.Trigger != nil && t.Schedule == "" {
		return t, errors.New("-trigger needs a cron expression or a preset such as hourly")
	}
	if c.Once != nil && !t.Once {
		return t, errors.New("omit -once for a recurring trigger")
	}
	if c.By != nil {
		by, err := time.Parse(time.RFC3339, *c.By)
		if err != nil || by.IsZero() {
			return t, errors.New("-by needs an ISO timestamp with an offset, e.g. 2026-12-12T09:30:00+03:00")
		}
		t.By = by
	}
	for _, s := range c.On {
		m := onPattern.FindStringSubmatch(s)
		if m == nil {
			return t, errors.New("-on expects 'event [app=application] [project=path]' in that order")
		}
		t.On = append(t.On, Filter{Event: m[1], App: m[2], Project: m[3]})
	}
	return t, nil
}

func (r Rule) check() error {
	if r.Item < 0 {
		return errors.New("-item needs a positive number or 0 to unlink")
	}
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("provide a non-empty -name")
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return errors.New("provide a non-empty -prompt")
	}
	t := r.Trigger
	if t.PR != "" && (!prPattern.MatchString(t.PR) || !t.Once || len(t.On) != 0) {
		return errors.New("watch-pr needs a one-shot PR in owner/repo#number form")
	}
	if !t.Once && !t.By.IsZero() {
		return errors.New("use -by only with -once")
	}
	if t.Schedule != "" {
		if t.Once || len(t.On) != 0 {
			return errors.New("use -trigger without -once or -on")
		}
		if _, err := schedule.Parse(t.Schedule, time.Local); err != nil {
			return fmt.Errorf("-trigger: %w (use five cron fields or a preset such as hourly)", err)
		}
	} else if len(t.On) == 0 && t.By.IsZero() && t.PR == "" {
		if t.Once {
			return errors.New("-once needs -by or -on")
		}
		return errors.New("provide -trigger, -on or -once")
	}
	for _, f := range t.On {
		if f.Event != "herdr.agent_done" && f.Event != "herdr.agent_blocked" && f.Event != "herdr.agent_error" {
			return errors.New("-on needs herdr.agent_done, herdr.agent_blocked or herdr.agent_error")
		}
		if f.App == "" && f.Project == "" {
			return errors.New("add app=application or project=path to -on")
		}
		if f.Project != "" && !filepath.IsAbs(f.Project) {
			return errors.New("-on requires an absolute path for project (e.g. project=/work/api)")
		}
	}
	if r.Precheck != "" && t.Schedule == "" {
		return errPrecheck
	}
	if r.RunsIn != "new" && r.RunsIn != "chat" {
		return errors.New("-runs-in must be new or chat")
	}
	if r.ResultsTo != "herdr" && r.ResultsTo != "none" && r.ResultsTo != "telegram" {
		return errors.New("-results-to must be herdr, telegram or none")
	}
	if r.Agent != nil {
		if r.RunsIn == "chat" {
			return errors.New("omit -agent, -model and -effort for -runs-in chat")
		}
		if err := r.Agent.Require(agent.Bot); err != nil {
			return fmt.Errorf("-%w", err)
		}
	}
	return nil
}

func set[T any](dst, flag *T) {
	if flag != nil {
		*dst = *flag
	}
}

func (r *Rule) apply(c Change, profile agent.Profile) error {
	old := *r
	set(&r.Name, c.Name)
	set(&r.Prompt, c.Prompt)
	set(&r.Enabled, c.Enabled)
	set(&r.RunsIn, c.RunsIn)
	set(&r.ResultsTo, c.ResultsTo)
	set(&r.Item, c.Item)
	if c.Trigger != nil || c.Once != nil || c.By != nil || c.On != nil {
		t, err := c.trigger()
		if err != nil {
			return err
		}
		r.Trigger = t
	}
	if r.Trigger.Schedule == "" {
		if c.Precheck != nil {
			return errPrecheck
		}
		r.Precheck = ""
	}
	set(&r.Precheck, c.Precheck)
	if c.Agent != nil && *c.Agent == "" {
		if c.Model != nil && *c.Model != "" || c.Effort != nil && *c.Effort != "" {
			return errors.New("omit -model and -effort to follow the bot's agent")
		}
		r.Agent = nil
	} else if c.Agent != nil || c.Model != nil || c.Effort != nil {
		if r.Agent != nil {
			profile = *r.Agent
		}
		profile = bot.Profile(profile, c.Agent, c.Model, c.Effort)
		r.Agent = &profile
	} else if r.RunsIn == "chat" {
		r.Agent = nil
	}
	if r.Since.IsZero() || !old.Enabled && r.Enabled || !old.Trigger.Equal(r.Trigger) {
		r.Since = time.Now()
	}
	return r.check()
}
