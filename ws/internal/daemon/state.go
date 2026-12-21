package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/source/herdr"
	"herdr-tools/ws/internal/source/telegram"
	"herdr-tools/ws/internal/tidyup"
)

type state struct {
	botjournal.Snapshot
	Tidy       tidyup.State            `json:"tidy,omitzero"`
	Ready      map[string]bool         `json:"ready"`
	Default    string                  `json:"default"`
	Introduced bool                    `json:"introduced"`
	NextRun    int                     `json:"nextRun"`
	Opening    map[string]time.Time    `json:"opening,omitempty"`
	LastTurn   map[string]time.Time    `json:"lastTurn"`
	Alerts     map[string]time.Time    `json:"alerts"`
	LastSlot   map[string]time.Time    `json:"lastSlot"`
	Seen       map[string]time.Time    `json:"seen"`
	LastState  map[string]herdr.State  `json:"lastState"`
	PR         map[string]prPoll       `json:"pr,omitempty"`
	Telegram   telegram.State          `json:"telegram,omitzero"`
	Groups     map[string]processGroup `json:"groups,omitempty"`
}

type home struct {
	access                  agent.Diagnosis
	profile                 agent.Profile
	probing, wake           bool
	retryProbe              time.Time
	sides                   map[agent.Profile]*sideAccess
	chats                   map[string]*chatSlot
	generation              int
	view                    botView
	busy, recovered, active bool
	inboxDown               bool
	ctx                     context.Context
	cancel                  context.CancelCauseFunc
	cleaned                 time.Time
	pending                 []herdr.Update
	slots, changes          int
	attempts                map[string]*attempt
	parked                  *night
	telegram                *telegramPoll
	sending                 *outgoing
	feedback                *feedback
}

type attempt struct {
	returned time.Time
	failure  string
	refused  bool
}

// A batch belongs to one UUID. Only one worker executes its ordered writes.
type batch struct {
	Config
	bot.Bot
	night    *night
	chars    int
	latest   time.Time
	s        state
	raw      []byte
	rules    []automation.Rule
	items    []botitem.Item
	poll     []string
	runs     []botrun.Run
	outbound *botrun.Run
	signals  []func(context.Context, telegram.Client)
	end      botjournal.Position
	err      error
	changed  string
	skip     bool
	consumed int
	replayed bool
	now      time.Time
	terms    map[string]hcx.Terminal
	h        *home
	steps    []func(context.Context) error
	launch   []*chatTurn
	allowed  bool
	probe    bool
	sides    []agent.Profile // agents of separate chats to probe
	again    bool
	opened   hcx.Terminal
	replaced string
	cards    map[string]bool
	fetching string
	fetched  bool
	report   limits.Report
}

func (d *server) limitPath(key string) string {
	return filepath.Join(d.Root, "state", "limits-"+key+".json")
}

func (d *server) loadLimits() {
	for _, spec := range agent.Registry {
		if _, ok := limits.ForBot(spec.Key); !ok {
			continue
		}
		path := d.limitPath(spec.Key)
		data, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				d.warn(err)
			}
			continue
		}
		var limit botrun.Limit
		if err := json.Unmarshal(data, &limit); err != nil {
			d.warn(fmt.Errorf("%s: %w", path, err))
			continue
		}
		d.limits[spec.Key] = limit
	}
}

func (d *server) syncLimits() {
	for key := range d.saveLimit {
		data, err := json.Marshal(d.limits[key])
		if err == nil {
			err = records.Write(d.Root, d.limitPath(key), data)
		}
		if err == nil {
			delete(d.saveLimit, key)
		} else {
			d.warn(err)
		}
	}
}

func (d *server) read() []*batch {
	c := d.Config
	if d.zonePath != "" {
		file, err := os.Stat(d.zonePath)
		if err == nil && (d.zoneFile == nil || !os.SameFile(file, d.zoneFile) || file.ModTime() != d.zoneFile.ModTime()) {
			var data []byte
			if data, err = os.ReadFile(d.zonePath); err == nil {
				d.zone, err = time.LoadLocationFromTZData("Local", data)
				d.zoneFile = file
			}
		}
		d.warn(err)
		if zone := d.zone; zone != nil {
			c.Now = func() time.Time { return d.Now().In(zone) }
		}
	}
	bots, listErr := bot.List(c.Root)
	// Create and Save both publish by rename, changing the directory mtime.
	var at time.Time
	info, err := os.Stat(filepath.Join(c.Root, "state/runs"))
	if err == nil {
		at = info.ModTime()
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err == nil && (d.group == nil || !d.runsAt.Equal(at)) {
		var runs []botrun.Run
		if runs, err = botrun.List(c.Root); err == nil {
			d.group = map[string][]botrun.Run{}
			for _, r := range runs {
				d.group[r.Bot] = append(d.group[r.Bot], r)
			}
			d.runsAt = at
		}
	}
	var items []botitem.Item
	if err == nil {
		items, err = botitem.List(c.Root, "", true)
	}
	var rows []*batch
	if listErr != nil {
		// An unreadable bot.json can hide a UUID before its first batch.
		dirs, err := os.ReadDir(filepath.Join(c.Root, "state/bots"))
		c.warn(err)
		if d.cold == nil {
			d.cold = map[string][]herdr.Update{}
		}
		for _, dir := range dirs {
			id := dir.Name()
			if dir.IsDir() && len(id) == 36 && d.homes[id] == nil && !slices.ContainsFunc(bots, func(b bot.Bot) bool { return b.ID == id }) {
				d.cold[id] = append(d.cold[id], d.updates...)
			}
		}
		for id, h := range d.homes {
			if slices.ContainsFunc(bots, func(b bot.Bot) bool { return b.ID == id }) {
				continue
			}
			b, err := bot.Load(c.Root, h.view.Slug)
			if !errors.Is(err, os.ErrNotExist) && (err != nil || b.ID == id) {
				rows = append(rows, &batch{Config: c, Bot: bot.Bot{Info: h.view.Info}, err: listErr})
			}
		}
		if len(rows) == 0 {
			c.warn(listErr)
		}
	}
	for _, b := range bots {
		p := &batch{Config: c, Bot: b, err: err}
		// The first snapshot can race startup recovery.
		if _, e := os.Stat(filepath.Join(b.State, "pending")); !errors.Is(e, os.ErrNotExist) {
			p.err = errors.Join(p.err, c.cleanBot(context.Background(), b.Paths))
		}
		if p.err == nil {
			p.runs, p.items = d.group[b.ID], []botitem.Item{}
			for _, i := range items {
				if i.Bot == b.ID {
					p.items = append(p.items, i)
				}
			}
			p.err = p.load()
		}
		if p.err == nil {
			rows = append(rows, p)
			continue
		}
		if errors.As(p.err, new(*os.PathError)) {
			p.err = fmt.Errorf("Check read access: %w", p.err)
		} else {
			p.err = fmt.Errorf("Repair the file or restore it from a backup: %w", p.err)
		}
		rows = append(rows, p)
	}
	return rows
}

// ChatState reads the last checkpoint without replaying or writing the journal.
func ChatState(b bot.Bot) (main botjournal.Conversation, busy bool, err error) {
	p := batch{Bot: b}
	if err = p.loadState(); err != nil {
		return
	}
	for _, chat := range p.s.Conversations {
		if chat.Status == "running" || chat.EditsPending {
			busy = true
		}
	}
	return p.s.Conversations[p.s.MainConversation], busy || len(p.s.Groups) != 0, nil
}

func (p *batch) loadState() error {
	p.s = state{NextRun: 1, Ready: map[string]bool{}, LastTurn: map[string]time.Time{}, Alerts: map[string]time.Time{},
		Opening: map[string]time.Time{}, LastSlot: map[string]time.Time{}, Seen: map[string]time.Time{}}
	path := filepath.Join(p.State, "state.json")
	raw, err := os.ReadFile(path)
	if err == nil {
		p.raw = raw
		if err := json.Unmarshal(raw, &p.s); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (p *batch) load() error {
	if err := p.loadState(); err != nil {
		return err
	}
	var err error
	p.rules, err = automation.List(p.Bot)
	if err != nil {
		return err
	}
	memory, err := tidyup.Measure(filepath.Join(p.Home, "MEMORY.md"))
	if err != nil {
		return err
	}
	p.chars = memory.Chars
	p.latest, p.s.Tidy.NextAt = p.Tidy.Slots(p.Now())
	p.end, err = botjournal.Scan(p.State, p.s.Journal, func(error) {}, func(botjournal.Event, botjournal.Position) {})
	return err
}

func (p *batch) currentBot() (bot.Bot, error) {
	b, err := bot.Load(p.Root, p.Slug)
	if err == nil && b.ID != p.ID {
		return b, fmt.Errorf("bot %q no longer has UUID %s", p.Slug, p.ID)
	}
	return b, err
}

func (p *batch) current() error {
	_, err := p.currentBot()
	return err
}

func (p *batch) checkpoint(ctx context.Context) error {
	data, err := json.Marshal(p.s)
	if err != nil || bytes.Equal(data, p.raw) {
		return err
	}
	lock, err := p.Lock(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	defer lock.Close()
	b, err := p.currentBot()
	if err != nil {
		return err
	}
	// The chat writer may have advanced the journal while this batch ran.
	current, err := os.ReadFile(filepath.Join(p.State, "state.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !bytes.Equal(current, p.raw) {
		return p.changedInput("state.json")
	}
	if p.s.syncTelegram(b.Telegram) {
		data, err = json.Marshal(p.s)
		if err != nil {
			return err
		}
	}
	p.raw = data
	return records.Replace(filepath.Join(p.State, "state.json"), data)
}

func (p *batch) execute(ctx context.Context) error {
	for _, step := range p.steps {
		if err := step(ctx); err != nil {
			if err == errChanged {
				p.err, p.again = err, true
				return nil
			}
			return err
		}
	}
	return nil
}
