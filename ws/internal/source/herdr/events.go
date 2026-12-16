// Package herdr tracks local hc terminals for the bots daemon.
package herdr

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"herdr-tools/ws/internal/hcx"
)

type State struct {
	Turn   uint64 `json:"turn"`
	Status string `json:"status"`
}

type Candidate struct {
	Key, Event, Address, App, CWD string
	Ancestor                      string // Bot UUID, if any.
	StatusMS                      int64
}

type Update struct {
	Terminals map[string]hcx.Terminal // Read-only, stable across updates.
	Type      string                  // snapshot, missed or the hc event type
	Address   string                  // Empty for a full snapshot.
	Err       error                   // Stream ended, awaiting a new snapshot.
	turn      State
}

func update(terms map[string]hcx.Terminal, e hcx.Event) (Update, bool) {
	if e.Method == "snapshot" || e.Method == "missed" {
		terms = make(map[string]hcx.Terminal, len(e.Terminals))
		for _, t := range e.Terminals {
			if !strings.Contains(t.Address, "/") {
				terms[t.Address] = t
			}
		}
		return Update{Terminals: terms, Type: e.Method}, true
	}
	if strings.Contains(e.Terminal, "/") {
		return Update{}, false
	}
	u := Update{Type: e.Type, Address: e.Terminal}
	t := terms[e.Terminal]
	switch e.Type {
	case "created", "restarted":
		t = e.Data
	case "labels":
		t.Labels = e.Data.Labels
	case "status":
		t.Status, t.StatusMS = e.Data.Status, e.Data.StatusMS
	case "turn":
		t.Turn = e.Data.Turn
		u.turn = State{e.Data.Turn, e.Data.State}
	case "lost":
		t.Status = nil
	case "finished":
		t.State, t.ExitCode, t.Status = "finished", e.Data.ExitCode, nil
	case "removed":
		u.Terminals = maps.Clone(terms)
		delete(u.Terminals, e.Terminal)
		return u, true
	default:
		return Update{}, false
	}
	u.Terminals = maps.Clone(terms)
	u.Terminals[e.Terminal] = t
	return u, true
}

// Reconcile returns the next lastState and candidates for one bot.
// A nil last establishes the baseline. Save the result after recording the runs.
func (u Update) Reconcile(last map[string]State) (map[string]State, []Candidate) {
	if u.Err != nil {
		return last, nil
	}
	var next map[string]State
	var events []Candidate
	observe := func(t hcx.Terminal, trigger bool) {
		s := State{Turn: t.Turn}
		if t.Status != nil {
			s.Status = t.Status.State
		}
		if u.Type == "turn" {
			s = u.turn
		}
		next[t.Address] = s
		if !trigger || s == last[t.Address] {
			return
		}
		if c, ok := u.candidate(t, s); ok {
			events = append(events, c)
		}
	}
	if u.Address == "" {
		next = make(map[string]State, len(u.Terminals))
		for _, address := range slices.Sorted(maps.Keys(u.Terminals)) {
			observe(u.Terminals[address], last != nil)
		}
	} else {
		next = maps.Clone(last)
		if next == nil {
			next = make(map[string]State)
		}
		if t, ok := u.Terminals[u.Address]; ok {
			observe(t, u.Type == "turn")
		} else {
			delete(next, u.Address)
		}
	}
	return next, events
}

func (u Update) candidate(t hcx.Terminal, s State) (Candidate, bool) {
	if s.Status != "done" && s.Status != "blocked" && s.Status != "error" {
		return Candidate{}, false
	}
	if t.Labels["herdr.bots"] == "daemon" || t.Labels["herdr.bot"] != "" {
		return Candidate{}, false
	}
	c := Candidate{
		Key:      fmt.Sprintf("herdr:%s:%d:%s", t.Address, s.Turn, s.Status),
		Event:    "herdr.agent_" + s.Status,
		Address:  t.Address,
		CWD:      t.CWD,
		StatusMS: t.StatusMS,
	}
	if t.Status != nil {
		c.App = t.Status.App
	}
	c.Ancestor = t.Labels["herdr.bot.worker"]
	for parent := t.Parent; parent != "" && c.Ancestor == ""; {
		p, ok := u.Terminals[parent]
		if !ok {
			return Candidate{}, false
		}
		c.Ancestor = cmp.Or(p.Labels["herdr.bot"], p.Labels["herdr.bot.worker"])
		parent = p.Parent
	}
	return c, true
}
