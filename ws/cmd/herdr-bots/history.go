package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"herdr-tools/ws/internal/bothist"
)

type historyEntry struct {
	bothist.Entry
	Time     string `json:"time"`
	UndoneAt string `json:"undoneAt,omitempty"`
}

func timestamp(seconds int64) string {
	return time.Unix(seconds, 0).Format("2006-01-02T15:04:05-07:00")
}

func (c *cli) history(args []string) error {
	if len(args) > 0 && args[0] == "diff" {
		c.cmd = "history diff"
		return c.diff(args[1:])
	}
	fs := c.flags()
	var limit int
	fs.Func("limit", "show the newest `N` records", func(s string) error {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return errors.New("expected a positive integer")
		}
		limit = n
		return nil
	})
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	log, err := bothist.List(c.ctx, b.Paths, limit)
	if err != nil {
		return err
	}
	rows := make([]historyEntry, len(log))
	for i, entry := range log {
		rows[i] = historyEntry{Entry: entry, Time: timestamp(entry.Time)}
		if entry.UndoneAt != 0 {
			rows[i].UndoneAt = timestamp(entry.UndoneAt)
		}
	}
	if c.asJSON {
		return json.NewEncoder(c.stdout).Encode(rows)
	}
	for _, r := range rows {
		note := ""
		if r.UndoneAt != "" {
			note = " (undone " + r.UndoneAt + ")"
		}
		if _, err := fmt.Fprintf(c.stdout, "%s\t%s\t%s%s\t%s\n", r.ID, r.Time, r.Author, note, strings.Join(r.Paths, ", ")); err != nil {
			return err
		}
	}
	return nil
}

func (c *cli) diff(args []string) error {
	fs := c.flags()
	b, err := c.load(fs, args, 1)
	if err != nil {
		return err
	}
	id := fs.Arg(0)
	log, err := bothist.List(c.ctx, b.Paths, 0)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(log, func(e bothist.Entry) bool { return e.ID == id }) {
		return fmt.Errorf("record %q: %w", id, os.ErrNotExist)
	}
	changes, err := bothist.Diff(c.ctx, b.Paths, id)
	if err != nil {
		return err
	}
	if c.asJSON {
		return json.NewEncoder(c.stdout).Encode(changes)
	}
	for _, change := range changes {
		fmt.Fprintln(c.stdout, change.Status, change.Path)
		for _, line := range change.Lines {
			fmt.Fprintln(c.stdout, line)
		}
	}
	return nil
}

func (c *cli) undo(args []string) error {
	fs := c.flags()
	b, err := c.load(fs, args, 1)
	if err != nil {
		return err
	}
	id, err := bothist.Undo(c.ctx, b.Paths, fs.Arg(0))
	if err != nil {
		return err
	}
	if c.asJSON {
		return json.NewEncoder(c.stdout).Encode(map[string]string{"id": id})
	}
	_, err = fmt.Fprintln(c.stdout, id)
	return err
}
