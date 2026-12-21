package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/hcx"
)

// Command is what the agents run when a session starts. The install links
// herdr-tools there on every machine, so a new release needs no new hook.
const Command = `"$HOME/.local/bin/herdr-tools" session-hook`

const event = "SessionStart"

func sameSession(a, b int) bool {
	sa, err := unix.Getsid(a)
	if err != nil {
		return false
	}
	sb, err := unix.Getsid(b)
	return err == nil && sa == sb
}

// Label is the hook: it writes the started session to the terminal's label.
// parent is the process that ran the hook. An agent that another one started
// without a terminal, and Codex's shared daemon, carry the terminal's name in
// their environment too, but they are not in its process session.
func Label(ctx context.Context, hc hcx.Client, in io.Reader, terminal string, parent int) error {
	if terminal == "" {
		return nil
	}
	var started struct {
		ID string `json:"session_id"`
	}
	if err := json.NewDecoder(in).Decode(&started); err != nil {
		return err
	}
	if started.ID == "" || strings.ContainsAny(started.ID, "@= \n") {
		return errors.New("the hook got no session ID")
	}
	for range 20 {
		t, err := hc.Get(ctx, terminal)
		if err != nil {
			return err
		}
		// Right after a start Herdr may not know the program in front yet.
		if t.Foreground != nil {
			if !sameSession(parent, t.Foreground.PID) {
				return nil
			}
			return hc.Label(ctx, terminal, fmt.Sprintf("%s=%s@%d", LabelKey, started.ID, t.Foreground.PID))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errors.New("Herdr does not say which program the terminal runs")
}

// file is where the agent reads hooks; both agents use one format.
func (h Homes) file(key string) (string, error) {
	switch key {
	case "claude":
		return filepath.Join(h.Claude, "settings.json"), nil
	case "codex":
		return filepath.Join(h.Codex, "hooks.json"), nil
	}
	return "", fmt.Errorf("no session hook for %q", key)
}

// Hook is the hook in one agent's settings.
type Hook struct {
	Agent string `json:"agent"`
	Name  string `json:"name"`
	File  string `json:"file"`
	On    bool   `json:"on"`
}

// Hooks tells where the hook is. Agents that were never used here are left out.
func (h Homes) Hooks() ([]Hook, error) {
	out := []Hook{}
	for _, key := range []string{"claude", "codex"} {
		path, err := h.file(key)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(filepath.Dir(path)); err != nil {
			continue
		}
		data, err := read(path)
		if err != nil {
			return nil, err
		}
		_, on, err := edit(data, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		s, _ := agent.Lookup(key)
		out = append(out, Hook{Agent: key, Name: s.Name, File: path, On: on})
	}
	return out, nil
}

// SetHook adds the hook to the agent's settings or takes it away. Everything
// else in the file stays, in its order.
func (h Homes) SetHook(ctx context.Context, key string, on bool) error {
	path, err := h.file(key)
	if err != nil {
		return err
	}
	// The file can be a link into the person's dotfiles.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	data, err := read(path)
	if err != nil {
		return err
	}
	next, was, err := edit(data, on)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if was != on {
		if err := write(path, next); err != nil {
			return err
		}
	}
	if key == "codex" && on {
		// Codex runs only hooks the person trusts: turning this one on is that word.
		if err := trustCodex(ctx); err != nil {
			if !was {
				err = errors.Join(err, h.SetHook(ctx, key, false))
			}
			return fmt.Errorf("Codex did not trust the hook in %s: %w", path, err)
		}
	}
	return nil
}

// trustCodex lets Codex write the trust itself, for our hook alone. Tests replace it.
var trustCodex = func(ctx context.Context) error {
	return agent.CodexServer(ctx, "", func(call func(string, any, any) error) error {
		ours := func() (key, hash, status string, err error) {
			var list struct {
				Data []struct {
					Hooks []struct{ Key, Command, CurrentHash, TrustStatus, Source string }
				}
			}
			if err := call("hooks/list", map[string]any{}, &list); err != nil {
				return "", "", "", err
			}
			for _, d := range list.Data {
				for _, k := range d.Hooks {
					if k.Command == Command && k.Source == "user" {
						return k.Key, k.CurrentHash, k.TrustStatus, nil
					}
				}
			}
			return "", "", "", errors.New("Codex does not list the hook")
		}
		key, hash, status, err := ours()
		if err != nil || status == "trusted" {
			return err
		}
		quoted, err := json.Marshal(key)
		if err != nil {
			return err
		}
		edits := []map[string]any{{"keyPath": "hooks.state." + string(quoted) + ".trusted_hash", "value": hash, "mergeStrategy": "upsert"}}
		if err := call("config/batchWrite", map[string]any{"edits": edits, "reloadUserConfig": true}, &struct{}{}); err != nil {
			return err
		}
		if _, _, status, err = ours(); err == nil && status != "trusted" {
			err = fmt.Errorf("its status is %q", status)
		}
		return err
	})
}

func read(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(bytes.TrimSpace(data)) == 0 {
		return []byte("{}"), nil
	}
	return data, err
}

func write(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".herdr-tools-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// object is a JSON object that keeps the order of its keys.
type object []member

type member struct {
	key   string
	value json.RawMessage
}

func (o *object) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errors.New("not a JSON object")
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		m := member{key: t.(string)}
		if err := d.Decode(&m.value); err != nil {
			return err
		}
		*o = append(*o, m)
	}
	_, err := d.Token()
	return err
}

func (o object) MarshalJSON() ([]byte, error) {
	b := bytes.NewBufferString("{")
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := encode(m.key)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o object) get(key string, v any) error {
	for _, m := range o {
		if m.key == key {
			return json.Unmarshal(m.value, v)
		}
	}
	return nil
}

// set replaces a value, or removes the key when v is nil.
func (o *object) set(key string, v any) error {
	for i, m := range *o {
		if m.key != key {
			continue
		}
		if v == nil {
			*o = append((*o)[:i], (*o)[i+1:]...)
			return nil
		}
		raw, err := encode(v)
		(*o)[i].value = raw
		return err
	}
	if v == nil {
		return nil
	}
	raw, err := encode(v)
	*o = append(*o, member{key, raw})
	return err
}

// encode leaves <, > and & as the person wrote them.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

// edit returns the settings with or without our hook, and whether it was there.
func edit(data []byte, on bool) (out []byte, was bool, err error) {
	var settings, hooks object
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false, err
	}
	if err := settings.get("hooks", &hooks); err != nil {
		return nil, false, fmt.Errorf("hooks: %w", err)
	}
	var groups []json.RawMessage
	if err := hooks.get(event, &groups); err != nil {
		return nil, false, fmt.Errorf("hooks.%s: %w", event, err)
	}
	for i, raw := range groups {
		var g struct{ Hooks []struct{ Command string } }
		if err := json.Unmarshal(raw, &g); err != nil {
			return nil, false, fmt.Errorf("hooks.%s: %w", event, err)
		}
		if len(g.Hooks) != 1 || g.Hooks[0].Command != Command {
			continue
		}
		was = true
		if on {
			break
		}
		// Codex names the person's trusted hooks by their place, so the later ones keep theirs.
		groups[i] = json.RawMessage(`{"hooks":[]}`)
		if i == len(groups)-1 {
			groups = groups[:i]
		}
		break
	}
	if was == on {
		return data, was, nil
	}
	if on {
		raw, err := encode(map[string]any{"hooks": []any{map[string]any{"type": "command", "command": Command, "timeout": 10}}})
		if err != nil {
			return nil, was, err
		}
		groups = append(groups, raw)
	}
	set := func(o *object, key string, v any, empty bool) {
		if empty {
			v = nil
		}
		err = errors.Join(err, o.set(key, v))
	}
	set(&hooks, event, groups, len(groups) == 0)
	set(&settings, "hooks", hooks, len(hooks) == 0)
	if err != nil {
		return nil, was, err
	}
	raw, err := encode(settings)
	if err != nil {
		return nil, was, err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return nil, was, err
	}
	b.WriteByte('\n')
	return b.Bytes(), was, nil
}
