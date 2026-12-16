package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
)

func TestLimitFetch(t *testing.T) {
	f := setup(t, "codex")
	f.now = f.now.Truncate(time.Hour).Add(5 * time.Minute)
	f.ready()
	clear(f.d.limits)
	early, late := f.now.Add(time.Minute), f.now.Add(time.Hour)
	calls := 0
	f.fetch = func(_ context.Context, app string) limits.Report {
		calls++
		if app != "codex" {
			t.Fatal(app)
		}
		if calls == 1 {
			return limits.Report{Windows: []limits.Window{
				{Group: limits.GroupSession, UsedPercent: 90, ResetsAt: &early},
				{Group: limits.GroupWeekly, UsedPercent: 90, ResetsAt: &late},
			}}
		}
		return limits.Report{Code: limits.CodeNetwork}
	}
	f.d.fetch = f.fetch
	once, cron := f.rule("once"), f.rule("cron")
	once.Trigger = automation.Trigger{Once: true, By: f.now}
	cron.Trigger = automation.Trigger{Schedule: "hourly"}
	f.rules(once, cron)
	f.pulse()
	f.pulse()
	if calls != 1 || len(f.runs()) != 3 || len(f.sent) != 0 {
		t.Fatal(calls, f.runs())
	}
	for _, r := range f.runs()[1:] {
		if r.Status != "deferred_limit" || !r.ResumeAt.Equal(late) || !r.EndedAt.IsZero() || !r.SendingAt.IsZero() {
			t.Error(r)
		}
	}
	f.now = early
	f.restart()
	clear(f.d.limits)
	f.pulse()
	if calls != 1 || len(f.sent) != 0 || f.d.active("darwin") || f.d.homes[f.ID].slots != 0 {
		t.Fatal(calls, f.sent, f.d.homes[f.ID])
	}
	f.now = late
	f.pulse()
	if calls != 2 || len(f.sent) != 1 || !slices.ContainsFunc(f.runs(), func(r botrun.Run) bool {
		return r.Status == "running" && r.LimitNote == "network"
	}) {
		t.Fatal(calls, f.runs())
	}
}

func TestLimitRetryAndRecovery(t *testing.T) {
	f := setup(t, "claude")
	f.ready()
	clear(f.d.limits)
	future := f.now.Add(time.Hour)
	reports := []limits.Report{
		{Code: limits.CodeRateLimited, RetryAfter: 90},
		{Code: limits.CodeNetwork},
		{Code: limits.CodeUnsupported},
		{Windows: []limits.Window{{Group: "weekly", Scope: "model", UsedPercent: 95, ResetsAt: &future}, {Group: "extra", UsedPercent: 99, ResetsAt: &future}, {Group: "session", UsedPercent: 91}}},
		{Code: limits.CodeNetwork},
	}
	calls := 0
	f.d.fetch = func(_ context.Context, app string) limits.Report {
		if app != "claude" || calls >= len(reports) {
			t.Fatal(app, calls)
		}
		calls++
		return reports[calls-1]
	}
	for i, pause := range []int{90, 120, 240, 300, 60} {
		for _, delay := range []int{pause - 1, 1} {
			r := f.trial("echo report")
			note := reports[i].Code
			if note == "" {
				note = "unknown reset"
			}
			if r.Status != "running" || r.LimitNote != note || calls != i+1 {
				t.Fatal(i, r, calls)
			}
			f.respond(r, "NO_REPLY")
			f.now = f.now.Add(time.Duration(delay) * time.Second)
		}
	}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(4 * time.Second); !ok(); {
		if time.Now().After(end) {
			t.Fatal("deadline exceeded")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPrecheckEnvironment(t *testing.T) {
	f := setup(t, "codex")
	t.Setenv("HC_TERMINAL_ID", "t9")
	c := botrun.Precheck{Command: `printf '%s' "$HERDR_BOT_ID${HC_TERMINAL_ID+inherited}"`}
	check(t, f.d.read()[0].precheck(t.Context(), &c))
	if c.Output != f.ID {
		t.Fatal(c.Output)
	}
}

func TestPrecheckGroupTimeout(t *testing.T) {
	f := setup(t, "codex")
	p := f.d.read()[0]
	c := botrun.Precheck{Command: "sleep 90 & echo $$ $!; wait"}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := p.precheck(ctx, &c)
	if !errors.Is(err, context.DeadlineExceeded) || !c.TimedOut || c.Code == nil || *c.Code == 0 {
		t.Fatal(err, c)
	}
	var pid, child int
	_, err = fmt.Sscan(c.Output, &pid, &child)
	check(t, err)
	eventually(t, func() bool { return syscall.Kill(-pid, 0) == syscall.ESRCH && syscall.Kill(child, 0) == syscall.ESRCH })
}

func TestPrecheckOrphanOutput(t *testing.T) {
	f := setup(t, "codex")
	p := f.d.read()[0]
	c := botrun.Precheck{Command: "trap '' HUP; sleep 3 & echo $!"}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = p.precheck(ctx, &c)
	if !c.TimedOut || time.Since(start) > 2*time.Second {
		t.Fatal("child kept the output pipe open past the deadline", c)
	}
}

func TestCommandAfterCrash(t *testing.T) {
	if job := os.Getenv("TEST_CRASH_JOB"); job != "" {
		root := os.Getenv("HOME")
		b, err := bot.Load(root, "demo")
		check(t, err)
		if job == "writer" {
			_, err = agent.Run(t.Context(), b.Agent, b.Home, "input", nil, "")
		} else {
			p := batch{Config: Config{Root: root}, Bot: b}
			err = p.precheck(t.Context(), &botrun.Precheck{Command: `exec "$HOME/child"`})
		}
		t.Fatal("command returned before crash", err)
	}
	for _, job := range []string{"writer", "precheck"} {
		t.Run(job, func(t *testing.T) {
			f := setup(t, "codex")
			child := filepath.Join(f.Root, "child")
			check(t, os.WriteFile(child, []byte(`#!/bin/sh
echo $$ > "$HOME/pid"
exec /bin/sleep 6
`), 0700))
			if job == "writer" {
				t.Setenv("SHELL", child)
			}
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCommandAfterCrash$")
			cmd.Env = append(os.Environ(), "TEST_CRASH_JOB="+job)
			check(t, cmd.Start())
			defer cmd.Wait()
			var pid int
			eventually(t, func() bool {
				data, _ := os.ReadFile(filepath.Join(f.Root, "pid"))
				_, err := fmt.Sscan(string(data), &pid)
				return err == nil
			})
			check(t, cmd.Process.Kill())
			eventually(t, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
		})
	}
}

func TestAwakeWhileRunning(t *testing.T) {
	f := setup(t, "codex")
	f.ready()
	f.queue("")
	f.pulse()
	d := f.d
	defer d.keepAwake(false)
	d.keepAwake(d.active("linux"))
	if d.awake != nil {
		t.Fatal(d.awake)
	}
	d.keepAwake(d.active("darwin"))
	cmd := d.awake
	if cmd == nil || !slices.Equal(cmd.Args, []string{"caffeinate", "-i", "-w", fmt.Sprint(os.Getpid())}) {
		t.Fatal(cmd)
	}
	d.homes["other"] = &home{active: true}
	d.keepAwake(d.active("darwin"))
	d.homes[f.ID].active = false
	d.keepAwake(d.active("darwin"))
	if d.awake != cmd || cmd.Process.Signal(syscall.Signal(0)) != nil {
		t.Fatal(d.awake)
	}
	delete(d.homes, "other")
	d.keepAwake(d.active("darwin"))
	if d.awake != nil || cmd.ProcessState == nil {
		t.Fatal(d.awake)
	}
}

func TestDaemonLog(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "daemon.log")
	w := daemonLog(name)
	data := make([]byte, 5<<20)
	for i := range 4 {
		data[0] = byte(i)
		n, err := w.Write(data)
		check(t, err)
		if n != len(data) {
			t.Fatal(n)
		}
	}
	entries, err := os.ReadDir(dir)
	check(t, err)
	if len(entries) != 3 {
		t.Fatal(entries)
	}
	for i, suffix := range []string{"", ".1", ".2"} {
		part, err := os.ReadFile(name + suffix)
		check(t, err)
		if len(part) != len(data) || part[0] != byte(3-i) {
			t.Fatal(i, len(part))
		}
	}
}
