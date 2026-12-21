package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botitem"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/keychain"
	"herdr-tools/ws/internal/source/telegram"
	"herdr-tools/ws/internal/version"
)

type botView struct {
	bot.Info
	Telegram struct {
		bot.Telegram
		Storage string           `json:"storage"`
		Request telegram.Request `json:"request,omitzero"`
	} `json:"telegram,omitzero"`
	source telegram.Source
	Memory struct {
		Chars int `json:"chars"`
	} `json:"memory"`
	Tidy struct {
		NextAt      time.Time `json:"nextAt,omitzero"`
		Status      string    `json:"status,omitempty"`
		Unavailable string    `json:"unavailable,omitempty"`
	} `json:"tidy"`
	Ready            bool              `json:"ready"`
	Needs            int               `json:"needsYou"`
	Items            []itemView        `json:"items"`
	MainConversation string            `json:"mainConversation,omitempty"`
	ChatState        string            `json:"chatState,omitempty"`
	Chats            []botjournal.Chat `json:"chats"`
	Warnings         []string          `json:"warnings,omitempty"`
	QuestionChats    []string          `json:"questionChats,omitempty"`
	Questions        int               `json:"questions"`
	Action           string            `json:"action,omitempty"`
	Waiting          []waitView        `json:"waiting"`
	Next             *slot             `json:"next,omitempty"`
	Error            string            `json:"error,omitempty"`
	Workers          []botrun.Worker   `json:"workers"`
}

type itemView struct {
	N       int             `json:"n"`
	Title   string          `json:"title"`
	Status  string          `json:"status"`
	Ask     botitem.Ask     `json:"ask,omitzero"`
	Waiting botitem.Waiting `json:"waiting,omitzero"`
	updated time.Time
}

type slot struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

type waitView struct {
	ID       string    `json:"id"`
	Number   int       `json:"number"`
	Name     string    `json:"automationName"`
	Status   string    `json:"status"`
	Agent    string    `json:"agentName,omitempty"`
	ResumeAt time.Time `json:"resumeAt,omitzero"`
	expires  time.Time
}

func status(t hcx.Terminal) string {
	if t.Status != nil {
		return t.Status.State
	}
	return ""
}

func (p *batch) view() botView {
	b := botView{Info: p.Info, Ready: p.s.Ready[p.Agent.Agent], MainConversation: p.s.MainConversation, Chats: p.s.Chats(p.Bot)}
	if p.Telegram.Binding != "" && p.Telegram.Binding == p.s.Telegram.Binding {
		b.Telegram.Telegram, b.Telegram.Storage = p.Telegram, keychain.Storage()
		b.Telegram.Request, b.source = p.s.Telegram.Request, p.s.Telegram.Source
	}
	b.Memory.Chars, b.Tidy.NextAt, b.Tidy.Status = p.chars, p.s.Tidy.NextAt, p.s.Tidy.Status
	b.Tidy.Unavailable = p.TidyReason()
	b.Items = []itemView{}
	b.Waiting = []waitView{}
	for _, r := range p.runs {
		if r.Status == "deferred_limit" || r.Status == "waiting_limit" {
			b.Waiting = append(b.Waiting, waitView{ID: r.ID, Number: r.Number, Name: r.AutomationName, Status: r.Status,
				ResumeAt: r.ResumeAt, expires: r.Interruption.ResetAt.Add(24*time.Hour + 1)})
		}
	}
	b.Workers = botrun.Workers(p.ID, p.runs, p.terms, p.items, false)
	for _, w := range b.Workers {
		if w.Status != nil && *w.Status == "blocked" {
			b.Needs++
		}
	}
	for _, i := range p.items {
		if i.Closed() {
			continue
		}
		if i.Status == "needs_you" {
			b.Needs++
		}
		b.Items = append(b.Items, itemView{i.N, i.Title, i.Status, i.Ask, i.Waiting, i.UpdatedAt})
	}
	if p.err != nil {
		b.Error = p.err.Error()
	}
	for _, a := range p.rules {
		at := a.Next(p.now)
		if !b.Paused && !at.IsZero() && (b.Next == nil || at.Before(b.Next.At)) {
			b.Next = &slot{a.Name, at}
		}
	}
	return b
}

func clip(text string, n int) string {
	r := []rune(text)
	return string(r[:min(len(r), n)])
}

func removeStatus(root, id string, unread int) error {
	path := filepath.Join(root, "state/pub/status.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var view struct {
		Daemon map[string]any   `json:"daemon"`
		Bots   []map[string]any `json:"bots"`
		Inbox  struct {
			Unread int              `json:"unread"`
			Items  []map[string]any `json:"items"`
		} `json:"inbox"`
		More bool `json:"more"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&view); err != nil {
		return err
	}
	sources, _ := view.Daemon["sources"].(map[string]any)
	channels, _ := sources["telegram"].(map[string]any)
	delete(channels, id)
	view.Bots = slices.DeleteFunc(view.Bots, func(b map[string]any) bool { return b["id"] == id })
	view.Inbox.Unread = unread
	view.Inbox.Items = slices.DeleteFunc(view.Inbox.Items, func(c map[string]any) bool { return c["bot"] == id })
	data, err = json.Marshal(view)
	if err != nil {
		return err
	}
	return records.Replace(path, data)
}

func (d *server) publish() error {
	if d.homes == nil {
		return nil
	}
	source := map[string]string{"status": "ok"}
	if d.sourceErr != nil {
		source = map[string]string{"status": "error", "message": d.sourceErr.Error()}
	}
	channels := map[string]telegram.Source{}
	info := map[string]any{"pid": os.Getpid(), "version": version.Version, "api": version.API, "tickAt": d.tick, "sources": map[string]any{"herdr": source, "telegram": channels}}
	if d.inboxErr != nil {
		info["inboxError"] = d.inboxErr.Error()
	}
	failures := map[string]string{}
	unread := 0
	for _, c := range d.cards {
		if !c.Read && d.homes[c.Bot] != nil {
			unread++
			if (c.Kind == "error" || c.Kind == "delivery_failed") && failures[c.Bot] == "" {
				failures[c.Bot] = c.Body
			}
		}
	}
	bots := []botView{}
	for _, id := range slices.Sorted(maps.Keys(d.homes)) {
		b := d.homes[id].summary()
		if b.Telegram.Binding != "" {
			channels[id] = b.source
		}
		if b.Error == "" {
			b.Error = failures[id]
		}
		bots = append(bots, b)
	}
	header, err := json.Marshal(map[string]any{"daemon": info, "bots": bots})
	if err != nil || bytes.Equal(d.last, header) && slices.Equal(d.published, d.cards) {
		return err
	}
	recent := botrun.RecentInbox(d.cards)
	items := make([]map[string]any, 0, len(recent))
	for _, c := range recent {
		if d.homes[c.Bot] == nil {
			continue
		}
		items = append(items, map[string]any{"id": c.ID, "bot": c.Bot, "at": c.At, "kind": c.Kind, "title": c.Title, "preview": clip(c.Body, 300), "read": c.Read, "run": c.Run})
	}
	for pass := 0; ; pass++ {
		inbox := map[string]any{"unread": unread, "items": items}
		data, err := json.Marshal(map[string]any{"daemon": info, "bots": bots, "inbox": inbox, "more": pass != 0})
		if err != nil {
			return err
		}
		if len(data) < 1<<20 {
			return records.Guard(d.Root, syscall.LOCK_SH, func() error {
				for id := range d.homes {
					if _, err := os.Stat(filepath.Join(d.Root, "state/bots", id)); errors.Is(err, os.ErrNotExist) {
						return nil
					} else if err != nil {
						return err
					}
				}
				if err := records.Replace(filepath.Join(d.Root, "state/pub/status.json"), data); err != nil {
					return err
				}
				d.last, d.published = header, d.cards
				return nil
			})
		}
		switch pass {
		case 0:
			items = slices.DeleteFunc(items, func(i map[string]any) bool { return i["read"].(bool) })
		case 1:
			if source["message"] != "" {
				source["message"] = clip(source["message"], 300)
			}
			for _, i := range items {
				for _, key := range []string{"title", "preview"} {
					i[key] = clip(i[key].(string), 60)
				}
			}
			for i := range bots {
				bots[i].Name = clip(bots[i].Name, 60)
				bots[i].Warnings = nil
				bots[i].Error = clip(bots[i].Error, 300)
				b := &bots[i]
				if b.Next != nil {
					b.Next = &slot{clip(b.Next.Name, 60), b.Next.At}
				}
				b.Waiting = slices.Clone(b.Waiting)
				for j := range b.Waiting {
					b.Waiting[j].Name = clip(b.Waiting[j].Name, 60)
				}
				bots[i].Items = slices.Clone(bots[i].Items)
				for j := range bots[i].Items {
					v := &bots[i].Items[j]
					v.Title, v.Ask.Question, v.Waiting.Note = clip(v.Title, 60), clip(v.Ask.Question, 300), clip(v.Waiting.Note, 60)
				}
			}
		default:
			if dropItems(bots, false) {
				continue
			} else if len(items) > 0 {
				items = items[:len(items)/2]
			} else if !dropItems(bots, true) {
				bots = bots[:len(bots)/2]
			}
		}
	}
}

func dropItems(bots []botView, questions bool) bool {
	dropped := false
	for j := range bots {
		if waits := bots[j].Waiting; !questions && len(waits) > 0 {
			bots[j].Waiting = slices.DeleteFunc(waits, func(w waitView) bool { return w.Status != "not_ready" })
			dropped = dropped || len(bots[j].Waiting) < len(waits)
		}
		if workers := bots[j].Workers; !questions && len(workers) > 0 {
			bots[j].Workers = workers[(len(workers)+1)/2:]
			dropped = true
		}
		// The chats command still lists the ones left out here.
		if chats := bots[j].Chats; !questions && len(chats) > 20 {
			bots[j].Chats = chats[:20]
			dropped = true
		}
		items := bots[j].Items
		n := 0
		for n < len(items) && items[n].Status == "needs_you" {
			n++
		}
		if questions {
			n = 0
		}
		if len(items) > n {
			tail := items[n:]
			slices.SortStableFunc(tail, func(a, b itemView) int { return b.updated.Compare(a.updated) })
			bots[j].Items = items[:n+len(tail)/2]
			dropped = true
		}
	}
	return dropped
}
