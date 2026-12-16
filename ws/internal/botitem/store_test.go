package botitem

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
)

func home(t *testing.T, root, slug string) bot.Bot {
	t.Helper()
	b, err := bot.New(t.Context(), root, slug, slug, "", agent.Profile{Agent: "codex"}, bot.NoLaunch)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func add(i *Item) error {
	return i.Apply(Change{Event: Event{Kind: "add", By: "bot"}, Title: "Review", DoneMeans: "Approved", Chat: Chat{Conversation: "main"}})
}

func TestLimitWaitEpisodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, root := t.Context(), t.TempDir()
	b := home(t, root, "demo")
	working := func(n int) {
		_, err := Update(ctx, b, n, func(i *Item) error {
			return i.Apply(Change{Event: Event{Kind: "set", By: "bot"}, Status: "working"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	working(0)
	wait := func(since, until time.Time, wake string, events int) {
		t.Helper()
		if err := LimitWait(ctx, b, 1, "r_one", since, func() (time.Time, error) { return until, nil }); err != nil {
			t.Fatal(err)
		}
		i, err := Show(root, b.ID, 1)
		if err != nil || i.Waiting.Wake != wake || len(i.Events) != events {
			t.Fatal(i, err)
		}
	}
	var zero time.Time
	reset := time.Now().Add(time.Hour)
	wait(zero, reset, "r_one", 2)
	wait(zero, zero, "", 3)
	cut := time.Now()
	wait(cut, reset, "r_one", 4)
	wait(cut, reset, "r_one", 4)
	wait(cut, reset.Add(time.Hour), "r_one", 5)
	working(1)
	wait(cut, reset, "", 6)
	wait(time.Now(), reset, "r_one", 7)
}

func TestNumbersAndRemoval(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, root := t.Context(), t.TempDir()
	a, b := home(t, root, "one"), home(t, root, "two")
	for j, owner := range []bot.Bot{a, b, a} {
		if i, err := Update(ctx, owner, 0, add); err != nil || i.N != j+1 {
			t.Fatal(i, err)
		}
	}
	for p, mode := range map[string]os.FileMode{
		filepath.Join(root, "state/items"): 0o700, filepath.Join(root, "state/items.lock"): 0o600, path(root, 1): 0o600,
	} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != mode {
			t.Error(info, err)
		}
	}
	if err := os.Remove(path(root, 1)); err != nil {
		t.Fatal(err)
	}
	if i, err := Update(ctx, b, 0, add); err != nil || i.N != 4 {
		t.Fatal(i, err)
	}
	for _, p := range []string{b.State, b.Home} {
		if err := os.Rename(p, p+".removed"); err != nil {
			t.Fatal(err)
		}
	}
	if err := Remove(ctx, root, b.ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := List(root, b.ID, true); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if rows, err := List(root, a.ID, false); err != nil || len(rows) != 1 || rows[0].N != 3 {
		t.Fatal(rows, err)
	}
	next := home(t, root, "two")
	if i, err := Update(ctx, next, 0, add); err != nil || i.N != 4 || i.Bot == b.ID {
		t.Fatal(i, err)
	}
	for _, stale := range []bot.Bot{a, b} {
		_, err := Update(ctx, stale, 4, func(*Item) error { t.Fatal("foreign item changed"); return nil })
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(b.State); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("state recreated", err)
	}
	if err := os.Mkdir(b.State, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(ctx, b, 0, add); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale UUID created an item", err)
	}
}

func TestConcurrentItems(t *testing.T) {
	if root := os.Getenv("BOTITEM_TEST_ROOT"); root != "" {
		b, err := bot.Load(root, "demo")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, err := Update(ctx, b, 0, add); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("expected to wait for items.lock", err)
		}
		fmt.Println("locked")
		if _, err := Update(t.Context(), b, 0, add); err != nil {
			t.Fatal(err)
		}
		_, err = Update(t.Context(), b, 1, func(i *Item) error {
			return i.Apply(Change{Event: Event{Kind: "comment", By: "bot", Text: os.Getenv("BOTITEM_COMMENT")}})
		})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	b := home(t, root, "demo")
	if _, err := Update(t.Context(), b, 0, add); err != nil {
		t.Fatal(err)
	}
	var children []*exec.Cmd
	err := locked(t.Context(), root, func() error {
		for _, text := range []string{"first", "second"} {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConcurrentItems$")
			cmd.Env = append(os.Environ(), "BOTITEM_TEST_ROOT="+root, "BOTITEM_COMMENT="+text)
			cmd.Stderr = os.Stderr
			out, err := cmd.StdoutPipe()
			if err != nil {
				return err
			}
			if err := cmd.Start(); err != nil {
				return err
			}
			children = append(children, cmd)
			if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
				t.Fatalf("child %s: %q %v", text, line, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range children {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	ns, err := numbers(root)
	slices.Sort(ns)
	if err != nil || !slices.Equal(ns, []int{1, 2, 3}) {
		t.Fatal(ns, err)
	}
	i, err := Show(root, b.ID, 1)
	if err != nil || len(i.Events) != 3 || i.Events[1].Text == i.Events[2].Text {
		t.Fatal(i, err)
	}
}
