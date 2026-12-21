package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// chatProcess runs one agent CLI in its own group and keeps its events in order.
type chatProcess struct {
	launch               Launch
	cmd                  *exec.Cmd
	in                   io.WriteCloser
	out                  *os.File
	writer               sync.Mutex
	exited, eof, closing chan struct{}
	closeOnce            sync.Once
	exitErr              error
	adjust               func(*ChatEvent)

	mu       sync.Mutex
	session  SessionRef
	finished bool
	stop     *time.Timer
	turn     string
	events   chan ChatEvent
	queue    []ChatEvent
	wake     chan struct{}
	readErr  error
}

func (l Launch) attemptEnv() map[string]string {
	if l.HistoryOnly {
		return nil
	}
	if l.Project { // The agent must not answer its own permission cards.
		return map[string]string{"HERDR_BOT_BG": "chat"}
	}
	return map[string]string{
		"HERDR_BOT_ID": l.BotID, "HERDR_CONVERSATION_ID": l.ConversationID,
		"HERDR_RUN_ID": l.RunID, "HERDR_ATTEMPT": strconv.Itoa(l.Attempt),
	}
}

func (l Launch) environment(fields map[string]string) []string {
	env := l.Env
	if env == nil {
		env = os.Environ()
	}
	env = slices.DeleteFunc(slices.Clone(env), func(s string) bool {
		key, _, _ := strings.Cut(s, "=")
		switch key {
		case "PATH", "HC_TERMINAL_ID", "HERDR_BOT_WORKER", "HERDR_BOT_WORK_ID", "HERDR_BOT_BG", "HERDR_BOT_KIND", "HERDR_BOT_HOOK",
			"HERDR_BOT_ID", "HERDR_CONVERSATION_ID", "HERDR_RUN_ID", "HERDR_ATTEMPT":
			return true
		}
		return false
	})
	env = append(env, "PATH="+l.Path)
	for key, value := range fields {
		env = append(env, key+"="+value)
	}
	return env
}

func (l Launch) program(name string) string {
	for _, dir := range filepath.SplitList(l.Path) {
		if filepath.IsAbs(dir) {
			if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return path
			}
		}
	}
	return ""
}

// start launches exe and reads its output until EOF.
func (p *chatProcess) start(ctx context.Context, l Launch, exe string, args []string, fields map[string]string, read func()) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir, cmd.Env = l.Dir, l.environment(fields)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer w.Close()
	cmd.Stdout = w
	in, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		out.Close()
		return err
	}
	p.cmd, p.launch, p.in, p.out = cmd, l, in, out
	p.events, p.wake = make(chan ChatEvent), make(chan struct{}, 1)
	p.exited, p.eof, p.closing = make(chan struct{}), make(chan struct{}), make(chan struct{})
	go read()
	go p.supervise(ctx)
	go func() {
		p.exitErr = cmd.Wait()
		close(p.exited)
		p.drain()
	}()
	return nil
}

func (p *chatProcess) Events() <-chan ChatEvent { return p.events }

func (p *chatProcess) drain() { p.closeOnce.Do(func() { close(p.closing) }) }

func (p *chatProcess) CloseInput() error {
	p.drain()
	err := p.in.Close()
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

func (p *chatProcess) CloseReaders() error {
	err := p.out.Close()
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

func (p *chatProcess) groupAlive() bool {
	return syscall.Kill(-p.cmd.Process.Pid, 0) != syscall.ESRCH
}

func (p *chatProcess) Wait() Exit {
	<-p.exited
	return Exit{p.exitErr, p.groupAlive()}
}

func (p *chatProcess) StopGroup() error {
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

// Neither a blocked writer nor an inherited pipe may extend the grace period.
func (p *chatProcess) supervise(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-p.closing:
		timeout := time.After(5 * time.Second)
		exited, eof := p.exited, p.eof
		for exited != nil || eof != nil {
			select {
			case <-exited:
				exited = nil
			case <-eof:
				eof = nil
			case <-ctx.Done():
				goto stop
			case <-timeout:
				goto stop
			}
		}
		if !p.groupAlive() {
			return
		}
		select {
		case <-ctx.Done():
		case <-timeout:
		}
	}
stop:
	p.StopGroup()
	p.CloseReaders()
	p.in.Close()
}

func (p *chatProcess) write(v any) error {
	p.writer.Lock()
	defer p.writer.Unlock()
	return json.NewEncoder(p.in).Encode(v)
}

// The reader owns protocol order. A slow consumer never holds its lock.
func (p *chatProcess) emit(e ChatEvent) {
	e.Session = p.session
	e.NativeTurn = cmp.Or(e.NativeTurn, p.turn)
	p.queue = append(p.queue, e)
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *chatProcess) publish(ctx context.Context) {
	defer close(p.events)
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			done := p.readErr != nil
			p.mu.Unlock()
			if done {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-p.eof:
			case <-p.wake:
			}
			continue
		}
		e := p.queue[0]
		p.queue[0] = ChatEvent{}
		p.queue = p.queue[1:]
		p.mu.Unlock()
		if p.adjust != nil {
			p.adjust(&e)
		}
		select {
		case <-ctx.Done():
			return
		case p.events <- e:
		}
	}
}

// end publishes the only result of the turn and lets the CLI exit.
func (p *chatProcess) end(e ChatEvent) {
	p.finished = true
	if p.stop != nil {
		p.stop.Stop()
	}
	p.emit(e)
	p.CloseInput()
}

// interrupt asks the agent to stop. Silence ends the group after five seconds.
func (p *chatProcess) interrupt(name, turn string, frames func() []any) error {
	p.mu.Lock()
	if p.finished || p.stop != nil || turn == "" || p.turn != turn {
		p.mu.Unlock()
		return errors.New("turn is not active")
	}
	p.stop = time.AfterFunc(5*time.Second, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if !p.finished {
			p.end(ChatEvent{Kind: TransportError, Diagnosis: &Diagnosis{Stage: "stop", Code: "stop_timeout", Message: name + " did not confirm Stop."}})
			p.StopGroup()
			p.CloseReaders()
		}
	})
	p.mu.Unlock()
	// Whatever was being written has gone first, so the frames may refer to it.
	p.writer.Lock()
	defer p.writer.Unlock()
	for _, frame := range frames() {
		if err := json.NewEncoder(p.in).Encode(frame); err != nil {
			return err
		}
	}
	return nil
}
