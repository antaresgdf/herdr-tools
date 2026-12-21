package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
)

func FinishRemoval(ctx context.Context, root, id string, warn func(error)) (string, error) {
	slug, err := bot.FinishRemoval(ctx, root, id, warn, func(unread int) error {
		return errors.Join(botitem.Remove(ctx, root, id), sweep(root, id, unread))
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("removal incomplete for %s: %w", id, err)
	}
	return slug, err
}

func sweep(root, id string, unread int) error {
	return records.Guard(root, syscall.LOCK_EX, func() error {
		var err error
		for _, dir := range []string{"", "items", "runs", "pub"} {
			err = errors.Join(err, records.Clean(filepath.Join(root, "state", dir)))
		}
		if id != "" {
			err = errors.Join(err, removeChats(root, id), removeStatus(root, id, unread))
		}
		return err
	})
}

func (c Config) removals(ctx context.Context, startup bool) {
	if startup {
		c.warn(sweep(c.Root, "", 0))
	}
	dir := filepath.Join(c.Root, "state/bots")
	entries, err := os.ReadDir(dir)
	if !errors.Is(err, os.ErrNotExist) {
		c.warn(err)
	}
	for _, e := range entries {
		err = nil
		if id, pending := strings.CutSuffix(e.Name(), ".removed"); pending {
			_, err = FinishRemoval(ctx, c.Root, id, c.warn)
		} else if startup && e.IsDir() && !strings.HasSuffix(e.Name(), ".new") {
			err = c.cleanBot(ctx, bothist.Paths{State: filepath.Join(dir, e.Name())})
		}
		if !errors.Is(err, os.ErrNotExist) {
			c.warn(err)
		}
	}
}

func (c Config) cleanBot(ctx context.Context, path bothist.Paths) error {
	lock, err := path.LockState(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	cleanup := records.Clean(path.State)
	if _, err = path.Recover(ctx); err == nil {
		return cleanup
	}
	id := filepath.Base(path.State)
	card := botrun.Card{Bot: id, At: c.Now(), ID: bot.UUID(), Kind: "error", Title: "File history recovery", Body: err.Error()}
	// Conflicts clear pending. Deduplicate failures that survive a restart.
	if info, e := os.Stat(filepath.Join(path.State, "pending")); e == nil {
		card.ID = mark("recovery_"+id, info.ModTime())
	}
	return errors.Join(cleanup, err, botrun.PostLocked(ctx, c.Root, path.State, c.warn, &card))
}

func (p *batch) cleanup(cards []botrun.Card) {
	keep := map[string]bool{}
	owners := map[string]*botrun.Run{}
	unread := map[string]bool{}
	for _, c := range cards {
		if !c.Read {
			unread[c.Run] = true
		}
	}
	for i := range p.runs {
		r := &p.runs[i]
		owners[r.ID] = r
		if r.RunsIn == "worker" && r.EndedAt.IsZero() {
			keep[r.Terminal] = true
		}
	}
	for _, i := range p.items {
		if !i.Closed() || p.now.Sub(i.ClosedAt) < 24*time.Hour {
			for _, link := range i.Links {
				if link.Kind == "worker" {
					keep[link.Ref] = true
				}
			}
		}
	}
	held := map[string]int{}
	for addr, t := range p.terms {
		owner := owners[t.Labels["herdr.bot.run"]]
		if owner == nil || !owner.MatchesLabels(t) || owner.Terminal != addr && t.State != "finished" {
			continue
		}
		r := *owner
		r.Terminal = addr
		held[r.ID]++
		last := p.s.LastTurn[addr]
		canceled := r.Reason == "stopped" && r.OwnsWorker(t) && (t.State == "finished" || r.MatchesWorkerAgent(t))
		if canceled || !keep[addr] && r.CanRemove(t, p.now, last) {
			p.steps = append(p.steps, func(ctx context.Context) error {
				if err := p.fresh(ctx, addr, true, nil); err == errChanged {
					return nil
				} else if err != nil {
					return err
				}
				work, err := p.work(ctx)
				if err != nil {
					return err
				}
				defer work.Close()
				err = bot.RemoveTerminal(ctx, p.HC, t)
				if err == nil {
					held[r.ID]--
				}
				p.warn(err)
				return nil
			})
		}
	}
runs:
	for _, r := range p.runs {
		if p.h.inboxDown || r.EndedAt.IsZero() || p.now.Sub(r.EndedAt) < 30*24*time.Hour || unread[r.ID] {
			continue
		}
		if d := r.Delivery; d != nil {
			if d.Pending() || d.Item != 0 && p.currentDelivery(*d) {
				continue
			}
			// A failure posted in this batch is missing from the Inbox snapshot.
			for i, part := range d.Parts {
				if part.Failed() && !p.cards[r.DeliveryFailure(i, p.now).ID] {
					continue runs
				}
			}
		}
		read, card := p.cards[r.ID]
		if p.Project == "" && !read && (card || slices.Contains(r.Replay(p.s.Alerts[r.Automation]).Actions, botrun.PostCard)) {
			continue
		}
		p.steps = append(p.steps, func(ctx context.Context) error {
			if held[r.ID] == 0 {
				p.warn(r.Remove(ctx, p.Bot))
			}
			return nil
		})
	}
	p.steps = append(p.steps, func(ctx context.Context) error {
		dir := filepath.Join(p.State, "journal")
		files, err := os.ReadDir(dir)
		cutoff := p.now.AddDate(0, 0, -90).Format(time.DateOnly)
		for _, f := range files {
			if name := f.Name(); name < cutoff && strings.HasSuffix(name, ".jsonl") {
				p.warn(os.Remove(filepath.Join(dir, name)))
			}
		}
		p.warn(err)
		return nil
	})
}

func (d *server) active(platform string) bool {
	if d.night != nil {
		return platform == "darwin"
	}
	for _, h := range d.homes {
		if h.active {
			return platform == "darwin"
		}
	}
	return false
}

func (d *server) keepAwake(active bool) {
	if active && d.awake == nil {
		cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
		if err := cmd.Start(); err != nil {
			d.warn(err)
			return
		}
		d.awake = cmd
	} else if !active && d.awake != nil {
		d.warn(d.awake.Process.Kill())
		_ = d.awake.Wait()
		d.awake = nil
	}
}

type daemonLog string

func (path daemonLog) Write(data []byte) (int, error) {
	const size = 5 << 20
	name := string(path)
	if info, err := os.Stat(name); err == nil && info.Size()+int64(len(data)) > size {
		if err = os.Rename(name+".1", name+".2"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
		if err = os.Rename(name, name+".1"); err != nil {
			return 0, err
		}
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return 0, err
	}
	n, err := f.Write(data[:min(len(data), size)])
	return n, errors.Join(err, f.Close())
}
