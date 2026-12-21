package daemon

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/source/herdr"
)

func (d *server) plan(rows []*batch) []*batch {
	d.syncLimits()
	for ref, poll := range d.prs {
		if poll != nil && d.Now().Sub(poll.At) >= time.Minute {
			delete(d.prs, ref)
		}
	}
	cards := make(map[string]bool, len(d.cards))
	for _, c := range d.cards {
		cards[c.ID] = c.Read
	}
	homes := map[string]*home{}
	active := 0
	for _, p := range rows {
		h := d.homes[p.ID]
		if h == nil {
			h = &home{chats: map[string]*chatSlot{}, sides: map[agent.Profile]*sideAccess{}, attempts: map[string]*attempt{}, pending: d.cold[p.ID]}
			delete(d.cold, p.ID)
			if len(d.updates) == 0 && d.terms != nil {
				h.pending = append(h.pending, herdr.Update{Terminals: d.terms})
			}
		}
		h.pending = append(h.pending, d.updates...)
		homes[p.ID], p.h = h, h
		p.now, p.terms, p.cards = p.Now(), d.terms, cards
		if !p.skip && !h.busy && p.err == nil {
			h.slots = 0
			for _, r := range p.runs {
				if r.Automation != "" && r.Status == "running" {
					h.slots++
				}
			}
		}
		active += h.slots
		if p.err != nil {
			continue
		}
		if q := h.telegram; q != nil && !q.current(p.Telegram) {
			q.cancel()
			h.telegram = nil
		}
		if q := h.sending; q != nil && q.binding != p.Telegram.Binding {
			q.cancel()
			h.sending = nil
		}
		if q := h.feedback; q != nil && q.binding != p.Telegram.Binding {
			q.cancel()
			h.feedback = nil
		}
	}
	for id, h := range d.homes {
		if homes[id] == nil && h.parked != nil {
			h.parked.draft.Close()
		}
		if homes[id] == nil && h.feedback != nil {
			h.feedback.cancel()
		}
		if homes[id] == nil && h.sending != nil {
			h.sending.cancel()
		}
		if homes[id] == nil && h.telegram != nil {
			h.telegram.cancel()
		}
		if homes[id] == nil && h.cancel != nil {
			h.cancel(os.ErrNotExist)
		}
	}
	if n := d.night; n != nil && homes[n.run.Bot] == nil && n.cancel != nil {
		n.cancel()
		if n.draft != nil {
			d.night = nil
		}
	}
	d.homes, d.updates = homes, nil
	var work []*batch
	logged := map[string]bool{}
	for _, p := range rows {
		h := p.h
		if p.skip || h.busy {
			continue
		}
		if p.err != nil {
			h.active = false
			h.changes = 0
			if n := d.night; n != nil && n.run.Bot == p.ID && n.draft != nil {
				n.failure = p.err
				h.parked, d.night = n, nil
			}
			if message := p.err.Error(); h.view.Error != message && !logged[message] {
				d.warn(p.err)
				logged[message] = true
			}
			if h.view.ID == "" {
				h.view = (&batch{Bot: p.Bot}).view()
			}
			h.view.Error = p.err.Error()
			continue
		}
		if h.inboxDown && d.inboxErr == nil {
			h.recovered = false
		}
		h.inboxDown = d.inboxErr != nil
		if p.s.MainConversation == "" || p.s.Conversations[p.s.MainConversation].CurrentSegment.ID == "" || p.end != p.s.Journal {
			h.recovered = false
			h.busy, p.again = true, true
			h.view = p.view()
			p.steps = append(p.steps, p.recoverJournal)
			work = append(work, p)
			continue
		}
		p.checkAccess()
		p.checkSides()
		p.again = p.s.syncTelegram(p.Telegram)
		rules := map[string]*automation.Rule{}
		for _, a := range p.rules {
			rules[a.ID] = &a
		}
		items := map[int]botitem.Item{}
		for _, i := range p.items {
			items[i.N] = i
		}
		p.reconcileItems(items, rules)
		if len(p.steps) > 0 {
			p.again = true
		} else {
			p.deliveries()
			p.questions()
		}
		h.active = false
		p.journal(d)
		p.replayed = true
		p.snapshots()
		view := p.view()
		if h.changes >= 3 || h.parked != nil {
			view.Error = h.view.Error
		}
		h.view = view
		if h.inboxDown {
			h.view.Error = d.inboxErr.Error()
		}
		if p.applyTelegram() || !h.recovered && len(p.steps) != 0 {
			p.again = true
		}
		if !p.again {
			p.inputs(d)
		}
		p.steps = append(p.steps, p.checkpoint)
		if !p.again {
			before := h.slots
			if p.now.Sub(h.cleaned) >= 30*time.Second {
				p.cleanup(d.cards)
				h.cleaned = p.now
			}
			p.choose()
			if !p.again {
				p.pick(d, active, items, rules)
			}
			active += h.slots - before
			// Retry a reviewed copy after normal work, outside the shared queue.
			if n := h.parked; n != nil && n.input == nil && !p.again {
				h.parked = nil
				p.applyDraft(n)
				p.steps = append(p.steps, p.checkpoint)
			}
		}
		h.busy = true
		work = append(work, p)
	}
	d.pickNight(work)
	return work
}

func (d *server) finish(p *batch, err error) bool {
	h := p.h
	delete(d.fetching, p.fetching)
	if key := p.fetching; p.fetched {
		d.limits[key] = d.limits[key].Update(d.Now(), p.report)
		d.saveLimit[key] = true
		d.syncLimits()
	}
	if n := p.night; n != nil && (n.draft != nil || err != nil || d.homes[p.ID] != h) {
		if n.draft != nil && !n.finished && d.homes[p.ID] == h {
			n.failure, h.parked = err, n
		}
		if d.night == n {
			d.night = nil
		}
	}
	if d.homes[p.ID] != h {
		return false
	}
	h.busy, h.recovered = false, err == nil && p.err == nil && (h.recovered || p.replayed)
	if p.err == errChanged {
		h.changes++
		if h.changes >= 3 {
			h.view.Error = "Queue waiting for stable inputs: " + p.changed
		}
	} else {
		if h.changes >= 3 && !h.inboxDown {
			h.view.Error = ""
		}
		h.changes = 0
	}
	if err != nil {
		d.warn(err)
		h.active = false
		h.view.Error = err.Error()
		return false
	}
	h.pending = slices.Delete(h.pending, 0, p.consumed)
	if p.replaced != "" || p.opened.Address != "" && d.terms[p.opened.Address].Address == "" {
		d.terms = maps.Clone(d.terms)
		delete(d.terms, p.replaced)
		if p.opened.Address != "" {
			d.terms[p.opened.Address] = p.opened
		}
	}
	if p.err == nil {
		for _, t := range p.launch {
			slot := h.slot(t.address.Conversation)
			t.conversation = p.s.Conversations[t.address.Conversation]
			slot.turn = t
			h.active = true
		}
	}
	wake := h.wake
	h.wake = false
	return wake || h.changes < 3 && (p.again || len(h.pending) > 0 && p.terms != nil)
}

func mark(id string, since time.Time) string {
	return id + ":" + since.UTC().Format(time.RFC3339Nano)
}

func (p *batch) recordEvents() {
	s := &p.s
	last := s.LastState
	for k, at := range s.Seen {
		if p.now.Sub(at) > 14*24*time.Hour {
			delete(s.Seen, k)
		}
	}
	for addr := range s.LastTurn {
		if p.terms[addr].Address == "" {
			delete(s.LastTurn, addr)
		}
	}
	var matches []herdr.Candidate
	stopped := map[string]uint64{}
	for _, u := range p.h.pending {
		var events []herdr.Candidate
		prev := s.LastState
		s.LastState, events = u.Reconcile(s.LastState)
		p.blocked(u, prev)
		if u.Type == "turn" || u.Address == "" {
			for addr, t := range u.Terminals {
				end := s.LastState[addr]
				if t.Labels["herdr.bot.worker"] == p.ID && end.Turn > prev[addr].Turn &&
					(end.Status == "done" || end.Status == "idle" || end.Status == "error") {
					stopped[addr] = end.Turn
				}
			}
		}
		matches = append(matches, events...)
	}
	p.workerStops(stopped)
	for addr, prev := range last {
		t := p.terms[addr]
		if t.Turn != prev.Turn && t.Labels["herdr.bot.worker"] == p.ID {
			s.LastTurn[addr] = p.now
		}
	}
	for _, a := range p.rules {
		key := mark(a.ID, a.Since)
		q := botrun.Request{Bot: p.ID, Conversation: p.s.MainConversation, Rule: &a, Now: p.now, Profile: p.Agent}
		for _, c := range matches {
			if c.StatusMS != 0 && c.StatusMS < a.Since.UnixMilli() || !a.Trigger.Match(c.Event, c.App, c.CWD) {
				continue
			}
			k := key + ":" + c.Key
			_, q.Seen = s.Seen[k]
			q.Descendant, q.Runs = c.Ancestor != "", p.runs
			q.Event = botrun.Event{Key: c.Key, Text: fmt.Sprintf("%s %s\n%s", c.Address, c.CWD, c.App)}
			if r := q.Queue().Run; r.ID != "" {
				p.create(r)
				s.Seen[k] = p.now
			}
		}
	}
	p.consumed = len(p.h.pending)
}

func (p *batch) workerStops(stopped map[string]uint64) {
	queued := map[string]bool{}
	for _, r := range p.runs {
		if r.WorkerStop() {
			queued[r.WorkID] = true
		}
	}
	for _, r := range p.runs {
		if r.RunsIn != "worker" || r.WorkerWarned || r.SendingAt.IsZero() {
			continue
		}
		if !queued[r.ID] {
			ended := r.Status == "running" && (!r.WorkerSent || stopped[r.Worker] > r.WorkerTurn) && r.MatchesWorkerAgent(p.terms[r.Worker])
			if !ended && r.Reason != "exited" {
				continue
			}
			job := r.WorkerNotice(p.now)
			job.Agent = p.Agent
			p.create(job)
		}
		// Persist before checkpointing, even if only the job survived a restart.
		p.again = true
		p.steps = append(p.steps, func(ctx context.Context) error {
			return r.MarkWorkerWarned(context.WithoutCancel(ctx), p.Bot)
		})
	}
}

func (p *batch) inputs(d *server) {
	s := &p.s
	if p.latest.After(s.Tidy.LastSlot) {
		r := botrun.Request{Bot: p.ID, Now: p.now, Job: "tidy", Profile: p.Agent, Slot: p.latest}.Queue().Run
		if p.Paused && r.Reason == "" {
			r.Reason = "paused"
		}
		p.create(r)
		s.Tidy.LastSlot = p.latest
	}
	if p.terms != nil {
		p.recordEvents()
	}
	main := s.Conversations[s.MainConversation]
	if p.allowed && p.Setup == "pending" && !s.Introduced && (main.StartOutcome == "" || main.StartOutcome == "queued") {
		start := botrun.Request{Bot: p.ID, Conversation: main.ID, Now: p.now, Profile: p.Agent, Job: "start"}.Queue().Run
		if slices.ContainsFunc(p.runs, func(r botrun.Run) bool { return r.Source == "owner" && r.Conversation == main.ID && r.EndedAt.IsZero() }) {
			main.StartOutcome = "superseded"
		} else if main.StartRun != start.ID {
			if !slices.ContainsFunc(p.runs, func(r botrun.Run) bool { return r.ID == start.ID }) {
				p.create(start)
			}
			main.StartRun, main.StartOutcome = start.ID, "queued"
		}
		s.Conversations[main.ID] = main
	}
	lastPR := s.PR
	s.PR = map[string]prPoll{}
	for _, a := range p.rules {
		key := mark(a.ID, a.Since)
		q := botrun.Request{Bot: p.ID, Conversation: p.s.MainConversation, Rule: &a, Now: p.now, Profile: p.Agent, LastSlot: s.LastSlot[key], Runs: p.runs}
		if a.Enabled && a.Trigger.PR != "" {
			if p.allowed {
				p.watchPR(d, q, lastPR[a.ID])
			}
			if last := s.PR[a.ID]; last.At.Before(a.Since) || p.now.Sub(last.At) >= time.Minute {
				continue
			}
			q.Runs = p.runs
		}
		if r := q.Queue().Run; r.ID != "" {
			if last, ok := s.PR[a.ID]; ok && !last.At.Before(a.Since) {
				r.Event.Text = last.event().Text
			}
			p.create(r)
			s.LastSlot[key] = r.Slot
		}
	}
}

func (p *batch) create(r botrun.Run) {
	p.runs = append(p.runs, r)
	p.again = true
	p.steps = append(p.steps, func(ctx context.Context) error {
		_, err := botrun.Create(context.WithoutCancel(ctx), p.Bot, r)
		return err
	})
}

func (p *batch) reconcileItems(items map[int]botitem.Item, rules map[string]*automation.Rule) {
	for _, r := range p.runs {
		i := items[r.Item]
		if r.OwnerEvent != nil && r.Status == "queued" && !i.HasEvent(*r.OwnerEvent) {
			p.steps = append(p.steps, func(ctx context.Context) error { return p.recoverOwner(ctx, r) })
		}
		if i.Waiting.Wake == r.ID && !r.WaitsFor(rules[r.Automation]) {
			p.steps = append(p.steps, func(ctx context.Context) error { return p.syncWait(ctx, r) })
		}
	}
	for _, a := range p.rules {
		if a.Trigger.Once && items[a.Item].Closed() {
			p.steps = append(p.steps, func(ctx context.Context) error {
				_, err := automation.CancelClosed(ctx, p.Bot, a.Item)
				return err
			})
		}
	}
	for _, i := range p.items {
		wake := i.Waiting.Wake
		if i.Status == "waiting" && !strings.HasPrefix(wake, "r_") && (rules[wake] == nil || !rules[wake].Wakes(i.N)) {
			p.steps = append(p.steps, func(ctx context.Context) error {
				return automation.ResumeOrphan(ctx, p.Bot, i.N, wake)
			})
		}
	}
}

func (p *batch) chatGate(r botrun.Run, a *automation.Rule, i botitem.Item, limits map[string]botrun.Limit) botrun.Gate {
	c := p.s.Conversations[r.Conversation]
	seg := c.CurrentSegment
	profile := p.Agent
	if c.Dedicated || p.sideChat(c.ID) {
		profile = c.Profile
	}
	g := botrun.Gate{Now: p.now, Limits: limits, LastAlert: p.s.Alerts[r.Automation], Rule: a, History: p.runs, Profile: profile,
		Paused: p.Paused, ItemClosed: i.Closed(), ItemWorking: i.Status == "working", Ready: p.s.Ready[r.Agent.Agent],
		OtherAgent: r.Agent.Agent != p.Agent.Agent, Introduced: p.s.Introduced, Trusted: p.Trusted(), Segment: seg.ID, Session: seg.SessionID, PausedAt: c.PausedAt}
	// Native sessions do not move between agents.
	if want := r.Profile(profile).Agent; r.Status == "queued" && !r.Continuing() && seg.ID != "" && (seg.Agent != want || r.Fresh && r.Attempt == 0) {
		g.Segment, g.Session = bot.UUID(), ""
	}
	g.Lost = c.SessionLost() && g.Segment == seg.ID
	if p.Template != "" && r.Source == "job" && r.RunsIn == "new" && r.Automation != "" {
		g.Trial = true
	}
	if r.Continuing() {
		g.NewMessage = seg.LastNativeTurn != r.Interruption.Turn
	}
	if r.Source == "schedule" {
		g.LastSlot = p.s.LastSlot[mark(r.Automation, r.Since)]
		g.NewerSchedule = r.Continuing() && slices.ContainsFunc(p.runs, func(v botrun.Run) bool {
			return v.Source == "schedule" && v.Automation == r.Automation && v.Since.Equal(r.Since) && v.Slot.After(r.Slot) && v.CreatedAt.After(r.Interruption.At) && v.Status == "done" && v.Turn != ""
		})
	}
	return g
}

// choose applies the owner's pick once its message is next: in Home Chat to the
// bot, elsewhere to that chat alone. The following pass checks access to the
// new agent before it opens the turn.
func (p *batch) choose() {
	for _, id := range slices.Sorted(maps.Keys(p.s.Conversations)) {
		if c := p.s.Conversations[id]; !c.Dedicated && !p.h.busyChat(id) {
			p.chooseIn(c)
		}
	}
}

func (p *batch) chooseIn(c botjournal.Conversation) {
	lost, hold := c.SessionLost(), botrun.Hold(p.runs, c.ID, c.PausedAt)
	for _, r := range p.runs {
		if r.Conversation != c.ID || !r.EndedAt.IsZero() || r.RunsIn == "worker" {
			continue
		}
		if !hold.IsZero() && r.Held(false, hold) {
			continue
		}
		if r.Choice != nil && r.Status == "queued" {
			p.again = true
			p.steps = append(p.steps, func(ctx context.Context) error {
				ctx = context.WithoutCancel(ctx)
				return botrun.TakeChoice(ctx, p.Bot, r.ID, func(profile agent.Profile) error {
					if c.ID == p.s.MainConversation {
						_, err := p.Set(bot.Change{Agent: &profile.Agent, Model: &profile.Model, Effort: &profile.Effort})
						return err
					}
					return p.changeChat(ctx, func(q *batch) error { return q.selectAgent(ctx, c.ID, profile) })
				})
			})
			return
		}
		if r.Held(lost, hold) {
			continue
		}
		// An earlier message keeps the current agent while it can still run.
		if r.Status == "running" || p.access(c.ID).Code == "" && r.Due(p.now) && !(r.QueuedOnce() && (p.Paused || !p.s.Ready[r.Agent.Agent])) {
			return
		}
	}
}

func (p *batch) workerGate(r *botrun.Run, i botitem.Item) botrun.Gate {
	t := p.terms[r.Worker]
	if r.Worker == "" {
		for _, candidate := range p.terms {
			if r.MatchesLabels(candidate) {
				t = candidate
				break
			}
		}
	}
	if r.K == 0 {
		r.K = 1
		for _, prev := range p.runs {
			if prev.Item == r.Item {
				r.K = max(r.K, prev.K+1)
			}
		}
		for _, link := range i.Links {
			r.K = max(r.K, link.K+1)
		}
	}
	g := botrun.Gate{Now: p.now, History: p.runs, Profile: r.Agent, ItemClosed: i.Closed(), Terminal: t, OpeningAt: p.s.Opening[r.ID],
		StartError: p.attempt(r.ID).failure, WorkerBound: slices.Contains(i.Links, r.WorkerLink())}
	if r.Terminal != "" && !g.OpeningAt.IsZero() && t.Address == "" {
		g.StartError = r.ExitReason(t)
	}
	return g
}

func (p *batch) pick(server *server, active int, items map[int]botitem.Item, rules map[string]*automation.Rule) {
	for index, r := range p.runs {
		if !r.EndedAt.IsZero() || r.IsTidy() || r.DeliveryJob() || r.Status == "running" {
			continue
		}
		rule := rules[r.Automation]
		i := items[r.Item]
		var g botrun.Gate
		if r.RunsIn == "worker" {
			if !p.allowed || p.terms == nil || server.sourceErr != nil {
				continue
			}
			g = p.workerGate(&r, i)
		} else {
			if r.Conversation == "" || !p.ready(r) || p.h.busyChat(r.Conversation) || slices.ContainsFunc(p.launch, func(t *chatTurn) bool { return t.address.Conversation == r.Conversation }) {
				continue
			}
			g = p.chatGate(r, rule, i, server.limits)
			if rule != nil {
				if d := r.Rebuild(rule, g.Profile, p.Telegram, items[rule.Item].Status == "working"); len(d.Actions) != 0 {
					p.apply(d)
					return
				}
			}
			if g.Segment == "" && r.RunsIn == "new" {
				g.Segment = bot.UUID()
			}
			if r.Status == "waiting_limit" && g.NewMessage {
				r.Status = "queued"
			}
			g.Active, g.BotBusy = active, p.h.slots != 0
		}
		d := r.Admit(g)
		if slices.Contains(d.Actions, botrun.FetchLimits) {
			if server.fetching[r.Agent.Agent] {
				continue
			}
			p.requestLimit(server, r.Agent.Agent)
			return
		}
		if len(d.Actions) == 0 {
			if r.QueuedOnce() && !g.Ready {
				spec, _ := agent.Lookup(r.Agent.Agent)
				p.h.view.Waiting = append(p.h.view.Waiting, waitView{ID: r.ID, Number: r.Number, Name: r.AutomationName, Status: "not_ready", Agent: spec.Name})
			}
			continue
		}
		if d.Number == 0 {
			d.Number = p.s.NextRun
			p.s.NextRun++
		}
		if d.Automation != "" && d.Status == "running" {
			p.h.slots++
		}
		g.Limits = maps.Clone(g.Limits)
		p.decide(p.runs[index], d, func(now time.Time, runs []botrun.Run) botrun.Decision {
			g.Now, g.History = now, runs
			return r.Admit(g)
		})
		if slices.Contains(d.Actions, botrun.OpenProcess) {
			p.launch = append(p.launch, p.turn(d.Run, false, g.Limits))
		}
		return
	}
}
