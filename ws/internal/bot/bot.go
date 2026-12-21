// Package bot manages bot homes and their private state.
package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun/records"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/pathx"
	"herdr-tools/ws/internal/schedule"
	"herdr-tools/ws/internal/trash"
	"herdr-tools/ws/internal/uuid"
)

type Info struct {
	ID       string        `json:"id"`
	Slug     string        `json:"slug"`
	Name     string        `json:"name"`
	Agent    agent.Profile `json:"agent"`
	Paused   bool          `json:"paused"`
	Setup    string        `json:"setup"`
	Template string        `json:"template,omitempty"`
	// Project is the folder of a person's own chats. Such a bot has no memory,
	// automations, items or Telegram, and its home only keeps the chats' state.
	Project     string      `json:"project,omitempty"`
	Permissions Permissions `json:"permissions,omitempty"`
}

type Tidy struct {
	On     bool          `json:"on"`
	Since  time.Time     `json:"since"`
	Review agent.Profile `json:"review"`
}

func (t Tidy) Slots(now time.Time) (latest, next time.Time) {
	if t.On {
		s, _ := schedule.Parse("daily@03:00", now.Location())
		latest, _ = s.Latest(t.Since, now)
		next = s.Next(now)
	}
	return
}

type Consent string

const (
	TrustHome Consent = "trust"
	NoLaunch  Consent = "no-launch"
)

type Trust struct {
	Bot  string    `json:"bot"`
	Home string    `json:"home"`
	At   time.Time `json:"at"`
}

var ErrTrust = errors.New("confirm trust for this folder before starting")

func (b Bot) Trusted() bool {
	if b.Trust.Bot != b.ID || b.Trust.At.IsZero() {
		return false
	}
	path, err := pathx.Canonical(b.Dir())
	return err == nil && b.Trust.Home == path
}

func (b *Bot) grant() error {
	path, err := pathx.Canonical(b.Dir())
	if err != nil {
		return err
	}
	b.Trust = Trust{b.ID, path, time.Now().UTC()}
	return nil
}

// Guard checks a tool's authority against the current home under write.lock.
type Guard interface{ Check(Bot) error }

type Bot struct {
	Trust Trust `json:"trust,omitzero"`
	Guard Guard `json:"-"`
	Info
	Tidy          Tidy     `json:"tidy"`
	Telegram      Telegram `json:"telegram,omitzero"`
	bothist.Paths `json:"-"`

	ExpectedBinding string `json:"-"`
	TidyDisabled    bool   `json:"-"`
}

var ErrTelegramBinding = errors.New("The Telegram connection has changed.")

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,19}$`)

// ArgumentError distinguishes invalid input from a broken home.
type ArgumentError string

func (e ArgumentError) Error() string { return string(e) }

func UUID() string {
	return uuid.New()
}

func (b Bot) check(creating bool) error {
	if !slugPattern.MatchString(b.Slug) {
		return fmt.Errorf("invalid bot slug %q", b.Slug)
	}
	if strings.TrimSpace(b.Name) == "" {
		return errors.New("a bot needs a name")
	}
	if creating {
		if err := b.Agent.Require(agent.Bot); err != nil {
			return err
		}
	} else if err := b.Agent.Check(); err != nil {
		return err
	}
	if b.Setup != "pending" && b.Setup != "done" {
		return fmt.Errorf("invalid setup %q", b.Setup)
	}
	if b.Tidy.On {
		return b.CheckTidy()
	}
	if b.Tidy.Review != (agent.Profile{}) {
		if err := b.Tidy.Review.Check(); err != nil {
			return fmt.Errorf("review %w", err)
		}
	}
	return nil
}

// CheckTidy also applies to a manual run with the schedule off.
func (b Bot) CheckTidy() error {
	if err := b.Agent.Require(agent.Writer); err != nil {
		return err
	}
	if b.Tidy.Review.Agent == "" {
		return errors.New(agent.Reviewer.Reason())
	}
	if err := b.Tidy.Review.Require(agent.Reviewer); err != nil {
		return fmt.Errorf("review %w", err)
	}
	return nil
}

func (b Bot) TidyReason() string {
	if err := b.CheckTidy(); err != nil {
		return err.Error()
	}
	return ""
}

func New(ctx context.Context, root, slug, name, purpose string, profile agent.Profile, consent Consent) (Bot, error) {
	return Create(ctx, root, slug, purpose, Change{Name: &name, Agent: &profile.Agent, Model: &profile.Model, Effort: &profile.Effort}, Template{}, consent)
}

func (b Bot) lockHomes(ctx context.Context) (*os.File, error) {
	homes, err := os.Open(filepath.Dir(b.Home))
	if err != nil {
		return nil, err
	}
	if err := bothist.Flock(ctx, homes); err != nil {
		homes.Close()
		return nil, err
	}
	return homes, nil
}

func Create(ctx context.Context, root, slug, purpose string, c Change, t Template, consent Consent) (Bot, error) {
	if consent != TrustHome && consent != NoLaunch {
		return Bot{}, ArgumentError("choose trust or no launch")
	}
	b := Bot{Info: Info{ID: UUID(), Slug: slug, Setup: "pending", Template: t.ID}, Tidy: Tidy{On: true, Since: time.Now().Round(0)}}
	b.update(c)
	if err := b.check(true); err != nil {
		return Bot{}, ArgumentError(err.Error())
	}
	return b.create(ctx, root, purpose, t, consent)
}

func (b Bot) create(ctx context.Context, root, purpose string, t Template, consent Consent) (Bot, error) {
	b.Home = filepath.Join(root, "bots", b.Slug)
	b.State = filepath.Join(root, "state/bots", b.Slug+".new")
	if err := os.MkdirAll(filepath.Dir(b.Home), 0o700); err != nil {
		return Bot{}, err
	}
	homes, err := b.lockHomes(ctx)
	if err != nil {
		return Bot{}, err
	}
	defer homes.Close()
	// Only an interrupted creation owns both the staging directory and this name.
	if _, err := os.Stat(b.State); err == nil {
		if err := os.RemoveAll(b.Home); err != nil {
			return Bot{}, err
		}
		if err := os.RemoveAll(b.State); err != nil {
			return Bot{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Bot{}, err
	}
	if _, err := os.Lstat(b.Home); err == nil {
		return Bot{}, &os.PathError{Op: "mkdir", Path: b.Home, Err: os.ErrExist}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Bot{}, err
	}
	if err := os.MkdirAll(b.State, 0700); err != nil {
		return Bot{}, err
	}
	if err := os.Mkdir(b.Home, 0700); err != nil {
		os.Remove(b.State)
		return Bot{}, err
	}
	if consent == TrustHome {
		err = b.grant()
	}
	if err == nil {
		err = b.init(ctx, root, purpose, t)
	}
	if err == nil && b.Project == "" {
		_, err = bothist.Record(ctx, b.Paths, bothist.Source{Author: "owner"})
	}
	state := filepath.Join(root, "state/bots", b.ID)
	if err == nil {
		err = os.Rename(b.State, state)
	}
	if err != nil {
		os.RemoveAll(b.Home)
		os.RemoveAll(b.State)
		return Bot{}, err
	}
	b.State = state
	return b, nil
}

func (b Bot) init(ctx context.Context, root, purpose string, t Template) error {
	for _, dir := range []string{filepath.Join(root, "state/log"), filepath.Join(b.State, "journal")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	lock, err := b.Lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	if b.Project != "" {
		return errors.Join(b.WriteJSON("automations.json", json.RawMessage("[]")), b.save())
	}
	if err := b.memory(); err != nil {
		return err
	}
	if err := t.install(b, purpose); err != nil {
		return err
	}
	return b.save()
}

func (b Bot) save() error {
	return b.WriteJSON("bot.json", b)
}

// WriteJSON replaces a home file while the caller holds write.lock.
func (b Bot) WriteJSON(name string, value any) error {
	tmp, err := os.CreateTemp(b.Home, ".bot-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	err = enc.Encode(value)
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(tmp.Name(), filepath.Join(b.Home, name))
}

func (b Bot) read() (Bot, error) {
	data, err := os.ReadFile(filepath.Join(b.Home, "bot.json"))
	if err != nil {
		return Bot{}, err
	}
	current := Bot{Paths: b.Paths}
	if err := json.Unmarshal(data, &current); err != nil {
		return Bot{}, err
	}
	if current.Slug != b.Slug || current.ID == "" || b.ID != "" && current.ID != b.ID {
		return Bot{}, fmt.Errorf("bot.json does not match the home %q", b.Slug)
	}
	return current, nil
}

func Load(root, slug string) (Bot, error) {
	if !slugPattern.MatchString(slug) {
		return Bot{}, ArgumentError(fmt.Sprintf("invalid bot slug %q", slug))
	}
	b, err := (Bot{Info: Info{Slug: slug}, Paths: bothist.Paths{Home: filepath.Join(root, "bots", slug)}}).read()
	if err != nil {
		return Bot{}, err
	}
	b.State = filepath.Join(root, "state/bots", b.ID)
	if _, err := os.Stat(b.State); err != nil {
		return Bot{}, err
	}
	return b, b.check(false)
}

// List returns all readable homes alongside errors for damaged ones.
func List(root string) ([]Bot, error) {
	list := []Bot{}
	var problems []error
	dirs, err := os.ReadDir(filepath.Join(root, "bots"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() || !slugPattern.MatchString(d.Name()) {
			continue
		}
		b, err := Load(root, d.Name())
		if err == nil {
			list = append(list, b)
		} else if !errors.Is(err, os.ErrNotExist) {
			problems = append(problems, fmt.Errorf("bot %q: %w", d.Name(), err))
		}
	}
	return list, errors.Join(problems...)
}

func ByID(root, id string) (Bot, error) {
	list, err := List(root)
	if list == nil {
		return Bot{}, err
	}
	for _, b := range list {
		if b.ID == id {
			return b, nil
		}
	}
	return Bot{}, fmt.Errorf("bot %q: %w", id, os.ErrNotExist)
}

func (b Bot) Locked(fn func(Bot) error) error {
	return b.withLock(b.Lock, fn)
}

func (b Bot) withLock(acquire func(context.Context) (*os.File, error), fn func(Bot) error) error {
	if _, err := b.read(); err != nil {
		return err
	}
	lock, err := acquire(context.Background())
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := os.Stat(b.State); err != nil {
		return err
	}
	current, err := b.read()
	if err != nil {
		return err
	}
	if b.ExpectedBinding != "" && current.Telegram.Binding != b.ExpectedBinding {
		return ErrTelegramBinding
	}
	if b.Guard != nil {
		if err := b.Guard.Check(current); err != nil {
			return err
		}
	}
	return fn(current)
}

// Nil fields omit a setting from the change.
type Change struct {
	Name, Agent, Model, Effort, Setup      *string
	Paused, Tidy, TelegramTidy             *bool
	ReviewAgent, ReviewModel, ReviewEffort *string
}

func Profile(p agent.Profile, app, model, effort *string) agent.Profile {
	if app != nil && *app != p.Agent {
		p = agent.Profile{Agent: *app}
	}
	if model != nil && *model != p.Model {
		p.Model, p.Effort = *model, ""
	}
	if effort != nil {
		p.Effort = *effort
	}
	return p
}

func (b *Bot) update(c Change) {
	if c.Name != nil {
		b.Name = *c.Name
	}
	previous := b.Agent.Agent
	b.Agent = Profile(b.Agent, c.Agent, c.Model, c.Effort)
	if previous != b.Agent.Agent {
		s, _ := agent.Lookup(b.Agent.Agent)
		if previous == "" && s.Has(agent.Reviewer) {
			b.Tidy.Review = agent.Profile{Agent: b.Agent.Agent, Model: b.Agent.Model}
		}
		if c.Tidy == nil && (!s.Has(agent.Writer) || previous == "" && c.ReviewAgent == nil && !s.Has(agent.Reviewer)) {
			b.Tidy.On = false
		}
	}
	if c.Paused != nil {
		b.Paused = *c.Paused
	}
	if c.Setup != nil {
		b.Setup = *c.Setup
	}
	if c.Tidy != nil {
		if *c.Tidy && !b.Tidy.On {
			b.Tidy.Since = time.Now().Round(0)
		}
		b.Tidy.On = *c.Tidy
	}
	b.Tidy.Review = Profile(b.Tidy.Review, c.ReviewAgent, c.ReviewModel, c.ReviewEffort)
}

// ConfirmTrust records consent for a previously created home.
func (b Bot) ConfirmTrust() (Bot, error) {
	err := b.Locked(func(current Bot) error {
		b = current
		if err := b.grant(); err != nil {
			return err
		}
		return b.save()
	})
	return b, err
}

func (b Bot) Set(c Change) (Bot, error) {
	err := b.Locked(func(current Bot) error {
		b = current
		b.update(c)
		b.TidyDisabled = current.Tidy.On && !b.Tidy.On && c.Tidy == nil
		if c.TelegramTidy != nil {
			if b.Telegram.Owner == 0 {
				return ArgumentError("confirm the Telegram owner first")
			}
			b.Telegram.Tidy = *c.TelegramTidy
		}
		if err := b.check(true); err != nil {
			return ArgumentError(err.Error())
		}
		return b.save()
	})
	return b, err
}

var moveToTrash = trash.Move

// The rename commits removal and stops writers using the live UUID.
func (b Bot) Retire(id string) error {
	if id != b.ID {
		return errors.New("bot UUID does not match")
	}
	return b.withLock(b.LockState, func(b Bot) error {
		if err := os.WriteFile(filepath.Join(b.State, "removal"), []byte(b.Slug+"\n"+b.Telegram.Binding), 0600); err != nil {
			return err
		}
		return os.Rename(b.State, b.State+".removed")
	})
}

// FinishRemoval serializes retries with the original writer, including after a partial RemoveAll.
func FinishRemoval(ctx context.Context, root, id string, warn func(error), cleanup func(unread int) error) (string, error) {
	removed := filepath.Join(root, "state/bots", id+".removed")
	lock, err := (bothist.Paths{State: removed}).LockState(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	pending := filepath.Join(removed, "pending")
	if info, err := os.Lstat(pending); err == nil && info.IsDir() && info.Mode().Perm() != 0700 {
		if err := os.Chmod(pending, 0700); err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(filepath.Join(removed, "removal"))
	if errors.Is(err, os.ErrNotExist) {
		return id, os.RemoveAll(removed)
	}
	if err != nil {
		return "", err
	}
	slug, binding, _ := strings.Cut(string(data), "\n")
	b := Bot{Info: Info{Slug: slug}, Paths: bothist.Paths{Home: filepath.Join(root, "bots", slug), State: removed}}
	current, err := b.read()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if current.ID == id {
		if err := stopWork(ctx, removed, id); err != nil {
			return "", err
		}
		if current.Telegram.Binding == binding {
			if err := current.disconnect(ctx); err != nil {
				return "", err
			}
		}
		if err := moveToTrash(ctx, b.Home); err != nil {
			return "", err
		}
	}
	unread, err := records.RemoveBot(ctx, root, id, warn)
	if err != nil {
		return "", err
	}
	if err := cleanup(unread); err != nil {
		return "", err
	}
	return slug, os.RemoveAll(removed)
}

// Workers share this lock. Removal takes it exclusively after renaming the state directory.
func WorkLock(state string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(state, "work.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func stopWork(ctx context.Context, removed, id string) error {
	f, err := os.OpenFile(filepath.Join(removed, "work.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = bothist.Flock(ctx, f); err != nil {
		return err
	}
	hc := hcx.Client{}
	terms, err := hc.List(ctx)
	if err != nil {
		return err
	}
	for _, t := range terms {
		if (t.Labels["herdr.bot.worker"] == id || t.Labels["herdr.bot"] == id && t.Labels["herdr.bot.kind"] == "connect") && !strings.Contains(t.Address, "/") {
			if err = RemoveTerminal(ctx, hc, t); err != nil {
				if e, ok := errors.AsType[*hcx.Error](err); ok && e.Kind == "not_found" {
					continue
				}
				return err
			}
		}
	}
	return nil
}

func RemoveTerminal(ctx context.Context, hc hcx.Client, t hcx.Terminal) error {
	if t.State == "live" {
		if err := hc.Kill(ctx, t.Address); err != nil {
			return err
		}
	}
	return hc.Remove(ctx, t.Address)
}
