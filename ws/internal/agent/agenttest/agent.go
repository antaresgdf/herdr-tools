// Package agenttest supplies a partial agent for CLI and queue tests.
package agenttest

import (
	"fmt"
	"slices"
	"strings"

	"herdr-tools/ws/internal/agent"
)

func Nova() agent.Spec {
	return agent.Spec{Key: "nova", Name: "Nova", Program: "nova-cli", App: "nova-hc",
		Interactive: []agent.Role{agent.Task}, Reviewer: Run}
}

// ChatRoles supplies role-only doubles for tests of multi-agent workflows.
func ChatRoles(keys ...string) []agent.Spec {
	type chat struct{ agent.ChatAdapter }
	specs := slices.Clone(agent.Registry)
	for i := range specs {
		if slices.Contains(keys, specs[i].Key) {
			specs[i].Chat = chat{}
		}
	}
	return specs
}

func Run(b agent.Background) (string, error) {
	mode := "write"
	if b.Schema != "" {
		mode = "review"
	}
	out, err := b.Output([]string{"--batch", mode}, nil)
	if err != nil {
		return "", err
	}
	answer, ok := strings.CutPrefix(out, "NOVA ")
	if !ok {
		return "", fmt.Errorf("unexpected Nova reply %q", out)
	}
	return strings.TrimSpace(answer), nil
}
