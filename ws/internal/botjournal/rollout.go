package botjournal

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Rollout tracks one Codex turn. An empty status means no task_complete yet.
type Rollout struct {
	Path, Turn  string
	Status      string // done, limit or error
	At, ResetAt time.Time
	offset      int64
	limits      codexLimits
	model       codexLimits
}

type codexLimits struct {
	ID                 *string `json:"limit_id"`
	Name               string  `json:"limit_name"`
	Spend              bool    `json:"spend_control_reached"`
	Reason             string  `json:"rate_limit_reached_type"`
	Primary, Secondary json.RawMessage
}

// A missing window inherits the previous value. Explicit null clears it.
func (l *codexLimits) fill(old codexLimits) {
	if l.Primary == nil {
		l.Primary = old.Primary
	}
	if l.Secondary == nil {
		l.Secondary = old.Secondary
	}
}

func (l codexLimits) reset(at time.Time) time.Time {
	var fullest float64
	var reset int64
	for _, raw := range []json.RawMessage{l.Primary, l.Secondary} {
		var w struct {
			Used  float64 `json:"used_percent"`
			Reset int64   `json:"resets_at"`
		}
		if json.Unmarshal(raw, &w) != nil || w.Used < 90 || w.Reset > 0 && w.Reset <= at.Unix() {
			continue
		}
		// All exhausted windows count, otherwise only the fullest.
		used := min(100, w.Used)
		if used > fullest {
			fullest, reset = used, w.Reset
		} else if used == fullest {
			if reset <= 0 || w.Reset <= 0 {
				return time.Time{}
			}
			reset = max(reset, w.Reset)
		}
	}
	if reset <= 0 {
		return time.Time{}
	}
	return time.Unix(reset, 0)
}

type rolloutRow struct {
	Timestamp time.Time
	Type      string
	Payload   struct {
		Type   string
		Turn   string       `json:"turn_id"`
		Limits *codexLimits `json:"rate_limits"`
		Error  *struct {
			Code    any `json:"codex_error_info"`
			Message string
		}
	}
}

var codexLimit = regexp.MustCompile(`^You’ve hit your usage limit(?:\.| for (.+)\. Switch to another model now)`)

// Read scans backwards from EOF, stopping at the previous complete line on later calls.
func (r Rollout) Read() (Rollout, error) {
	f, err := os.Open(r.Path)
	if err != nil {
		return r, err
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return r, err
	}
	var tail []byte
	var latest, model *codexLimits
	var name string
	start, found := r.offset, false
scan:
	for end > start {
		n := min(end-start, max(64<<10, int64(len(tail))))
		end -= n
		block := make([]byte, n+int64(len(tail)))
		if _, err := f.ReadAt(block[:n], end); err != nil {
			return r, err
		}
		copy(block[n:], tail)
		if r.offset == start {
			i := bytes.LastIndexByte(block, '\n')
			if i < 0 {
				continue
			}
			r.offset, block = end+int64(i)+1, block[:i]
		}
		lines := bytes.Split(block, []byte{'\n'})
		if end > start {
			tail, lines = lines[0], lines[1:]
		}
		for _, line := range slices.Backward(lines) {
			var row rolloutRow
			if json.Unmarshal(line, &row) != nil || row.Type != "event_msg" {
				continue
			}
			p := row.Payload
			switch {
			case p.Type == "task_complete" && p.Turn == r.Turn:
				r.At, r.Status = row.Timestamp, "done"
				if p.Error == nil {
					return r, nil
				}
				m := codexLimit.FindStringSubmatch(p.Error.Message)
				if p.Error.Code != "usage_limit_exceeded" || m == nil {
					r.Status = "error"
					return r, nil
				}
				r.Status, name, latest, model, found = "limit", m[1], nil, nil, true
			case p.Type == "task_started" && p.Turn == r.Turn:
				found = true
			case p.Type == "token_count" && p.Limits != nil && (p.Limits.ID == nil || *p.Limits.ID == "codex"):
				if latest == nil {
					latest = p.Limits
				} else {
					latest.fill(*p.Limits)
				}
			case p.Type == "token_count" && p.Limits != nil && model == nil:
				// A model rejection emits its own snapshot immediately before task_complete.
				model = p.Limits
				if name != "" {
					break scan
				}
			}
			if name == "" && found && latest != nil && latest.Primary != nil && latest.Secondary != nil {
				break scan
			}
		}
	}
	if latest != nil {
		latest.fill(r.limits)
		r.limits = *latest
	}
	if model != nil {
		r.model = *model
	}
	if r.Status == "limit" {
		l := r.limits
		if name != "" {
			l = r.model
		}
		reset := l.reset(r.At)
		if l.Spend || strings.HasPrefix(l.Reason, "workspace_") || name != "" && (name != strings.TrimSpace(l.Name) || reset.IsZero()) {
			r.Status = "error"
		} else {
			r.ResetAt = reset
		}
	}
	return r, nil
}
