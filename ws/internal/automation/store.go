package automation

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
)

const file = "automations.json"

func List(b bot.Bot) ([]Rule, error) {
	path := filepath.Join(b.Home, file)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Rule
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if rows == nil {
		return nil, fmt.Errorf("%s: expected an array of rules", path)
	}
	seen := make(map[string]bool)
	rules := make([]Rule, len(rows))
	for i, entry := range rows {
		if entry.ID == "" || seen[entry.ID] || entry.Since.IsZero() || entry.Enabled == nil {
			return nil, fmt.Errorf("%s: rule %d needs a unique id, since and enabled", path, i+1)
		}
		seen[entry.ID] = true
		entry.Rule.Enabled = *entry.Enabled
		if err := entry.check(); err != nil {
			return nil, fmt.Errorf("%s: rule %d (%s): %w", path, i+1, entry.ID, err)
		}
		rules[i] = entry.Rule
	}
	return rules, nil
}

func index(rules []Rule, id string) (int, error) {
	for i := range rules {
		if rules[i].ID == id {
			return i, nil
		}
	}
	return -1, fmt.Errorf("automation %q: %w", id, os.ErrNotExist)
}

func Show(b bot.Bot, id string) (Rule, error) {
	rules, err := List(b)
	if err != nil {
		return Rule{}, err
	}
	i, err := index(rules, id)
	if err != nil {
		return Rule{}, err
	}
	return rules[i], nil
}

func write(ctx context.Context, b bot.Bot, change func([]Rule, agent.Profile) error) error {
	lock, err := b.Lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := bot.Load(filepath.Dir(filepath.Dir(b.Home)), b.Slug)
	if err != nil {
		return err
	}
	if current.ID != b.ID {
		return fmt.Errorf("bot %q no longer has UUID %s", b.Slug, b.ID)
	}
	if b.Guard != nil {
		if err := b.Guard.Check(current); err != nil {
			return err
		}
	}
	rules, err := List(current)
	if err != nil {
		return err
	}
	return change(rules, current.Agent)
}

// ResumeError follows a committed rule change.
type ResumeError struct{ error }

func save(ctx context.Context, b bot.Bot, rules []Rule, old, next Rule) error {
	if next.Item != 0 && next.Item != old.Item {
		if _, err := botitem.Show(filepath.Dir(filepath.Dir(b.Home)), b.ID, next.Item); err != nil {
			return err
		}
	}
	if err := b.WriteJSON(file, rules); err != nil {
		return err
	}
	if old.Item != 0 && (old.Item != next.Item || old.Trigger.Once && (!next.Trigger.Once || !next.Enabled)) {
		if err := botitem.Resume(ctx, b, old.Item, old.ID); err != nil {
			return &ResumeError{err}
		}
	}
	return nil
}

func Add(ctx context.Context, b bot.Bot, c Change) (Rule, error) {
	r := Rule{ID: "a_" + rand.Text(), Enabled: true, RunsIn: "new", ResultsTo: "herdr"}
	err := write(ctx, b, func(rules []Rule, profile agent.Profile) error {
		if err := r.apply(c, profile); err != nil {
			return bot.ArgumentError(err.Error())
		}
		return save(ctx, b, append(rules, r), Rule{}, r)
	})
	return r, err
}

func Edit(ctx context.Context, b bot.Bot, id string, c Change) (Rule, error) {
	var r Rule
	err := write(ctx, b, func(rules []Rule, profile agent.Profile) error {
		i, err := index(rules, id)
		if err != nil {
			return err
		}
		old := rules[i]
		r = old
		if err := r.apply(c, profile); err != nil {
			return bot.ArgumentError(err.Error())
		}
		rules[i] = r
		return save(ctx, b, rules, old, r)
	})
	return r, err
}

func Remove(ctx context.Context, b bot.Bot, id string) error {
	return write(ctx, b, func(rules []Rule, _ agent.Profile) error {
		i, err := index(rules, id)
		if err != nil {
			return err
		}
		old := rules[i]
		return save(ctx, b, slices.Delete(rules, i, i+1), old, Rule{})
	})
}

func (r Rule) Wakes(n int) bool { return r.Enabled && r.Trigger.Once && r.Item == n }

func ResumeOrphan(ctx context.Context, b bot.Bot, n int, wake string) error {
	return write(ctx, b, func(rules []Rule, _ agent.Profile) error {
		if i, err := index(rules, wake); err == nil && rules[i].Wakes(n) {
			return nil
		}
		return botitem.Resume(ctx, b, n, wake)
	})
}

func CancelClosed(ctx context.Context, b bot.Bot, n int) ([]string, error) {
	var active []string
	_, err := botitem.Update(ctx, b, n, func(i *botitem.Item) error {
		if i.Closed() {
			var err error
			if active, err = CancelOnce(b, n); err != nil {
				return err
			}
		}
		return botitem.ErrUnchanged
	})
	return active, err
}

// CancelOnce runs under the closing item's write.lock and items.lock.
func CancelOnce(b bot.Bot, n int) ([]string, error) {
	rules, err := List(b)
	if err != nil {
		return nil, err
	}
	var active []string
	count := len(rules)
	rules = slices.DeleteFunc(rules, func(r Rule) bool {
		if r.Item != n || !r.Trigger.Once {
			return false
		}
		if r.Enabled {
			active = append(active, r.ID)
		}
		return true
	})
	if len(rules) != count {
		err = b.WriteJSON(file, rules)
	}
	return active, err
}

func (r Rule) matches(snapshot Rule) bool {
	return snapshot.Trigger.Once && r.Since.Equal(snapshot.Since) && r.Trigger.Equal(snapshot.Trigger)
}

// FinishOnce removes an accepted rule or disables a failed one.
func FinishOnce(ctx context.Context, b bot.Bot, snapshot Rule, accepted bool) error {
	return write(ctx, b, func(rules []Rule, _ agent.Profile) error {
		i, err := index(rules, snapshot.ID)
		if err != nil || !rules[i].matches(snapshot) || !accepted && !rules[i].Enabled {
			return nil
		}
		old := rules[i]
		if accepted {
			rules = slices.Delete(rules, i, i+1)
		} else {
			rules[i].Enabled = false
		}
		return save(ctx, b, rules, old, Rule{})
	})
}
