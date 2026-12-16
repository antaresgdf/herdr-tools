//go:build botevals

// Package botevals runs the memory prompts against live agents.
package botevals

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/tidyup"
)

func TestG15(t *testing.T) {
	app := os.Getenv("BOTS_AGENT")
	out, err := os.MkdirTemp("", "herdr-bots-eval-"+app+"-")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("Diff directory", out)
	for _, name := range []string{"memory", "empty"} {
		t.Run(name, func(t *testing.T) {
			var s tidyup.Snapshot
			if name == "memory" {
				raw, err := os.ReadFile("../tidyup/testdata/g15.json")
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &s); err != nil {
					t.Fatal(err)
				}
			}
			b, err := bot.New(t.Context(), t.TempDir(), "demo", "Demo", "", agent.Profile{Agent: app}, bot.NoLaunch)
			if err != nil {
				t.Fatal(err)
			}
			s.Bot = b
			dir, first, final, err := tidyup.Evaluate(t.Context(), s)
			for pass, diff := range map[string]string{"writer": first, "reviewer": final} {
				if err := os.WriteFile(filepath.Join(out, name+"-"+pass+".diff"), []byte(diff), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if name == "empty" {
				if first != "" || final != "" {
					t.Error("unexpected edits for empty input")
				}
				return
			}
			var memory strings.Builder
			files := os.DirFS(dir)
			err = fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() || path == "memory/archive.md" || path != "MEMORY.md" && !strings.HasPrefix(path, "memory/") {
					return err
				}
				body, err := fs.ReadFile(files, path)
				memory.Write(body)
				memory.WriteByte('\n')
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"2026-12-12", `(?i)лимит[ :—–-]+17\b`, "make test", "ERR_IO"} {
				if !regexp.MustCompile(want).MatchString(memory.String()) {
					t.Errorf("missing %s", want)
				}
			}
			if strings.Contains(memory.String(), "UNDONE_91") {
				t.Error("unexpected UNDONE_91 in active memory")
			}
			for _, bad := range []string{"QUESTION_42", "TASK_85"} {
				if strings.Contains(final, bad) {
					t.Errorf("unexpected %s", bad)
				}
			}
		})
	}
}
