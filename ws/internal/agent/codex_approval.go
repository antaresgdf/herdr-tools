package agent

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
)

// codexApproval is what Codex asks before it acts outside its sandbox.
type codexApproval struct {
	Command, Cwd, Reason string
	ServerName           string
	Network              *struct{ Host string } `json:"networkApprovalContext"`
	Amendment            []string               `json:"proposedExecpolicyAmendment"`
	Permissions          json.RawMessage
	Schema               struct {
		Properties map[string]json.RawMessage
	} `json:"requestedSchema"`
	Decisions []json.RawMessage `json:"availableDecisions"`

	method   string
	question string
	detail   string
	options  []QuestionOption
}

// approval reads a permission request, or returns nil for any other one.
func (p *codexProcess) approval(f codexFrame) *codexApproval {
	a := &codexApproval{method: f.Method}
	if json.Unmarshal(f.Params.raw, a) != nil {
		return nil
	}
	a.options = []QuestionOption{{Label: allow}}
	switch f.Method {
	case "item/commandExecution/requestApproval":
		a.question, a.detail = "Run this command?", a.Command
		if a.Cwd != "" && a.Cwd != p.launch.Dir {
			a.detail += "\n\nin " + a.Cwd
		}
		if a.Network != nil {
			a.question = "Allow network access to " + a.Network.Host + "?"
		}
		if a.offers("acceptForSession") {
			a.options = append(a.options, QuestionOption{Label: allowTurn})
		}
		if len(a.Amendment) > 0 && a.offers("acceptWithExecpolicyAmendment") {
			a.options = append(a.options, QuestionOption{Label: allowRule, Description: "Commands that start with " + strings.Join(a.Amendment, " ")})
		}
	case "item/fileChange/requestApproval":
		a.question = "Apply these changes?"
		for _, c := range p.edits[f.Params.ItemID] {
			a.detail += c.Path + "\n" + c.Diff + "\n"
		}
		a.options = append(a.options, QuestionOption{Label: allowTurn})
	case "item/permissions/requestApproval":
		a.question = "Allow more access for this turn?"
		var text bytes.Buffer
		if json.Indent(&text, a.Permissions, "", "  ") != nil {
			return nil
		}
		a.detail = text.String()
	case "mcpServer/elicitation/request":
		a.question = cmp.Or(a.ServerName, "MCP") + " asks for permission"
		if len(a.Schema.Properties) > 0 || f.Params.Message == "" {
			a.options = nil // The chat has no form for it.
			return a
		}
	default:
		return nil
	}
	a.options = append(a.options, QuestionOption{Label: deny})
	return a
}

// offers reports whether Codex takes a decision. Older versions do not list them.
func (a *codexApproval) offers(decision string) bool {
	return len(a.Decisions) == 0 || slices.ContainsFunc(a.Decisions, func(d json.RawMessage) bool { return bytes.Contains(d, []byte(`"`+decision+`"`)) })
}

func (a *codexApproval) field(message string) QuestionField {
	text := strings.TrimSpace(a.question + " " + cmp.Or(a.Reason, message))
	return QuestionField{ID: "0", Header: "Permission", Question: text, Detail: detail(a.detail), Options: a.options}
}

func (a *codexApproval) answer(label string) params {
	switch a.method {
	case "item/permissions/requestApproval":
		if label == allow {
			return params{"permissions": a.Permissions, "scope": "turn"}
		}
		return params{"permissions": params{}, "scope": "turn"}
	case "mcpServer/elicitation/request":
		if label == allow {
			return params{"action": "accept", "content": params{}}
		}
		return params{"action": "decline", "content": nil}
	}
	var decision any = "decline"
	switch label {
	case allow:
		decision = "accept"
	case allowTurn:
		decision = "acceptForSession"
	case allowRule:
		decision = params{"acceptWithExecpolicyAmendment": params{"execpolicy_amendment": a.Amendment}}
	}
	return params{"decision": decision}
}
