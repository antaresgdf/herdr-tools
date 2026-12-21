// Package sessions lists the conversations a person had with Claude Code and
// Codex in a terminal, and tells which of them is open in a Herdr terminal
// now. A hook in the agents' settings marks the terminal (hook.go).
package sessions

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/pathx"
	"herdr-tools/ws/internal/tokens"
)

// LabelKey is the terminal label of the hook: "<session>@<pid of the agent>".
const LabelKey = "herdr-tools.session"

// States of a session, as far as Herdr's terminals tell.
const (
	Open   = "open"   // Terminal shows it
	Maybe  = "maybe"  // a terminal runs this agent and does not say which session
	Closed = "closed" // no terminal of this machine has it
)

// Session is one conversation.
type Session struct {
	Agent     string    `json:"agent"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Folder    string    `json:"folder"`
	Missing   bool      `json:"missing,omitempty"` // the folder is gone
	UpdatedAt time.Time `json:"updated_at"`
	State     string    `json:"state"`
	Terminal  string    `json:"terminal,omitempty"`
}

// Homes are the agents' folders.
type Homes struct{ Claude, Codex string }

func DefaultHomes() (h Homes, err error) {
	h.Claude, h.Codex, err = tokens.Homes()
	return h, err
}

var codexServer = agent.CodexServer

func codexSessions(ctx context.Context, limit int) ([]Session, error) {
	var out []Session
	err := codexServer(ctx, "", func(call func(string, any, any) error) error {
		args := map[string]any{"sortKey": "updated_at", "sourceKinds": []string{"cli"}, "modelProviders": []string{}}
		for len(out) < limit {
			var page struct {
				Data []struct {
					ID, Preview, CWD, Name string
					UpdatedAt              int64
				}
				NextCursor string
			}
			args["limit"] = limit - len(out)
			if err := call("thread/list", args, &page); err != nil {
				return err
			}
			for _, t := range page.Data {
				out = append(out, Session{Agent: "codex", ID: t.ID, Title: title(cmp.Or(t.Name, t.Preview)), Folder: t.CWD, UpdatedAt: time.Unix(t.UpdatedAt, 0)})
			}
			if page.NextCursor == "" {
				break
			}
			args["cursor"] = page.NextCursor
		}
		return nil
	})
	return out, err
}

// List returns the newest sessions of both agents and whether there are more.
// problems holds what one agent could not tell; the other's sessions still come.
func List(ctx context.Context, h Homes, hc hcx.Client, limit int) (list []Session, more bool, problems []string, err error) {
	list, problems = []Session{}, []string{}
	terminals, err := hc.List(ctx)
	if err != nil {
		return nil, false, nil, err
	}
	if _, err := os.Stat(h.Codex); err == nil {
		codex, err := codexSessions(ctx, limit+1)
		if err != nil && !errors.Is(err, agent.ErrNotInstalled) {
			problems = append(problems, "Codex: "+err.Error())
		}
		list = append(list, codex...)
	}
	claude, err := claudeSessions(ctx, filepath.Join(h.Claude, "projects"), limit+1)
	if err != nil {
		problems = append(problems, "Claude Code: "+err.Error())
	}
	list = append(list, claude...)
	slices.SortStableFunc(list, func(a, b Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	if more = len(list) > limit; more {
		list = list[:limit]
	}
	place(list, terminals)
	for i := range list {
		info, err := os.Stat(list[i].Folder)
		list[i].Missing = err != nil || !info.IsDir()
	}
	return list, more, problems, nil
}

// place says where each session is open.
func place(list []Session, terminals []hcx.Terminal) {
	open, unknown := map[string]string{}, map[string][]string{}
	for _, t := range terminals {
		// Another machine's terminals belong to that machine's sessions.
		if t.State != "live" || strings.Contains(t.Address, "/") {
			continue
		}
		if id := labelled(t); id != "" {
			open[id] = t.Address
			continue
		}
		folder := t.CWD
		if t.Foreground != nil && t.Foreground.CWD != "" {
			folder = t.Foreground.CWD
		}
		for _, s := range agent.Registry {
			if t.Status != nil && t.Status.App == s.App || t.Foreground != nil && t.Foreground.Name == s.Program {
				unknown[s.Key] = append(unknown[s.Key], folder)
			}
		}
	}
	for i := range list {
		s := &list[i]
		switch {
		case open[s.ID] != "":
			s.State, s.Terminal = Open, open[s.ID]
		case slices.ContainsFunc(unknown[s.Agent], func(dir string) bool { return dir == "" || pathx.Same(dir, s.Folder) }):
			s.State = Maybe
		default:
			s.State = Closed
		}
	}
}

// labelled is the session of the agent that set the terminal's label, while
// that agent runs: a killed one leaves its label behind.
func labelled(t hcx.Terminal) string {
	id, pid, ok := strings.Cut(t.Labels[LabelKey], "@")
	n, err := strconv.Atoi(pid)
	if !ok || err != nil || n <= 0 || errors.Is(syscall.Kill(n, 0), syscall.ESRCH) || !sameSession(n, t.PID) {
		return ""
	}
	return id
}

// claudeSessions reads the newest transcripts until limit of them are conversations in a terminal.
func claudeSessions(ctx context.Context, dir string, limit int) ([]Session, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.jsonl")) // subagents are a level deeper
	if err != nil {
		return nil, err
	}
	type file struct {
		path string
		at   time.Time
	}
	var files []file
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil { // else gone since Glob
			files = append(files, file{p, info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b file) int { return b.at.Compare(a.at) })
	var out []Session
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if len(out) == limit {
			break
		}
		s, ok, err := claudeSession(f.path)
		if err != nil {
			return out, fmt.Errorf("read %s: %w", f.path, err)
		}
		if ok {
			s.UpdatedAt = f.at
			out = append(out, s)
		}
	}
	return out, nil
}

func claudeSession(path string) (Session, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	defer f.Close()
	s := Session{Agent: "claude", ID: strings.TrimSuffix(filepath.Base(path), ".jsonl")}
	// The first record of the conversation has the folder the session belongs to.
	r := bufio.NewReader(f)
	for s.Folder == "" {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return s, false, nil // nothing was said yet
		}
		if err != nil {
			return s, false, err
		}
		var v struct{ CWD, Entrypoint string }
		if !bytes.Contains(line, []byte(`"cwd"`)) || json.Unmarshal(line, &v) != nil {
			continue
		}
		// Bots, scripts and the Agent SDK have their own conversations.
		if strings.HasPrefix(v.Entrypoint, "sdk") {
			return s, false, nil
		}
		s.Folder = v.CWD
	}
	s.Title, err = claudeTitle(f)
	return s, s.Title != "", err
}

// claudeTitle is the name the person or Claude gave the session, else its last
// message. Claude repeats these records, so they are near the end.
func claudeTitle(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	for window := int64(256 << 10); ; window *= 8 {
		from := max(0, info.Size()-window)
		data := make([]byte, info.Size()-from)
		if _, err := f.ReadAt(data, from); err != nil {
			return "", err
		}
		var custom, named, last string
		for line := range bytes.Lines(data) {
			if !bytes.Contains(line, []byte(`-title"`)) && !bytes.Contains(line, []byte(`"last-prompt"`)) {
				continue
			}
			var v struct{ Type, CustomTitle, AITitle, LastPrompt string }
			if json.Unmarshal(line, &v) != nil {
				continue
			}
			switch v.Type {
			case "custom-title":
				custom = v.CustomTitle
			case "ai-title":
				named = v.AITitle
			case "last-prompt":
				last = v.LastPrompt
			}
		}
		if t := title(cmp.Or(custom, named, last)); t != "" || from == 0 {
			return t, nil
		}
	}
}

// title is one short line.
func title(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return string(r)
}
