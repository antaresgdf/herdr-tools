package botjournal

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"unicode/utf8"

	"herdr-tools/ws/internal/bot"
)

type PageRequest struct {
	Conversation, Before, After, Through string
	View                                 string
	Limit                                int
}

type Page struct {
	Events           []Entry `json:"events"`
	First            string  `json:"first"`
	Next             string  `json:"next"`
	Through          string  `json:"through"`
	HasOlder         bool    `json:"hasOlder"`
	HasMore          bool    `json:"hasMore"`
	HistoryTruncated bool    `json:"historyTruncated"`
}

type Entry struct {
	Pos              string `json:"pos"`
	Next             string `json:"next"`
	Event            *Event `json:"event,omitempty"`
	Fragment         string `json:"fragment,omitempty"`
	Part             int    `json:"part,omitempty"`
	Offset           int    `json:"offset,omitempty"`
	Last             bool   `json:"last,omitempty"`
	FilesUnavailable bool   `json:"filesUnavailable,omitempty"`
}

type cursor struct {
	Bot, Conversation string
	Position
	Part int
}

func (c cursor) encode() string {
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data)
}

func (p Position) Cursor(botID, conversation string) string {
	return (cursor{botID, conversation, p, 0}).encode()
}

func (c cursor) compare(d cursor) int {
	return cmp.Or(cmp.Compare(c.File, d.File), cmp.Compare(c.Offset, d.Offset), cmp.Compare(c.Part, d.Part))
}

var errCursor = bot.ArgumentError("invalid conversation cursor")

type feedEntry struct {
	event Event
	pos   Position
}

func inDetails(e Event) bool {
	switch e.Event {
	case "text", "tool_started", "tool_finished", "compacted":
		return true
	case "warning":
		return e.Run != ""
	}
	return false
}

// Replace a finished turn's work with one cursor. Keep interrupted replies in the feed.
func foldTurn(entries []feedEntry, final Event, emit func(Event, Position)) {
	reply, hasReply := final.ItemID, final.ItemID != ""
	if !hasReply {
		for _, row := range entries {
			if row.event.Event == "text" && row.event.Phase != "commentary" {
				reply, hasReply = row.event.ItemID, true
			}
		}
	}
	marked := false
	for _, row := range entries {
		e := row.event
		switch {
		case !inDetails(e):
			emit(e, row.pos)
		case hasReply && e.Event == "text" && e.ItemID == reply && (final.Partial || final.Silent || final.Text != nil && *final.Text != ""):
			if final.Partial {
				emit(e, row.pos)
			}
		case !marked:
			emit(Event{Event: "details", Run: e.Run, Attempt: e.Attempt, At: e.At, Next: e.Next}, row.pos)
			marked = true
		}
	}
}

// ReadPage returns chronological entries. Before and After are exclusive and
// inclusive byte boundaries respectively. Through freezes the upper boundary.
func ReadPage(b bot.Bot, q PageRequest) (Page, error) {
	page := Page{Events: []Entry{}}
	forward := q.After != "" || q.View != ""
	if q.Conversation == "" || forward && q.Before != "" {
		return page, errCursor
	}
	if q.Limit <= 0 {
		q.Limit = 100
		if q.View != "" {
			q.Limit = math.MaxInt
		}
	}
	var before, after, through cursor
	for i, s := range []string{q.Before, q.After, q.Through} {
		if s == "" {
			continue
		}
		data, err := base64.RawURLEncoding.DecodeString(s)
		c := []*cursor{&before, &after, &through}[i]
		if err != nil || json.Unmarshal(data, c) != nil || c.Bot != b.ID || c.Conversation != q.Conversation || c.Part < 0 || c.Offset < 0 || c.File != "" && filepath.Base(c.File) != c.File {
			return page, errCursor
		}
	}
	const chunk = 64 << 10
	const budget = 4 << 20 // Reserve space for the envelope and CLI output (8 MiB).
	size := 0
	var sizes []int
	created := false
	emit := func(e Event, pos Position) {
		c := cursor{b.ID, q.Conversation, pos, 0}
		e.SessionPath = ""
		if q.After != "" && c.compare(after) < 0 && c.Position != after.Position {
			page.HasOlder = true
			return
		}
		if q.Before != "" && c.compare(before) >= 0 {
			page.HasMore = true
			return
		}
		if forward && page.HasMore {
			return
		}
		data, _ := json.Marshal(e)
		unavailable := false
		if dir := map[string]string{"final": "files", "message": "input", "message_added": "input"}[e.Event]; dir != "" {
			for _, name := range e.Files {
				if _, err := os.Stat(filepath.Join(b.State, "../../runs", cmp.Or(e.Added, e.Run), dir, name)); err != nil {
					unavailable = true
					break
				}
			}
		}
		for off := 0; off < len(data); {
			n := min(off+chunk, len(data))
			for n < len(data) && !utf8.RuneStart(data[n]) {
				n--
			}
			next := c
			next.Part++
			if n == len(data) {
				next.Position, next.Part = e.Next, 0
			}
			switch {
			case q.Before != "" && c.compare(before) >= 0:
				page.HasMore = true
				return
			case q.After != "" && c.compare(after) < 0:
				page.HasOlder = true
			default:
				entry := Entry{Pos: c.encode(), Next: next.encode(), FilesUnavailable: unavailable}
				if len(data) <= chunk {
					entry.Event = &e
				} else {
					entry.Fragment, entry.Part, entry.Offset, entry.Last = string(data[off:n]), c.Part+1, off, n == len(data)
				}
				raw, _ := json.Marshal(entry)
				cost := len(raw) + 1
				for len(page.Events) >= q.Limit || size+cost > budget {
					if forward {
						page.HasMore = true
						return
					}
					size -= sizes[0]
					sizes = sizes[1:]
					page.Events[0] = Entry{}
					page.Events = page.Events[1:]
					page.HasOlder = true
				}
				size += cost
				sizes = append(sizes, cost)
				page.Events = append(page.Events, entry)
			}
			c, off = next, n
		}
	}
	var start, stop Position
	if q.View != "" {
		stop = through.Position
	}
	// A feed cursor may be inside a folded turn. Only raw ranges can start there.
	if q.View == "journal" {
		start = after.Position
	}
	var pending []feedEntry
	flush := func() {
		for _, row := range pending {
			emit(row.event, row.pos)
		}
		pending = nil
	}
	end, err := scan(b.State, start, stop, func(error) { page.HistoryTruncated = true }, func(e Event, pos Position) {
		if e.Bot != b.ID || e.Conversation != q.Conversation || forward && page.HasMore {
			return
		}
		if q.Through != "" && (cursor{Position: pos}).compare(through) >= 0 {
			return
		}
		created = created || e.Event == "conversation_created"
		// Cleanup warnings can arrive after final. They belong to the previous attempt.
		if len(pending) > 0 && e.Run != "" && (e.Run != pending[0].event.Run || e.Attempt != pending[0].event.Attempt) {
			flush()
		}
		if q.View == "feed" && (len(pending) > 0 || inDetails(e)) {
			if e.Event != "final" {
				pending = append(pending, feedEntry{e, pos})
				return
			}
			foldTurn(pending, e, emit)
			pending = nil
		}
		emit(e, pos)
	})
	if err != nil {
		return Page{}, err
	}
	// An unfinished turn is open and needs all of its work.
	flush()
	if q.Through == "" {
		page.Through = end.Cursor(b.ID, q.Conversation)
	} else {
		page.Through = q.Through
	}
	if start == (Position{}) && !created || q.Through != "" && through.compare(cursor{Position: end}) > 0 {
		page.HistoryTruncated = true
	}
	if len(page.Events) > 0 {
		page.First, page.Next = page.Events[0].Pos, page.Events[len(page.Events)-1].Next
	} else {
		page.First, page.Next = page.Through, page.Through
	}
	return page, nil
}
