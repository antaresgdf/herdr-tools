// Package botjournal records conversations in daily JSON lines files.
package botjournal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun"
)

type Event struct {
	Bot            string          `json:"bot,omitempty"`
	Conversation   string          `json:"conversation,omitempty"`
	Segment        string          `json:"segment,omitempty"`
	Attempt        int             `json:"attempt,omitempty"`
	MessageID      string          `json:"messageId,omitempty"`
	InputID        string          `json:"inputId,omitempty"`
	Added          string          `json:"added,omitempty"` // run of the message that joined this turn
	AutomationName string          `json:"automationName,omitempty"`
	Item           int             `json:"item,omitempty"`
	ItemID         string          `json:"itemId,omitempty"`
	QuestionID     string          `json:"questionId,omitempty"`
	Author         string          `json:"author,omitempty"`
	Title          string          `json:"title,omitempty"`
	Profile        agent.Profile   `json:"profile,omitzero"`
	ActualProfile  agent.Profile   `json:"actualProfile,omitzero"`
	Provider       string          `json:"provider,omitempty"`
	SessionPath    string          `json:"sessionPath,omitempty"`
	LastNativeTurn string          `json:"lastNativeTurn,omitempty"`
	ContextDigest  string          `json:"contextDigest,omitempty"`
	NeedsContext   bool            `json:"needsContext,omitempty"`
	Handoff        *Handoff        `json:"handoff,omitempty"`
	Phase          string          `json:"phase,omitempty"`
	Status         string          `json:"status,omitempty"`
	Partial        bool            `json:"partial,omitempty"`
	Silent         bool            `json:"silent,omitempty"`
	WaitItem       bool            `json:"waitItem,omitempty"`
	Reconcile      bool            `json:"reconcile,omitempty"`
	Part           int             `json:"part,omitempty"`
	Offset         int             `json:"offset,omitempty"`
	Files          []string        `json:"files,omitempty"`
	Kind           string          `json:"kind,omitempty"`
	Name           string          `json:"name,omitempty"`
	Input          string          `json:"input,omitempty"`
	Output         string          `json:"output,omitempty"`
	Error          string          `json:"error,omitempty"`
	Truncated      bool            `json:"truncated,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	Fields         []QuestionField `json:"fields,omitempty"`
	Next           Position        `json:"-"`
	At             time.Time       `json:"at"`
	Terminal       string          `json:"terminal,omitempty"`
	Session        string          `json:"session,omitempty"`
	Event          string          `json:"event"`
	Agent          string          `json:"agent,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	Turn           string          `json:"turn,omitempty"`
	ResetAt        time.Time       `json:"resetAt,omitzero"`
	Run            string          `json:"run,omitempty"`
	Number         int             `json:"number,omitempty"`
	Text           *string         `json:"text,omitempty"`
	Origin         string          `json:"origin,omitempty"`
	Via            string          `json:"via,omitempty"`

	Dedicated bool `json:"dedicated,omitempty"`
}

func appendJournal(ctx context.Context, b bot.Bot, expected Position, e Event) (Position, error) {
	dir, err := os.Open(filepath.Join(b.State, "journal"))
	if err != nil {
		return Position{}, err
	}
	defer dir.Close()
	if err := bothist.Flock(ctx, dir); err != nil {
		return Position{}, err
	}
	end, err := Scan(b.State, expected, func(error) {}, func(Event, Position) {})
	if err != nil {
		return Position{}, err
	}
	if end != expected {
		return Position{}, ErrJournalChanged
	}
	// Keep journal positions monotonic across clock changes.
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return Position{}, err
	}
	file := e.At.UTC().Format(time.DateOnly) + ".jsonl"
	for _, name := range names {
		if strings.HasSuffix(name, ".jsonl") {
			file = max(file, name)
		}
	}
	f, err := os.OpenFile(filepath.Join(dir.Name(), file), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return Position{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Position{}, err
	}
	// Separate a torn last line from the new event.
	if info.Size() > 0 {
		var tail [1]byte
		if _, err := f.ReadAt(tail[:], info.Size()-1); err != nil {
			return Position{}, err
		}
		if tail[0] != '\n' {
			if _, err := f.WriteString("!\n"); err != nil {
				return Position{}, err
			}
		}
	}
	if err := json.NewEncoder(f).Encode(e); err != nil {
		return Position{}, err
	}
	info, err = f.Stat()
	if err != nil {
		return Position{}, err
	}
	return Position{file, info.Size()}, nil
}

type Position struct {
	File   string `json:"file"`
	Offset int64  `json:"offset"`
}

func (p Position) decode(line []byte, warn func(error)) (Event, bool) {
	var e Event
	if err := json.Unmarshal(line, &e); err != nil {
		warn(fmt.Errorf("%s at byte %d: %w", p.File, p.Offset, err))
		return Event{}, false
	}
	return e, true
}

// Read skips and reports malformed complete lines. Partial lines wait for a newline.
func Read(state string, pos Position, warn func(error)) ([]Event, Position, error) {
	var events []Event
	end, err := Scan(state, pos, warn, func(e Event, _ Position) { events = append(events, e) })
	if err != nil {
		return nil, end, err
	}
	return events, end, nil
}

// Scan visits each complete event with its byte position in the journal.
func Scan(state string, pos Position, warn func(error), visit func(Event, Position)) (Position, error) {
	return scan(state, pos, Position{}, warn, visit)
}

func scan(state string, pos, through Position, warn func(error), visit func(Event, Position)) (Position, error) {
	dir := filepath.Join(state, "journal")
	files, err := os.ReadDir(dir)
	if err != nil {
		return pos, err
	}
	for _, file := range files {
		name := file.Name()
		if through.File != "" && name > through.File {
			break
		}
		if name < pos.File || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		if name != pos.File {
			pos = Position{File: name}
		}
		f, err := os.Open(filepath.Join(dir, pos.File))
		if err != nil {
			return pos, err
		}
		_, err = f.Seek(pos.Offset, io.SeekStart)
		reader := bufio.NewReader(f)
		for err == nil && (pos.File != through.File || pos.Offset < through.Offset) {
			var line []byte
			line, err = reader.ReadBytes('\n')
			if err != nil {
				break
			}
			if e, ok := pos.decode(line, warn); ok {
				if e.Conversation != "" {
					e.Next = Position{pos.File, pos.Offset + int64(len(line))}
				}
				visit(e, pos)
			}
			pos.Offset += int64(len(line))
		}
		f.Close()
		if err != io.EOF {
			return pos, err
		}
	}
	return pos, nil
}

type Session struct {
	Session string    `json:"session"`
	At      time.Time `json:"at"`
}

type Chats struct {
	Conversations []Chat           `json:"conversations"`
	Sessions      []Session        `json:"sessions"`
	Runs          []botrun.Summary `json:"runs"`
}

func List(root string, b bot.Bot, all bool, warn func(error)) (Chats, error) {
	runs, err := botrun.List(root)
	if runs == nil {
		return Chats{}, err
	}
	if err != nil {
		warn(err)
	}
	events, _, err := Read(b.State, Position{}, warn)
	if err != nil {
		return Chats{}, err
	}
	// Old journal files are removed, so only the saved state knows every conversation.
	var saved Snapshot
	data, err := os.ReadFile(filepath.Join(b.State, "state.json"))
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Chats{}, fmt.Errorf("state.json: %w", err)
	}
	out := Chats{Conversations: saved.Chats(b), Sessions: []Session{}, Runs: botrun.History(runs, b.ID, "", all)}
	current := (Snapshot{}).Advance(events, Position{})
	for _, c := range current.Conversations {
		if !c.Dedicated && c.CurrentSegment.SessionID != "" {
			out.Sessions = append(out.Sessions, Session{Session: c.CurrentSegment.SessionID, At: c.LastActivityAt})
		}
	}
	slices.SortFunc(out.Sessions, func(a, b Session) int { return b.At.Compare(a.At) })
	return out, nil
}

type Detail struct {
	Run     *botrun.Run `json:"run,omitempty"`
	Journal []Event     `json:"journal"`
}

var ErrRunNotFound = errors.New("Run not found.")

func Show(root string, b bot.Bot, session, id, view string, warn func(error)) (Detail, error) {
	out := Detail{Journal: []Event{}}
	if id != "" {
		r, err := botrun.Load(root, id)
		if errors.Is(err, os.ErrNotExist) || err == nil && r.Bot != b.ID {
			return out, ErrRunNotFound
		}
		if err != nil {
			return out, fmt.Errorf("%s.json: %w", id, err)
		}
		out.Run = &r
		if view == "summary" {
			if text := []rune(r.Precheck.Output); len(text) > 4096 {
				r.Precheck.Output = string(text[:4096]) + "…"
			}
			return out, nil
		}
		if view == "journal" {
			r.Precheck.Output = ""
		}
	}
	events, _, err := Read(b.State, Position{}, warn)
	if err != nil {
		return out, err
	}
	for _, e := range events {
		if id != "" && e.Run == id || session != "" && e.Session == session {
			out.Journal = append(out.Journal, e)
		}
	}
	if session != "" && len(out.Journal) == 0 {
		return out, fmt.Errorf("session %q: %w", session, os.ErrNotExist)
	}
	return out, nil
}
