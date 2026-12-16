package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/limits"
)

func TestRemoveDuringWork(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "herdr-bots")
	overlay := bin + ".json"
	check(t, os.WriteFile(overlay, []byte(`{"Replace":{"../trash/trash.go":"../../cmd/herdr-bots/testdata/trash.go"}}`), 0600))
	build := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, "-o", bin, "../../cmd/herdr-bots")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, phase := range []string{"start", "turn", "question", "precheck", "limits", "send", "writer", "reviewer"} {
		t.Run(phase, func(t *testing.T) { removeDuringWork(t, bin, phase) })
	}
}

func removeDuringWork(t *testing.T, bin, phase string) {
	f := setup(t, "codex")
	home := t.TempDir()
	root := install.BotsDir(home)
	check(t, os.MkdirAll(filepath.Dir(root), 0700))
	check(t, os.Symlink(f.Root, root))
	check(t, os.WriteFile(filepath.Join(f.Root, "hc"), []byte(`#!/bin/sh
test ! -e "$STATE" && test -d "$STATE.removed" || exit 1
echo '{"result":{"terminals":[]}}'
`), 0700))
	remove := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "rm", "-bot", f.ID, "-yes")
		cmd.Env = []string{"HOME=" + home, "PATH=" + f.Root, "HC_SESSION=test", "STATE=" + f.State}
		return cmd.Run()
	}
	f.ready()
	var cli *chatCLI
	started, stopped := make(chan struct{}), make(chan struct{})
	switch phase {
	case "writer", "reviewer":
		f.nightAgents()
		f.pair("night", "remember")
		f.Setenv("HOLD", phase)
		f.queue("tidy")
	case "start":
		f.h.block, f.h.wait = "w-demo-1-1", make(chan struct{})
		f.worker(f.item("").N, "codex")
	case "turn", "question":
		f.queue("")
	case "send":
		f.worker(f.item("").N, "codex")
		f.pulse()
		f.status("t2", "idle")
		f.h.onSend = func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			close(stopped)
			return ctx.Err()
		}
	default:
		a := f.rule("cron")
		a.Trigger = automation.Trigger{Schedule: "hourly"}
		if phase == "precheck" {
			a.Precheck = `sleep 90 & echo $! > "$HOME/child"; wait`
		} else {
			f.Config.fetch = func(ctx context.Context, _ string) limits.Report {
				close(started)
				<-ctx.Done()
				close(stopped)
				return limits.Report{}
			}
		}
		f.rules(a)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := f.Serve(ctx); done <- err }()
	defer func() { cancel(); check(t, <-done) }()
	snapshot := func() string {
		data, _ := os.ReadFile(filepath.Join(f.Root, "state/pub", "chat-"+f.ID+"-"+f.state().MainConversation+".json"))
		return string(data)
	}
	var child int
	switch phase {
	case "start":
		eventually(t, func() bool { f.h.Lock(); defer f.h.Unlock(); return len(f.h.starts) == 1 })
	case "turn", "question":
		cli = take(t, f.adapter.launches)
		take(t, cli.inputs)
		cli.hang.Store(true)
		cli.accept("turn")
		if phase == "question" {
			cli.ask("turn")
			eventually(t, func() bool { return strings.Contains(snapshot(), `"state":"question"`) })
		} else {
			eventually(t, func() bool { return f.load(f.runs()[1]).Phase == "accepted" })
		}
	case "precheck", "writer", "reviewer":
		eventually(t, func() bool {
			data, _ := os.ReadFile(filepath.Join(f.Root, "child"))
			_, err := fmt.Sscan(string(data), &child)
			return err == nil
		})
		if phase != "precheck" {
			f.queue("")
			check(t, Wake(ctx, f.Root))
			cli = take(t, f.adapter.launches)
			take(t, cli.inputs)
		}
	case "limits", "send":
		select {
		case <-started:
		case <-time.After(4 * time.Second):
			t.Fatal("worker did not start")
		}
	}
	other, err := bot.New(ctx, f.Root, "other", "Other", "", f.Agent, bot.TrustHome)
	check(t, err)
	check(t, Wake(ctx, f.Root))
	second := take(t, f.adapter.launches)
	take(t, second.inputs)
	if second.BotID != other.ID {
		t.Fatal(second.BotID)
	}
	second.accept("intro")
	second.complete("intro", "NO_REPLY")
	take(t, second.closed)
	path := filepath.Join(f.Root, "state/pub", "chat-"+f.ID+"-"+f.state().MainConversation+".json")
	before := time.Now()
	check(t, remove())
	if cli != nil {
		if elapsed := time.Since(before); elapsed >= botrun.StopTimeout {
			t.Fatal("rm waited for the normal drain deadline", elapsed)
		}
		select {
		case <-cli.exit:
		default:
			t.Fatal("chat survived removal")
		}
		cli.complete("turn", "late")
	}
	check(t, Wake(ctx, f.Root))
	eventually(t, func() bool { _, err := os.Stat(path); return os.IsNotExist(err) })
	if phase == "limits" || phase == "send" {
		select {
		case <-stopped:
		default:
			t.Fatal("worker still running")
		}
	}
	if child > 0 {
		eventually(t, func() bool { return syscall.Kill(child, 0) == syscall.ESRCH })
	}
	next, err := bot.New(ctx, f.Root, f.Slug, "New", "", f.Agent, bot.NoLaunch)
	check(t, err)
	if remove() == nil {
		t.Fatal("stale removal")
	}
	if _, err := os.Stat(f.State); !os.IsNotExist(err) {
		t.Fatal("old state recreated", err)
	}
	if err := f.PrepareChat(); err == nil {
		t.Fatal("prepared old UUID")
	}
	if got, err := bot.Load(f.Root, f.Slug); err != nil || got.ID != next.ID {
		t.Fatal(got, err)
	}
	rows, _, err := botjournal.Read(next.State, botjournal.Position{}, f.d.warn)
	check(t, err)
	for _, e := range rows {
		if e.Bot != next.ID || e.Run != "" {
			t.Fatal(e)
		}
	}
	if rows := f.runs(); len(rows) != 1 || rows[0].Bot != other.ID {
		t.Fatal(rows)
	}
}

func TestRemoveChatsWithoutStatus(t *testing.T) {
	r := newChatRig(t, bot.NoLaunch)
	r.start()
	v := r.phase("error")
	r.shutdown()
	pub := filepath.Join(r.Root, "state/pub")
	if err := os.Remove(filepath.Join(pub, "status.json")); !os.IsNotExist(err) {
		check(t, err)
	}
	other := filepath.Join(pub, "chat-"+bot.UUID()+"-main.json")
	check(t, os.WriteFile(other, []byte("{}"), 0600))
	check(t, os.Rename(r.State, r.State+".removed"))
	check(t, sweep(r.Root, r.ID, 0))
	// A late update still in the loop must not republish a removed home.
	d := newServer(r.Config)
	d.homes = map[string]*home{r.ID: {chats: map[string]*chatSlot{v.Conversation: {view: v}}}}
	check(t, d.publishChats())
	if _, err := os.Stat(filepath.Join(pub, "chat-"+r.ID+"-"+v.Conversation+".json")); !os.IsNotExist(err) {
		t.Fatal("stale snapshot", err)
	}
	_, err := os.Stat(other)
	check(t, err)
}
