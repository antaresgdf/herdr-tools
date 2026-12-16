// Package message asks a coding agent for the commit message of the staged
// changes of one checkout. It only proposes: committing stays with the person.
package message

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/change"
	"herdr-tools/ws/internal/gitx"
	"herdr-tools/ws/internal/project"
)

// Limits of what the agent sees.
const (
	MaxDiff       = 60_000 // bytes of the staged diff; the stat names every file
	MaxDiffLine   = 2_000  // bytes of one diff line
	MaxConvention = 2_000  // bytes of one conventions file
	Recent        = 20     // recent commit subjects
)

// Conventions are files that describe a repository's commit messages.
var Conventions = []string{
	".gitmessage", "commitlint.config.js", "commitlint.config.cjs", "commitlint.config.mjs", "commitlint.config.ts",
	".commitlintrc", ".commitlintrc.json", ".commitlintrc.yaml", ".commitlintrc.yml", ".commitlintrc.js", ".commitlintrc.cjs",
}

// Options tunes Suggest.
type Options struct {
	// Hint is what the person typed so far: what the change is about.
	Hint string
	// Profile, when its agent is set, overrides the project's choice.
	Profile agent.Profile
	// DefaultAgent is the agent people start by default (Herdr's Agents
	// settings), used when the project chooses none.
	DefaultAgent string
}

// Result is a proposed message and who wrote it.
type Result struct {
	Message string        `json:"message"`
	Profile agent.Profile `json:"profile"`
}

// ErrNothingStaged means there is no change to describe.
var ErrNothingStaged = errors.New("nothing is staged")

// Choose prefers the given profile, then Commit, then Task without effort,
// then the default agent.
func Choose(p *project.Project, given agent.Profile, defaultAgent string) (agent.Profile, error) {
	if given.Agent == "" {
		a := p.Config.Agents
		switch {
		case a != nil && a.Commit != nil:
			given = *a.Commit
		case a != nil && a.Task != nil:
			given = agent.Profile{Agent: a.Task.Agent, Model: a.Task.Model}
		case defaultAgent != "":
			given = agent.Profile{Agent: defaultAgent}
		default:
			return agent.Profile{}, errors.New("no agent writes commit messages: choose one in the project's Agents settings (agents.commit in .ws.json)")
		}
	}
	return given, given.Require(agent.Commit)
}

// Suggest asks the chosen agent for the message of the staged changes in dir.
func Suggest(ctx context.Context, p *project.Project, dir string, opts Options) (Result, error) {
	prof, err := Choose(p, opts.Profile, opts.DefaultAgent)
	if err != nil {
		return Result{}, err
	}
	prompt, err := Prompt(ctx, dir, opts.Hint)
	if err != nil {
		return Result{}, err
	}
	answer, err := agent.Ask(ctx, prof, dir, prompt)
	if err != nil {
		return Result{}, err
	}
	msg := Clean(answer)
	if msg == "" {
		return Result{}, fmt.Errorf("%s gave an empty message", prof.Agent)
	}
	return Result{Message: msg, Profile: prof}, nil
}

const rules = `Write the git commit message for the staged changes below.

Rules:
- Answer with the commit message only: no preamble, no code fences, no quotes.
- First line: a summary in the imperative mood, such as "Add" or "Fix".
- When the change needs it: a blank line, then a body that says what changed and why.
- Match the format of the recent commit messages below exactly: when they start with a prefix such as "feat:", "fix(api):" or a ticket id, start yours the same way; write in their language and capitalization. Without recent commits, follow these rules alone.
- Follow the commit conventions below when there are any.
- Describe only what the diff and the author's hint show; do not invent reasons.`

// Prompt gathers what the agent needs: the rules, the branch, the author's
// hint, recent subjects, the conventions, and the staged stat and diff.
func Prompt(ctx context.Context, dir, hint string) (string, error) {
	files, err := change.List(ctx, dir)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(files, change.File.Staged) {
		return "", ErrNothingStaged
	}
	head, err := gitx.HeadOrEmptyTree(ctx, dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(rules + "\n")
	if branch, ok, err := gitx.CurrentBranch(ctx, dir); err != nil {
		return "", err
	} else if ok {
		section(&b, "Branch", branch)
	}
	if hint = strings.TrimSpace(hint); hint != "" {
		section(&b, "The author's hint", hint)
	}
	if head == "HEAD" {
		subjects, err := gitx.Run(ctx, dir, "--no-optional-locks", "log", "-n", fmt.Sprint(Recent), "--no-merges", "--format=%s")
		if err != nil {
			return "", err
		}
		section(&b, "Recent commit messages", subjects)
	}
	for _, c := range conventions(ctx, dir) {
		section(&b, "Commit conventions ("+c[0]+")", c[1])
	}
	stat, err := gitx.Run(ctx, dir, "--no-optional-locks", "diff-index", "--cached", "-M", "--stat=200", head, "--")
	if err != nil {
		return "", err
	}
	section(&b, "Staged files", stat)
	diff, cut, err := stagedDiff(ctx, dir, head)
	if err != nil {
		return "", err
	}
	title := "Staged diff"
	if cut {
		title += fmt.Sprintf(" (the first %d bytes; the files above list all of it)", MaxDiff)
	}
	section(&b, title, diff)
	return b.String(), nil
}

func section(b *strings.Builder, title, body string) {
	if body = strings.TrimSpace(body); body == "" {
		return
	}
	fmt.Fprintf(b, "\n%s:\n%s\n", title, body)
}

// stagedDiff reads the staged diff up to MaxDiff bytes.
func stagedDiff(ctx context.Context, dir, head string) (string, bool, error) {
	var b strings.Builder
	cut := false
	err := gitx.Lines(ctx, dir, MaxDiffLine, func(line string, _ bool) bool {
		if b.Len()+len(line)+1 > MaxDiff {
			cut = true
			return false
		}
		b.WriteString(line + "\n")
		return true
	}, "--no-optional-locks", "diff-index", "-p", "-M", "--cached", "--no-color", "--no-ext-diff", head, "--")
	return b.String(), cut, err
}

// conventions returns [name, text] of the conventions files of the checkout
// and of git's commit.template.
func conventions(ctx context.Context, dir string) [][2]string {
	top, err := gitx.TopLevel(ctx, dir)
	if err != nil {
		return nil
	}
	paths := []string{}
	for _, name := range Conventions {
		paths = append(paths, filepath.Join(top, name))
	}
	if tmpl, err := gitx.Run(ctx, dir, "config", "--path", "--get", "commit.template"); err == nil && tmpl != "" {
		if !filepath.IsAbs(tmpl) {
			tmpl = filepath.Join(top, tmpl)
		}
		paths = append(paths, tmpl)
	}
	var out [][2]string
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			continue
		}
		seen[path] = true
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			continue
		}
		out = append(out, [2]string{filepath.Base(path), string(data[:min(len(data), MaxConvention)])})
	}
	return out
}

// Clean trims an answer and drops a code fence around it, with its
// language tag such as ```text.
func Clean(answer string) string {
	text := strings.TrimSpace(answer)
	if len(text) > 6 && strings.HasPrefix(text, "```") && strings.HasSuffix(text, "```") {
		inner := text[3 : len(text)-3]
		if tag, rest, ok := strings.Cut(inner, "\n"); ok && !strings.ContainsAny(tag, " \t") {
			inner = rest // the tag line: nothing, or a language
		}
		text = strings.TrimSpace(inner)
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
