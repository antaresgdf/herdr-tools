package daemon

import (
	"slices"
	"time"

	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/herdr"
)

func (p *batch) attempt(id string) *attempt {
	if p.h.attempts[id] == nil {
		p.h.attempts[id] = &attempt{}
	}
	return p.h.attempts[id]
}

func (s *state) observe(e botjournal.Event) {
	if e.Conversation == "" {
		return
	}
	s.NextRun = max(s.NextRun, e.Number+1)
	if e.Event == "accepted" && !s.Conversations[e.Conversation].Dedicated && (e.Kind == "start" || e.Origin == "owner") {
		s.Introduced = true
	}
	if e.Event == "final" && e.Status == "done" {
		s.Ready[e.Agent] = true
	}
}

func (p *batch) journal(server *server) {
	s := &p.s
	if s.Default != p.Agent.Agent {
		delete(s.Ready, p.Agent.Agent)
		s.Default = p.Agent.Agent
	}
	// Post and clear the report before closing the worker assignment.
	for _, r := range p.runs {
		if r.Source == "worker" && r.Report != nil {
			p.apply(r.AcceptReport())
		}
	}
	for _, r := range p.runs {
		s.NextRun = max(s.NextRun, r.Number+1)
		if r.Source == "worker" && r.Report != nil {
			continue
		}
		if r.DeliveryJob() {
			continue
		}
		if r.IsTidy() {
			p.observeNight(server, r)
			continue
		}
		if !p.h.recovered {
			key := mark(r.Automation, r.Since)
			if r.Slot.After(s.LastSlot[key]) {
				s.LastSlot[key] = r.Slot
			}
			if r.Event.Key != "" && p.now.Sub(r.CreatedAt) <= 14*24*time.Hour {
				s.Seen[key+":"+r.Event.Key] = r.CreatedAt
			}
			p.apply(r.Replay(s.Alerts[r.Automation]))
		}
		if r.Reason == "precheck_error" && r.EndedAt.Sub(s.Alerts[r.Automation]) >= 24*time.Hour {
			s.Alerts[r.Automation] = r.EndedAt
		}
		if r.RunsIn != "worker" {
			if r.Status == "running" && r.Conversation != "" && p.ready(r) && !p.h.busyChat(r.Conversation) {
				p.launch = append(p.launch, p.turn(r, true, server.limits))
			}
			continue
		}
		if !r.EndedAt.IsZero() {
			delete(p.h.attempts, r.ID)
			delete(s.Opening, r.ID)
		}
		if p.terms == nil || server.sourceErr != nil {
			continue
		}
		if r.Status == "running" && status(p.terms[r.Worker]) == "working" || p.now.Sub(s.Opening[r.ID]) < 120*time.Second {
			p.h.active = true
		}
		if r.Status != "running" {
			continue
		}
		a := p.attempt(r.ID)
		t := p.terms[r.Terminal]
		unused := a.returned.IsZero() && s.LastTurn[r.Worker].IsZero() &&
			s.LastState[r.Worker].Status != "working" && !slices.ContainsFunc(p.h.pending, func(u herdr.Update) bool {
			return status(u.Terminals[r.Worker]) == "working"
		})
		observe := func(now time.Time, runs []botrun.Run) botrun.Decision {
			o := botrun.Observation{Now: now, Terminal: t, SendError: a.failure}
			if n := slices.IndexFunc(runs, func(v botrun.Run) bool { return v.Source == "worker" && v.WorkID == r.ID }); n >= 0 {
				o.ReportedAt = runs[n].CreatedAt
			}
			o.Recovered = p.allowed && unused && !slices.ContainsFunc(runs, func(v botrun.Run) bool { return v.WorkerStop() && v.WorkID == r.ID }) &&
				slices.ContainsFunc(p.items, func(i botitem.Item) bool { return i.N == r.Item && !i.Closed() })
			return r.Observe(o)
		}
		d := observe(p.now, p.runs)
		p.again = p.again || slices.Contains(d.Actions, botrun.SendIdle)
		p.decide(r, d, observe)
	}
	for id, c := range s.Conversations {
		if (c.EditsPending || s.Groups[id].ID != 0) && !p.h.busyChat(id) && c.Phase == "final" {
			// A continuation has no second message before its intent.
			if slices.ContainsFunc(p.runs, func(r botrun.Run) bool { return r.ID == c.Run && r.Status == "running" }) {
				continue
			}
			p.launch = append(p.launch, p.turn(botrun.Run{Bot: p.ID, Conversation: id, Segment: c.CurrentSegment.ID, ID: c.Run,
				Number: c.Number, Attempt: c.Attempt, MessageID: c.LastMessageID, Session: c.CurrentSegment.SessionID, Agent: c.Profile, Status: c.Status, Phase: "final"}, true, server.limits))
		}
	}
}
