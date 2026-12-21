package daemon

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
)

// A saved group is only evidence to wait, never authority to signal it.
type processGroup struct {
	ID      int    `json:"id"`
	Started string `json:"started"`
}

func identify(ctx context.Context, pid int) (processGroup, error) {
	cmd := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-o", "pgid=", "-o", "lstart=")
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC0"}
	out, err := cmd.Output()
	if err != nil {
		return processGroup{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return processGroup{}, errors.New("missing process start time")
	}
	group, err := strconv.Atoi(fields[0])
	return processGroup{group, strings.Join(fields[1:], " ")}, err
}

func (g processGroup) alive(ctx context.Context) bool {
	if g.ID == 0 || syscall.Kill(-g.ID, 0) == syscall.ESRCH {
		return false
	}
	leader, err := identify(ctx, g.ID)
	// The leader can exit while children still belong to its group.
	return err != nil || leader == g
}

func (p *batch) checkAccess() {
	h := p.h
	if p.Project != "" {
		p.checkProject()
		return
	}
	if !p.Trusted() {
		h.access = agent.Diagnosis{Stage: "trust", Code: "trust", Message: "Confirm full access to this bot home.", Action: "Trust"}
		h.profile = agent.Profile{}
		return
	}
	if err := p.Agent.Require(agent.Bot); err != nil {
		h.access = agent.Diagnosis{Stage: "agent", Code: "unsupported", Message: err.Error(), Action: "Choose a chat agent."}
		h.profile = agent.Profile{}
		return
	}
	if h.profile != p.Agent {
		h.profile = p.Agent
		h.access = agent.Diagnosis{Stage: "checking"}
		h.retryProbe = time.Time{}
	}
	p.allowed = h.access.Stage == "ready" && h.access.Code == ""
	if !p.allowed && !h.probing && !p.now.Before(h.retryProbe) {
		h.probing, p.probe = true, true
	}
}

// checkProject leaves agents to checkSides: every chat of a folder has its own.
func (p *batch) checkProject() {
	h := p.h
	if info, err := os.Stat(p.Project); err != nil || !info.IsDir() {
		h.access = agent.Diagnosis{Stage: "folder", Code: "folder", Message: "Cannot open " + p.Project + ".", Action: "Restore the folder or allow access to it."}
	} else if !p.Trusted() {
		h.access = agent.Diagnosis{Stage: "trust", Code: "trust", Message: "Confirm that you trust this folder.", Action: "Trust"}
	} else {
		h.access = agent.Diagnosis{Stage: "ready"}
	}
	p.allowed = h.access.Code == ""
}

// sideAccess is the sign-in of an agent that only separate chats use.
type sideAccess struct {
	agent.Diagnosis
	probing bool
	retry   time.Time
}

// checkSides probes the agents of separate chats, each once. A failed one is
// checked again while a message waits for it or after the owner asks.
func (p *batch) checkSides() {
	if !p.Trusted() || p.Project != "" && !p.allowed {
		return
	}
	h := p.h
	// Many folders may have chats. Only those in use start their agents to check them.
	idle := p.Project != "" && p.now.Sub(p.OpenedAt()) > 24*time.Hour
	waits := map[agent.Profile]bool{}
	for id, c := range p.s.Conversations {
		if !p.sideChat(id) || c.Profile == p.Agent && p.Project == "" {
			continue
		}
		waits[c.Profile] = waits[c.Profile] || slices.ContainsFunc(p.runs, func(r botrun.Run) bool { return r.Conversation == id && r.EndedAt.IsZero() })
	}
	maps.DeleteFunc(h.sides, func(profile agent.Profile, _ *sideAccess) bool { _, used := waits[profile]; return !used })
	for profile, wait := range waits {
		a := h.sides[profile]
		if a == nil {
			a = &sideAccess{Diagnosis: agent.Diagnosis{Stage: "checking"}}
			h.sides[profile] = a
		}
		if err := profile.Require(agent.Bot); err != nil {
			a.Diagnosis = agent.Diagnosis{Stage: "agent", Code: "unsupported", Message: err.Error(), Action: "Choose a chat agent."}
			continue
		}
		again := a.Code != "" && (a.retry.IsZero() || wait && !p.now.Before(a.retry))
		if !a.probing && (a.Stage == "checking" && (wait || !idle) || again) {
			a.probing = true
			p.sides = append(p.sides, profile)
		}
	}
}

// access is the sign-in that the conversation's next turn needs.
func (p *batch) access(id string) agent.Diagnosis {
	if p.Trusted() && p.sideChat(id) && (p.Project == "" || p.h.access.Code == "") {
		if profile := p.s.Conversations[id].Profile; profile != p.Agent || p.Project != "" {
			if a := p.h.sides[profile]; a != nil {
				return a.Diagnosis
			}
			return agent.Diagnosis{Stage: "checking"}
		}
	}
	return p.h.access
}

func (p *batch) ready(r botrun.Run) bool {
	a := p.access(r.Conversation)
	return p.Trusted() && a.Stage == "ready" && a.Code == ""
}

// Retire can own write.lock while waiting for work.lock. Cancel independently
// of the writer, even during a blocked protocol call.
func (p *batch) watchHome(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if _, err := os.Stat(p.State); errors.Is(err, os.ErrNotExist) {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

func (p *batch) probeChat(parent context.Context, profile agent.Profile) agent.Diagnosis {
	ctx, stop := p.watchHome(parent)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	work, err := p.work(ctx)
	if err == nil {
		defer work.Close()
		var path string
		if path, err = p.loginPath(ctx); err == nil {
			spec, _ := agent.Lookup(profile.Agent)
			return spec.Chat.Probe(ctx, agent.Launch{Path: path, Dir: p.Dir(), Profile: profile, Project: p.Project != "", Ask: p.Asks()})
		}
	}
	return agent.Diagnosis{Stage: "cli", Code: "launch", Message: err.Error(), Action: "Check the folder and PATH."}
}

func readReset(path, turn string) time.Time {
	r, err := (botjournal.Rollout{Path: path, Turn: turn}).Read()
	if err == nil && r.Status == "limit" {
		return r.ResetAt
	}
	return time.Time{}
}

func (t *chatTurn) start(ctx context.Context, history bool) (agent.Process, error) {
	path, err := t.loginPath(ctx)
	if err != nil {
		return nil, err
	}
	r := t.address
	spec, _ := agent.Lookup(t.profile.Agent)
	if spec.Chat == nil {
		return nil, errors.New(agent.Bot.Reason())
	}
	return spec.Chat.Start(ctx, agent.Launch{Path: path, Dir: t.Dir(), Profile: t.profile, Resume: t.ref, Project: t.Project != "", Ask: t.Asks(),
		BotID: r.Bot, RunID: r.Run, ConversationID: r.Conversation, Attempt: r.Attempt, HistoryOnly: history,
		NativeTurn: t.conversation.CurrentSegment.LastNativeTurn, Added: slices.AppendSeq(t.joined, maps.Keys(t.added)), ReadReset: readReset,
		OnStart: func(pid int) error {
			group, err := identify(ctx, pid)
			if err != nil {
				return err
			}
			if group.ID != pid {
				return errors.New("chat process did not create its own group")
			}
			return t.changeChat(ctx, func(q *batch) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if q.s.Groups == nil {
					q.s.Groups = map[string]processGroup{}
				}
				q.s.Groups[r.Conversation] = group
				return nil
			})
		},
	})
}

type chatProcess struct {
	agent.Process
	exit    chan agent.Exit
	drained chan string
}

type openResult struct {
	proc *chatProcess
	err  error
}

func (t chatTurn) open(ctx context.Context, history bool) <-chan openResult {
	result := make(chan openResult, 1)
	go func() {
		if !history {
			if err := t.PrepareChat(); err != nil {
				result <- openResult{err: err}
				return
			}
		}
		lock, err := t.work(ctx)
		if err != nil {
			result <- openResult{err: err}
			return
		}
		proc, err := t.start(ctx, history)
		if err != nil {
			lock.Close()
			result <- openResult{err: err}
			return
		}
		p := &chatProcess{Process: proc, exit: make(chan agent.Exit, 1)}
		// Retire can own write.lock while waiting for this lease.
		go func() {
			stop := context.AfterFunc(ctx, func() { proc.StopGroup() })
			exit := proc.Wait()
			for exit.GroupAlive && ctx.Err() == nil {
				time.Sleep(20 * time.Millisecond)
				exit = proc.Wait()
			}
			stop()
			lock.Close()
			p.exit <- exit
		}()
		result <- openResult{proc: p}
	}()
	return result
}

// Close stdin and enforce the group deadline while delivery proceeds.
func (p *chatProcess) drain(t *chatTurn) {
	p.drained = make(chan string, 1)
	deadline := time.After(botrun.StopTimeout)
	t.tasks.Go(func() { p.CloseInput() })
	t.tasks.Go(func() {
		var warning string
		select {
		case exit := <-p.exit:
			if exit.Err != nil {
				warning = exit.Err.Error()
			}
		case <-deadline:
			p.StopGroup()
			warning = "Stopped a process group that did not exit within 5 seconds."
			<-p.exit
		}
		p.CloseReaders()
		p.drained <- warning
	})
}

func (p *chatProcess) close(ctx context.Context, t *chatTurn) {
	if p.drained == nil {
		p.drain(t)
	}
	for {
		select {
		case c := <-t.controls:
			c.reply <- ErrStale
		case warning := <-p.drained:
			if warning != "" && !t.recover && ctx.Err() == nil {
				t.warn(t.warning(ctx, warning))
			}
			return
		}
	}
}
