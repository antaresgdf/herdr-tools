// Package botrun stores bot runs and decides their next actions.
package botrun

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun/records"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/schedule"
)

type Run struct {
	Conversation   string             `json:"conversation,omitempty"`
	MessageID      string             `json:"messageId,omitempty"`
	InputID        string             `json:"inputId,omitempty"`
	Segment        string             `json:"segment,omitempty"`
	Attempt        int                `json:"attempt,omitempty"`
	ActualProfile  agent.Profile      `json:"actualProfile,omitzero"`
	Provider       string             `json:"provider,omitempty"`
	Phase          string             `json:"phase,omitempty"`
	StopAt         time.Time          `json:"stopAt,omitzero"`
	Reconcile      bool               `json:"reconcile,omitempty"`
	ID             string             `json:"id"`
	Bot            string             `json:"bot"`
	CreatedAt      time.Time          `json:"createdAt"`
	QueueAt        time.Time          `json:"queueAt,omitzero"` // owner's place in the queue instead of CreatedAt
	Source         string             `json:"source"`
	Via            string             `json:"via,omitempty"`
	Prompt         string             `json:"prompt"`
	Attachments    []string           `json:"attachments,omitempty"` // relative to runs/<id>/input
	Choice         *agent.Profile     `json:"choice,omitempty"`      // owner's pick, applied once this run is next
	Fresh          bool               `json:"fresh,omitempty"`       // start a new agent session from the journal
	Addition       *Addition          `json:"addition,omitempty"`    // handed to a running turn instead of getting its own
	Item           int                `json:"item,omitempty"`
	Worker         string             `json:"worker,omitempty"`
	WorkerTurn     uint64             `json:"workerTurn,omitempty"`
	WorkerSent     bool               `json:"workerSent,omitempty"`
	WorkerWarned   bool               `json:"workerWarned,omitempty"`
	WorkID         string             `json:"workID,omitempty"`
	Report         *Result            `json:"report,omitempty"`
	Name           string             `json:"name,omitempty"`
	CWD            string             `json:"cwd,omitempty"`
	Task           string             `json:"task,omitempty"`
	K              int                `json:"k,omitempty"`
	Action         string             `json:"action,omitempty"`
	OwnerEvent     *botitem.Event     `json:"ownerEvent,omitempty"`
	AskedAt        time.Time          `json:"askedAt,omitzero"`
	Automation     string             `json:"automation,omitempty"`
	AutomationName string             `json:"automationName,omitempty"`
	Trigger        automation.Trigger `json:"trigger,omitzero"`
	Since          time.Time          `json:"since,omitzero"`
	Disabled       bool               `json:"disabled,omitempty"`
	TrialText      string             `json:"trialText,omitempty"`
	Slot           time.Time          `json:"slot,omitzero"`
	Event          Event              `json:"event,omitzero"`
	RunsIn         string             `json:"runsIn"`
	Agent          agent.Profile      `json:"agent"`
	ResultsTo      string             `json:"resultsTo"`
	Precheck       Precheck           `json:"precheck,omitzero"`
	Status         string             `json:"status"`
	Reason         string             `json:"reason,omitempty"`
	Count          int                `json:"count,omitempty"`
	FirstAt        time.Time          `json:"firstAt,omitzero"`
	LimitNote      string             `json:"limitNote,omitempty"`
	ResumeAt       time.Time          `json:"resumeAt,omitzero"`
	Interruption   Interruption       `json:"interruption,omitzero"`
	Continuations  int                `json:"continuations,omitempty"`
	WaitItem       bool               `json:"waitItem,omitempty"`
	Number         int                `json:"number,omitempty"`
	Terminal       string             `json:"terminal,omitempty"`
	Session        string             `json:"session,omitempty"`
	SendingAt      time.Time          `json:"sendingAt,omitzero"`
	Turn           string             `json:"turn,omitempty"`
	StartedAt      time.Time          `json:"startedAt,omitzero"`
	EndedAt        time.Time          `json:"endedAt,omitzero"`
	Tidy           *records.Tidy      `json:"tidy,omitempty"`
	Result         Result             `json:"result,omitzero"`
	Delivery       *Delivery          `json:"delivery,omitempty"`
	RetryOf        string             `json:"retryOf,omitempty"`
}

// Addition names the turn that a message was handed to. The message leaves the
// queue only when the agent confirms that it has ID.
type Addition struct {
	Run     string `json:"run"`
	Attempt int    `json:"attempt"`
	ID      string `json:"id"`
}

type Interruption struct {
	Session string    `json:"session"`
	Turn    string    `json:"turn"`
	At      time.Time `json:"at"`
	ResetAt time.Time `json:"resetAt"`
}

type Event struct {
	Key  string `json:"key"`
	Text string `json:"text"` // Address, launch directory and untrusted data.
}

type Precheck struct {
	Command  string `json:"command"`
	Code     *int   `json:"code,omitempty"`
	Output   string `json:"output,omitempty"`
	TimedOut bool   `json:"timedOut"`
}

type Result struct {
	Text  string   `json:"text"`
	Files []string `json:"files"`
}

type Action string

const (
	OpenProcess               Action = "open_process"
	WriteIntent               Action = "intent"
	WriteAccepted             Action = "accepted"
	WriteStop                 Action = "stop_requested"
	WriteFinal                Action = "final"
	CheckHistory              Action = "check_history"
	CreateRecord, SaveRecord  Action = "create", "save"
	MarkInput                 Action = "mark_input"
	CheckCommand, FetchLimits Action = "precheck", "fetch_limits"
	OpenTerminal, Interrupt   Action = "open_terminal", "interrupt"
	SendIdle, Send            Action = "send_idle", "send"
	RemoveOnce, DisableOnce   Action = "remove_once", "disable_once"
	PostCard                  Action = "post_card"
	PostItem                  Action = "post_item"
	BindWorker, StopTerminal  Action = "bind_worker", "stop_terminal"
	PostReport                Action = "post_report"
	SyncWait                  Action = "sync_wait"
)

// Execute in order, confirming each write before proceeding.
type Decision struct {
	Run
	Actions []Action
}

func (r Run) do(actions ...Action) Decision { return Decision{r, actions} }

type Request struct {
	Conversation, MessageID   string
	Bot, UUID, Via, Text, Job string // UUID identifies a manual request.
	Item                      int
	Action                    string
	Choice                    *agent.Profile
	Fresh                     bool
	AskedAt                   time.Time
	Now, LastSlot, Slot       time.Time
	Profile                   agent.Profile // Chat's launch profile or bot default.
	Rule                      *automation.Rule
	Event                     Event
	Seen, Descendant          bool
	Runs                      []Run
}

func (r *Run) setRule(a *automation.Rule, current agent.Profile) {
	r.Automation, r.AutomationName, r.Trigger, r.Since = a.ID, a.Name, a.Trigger, a.Since
	r.Trigger.On = slices.Clone(a.Trigger.On)
	r.Prompt, r.Item, r.RunsIn, r.ResultsTo, r.Disabled = a.Prompt, a.Item, a.RunsIn, a.ResultsTo, !a.Enabled
	r.Precheck = Precheck{Command: a.Precheck}
	r.Agent = current
	if a.Agent != nil {
		r.Agent = *a.Agent
	}
	if r.Source == "job" {
		r.Prompt = "run\n" + r.Prompt
		if r.TrialText != "" {
			r.Prompt += "\n" + r.TrialText
		}
	}
}

// Rebuild preserves the trigger, queue position and any applicable limit wait.
func (r Run) Rebuild(a *automation.Rule, current agent.Profile, channel bot.Telegram, working bool) Decision {
	if r.Continuing() || r.CancelReason(a, false) != "" {
		return r.do()
	}
	next := r
	next.setRule(a, current)
	if next.Item == r.Item && next.Prompt == r.Prompt && next.Precheck.Command == r.Precheck.Command &&
		next.RunsIn == r.RunsIn && next.ResultsTo == r.ResultsTo && next.AutomationName == r.AutomationName {
		if next.Agent == r.Agent {
			return r.do()
		}
		if a.Agent == nil {
			next.Precheck = r.Precheck
		}
	}
	if next.Item != r.Item {
		next.WaitItem = working && r.Status == "deferred_limit"
	}
	if _, ok := limits.ForBot(next.Agent.Agent); !ok && r.Status == "deferred_limit" {
		next.Status = "queued"
	}
	next.Session, next.Terminal, next.LimitNote = "", "", ""
	next.Delivery = nil
	next.route(channel)
	if d := next.Delivery; d != nil && r.Delivery != nil {
		d.Binding, d.Chat, d.Canceled = r.Delivery.Binding, r.Delivery.Chat, !r.Delivery.Bound(channel)
	} else if r.Delivery != nil && r.Delivery.Canceled {
		next.Delivery = r.Delivery
	}
	return next.effects(time.Time{}, SaveRecord)
}

// Profile is the rule's own agent or the current one of the conversation.
func (r Run) Profile(current agent.Profile) agent.Profile {
	if r.Automation == "" {
		return current
	}
	return r.Agent
}

func (r Run) once() bool { return r.Trigger.Once && r.Source != "job" }

func (r Run) QueuedOnce() bool { return r.once() && r.Status == "queued" }

func (r Run) CanContinue() bool {
	if s, _ := agent.Lookup(r.Agent.Agent); !s.AutoContinue {
		return false
	}
	return r.Source == "schedule" || r.Source == "event" || r.Source == "job" && strings.HasPrefix(r.Prompt, "run\n") ||
		r.Source == "owner" && (r.Action == "" || r.Action == "answer" || r.Action == "comment")
}

func (r Run) Continuing() bool { return r.Interruption.Turn != "" }

func (r Run) AcceptsTurn(session, turn string) bool {
	return (r.Turn == "" || r.Turn == turn) && (!r.Continuing() || session == r.Interruption.Session && turn != r.Interruption.Turn)
}

func (r Run) WaitUntil() time.Time {
	if r.Status == "deferred_limit" || r.Status == "waiting_limit" {
		return r.ResumeAt
	}
	return time.Time{}
}

func (r Run) expired(now time.Time) bool {
	return r.Continuing() && now.Sub(r.Interruption.ResetAt) > 24*time.Hour
}

func (r Run) Due(now time.Time) bool {
	return r.Status == "queued" || !r.WaitUntil().IsZero() && (!now.Before(r.ResumeAt) || r.expired(now))
}

func (r Run) deferredSlot(runs []Run) bool {
	return r.Trigger.Schedule != "" && slices.ContainsFunc(runs, func(prev Run) bool {
		return (prev.Status == "deferred_limit" || prev.Status == "waiting_limit" && prev.Source == "schedule") &&
			prev.Bot == r.Bot && prev.Automation == r.Automation &&
			prev.Since.Equal(r.Since) && prev.Slot.Before(r.Slot)
	})
}

func (r Run) IsTidy() bool { return r.Source == "job" && r.Prompt == "tidy\n" }

func (r Run) DeliveryJob() bool {
	return r.Source == "job" && (r.RetryOf != "" || strings.HasPrefix(r.Prompt, "notify\n"))
}

func (r Run) Missed(now time.Time) bool { return !r.Slot.IsZero() && now.Sub(r.Slot) > 12*time.Hour }

func (r Run) ItemChat() bool { return r.Item != 0 && (r.Source == "owner" || r.WorkID != "") }

func (q Request) PendingOnce() bool {
	a := q.Rule
	return a.Trigger.Once && slices.ContainsFunc(q.Runs, func(r Run) bool {
		return r.once() && r.Bot == q.Bot && r.Automation == a.ID && r.Since.Equal(a.Since) && r.EndedAt.IsZero() && r.Reason != "descendant"
	})
}

// Snapshot selects the fields checked by automation.FinishOnce.
func (r Run) Snapshot() automation.Rule {
	return automation.Rule{ID: r.Automation, Since: r.Since, Trigger: r.Trigger}
}

// Queue takes one matched rule. Mark input only after creating all matches.
func (q Request) Queue() Decision {
	r := Run{Bot: q.Bot, CreatedAt: q.Now, Status: "queued", Source: "owner", Via: q.Via, Prompt: q.Text,
		Item: q.Item, Action: q.Action, AskedAt: q.AskedAt, Choice: q.Choice, Fresh: q.Fresh,
		Agent: q.Profile, RunsIn: "chat", ResultsTo: "none"}
	key := q.UUID
	if q.Rule != nil {
		if q.Job == "run" {
			r.Source, r.TrialText = "job", q.Text
		}
		r.setRule(q.Rule, q.Profile)
	}
	if q.Job != "" && q.Rule == nil {
		r.Source = "job"
		if q.Job == "tidy" {
			r.Prompt, r.RunsIn, r.ResultsTo, r.Slot = "", "", "herdr", q.Slot
			if !r.Slot.IsZero() {
				key = r.Slot.UTC().Format(time.RFC3339Nano)
				if r.Missed(q.Now) {
					r.Reason = "missed"
				}
			}
		} else if q.Job == "retry" {
			r.RetryOf, r.Prompt, r.RunsIn = q.Text, "", ""
		} else if q.Job == "notify" {
			r.RunsIn, r.ResultsTo = "", "telegram"
		} else if q.Job == "work" {
			r.RunsIn = "worker"
		} else if q.Job == "start" {
			key, r.Prompt = "start\x00"+q.Conversation, "Start the introduction now. Follow the first-run instructions in your session context."
		}
		r.Prompt = q.Job + "\n" + r.Prompt
	} else if q.Rule == nil {
		if r.Via == "telegram" {
			r.ResultsTo = "telegram"
		} else if r.Action == "" || r.Via == "terminal" {
			r.ResultsTo = "herdr"
		}
		if r.Action == "answer" {
			key = fmt.Sprintf("%d\x00%s", r.Item, r.AskedAt.UTC().Format(time.RFC3339Nano))
		}
	} else if q.Job == "" {
		if !q.Rule.Enabled || q.Seen || q.PendingOnce() {
			return Decision{}
		}
		trigger := q.Event.Key
		if trigger != "" {
			r.Source, r.Event = "event", q.Event
			if q.Descendant {
				r.Reason = "descendant"
			}
		} else {
			r.Source, r.Slot = "schedule", r.Trigger.By
			if r.Trigger.Schedule != "" {
				s, _ := schedule.Parse(r.Trigger.Schedule, q.Now.Location()) // Validated by automation.
				r.Slot, _ = s.Latest(r.Since, q.Now)
				if r.Missed(q.Now) {
					r.Reason = "missed"
				}
			}
			if !r.Slot.After(q.LastSlot) || r.Slot.After(q.Now) {
				return Decision{}
			}
			if r.Reason == "" && r.deferredSlot(q.Runs) {
				r.Reason = "limit"
			}
			trigger = r.Slot.UTC().Format(time.RFC3339Nano)
		}
		key = r.Automation + "\x00" + r.Since.UTC().Format(time.RFC3339Nano) + "\x00" + trigger
	}
	if q.MessageID != "" {
		key = "window\x00" + q.Conversation + "\x00" + q.MessageID
		r.ResultsTo = "none"
	}
	r.ID = fmt.Sprintf("r_%x", sha256.Sum256([]byte(q.Bot+"\x00"+key)))
	if q.Conversation != "" || q.MessageID != "" {
		r.Conversation, r.MessageID = q.Conversation, cmp.Or(q.MessageID, r.ID)
		if r.RunsIn == "new" {
			r.Conversation = "new-" + r.ID
		}
	}
	if r.Automation != "" && r.Source != "job" {
		return r.do(CreateRecord, MarkInput)
	}
	return r.do(CreateRecord)
}

type Summary struct {
	Conversation   string    `json:"conversation,omitempty"`
	Attempt        int       `json:"attempt,omitempty"`
	MessageID      string    `json:"messageId,omitempty"`
	ID             string    `json:"id,omitempty"`
	Bot            string    `json:"bot,omitempty"`
	CreatedAt      time.Time `json:"createdAt,omitzero"`
	Source         string    `json:"source,omitempty"`
	Automation     string    `json:"automation,omitempty"`
	AutomationName string    `json:"automationName,omitempty"`
	Status         string    `json:"status"`
	Reason         string    `json:"reason,omitempty"`
	LimitNote      string    `json:"limitNote,omitempty"`
	ResumeAt       time.Time `json:"resumeAt,omitzero"`
	Number         int       `json:"number,omitempty"`
	Terminal       string    `json:"terminal,omitempty"`
	Session        string    `json:"session,omitempty"`
	StartedAt      time.Time `json:"startedAt,omitzero"`
	EndedAt        time.Time `json:"endedAt,omitzero"`
	Precheck       Precheck  `json:"precheck,omitzero"`
	Count          int       `json:"count,omitempty"`
	LastAt         time.Time `json:"lastAt,omitzero"`
}

func History(runs []Run, botID, rule string, all bool) []Summary {
	rows := []Summary{}
	groups := map[string]Summary{}
	for _, r := range slices.Backward(runs) {
		if r.Bot != botID || !all && !r.EndedAt.IsZero() || rule != "" && r.Automation != rule {
			continue
		}
		if rule != "" && (r.Count != 0 || r.Source == "event" && r.Status == "skipped" && r.StartedAt.IsZero()) {
			s := groups[r.Reason]
			s.Status, s.Reason, s.Count = r.Status, r.Reason, s.Count+max(1, r.Count)
			if r.EndedAt.After(s.LastAt) {
				s.LastAt = r.EndedAt
			}
			groups[r.Reason] = s
			continue
		}
		row := Summary{ID: r.ID, Bot: r.Bot, Conversation: r.Conversation, Attempt: r.Attempt, MessageID: r.MessageID, CreatedAt: r.CreatedAt, Status: r.Status, Reason: r.Reason,
			Automation: r.Automation, AutomationName: r.AutomationName, LimitNote: r.LimitNote, ResumeAt: r.ResumeAt, Number: r.Number,
			Terminal: r.Terminal, Session: r.Session, StartedAt: r.StartedAt, EndedAt: r.EndedAt, Precheck: r.Precheck}
		row.Precheck.Output = ""
		if r.Count != 0 {
			row.Count, row.LastAt = r.Count, r.EndedAt
		}
		if r.Source == "job" {
			row.Source = r.Source
		}
		rows = append(rows, row)
	}
	if rule != "" {
		for _, skip := range groups {
			rows = append(rows, skip)
		}
		slices.SortStableFunc(rows, func(a, b Summary) int {
			return cmp.Or(b.CreatedAt, b.LastAt).Compare(cmp.Or(a.CreatedAt, a.LastAt))
		})
	}
	return rows
}

type Header struct {
	Source, Name, ID string
	At               time.Time
}

var header = regexp.MustCompile(`^\[herdr-bots (owner: (?:panel|terminal|telegram)|worker: t[a-z0-9]+ item #[1-9][0-9]*|item: #[1-9][0-9]* (?:(?:answer|comment|done|cancel) via (?:panel|terminal)|answer via telegram)|event: (?:pr|herdr\.agent_(?:done|blocked|error))|schedule: a_[A-Za-z0-9]+|job: (?:start|run|work|worker-stop|continue)) · (\S+) · run (r_[a-f0-9]{64})\]$`)

func ParseHeader(line string) (Header, bool) {
	m := header.FindStringSubmatch(line)
	if m == nil {
		return Header{}, false
	}
	kind, name, _ := strings.Cut(m[1], ": ")
	at, err := time.Parse(time.RFC3339Nano, m[2])
	return Header{kind, name, m[3], at}, err == nil
}

func Foreign(text string) string {
	const open, close = "\n<<<\n", "\n>>>"
	content := []rune(strings.NewReplacer("<<<", "＜＜＜", ">>>", "＞＞＞").Replace(text))
	return open + string(content[:min(len(content), 4096-len(open)-len(close))]) + close
}

func (r Run) Message() string {
	if r.Continuing() {
		r.Source, r.CreatedAt, r.Precheck.Output = "job", r.SendingAt, ""
		r.Prompt = "continue\nYour usage limit has reset. Check what was completed before the interruption. Resume the original task."
	}
	name, body := r.Via, r.Prompt
	switch r.Source {
	case "worker":
		name = fmt.Sprintf("%s item #%d", r.Worker, r.Item)
	case "owner":
		if r.Action != "" {
			r.Source, name = "item", fmt.Sprintf("#%d %s via %s", r.Item, r.Action, r.Via)
		}
	case "job":
		name, body, _ = strings.Cut(body, "\n")
	case "event":
		name = "herdr.agent_" + r.Event.Key[strings.LastIndexByte(r.Event.Key, ':')+1:]
		if r.Trigger.PR != "" {
			name = "pr"
		}
		body += Foreign(r.Event.Text)
	case "schedule":
		name = r.Automation
		body += "\n" + r.Slot.Format(time.RFC3339Nano)
		if r.Trigger.PR != "" {
			body += "\nThe deadline has passed. Report what is still not ready."
			if r.Event.Text != "" {
				body += "\nLast observed PR state" + Foreign(r.Event.Text)
			}
		}
	}
	if r.Precheck.Output != "" {
		body += Foreign(r.Precheck.Output)
	}
	return fmt.Sprintf("[herdr-bots %s: %s · %s · run %s]\n%s", r.Source, name, r.CreatedAt.Format(time.RFC3339Nano), r.ID, body)
}
