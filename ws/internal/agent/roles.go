package agent

import (
	"fmt"
	"slices"
)

type Role string

const (
	Bot      Role = "bot"
	Worker   Role = "worker"
	Writer   Role = "writer"
	Reviewer Role = "reviewer"
	Task     Role = "task"
	Commit   Role = "commit"
)

var reasons = map[Role]string{
	Bot:      "Bot chat is not available for this agent yet.",
	Worker:   "Choose another -agent to start a worker.",
	Writer:   "This agent can’t update memory in the background.",
	Reviewer: "Choose a reviewer to enable nightly tidy-up.",
	Task:     "Choose another agent or Terminal for this task.",
	Commit:   "Choose a separate Commit agent in the project’s Agents settings.",
}

func (r Role) Reason() string { return reasons[r] }

func (s Spec) Has(role Role) bool {
	switch role {
	case Bot:
		return s.Chat != nil
	case Writer:
		return s.Writer != nil
	case Reviewer:
		return s.Reviewer != nil
	case Commit:
		return s.print != nil
	}
	return slices.Contains(s.Interactive, role)
}

func (s Spec) Roles() ([]Role, map[Role]string) {
	available, unavailable := []Role{}, map[Role]string{}
	for _, role := range []Role{Bot, Worker, Writer, Reviewer, Task, Commit} {
		if s.Has(role) {
			available = append(available, role)
		} else {
			unavailable[role] = reasons[role]
		}
	}
	return available, unavailable
}

// Require also allows plain Herdr commands for tasks outside the registry.
func (p Profile) Require(role Role) error {
	s, known := Lookup(p.Agent)
	if !s.Has(role) && (known || role != Task) {
		return fmt.Errorf("agent %q: %s", p.Agent, reasons[role])
	}
	return p.Check()
}

func InteractiveRole(runsIn string) Role {
	switch runsIn {
	case "":
		return Task
	case "worker":
		return Worker
	default:
		return Bot
	}
}
