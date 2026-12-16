// Package tidyup reviews a bot's memory in a private working copy.
package tidyup

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
)

const budget = 40000

type Row struct {
	botjournal.Event
	Position botjournal.Position
}

type Undo struct {
	bothist.Entry
	Changes []bothist.Change
}

type Cursor = records.Cursor
type Through = records.Through

type section struct{ author, text string }

type record struct {
	Cursor
	mark              *Cursor
	kind, id, request string
	body              []section
}

var foreign = regexp.MustCompile(`(?s)<<<.*?>>>`)

func clean(text string) string {
	return strings.TrimSpace(foreign.ReplaceAllString(text, ""))
}

func (s Snapshot) HasMaterial() bool {
	input, _ := s.material()
	return input != ""
}

func (s Snapshot) material() (string, Through) {
	cut := s.Through
	var records []record
	add := func(mark *Cursor, at time.Time, key, kind, id, request string, body ...section) {
		order := cmp.Or(at.Compare(mark.At), strings.Compare(key, mark.Key))
		if order < 0 || order == 0 && mark.Offset == 0 {
			return
		}
		pos := Cursor{At: at, Key: key}
		if order == 0 {
			pos = *mark
		}
		records = append(records, record{pos, mark, kind, id, request, body})
	}
	type turn [3]string
	prompts, answers := map[turn]string{}, map[turn]Row{}
	requests := map[string]turn{}
	// A Stop alone cannot confirm completion after run cleanup.
	done := map[string]bool{}
	for _, r := range s.Runs {
		done[r.ID] = r.Status == "done"
	}
	for _, row := range s.Journal {
		e := row.Event
		k := turn{e.Terminal, e.Session, e.Turn}
		if e.Event == "prompt" && e.Origin == "owner" && (e.Run == "" || done[e.Run]) {
			text := *e.Text
			line, rest, _ := strings.Cut(text, "\n")
			if _, header := botrun.ParseHeader(line); header {
				text = rest
			}
			prompts[k] = strings.TrimSpace(prompts[k] + "\n" + clean(text))
			if e.Run != "" {
				requests[e.Run] = k
			}
		}
		if prev, ok := requests[e.Run]; ok && e.Event == "prompt" && e.Origin == "job" && prev[1] == e.Session && prev != k {
			prompts[k], requests[e.Run] = prompts[prev], k
			delete(prompts, prev)
		}
		if e.Event == "answer" {
			answers[k] = row
		}
		if e.Event == "limit" {
			delete(answers, k)
		}
	}
	for k, e := range answers {
		q, a := prompts[k], clean(*e.Text)
		if q != "" && a != "" {
			pos := fmt.Sprintf("%s:%020d", e.Position.File, e.Position.Offset)
			add(&cut.Pair, e.At, pos, "pair", strings.Join(k[:], "/"), q, section{"owner", q}, section{"bot", a})
		}
	}
	for _, r := range s.Runs {
		if r.Status != "error" && r.Status != "timeout" {
			continue
		}
		start := cmp.Or(r.StartedAt, r.CreatedAt)
		q := clean(r.Prompt)
		body := fmt.Sprintf("%s, duration %s, reason %s\nTask: %s", r.Status, r.EndedAt.Sub(start), clean(r.Reason), q)
		add(&cut.Run, r.EndedAt, r.ID, "run", r.ID, q, section{"run", body})
	}
	for _, u := range s.Undos {
		var body strings.Builder
		fmt.Fprintf(&body, "Reversed %s\n", u.Undo)
		for _, change := range u.Changes {
			fmt.Fprintf(&body, "%s\n%s\n", change.Path, strings.Join(change.Lines, "\n"))
		}
		add(&cut.Undo, time.Unix(u.Time, 0), u.ID, "undo", u.ID, u.Undo, section{"owner undo", clean(body.String())})
	}
	slices.SortFunc(records, func(a, b record) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.kind, b.kind), strings.Compare(a.Key, b.Key))
	})
	var input strings.Builder
	left := budget
	for _, r := range records {
		text, next := r.fragment()
		n := utf8.RuneCountInString(text)
		if n > left {
			break
		}
		input.WriteString(text)
		*r.mark = next
		left -= n
		if next.Offset != 0 {
			break
		}
	}
	return input.String(), cut
}

func (r record) fragment() (string, Cursor) {
	out := fmt.Sprintf("[%s %s %s]\n", r.At.Format(time.RFC3339Nano), r.kind, r.id)
	size := utf8.RuneCountInString(out)
	for _, s := range r.body {
		size += len(s.author) + 3 + utf8.RuneCountInString(s.text)
	}
	if size > budget {
		out += fmt.Sprintf("Part %d, request: %.120s\n", r.Part+1, r.request)
	}
	left, skip := budget-utf8.RuneCountInString(out), r.Offset
	for _, s := range r.body {
		text := []rune(s.text)
		if skip >= len(text) {
			skip -= len(text)
			continue
		}
		text, skip = text[skip:], 0
		room := max(0, left-len(s.author)-3)
		n := min(room, len(text))
		if n > 0 {
			out += s.author + ": " + string(text[:n]) + "\n"
			r.Offset += n
			left = room - n
		}
		if n < len(text) {
			r.Part++
			return out, r.Cursor
		}
	}
	r.Offset, r.Part = 0, 0
	return out, r.Cursor
}
