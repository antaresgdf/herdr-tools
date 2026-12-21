package daemon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

const turnTimeout = 30 * time.Minute

// Only address and controls are shared with the server loop.
type chatTurn struct {
	batch
	address           botrun.Address
	controls          chan control
	changes           chan<- chatUpdate
	run               botrun.Run
	profile, actual   agent.Profile
	access            agent.Diagnosis
	conversation      botjournal.Conversation
	ref               agent.SessionRef
	limits            map[string]botrun.Limit
	group             processGroup
	recover           bool
	digest, finalItem string
	handoff           *botjournal.Handoff
	partial, dirty    bool
	tail              botjournal.Event
	tools             map[string]botjournal.Event
	questions         map[string]botjournal.Event
	added             map[string]*addition
	joined            []string // confirmed IDs for history
	proc              *chatProcess
	writes            chan writeResult
	tasks             *sync.WaitGroup
}

func (p *batch) turn(r botrun.Run, recover bool, limits map[string]botrun.Limit) *chatTurn {
	return &chatTurn{batch: batch{Bot: p.Bot, Config: p.Config}, run: r, address: r.Address(), profile: r.Agent,
		access: p.access(r.Conversation), controls: make(chan control, 16), writes: make(chan writeResult, 4),
		tools: map[string]botjournal.Event{}, questions: map[string]botjournal.Event{}, added: map[string]*addition{},
		limits: maps.Clone(limits), group: p.s.Groups[r.Conversation], recover: recover}
}

func (t *chatTurn) publish(ctx context.Context, state string, refresh, done bool) {
	v := snapshot(t.Bot, t.conversation, t.access)
	if t.actual.Agent != "" && t.run.Phase != "accepted" && t.run.Phase != "final" {
		v.ActualProfile = t.actual
	}
	v.Diagnosis.Saved = t.access.Code != "write"
	v.Run, v.Attempt, v.MessageID = t.run.ID, t.run.Attempt, t.run.MessageID
	if state == "running" {
		switch {
		case !t.run.StopAt.IsZero():
			state = "stopping"
		case hasOpen(t.questions):
			state = "question"
		}
	}
	if state != "" {
		v.State = state
	}
	v.CanStop = state == "running" || state == "question"
	v.CanAdd = state == "running" && t.takesMessages()
	if v.CanStop {
		for _, id := range slices.Sorted(maps.Keys(t.questions)) {
			if q := t.questions[id]; q.Event == "question" {
				v.Questions = append(v.Questions, q)
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(t.tools)) {
		v.Tools = append(v.Tools, t.tools[id])
	}
	if t.tail.Text != nil {
		tail := t.tail
		v.Tail = &tail
	}
	t.dirty = false
	select {
	case t.changes <- chatUpdate{turn: t, view: v, refresh: refresh, done: done}:
	case <-ctx.Done():
	}
}

func (t *chatTurn) serve(parent context.Context, changes chan<- chatUpdate) {
	t.tasks = new(sync.WaitGroup)
	defer t.tasks.Wait()
	t.changes = changes
	ctx, cancel := t.watchHome(parent)
	defer cancel()
	seg := t.conversation.CurrentSegment
	t.ref = agent.SessionRef{Agent: seg.Agent, ID: seg.SessionID, Path: seg.SessionPath, Provider: seg.Provider}
	var err error
	if !t.recover {
		t.publish(ctx, "running", false, false)
		err = t.live(ctx)
	}
	if err == nil && t.run.Status == "running" {
		err = t.reconcile(ctx)
	}
	if err == nil {
		err = t.cleanupChat(ctx)
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		t.warn(err)
		t.access = agent.Diagnosis{Stage: "journal", Code: "write", Message: err.Error(), Action: "Check the bot files."}
	}
	t.publish(ctx, "", true, true)
}

func (t *chatTurn) historyWarning(ctx context.Context, cause error) error {
	id := fmt.Sprintf("history_%s_%d_%d", t.run.ID, t.run.Number, t.run.Attempt)
	t.warn(botrun.Post(ctx, t.Bot, botrun.Card{ID: id, Bot: t.ID, Run: t.run.ID, At: t.Now(),
		Title: "File history", Kind: "error", Body: cause.Error()}, t.warn))
	return t.warning(ctx, cause.Error())
}

func (t *chatTurn) cleanupChat(ctx context.Context) error {
	if t.group.ID != 0 {
		if t.recover {
			t.publish(ctx, "draining", false, false)
		}
		if err := t.waitPrevious(ctx); err != nil {
			return err
		}
	}
	if t.conversation.EditsPending && t.Project == "" {
		record, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := botjournal.RunEvent(t.run, "final", t.Now()).RecordBotEdits(record, t.Paths)
		cancel()
		if err != nil {
			if err = t.historyWarning(ctx, err); err != nil {
				return err
			}
		}
	}
	return t.changeChat(ctx, func(q *batch) error {
		c := q.s.Conversations[t.address.Conversation]
		if c.Run != t.address.Run || c.Attempt != t.address.Attempt {
			return ErrStale
		}
		delete(q.s.Groups, c.ID)
		c.EditsPending = false
		q.s.Conversations[c.ID] = c
		t.conversation = c
		return nil
	})
}

func (t *chatTurn) finishTurn(ctx context.Context, d botrun.Decision) error {
	if t.proc != nil {
		t.proc.drain(t)
	}
	t.publish(ctx, "draining", true, false)
	return t.effects(ctx, d)
}

func (t *chatTurn) commit(ctx context.Context, f botrun.Fact) error {
	d, err := t.transition(ctx, f)
	if err != nil {
		return err
	}
	if slices.Contains(d.Actions, botrun.WriteFinal) {
		return t.finishTurn(ctx, d)
	}
	if slices.Contains(d.Actions, botrun.Interrupt) {
		proc, turn := t.proc, t.run.Turn
		t.writeAsync(ctx, control{}, func() error { return proc.Interrupt(turn) })
	}
	if slices.Contains(d.Actions, botrun.WriteAccepted) {
		t.publish(ctx, "running", true, false)
		if err = t.effects(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

type inputResult struct {
	text, digest string
	handoff      *botjournal.Handoff
	warning, err error
	limits       map[string]botrun.Limit
}

func (t *chatTurn) prepare(ctx context.Context, out chan<- inputResult) {
	kind := "run"
	if t.run.StartJob() {
		kind = "start"
	} else if t.run.Source == "owner" && !t.conversation.Dedicated && !t.run.Continuing() {
		kind = "chat"
	}
	var in inputResult
	if t.Project == "" {
		_, in.warning = bothist.Record(ctx, t.Paths, bothist.Source{Author: "owner", Session: t.ref.ID})
	}
	b, err := t.currentBot()
	seg := t.conversation.CurrentSegment
	if err == nil && t.Project == "" {
		in.text, in.digest, err = seg.Context(b, kind, t.Now())
	}
	// A session without an accepted turn knows nothing of the conversation.
	if err == nil && seg.NeedsContext && seg.LastNativeTurn == "" {
		var earlier string
		earlier, in.handoff, err = t.conversation.Handoff(b, t.run.ID, t.warn)
		in.text += earlier
	}
	in.err = err
	out <- in
}

func (t *chatTurn) send(ctx context.Context, in inputResult, ready chan<- inputResult) error {
	if in.warning != nil {
		if err := t.historyWarning(ctx, in.warning); err != nil {
			return err
		}
		in.warning = nil
	}
	if in.err != nil {
		return t.commit(ctx, botrun.Fact{Kind: "rejected", Reason: in.err.Error()})
	}
	t.digest, t.handoff = in.digest, in.handoff
	if in.limits != nil {
		t.limits = in.limits
	}
	d, err := t.transition(ctx, botrun.Fact{Kind: "intent"})
	if err != nil {
		return err
	}
	switch {
	case slices.Contains(d.Actions, botrun.Send):
		proc := t.proc
		input := t.input(d.Run, in.text)
		t.writeAsync(ctx, control{Action: "send"}, func() error { return proc.Send(input) })
	case slices.Contains(d.Actions, botrun.FetchLimits):
		key := t.profile.Agent
		in.limits = maps.Clone(t.limits)
		t.tasks.Go(func() {
			report := t.fetch(ctx, key)
			in.limits[key] = in.limits[key].Update(t.Now(), report)
			ready <- in
		})
	case slices.Contains(d.Actions, botrun.WriteFinal):
		return t.finishTurn(ctx, d)
	default:
		return t.commit(ctx, botrun.Fact{Kind: "rejected", Reason: "Conditions changed before sending."})
	}
	return nil
}

func (t *chatTurn) input(r botrun.Run, context string) agent.Input {
	input := agent.Input{Message: r.Message(), Context: context, Profile: r.Agent}
	if paths := r.AttachmentPaths(t.Root); len(paths) > 0 {
		input.Message += "\n\nAttached files:\n" + strings.Join(paths, "\n")
		if slices.Contains(t.access.Capabilities, "image") {
			input.Images = slices.DeleteFunc(paths, func(path string) bool { return !inlineImage(path) })
		}
	}
	return input
}

// Startup, stdin and Wait may all block independently of protocol events.
func (t *chatTurn) live(ctx context.Context) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	start := t.open(child, false)
	ready := make(chan inputResult, 1)
	var events <-chan agent.ChatEvent
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	until := t.Now().Add(turnTimeout)
	defer func() {
		if start != nil {
			cancel()
			t.proc = (<-start).proc
		}
		if t.proc != nil {
			t.proc.close(child, t)
			t.proc = nil
		}
	}()
	var stop <-chan time.Time
	for t.run.Status == "running" {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case opened := <-start:
			start = nil
			if opened.err != nil {
				var diagnosis *agent.Diagnosis
				if errors.As(opened.err, &diagnosis) {
					t.access = *diagnosis
				}
				reason := opened.err.Error()
				if diagnosis != nil && t.ref.ID != "" && slices.Contains([]string{"resume_failed", "history_mismatch", "session_mismatch"}, diagnosis.Code) {
					t.warn(opened.err)
					reason = botjournal.SessionLost
				}
				return t.commit(ctx, botrun.Fact{Kind: "rejected", Reason: reason})
			}
			t.proc = opened.proc
			events = t.proc.Events()
		case c := <-t.controls:
			err = t.control(child, c)
			if stop == nil && !t.run.StopAt.IsZero() {
				stop = time.After(botrun.StopTimeout)
			}
		case res := <-t.writes:
			if res.err != nil && res.action == "send" {
				return nil
			}
			if res.action == "add" {
				err = t.refused(ctx, res.id, res.err)
				break
			}
			if res.err != nil {
				err = t.warning(ctx, res.err.Error())
			}
		case e, ok := <-events:
			if !ok || e.Kind == agent.TransportError {
				return nil
			}
			if e.Kind == agent.Opened && t.run.Phase == "preparing" && e.Session.ID != "" {
				t.ref, t.actual = e.Session, e.Actual
				if e.Diagnosis != nil {
					t.access = *e.Diagnosis
				}
				prepare, stopPrepare := context.WithTimeout(child, 30*time.Second)
				copy := *t
				t.tasks.Go(func() { defer stopPrepare(); copy.prepare(prepare, ready) })
			} else {
				err = t.event(ctx, e)
			}
		case input := <-ready:
			err = t.send(child, input, ready)
		case <-stop:
			cancel()
			return nil
		case <-tick.C:
			if t.run.Source != "owner" && !t.Now().Before(until) && stop == nil {
				err = t.stop(ctx, "timeout")
				stop = time.After(botrun.StopTimeout)
			} else if t.dirty {
				t.publish(ctx, "running", false, false)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// inlineImage picks what both providers accept in a message. The agent opens other files by path.
func inlineImage(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		info, err := os.Stat(path)
		return err == nil && info.Size() <= 3<<20
	}
	return false
}

type writeResult struct {
	action, id string
	err        error
}

func (t *chatTurn) writeAsync(ctx context.Context, c control, f func() error) {
	t.tasks.Go(func() {
		err := f()
		if c.reply != nil {
			c.reply <- err
		}
		select {
		case t.writes <- writeResult{c.Action, c.MessageID, err}:
		case <-ctx.Done():
		}
	})
}

func (t *chatTurn) stop(ctx context.Context, reason string) error {
	if err := t.closeQuestions(ctx, "stop"); err != nil {
		return err
	}
	if err := t.flush(ctx); err != nil {
		return err
	}
	if err := t.commit(ctx, botrun.Fact{Kind: "stop", Reason: reason}); err != nil {
		return err
	}
	if t.run.Status == "running" {
		t.publish(ctx, "stopping", false, false)
	}
	return nil
}

func (t *chatTurn) control(ctx context.Context, c control) error {
	if c.ctx.Err() != nil || !t.run.StopAt.IsZero() {
		c.reply <- ErrStale
		return nil
	}
	if c.Action == "stop" {
		err := t.stop(ctx, "")
		c.reply <- err
		return err
	}
	if c.Action == "add" {
		return t.add(ctx, c)
	}
	q, ok := t.questions[c.QuestionID]
	if !ok || q.Event != "question" || c.Action != "answer" {
		c.reply <- ErrStale
		return nil
	}
	if !validAnswers(q.Fields, c.Answers) {
		c.reply <- ErrInvalidAnswers
		return nil
	}
	q.Event, q.At = "question_answered", t.Now()
	q.Fields = slices.Clone(q.Fields)
	for i, f := range q.Fields {
		if !f.Secret {
			q.Fields[i].Answers = c.Answers[f.ID]
		}
	}
	if err := t.write(ctx, q); err != nil {
		c.reply <- err
		return err
	}
	t.questions[q.QuestionID] = q
	t.publish(ctx, "running", false, false)
	proc := t.proc
	t.writeAsync(ctx, c, func() error { return proc.Answer(c.QuestionID, c.Answers) })
	return nil
}

func validAnswers(fields []botjournal.QuestionField, answers map[string][]string) bool {
	if len(fields) != len(answers) {
		return false
	}
	for _, f := range fields {
		a := answers[f.ID]
		if len(a) == 0 || len(a) > 1 && !f.MultiSelect {
			return false
		}
		for _, value := range a {
			if _, err := strconv.ParseFloat(value, 64); f.Number && err != nil {
				return false
			}
			if value == "" || !f.Free && len(f.Options) > 0 && !slices.ContainsFunc(f.Options, func(o botjournal.Option) bool { return o.Label == value }) {
				return false
			}
		}
	}
	return true
}

func hasOpen(questions map[string]botjournal.Event) bool {
	for _, q := range questions {
		if q.Event == "question" {
			return true
		}
	}
	return false
}
