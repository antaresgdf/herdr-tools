package botrun

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
)

type Limit struct {
	Until   time.Time     `json:"until"`
	Reset   time.Time     `json:"reset,omitzero"`
	Note    string        `json:"note,omitempty"`
	Backoff time.Duration `json:"backoffNs,omitempty"`
}

func (l Limit) Update(now time.Time, report limits.Report) Limit {
	if report.Code != "" {
		pause := min(time.Hour, max(time.Minute, 2*l.Backoff))
		return Limit{Note: report.Code, Backoff: pause, Until: now.Add(max(pause, time.Duration(report.RetryAfter)*time.Second))}
	}
	out := Limit{Until: now.Add(5 * time.Minute)}
	for _, w := range report.Windows {
		if w.Scope != "" || w.Group != limits.GroupSession && w.Group != limits.GroupWeekly {
			continue
		}
		if w.ResetsAt != nil && w.ResetsAt.After(now) {
			if w.ResetsAt.Before(out.Until) {
				out.Until = *w.ResetsAt
			}
			if w.UsedPercent >= 90 && w.ResetsAt.After(out.Reset) {
				out.Reset = *w.ResetsAt
			}
		} else if w.UsedPercent >= 90 {
			out.Note = "unknown reset"
		}
	}
	return out
}

type Gate struct {
	Trusted                                      bool
	Segment                                      string
	Now, OpeningAt, LastAlert                    time.Time
	LastSlot                                     time.Time
	PausedAt                                     time.Time // the last stop or failure the owner has not answered
	Rule                                         *automation.Rule
	Profile                                      agent.Profile
	Paused, Ready, OtherAgent, Introduced, Trial bool
	Busy, BotBusy, ItemClosed                    bool
	WorkerBound, ItemWorking                     bool
	NewMessage, NewerSchedule                    bool
	Lost                                         bool // the agent cannot open the conversation's session
	Reserved                                     bool // the turn already has its place, so the order no longer matters
	Active                                       int
	History                                      []Run
	Limits                                       map[string]Limit // nil without a provider
	Terminal                                     hcx.Terminal
	Session, StartError                          string
}

func (r Run) rate(g Gate) string {
	n := 0
	for _, p := range g.History {
		if p.Automation == r.Automation && p.Bot == r.Bot && p.Source != "job" && g.Now.Sub(p.StartedAt) < time.Hour {
			if g.Now.Sub(p.StartedAt) < time.Minute {
				return "60s"
			}
			n++
		}
	}
	if n >= 20 {
		return "20/h"
	}
	return ""
}

func (r Run) CancelReason(a *automation.Rule, closed bool) string {
	if closed && (r.Automation != "" || r.Continuing()) {
		return "item_closed"
	}
	if a != nil && a.RunsIn != r.RunsIn {
		return "stale"
	}
	if r.Automation == "" || r.Continuing() && r.once() {
		return ""
	}
	if a == nil || a.ID != r.Automation {
		return "removed"
	}
	if !r.Disabled && !a.Enabled || !a.Since.Equal(r.Since) || !a.Trigger.Equal(r.Trigger) {
		return "stale"
	}
	return ""
}

func (r Run) WaitsFor(a *automation.Rule) bool {
	return r.CancelReason(a, false) == "" && (r.Automation == "" || r.Continuing() || a.Item == r.Item)
}

func (r Run) hcApp() string {
	s, _ := agent.Lookup(r.Agent.Agent)
	return s.App
}

func (r Run) MatchesAgent(t hcx.Terminal) bool {
	return r.Agent.MatchesProgram(t.Argv) && (t.Status == nil || t.Status.App == r.hcApp())
}

// ExitReason recognizes the startup refusal from pi-guard.js.
func (r Run) ExitReason(t hcx.Terminal) string {
	if r.Agent.Agent == "pi" && r.Agent.Model != "" && t.ExitCode != nil && *t.ExitCode == 78 {
		return "Pi could not confirm " + r.Agent.Model + ". No request sent. Check the selected model with hc read " + t.Address
	}
	return "exited"
}

// Hold returns the pause while it still has a message queued before it. An empty
// queue has nothing to protect, so later requests run as usual.
func Hold(runs []Run, conversation string, pausedAt time.Time) time.Time {
	if !pausedAt.IsZero() && slices.ContainsFunc(runs, func(r Run) bool {
		return r.Conversation == conversation && r.Status == "queued" && r.RunsIn != "worker" && !r.CreatedAt.After(pausedAt)
	}) {
		return pausedAt
	}
	return time.Time{}
}

// Held keeps the whole queue after a stop or failure until the owner resumes it
// or writes in the window. A lost session also keeps window messages until the
// owner continues it or picks another agent: other channels get its error.
func (r Run) Held(lost bool, hold time.Time) bool {
	if r.Fresh || r.Status == "running" {
		return false
	}
	window := r.Via == "panel"
	return lost && window && r.Editable() || !hold.IsZero() && !(window && r.CreatedAt.After(hold))
}

// Position is the place in the queue. The owner can change it.
func (r Run) Position() time.Time { return cmp.Or(r.QueueAt, r.CreatedAt) }

func (r Run) compare(other Run) int {
	return cmp.Or(r.Position().Compare(other.Position()), cmp.Compare(r.ID, other.ID))
}

// A request to continue from the journal goes before the messages it held.
func (r Run) before(other Run) bool {
	if r.Fresh != other.Fresh {
		return r.Fresh
	}
	return r.compare(other) < 0
}

// Admit is repeated with fresh inputs before sending. Counts exclude this reservation.
func (r Run) Admit(g Gate) Decision {
	continuing := r.Continuing()
	chat := r.RunsIn != "worker"
	skip := func(reason string) Decision {
		r.Status, r.Reason, r.EndedAt = "skipped", reason, g.Now
		d := r.effects(g.LastAlert, SaveRecord)
		if r.Source == "schedule" && !r.once() && r.StartedAt.IsZero() && !slices.Contains(d.Actions, PostCard) {
			d.Count, d.FirstAt = 1, g.Now
		}
		return d
	}
	if r.Status != "queued" && r.WaitUntil().IsZero() {
		return r.do()
	}
	if reason := r.CancelReason(g.Rule, g.ItemClosed); reason != "" {
		return skip(reason)
	}
	if chat {
		hold := Hold(g.History, r.Conversation, g.PausedAt)
		if !g.Trusted || r.Conversation == "" || g.Segment == "" || r.Held(g.Lost, hold) {
			return r.do()
		}
		if continuing && (r.Segment != g.Segment || r.Interruption.Session != g.Session) {
			return skip("superseded")
		}
		for _, p := range g.History {
			if p.Bot != r.Bot || p.Conversation != r.Conversation || p.ID == r.ID || !p.EndedAt.IsZero() || p.RunsIn == "worker" {
				continue
			}
			if r.StartJob() && p.Source == "owner" {
				return skip("superseded")
			}
			if p.Held(g.Lost, hold) {
				continue
			}
			// A once-only rule waiting for readiness cannot hold up the introduction.
			if p.QueuedOnce() && (g.Paused || !g.Ready) {
				continue
			}
			if p.Status == "running" || !g.Reserved && p.Due(g.Now) && p.before(r) {
				g.Busy = true
			}
		}
		if g.Busy {
			return r.do()
		}
	}
	if !continuing {
		r.Agent = r.Profile(g.Profile)
	}
	if err := r.Agent.Require(agent.InteractiveRole(r.RunsIn)); err != nil {
		r.Status, r.Reason, r.EndedAt = "error", err.Error(), g.Now
		return r.effects(g.LastAlert, SaveRecord)
	}
	failed := r.Precheck.TimedOut || r.Precheck.Code != nil && *r.Precheck.Code != 0
	switch {
	case !r.Due(g.Now):
		return r.do()
	case r.Reason != "":
		return skip(r.Reason)
	case r.Source == "schedule" && !r.once() && r.ResumeAt.IsZero() && !failed && (r.Missed(g.Now) || g.LastSlot.After(r.Slot)):
		return skip("missed")
	case r.StartJob() && g.Introduced:
		return skip("introduced")
	case r.Automation == "" && !continuing:
		if r.WorkerStop() {
			switch r.WorkerNoticeReason(g.History) {
			case "canceled":
				return skip("canceled")
			case "exited":
				r.Prompt = r.workerStopPrompt("exited")
			}
		}
	default:
		probe, p := r.Source == "job", r.Precheck
		switch {
		case r.Automation != "" && g.Paused && (!r.once() || !r.ResumeAt.IsZero()):
			return skip("paused")
		case continuing && (g.NewMessage || r.Source == "schedule" && g.NewerSchedule):
			return skip("superseded")
		case r.expired(g.Now):
			return skip("missed")
		case r.QueuedOnce() && (g.Paused || !g.Ready):
			return r.do()
		case r.Automation != "" && !g.Ready && !r.once() && !(probe && (g.OtherAgent || g.Trial)):
			return skip("not_ready")
		}
		if _, ok := limits.ForBot(r.Agent.Agent); !ok {
			g.Limits = nil
		}
		l := g.Limits[r.Agent.Agent]
		if continuing {
			switch {
			case g.Limits != nil && !g.Now.Before(l.Until):
				return r.do(FetchLimits)
			case l.Reset.After(g.Now):
				r.Status, r.ResumeAt = "waiting_limit", l.Reset
				return r.effects(g.LastAlert, SaveRecord)
			case r.Status == "waiting_limit":
				r.Status = "queued"
				return r.effects(g.LastAlert, SaveRecord)
			case r.Automation != "" && (g.BotBusy || g.Active >= 3):
				return r.do()
			case g.Session != "" && g.Session != r.Interruption.Session:
				return r.do()
			}
			r.LimitNote = l.Note
			break
		}
		switch {
		case r.deferredSlot(g.History):
			return skip("limit")
		case failed:
			return skip("precheck_error")
		case p.Code != nil && strings.TrimSpace(p.Output) == "":
			return skip("precheck")
		}
		if note := r.rate(g); !probe && note != "" {
			if r.Trigger.Schedule == "" {
				return r.do()
			}
			r.LimitNote = note
			return skip("rate")
		}
		busy := g.BotBusy || g.Active >= 3 || g.Busy
		if r.Status == "queued" && p.Command != "" {
			if busy {
				return r.do()
			}
			if p.Code == nil {
				return r.do(CheckCommand)
			}
		}
		switch {
		case (g.Ready || g.Trial) && g.Limits != nil && !g.Now.Before(l.Until):
			return r.do(FetchLimits)
		case (g.Ready || g.Trial) && l.Reset.After(g.Now):
			if !probe && r.ResumeAt.IsZero() {
				r.WaitItem = g.ItemWorking
			}
			r.ResumeAt = l.Reset
			if probe {
				r.LimitNote = l.Reset.Format(time.RFC3339Nano)
				return skip("limit")
			}
			r.Status, r.Precheck = "deferred_limit", Precheck{Command: p.Command}
			return r.effects(g.LastAlert, SaveRecord)
		case r.Status == "deferred_limit":
			r.Status = "queued"
			return r.effects(g.LastAlert, SaveRecord)
		case busy:
			return r.do()
		default:
			r.LimitNote = l.Note
		}
	}
	if chat {
		r.Attempt++
		r.InputID, r.Provider, r.ActualProfile = "", "", agent.Profile{}
		r.Status, r.Phase, r.Segment, r.Session, r.Turn = "running", "preparing", g.Segment, g.Session, ""
		r.StopAt, r.SendingAt = time.Time{}, time.Time{}
		return r.do(SaveRecord, OpenProcess)
	}
	t, s := g.Terminal, g.Terminal.Status
	r.Terminal = t.Address
	if r.Worker == "" && t.Address != "" {
		r.Worker, r.StartedAt = t.Address, cmp.Or(g.OpeningAt, g.Now)
	}
	g.OpeningAt = cmp.Or(r.StartedAt, g.OpeningAt)
	switch {
	case g.ItemClosed && t.State == "live" && t.Turn == 0 && (s == nil || s.State != "working") && r.MatchesWorkerAgent(t):
		r.Status, r.Reason, r.EndedAt = "skipped", "item_closed", g.Now
		return r.do(StopTerminal, SaveRecord)
	case g.ItemClosed:
		return skip("item_closed")
	case r.Worker != "" && (t.State != "live" || !r.MatchesWorkerAgent(t)):
		g.StartError = r.ExitReason(t)
	case r.Worker != "" && !g.WorkerBound:
		return r.do(SaveRecord, BindWorker)
	}
	if s != nil && s.State == "error" {
		g.StartError = cmp.Or(g.StartError, s.Msg, s.Kind, "error")
	}
	app := r.hcApp()
	switch {
	case g.StartError != "" || !g.OpeningAt.IsZero() && g.Now.Sub(g.OpeningAt) >= 120*time.Second:
		r.Status, r.EndedAt, r.Reason = "error", g.Now, cmp.Or(g.StartError, "not_ready")
		return r.effects(g.LastAlert, SaveRecord)
	case g.Busy:
		return r.do()
	case t.Address == "":
		return r.do(OpenTerminal)
	case s == nil || s.App != app || t.State != "live",
		s.State != "idle" && s.State != "done" && s.State != "error":
		return r.do()
	}
	r.Status, r.SendingAt = "running", g.Now
	r.WorkerTurn = t.Turn
	if s.State == "idle" {
		return r.do(SaveRecord, SendIdle)
	}
	return r.do(SaveRecord, Send)
}

type Observation struct {
	Now, ReportedAt    time.Time
	Recovered, Refused bool
	Terminal           hcx.Terminal
	SendError          string
}

// Replay resumes after the record was saved, without sending or interrupting.
func (r Run) Replay(lastAlert time.Time) Decision { return r.effects(lastAlert) }

func (r Run) effects(lastAlert time.Time, actions ...Action) Decision {
	if r.DeliveryJob() {
		return r.do()
	}
	if r.WaitItem && (!r.WaitUntil().IsZero() || r.Status == "queued" || r.Status == "skipped") {
		actions = append(actions, SyncWait)
	}
	if r.once() && !r.Continuing() {
		switch {
		case r.Status == "running" && (r.Turn != "" || r.Phase == "accepted"):
			actions = append(actions, RemoveOnce)
		case r.Reason == "delivery_unknown" || r.Status == "error" && r.SendingAt.IsZero():
			actions = append(actions, DisableOnce)
		case r.Status == "skipped" && (r.Reason == "paused" || r.Reason == "item_closed"):
			actions = append(actions, DisableOnce, PostCard)
		}
	}
	if r.Status == "error" || r.Status == "timeout" || r.Status == "done" && r.ResultsTo == "herdr" && r.Result.Text != "NO_REPLY" ||
		r.Reason == "precheck_error" && r.EndedAt.Sub(lastAlert) >= 24*time.Hour {
		actions = append(actions, PostCard)
	}
	if r.Item != 0 && (r.Status == "error" || r.Status == "timeout" || r.Status == "done" && r.RunsIn != "worker" && r.Result.Text != "NO_REPLY") {
		actions = append(actions, PostItem)
	}
	return r.do(actions...)
}

// Labels identify the launch before its address is saved.
func (r Run) MatchesLabels(t hcx.Terminal) bool {
	return r.RunsIn == "worker" && !strings.Contains(t.Address, "/") && t.Labels["herdr.bot.worker"] == r.Bot &&
		t.Labels["herdr.bot.run"] == r.ID && t.Labels["herdr.bot.item"] == strconv.Itoa(r.Item)
}

func (r Run) Owns(t hcx.Terminal) bool { return t.Address == r.Terminal && r.MatchesLabels(t) }

func (r Run) CanRemove(t hcx.Terminal, now, lastTurn time.Time) bool {
	free := t.State == "finished" || t.Status != nil && (t.Status.State == "idle" || t.Status.State == "done") && r.MatchesAgent(t)
	return r.Owns(t) && free && !r.EndedAt.IsZero() && now.Sub(r.EndedAt) >= 24*time.Hour && now.Sub(lastTurn) >= 24*time.Hour
}

func (r Run) Observe(o Observation) Decision {
	if r.Status != "running" || r.RunsIn != "worker" {
		return r.do()
	}
	if o.Refused {
		r.Status, r.SendingAt = "queued", time.Time{}
		return r.do(SaveRecord)
	}
	if !o.ReportedAt.IsZero() {
		r.Status, r.EndedAt = "done", o.ReportedAt
		return r.effects(time.Time{}, SaveRecord)
	}
	if o.SendError == "" && o.Terminal.State == "live" && r.MatchesWorkerAgent(o.Terminal) {
		t := o.Terminal
		// Pi can stay idle at turn zero with the assignment in its editor.
		if o.Recovered && r.Agent.Agent != "pi" && !r.WorkerSent && !r.WorkerWarned && t.Turn == r.WorkerTurn && t.Turn == 0 &&
			t.Status != nil && t.Status.State == "idle" && t.Status.App == r.hcApp() {
			return r.do(SendIdle)
		}
		return r.do()
	}
	r.Status, r.Reason, r.EndedAt = "error", cmp.Or(o.SendError, r.ExitReason(o.Terminal)), o.Now
	return r.effects(time.Time{}, SaveRecord)
}
