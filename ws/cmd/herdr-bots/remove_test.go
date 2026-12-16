package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/testutil"
)

func removal(c command) {
	for _, step := range []string{"hc", "trash", "runs", "inbox", "card", "item", "items", "pub", "journal", "restart"} {
		c.Run(step, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PATH", home+":"+os.Getenv("PATH"))
			testutil.WriteFile(t, filepath.Join(home, ".local/bin/codex"), "#!/bin/sh\nexit 1\n")
			must(t, os.Chmod(filepath.Join(home, ".local/bin/codex"), 0700))
			cmd := command{t, c.bin, install.BotsDir(home)}
			mark := "private-" + bot.UUID()
			create := func(slug, name string) string {
				return decode[bot.Info](t, cmd.ok("new", "-trust", "-json", "-agent", "codex", "-tidy=false", "-name", name, slug)).ID
			}
			id, other := create("demo", mark), create("other", "Neighbor")
			mine, theirs := fmt.Sprintf(`{"n":1,"id":"r_a","bot":%q,"body":%q}`, id, mark), fmt.Sprintf(`{"n":2,"id":"r_b","bot":%q,"body":"keep"}`, other)
			for i, row := range []string{mine, theirs} {
				cmd.state(fmt.Sprintf("items/%d.json", i+1), row)
				cmd.state(fmt.Sprintf("runs/r_%c.json", 'a'+i), row)
				cmd.state(fmt.Sprintf("runs/r_%c/report/doc", 'a'+i), row)
			}
			inbox := mine + "\n" + theirs + "\n" + strings.Replace(mine, "r_a", "r_hidden", 1) + "\n"
			if step == "card" || step == "restart" {
				inbox += strings.TrimSuffix(mine, "}")
			}
			cmd.state("inbox.jsonl", inbox)
			cmd.state("inbox.acked", "r_b\n")
			cmd.state("pub/status.json", fmt.Sprintf(`{"daemon":{"sources":{"telegram":{%q:{"message":%q}}}},"bots":[{"id":%q,"name":%q},{"id":%q,"name":"Neighbor"}],"inbox":{"unread":2,"items":[%s]},"more":true}`, id, mark, id, mark, other, mine))
			private := "bots/" + id
			for _, name := range []string{"runs/r_orphan/report/doc", ".run-1", "runs/.run-2", "items/.item-3", "runs/.item-4", "pub/.daemon-5", private + "/report-6/doc", private + "/journal/x"} {
				cmd.state(name, mark)
			}
			state := filepath.Join(cmd.root, "state")
			marker := filepath.Join(state, private+".removed")
			block := map[string]string{"trash": "../bots", "runs": "runs", "inbox": ".", "card": "inbox.jsonl", "item": "items/1.json", "items": "items", "pub": "pub", "journal": private + "/journal"}[step]
			hc := filepath.Join(home, "hc")
			if step == "hc" || step == "restart" {
				testutil.WriteFile(t, hc, "#!/bin/sh\nexit 1\n")
				must(t, os.Chmod(hc, 0700))
			} else {
				mode := os.FileMode(0500)
				if step == "item" || step == "card" {
					mode = 0
				}
				must(t, os.Chmod(filepath.Join(state, block), mode))
				t.Cleanup(func() {
					os.Chmod(filepath.Join(state, block), 0700)
					os.Chmod(filepath.Join(state, strings.Replace(block, private, private+".removed", 1)), 0700)
				})
			}
			args := []string{"rm", "-json", "-bot", id, "-yes"}
			msg := cmd.problem(1, args...)
			if !strings.Contains(msg, "incomplete") || (step == "card" || step == "item") && !strings.Contains(msg, block) {
				t.Fatal(msg)
			}
			_, err := os.Stat(marker)
			must(t, err)
			if block != "" {
				must(t, os.Chmod(filepath.Join(state, strings.Replace(block, private, private+".removed", 1)), 0o700))
			} else {
				must(t, os.Remove(hc))
			}
			if step == "restart" {
				must(t, os.MkdirAll(filepath.Join(home, ".local/bin"), 0700))
				must(t, os.Symlink(c.bin, filepath.Join(home, ".local/bin/herdr-bots")))
				serve := exec.CommandContext(t.Context(), c.bin, "serve")
				must(t, serve.Start())
				for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
					if _, err := os.Stat(marker); os.IsNotExist(err) {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				must(t, serve.Process.Signal(syscall.SIGTERM))
				must(t, serve.Wait())
				if !strings.Contains(cmd.read(filepath.Join(state, "log/daemon.log")), "inbox.jsonl:4:") {
					t.Fatal("missing daemon warning for the torn card")
				}
			} else {
				if step == "card" {
					out, err := exec.CommandContext(t.Context(), c.bin, args...).CombinedOutput()
					if err != nil || !strings.Contains(string(out), "warning: inbox.jsonl:4:") {
						t.Fatal(err, string(out))
					}
				} else {
					cmd.ok(args...)
				}
				status := cmd.read(filepath.Join(state, "pub/status.json"))
				if !strings.Contains(status, other) || strings.Contains(status, id) || !strings.Contains(status, `"unread":0`) {
					t.Fatal("stale or incomplete status", status)
				}
			}
			must(t, filepath.WalkDir(cmd.root, func(path string, d fs.DirEntry, err error) error {
				if err == nil && (strings.Contains(path, id) || d.Type().IsRegular() && strings.Contains(cmd.read(path), mark)) {
					t.Errorf("private data survived in %s", path)
				}
				return err
			}))
			for _, file := range []string{"runs/r_b.json", "runs/r_b/report/doc", "items/2.json", "inbox.jsonl"} {
				if !strings.Contains(cmd.read(filepath.Join(state, file)), other) {
					t.Fatal("lost neighbor", file)
				}
			}
			if cmd.read(filepath.Join(state, "inbox.acked")) != "r_b\n" || create("demo", "New") == id {
				t.Fatal("read mark lost or UUID reused")
			}
		})
	}
}
