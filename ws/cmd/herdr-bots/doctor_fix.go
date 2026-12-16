package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/daemon"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/version"
)

func daemonPID(root string) (int, error) {
	f, err := os.Open(filepath.Join(root, "state/daemon.lock"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return 0, err
	}
	var pid int
	_, err = fmt.Fscan(f, &pid)
	return pid, err
}

func (c *cli) activeTurns(runs []botrun.Run) (bool, error) {
	if running(runs, "") {
		return true, nil
	}
	bots, err := bot.List(c.root)
	if err != nil {
		return false, err
	}
	for _, b := range bots {
		_, busy, err := daemon.ChatState(b)
		if err != nil || busy {
			return busy, err
		}
	}
	return false, nil
}

func (c *cli) checkDaemon(r *report, runs []botrun.Run) (snapshot, string) {
	s, _, err := c.snapshot()
	d := s.Daemon
	ping, stop := context.WithTimeout(c.ctx, time.Second)
	alive := daemon.Ping(ping, c.root) == nil
	stop()
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()
	pid, lockErr := daemonPID(c.root)
	terms, hcErr := (hcx.Client{}).List(ctx)
	var global bot.Bot
	if hcErr != nil {
		r.add(global, "hc", "error", hcErr.Error(), "Open Herdr and check that hc is on PATH with hc ls", false)
	} else {
		r.lines = append(r.lines, "hc available")
	}
	if d.InboxError != "" {
		r.add(global, "inbox", "error", d.InboxError, "Open Inbox and check file access.", false)
	}
	var address string
	conflict := false
	for _, t := range terms {
		if t.State != "live" || strings.Contains(t.Address, "/") || t.Name != "herdr-bots" {
			continue
		}
		if t.Labels["herdr.bots"] == "daemon" && pid > 0 && pid == t.PID && pid == d.PID {
			address = t.Address
		} else {
			conflict = true
		}
	}
	if err == nil {
		r.lines = append(r.lines, fmt.Sprintf("daemon %s API %d, CLI %s API %d", d.Version, d.API, version.Version, version.API), "daemon tick "+d.TickAt.Format(time.RFC3339))
	}
	code, msg, action := "", "", ""
	switch {
	case lockErr != nil:
		code, msg = "daemon_lock", lockErr.Error()
	case !alive && pid == 0:
		code, msg, action = "daemon_stopped", "Shared Bots daemon stopped", "Fix starts the shared daemon."
	case err != nil:
		code, msg = "daemon_status", err.Error()
	case d.Info != version.Get():
		code, msg = "daemon_mismatch", fmt.Sprintf("Shared daemon %s API %d, CLI %s API %d", d.Version, d.API, version.Version, version.API)
	case !s.fresh() && !alive:
		code, msg = "daemon_hung", "Shared daemon has not ticked for over 90 seconds and does not answer."
	case !alive:
		code, msg = "daemon_unavailable", "Shared daemon does not answer."
	case !s.fresh():
		r.add(global, "daemon_tick", "warning", "Daemon answers but the tick is over 90 seconds old.", "Wait 30 seconds and select Run doctor.", false)
		return s, ""
	default:
		return s, ""
	}
	if code == "daemon_hung" || code == "daemon_mismatch" {
		if busy, err := c.activeTurns(runs); err != nil {
			action = "Check bot state before restarting. " + err.Error()
			address = ""
		} else if busy {
			msg += " A turn is in progress."
			action = waitTurn
			address = ""
		} else if address != "" {
			action = "Fix restarts the shared daemon."
		}
	} else {
		address = ""
	}
	fixable := code == "daemon_stopped" || address != ""
	if action == "" {
		action = "Bots settings → Open terminal. Check state/log/daemon.log and state/pub."
	}
	if conflict {
		fixable = false
		action = "Check the terminal named herdr-bots in Herdr. Doctor cannot confirm its owner."
	}
	if hcErr != nil {
		fixable = false
		action = "Restore hc and select Run doctor."
	}
	r.add(global, code, "error", msg, action, fixable)
	return s, address
}

func (c *cli) repairDoctor(bots []bot.Bot, findings []finding) []repair {
	repairs := []repair{}
	for _, b := range bots {
		for _, code := range []string{"generated_hooks", "stale_inbox"} {
			i := slices.IndexFunc(findings, func(f finding) bool { return f.Bot == b.ID && f.Code == code && f.Fixable })
			if i < 0 {
				continue
			}
			msg, err := c.repairHome(b, code)
			repairs = append(repairs, result(findings[i], msg, err))
		}
	}
	for _, f := range findings {
		if !f.Fixable || f.Bot != "" {
			continue
		}
		msg, err := c.repairDaemon()
		repairs = append(repairs, result(f, msg, err))
	}
	return repairs
}

func result(f finding, msg string, err error) repair {
	a := repair{Code: f.Code, Bot: f.Bot, Slug: f.Slug, Message: msg, Outcome: "fixed", Reason: f.Message}
	if err != nil {
		a.Outcome = "failed"
		if msg == "" {
			a.Message = f.Message
		}
		a.Reason = err.Error()
	} else if msg == "" {
		a.Outcome = "skipped"
		a.Message = f.Message
		a.Reason = "Condition changed before repair."
	}
	return a
}

func (c *cli) repairDaemon() (string, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
	defer cancel()
	if err := os.MkdirAll(c.root, 0700); err != nil {
		return "", err
	}
	dir, err := os.Open(c.root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if err = bothist.Flock(ctx, dir); err != nil {
		return "", err
	}
	runs, err := botrun.List(c.root)
	if err != nil {
		return "", err
	}
	var current report
	s, address := c.checkDaemon(&current, runs)
	if !slices.ContainsFunc(current.Findings, func(f finding) bool { return f.Fixable }) {
		return "", nil
	}
	hc := hcx.Client{}
	msg := "Started shared daemon"
	if address != "" {
		if err = c.stopIdle(ctx, address, s.Daemon.PID); err != nil {
			return "Restart shared daemon", err
		}
		msg = "Restarted shared daemon"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if err = hc.StartDaemon(ctx, filepath.Join(home, ".local/bin/herdr-bots")); err != nil {
		return "Start shared daemon", err
	}
	for {
		now, _, err := c.snapshot()
		if err == nil && now.fresh() && now.Daemon.Info == version.Get() && !now.Daemon.TickAt.Equal(s.Daemon.TickAt) && daemon.Ping(ctx, c.root) == nil {
			return msg, nil
		}
		select {
		case <-ctx.Done():
			return "Start shared daemon", fmt.Errorf("Waiting for a new tick and ping: %w", ctx.Err())
		case <-time.After(75 * time.Millisecond):
		}
	}
}

// Run reservations take a shared state lock. Block them until hc confirms exit.
func (c *cli) stopIdle(ctx context.Context, address string, pid int) error {
	state, err := os.Open(filepath.Join(c.root, "state"))
	if err != nil {
		return err
	}
	defer state.Close()
	if err = bothist.Flock(ctx, state); err != nil {
		return err
	}
	runs, err := botrun.List(c.root)
	if err != nil {
		return err
	}
	if busy, err := c.activeTurns(runs); err != nil {
		return err
	} else if busy {
		return errors.New(waitTurn)
	}
	owner, err := daemonPID(c.root)
	if err != nil {
		return err
	}
	if owner != pid {
		return errors.New("Daemon changed during diagnosis. Run doctor again.")
	}
	hc := hcx.Client{}
	if err = hc.Kill(ctx, address); err != nil {
		return err
	}
	owner, err = daemonPID(c.root)
	if err != nil {
		return err
	}
	if owner != 0 {
		return errors.New("Shared daemon still holds daemon.lock. Run doctor again.")
	}
	return nil
}

func (c *cli) repairHome(b bot.Bot, code string) (string, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
	defer cancel()
	write, err := b.LockState(ctx)
	if err != nil {
		return "", err
	}
	defer write.Close()
	current, err := bot.Load(c.root, b.Slug)
	if err != nil {
		return "", err
	}
	if current.ID != b.ID {
		return "", errors.New("Bot home changed. Run doctor again.")
	}
	if _, err = os.Stat(filepath.Join(b.State, "pending")); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("Wait for file history recovery and select Run doctor.")
	}
	work, err := os.OpenFile(filepath.Join(b.State, "work.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer work.Close()
	if err = syscall.Flock(int(work.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", errors.New("Bot home busy. " + waitTurn)
	}
	main, busy, err := daemon.ChatState(current)
	if err != nil {
		return "", err
	}
	runs, err := botrun.List(c.root)
	if err != nil {
		return "", err
	}
	if busy || running(runs, b.ID) {
		return "", errors.New(waitTurn)
	}
	if code == "generated_hooks" {
		files, err := current.GeneratedHooks(true)
		if len(files) == 0 {
			return "", err
		}
		return "Removed " + strings.Join(files, ", "), err
	}
	cards, err := botrun.ReadInbox(ctx, c.root, c.warn)
	if err != nil {
		return "", err
	}
	ids := staleCards(b.ID, main, runs, cards)
	if len(ids) == 0 {
		return "", nil
	}
	if err = botrun.Ack(ctx, c.root, b.ID, c.warn, ids...); err != nil {
		return "", err
	}
	return fmt.Sprintf("Old Inbox errors marked as read · %d", len(ids)), nil
}
