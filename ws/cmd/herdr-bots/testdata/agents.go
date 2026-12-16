package main

import (
	"context"
	"os"
	"slices"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/agent/agenttest"
)

func init() {
	agent.Registry = append(agent.Registry, agenttest.Nova())
	if len(os.Args) > 1 && os.Args[1] == "doctor" && slices.Contains(os.Args, "-agent") {
		return
	}
	for i, s := range agent.Registry {
		if s.Chat == nil {
			agent.Registry[i].Chat = roleOnly{}
		}
	}
}

type roleOnly struct{ agent.ChatAdapter }

func (roleOnly) Probe(context.Context, agent.Launch) agent.Diagnosis {
	return agent.Diagnosis{Stage: "ready"}
}
