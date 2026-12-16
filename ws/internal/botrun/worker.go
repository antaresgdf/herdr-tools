package botrun

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/hcx"
)

var ErrWorker = errors.New("send -item requires the live worker assigned to this bot and item")

func SubmitReport(ctx context.Context, b bot.Bot, t hcx.Terminal, n int, text string, files []string) (string, error) {
	workID := t.Labels["herdr.bot.run"]
	if t.State != "live" || workID == "" || t.Labels["herdr.bot.worker"] != b.ID {
		return "", ErrWorker
	}
	r := Run{Bot: b.ID, Source: "worker", Worker: t.Address, WorkID: workID,
		Item: n, RunsIn: "chat", ResultsTo: "none", Status: "queued", Agent: b.Agent}
	err := r.locked(ctx, b, func(root string, _ bot.Bot) error {
		work, err := Load(root, workID)
		if err != nil {
			return err
		}
		if work.Bot != b.ID || work.Item != n || !work.OwnsWorker(t) || work.SendingAt.IsZero() || work.Status == "skipped" {
			return ErrWorker
		}
		i, err := botitem.Show(root, b.ID, n)
		if err != nil {
			return err
		}
		r.Conversation = i.Chat.Conversation
		if !slices.Contains(i.Links, work.WorkerLink()) {
			return ErrWorker
		}
		key := sha256.New()
		fmt.Fprintf(key, "%s\x00worker\x00%s\x00%x", b.ID, workID, sha256.Sum256([]byte(text)))
		var tmp string
		var names []string
		if len(files) != 0 {
			tmp, err = os.MkdirTemp(b.State, "report-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(tmp)
			names, err = copyAttachments(tmp, files, key)
			if err != nil {
				return err
			}
		}
		r.ID = fmt.Sprintf("r_%x", key.Sum(nil))
		if r.Conversation != "" {
			r.MessageID = r.ID
		}
		if slices.ContainsFunc(i.Events, func(e botitem.Event) bool { return e.By == "worker" && e.Run == r.ID }) {
			return nil
		}
		dir := filepath.Join(root, "state/runs", r.ID)
		if _, err := os.Stat(dir + ".json"); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if tmp != "" {
			ready := filepath.Join(dir, "report")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			// A previous submission may have stopped between the two renames.
			if _, err := os.Stat(ready); errors.Is(err, os.ErrNotExist) {
				if err := os.Rename(tmp, ready); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			for j, name := range names {
				names[j] = filepath.Join(ready, name)
			}
		}
		r.CreatedAt, r.Report = time.Now(), &Result{Text: text, Files: names}
		r.Prompt = fmt.Sprintf("Review the worker's changes, checks and PR. See herdr-bots item show %d for the full report. Return your verdict as the final answer, or NO_REPLY if already posted.", n) +
			Foreign(strings.Join(append([]string{text}, names...), "\n"))
		err = r.write(root)
		if err != nil && tmp != "" {
			return errors.Join(err, os.RemoveAll(dir))
		}
		return err
	})
	return r.ID, err
}

func (r Run) AcceptReport() Decision { return r.do(PostReport, SaveRecord) }

func (r Run) WorkerStop() bool { return r.Source == "job" && r.WorkID != "" }

func (r Run) WorkerNoticeReason(runs []Run) string {
	reason := ""
	for _, v := range runs {
		if v.Source == "worker" && v.WorkID == r.WorkID || v.ID == r.WorkID && (v.Status == "done" || v.Reason == "stopped") {
			return "canceled"
		}
		if v.ID == r.WorkID && v.Reason == "exited" {
			reason = "exited"
		}
	}
	return reason
}

func (r Run) workerStopPrompt(reason string) string {
	text := fmt.Sprintf("worker-stop\nWorker %s on item #%d ", r.Worker, r.Item)
	if reason == "exited" {
		return text + "exited without a report. The assignment failed. Check the work and tell the owner what remains."
	}
	if reason == "delivery_unknown" {
		return text + "may not have received the assignment. Check its terminal before giving it any further instructions."
	}
	return text + "finished a turn without a report. The assignment is still open. Check its terminal, ask for the report and update the owner in your final answer."
}

func (r Run) WorkerNotice(now time.Time) Run {
	if !r.WorkerSent && r.Reason == "" {
		r.Reason = "delivery_unknown"
	}
	q := Request{Conversation: r.Conversation, Bot: r.Bot, UUID: "worker-stop:" + r.ID, Now: now, Job: "worker-stop", Item: r.Item}
	job := q.Queue().Run
	job.WorkID, job.Worker, job.Prompt = r.ID, r.Worker, r.workerStopPrompt(r.Reason)
	return job
}

func (r Run) MarkWorkerWarned(ctx context.Context, b bot.Bot) error {
	return r.locked(ctx, b, func(root string, _ bot.Bot) error {
		// work stop may have canceled the assignment since the batch was read.
		work, err := Load(root, r.ID)
		if err != nil {
			return err
		}
		work.WorkerWarned = true
		return work.write(root)
	})
}

func (r Run) CancelWork(ctx context.Context, b bot.Bot) error {
	return r.locked(ctx, b, func(root string, _ bot.Bot) error {
		current, err := Load(root, r.ID)
		if err != nil || !current.EndedAt.IsZero() {
			return err
		}
		runs, err := List(root)
		if err != nil || slices.ContainsFunc(runs, func(v Run) bool { return v.Source == "worker" && v.WorkID == r.ID }) {
			return err
		}
		current.Status, current.Reason, current.EndedAt = "skipped", "stopped", time.Now()
		return current.write(root)
	})
}

func (r Run) OwnsWorker(t hcx.Terminal) bool {
	return r.RunsIn == "worker" && t.Address == r.Worker && r.MatchesLabels(t)
}

func (r Run) MatchesWorkerAgent(t hcx.Terminal) bool {
	return r.OwnsWorker(t) && r.MatchesAgent(t)
}

func (r Run) WorkerLink() botitem.Link {
	return botitem.Link{Kind: "worker", Ref: r.Worker, K: r.K}
}

func (r Run) Bind(i *botitem.Item) error {
	if i.Closed() || slices.Contains(i.Links, r.WorkerLink()) {
		return nil
	}
	for _, link := range []botitem.Link{r.WorkerLink(), {Kind: "task", Ref: r.Task}} {
		if link.Ref != "" && !slices.Contains(i.Links, link) {
			i.Links = append(i.Links, link)
			i.Record(botitem.Event{At: time.Now(), Kind: "link", By: "herdr", Text: link.Kind + " " + link.Ref})
		}
	}
	if i.Status == "planned" {
		i.Status = "working"
		i.Record(botitem.Event{At: time.Now(), Kind: i.Status, By: "herdr"})
	}
	return nil
}

type Worker struct {
	Terminal  string    `json:"terminal"`
	Item      int       `json:"item"`
	Name      string    `json:"name"`
	Status    *string   `json:"status"`
	CWD       string    `json:"cwd"`
	Task      string    `json:"task,omitempty"`
	StartedAt time.Time `json:"startedAt,omitzero"`
	PRs       []string  `json:"prs"`
}

func Workers(id string, runs []Run, terms map[string]hcx.Terminal, items []botitem.Item, all bool) []Worker {
	rows := []Worker{}
	for _, r := range runs {
		if r.Bot != id || r.RunsIn != "worker" {
			continue
		}
		t := terms[r.Worker]
		w := Worker{Terminal: r.Worker, Item: r.Item, Name: r.Name, CWD: r.CWD, Task: r.Task, StartedAt: r.StartedAt, PRs: []string{}}
		if t.State == "live" && r.OwnsWorker(t) {
			if t.Status != nil {
				w.Status = &t.Status.State
			}
		} else if all && r.Worker != "" {
			w.Status = new("finished")
		} else if all && !r.EndedAt.IsZero() {
			w.Status = &r.Status
		} else {
			continue
		}
		if j := slices.IndexFunc(items, func(i botitem.Item) bool { return i.N == r.Item }); j >= 0 {
			for _, l := range items[j].Links {
				if l.Kind == "pr" {
					w.PRs = append(w.PRs, l.Ref)
				}
			}
		}
		rows = append(rows, w)
	}
	return rows
}
