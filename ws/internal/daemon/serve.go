// Package daemon runs the Herdr bot queue.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/source/herdr"
)

type Config struct {
	Root, Link string // D6 and the installed herdr-bots symlink.
	HC         hcx.Client
	Now        func() time.Time
	logger     *log.Logger
	fetch      func(context.Context, string) limits.Report
}

func (c Config) warn(err error) {
	if err != nil {
		c.logger.Print(err)
	}
}

// Serve returns the holder's PID if another daemon owns the lock.
func (c Config) Serve(ctx context.Context) (int, error) {
	dir := filepath.Join(c.Root, "state")
	for _, sub := range []string{"log", "pub"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			return 0, err
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		var pid int
		_, err = fmt.Fscan(f, &pid)
		return pid, err
	}
	if err != nil {
		return 0, err
	}
	if _, err = fmt.Fprintln(f, os.Getpid()); err != nil {
		return 0, err
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	self, err := os.Stat(exe)
	if err != nil {
		return 0, err
	}
	current, err := os.Stat(c.Link)
	if err != nil {
		return 0, err
	}
	if !os.SameFile(self, current) {
		return 0, errors.New("herdr-bots is not the current release")
	}
	output := daemonLog(filepath.Join(dir, "log/daemon.log"))
	if _, err := output.Write(nil); err != nil {
		return 0, err
	}
	c.logger = log.New(output, "", log.LstdFlags)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	d := newServer(c)
	closeSocket, err := d.listen(ctx)
	if err != nil {
		return 0, err
	}
	defer closeSocket()
	d.loop(ctx, poll.C)
	return 0, nil
}

type server struct {
	Config
	homes     map[string]*home
	terms     map[string]hcx.Terminal
	updates   []herdr.Update
	cold      map[string][]herdr.Update
	sourceErr error
	inboxErr  error
	tick      time.Time
	cards     []botrun.Card
	published []botrun.Card
	last      []byte
	runsAt    time.Time
	zonePath  string
	zoneFile  os.FileInfo
	zone      *time.Location
	group     map[string][]botrun.Run
	controls  chan control
	changes   chan chatUpdate
	instance  string
	revision  uint64
	limits    map[string]botrun.Limit
	saveLimit map[string]bool
	fetching  map[string]bool
	prs       map[string]*prPoll
	awake     *exec.Cmd
	night     *night
}

func newServer(c Config) *server {
	var zonePath string
	if c.Now == nil {
		c.Now = time.Now
		if path, ok := os.LookupEnv("TZ"); !ok {
			zonePath = "/etc/localtime"
		} else if filepath.IsAbs(path) {
			zonePath = path
		}
	}
	if c.logger == nil {
		c.logger = log.Default()
	}
	if c.fetch == nil {
		c.fetch = func(ctx context.Context, app string) limits.Report {
			if p, ok := limits.ForBot(app); ok {
				return p.Fetch(ctx)
			}
			return limits.Report{}
		}
	}
	d := &server{Config: c, controls: make(chan control), changes: make(chan chatUpdate), instance: bot.UUID(), tick: c.Now(), zonePath: zonePath,
		limits: map[string]botrun.Limit{}, saveLimit: map[string]bool{}, fetching: map[string]bool{}, prs: map[string]*prPoll{}}
	d.loadLimits()
	return d
}

func (d *server) update(u herdr.Update) {
	d.sourceErr = u.Err
	if u.Err == nil {
		d.terms = u.Terminals
		d.updates = append(d.updates, u)
	}
}

func (d *server) loop(ctx context.Context, poll <-chan time.Time) {
	stream := make(chan herdr.Update)
	go herdr.Watch(ctx, d.HC, stream)
	var wg sync.WaitGroup
	done := make(chan func())
	async := func(job func() func()) {
		wg.Go(func() {
			result := job()
			select {
			case done <- result:
			case <-ctx.Done():
			}
		})
	}
	defer d.keepAwake(false)
	var reading, inbox, checkedInbox bool
	var inboxAt [2]time.Time
	var resume <-chan time.Time
	var pending []herdr.Update
	refresh, readCards := true, true
	var sweeping bool
	var swept time.Time
	for ctx.Err() == nil {
		if !sweeping && d.Now().Sub(swept) >= 30*time.Second {
			startup := swept.IsZero()
			sweeping, swept = true, d.Now()
			async(func() func() {
				d.removals(ctx, startup)
				return func() { sweeping, refresh, readCards = false, true, true }
			})
		}
		if refresh && !reading && checkedInbox {
			refresh, reading = false, true
			for _, u := range pending {
				d.update(u)
			}
			pending = nil
			// Discard snapshots that overlap a write, even if it finishes first.
			skip := map[string]bool{}
			generations := map[string]int{}
			for id, h := range d.homes {
				skip[id] = h.busy
				generations[id] = h.generation
			}
			async(func() func() {
				rows := d.read()
				return func() {
					reading = false
					for _, p := range rows {
						p.skip = skip[p.ID]
						if h := d.homes[p.ID]; h != nil && generations[p.ID] != h.generation {
							p.skip = true
							refresh = true
						}
					}
					work := d.plan(rows)
					for _, p := range rows {
						if p.err != nil {
							continue
						}
						p.typing(ctx, &wg)
						for _, job := range []func() func(){p.startTelegram(ctx), p.startDelivery(ctx)} {
							if job == nil {
								continue
							}
							async(func() func() {
								apply := job()
								return func() {
									apply()
									refresh = true
								}
							})
						}
					}
					resume = d.nextResume()
					d.keepAwake(d.active(runtime.GOOS))
					for _, p := range work {
						if p.h.ctx == nil {
							p.h.ctx, p.h.cancel = context.WithCancelCause(ctx)
						}
						if p.probe {
							async(func() func() {
								access := p.probeChat(p.h.ctx, p.Agent)
								return func() {
									p.h.probing = false
									if p.Agent == p.h.profile {
										p.h.access = access
										p.h.retryProbe = d.Now().Add(2 * time.Second)
									}
									refresh = true
								}
							})
						}
						for _, profile := range p.sides {
							async(func() func() {
								access := p.probeChat(p.h.ctx, profile)
								return func() {
									if a := p.h.sides[profile]; a != nil {
										a.Diagnosis, a.probing, a.retry = access, false, d.Now().Add(2*time.Second)
									}
									refresh = true
								}
							})
						}
						for _, ref := range p.poll {
							async(func() func() {
								apply := d.pollPR(p.h.ctx, p, ref)
								return func() {
									apply()
									refresh = true
								}
							})
						}
						async(func() func() {
							err := p.execute(p.h.ctx)
							return func() {
								for _, send := range p.signals {
									p.signal(&wg, send)
								}
								if d.finish(p, err) {
									refresh, readCards = true, true
								}
								if err == nil && p.err == nil && d.homes[p.ID] == p.h {
									for _, turn := range p.launch {
										wg.Go(func() { turn.serve(p.h.ctx, d.changes) })
									}
								}
								if n := p.night; n != nil && d.night == n {
									pass, stop := context.WithCancel(ctx)
									n.cancel = stop
									async(func() func() {
										defer stop()
										draft := p.prepareNight(pass)
										return func() {
											if d.homes[p.ID] != p.h {
												draft.Close()
												d.night = nil
											} else {
												n.draft = &draft
											}
											refresh = true
										}
									})
								}
							}
						})
					}
				}
			})
		}
		if readCards && !inbox {
			readCards, inbox = false, true
			async(func() func() {
				var at [2]time.Time
				for i, path := range []string{"inbox.jsonl", "inbox.acked"} {
					if info, err := os.Stat(filepath.Join(d.Root, "state", path)); err == nil {
						at[i] = info.ModTime()
					}
				}
				if checkedInbox && d.inboxErr == nil && at == inboxAt {
					return func() { inbox = false }
				}
				read, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				cards, err := botrun.ReadInbox(read, d.Root, d.warn)
				return func() {
					inbox, checkedInbox, d.inboxErr = false, true, err
					if err == nil {
						d.cards, inboxAt = cards, at
					} else {
						d.warn(err)
					}
				}
			})
		}
		d.warn(d.publishChats())
		d.warn(d.publish())
		select {
		case <-ctx.Done():
		case c := <-d.controls:
			if c.Action == "ping" {
				c.reply <- nil
			} else if c.Action == "wake" {
				for _, h := range d.homes {
					h.retryProbe = time.Time{}
					for _, a := range h.sides {
						a.retry = time.Time{}
					}
					h.wake = h.busy
				}
				refresh = true
				c.reply <- nil
			} else {
				d.dispatch(c)
			}
		case u := <-d.changes:
			if h := d.homes[u.turn.address.Bot]; h != nil {
				slot := h.chats[u.turn.address.Conversation]
				if slot != nil && slot.turn == u.turn {
					u.view.Queued, u.view.Queue = slot.view.Queued, slot.view.Queue
					slot.view = u.view
					if u.done {
						if u.turn.profile == h.profile {
							h.access.Warnings = u.view.Diagnosis.Warnings
						}
						slot.turn = nil
						for len(u.turn.controls) > 0 {
							c := <-u.turn.controls
							c.reply <- ErrStale
						}
					}
					if u.refresh || u.done {
						h.generation++
						h.wake = h.busy
						refresh, readCards = true, true
					}
				}
			}
		case <-resume:
			refresh = true
		case <-poll:
			refresh, readCards = true, true
			if now := d.Now(); now.Sub(d.tick) >= 30*time.Second {
				d.tick = now
			}
		case u, ok := <-stream:
			if ok {
				pending = append(pending, u)
				refresh = true
			}
		case apply := <-done:
			apply()
		}
	}
	wg.Wait()
	for _, h := range d.homes {
		if h.parked != nil {
			h.parked.draft.Close()
		}
	}
	for range stream {
	}
}

func (d *server) nextResume() <-chan time.Time {
	now := d.Now()
	var next time.Time
	for _, h := range d.homes {
		if f := h.feedback; f != nil && !f.next.IsZero() && (next.IsZero() || f.next.Before(next)) {
			next = f.next
		}
		for _, r := range h.view.Waiting {
			for _, at := range []time.Time{r.ResumeAt, r.expires} {
				if at.After(now) && (next.IsZero() || at.Before(next)) {
					next = at
				}
			}
		}
	}
	if next.IsZero() {
		return nil
	}
	return time.After(next.Sub(now))
}
