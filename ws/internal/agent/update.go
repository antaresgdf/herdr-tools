package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Fact is what herdr-tools update reads of one agent on a machine: run
// there (update -agents), with the login shell the agents start in.
type Fact struct {
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	Installed bool     `json:"installed"`
	Version   string   `json:"version,omitempty"`
	Missing   []string `json:"missing,omitempty"` // flags ws and herdr-bots use that its help lacks
	Error     string   `json:"error,omitempty"`   // its help could not be read
	Running   bool     `json:"running"`
	Updatable bool     `json:"updatable"` // it has an update command of its own
}

// Facts checks every agent of the Registry on this machine.
func Facts(ctx context.Context) ([]Fact, error) {
	var out []Fact
	for _, s := range Registry {
		pr := s.Probe(ctx)
		f := Fact{Key: s.Key, Name: s.Name, Installed: pr.Installed, Missing: pr.Missing, Updatable: len(s.updateArgs) > 0}
		if !pr.Installed {
			out = append(out, f)
			continue
		}
		if pr.Err != nil {
			f.Error = pr.Err.Error()
		}
		f.Version = s.version(ctx)
		running, err := s.Running(ctx)
		if err != nil {
			return nil, err
		}
		f.Running = running
		out = append(out, f)
	}
	return out, nil
}

// Update runs the agent's own update command, with its output to out. An
// agent that runs now is left alone: its next start takes the new version.
func (s Spec) Update(ctx context.Context, out io.Writer) error {
	if len(s.updateArgs) == 0 {
		return fmt.Errorf("%s has no update command: update it yourself", s.Name)
	}
	running, err := s.Running(ctx)
	if err != nil {
		return err
	}
	if running {
		return fmt.Errorf("%s runs on this machine now: update it once it stops", s.Name)
	}
	cmd := ProbeCommand(ctx, s.probeArgs(s.updateArgs))
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", s.Program, strings.Join(s.updateArgs, " "), err)
	}
	return nil
}

// version is the first line of the agent's --version; empty when it prints none.
func (s Spec) version(ctx context.Context) string {
	var stdout bytes.Buffer
	cmd := ProbeCommand(ctx, s.probeArgs([]string{"--version"}))
	cmd.Stdout = &stdout
	if cmd.Run() != nil || strings.TrimSpace(stdout.String()) == "" {
		return ""
	}
	return lastLine(stdout.String()) // an interactive shell may greet first
}

// Running reports whether a process of this machine runs the agent's program:
// its executable, or a script of it an interpreter runs (Codex from npm).
func (s Spec) Running(ctx context.Context) (bool, error) {
	var stdout bytes.Buffer
	cmd := ProbeCommand(ctx, []string{"sh", "-c", `command -v "$0"`, s.Program})
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return false, nil // not installed: nothing of it runs
	}
	found := lastLine(stdout.String()) // after the shell's greeting, if any
	if !filepath.IsAbs(found) {
		return false, fmt.Errorf("%s is %q in the login shell, not a program: cannot tell whether it runs", s.Program, found)
	}
	paths := []string{found}
	if target, err := filepath.EvalSymlinks(found); err == nil && target != found {
		paths = append(paths, target)
	}
	return processRuns(ctx, paths)
}

// processRuns reports whether another process runs one of paths: as its
// executable or as an argument (a script an interpreter runs).
func processRuns(ctx context.Context, paths []string) (bool, error) {
	if runtime.GOOS == "linux" {
		return procRuns(paths)
	}
	self := strconv.Itoa(os.Getpid())
	for _, column := range []string{"comm=", "args="} {
		raw, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "pid=", "-o", column).Output()
		if err != nil {
			return false, fmt.Errorf("ps: %w", err)
		}
		for line := range strings.Lines(string(raw)) {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[0] == self {
				continue
			}
			if slices.ContainsFunc(fields[1:], func(f string) bool { return slices.Contains(paths, f) }) {
				return true, nil
			}
		}
	}
	return false, nil
}

// procRuns reads /proc: each process's executable and arguments.
func procRuns(paths []string) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	self := strconv.Itoa(os.Getpid())
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil || e.Name() == self {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil && slices.Contains(paths, exe) {
			return true, nil
		}
		raw, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil {
			continue // ended meanwhile, or another user's
		}
		if slices.ContainsFunc(strings.Split(string(raw), "\x00"), func(a string) bool { return slices.Contains(paths, a) }) {
			return true, nil
		}
	}
	return false, nil
}
