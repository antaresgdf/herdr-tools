package agent

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"herdr-tools/ws/internal/botrun/records"
)

//go:embed pi-guard.js
var piGuard []byte

func piFlags(model, effort string) ([]string, error) {
	flags := flagPairs("--model", model, "--thinking", effort)
	if model == "" {
		return flags, nil
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("Pi model guard: %w", err)
		}
		data = filepath.Join(home, ".local", "share")
	}
	if !filepath.IsAbs(data) {
		return nil, errors.New("Pi model guard: XDG_DATA_HOME must be an absolute path")
	}
	dir := filepath.Join(data, "herdr-tools")
	path := filepath.Join(dir, "pi-guard.js")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("Pi model guard: %w", err)
	}
	if err := records.Replace(path, piGuard); err != nil {
		return nil, fmt.Errorf("Pi model guard: %w", err)
	}
	return append(flags, "--extension", path), nil
}

func piModels(s *modelStream) ([]Model, error) {
	var list struct {
		Models []struct{ Provider, ID, Name string }
	}
	if err := s.piCall(1, map[string]string{"type": "get_available_models"}, &list); err != nil {
		return nil, err
	}
	if list.Models == nil {
		return nil, errors.New("missing get_available_models data")
	}
	if len(list.Models) == 0 {
		return []Model{}, nil
	}
	var state struct {
		Model         struct{ Provider, ID string }
		ThinkingLevel string
	}
	if s.piCall(0, map[string]string{"type": "get_state"}, &state) == nil && state.Model.Provider != "" && state.Model.ID != "" {
		s.current = &AgentDefault{Model: state.Model.Provider + "/" + state.Model.ID, Effort: state.ThinkingLevel}
	}
	models := []Model{}
	for i, row := range list.Models {
		if row.Provider == "" || row.ID == "" || row.Name == "" {
			return nil, errors.New("missing model provider, ID or name")
		}
		m := Model{ID: row.Provider + "/" + row.ID, Name: row.Name}
		if !modelPattern.MatchString(m.ID) {
			continue
		}
		// Pi reports levels only for the current model.
		var selected struct{ Provider, ID string }
		req := map[string]string{"type": "set_model", "provider": row.Provider, "modelId": row.ID}
		if err := s.piCall(2*i+2, req, &selected); err != nil {
			return nil, err
		}
		if selected.Provider != row.Provider || selected.ID != row.ID {
			return nil, fmt.Errorf("set_model did not select %s", m.ID)
		}
		var choices struct{ Levels []string }
		if err := s.piCall(2*i+3, map[string]string{"type": "get_available_thinking_levels"}, &choices); err != nil {
			return nil, err
		}
		if choices.Levels == nil {
			return nil, fmt.Errorf("missing thinking levels for %s", m.ID)
		}
		if !slices.Equal(choices.Levels, []string{"off"}) {
			for _, level := range choices.Levels {
				m.Efforts = append(m.Efforts, Effort{ID: level})
			}
		}
		models = append(models, m)
	}
	return models, nil
}

func (s modelStream) piCall(id int, req map[string]string, result any) error {
	req["id"] = strconv.Itoa(id)
	if err := s.Encode(req); err != nil {
		return err
	}
	for {
		var msg struct {
			Type, ID, Command, Error string
			Success                  bool
			Data                     json.RawMessage
		}
		if err := s.read(&msg); err != nil {
			return err
		}
		if msg.Type != "response" || msg.ID != req["id"] || msg.Command != req["type"] {
			continue
		}
		if !msg.Success {
			return fmt.Errorf("%w: %s: %s", errAgent, msg.Command, msg.Error)
		}
		return json.Unmarshal(msg.Data, result)
	}
}

var piJSON = []string{"--mode", "json", "--no-session", "--no-extensions", "--no-mcp", "--no-context-files"}

func runPi(b Background) (string, error) {
	if b.Schema != "" {
		b.prompt += "\nReturn only the JSON object, without Markdown. JSON Schema follows.\n" + b.Schema
	}
	stdout, err := b.Output(slices.Concat(piJSON, []string{"--skill", "./skills"}, b.flags), nil)
	if err != nil {
		return "", err
	}
	answer, err := piResult(stdout)
	if err != nil {
		return "", fmt.Errorf("%s: %w", b.spec.Name, err)
	}
	return answer, nil
}

// Pi can exit successfully after a failed turn. Only the last attempt counts.
func piResult(stdout string) (string, error) {
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	var end struct {
		Type    string
		Aborted bool
	}
	if json.Unmarshal([]byte(lines[len(lines)-1]), &end) != nil || end.Type != "agent_settled" {
		return "", errors.New("missing agent_settled")
	}
	if end.Aborted {
		return "", errors.New("aborted")
	}
	for i := len(lines) - 2; i >= 0; i-- {
		var event struct {
			Type    string
			Message struct {
				Role, StopReason, ErrorMessage string
				Content                        []struct{ Type, Text string }
			}
			ToolResults []json.RawMessage
		}
		if err := json.Unmarshal([]byte(lines[i]), &event); err != nil {
			return "", err
		}
		switch event.Type {
		case "agent_start", "turn_start", "agent_settled":
			return "", errNoResult
		case "turn_end":
		default:
			continue
		}
		m := event.Message
		if m.StopReason != "stop" {
			return "", errors.New(cmp.Or(m.ErrorMessage, m.StopReason, "incomplete answer"))
		}
		if m.Role != "assistant" || len(event.ToolResults) != 0 {
			return "", errNoResult
		}
		var text []string
		for _, block := range m.Content {
			switch block.Type {
			case "toolCall":
				return "", errors.New("unfinished tool call")
			case "text":
				text = append(text, block.Text)
			}
		}
		answer := strings.Join(text, "\n")
		if strings.TrimSpace(answer) == "" {
			return "", errors.New("empty answer")
		}
		return answer, nil
	}
	return "", errNoResult
}
