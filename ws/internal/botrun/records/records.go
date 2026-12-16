// Package records shares the run and inbox files with bot removal.
package records

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/bothist"
)

// Writers share the state directory lock. Cleanup takes it exclusively.
func Guard(root string, mode int, fn func() error) error {
	f, err := os.Open(filepath.Join(root, "state"))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), mode); err != nil {
		return err
	}
	return fn()
}

func Clean(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		path := filepath.Join(dir, name)
		if e.IsDir() && strings.HasPrefix(name, "r_") {
			if _, err := os.Stat(path + ".json"); err == nil {
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else if !(e.IsDir() && strings.HasPrefix(name, "apply-")) &&
			!strings.HasPrefix(name, ".run-") && !strings.HasPrefix(name, ".item-") && !strings.HasPrefix(name, ".daemon-") && !strings.HasPrefix(name, "report-") {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return nil
}

func Write(root, path string, data []byte) error {
	return Guard(root, syscall.LOCK_SH, func() error { return Replace(path, data) })
}

func Replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".run-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

type Card struct {
	ID    string    `json:"id"`
	Bot   string    `json:"bot"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Title string    `json:"title"`
	Body  string    `json:"body"`
	Run   string    `json:"run"`
	Read  bool      `json:"read,omitempty"`
	Tidy  Tidy      `json:"tidy,omitzero"`
}

func Inbox(ctx context.Context, root string, warn func(error), closeTail bool, fn func([]Card) error) error {
	dir := filepath.Join(root, "state")
	lock, err := os.OpenFile(filepath.Join(dir, "inbox.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := bothist.Flock(ctx, lock); err != nil {
		return err
	}
	a, err := os.ReadFile(filepath.Join(dir, "inbox.acked"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	read := map[string]bool{}
	for id := range strings.FieldsSeq(string(a)) {
		read[id] = true
	}
	data, err := os.ReadFile(filepath.Join(dir, "inbox.jsonl"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var cards []Card
	n := 0
	for line := range bytes.Lines(data) {
		n++
		if line[len(line)-1] != '\n' {
			if !closeTail {
				break
			}
			if err := AppendLine(root, nil); err != nil {
				return err
			}
		}
		var c Card
		if err := json.Unmarshal(line, &c); err != nil {
			warn(fmt.Errorf("inbox.jsonl:%d: %w", n, err))
			continue
		}
		c.Read = read[c.ID]
		cards = append(cards, c)
	}
	return fn(cards)
}

func AppendLine(root string, data []byte) error {
	f, err := os.OpenFile(filepath.Join(root, "state/inbox.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Close())
}

func Marks(root string, cards []Card, botID string, ids ...string) error {
	var acked bytes.Buffer
	for _, c := range cards {
		if c.Read || (botID == "" || botID == c.Bot) && slices.Contains(ids, c.ID) {
			acked.WriteString(c.ID + "\n")
		}
	}
	return Write(root, filepath.Join(root, "state/inbox.acked"), acked.Bytes())
}

func RemoveInbox(ctx context.Context, root, botID string, warn func(error)) (int, error) {
	unread := 0
	err := Inbox(ctx, root, warn, true, func(cards []Card) error {
		cards = slices.DeleteFunc(cards, func(c Card) bool { return c.Bot == botID })
		var data bytes.Buffer
		enc := json.NewEncoder(&data)
		for _, c := range cards {
			if !c.Read {
				unread++
			}
			c.Read = false
			if err := enc.Encode(c); err != nil {
				return err
			}
		}
		if err := Write(root, filepath.Join(root, "state/inbox.jsonl"), data.Bytes()); err != nil {
			return err
		}
		return Marks(root, cards, "")
	})
	return unread, err
}

func RemoveRun(root, id string) error {
	path := filepath.Join(root, "state/runs", id)
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return os.Remove(path + ".json")
}

func RemoveBot(ctx context.Context, root, id string, warn func(error)) (int, error) {
	err := Scan(root, func(run string) error {
		var r struct{ Bot string }
		if err := Load(root, run, &r); err != nil || r.Bot != id {
			return err
		}
		return RemoveRun(root, run)
	})
	unread, inboxErr := RemoveInbox(ctx, root, id, warn)
	return unread, errors.Join(err, inboxErr)
}

func Load(root, id string, r any) error {
	if filepath.Base(id) != id {
		return os.ErrNotExist
	}
	data, err := os.ReadFile(filepath.Join(root, "state/runs", id+".json"))
	if err == nil {
		err = json.Unmarshal(data, r)
	}
	return err
}

func Scan(root string, visit func(string) error) error {
	files, err := os.ReadDir(filepath.Join(root, "state/runs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	var problems []error
	for _, f := range files {
		if id, ok := strings.CutSuffix(f.Name(), ".json"); ok {
			if err := visit(id); err != nil && !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, fmt.Errorf("%s: %w", f.Name(), err))
			}
		}
	}
	return errors.Join(problems...)
}
