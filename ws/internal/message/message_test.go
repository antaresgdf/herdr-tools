package message

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/project"
	"herdr-tools/ws/internal/testutil"
)

var ctx = context.Background()

func load(t *testing.T, root string) *project.Project {
	t.Helper()
	p, err := project.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestChoose(t *testing.T) {
	f := testutil.NewProject(t, `{}`, "api")
	p := load(t, f.Root)
	if _, err := Choose(p, agent.Profile{}, ""); err == nil {
		t.Fatal("no agent anywhere must be an error")
	}
	if got, _ := Choose(p, agent.Profile{}, "codex"); got != (agent.Profile{Agent: "codex"}) {
		t.Fatalf("default agent: %+v", got)
	}
	testutil.WriteFile(t, filepath.Join(f.Root, ".ws.json"), `{"repos":{"api":{}},"agents":{"task":{"agent":"claude","model":"opus","effort":"max"}}}`)
	p = load(t, f.Root)
	if got, _ := Choose(p, agent.Profile{}, "codex"); got != (agent.Profile{Agent: "claude", Model: "opus"}) {
		t.Fatalf("task agent and model only: %+v", got)
	}
	testutil.WriteFile(t, filepath.Join(f.Root, ".ws.json"), `{"repos":{"api":{}},"agents":{"task":{"agent":"claude"},"commit":{"agent":"codex","model":"m","effort":"max"}}}`)
	p = load(t, f.Root)
	if got, _ := Choose(p, agent.Profile{}, ""); got != (agent.Profile{Agent: "codex", Model: "m", Effort: "max"}) {
		t.Fatalf("commit agent: %+v", got)
	}
	if got, _ := Choose(p, agent.Profile{Agent: "claude", Effort: "high"}, ""); got != (agent.Profile{Agent: "claude", Effort: "high"}) {
		t.Fatalf("given: %+v", got)
	}
}

func TestPrompt(t *testing.T) {
	f := testutil.NewProject(t, `{}`, "api")
	dir := filepath.Join(f.Root, "api")
	if _, err := Prompt(ctx, dir, ""); !errors.Is(err, ErrNothingStaged) {
		t.Fatalf("nothing staged: %v", err)
	}
	testutil.WriteFile(t, filepath.Join(dir, ".gitmessage"), "type: subject\n")
	testutil.WriteFile(t, filepath.Join(dir, "big.txt"), strings.Repeat("line of text\n", MaxDiff/10))
	testutil.WriteFile(t, filepath.Join(dir, "unstaged.txt"), "not staged\n")
	testutil.Git(t, dir, "add", "big.txt", ".gitmessage")
	got, err := Prompt(ctx, dir, "  speed up the build ")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Branch:\nmaster", "hint:\nspeed up the build", "Recent commit messages:\ninitial",
		"Commit conventions (.gitmessage):\ntype: subject", "big.txt", "the first 60000 bytes"} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt lacks %q:\n%.600s", want, got)
		}
	}
	if strings.Contains(got, "unstaged.txt") || len(got) > MaxDiff+5000 {
		t.Fatalf("prompt has unstaged files or is too long: %d bytes", len(got))
	}
}

func TestPromptBeforeTheFirstCommit(t *testing.T) {
	f := testutil.NewProject(t, `{}`)
	dir := f.InitRepo(t, "local")
	testutil.WriteFile(t, filepath.Join(dir, "a.txt"), "a\n")
	testutil.Git(t, dir, "add", "a.txt")
	got, err := Prompt(ctx, dir, "")
	if err != nil || !strings.Contains(got, "+a") || strings.Contains(got, "Recent commit messages") {
		t.Fatalf("%v\n%s", err, got)
	}
}

func TestSuggest(t *testing.T) {
	f := testutil.NewProject(t, `{}`, "api")
	dir := filepath.Join(f.Root, "api")
	bin := t.TempDir()
	script := "#!/bin/sh\ncat > /dev/null\nprintf '%s\\n' '{\"result\":\"```text\\nAdd a\\n\\nBody   \\n```\"}'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	testutil.WriteFile(t, filepath.Join(dir, "a.txt"), "a\n")
	testutil.Git(t, dir, "add", "a.txt")
	res, err := Suggest(ctx, load(t, f.Root), dir, Options{DefaultAgent: "claude"})
	if err != nil || res.Message != "Add a\n\nBody" || res.Profile.Agent != "claude" {
		t.Fatalf("%+v %v", res, err)
	}
	if got := testutil.Git(t, dir, "status", "--porcelain"); got != "A  a.txt" {
		t.Fatalf("suggest must not commit: %q", got)
	}
}

func TestClean(t *testing.T) {
	cases := map[string]string{
		"  Fix it  \n":               "Fix it",
		"```\nRefactor\n\nbody\n```": "Refactor\n\nbody",
		"```text\nAdd x\n```":        "Add x",
		"Add x   \n\nbody line  \n":  "Add x\n\nbody line",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Fatalf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}
