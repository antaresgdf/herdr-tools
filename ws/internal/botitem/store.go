// Package botitem stores a bot's commitments and their history.
package botitem

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun/records"
)

type Item struct {
	N           int       `json:"n"`
	Bot         string    `json:"bot"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	DoneMeans   string    `json:"doneMeans"`
	CreatedAt   time.Time `json:"createdAt"`
	Chat        Chat      `json:"chat"`
	Status      string    `json:"status"`
	UpdatedAt   time.Time `json:"updatedAt"`
	ClosedAt    time.Time `json:"closedAt,omitzero"`
	CloseNote   string    `json:"closeNote,omitempty"`
	Ask         Ask       `json:"ask,omitzero"`
	Waiting     Waiting   `json:"waiting,omitzero"`
	Links       []Link    `json:"links,omitempty"`
	Events      []Event   `json:"events,omitempty"`
}

type Chat struct {
	Conversation string `json:"conversation,omitempty"`
}

type Ask struct {
	Question    string    `json:"question"`
	Options     []string  `json:"options"`
	Recommended string    `json:"recommended,omitempty"`
	AskedAt     time.Time `json:"askedAt"`
}

type Waiting struct {
	Note string `json:"note"`
	Wake string `json:"wake"`
}

type Link struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	K    int    `json:"k,omitempty"`
}

type Event struct {
	At    time.Time `json:"at"`
	By    string    `json:"by"`
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	Files []string  `json:"files,omitempty"`
	Run   string    `json:"run,omitempty"`
}

func (i Item) Closed() bool { return i.Status == "done" || i.Status == "canceled" }

func locked(ctx context.Context, root string, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(root, "state/items.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := bothist.Flock(ctx, f); err != nil {
		return err
	}
	return fn()
}

func numbers(root string) ([]int, error) {
	files, err := os.ReadDir(filepath.Join(root, "state/items"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var ns []int
	for _, f := range files {
		if name, ok := strings.CutSuffix(f.Name(), ".json"); ok {
			if n, err := strconv.Atoi(name); err == nil {
				ns = append(ns, n)
			}
		}
	}
	return ns, nil
}

func path(root string, n int) string {
	return filepath.Join(root, "state/items", strconv.Itoa(n)+".json")
}

func read(root string, n int) (Item, error) {
	var i Item
	data, err := os.ReadFile(path(root, n))
	if err == nil {
		if err = json.Unmarshal(data, &i); err != nil {
			return Item{}, fmt.Errorf("%s: %w", path(root, n), err)
		}
	}
	return i, err
}

func Show(root, id string, n int) (Item, error) {
	i, err := read(root, n)
	if err == nil && i.Bot != id {
		return Item{}, fmt.Errorf("item #%d: %w", n, os.ErrNotExist)
	}
	return i, err
}

// An empty id selects all bots for the daemon's shared snapshot.
func List(root, id string, all bool) ([]Item, error) {
	ns, err := numbers(root)
	if err != nil {
		return nil, err
	}
	items := []Item{}
	var problems []error
	for _, n := range ns {
		i, err := read(root, n)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("item #%d: %w", n, err))
			continue
		}
		if (id == "" || i.Bot == id) && (all || !i.Closed()) {
			items = append(items, i)
		}
	}
	priority := map[string]int{"needs_you": 0, "waiting": 1, "working": 2, "planned": 3, "done": 4, "canceled": 4}
	slices.SortFunc(items, func(a, b Item) int {
		return cmp.Or(cmp.Compare(priority[a.Status], priority[b.Status]), b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.N, b.N))
	})
	return items, errors.Join(problems...)
}

func write(root, path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return records.Write(root, path, append(data, '\n'))
}

var ErrUnchanged = errors.New("item unchanged")

// Update holds write.lock before items.lock. Zero allocates a new number.
func Update(ctx context.Context, b bot.Bot, n int, change func(*Item) error) (Item, error) {
	root := filepath.Dir(filepath.Dir(b.Home))
	lock, err := b.Lock(ctx)
	if err != nil {
		return Item{}, err
	}
	defer lock.Close()
	current, err := bot.Load(root, b.Slug)
	if err != nil {
		return Item{}, err
	}
	if current.ID != b.ID {
		return Item{}, os.ErrNotExist
	}
	if b.Guard != nil {
		if err := b.Guard.Check(current); err != nil {
			return Item{}, err
		}
	}
	var i Item
	err = locked(ctx, root, func() error {
		if n == 0 {
			ns, err := numbers(root)
			if err != nil {
				return err
			}
			i = Item{N: 1, Bot: b.ID, Status: "planned"}
			for _, prev := range ns {
				i.N = max(i.N, prev+1)
			}
		} else {
			var err error
			if i, err = Show(root, b.ID, n); err != nil {
				return err
			}
		}
		if err := change(&i); err != nil {
			return err
		}
		return write(root, path(root, i.N), i)
	})
	if err == ErrUnchanged {
		err = nil
	}
	return i, err
}

// Remove deletes one UUID's items after the home has been retired.
func Remove(ctx context.Context, root, id string) error {
	return locked(ctx, root, func() error {
		items, err := List(root, id, true)
		for _, i := range items {
			err = errors.Join(err, os.Remove(path(root, i.N)))
		}
		return err
	})
}
