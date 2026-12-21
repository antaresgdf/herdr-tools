package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
)

func chatChild(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	check(t, err)
	c := exec.Command(exe, "-test.run=^TestChatChild$")
	c.Env = append(os.Environ(), "HERDR_TEST_CHILD="+mode, "GORACE=atexit_sleep_ms=0")
	c.Stderr = os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c
}

// The CLI outlives Serve. Its detached server inherits the same stdout.
func TestChatChild(t *testing.T) {
	root := os.Getenv("HOME")
	switch os.Getenv("HERDR_TEST_CHILD") {
	case "daemon":
		a := &chatAdapter{launches: make(chan *chatCLI, 1)}
		agent.Registry = slices.Clone(agent.Registry)
		for i, s := range agent.Registry {
			if s.Key == "codex" {
				agent.Registry[i].Chat = a
			}
		}
		exe, err := os.Executable()
		check(t, err)
		cfg := Config{Root: root, Link: exe, HC: hcx.Client{Run: func(ctx context.Context, _ io.Reader, _ func(io.Reader) error, _ ...string) error {
			<-ctx.Done()
			return ctx.Err()
		}}}
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		go func() {
			_, err := cfg.Serve(ctx)
			if err != nil {
				t.Error(err)
			}
		}()
		p := take(t, a.launches)
		out, err := os.Create(filepath.Join(root, "writes"))
		check(t, err)
		cmd := chatChild(t, "cli")
		cmd.Stdout = out
		check(t, cmd.Start())
		check(t, p.OnStart(cmd.Process.Pid))
		take(t, p.inputs)
		p.accept("previous")
		<-ctx.Done()
	case "cli", "server":
		isCLI := os.Getenv("HERDR_TEST_CHILD") == "cli"
		file := "stop-server"
		if isCLI {
			file = "exit-cli"
			cmd := chatChild(t, "server")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			check(t, cmd.Start())
		}
		for until := time.Now().Add(time.Minute); time.Now().Before(until); time.Sleep(25 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(root, file)); err == nil {
				return
			}
			if _, err := os.Stat(root); os.IsNotExist(err) {
				return
			}
			if isCLI {
				fmt.Fprint(os.Stdout, "x")
			} else {
				fmt.Fprint(os.Stdout, "s")
			}
		}
	default:
		t.Skip("subprocess only")
	}
}

func TestServeChatOrphan(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	daemon := chatChild(t, "daemon")
	check(t, daemon.Start())
	t.Cleanup(func() {
		os.WriteFile(filepath.Join(r.Root, "exit-cli"), nil, 0600)
		os.WriteFile(filepath.Join(r.Root, "stop-server"), nil, 0600)
		if daemon.ProcessState == nil {
			daemon.Process.Kill()
			daemon.Wait()
		}
	})
	writes := func(c byte) int {
		body, _ := os.ReadFile(filepath.Join(r.Root, "writes"))
		n := 0
		for _, b := range body {
			if b == c {
				n++
			}
		}
		return n
	}
	v := r.view(func(v chatSnapshot) bool {
		s := r.stateFile()
		return s.Groups[v.Conversation].ID != 0 && s.Conversations[v.Conversation].Phase == "accepted" && writes('s') > 0
	})
	group := r.stateFile().Groups[v.Conversation]
	check(t, daemon.Process.Kill())
	if daemon.Wait() == nil || !group.alive(t.Context()) || group.Started == "" {
		t.Fatal("CLI not alive", group)
	}
	r.start()
	r.phase("reconciling")
	next := r.enqueue("continue", "next")
	n := writes('x')
	r.view(func(s chatSnapshot) bool {
		return len(r.adapter.launches) > 0 || s.Diagnosis.Code == "group_alive" && s.Queued == 1 && writes('x') > n+4
	})
	if len(r.adapter.launches) > 0 {
		t.Fatal("opened the session while its CLI was still writing")
	}
	check(t, os.WriteFile(filepath.Join(r.Root, "exit-cli"), nil, 0600))
	h := take(t, r.adapter.launches)
	if !h.HistoryOnly || h.RunID != v.Run {
		t.Fatal(h.Launch)
	}
	// Nobody knows what the interrupted turn did, so the next one waits for the owner.
	if v := r.view(func(v chatSnapshot) bool { return v.Paused }); v.State != "error" || v.Queued != 1 || len(r.adapter.launches) > 0 {
		t.Fatal(v)
	}
	check(t, ResumeQueue(t.Context(), r.Root, r.Bot, v.Conversation))
	check(t, Wake(t.Context(), r.Root))
	p, _ := r.next()
	n = writes('s')
	r.view(func(s chatSnapshot) bool { return s.Run == next.ID && writes('s') > n })
	if p.RunID != next.ID || p.Resume.ID != h.Resume.ID || group.alive(t.Context()) || r.count("intent") != 2 {
		t.Fatal("detached server blocked resume", p.Launch)
	}
	p.accept("new")
	p.complete("new", "ok")
	r.phase("idle")
}

func TestServeChatReusedGroup(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	r.shutdown()
	foreign := exec.CommandContext(t.Context(), "/bin/sleep", "60")
	foreign.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	check(t, foreign.Start())
	defer func() { foreign.Process.Kill(); foreign.Wait() }()
	g, err := identify(t.Context(), foreign.Process.Pid)
	check(t, err)
	if !g.alive(t.Context()) {
		t.Fatal(g)
	}
	s := r.stateFile()
	restore := func() {
		s.Groups = map[string]processGroup{s.MainConversation: g}
		raw, err := json.Marshal(s)
		check(t, err)
		check(t, os.WriteFile(filepath.Join(r.State, "state.json"), raw, 0600))
		r.start()
	}
	restore()
	last := s.Conversations[s.MainConversation]
	if v := r.phase("draining"); v.Run != last.Run || v.MessageID != last.LastMessageID || v.Status != "done" || v.CanStop {
		t.Fatal("lost final during group recovery", v)
	}
	next := r.enqueue("next", "new")
	r.view(func(v chatSnapshot) bool { return v.Queued == 1 && v.State == "draining" })
	r.shutdown()
	if len(r.adapter.launches) > 0 {
		t.Fatal("resumed before group exit")
	}
	g.Started = "Mon Jan 1 00:00:00 2001"
	restore()
	p, _ := r.next()
	if p.RunID != next.ID || len(r.stateFile().Groups) != 0 || foreign.Process.Signal(syscall.Signal(0)) != nil {
		t.Fatal("unrelated group affected", p.Launch)
	}
}

func TestServeChatResumeReservation(t *testing.T) {
	r := newChatRig(t, bot.TrustHome)
	r.welcome()
	run := r.enqueue("work", "first")
	p, _ := r.next()
	p.accept("first")
	reset := r.Now().Add(time.Hour)
	p.emit(agent.ChatEvent{Kind: agent.Failed, Diagnosis: &agent.Diagnosis{Code: "limit"}, NativeTurn: "first", ResetAt: reset})
	r.phase("waiting_limit")
	r.shutdown()
	r.offset.Store(int64(time.Hour))
	s := r.stateFile()
	seg := s.Conversations[s.MainConversation].CurrentSegment
	gate := botrun.Gate{Now: r.Now(), Segment: seg.ID, Session: seg.SessionID, Trusted: true, Profile: r.Agent}
	resume := r.run(run.ID).Admit(gate).Run.Admit(gate)
	if resume.Phase != "preparing" || resume.Attempt != 2 {
		t.Fatal(resume)
	}
	check(t, botrun.Save(t.Context(), r.Bot, resume.Run))
	previous := exec.CommandContext(t.Context(), "/bin/sleep", "60")
	previous.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	check(t, previous.Start())
	defer func() {
		if previous.ProcessState == nil {
			previous.Process.Kill()
			previous.Wait()
		}
	}()
	g, err := identify(t.Context(), previous.Process.Pid)
	check(t, err)
	s.Groups = map[string]processGroup{s.MainConversation: g}
	data, err := json.Marshal(s)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(r.State, "state.json"), data, 0600))
	r.start()
	r.view(func(v chatSnapshot) bool {
		return v.State == "reconciling" && v.Attempt == 2 && r.run(run.ID).Reconcile
	})
	if len(r.adapter.launches) != 0 {
		t.Fatal("opened before exit")
	}
	check(t, previous.Process.Kill())
	previous.Wait()
	v := r.phase("error")
	if v.Diagnosis.Code != "interrupted" || len(r.stateFile().Groups) > 0 || r.count("message") != 2 || r.count("intent") != 2 || r.count("final") != 3 || len(r.adapter.launches) != 0 {
		t.Fatal(v, r.events())
	}
}
