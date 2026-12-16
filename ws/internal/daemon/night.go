package daemon

import (
	"cmp"
	"context"
	"maps"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/tidyup"
)

type night struct {
	run      botrun.Run
	limits   map[string]botrun.Limit
	input    *tidyup.Snapshot
	cancel   context.CancelFunc
	draft    *tidyup.Draft
	failure  error
	finished bool
}

func (p *batch) requestLimit(d *server, key string) {
	d.fetching[key], p.fetching = true, key
	p.again, p.h.active = true, true
	p.steps = append(p.steps, func(ctx context.Context) error {
		err := p.fetchLimits(ctx)
		p.fetched = err == nil
		return err
	})
}

func earlier(a, b botrun.Run) bool {
	if a.Slot.IsZero() != b.Slot.IsZero() {
		return a.Slot.IsZero()
	}
	return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) < 0
}

func (d *server) pickNight(work []*batch) {
	if d.night != nil {
		return
	}
	var p *batch
	var r botrun.Run
	for _, row := range work {
		if row.again || !row.allowed || row.h.parked != nil {
			continue
		}
		for _, job := range row.runs {
			if !job.IsTidy() {
				continue
			}
			if job.Status == "running" {
				return
			}
			if job.Status == "queued" && (p == nil || earlier(job, r)) {
				p, r = row, job
			}
		}
	}
	if p == nil {
		return
	}
	if r.Reason == "" {
		switch {
		case r.Missed(p.now):
			r.Reason = "missed"
		case p.Paused:
			r.Reason = "paused"
		case !r.Slot.IsZero() && (!p.Tidy.On || p.Tidy.Since.After(r.Slot)):
			r.Reason = "stale"
		}
	}
	if err := p.CheckTidy(); err != nil && r.Reason == "" {
		r.Reason = err.Error()
	}
	r.Number, r.Agent, r.StartedAt = p.s.NextRun, p.Agent, p.now
	p.s.NextRun++
	p.again = true
	result := tidyup.Result{Run: r.ID, StartedAt: r.StartedAt, Through: p.s.Tidy.Through}
	if r.Reason != "" {
		result.Status, result.Reason = "skipped", r.Reason
		p.recordNight(r, &result)
		p.steps = append(p.steps, p.checkpoint)
		return
	}
	r.Status, r.Tidy = "running", &result
	d.night = &night{run: r, limits: maps.Clone(d.limits)}
	p.night = d.night
	p.steps = append(p.steps, func(ctx context.Context) error { return botrun.Save(ctx, p.Bot, r) })
}

func staleLimit(b bot.Bot, reports map[string]botrun.Limit, now time.Time) string {
	for _, key := range []string{b.Agent.Agent, b.Tidy.Review.Agent} {
		if _, ok := limits.ForBot(key); ok && !now.Before(reports[key].Until) {
			return key
		}
	}
	return ""
}

// Only the two passes run independently of the bot's normal batch.
func (p *batch) prepareNight(ctx context.Context) tidyup.Draft {
	n := p.night
	if s := n.input; s != nil {
		s.Limits, n.input = n.limits, nil
		draft := tidyup.Prepare(ctx, *s)
		draft.StartedAt = n.run.StartedAt
		return draft
	}
	s := tidyup.Snapshot{Bot: p.Bot, Run: n.run.ID, Number: n.run.Number,
		Limits: n.limits, Through: n.run.Tidy.Through, Runs: p.runs}
	failed := func(err error) tidyup.Draft {
		r := *n.run.Tidy
		r.Status, r.Reason = "failed", err.Error()
		return tidyup.Draft{Result: r}
	}
	_, err := botjournal.Scan(p.State, botjournal.Position{}, p.warn, func(e botjournal.Event, pos botjournal.Position) {
		if end := p.s.Journal; pos.File > end.File || pos.File == end.File && pos.Offset >= end.Offset {
			return
		}
		s.Journal = append(s.Journal, tidyup.Row{Position: pos, Event: e})
	})
	if err != nil {
		return failed(err)
	}
	history, err := bothist.List(ctx, p.Paths, 0)
	if err != nil {
		return failed(err)
	}
	for _, e := range history {
		if e.Undo == "" || e.Time < s.Through.Undo.At.Unix() {
			continue
		}
		diff, err := bothist.Diff(ctx, p.Paths, e.ID)
		if err != nil {
			return failed(err)
		}
		s.Undos = append(s.Undos, tidyup.Undo{Entry: e, Changes: diff})
	}
	if staleLimit(p.Bot, n.limits, p.now) != "" && s.HasMaterial() {
		n.input = &s
		return tidyup.Draft{}
	}
	draft := tidyup.Prepare(ctx, s)
	draft.StartedAt = n.run.StartedAt
	return draft
}

func (p *batch) observeNight(d *server, r botrun.Run) {
	s := &p.s.Tidy
	if !p.h.recovered {
		if r.Slot.After(s.LastSlot) {
			s.LastSlot = r.Slot
		}
		if !r.EndedAt.IsZero() {
			p.apply(r.Replay(time.Time{}))
			if r.EndedAt.After(s.At) {
				s.Result = *r.Tidy
			}
		}
	}
	if r.Status != "running" {
		return
	}
	if n := p.h.parked; n != nil && n.run.ID == r.ID {
		if n.input == nil || d.night != nil {
			return
		}
		d.night, p.h.parked = n, nil
	}
	if n := d.night; n != nil && n.run.ID == r.ID {
		if n.draft == nil {
			return
		}
		if s := n.input; s != nil {
			if key := staleLimit(s.Bot, d.limits, p.now); key != "" {
				if !d.fetching[key] {
					p.requestLimit(d, key)
				}
				return
			}
			n.limits, n.draft, p.night, p.again = maps.Clone(d.limits), nil, n, true
			return
		}
		p.applyDraft(n)
		return
	}
	var result tidyup.Result
	p.steps = append(p.steps, func(ctx context.Context) error {
		var err error
		result, err = (tidyup.Draft{Result: *r.Tidy}).Recover(ctx, p.Paths)
		return err
	})
	p.recordNight(r, &result)
}

func (p *batch) applyDraft(n *night) {
	p.night = n
	r := n.run
	if n.draft.Status == "" {
		r.Tidy = &n.draft.Result
		p.steps = append(p.steps, func(ctx context.Context) error { return botrun.Save(ctx, p.Bot, r) })
	}
	p.steps = append(p.steps, func(ctx context.Context) error {
		if n.failure != nil && n.draft.Status == "" && n.draft.History == "" && p.now.Sub(r.StartedAt) >= 12*time.Hour {
			n.draft.Fail("Tidy-up expired after 12 hours: " + n.failure.Error())
		}
		_, err := n.draft.Apply(ctx)
		return err
	})
	p.recordNight(r, &n.draft.Result)
}

func (p *batch) recordNight(r botrun.Run, result *tidyup.Result) {
	p.again = true
	p.steps = append(p.steps, func(ctx context.Context) error {
		result.At = p.Now()
		r.Tidy, r.EndedAt, r.Reason, r.LimitNote = result, result.At, result.Reason, result.LimitNote
		switch result.Status {
		case "skipped":
			r.Status = "skipped"
		case "applied", "unchanged":
			r.Status = "done"
		default:
			r.Status = "error"
		}
		err := botrun.Save(ctx, p.Bot, r)
		if err == nil && p.night != nil {
			p.night.finished = true
		}
		return err
	}, func(ctx context.Context) error {
		p.s.Tidy.Result = *result
		if r.Status == "skipped" {
			return nil
		}
		return botrun.Deliver(ctx, p.Bot, r, p.warn)
	})
}
