package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

type claudeFrame struct {
	Type, Subtype, State, Error, Result string
	SessionID                           string   `json:"session_id"`
	Parent                              string   `json:"parent_tool_use_id"`
	CommandUUID                         string   `json:"command_uuid"`
	RequestID                           string   `json:"request_id"`
	IsError                             bool     `json:"is_error"`
	Inputs                              []string `json:"user_message_uuids"`
	Errors                              []string
	Response                            claudeReply
	Request                             claudeRequest
	Event                               struct {
		Type    string
		Index   int
		Message struct{ ID string }
		Block   struct{ Type string } `json:"content_block"`
		Delta   struct{ Type, Text string }
	}
	Message claudeMessage
	Limit   struct {
		Status   string
		ResetsAt int64
	} `json:"rate_limit_info"`
	ToolResult struct {
		Patch []struct{ Lines []string } `json:"structuredPatch"`
	} `json:"tool_use_result"`
}

type claudeMessage struct {
	ID      string
	Content claudeContent
}

// A user message may hold plain text instead of blocks.
type claudeContent []claudeBlock

func (c *claudeContent) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil {
		*c = claudeContent{{Type: "text", Text: text}}
		return nil
	}
	return json.Unmarshal(data, (*[]claudeBlock)(c))
}

func (c claudeContent) text() string {
	var parts []string
	for _, b := range c {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

type claudeBlock struct {
	Type, ID, Name, Text string
	Input                json.RawMessage
	ToolUseID            string `json:"tool_use_id"`
	IsError              bool   `json:"is_error"`
	Content              claudeContent
}

type claudeRequest struct {
	Subtype, Message string
	Tool             string `json:"tool_name"`
	Input            json.RawMessage
	Server           string `json:"mcp_server_name"`
	Mode             string
	Schema           struct {
		Properties map[string]struct {
			Type, Title, Description string
			Enum                     []string
		}
	} `json:"requested_schema"`
}

type claudeQuestion struct {
	request string
	ask     claudeRequest
	fields  []QuestionField
}

// claudeTurn follows the main agent. Subagents report through its tool results.
type claudeTurn struct {
	id, message     string
	open            []string // text blocks streamed but not yet repeated whole
	serial          int
	answer, text    string // last whole text block
	failure, detail string
	resets          time.Time
	tools           map[string]bool
}

func (p *claudeProcess) handle(f claudeFrame) error {
	t := &p.turnState
	switch f.Type {
	case "control_response":
		if reply := p.calls[f.Response.RequestID]; reply != nil {
			delete(p.calls, f.Response.RequestID)
			reply <- f.Response
		}
		return nil
	case "control_request":
		return p.request(f)
	case "control_cancel_request":
		for id, q := range p.questions {
			if q.request == f.RequestID {
				delete(p.questions, id)
				p.emit(ChatEvent{Kind: Resolved, QuestionID: id})
			}
		}
		return nil
	}
	if p.finished || !p.sent || f.SessionID != "" && f.SessionID != p.session.ID {
		return nil
	}
	if f.Type == "command_lifecycle" {
		if f.CommandUUID == t.id && p.turn == "" && f.State == "queued" {
			p.turn = t.id
			p.emit(ChatEvent{Kind: Accepted, Actual: p.actual})
		}
		return nil
	}
	// A result left by an earlier process precedes this turn.
	if p.turn == "" || f.Parent != "" {
		return nil
	}
	switch f.Type {
	case "system":
		if f.Subtype == "compact_boundary" {
			p.emit(ChatEvent{Kind: Compacted})
		}
	case "rate_limit_event":
		if f.Limit.Status == "rejected" && f.Limit.ResetsAt > 0 {
			t.resets = time.Unix(f.Limit.ResetsAt, 0)
		}
	case "stream_event":
		e := f.Event
		switch {
		case e.Type == "message_start":
			t.message, t.open = e.Message.ID, nil
		case e.Type == "content_block_start" && e.Block.Type == "text":
			t.open = append(t.open, t.message+"/"+strconv.Itoa(e.Index))
		case e.Type == "content_block_delta" && e.Delta.Type == "text_delta" && len(t.open) > 0 && e.Delta.Text != "":
			p.emit(ChatEvent{Kind: TextDelta, ItemID: t.open[len(t.open)-1], Text: e.Delta.Text})
		}
	case "assistant":
		if f.Error != "" {
			t.failure, t.detail = f.Error, f.Message.Content.text()
			return nil
		}
		for _, b := range f.Message.Content {
			p.block(b)
		}
	case "user":
		for _, b := range f.Message.Content {
			if b.Type == "tool_result" && t.tools[b.ToolUseID] {
				delete(t.tools, b.ToolUseID)
				tool := &Tool{Status: "completed", Output: b.Content.text()}
				if b.IsError {
					tool.Status = "failed"
				}
				if len(f.ToolResult.Patch) > 0 {
					tool.Output = ""
					for _, hunk := range f.ToolResult.Patch {
						tool.Output += strings.Join(hunk.Lines, "\n") + "\n"
					}
				}
				p.emit(ChatEvent{Kind: ToolEnd, ItemID: b.ToolUseID, Tool: tool})
			}
		}
	case "result":
		if len(f.Inputs) == 0 || slices.Contains(f.Inputs, t.id) {
			p.finish(t.result(f, p.stop != nil))
		}
	}
	return nil
}

func (p *claudeProcess) finish(e ChatEvent) {
	clear(p.questions)
	p.end(e)
}

func (p *claudeProcess) block(b claudeBlock) {
	t := &p.turnState
	switch b.Type {
	case "text":
		if b.Text == "" {
			return
		}
		t.serial++
		id := "text/" + strconv.Itoa(t.serial)
		if len(t.open) > 0 {
			id, t.open = t.open[0], t.open[1:]
		}
		t.answer, t.text = id, b.Text
		p.emit(ChatEvent{Kind: TextComplete, ItemID: id, Text: b.Text})
	case "tool_use":
		// The question card already stands for this call.
		if b.Name != "AskUserQuestion" {
			t.tools[b.ID] = true
			p.emit(ChatEvent{Kind: ToolStart, ItemID: b.ID, Tool: claudeTool(b)})
		}
	}
}

// claudeTool names calls as the Codex adapter does, so the chat needs one vocabulary.
func claudeTool(b claudeBlock) *Tool {
	var in struct {
		Command, Pattern, Path, URL, Query, Skill, Description, Prompt string
		File                                                           string `json:"file_path"`
		Notebook                                                       string `json:"notebook_path"`
	}
	_ = json.Unmarshal(b.Input, &in) // Unknown arguments stay out of the title.
	tool := &Tool{Name: b.Name, Status: "inProgress"}
	switch b.Name {
	case "Bash":
		tool.Name, tool.Command = "commandExecution", in.Command
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		tool.Name, tool.Changes = "fileChange", []FileChange{{Path: cmp.Or(in.File, in.Notebook)}}
	case "WebSearch", "WebFetch":
		tool.Name, tool.Command = "webSearch", cmp.Or(in.Query, in.URL)
	case "Read", "Glob", "Grep", "LS", "Skill":
		tool.Command = cmp.Or(in.File, in.Pattern, in.Path, in.Skill)
	case "Agent", "Task":
		tool.Command = cmp.Or(in.Description, in.Prompt)
	}
	return tool
}

func (t *claudeTurn) result(f claudeFrame, stopped bool) ChatEvent {
	e := ChatEvent{NativeTurn: t.id}
	if f.Subtype == "success" && !f.IsError {
		e.Kind, e.Text = Completed, f.Result
		if strings.TrimSpace(t.text) == strings.TrimSpace(f.Result) {
			e.ItemID = t.answer
		}
		switch strings.TrimSpace(f.Result) {
		case "":
			e.Kind, e.Diagnosis = Failed, &Diagnosis{Stage: "turn", Code: "empty_answer", Message: "Claude Code returned no final answer."}
		case "NO_REPLY":
			e.Text, e.Silent = "", true
		}
		return e
	}
	if stopped {
		e.Kind = Interrupted
		return e
	}
	e.Kind = Failed
	d := &Diagnosis{Stage: "turn", Code: "agent_error", Message: cmp.Or(t.detail, f.Result, strings.Join(f.Errors, " "), "Claude Code failed.")}
	switch {
	case t.failure == "authentication_failed":
		d.Code, d.Action = "server_refused", "Run "+claudeSpec().login+"."
	case t.failure == "rate_limit" && !t.resets.IsZero():
		d.Code, e.ResetAt = "limit", t.resets
	}
	e.Diagnosis = d
	return e
}

// request turns what the CLI asks into a question card. Full permissions were
// granted with the home, so only what Claude still asks about gets here.
func (p *claudeProcess) request(f claudeFrame) error {
	r := f.Request
	q := claudeQuestion{request: f.RequestID, ask: r}
	switch {
	case p.finished || !p.sent:
	case r.Subtype == "can_use_tool" && r.Tool == "AskUserQuestion":
		var in struct{ Questions []QuestionField }
		if err := json.Unmarshal(r.Input, &in); err != nil {
			return err
		}
		for i, field := range in.Questions {
			field.ID, field.IsOther = strconv.Itoa(i), true
			q.fields = append(q.fields, field)
		}
	case r.Subtype == "can_use_tool":
		tool := claudeTool(claudeBlock{Name: r.Tool, Input: r.Input})
		q.fields = []QuestionField{{ID: "0", Header: "Permission", Question: strings.TrimSpace("Allow " + r.Tool + "? " + tool.Command),
			Options: []QuestionOption{{Label: "Allow"}, {Label: "Deny"}}}}
	case r.Subtype == "elicitation" && r.Mode != "url":
		for _, name := range slices.Sorted(maps.Keys(r.Schema.Properties)) {
			v := r.Schema.Properties[name]
			field := QuestionField{ID: name, Header: cmp.Or(r.Server, "MCP"), Question: cmp.Or(v.Description, v.Title, name), IsOther: len(v.Enum) == 0 && v.Type != "boolean",
				Number: v.Type == "number" || v.Type == "integer"}
			if len(r.Schema.Properties) == 1 && r.Message != "" {
				field.Question = r.Message
			}
			for _, label := range v.Enum {
				field.Options = append(field.Options, QuestionOption{Label: label})
			}
			if v.Type == "boolean" {
				field.Options = []QuestionOption{{Label: "Yes"}, {Label: "No"}}
			}
			q.fields = append(q.fields, field)
		}
	}
	if len(q.fields) == 0 {
		if r.Subtype == "elicitation" {
			p.emit(ChatEvent{Kind: Warning, Text: strings.TrimSpace("MCP server " + r.Server + " asked for input this chat cannot give. " + r.Message)})
			return p.reply(f.RequestID, params{"action": "cancel"})
		}
		return p.write(params{"type": "control_response", "response": params{"subtype": "error", "request_id": f.RequestID, "error": "unsupported request " + r.Subtype}})
	}
	p.serial++
	id := "q" + strconv.Itoa(p.serial)
	p.questions[id] = q
	p.emit(ChatEvent{Kind: Question, QuestionID: id, Questions: q.fields})
	return nil
}

func (p *claudeProcess) reply(request string, result params) error {
	return p.write(params{"type": "control_response", "response": params{"subtype": "success", "request_id": request, "response": result}})
}

func (p *claudeProcess) Answer(id string, answers map[string][]string) error {
	p.mu.Lock()
	q, ok := p.questions[id]
	if !ok || p.stop != nil || p.finished {
		p.mu.Unlock()
		return errors.New("question is no longer open")
	}
	result, err := q.answer(answers)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	delete(p.questions, id)
	// Claude confirms neither answer. The daemon needs one to close the card.
	p.emit(ChatEvent{Kind: Resolved, QuestionID: id})
	p.mu.Unlock()
	return p.reply(q.request, result)
}

func (q claudeQuestion) answer(answers map[string][]string) (params, error) {
	for _, f := range q.fields {
		a := answers[f.ID]
		if len(a) == 0 || len(a) > 1 && !f.MultiSelect || slices.Contains(a, "") {
			return nil, fmt.Errorf("invalid answer for %q", f.ID)
		}
	}
	if q.ask.Subtype == "elicitation" {
		content := params{}
		for _, f := range q.fields {
			value := answers[f.ID][0]
			switch q.ask.Schema.Properties[f.ID].Type {
			case "boolean":
				content[f.ID] = value == "Yes"
			case "number", "integer":
				n, err := strconv.ParseFloat(value, 64)
				if err != nil {
					return nil, fmt.Errorf("%q needs a number", f.ID)
				}
				content[f.ID] = n
			default:
				content[f.ID] = value
			}
		}
		return params{"action": "accept", "content": content}, nil
	}
	input := params{}
	if err := json.Unmarshal(q.ask.Input, &input); err != nil {
		return nil, err
	}
	if q.ask.Tool != "AskUserQuestion" {
		if answers["0"][0] == "Deny" {
			return params{"behavior": "deny", "message": "The owner declined."}, nil
		}
		return params{"behavior": "allow", "updatedInput": input}, nil
	}
	chosen := params{}
	for _, f := range q.fields {
		chosen[f.Question] = strings.Join(answers[f.ID], ", ")
	}
	input["answers"] = chosen
	return params{"behavior": "allow", "updatedInput": input}, nil
}
