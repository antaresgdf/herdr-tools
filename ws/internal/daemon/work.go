package daemon

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
)

// rm waits on this file after rename. Release it before taking write.lock.
func (p *batch) work(ctx context.Context) (*os.File, error) {
	f, err := bot.WorkLock(p.State)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err == nil {
		var current bot.Bot
		current, err = p.currentBot()
		if err == nil && !current.Trusted() {
			err = bot.ErrTrust
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (p *batch) fetchLimits(ctx context.Context) error {
	work, err := p.work(ctx)
	if err != nil {
		return err
	}
	defer work.Close()
	p.report = p.fetch(ctx, p.fetching)
	return ctx.Err()
}

// A child can hold the output pipe open after the shell exits.
func (p *batch) command(ctx context.Context, cmd *exec.Cmd, env ...string) error {
	if err := p.current(); err != nil {
		return err
	}
	cmd.Dir = p.Home
	cmd.Env = append(slices.DeleteFunc(cmd.Environ(), func(s string) bool { return strings.HasPrefix(s, "HC_TERMINAL_ID=") }), env...)
	return agent.RunGroup(ctx, cmd)
}

// Keep argv[0] visible to hc even after login shell startup.
func (p *batch) loginPath(ctx context.Context) (string, error) {
	shell := cmp.Or(os.Getenv("SHELL"), "/bin/sh")
	cmd := exec.CommandContext(ctx, shell, "-ilc", "exec /usr/bin/printenv PATH")
	var out strings.Builder
	cmd.Stdout = &out
	if err := p.command(ctx, cmd); err != nil {
		return "", err
	}
	path := strings.TrimSuffix(out.String(), "\n")
	return filepath.Dir(p.Link) + ":" + path[strings.LastIndexByte(path, '\n')+1:], nil
}

func (p *batch) precheck(ctx context.Context, c *botrun.Precheck) error {
	work, err := p.work(ctx)
	if err != nil {
		return err
	}
	defer work.Close()
	deadline, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	path, err := p.loginPath(deadline)
	code := -1
	if err == nil {
		cmd := exec.CommandContext(deadline, "/bin/sh", "-c", c.Command)
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		err = p.command(deadline, cmd, "PATH="+path, "HERDR_BOT_ID="+p.ID)
		c.Output = out.String()
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
	}
	if err != nil && c.Output == "" {
		c.Output = err.Error()
	}
	c.Code, c.TimedOut = &code, errors.Is(deadline.Err(), context.DeadlineExceeded)
	return ctx.Err()
}
