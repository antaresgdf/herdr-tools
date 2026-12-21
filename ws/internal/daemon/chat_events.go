package daemon

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

func (t *chatTurn) row(kind string, e agent.ChatEvent) botjournal.Event {
	row := botjournal.RunEvent(t.run, kind, t.Now())
	row.ItemID, row.Phase, row.QuestionID = e.ItemID, e.Phase, e.QuestionID
	row.Turn = cmp.Or(e.NativeTurn, row.Turn)
	return row
}

func (t *chatTurn) warning(ctx context.Context, message string) error {
	seen := false
	_, err := botjournal.Scan(t.State, botjournal.Position{}, t.warn, func(e botjournal.Event, _ botjournal.Position) {
		if e.Conversation == t.run.Conversation && e.Event == "warning" && e.Reason == message {
			seen = true
		}
	})
	if err != nil || seen {
		return err
	}
	e := t.row("warning", agent.ChatEvent{})
	e.Reason = message
	t.dirty = true
	return t.write(ctx, e)
}

func (t *chatTurn) flush(ctx context.Context) error {
	if t.tail.Text == nil {
		return nil
	}
	if err := t.write(ctx, t.tail); err != nil {
		return err
	}
	t.tail.Offset += len(*t.tail.Text)
	t.tail.Part++
	t.tail.Text = nil
	t.dirty = true
	return nil
}

func (t *chatTurn) text(ctx context.Context, e agent.ChatEvent) error {
	if t.tail.Event == "" || t.tail.ItemID != e.ItemID {
		if err := t.flush(ctx); err != nil {
			return err
		}
		t.tail = t.row("text", e)
		t.tail.Author = "bot"
	}
	part := e.Text
	if e.Kind == agent.TextComplete {
		part = part[min(len(part), t.tail.Offset):]
	} else if t.tail.Text != nil {
		part = *t.tail.Text + part
	}
	t.partial, t.dirty = true, true
	t.tail.Text, t.tail.Partial = &part, e.Kind == agent.TextDelta
	if !t.tail.Partial || len(part) >= 16<<10 {
		return t.flush(ctx)
	}
	return nil
}

func (t *chatTurn) tool(ctx context.Context, e agent.ChatEvent) error {
	if err := t.flush(ctx); err != nil {
		return err
	}
	row := t.tools[e.ItemID]
	t.dirty = true
	if e.Kind == agent.ToolOutput {
		if row.Event != "" {
			row.Output += e.Text
			t.tools[e.ItemID] = row
		}
		return nil
	}
	if row.Event == "" {
		row = t.row("tool_started", e)
	}
	if tool := e.Tool; tool != nil {
		row.Name = cmp.Or(tool.Name, row.Name)
		row.Input = cmp.Or(tool.Command, row.Input)
		row.Status = tool.Status
		row.Output = cmp.Or(tool.Output, row.Output)
		if tool.ExitCode != nil && *tool.ExitCode != 0 {
			row.Error = fmt.Sprintf("exit %d", *tool.ExitCode)
		}
		if len(tool.Changes) > 0 {
			var diff strings.Builder
			row.Files = nil
			for _, f := range tool.Changes {
				row.Files = append(row.Files, f.Path)
				diff.WriteString(f.Diff)
			}
			row.Output += diff.String()
		}
	}
	if e.Kind == agent.ToolEnd {
		row.Event, row.At = "tool_finished", t.Now()
		delete(t.tools, e.ItemID)
	} else {
		t.tools[e.ItemID] = row
	}
	return t.write(ctx, row)
}

func (t *chatTurn) closeQuestion(ctx context.Context, id, reason string) error {
	q, ok := t.questions[id]
	if !ok {
		return nil
	}
	q.Event, q.Reason, q.At, q.Fields = "question_closed", reason, t.Now(), nil
	if err := t.write(ctx, q); err != nil {
		return err
	}
	delete(t.questions, id)
	return nil
}

func (t *chatTurn) closeQuestions(ctx context.Context, reason string) error {
	for _, id := range slices.Sorted(maps.Keys(t.questions)) {
		if err := t.closeQuestion(ctx, id, reason); err != nil {
			return err
		}
	}
	return nil
}

func (t *chatTurn) closeItems(ctx context.Context, reason string) error {
	if err := t.flush(ctx); err != nil {
		return err
	}
	if err := t.closeQuestions(ctx, reason); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(t.tools)) {
		row := t.tools[id]
		row.Event, row.At, row.Status = "tool_finished", t.Now(), "interrupted"
		if err := t.write(ctx, row); err != nil {
			return err
		}
		delete(t.tools, id)
	}
	return nil
}

func (t *chatTurn) event(ctx context.Context, e agent.ChatEvent) error {
	if e.Session.ID != "" && t.ref.ID != e.Session.ID || t.run.Turn != "" && e.NativeTurn != "" && t.run.Turn != e.NativeTurn {
		return nil
	}
	f := botrun.Fact{Session: e.Session.ID, Turn: e.NativeTurn, Provider: e.Session.Provider, ActualProfile: t.actual, Text: e.Text}
	if e.Diagnosis != nil {
		f.Reason = e.Diagnosis.Message
	}
	switch e.Kind {
	case agent.Accepted:
		f.Kind = "accepted"
		if e.Actual.Agent != "" {
			f.ActualProfile = e.Actual
		}
		return t.commit(ctx, f)
	case agent.Warning:
		message := cmp.Or(e.Text, f.Reason)
		if t.run.Phase != "accepted" {
			t.access.Warnings = append(slices.Clone(t.access.Warnings), message)
			t.dirty = true
			return nil
		}
		return t.warning(ctx, message)
	case agent.Question:
		if !t.run.StopAt.IsZero() {
			return nil
		}
		if err := t.flush(ctx); err != nil {
			return err
		}
		row := t.row("question", e)
		for _, field := range e.Questions {
			q := botjournal.QuestionField{ID: field.ID, Question: field.Question, Detail: field.Detail, Header: field.Header, Secret: field.IsSecret, MultiSelect: field.MultiSelect, Free: field.IsOther, Number: field.Number}
			for _, option := range field.Options {
				q.Options = append(q.Options, botjournal.Option(option))
			}
			row.Fields = append(row.Fields, q)
		}
		if err := t.write(ctx, row); err != nil {
			return err
		}
		t.questions[row.QuestionID] = row
		t.publish(ctx, "running", false, false)
		return nil
	case agent.Resolved:
		if err := t.closeQuestion(ctx, e.QuestionID, "resolved"); err != nil {
			return err
		}
		t.publish(ctx, "running", false, false)
		return nil
	case agent.Added:
		return t.join(ctx, e.ItemID)
	case agent.Compacted:
		t.dirty = true
		return t.write(ctx, t.row("compacted", e))
	case agent.ToolStart, agent.ToolOutput, agent.ToolEnd:
		return t.tool(ctx, e)
	case agent.TextDelta, agent.TextComplete:
		return t.text(ctx, e)
	case agent.Rejected:
		f.Kind = "rejected"
	case agent.Completed:
		f.Kind = "completed"
		if e.Silent {
			f.Text = "NO_REPLY"
		}
	case agent.Interrupted:
		f.Kind = "interrupted"
	case agent.Failed:
		f.Kind = "failed"
		if e.Diagnosis != nil && e.Diagnosis.Code == "limit" {
			f.Kind, f.ResetAt = "limit", e.ResetAt
		}
	default:
		return nil
	}
	if e.Parent != "" {
		return nil
	}
	if err := t.closeItems(ctx, "final"); err != nil {
		return err
	}
	// Every Added event came before the result, so the agent never read the rest.
	if err := t.release(ctx); err != nil {
		return err
	}
	t.finalItem = e.ItemID
	return t.commit(ctx, f)
}
