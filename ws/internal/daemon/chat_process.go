package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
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

func (p *batch) probeChat(parent context.Context) agent.Diagnosis {
	ctx, stop := p.watchHome(parent)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	work, err := p.work(ctx)
	if err == nil {
		defer work.Close()
		var path string
		if path, err = p.loginPath(ctx); err == nil {
			spec, _ := agent.Lookup(p.Agent.Agent)
			return spec.Chat.Probe(ctx, agent.Launch{Path: path, Dir: p.Home, Profile: p.Agent})
		}
	}
	return agent.Diagnosis{Stage: "cli", Code: "launch", Message: err.Error(), Action: "Check the bot directory and PATH."}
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
	return spec.Chat.Start(ctx, agent.Launch{Path: path, Dir: t.Home, Profile: t.profile, Resume: t.ref,
		BotID: r.Bot, RunID: r.Run, ConversationID: r.Conversation, Attempt: r.Attempt, HistoryOnly: history,
		NativeTurn: t.conversation.CurrentSegment.LastNativeTurn, ReadReset: readReset,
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
