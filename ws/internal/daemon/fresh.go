package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
)

var errChanged = errors.New("bot inputs changed")

type reconsider func(time.Time, []botrun.Run) botrun.Decision

func sameJSON(a, b any) bool {
	left, errA := json.Marshal(a)
	right, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(left, right)
}

func (p *batch) changedInput(name string) error {
	p.changed = name
	return errChanged
}

func (p *batch) fresh(ctx context.Context, addr string, checkItems bool, commit func([]botrun.Run) error) error {
	if before := p.terms[addr]; before.Address != "" {
		t, err := p.HC.Get(ctx, addr)
		if err != nil {
			return err
		}
		if t.Address != addr || t.Turn != before.Turn || t.State != before.State || !reflect.DeepEqual(t.Status, before.Status) ||
			!maps.Equal(t.Labels, before.Labels) || !slices.Equal(t.Argv, before.Argv) {
			return p.changedInput("terminal " + addr)
		}
	}
	lock, err := p.Lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	b, err := p.currentBot()
	if err != nil {
		return err
	}
	q := batch{Config: p.Config, Bot: b}
	q.items, err = botitem.List(p.Root, p.ID, true)
	if err != nil {
		return err
	}
	if err := q.load(); err != nil {
		return err
	}
	switch {
	case !sameJSON(b, p.Bot):
		return p.changedInput("bot.json")
	case !bytes.Equal(p.raw, q.raw):
		return p.changedInput("state.json")
	case q.end != p.end:
		return p.changedInput("journal")
	case !sameJSON(q.rules, p.rules):
		return p.changedInput("automations.json")
	case checkItems && !sameJSON(q.items, p.items):
		return p.changedInput("items")
	}
	runs, err := botrun.List(p.Root)
	if err != nil {
		return err
	}
	runs = slices.DeleteFunc(runs, func(r botrun.Run) bool { return r.Bot != p.ID })
	if commit == nil && !slices.EqualFunc(runs, p.runs, func(a, b botrun.Run) bool { return a.ID == b.ID && a.Status == b.Status }) {
		return p.changedInput("runs")
	}
	if commit != nil {
		return commit(runs)
	}
	return nil
}

func (p *batch) confirm(ctx context.Context, addr string, expected botrun.Run, d botrun.Decision, again reconsider, save *botrun.Run) error {
	return p.fresh(ctx, addr, d.RunsIn != "worker" || d.Status != "done", func(runs []botrun.Run) error {
		i := slices.IndexFunc(runs, func(r botrun.Run) bool { return r.ID == expected.ID })
		if i < 0 || runs[i].Status != expected.Status || runs[i].Attempt != expected.Attempt || runs[i].Phase != expected.Phase || runs[i].Number != expected.Number || runs[i].Prompt != expected.Prompt || !runs[i].SendingAt.Equal(expected.SendingAt) {
			return p.changedInput("run " + expected.ID)
		}
		next := again(p.Now(), runs)
		if next.Status != d.Status || next.Reason != d.Reason || next.Prompt != d.Prompt || !slices.Equal(next.Actions, d.Actions) {
			return p.changedInput("decision for " + expected.ID)
		}
		if save != nil {
			if slices.Contains(d.Actions, botrun.OpenProcess) {
				return p.reserve(ctx, save, runs)
			}
			return save.SaveLocked(p.Root, p.Bot, runs)
		}
		return nil
	})
}
