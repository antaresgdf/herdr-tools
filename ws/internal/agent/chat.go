package agent

import (
	"context"
	"errors"
	"time"
)

// One process belongs to one attempt. Probe never opens a session.
type ChatAdapter interface {
	Probe(context.Context, Launch) Diagnosis
	Start(context.Context, Launch) (Process, error)
}

type Launch struct {
	Dir, Path                    string
	Env                          []string // nil inherits the daemon's environment
	BotID, ConversationID, RunID string
	Attempt                      int
	Profile                      Profile
	Resume                       SessionRef
	NativeTurn                   string   // expected last turn on resume
	Added                        []string // messages handed to that turn, for its history
	HistoryOnly                  bool
	Project                      bool // a person's own chat in a folder, not a bot's
	Ask                          bool // leave permissions to the agent's settings and ask the owner
	// Register the group before opening or resuming a session.
	OnStart func(pid int) error
	// Only a verified limit for this turn supplies a reset time.
	ReadReset func(path, nativeTurn string) time.Time
}

type SessionRef struct {
	Agent    string `json:"agent"`
	ID       string `json:"id"`
	Path     string `json:"path,omitempty"`
	Provider string `json:"provider,omitempty"`
}

type Diagnosis struct {
	Stage        string   `json:"stage"`
	Code         string   `json:"code,omitempty"`
	Message      string   `json:"message,omitempty"`
	Action       string   `json:"action,omitempty"`
	Version      string   `json:"version,omitempty"`
	Provider     string   `json:"provider,omitempty"`
	AuthRequired *bool    `json:"authRequired,omitempty"`
	Login        string   `json:"login,omitempty"` // signed_in, signed_out, not_required or unknown
	Capabilities []string `json:"capabilities,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`

	ActualProfile Profile `json:"actualProfile,omitzero"`
	ModelName     string  `json:"modelName,omitempty"`
}

func (d *Diagnosis) Error() string { return d.Message }

// ErrNotTaken means that the agent refused a message for the running turn.
var ErrNotTaken = errors.New("the agent did not take the message")

// Send reports the write. Only Accepted confirms receipt.
// Add hands a message to the running turn. Only Added confirms that the agent
// has it. A turn that ends without Added never saw the message.
// Wait observes the leader independently of EOF and the turn result.
type Process interface {
	Events() <-chan ChatEvent
	History(context.Context, SessionRef, string, string) (HistoryPage, error)
	Send(Input) error
	Add(ctx context.Context, id string, input Input) error
	Answer(questionID string, answers map[string][]string) error
	Interrupt(nativeTurn string) error
	CloseInput() error
	Wait() Exit
	StopGroup() error
	CloseReaders() error
}

type Exit struct {
	Err        error
	GroupAlive bool
}

type Input struct {
	Message, Context string
	Profile          Profile
	Images           []string // private local paths
}

type HistoryPage struct {
	Turns []HistoryTurn
	Next  string
}

type HistoryTurn struct {
	NativeTurn, Status string
	Added              []string // messages that joined the turn while it ran
	Items              []ChatEvent
	Result             ChatEvent
}

type EventKind string

const (
	Opened         EventKind = "opened"
	Session        EventKind = "session"
	Accepted       EventKind = "accepted"
	Rejected       EventKind = "rejected"
	Added          EventKind = "added" // ItemID is the ID given to Add
	TextDelta      EventKind = "textDelta"
	TextComplete   EventKind = "textComplete"
	ToolStart      EventKind = "toolStart"
	ToolOutput     EventKind = "toolOutput"
	ToolEnd        EventKind = "toolEnd"
	Question       EventKind = "question"
	Resolved       EventKind = "resolved"
	Compacted      EventKind = "compacted"
	Warning        EventKind = "warning"
	Completed      EventKind = "completed"
	Failed         EventKind = "failed"
	Interrupted    EventKind = "interrupted"
	TransportError EventKind = "transportError"
)

type ChatEvent struct {
	Kind                              EventKind
	Session                           SessionRef
	NativeTurn, ItemID, Parent, Phase string
	Actual                            Profile
	History                           *HistoryPage
	Text                              string
	Tool                              *Tool
	QuestionID                        string
	Questions                         []QuestionField
	Diagnosis                         *Diagnosis
	Silent                            bool
	ResetAt                           time.Time
}

type QuestionField struct {
	ID          string           `json:"id"`
	Header      string           `json:"header"`
	Question    string           `json:"question"`
	Detail      string           `json:"-"` // what a permission is for: a command, a diff or a plan
	IsOther     bool             `json:"isOther"`
	IsSecret    bool             `json:"isSecret"`
	MultiSelect bool             `json:"multiSelect"`
	Number      bool             `json:"-"`
	Options     []QuestionOption `json:"options"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type Tool struct {
	Name, Command, Status, Output string
	ExitCode                      *int
	Changes                       []FileChange
}

type FileChange struct {
	Path, Diff string
}
