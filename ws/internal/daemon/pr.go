package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/botrun"
)

type prCheck struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Started string `json:"started"`
	Outcome string `json:"outcome"`
}

type prView struct {
	PR        string    `json:"pr"`
	State     string    `json:"state"`
	Mergeable string    `json:"mergeable"`
	Head      string    `json:"headRefOid"`
	Checks    []prCheck `json:"checks"`
}

type prPoll struct {
	At time.Time `json:"at"`
	prView
	err error
}

func (p *batch) readPR(ctx context.Context, ref string) (prView, error) {
	repo, number, _ := strings.Cut(ref, "#")
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	work, err := p.work(ctx)
	if err != nil {
		return prView{}, err
	}
	defer work.Close()
	path, err := p.loginPath(ctx)
	if err != nil {
		return prView{}, err
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/env", "PATH="+path, "gh", "pr", "view", number, "--repo", repo, "--json", "state,mergeable,headRefOid,statusCheckRollup").Output()
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) && len(failure.Stderr) > 0 {
			if failure.ExitCode() == 127 {
				return prView{}, errors.New("GitHub CLI (gh) not found in your login shell's PATH")
			}
			err = errors.New(strings.TrimSpace(string(failure.Stderr)))
		}
		return prView{}, err
	}
	var data struct {
		State, Mergeable, HeadRefOid string
		StatusCheckRollup            []struct {
			Name, DetailsURL, StartedAt, Status, Conclusion string
			Context, TargetURL, CreatedAt, State            string
		}
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return prView{}, err
	}
	v := prView{PR: ref, State: data.State, Mergeable: data.Mergeable, Head: data.HeadRefOid}
	for _, c := range data.StatusCheckRollup {
		v.Checks = append(v.Checks, prCheck{cmp.Or(c.Name, c.Context), cmp.Or(c.DetailsURL, c.TargetURL),
			cmp.Or(c.StartedAt, c.CreatedAt), cmp.Or(c.Conclusion, c.Status, c.State)})
	}
	slices.SortFunc(v.Checks, func(a, b prCheck) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.URL, b.URL),
			strings.Compare(a.Started, b.Started), strings.Compare(a.Outcome, b.Outcome))
	})
	return v, nil
}

func (v prView) ready() bool {
	if v.State == "MERGED" || v.State == "CLOSED" || v.Mergeable == "CONFLICTING" {
		return true
	}
	done := len(v.Checks) > 0
	for _, c := range v.Checks {
		switch c.Outcome {
		case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
			return true
		case "SUCCESS", "SKIPPED", "NEUTRAL", "STALE":
		default:
			done = false
		}
	}
	return done
}

func (v prView) event() botrun.Event {
	data, _ := json.Marshal(v)
	url := "https://github.com/" + strings.Replace(v.PR, "#", "/pull/", 1)
	return botrun.Event{Key: fmt.Sprintf("pr:%x", sha256.Sum256(data)), Text: url + "\n" + string(data)}
}

func (d *server) pollPR(ctx context.Context, p *batch, ref string) func() {
	v, err := p.readPR(ctx, ref)
	return func() {
		if ctx.Err() != nil {
			delete(d.prs, ref)
			return
		}
		d.prs[ref] = &prPoll{d.Now(), v, err}
	}
}

func (p *batch) watchPR(d *server, q botrun.Request, old prPoll) {
	a := q.Rule
	ref := a.Trigger.PR
	if old.PR == ref {
		p.s.PR[a.ID] = old
	}
	if q.PendingOnce() {
		return
	}
	poll, ok := d.prs[ref]
	if !ok && old.PR == ref && p.now.Sub(old.At) < time.Minute {
		poll, ok = &old, true
	}
	if !ok {
		d.prs[ref] = nil // Reserve one request across all homes.
		p.poll = append(p.poll, ref)
		return
	}
	if poll == nil || poll.At.Before(a.Since) {
		return
	}
	if poll.err != nil {
		id := "pr_" + mark(a.ID, old.At)
		if _, posted := p.cards[id]; !posted {
			card := botrun.Card{Bot: p.ID, ID: id, At: poll.At, Kind: "error", Title: "PR " + ref, Body: poll.err.Error()}
			p.steps = append(p.steps, func(ctx context.Context) error { return botrun.Post(ctx, p.Bot, card, p.warn) })
		}
		return
	}
	p.s.PR[a.ID] = *poll
	if !poll.ready() {
		return
	}
	q.Event = poll.event()
	key := mark(a.ID, a.Since) + ":" + q.Event.Key
	_, q.Seen = p.s.Seen[key]
	if r := q.Queue().Run; r.ID != "" {
		p.create(r)
		p.s.Seen[key] = p.now
	}
}
