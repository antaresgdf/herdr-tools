package daemon

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
)

type chatSlot struct {
	turn *chatTurn
	view chatSnapshot
	last []byte
}

func (h *home) slot(id string) *chatSlot {
	if h.chats[id] == nil {
		h.chats[id] = &chatSlot{}
	}
	return h.chats[id]
}

func (h *home) busyChat(id string) bool {
	return h.chats[id] != nil && h.chats[id].turn != nil
}

type chatUpdate struct {
	turn          *chatTurn
	view          chatSnapshot
	done, refresh bool
}

type chatDiagnosis struct {
	agent.Diagnosis
	Home        string          `json:"home"` // where the agent works
	Permissions bot.Permissions `json:"permissions"`
	Trusted     bool            `json:"trusted"`
	Saved       bool            `json:"saved"`
}

type chatSnapshot struct {
	Bot          string             `json:"bot"`
	Conversation string             `json:"conversation"`
	Title        string             `json:"title"`
	Dedicated    bool               `json:"dedicated,omitempty"` // belongs to one automation
	Segment      string             `json:"segment"`
	Profile      agent.Profile      `json:"profile"`
	Run          string             `json:"run"`
	Attempt      int                `json:"attempt"`
	MessageID    string             `json:"messageId"`
	State        string             `json:"state"`
	Revision     string             `json:"revision"`
	Through      string             `json:"through"`
	UpdatedAt    time.Time          `json:"updatedAt"`
	Queued       int                `json:"queued"`
	Queue        []queuedMessage    `json:"queue"`
	Paused       bool               `json:"paused,omitempty"` // the queue waits for the owner
	CanStop      bool               `json:"canStop"`
	CanAdd       bool               `json:"canAdd,omitempty"` // the running turn takes queued messages
	Questions    []botjournal.Event `json:"questions"`
	Tools        []botjournal.Event `json:"tools"`
	Tail         *botjournal.Event  `json:"tail,omitempty"`
	Diagnosis    chatDiagnosis      `json:"diagnosis"`
	Warning      string             `json:"warning,omitempty"`
	Status       string             `json:"status,omitempty"`
	Reason       string             `json:"reason,omitempty"`
	ResetAt      time.Time          `json:"resetAt,omitzero"`

	ActualProfile agent.Profile `json:"actualProfile,omitzero"`
}

// queuedMessage waits for a turn. Text is whole unless Truncated.
type queuedMessage struct {
	MessageID string         `json:"messageId"`
	Run       string         `json:"run"`
	Text      string         `json:"text"`
	Files     []string       `json:"files,omitempty"`
	At        time.Time      `json:"at"`
	Via       string         `json:"via,omitempty"`
	Choice    *agent.Profile `json:"choice,omitempty"`
	Editable  bool           `json:"editable"`
	Addable   bool           `json:"addable,omitempty"`
	Adding    bool           `json:"adding,omitempty"` // the running turn has not read it yet
	Truncated bool           `json:"truncated,omitempty"`
}

func snapshot(b bot.Bot, c botjournal.Conversation, access agent.Diagnosis) chatSnapshot {
	permissions := bot.Full
	if b.Asks() {
		permissions = bot.Ask
	}
	v := chatSnapshot{Bot: b.ID, Conversation: c.ID, Title: c.Title, Dedicated: c.Dedicated, Profile: c.Profile, Segment: c.CurrentSegment.ID,
		Run: c.Run, Attempt: c.Attempt, MessageID: c.LastMessageID, Through: c.LastPosition.Cursor(b.ID, c.ID),
		Status: c.Status, Reason: c.Reason, ResetAt: c.ResetAt, ActualProfile: c.ActualProfile, Questions: []botjournal.Event{}, Tools: []botjournal.Event{}, Queue: []queuedMessage{},
		Diagnosis: chatDiagnosis{Diagnosis: access, Home: b.Dir(), Permissions: permissions, Trusted: b.Trusted(), Saved: true}}
	switch {
	case access.Code == "signed_out":
		v.State = "waiting_login"
	case access.Code != "":
		v.State = "error"
	case access.Stage == "checking" || access.Stage == "":
		v.State = "checking"
	case c.Status == "running":
		v.State = "reconciling"
	case c.Status == "waiting_limit":
		v.State = "waiting_limit"
	case c.Status == "error" || c.Status == "timeout":
		v.State = "error"
		v.Diagnosis.Code, v.Diagnosis.Message, v.Diagnosis.Stage = "turn_failed", c.Reason, "turn"
		if c.Reconcile {
			v.Diagnosis.Code, v.Diagnosis.Message, v.Diagnosis.Action = "interrupted", "Turn interrupted.", "Check what was completed before sending another message."
		}
	default:
		v.State = "idle"
	}
	return v
}

func (p *batch) snapshots() {
	counts := map[string]int{}
	queues := map[string][]queuedMessage{}
	for _, r := range p.runs {
		if r.Status != "queued" || r.RunsIn == "worker" {
			continue
		}
		counts[r.Conversation]++
		if r.Source == "owner" {
			queues[r.Conversation] = append(queues[r.Conversation], queuedMessage{MessageID: r.MessageID, Run: r.ID, Text: r.Prompt,
				Files: r.Attachments, At: r.CreatedAt, Via: r.Via, Choice: r.Choice, Editable: r.Editable(), Addable: r.Addable(), Adding: r.Addition != nil})
		}
	}
	for id, c := range p.s.Conversations {
		slot := p.h.slot(id)
		if slot.turn == nil {
			slot.view = snapshot(p.Bot, c, p.access(id))
			slot.view.Paused = !botrun.Hold(p.runs, id, c.PausedAt).IsZero()
			if counts[id] > 0 && slot.view.State == "idle" {
				slot.view.State = "queued"
				if slot.view.Paused {
					slot.view.State = "paused"
				}
			}
		} else {
			p.h.active = true
		}
		slot.view.Queued, slot.view.Queue = counts[id], queues[id]
		if slot.view.Queue == nil {
			slot.view.Queue = []queuedMessage{}
		}
	}
}

func (v chatSnapshot) encode() ([]byte, error) {
	for pass := 0; ; pass++ {
		data, err := json.Marshal(v)
		if err != nil || len(data) < 1<<20 {
			return data, err
		}
		switch pass {
		case 0:
			v.Tail = nil
			v.Tools = []botjournal.Event{}
			v.Queue = slices.Clone(v.Queue)
			for i, q := range v.Queue {
				if text := clip(q.Text, 2000); text != q.Text {
					v.Queue[i].Text, v.Queue[i].Editable, v.Queue[i].Truncated = text, false, true
				}
			}
			v.Title, v.Warning, v.Reason = clip(v.Title, 300), clip(v.Warning, 1000), clip(v.Reason, 1000)
			v.Diagnosis.Message = clip(v.Diagnosis.Message, 1000)
			v.Diagnosis.Warnings = nil
		case 1:
			questions := make([]botjournal.Event, 0, len(v.Questions))
			for _, q := range v.Questions {
				questions = append(questions, botjournal.Event{Event: "question", At: q.At, QuestionID: q.QuestionID, Truncated: true})
			}
			v.Questions = questions
			v.Warning = "Read the complete questions in the journal before answering."
		case 2:
			v.Questions = []botjournal.Event{}
			v.Queue = []queuedMessage{}
			v.MessageID = ""
			v.Profile = agent.Profile{Agent: v.Profile.Agent}
			v.ActualProfile = agent.Profile{}
			v.Diagnosis.Diagnosis = agent.Diagnosis{Stage: "snapshot", Code: "truncated", Message: "Read the full event in the journal."}
		default:
			return nil, errors.New("chat snapshot exceeds 1 MiB")
		}
	}
}

func (d *server) publishChats() error {
	for _, h := range d.homes {
		for _, slot := range h.chats {
			v := slot.view
			if v.Bot == "" {
				continue
			}
			// Ignore publication metadata when comparing with the last write.
			body, err := slot.view.encode()
			if err != nil {
				return err
			}
			if bytes.Equal(body, slot.last) {
				continue
			}
			v.Revision = fmt.Sprintf("%s:%020d", d.instance, d.revision+1)
			v.UpdatedAt = d.Now()
			raw, err := v.encode()
			if err != nil {
				return err
			}
			err = records.Guard(d.Root, syscall.LOCK_SH, func() error {
				if _, err := os.Stat(filepath.Join(d.Root, "state/bots", v.Bot)); err != nil {
					return err
				}
				path := filepath.Join(d.Root, "state/pub", "chat-"+v.Bot+"-"+v.Conversation+".json")
				return records.Replace(path, raw)
			})
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			slot.last = body
			d.revision++
		}
	}
	return nil
}

func (h *home) summary() botView {
	b := h.view
	b.Warnings = h.access.Warnings
	if s := h.chats[b.MainConversation]; s != nil && b.Project == "" {
		v := s.view
		b.ChatState = v.State
		if v.State == "error" || v.State == "waiting_login" {
			b.Error = cmp.Or(b.Error, v.Diagnosis.Message, v.Reason)
			b.Action = v.Diagnosis.Action
		}
	}
	b.Chats = slices.Clone(b.Chats)
	for i, c := range b.Chats {
		if s := h.chats[c.ID]; s != nil {
			b.Chats[i].State = s.view.State
		}
	}
	for id, s := range h.chats {
		if n := len(s.view.Questions); n > 0 {
			b.Questions += n
			b.QuestionChats = append(b.QuestionChats, id)
		}
	}
	slices.Sort(b.QuestionChats)
	b.Needs += b.Questions
	return b
}

func removeChats(root, id string) error {
	dir := filepath.Join(root, "state/pub")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "chat-"+id+"-") && strings.HasSuffix(e.Name(), ".json") {
			err = errors.Join(err, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
	return err
}
