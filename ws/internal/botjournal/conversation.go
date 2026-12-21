package botjournal

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
)

type QuestionField struct {
	ID          string   `json:"id"`
	Header      string   `json:"header,omitempty"`
	Question    string   `json:"question,omitempty"`
	Detail      string   `json:"detail,omitempty"` // what a permission is for
	Options     []Option `json:"options,omitempty"`
	MultiSelect bool     `json:"multiSelect,omitempty"`
	Free        bool     `json:"free,omitempty"`
	Number      bool     `json:"number,omitempty"`
	Secret      bool     `json:"secret,omitempty"`
	Answers     []string `json:"answers,omitempty"`
}

type Option struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type Conversation struct {
	ID               string        `json:"id"`
	Bot              string        `json:"bot"`
	Title            string        `json:"title"`
	Dedicated        bool          `json:"dedicated,omitempty"`
	Profile          agent.Profile `json:"profile"`
	CreatedAt        time.Time     `json:"createdAt"`
	LastPosition     Position      `json:"lastPosition"`
	LastActivityAt   time.Time     `json:"lastActivityAt"`
	LastMessageID    string        `json:"lastMessageId,omitempty"`
	CurrentSegment   Segment       `json:"currentSegment"`
	HistoryTruncated bool          `json:"historyTruncated,omitempty"`
	Status           string        `json:"status,omitempty"`
	Reason           string        `json:"reason,omitempty"`
	ActualProfile    agent.Profile `json:"actualProfile,omitzero"`
	ResetAt          time.Time     `json:"resetAt,omitzero"`
	EditsPending     bool          `json:"editsPending,omitempty"`
	StartRun         string        `json:"startRun,omitempty"`
	StartOutcome     string        `json:"startOutcome,omitempty"`
	Run              string        `json:"run,omitempty"`
	Number           int           `json:"number,omitempty"`
	Attempt          int           `json:"attempt,omitempty"`
	Phase            string        `json:"phase,omitempty"`
	StopAt           time.Time     `json:"stopAt,omitzero"`
	Reconcile        bool          `json:"reconcile,omitempty"`
	PausedAt         time.Time     `json:"pausedAt,omitzero"` // the queue waits for the owner since this stop or failure
}

// SessionLost is the reason of a turn whose saved agent session could not be opened.
const SessionLost = "session_lost"

func (c Conversation) SessionLost() bool { return c.Status == "error" && c.Reason == SessionLost }

type Segment struct {
	ID             string   `json:"id"`
	Agent          string   `json:"agent"`
	SessionID      string   `json:"sessionId,omitempty"`
	SessionPath    string   `json:"sessionPath,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	From           Position `json:"from"`
	Through        Position `json:"through"`
	LastNativeTurn string   `json:"lastNativeTurn,omitempty"`
	NeedsContext   bool     `json:"needsContext,omitempty"`
	ContextDigest  string   `json:"contextDigest,omitempty"`
}

// Context returns the digest to commit on acceptance, even if the snapshot is unchanged.
func (s Segment) Context(b bot.Bot, kind string, at time.Time) (string, string, error) {
	text, err := Context(b, s.Agent, kind, at)
	if err != nil {
		return "", "", err
	}
	text = "This snapshot replaces the previous session context.\n" + text
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	if !s.NeedsContext && digest == s.ContextDigest {
		text = ""
	}
	return text, digest, nil
}

var ErrJournalChanged = errors.New("journal changed, replay the tail before writing")

// Append requires the home's write.lock. Publish the returned snapshot only
// after saving the associated run. A stale writer must reread from s.Journal.
func (s Snapshot) Append(ctx context.Context, b bot.Bot, e Event) (Snapshot, error) {
	if e.Bot != b.ID || e.Conversation == "" || e.Terminal != "" {
		return s, errors.New("invalid conversation event")
	}
	c, exists := s.Conversations[e.Conversation]
	if exists && c.Bot != b.ID || exists == (e.Event == "conversation_created") {
		return s, ErrJournalChanged
	}
	sameRun := c.Run == e.Run && c.Number == e.Number
	same := sameRun && c.Attempt == e.Attempt
	continuation := c.Phase == "final" && sameRun && c.Attempt+1 == e.Attempt
	switch e.Event {
	case "conversation_created", "segment_started", "segment_ended", "warning", "compacted", "queue_resumed", "profile_selected", "main_selected":
	case "message":
		if same || c.Phase != "" && c.Phase != "final" {
			return s, ErrJournalChanged
		}
	case "intent":
		if !continuation && (!same || c.Phase != "message" || !c.StopAt.IsZero()) {
			return s, ErrJournalChanged
		}
	case "accepted":
		if !same || c.Phase != "intent" {
			return s, ErrJournalChanged
		}
	case "stop_requested":
		if !continuation && (!same || !c.StopAt.IsZero() || c.Phase == "final") {
			return s, ErrJournalChanged
		}
	case "final":
		if !continuation && (!same || c.Phase == "final") {
			return s, ErrJournalChanged
		}
		if e.Silent {
			e.Text, e.Files = nil, nil
		}
	case "text", "tool_started", "tool_finished", "question", "question_answered", "question_closed", "message_added":
		early := e.Event == "question" || e.Event == "question_answered" || e.Event == "question_closed"
		if !same || c.Phase != "accepted" && !(early && c.Phase == "intent") {
			return s, ErrJournalChanged
		}
		if e.Event == "question" || e.Event == "question_answered" {
			e.Text = nil
			e.Fields = slices.Clone(e.Fields)
			for i, f := range e.Fields {
				if f.Secret || e.Event == "question" {
					e.Fields[i].Answers = nil
				}
			}
		}
	default:
		return s, errors.New("unknown conversation event")
	}
	end, err := appendJournal(ctx, b, s.Journal, e)
	if err != nil {
		return s, err
	}
	e.Next = end
	return s.Advance([]Event{e}, end), nil
}

func (s *Snapshot) apply(e Event) {
	if s.Conversations == nil {
		s.Conversations = map[string]Conversation{}
	}
	c := s.Conversations[e.Conversation]
	if c.ID == "" {
		c = Conversation{ID: e.Conversation, Bot: e.Bot, Title: e.Title, CreatedAt: e.At, Profile: e.Profile, Dedicated: e.Dedicated, HistoryTruncated: e.Event != "conversation_created"}
		if !e.Dedicated && s.MainConversation == "" && !c.HistoryTruncated {
			s.MainConversation = c.ID
		}
	}
	c.LastPosition, c.LastActivityAt = e.Next, e.At
	seg := &c.CurrentSegment
	switch e.Event {
	case "segment_started":
		*seg = Segment{ID: e.Segment, Agent: e.Agent, SessionID: e.Session, SessionPath: e.SessionPath, Provider: e.Provider, From: e.Next, NeedsContext: true}
	case "segment_ended":
		*seg = Segment{}
	case "message", "intent":
		c.Run, c.Number, c.Attempt, c.Phase, c.StopAt, c.Reconcile = e.Run, e.Number, e.Attempt, e.Event, time.Time{}, false
		c.LastMessageID, c.PausedAt = e.MessageID, time.Time{}
		c.Status, c.Reason, c.ResetAt = "running", "", time.Time{}
		if e.Kind == "start" {
			c.StartRun, c.StartOutcome = e.Run, e.Event
		}
		if c.Title == "" && !c.Dedicated && e.Origin == "owner" {
			c.Title = title(e)
		}
		if e.Event == "intent" {
			c.Profile = e.Profile
			seg.SessionID, seg.LastNativeTurn = e.Session, e.LastNativeTurn
			seg.SessionPath, seg.Provider = e.SessionPath, e.Provider
		}
	case "accepted":
		c.Phase, c.ActualProfile = "accepted", e.ActualProfile
		seg.SessionID, seg.Provider, seg.LastNativeTurn = e.Session, e.Provider, e.Turn
		seg.ContextDigest, seg.NeedsContext = e.ContextDigest, false
	case "stop_requested":
		if c.Attempt != e.Attempt {
			c.Attempt, c.Phase = e.Attempt, "preparing"
		}
		c.StopAt = e.At
	case "compacted":
		seg.NeedsContext = true
	case "queue_resumed":
		c.PausedAt = time.Time{}
	case "profile_selected":
		c.Profile = e.Profile
	case "main_selected":
		// The bot's agent stays with the chat it has been talking in.
		if prev, ok := s.Conversations[s.MainConversation]; ok {
			prev.Profile = e.Profile
			s.Conversations[prev.ID] = prev
		}
		s.MainConversation = c.ID
	case "final":
		c.EditsPending = c.Phase == "accepted" || c.Phase == "intent"
		c.Status, c.Reason, c.ResetAt = e.Status, e.Reason, e.ResetAt
		c.Attempt, c.Phase, c.Reconcile = e.Attempt, "final", e.Reconcile
		if c.StartRun == e.Run {
			c.StartOutcome = e.Status
		}
		if !c.StopAt.IsZero() || e.Status == "canceled" || e.Status == "error" || e.Status == "timeout" {
			c.PausedAt = cmp.Or(c.StopAt, e.At) // a message sent after Stop is a new request
		}
	}
	if e.NeedsContext {
		seg.NeedsContext = true
	}
	if seg.ID != "" {
		seg.Through = e.Next
	}
	s.Conversations[c.ID] = c
}

// title names a chat after the owner's first request.
func title(e Event) string {
	if e.Text != nil {
		for line := range strings.Lines(*e.Text) {
			if line = strings.TrimSpace(line); line != "" {
				r := []rune(line)
				return string(r[:min(len(r), 80)])
			}
		}
	}
	if len(e.Files) > 0 {
		return filepath.Base(e.Files[0])
	}
	return ""
}

// Chat is a row in the owner's list of conversations.
type Chat struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	Agent string    `json:"agent"`
	Main  bool      `json:"main,omitempty"`
	At    time.Time `json:"at"`
	State string    `json:"state,omitempty"` // known only to the daemon
}

// Chats lists the main conversation first and the others by their last activity.
// Automations' own conversations stay out: their runs are listed separately.
// A project folder never shows its main conversation, which has no messages.
func (s Snapshot) Chats(b bot.Bot) []Chat {
	rows := []Chat{}
	for id, c := range s.Conversations {
		if c.Dedicated || b.Project != "" && id == s.MainConversation {
			continue
		}
		row := Chat{ID: id, Title: c.Title, Agent: c.Profile.Agent, At: c.LastActivityAt}
		if id == s.MainConversation {
			row.Main, row.Agent = true, b.Agent.Agent
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b Chat) int {
		if a.Main != b.Main {
			if a.Main {
				return -1
			}
			return 1
		}
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.ID, b.ID))
	})
	return rows
}

// RunEvent maps a saved transition to its write-ahead event.
func RunEvent(r botrun.Run, kind string, at time.Time) Event {
	e := Event{Event: kind, At: at, Bot: r.Bot, Conversation: r.Conversation, Segment: r.Segment, Run: r.ID, Attempt: r.Attempt,
		Number: r.Number, MessageID: r.MessageID, Agent: r.Agent.Agent, Session: r.Session, Turn: r.Turn, InputID: r.InputID, Origin: r.Source, Via: r.Via}
	if r.StartJob() {
		e.Kind = "start"
	}
	if r.Continuing() && r.Attempt > 1 {
		e.Origin, e.Kind = "job", "continue"
	}
	switch kind {
	case "message":
		e.Text, e.Author = &r.Prompt, r.Source
		e.AutomationName, e.Item, e.Files = r.AutomationName, r.Item, r.Attachments
	case "intent":
		e.Profile = r.Agent
	case "stop_requested":
		e.Reason = r.Reason
	case "accepted":
		e.ActualProfile, e.Provider = r.ActualProfile, r.Provider
	case "final":
		e.Author, e.Status, e.Reason, e.ActualProfile, e.Reconcile = "bot", r.Status, r.Reason, r.ActualProfile, r.Reconcile
		if r.Status == "waiting_limit" {
			e.ResetAt, e.WaitItem = r.ResumeAt, r.WaitItem
		}
		if r.Status == "done" {
			if r.Result.Text == "NO_REPLY" {
				e.Silent = true
			} else {
				e.Text, e.Files = &r.Result.Text, r.Result.Files
			}
		}
	}
	return e
}

// AddedEvent records a queued message that the agent took into the running turn.
func AddedEvent(turn, message botrun.Run, at time.Time) Event {
	e := RunEvent(turn, "message_added", at)
	e.Added, e.MessageID, e.Via, e.Author = message.ID, message.MessageID, message.Via, message.Source
	e.Text, e.Files = &message.Prompt, message.Attachments
	return e
}

// Restore applies committed facts to a lagging run without repeating actions.
func (e Event) Restore(r botrun.Run) botrun.Run {
	if r.Number != e.Number || r.Address() != (botrun.Address{Bot: e.Bot, Conversation: e.Conversation, Run: e.Run, Attempt: e.Attempt}) || r.Status != "running" {
		return r
	}
	switch e.Event {
	case "intent":
		if r.Phase == "preparing" {
			r.SendingAt, r.Session, r.InputID, r.Phase, r.ResumeAt = e.At, e.Session, e.InputID, "intent", time.Time{}
		}
	case "accepted":
		if r.Phase == "intent" {
			r.Phase, r.Turn, r.Session, r.Provider, r.ActualProfile = "accepted", e.Turn, e.Session, e.Provider, e.ActualProfile
			if r.Continuing() {
				r.Continuations++
			} else {
				r.StartedAt = e.At
			}
		}
	case "stop_requested":
		r.StopAt, r.Reason = e.At, e.Reason
	case "final":
		r.Status, r.Phase, r.Reason, r.Reconcile = e.Status, "final", e.Reason, e.Reconcile
		r.ActualProfile, r.Session, r.Turn = e.ActualProfile, e.Session, e.Turn
		if e.Status == "waiting_limit" {
			r.ResumeAt, r.WaitItem = e.ResetAt, e.WaitItem
			r.Interruption = botrun.Interruption{Session: e.Session, Turn: e.Turn, At: e.At, ResetAt: e.ResetAt}
		} else {
			r.EndedAt = e.At
		}
		if e.Status == "done" {
			if e.Silent {
				r.Result = botrun.Result{Text: "NO_REPLY"}
			} else if e.Text != nil {
				r.Result = botrun.Result{Text: *e.Text, Files: e.Files}
			}
		}
	}
	return r
}

// ToolDetail stores sanitized output separately from outgoing attachments.
func ToolDetail(root, run string, data []byte) (string, error) {
	if filepath.Base(run) != run || !filepath.IsLocal(run) {
		return "", os.ErrInvalid
	}
	path := filepath.Join("details", bot.UUID())
	dst := filepath.Join(root, "state/runs", run, path)
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return "", err
	}
	return path, records.Replace(dst, data)
}
