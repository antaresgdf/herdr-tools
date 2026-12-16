package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

type codexParams struct {
	ThreadID, TurnID, ItemID, Delta, Message, Summary string
	Turn                                              codexTurn
	Item                                              codexItem
	RequestID                                         json.RawMessage
	Questions                                         []QuestionField
}

type codexTurn struct {
	ID, Status string
	Error      *struct {
		Message        string
		CodexErrorInfo json.RawMessage
	}
}

type codexItem struct {
	ID, Type, Phase, Text, Status, Command, AggregatedOutput, Tool string
	ExitCode                                                       *int
	Changes                                                        []FileChange
}

type codexQuestion struct {
	id       json.RawMessage
	event    ChatEvent
	answered bool
}

func (p *codexProcess) Answer(id string, answers map[string][]string) error {
	p.mu.Lock()
	q := p.questions[id]
	if q == nil || q.answered || p.stop != nil || p.finished {
		p.mu.Unlock()
		return errors.New("question is no longer open")
	}
	result := params{}
	for _, field := range q.event.Questions {
		a := answers[field.ID]
		if len(a) != 1 || a[0] == "" || !field.IsOther && len(field.Options) > 0 && !slices.ContainsFunc(field.Options, func(o QuestionOption) bool { return o.Label == a[0] }) {
			p.mu.Unlock()
			return fmt.Errorf("invalid answer for %q", field.ID)
		}
		result[field.ID] = params{"answers": a}
	}
	q.answered = true
	p.mu.Unlock()
	return p.write(params{"id": q.id, "result": params{"answers": result}})
}

func (p *codexProcess) finish(e ChatEvent) {
	clear(p.questions)
	p.end(e)
}

func (p *codexProcess) handle(f codexFrame) error {
	if f.Method == "" {
		key := string(f.ID)
		if reply := p.calls[key]; reply != nil {
			delete(p.calls, key)
			reply <- f
		} else if key == `"send"` && p.sent && p.turn == "" && !p.finished {
			if f.Error != nil {
				p.finish(ChatEvent{Kind: Rejected, Diagnosis: &Diagnosis{Stage: "send", Code: "rejected", Message: f.Error.Message}})
				return nil
			}
			var r struct{ Turn codexTurn }
			if err := json.Unmarshal(f.Result, &r); err != nil {
				return err
			}
			if r.Turn.ID == "" {
				return errors.New("turn/start returned no turn id")
			}
			p.turn = r.Turn.ID
			p.emit(ChatEvent{Kind: Accepted})
			for _, early := range p.early {
				if err := p.handle(early); err != nil {
					return err
				}
			}
			p.early = nil
		} else if key == `"stop"` && f.Error != nil && !p.finished {
			p.emit(ChatEvent{Kind: Warning, Text: f.Error.Message})
		}
		return nil
	}
	a := f.Params
	if len(f.ID) > 0 && (f.Method != "item/tool/requestUserInput" || !p.sent || a.ThreadID != p.session.ID || a.TurnID == "" || len(a.Questions) == 0 || p.finished || p.turn != "" && a.TurnID != p.turn) {
		message := "Unsupported Codex request: " + f.Method
		if err := p.write(params{"id": f.ID, "error": params{"code": -32601, "message": message}}); err != nil {
			return err
		}
		if !p.finished {
			p.finish(ChatEvent{Kind: Failed, Diagnosis: &Diagnosis{Stage: "protocol", Code: "incompatible", Message: message}})
		}
		return errors.New(message)
	}
	if p.finished || a.ThreadID != "" && p.session.ID != "" && a.ThreadID != p.session.ID {
		return nil
	}
	switch f.Method {
	case "warning", "configWarning":
		p.emit(ChatEvent{Kind: Warning, Text: cmp.Or(a.Message, a.Summary)})
		return nil
	case "serverRequest/resolved":
		for id, q := range p.questions {
			if string(q.id) == string(a.RequestID) {
				delete(p.questions, id)
				p.emit(ChatEvent{Kind: Resolved, QuestionID: id, ItemID: q.event.ItemID, NativeTurn: q.event.NativeTurn})
				break
			}
		}
		return nil
	case "item/tool/requestUserInput":
		if len(f.ID) == 0 {
			return nil
		}
		p.serial++
		id := "q" + strconv.Itoa(p.serial)
		e := ChatEvent{Kind: Question, QuestionID: id, Questions: a.Questions, ItemID: a.ItemID, NativeTurn: a.TurnID}
		p.questions[id] = &codexQuestion{id: f.ID, event: e}
		p.emit(e)
		return nil
	}
	if !p.sent || a.ThreadID != p.session.ID {
		return nil
	}
	if p.turn == "" {
		p.early = append(p.early, f)
		return nil
	}
	turn := cmp.Or(a.Turn.ID, a.TurnID)
	if turn != p.turn {
		if f.Method == "turn/started" {
			return errors.New("turn/started does not match turn/start")
		}
		return nil
	}
	switch f.Method {
	case "turn/completed":
		result := a.Turn.result(p.answer)
		if result.Kind == "" {
			return errors.New("unrecognized turn status")
		}
		p.finish(result)
	case "item/agentMessage/delta":
		p.emit(ChatEvent{Kind: TextDelta, ItemID: a.ItemID, Phase: p.phases[a.ItemID], Text: a.Delta})
	case "item/commandExecution/outputDelta", "item/fileChange/outputDelta", "item/mcpToolCall/progress":
		p.emit(ChatEvent{Kind: ToolOutput, ItemID: a.ItemID, Text: cmp.Or(a.Delta, a.Message)})
	case "item/started", "item/completed":
		if a.Item.Type == "agentMessage" {
			p.phases[a.Item.ID] = a.Item.Phase
		}
		if e := a.Item.event(f.Method == "item/started", &p.answer); e.Kind != "" {
			p.emit(e)
		}
	case "thread/compacted":
		p.emit(ChatEvent{Kind: Compacted})
	}
	return nil
}

type codexAnswer struct {
	id, text string
	phased   bool
}

func (i codexItem) event(start bool, answer *codexAnswer) ChatEvent {
	e := ChatEvent{ItemID: i.ID, Phase: i.Phase}
	switch i.Type {
	case "agentMessage":
		if !start {
			e.Kind, e.Text = TextComplete, i.Text
			// The first phase invalidates all unphased candidates.
			if i.Phase != "" && !answer.phased {
				*answer = codexAnswer{phased: true}
			}
			if !answer.phased || i.Phase == "final_answer" {
				answer.id, answer.text = i.ID, i.Text
			}
		}
	case "contextCompaction":
		if !start {
			e.Kind = Compacted
		}
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "webSearch", "imageView", "imageGeneration":
		e.Kind = ToolEnd
		if start {
			e.Kind = ToolStart
		}
		e.Tool = &Tool{Name: cmp.Or(i.Tool, i.Type), Command: i.Command, Status: i.Status, Output: i.AggregatedOutput, ExitCode: i.ExitCode, Changes: i.Changes}
	}
	return e
}

func (t codexTurn) result(answer codexAnswer) ChatEvent {
	e := ChatEvent{NativeTurn: t.ID}
	fail := func(code, message string) {
		e.Kind = Failed
		e.Diagnosis = &Diagnosis{Stage: "turn", Code: code, Message: message}
	}
	switch t.Status {
	case "completed":
		e.Kind, e.ItemID = Completed, answer.id
		switch answer.text {
		case "":
			fail("empty_answer", "Codex returned no final answer.")
		case "NO_REPLY":
			e.Silent = true
		default:
			e.Text = answer.text
		}
	case "interrupted":
		e.Kind = Interrupted
	case "failed":
		fail("agent_error", "Codex failed.")
		if t.Error == nil {
			break
		}
		e.Diagnosis.Message = t.Error.Message
		info := t.Error.CodexErrorInfo
		var http struct{ HTTPConnectionFailed struct{ HTTPStatusCode int } }
		if string(info) == `"usageLimitExceeded"` {
			e.Diagnosis.Code = "limit"
		} else if json.Unmarshal(info, &http) == nil {
			switch http.HTTPConnectionFailed.HTTPStatusCode {
			case 401, 403, 404:
				e.Diagnosis.Code = "server_refused"
				e.Diagnosis.Action = "Check access with the provider."
			}
		}
	}
	return e
}
