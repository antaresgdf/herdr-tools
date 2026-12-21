package agent

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type claudeRow struct {
	Type, UUID, Error string
	Sidechain         bool `json:"isSidechain"`
	Meta              bool `json:"isMeta"`
	Message           claudeMessage
	Attachment        struct {
		Type   string
		Source string `json:"source_uuid"`
	}
}

func (l Launch) lookup(key string) string {
	env := l.Env
	if env == nil {
		env = os.Environ()
	}
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], key+"="); ok {
			return value
		}
	}
	return ""
}

// transcript reads the session Claude Code saves. Its UUID is unique across projects.
func (l Launch) transcript(id string) ([]claudeRow, error) {
	dir := l.lookup("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(l.lookup("HOME"), ".claude")
	}
	paths, err := filepath.Glob(filepath.Join(dir, "projects", "*", id+".jsonl"))
	if err != nil || len(paths) == 0 {
		return nil, errors.Join(err, os.ErrNotExist)
	}
	f, err := os.Open(paths[0])
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []claudeRow
	for lines := bufio.NewReader(f); ; {
		line, err := lines.ReadBytes('\n')
		var r claudeRow
		var mismatch *json.UnmarshalTypeError
		if bad := json.Unmarshal(line, &r); (bad == nil || errors.As(bad, &mismatch)) && !r.Sidechain && (r.Type == "user" || r.Type == "assistant" || r.Attachment.Type == "queued_command") {
			rows = append(rows, r)
		}
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// claudeHistory confirms a turn without starting the CLI: a resumed session runs project hooks.
type claudeHistory struct {
	launch Launch
	events chan ChatEvent
	once   sync.Once
}

func (h *claudeHistory) Events() <-chan ChatEvent { return h.events }
func (h *claudeHistory) Send(Input) error         { return errors.New("history only") }
func (h *claudeHistory) Add(context.Context, string, Input) error {
	return errors.New("history only")
}
func (h *claudeHistory) Interrupt(string) error { return errors.New("history only") }
func (h *claudeHistory) Wait() Exit             { return Exit{} }
func (h *claudeHistory) StopGroup() error       { return nil }
func (h *claudeHistory) CloseReaders() error    { return nil }
func (h *claudeHistory) CloseInput() error {
	h.once.Do(func() { close(h.events) })
	return nil
}
func (h *claudeHistory) Answer(string, map[string][]string) error { return errors.New("history only") }

// History finds the expected turn. Without a clear end it returns no result.
func (h *claudeHistory) History(_ context.Context, ref SessionRef, expected, _ string) (HistoryPage, error) {
	rows, err := h.launch.transcript(ref.ID)
	if err != nil {
		return HistoryPage{}, err
	}
	turn := claudeTurn{id: expected}
	row := HistoryTurn{NativeTurn: expected}
	found, done := false, false
	var failed, stopped bool
	for _, r := range rows {
		if r.Type == "user" && r.UUID == expected {
			found = true
			continue
		}
		if !found {
			continue
		}
		// A message added to the turn: Claude read it at a step or answered it last.
		if id := cmp.Or(r.Attachment.Source, r.UUID); slices.Contains(h.launch.Added, id) {
			row.Added, done = append(row.Added, id), false
			continue
		}
		if r.Type == "attachment" {
			continue
		}
		if r.Type == "user" {
			text := r.Message.Content.text()
			if strings.HasPrefix(text, "[Request interrupted by user") {
				stopped = true
				break
			}
			if text != "" && !r.Meta {
				break // The next turn.
			}
			done = false
			continue
		}
		if r.Error != "" {
			turn.failure, turn.detail, failed = r.Error, r.Message.Content.text(), true
			continue
		}
		for _, b := range r.Message.Content {
			switch b.Type {
			case "text":
				turn.text, done = b.Text, true
			case "tool_use":
				done = false
			}
		}
	}
	if !found {
		return HistoryPage{}, errors.New("expected turn missing from history")
	}
	switch {
	case stopped:
		row.Result = ChatEvent{Kind: Interrupted, NativeTurn: expected}
	case failed:
		row.Result = turn.result(claudeFrame{IsError: true}, false)
	case done:
		row.Result = turn.result(claudeFrame{Subtype: "success", Result: turn.text}, false)
	}
	row.Result.Session, row.Status = ref, string(row.Result.Kind)
	return HistoryPage{Turns: []HistoryTurn{row}}, nil
}
