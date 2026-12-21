package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/automation"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/hcx"
)

func (p *batch) apply(d botrun.Decision) {
	p.decide(d.Run, d, nil)
}

func (p *batch) decide(before botrun.Run, d botrun.Decision, again reconsider) {
	r := d.Run
	for _, action := range d.Actions {
		switch action {
		case botrun.OpenProcess:
			continue
		case botrun.PostCard:
			if _, delivered := p.cards[r.ID]; p.Project != "" || delivered || p.h.inboxDown && r.Reason != "precheck_error" {
				continue
			}
		case botrun.CheckCommand:
			p.again, p.h.active = true, true
		case botrun.SaveRecord:
			if r.Status == "running" {
				p.h.active = true
			}
			if r.Status != "queued" || r.RunsIn != "worker" {
				delete(p.s.Opening, r.ID)
			}
			p.again = true
		case botrun.OpenTerminal:
			p.h.active = true
			p.s.Opening[r.ID] = p.now
			p.again = true
		}
		p.steps = append(p.steps, func(ctx context.Context) error {
			write := context.WithoutCancel(ctx)
			switch action {
			case botrun.SyncWait:
				return p.syncWait(write, r)
			case botrun.BindWorker:
				_, err := botitem.Update(write, p.Bot, r.Item, r.Bind)
				return err
			case botrun.CheckCommand:
				if err := p.confirm(ctx, "", before, d, again, nil); err != nil {
					return err
				}
				if err := p.precheck(ctx, &r.Precheck); err != nil {
					return err
				}
				return botrun.Save(write, p.Bot, r)
			case botrun.SaveRecord:
				if again == nil {
					return botrun.Save(write, p.Bot, r)
				}
				var addr string
				if before.Status == "running" && (!r.EndedAt.IsZero() || r.Status == "waiting_limit") {
					addr = r.Terminal
				}
				return p.confirm(write, addr, before, d, again, &r)
			case botrun.RemoveOnce, botrun.DisableOnce:
				return automation.FinishOnce(write, p.Bot, r.Snapshot(), action == botrun.RemoveOnce)
			case botrun.PostCard:
				return botrun.Deliver(write, p.Bot, r, p.warn)
			case botrun.PostReport:
				e := botitem.Event{By: "worker", At: r.CreatedAt, Kind: "comment", Run: r.ID, Text: r.Report.Text, Files: r.Report.Files}
				r.Report = nil
				return botitem.PostResult(write, p.Bot, r.Item, e)
			case botrun.PostItem:
				e := botitem.Event{By: "bot", At: r.EndedAt, Kind: "comment", Run: r.ID, Text: r.Result.Text}
				if r.Status != "done" {
					e.By, e.Text = "herdr", cmp.Or(r.Reason, r.Status)
				}
				for _, file := range r.Result.Files {
					e.Files = append(e.Files, filepath.Join(p.Root, "state/runs", r.ID, "files", file))
				}
				return botitem.PostResult(write, p.Bot, r.Item, e)
			case botrun.StopTerminal:
				if err := p.confirm(ctx, r.Terminal, before, d, again, nil); err != nil {
					return err
				}
				work, err := p.work(ctx)
				if err != nil {
					return err
				}
				defer work.Close()
				if err := bot.RemoveTerminal(ctx, p.HC, p.terms[r.Terminal]); err != nil {
					return err
				}
				p.replaced = r.Terminal
				return nil
			case botrun.OpenTerminal:
				if err := p.confirm(write, "", before, d, again, &r); err != nil {
					return err
				}
				if err := p.open(ctx, r); err == errChanged {
					return err
				} else if err != nil {
					p.attempt(r.ID).failure = err.Error()
				}
				if p.opened.Address != "" {
					r.Terminal = p.opened.Address
					return botrun.Save(write, p.Bot, r)
				}
			case botrun.SendIdle, botrun.Send:
				p.attempt(r.ID).refused = true
				err := p.confirm(ctx, r.Terminal, r, d, again, nil)
				if err == nil {
					err = p.send(ctx, r, action == botrun.SendIdle)
				}
				if a := p.attempt(r.ID); a.refused {
					p.again = false
					if before.Status == "running" {
						return err // Recheck worker delivery before another attempt.
					}
					queued := r.Observe(botrun.Observation{Refused: true})
					if saveErr := queued.Run.Restore(write, p.Bot, r.SendingAt); saveErr != nil {
						return saveErr
					}
				} else if a.failure == "" {
					r.WorkerSent = true
					return r.Restore(write, p.Bot, r.SendingAt)
				}
				return err
			}
			return nil
		})
	}
}

func (p *batch) syncWait(ctx context.Context, r botrun.Run) error {
	return botitem.LimitWait(ctx, p.Bot, r.Item, r.ID, r.Interruption.At, func() (time.Time, error) {
		if !r.WaitUntil().IsZero() && r.Automation != "" {
			a, err := automation.Show(p.Bot, r.Automation)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return time.Time{}, err
			}
			if !r.WaitsFor(&a) {
				return time.Time{}, nil
			}
		}
		return r.WaitUntil(), nil
	})
}

func (p *batch) open(ctx context.Context, r botrun.Run) error {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	spec, _ := agent.Lookup(r.Agent.Agent)
	argv, err := agent.Interactive(r.Agent, []string{spec.Program}, agent.InteractiveOptions{Worker: true})
	if err != nil {
		return err
	}
	work, err := p.work(ctx)
	if err != nil {
		return err
	}
	defer work.Close()
	path, err := p.loginPath(ctx)
	if err != nil {
		return err
	}
	fields := map[string]string{"HERDR_BOT_WORKER": p.ID, "HERDR_BOT_WORK_ID": r.ID}
	if spec.WorkerFlags != nil {
		flags, err := spec.WorkerFlags(ctx, agent.Launch{Dir: r.CWD, Path: path, Profile: r.Agent}, fields)
		if err != nil {
			return err
		}
		argv = append(argv, flags...)
	}
	fields["PATH"] = path
	o := hcx.StartOptions{Argv: argv, Env: fields}
	o.CWD, o.Name = r.CWD, fmt.Sprintf("w-%s-%d-%d", p.Slug, r.Item, r.K)
	o.Labels = map[string]string{"herdr.bot.worker": p.ID, "herdr.bot.item": strconv.Itoa(r.Item), "herdr.bot.run": r.ID}
	if err = p.current(); err != nil {
		return err
	}
	p.opened, err = p.HC.Start(ctx, o)
	if err != nil {
		return err
	}
	if _, err = p.HC.Wait(ctx, p.opened.Address, 2*time.Second); err != nil {
		return err
	}
	t, err := p.HC.Get(ctx, p.opened.Address)
	if err == nil {
		p.opened = t
		if t.State == "finished" {
			return errors.New(r.ExitReason(t))
		}
	}
	return err
}

func (p *batch) send(ctx context.Context, r botrun.Run, idle bool) error {
	a := p.attempt(r.ID)
	work, err := p.work(ctx)
	if err != nil {
		return err
	}
	defer work.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	send, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		if context.Cause(ctx) == os.ErrNotExist {
			cancel()
		} else {
			// Leave a second of the shutdown budget for the client to exit.
			time.AfterFunc(9*time.Second, cancel)
		}
	})
	defer stop()
	started, err := p.HC.Send(send, r.Terminal, r.Message(), idle)
	if err == nil && r.Agent.Agent == "pi" && !started {
		err = fmt.Errorf("Pi did not start the assignment. Check terminal %s before sending it again.", r.Terminal)
	}
	a.returned = p.Now()
	var failure *hcx.Error
	a.refused = errors.As(err, &failure) && (failure.Kind == "status_mismatch" || failure.Kind == "blocked")
	if err != nil && !a.refused {
		a.failure = err.Error()
	}
	p.warn(err)
	return nil
}
