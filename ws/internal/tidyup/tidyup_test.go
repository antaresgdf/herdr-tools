package tidyup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/limits"
	"herdr-tools/ws/internal/testutil"
)

const fake = `#!/bin/sh
set -eu
app=$(basename "$0")
pass=writer
prev=""
for a in "$@"; do
  [ "$prev" != -o ] || out=$a
  [ "$prev" != --output-schema ] || { pass=reviewer; cp "$a" "$LOG/schema"; }
  [ "$prev" != --json-schema ] || { pass=reviewer; printf %s "$a" > "$LOG/schema"; }
  prev=$a
done
test "$HERDR_BOT_BG" = tidy
test "$app" != claude || test "$CLAUDE_CODE_DISABLE_AUTO_MEMORY" = 1
test -f .agents/skills/herdr-memory/SKILL.md
test -f .claude/skills/herdr-skills/SKILL.md
echo "$app $*" > "$LOG/$pass.args"
pwd > "$LOG/$pass.dir"
cat > "$LOG/$pass.prompt"
cp input.txt "$LOG/$pass.input"
. "$LOG/$pass.sh"
if [ "$app" = claude ]; then
  echo "{\"type\":\"result\",\"result\":\"done\",\"structured_output\":$REVIEW}"
elif [ "$pass" = writer ]; then
  printf done > "$out"
else
  printf %s "$REVIEW" > "$out"
fi
`

type fixture struct {
	*testing.T
	Snapshot
	log string
}

func setup(t *testing.T, initial, writer, reviewer string) fixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root, dir := filepath.Join(t.TempDir(), "root dir"), t.TempDir()
	b, err := bot.New(t.Context(), root, "demo", "Demo", "Reports", agent.Profile{Agent: "codex", Model: "gpt-5", Effort: "low"}, bot.TrustHome)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PrepareChat(); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(b.Home, "MEMORY.md"), initial)
	testutil.WriteFile(t, filepath.Join(b.Home, "skills/mine/SKILL.md"), "mine")
	t.Setenv("LOG", dir)
	t.Setenv("LIVE", b.Home)
	t.Setenv("REVIEW", `{"verdict":"fixed","summary":"corrected","soul":"Keep reports"}`)
	for _, app := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(dir, app), []byte(fake), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	shell := filepath.Join(dir, "shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nshift 2\nexec \"$LOG/$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	testutil.WriteFile(t, filepath.Join(dir, "writer.sh"), writer)
	testutil.WriteFile(t, filepath.Join(dir, "reviewer.sh"), reviewer)
	return fixture{t, Snapshot{Bot: b, Run: "r_night", Number: 17, Runs: []botrun.Run{failed("r_err", "error", 2)}}, dir}
}

func (f fixture) read(name string) string {
	f.Helper()
	data, err := os.ReadFile(filepath.Join(f.log, name))
	if err != nil {
		f.Fatal(err)
	}
	return string(data)
}

func (f fixture) files() map[string]string {
	f.Helper()
	got := map[string]string{}
	err := fs.WalkDir(os.DirFS(f.Bot.Home), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return err
		}
		text, err := os.ReadFile(filepath.Join(f.Bot.Home, path))
		got[path] = string(text)
		return err
	})
	if err != nil {
		f.Fatal(err)
	}
	return got
}

func (f fixture) history() []bothist.Entry {
	f.Helper()
	log, err := bothist.List(f.Context(), f.Bot.Paths, 0)
	if err != nil {
		f.Fatal(err)
	}
	return log
}

func (f fixture) apply(ctx context.Context, draft Draft) Result {
	f.Helper()
	r, err := draft.Apply(ctx)
	if err != nil {
		f.Fatal(err)
	}
	return r
}

func TestPasses(t *testing.T) {
	f := setup(t, "keep\nold\n", `
test ! -e ../copy-stale
test "$(tail -1 MEMORY.md)" = old
test "$(cat skills/mine/SKILL.md)" = mine
printf 'keep\nwriter\n' > MEMORY.md
echo new > memory/topic
echo proposal > SOUL.md
echo other > skills/mine/SKILL.md
printf 'fresh\nkeep\nold\n' > "$LIVE/MEMORY.md"
`, `
test "$(tail -1 MEMORY.md)" = writer
printf 'keep\nfixed\n' > MEMORY.md
echo corrected > memory/topic
echo owner > "$LIVE/memory/owner"
`)
	f.Bot.Tidy.Review.Effort = "high"
	testutil.WriteFile(t, filepath.Join(f.Bot.State, "tidy/copy-stale/input.txt"), "private")
	before := f.files()
	d := Prepare(t.Context(), f.Snapshot)
	if d.Status != "" || d.Through != f.Through || d.Cut.Run.Key != "r_err" || d.Review.Soul != "Keep reports" {
		t.Fatal(d)
	}
	t.Cleanup(d.Close)
	dir := strings.TrimSpace(f.read("writer.dir"))
	if f.read("writer.dir") != f.read("reviewer.dir") || dir == f.Bot.Home || !strings.Contains(dir, "/tidy/") || f.read("writer.input") != f.read("reviewer.input") {
		t.Fatal("wrong copy or input")
	}
	if !strings.Contains(f.read("writer.prompt"), filepath.Join(d.dir, "input.txt")) || f.read("schema") != schema {
		t.Fatal("prompt or schema")
	}
	for _, text := range []string{"-old", "+writer", "memory/topic", "+new", "SOUL.md", "skills/mine"} {
		if !strings.Contains(f.read("reviewer.prompt"), text) {
			t.Errorf("diff missing %q", text)
		}
	}
	for pass, effort := range map[string]string{"writer": "low", "reviewer": "high"} {
		args := f.read(pass + ".args")
		if !strings.Contains(args, `-c shell_environment_policy.set.HERDR_BOT_BG="tidy"`) {
			t.Errorf("%s missing background role: %s", pass, args)
		}
		if !strings.Contains(args, "codex --no-daemon --disable memories -c memories.generate_memories=false exec --dangerously-bypass-approvals-and-sandbox --skip-git-repo-check -m gpt-5 -c model_reasoning_effort=\""+effort+"\"") {
			t.Fatal(args)
		}
	}
	skill, err := os.ReadFile(filepath.Join(d.dir, "skills/herdr-memory/SKILL.md"))
	if err != nil || !strings.Contains(string(skill), "undone by owner") || !strings.Contains(string(skill), "run summary") {
		t.Errorf("memory rules: %s %v", skill, err)
	}
	before["MEMORY.md"] = "fresh\nkeep\nold\n"
	before["memory/owner"] = "owner\n"
	if !maps.Equal(f.files(), before) {
		t.Fatal("premature application")
	}
	raw, err := json.Marshal(d)
	var saved Draft
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		t.Fatal(err)
	}
	if r, err := saved.Recover(t.Context(), f.Bot.Paths); err != nil || r.Status != "failed" || r.Through != f.Through {
		t.Fatal(r, err)
	}
	got := f.apply(t.Context(), d)
	before["MEMORY.md"] = "fresh\nkeep\nfixed\n"
	before["memory/topic"] = "corrected\n"
	if got.Status != "applied" || got.History == "" || got.Through != d.Cut || got.StartedAt.IsZero() || got.At.Before(got.StartedAt) || !maps.Equal(f.files(), before) {
		t.Fatal(got, f.files())
	}
	if r, err := saved.Recover(t.Context(), f.Bot.Paths); err != nil || r.Status != "applied" || r.History != got.History || r.Through != d.Cut || r.Review != got.Review {
		t.Fatal(r, err)
	}
	log := f.history()
	if len(log) != 4 || log[0].Source != (bothist.Source{Author: "tidy-up", Run: "r_night", Number: 17}) || log[0].ID != got.History || log[1].Author != "owner" || log[2].Author != "owner" {
		t.Fatal(log)
	}
	if _, err := os.Stat(d.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	undo, err := bothist.Undo(t.Context(), f.Bot.Paths, got.History)
	files := f.files()
	archive := files["memory/archive.md"]
	if err != nil || undo != f.history()[0].ID || len(f.history()) != 5 || files["MEMORY.md"] != "fresh\nkeep\nold\n" ||
		!strings.Contains(archive, "undone by owner: fixed") || !strings.Contains(archive, "undone by owner: corrected") || strings.Contains(archive, "old") {
		t.Fatal(undo, err, archive)
	}
}

func TestReviewedPaths(t *testing.T) {
	const replace = "mv memory topics; cat topics/*.md > memory"
	for _, tc := range []struct{ name, original, writer, reviewer, first, second string }{
		{"owner lower", "", "echo new > memory/Project.md", `echo owner > "$LIVE/memory/project.md"`, "memory/Project.md", "memory/project.md"},
		{"owner upper", "", "echo new > memory/topic.md", `echo owner > "$LIVE/memory/Topic.md"`, "memory/topic.md", "memory/Topic.md"},
		{"to lower", "Project.md", "mv memory/Project.md memory/project.md; echo new > memory/project.md", "", "memory/Project.md", "memory/project.md"},
		{"to upper", "project.md", "mv memory/project.md memory/Project.md; echo new > memory/Project.md", "", "memory/project.md", "memory/Project.md"},
		{"renamed only", "Topic.md", "mv memory/Topic.md memory/topic.md", "", "memory/Topic.md", "memory/topic.md"},
		{"renamed folder", "", "mv memory Memory", "", "memory", "Memory"},
		{"renamed index", "", "mv MEMORY.md Memory.md", "", "MEMORY.md", "Memory.md"},
		{"parent", "", "mkdir memory/Team; echo new > memory/Team/a.md", `mkdir "$LIVE/memory/team"; echo owner > "$LIVE/memory/team/b.md"`, "memory/Team", "memory/team"},
		{"decomposed case", "", "echo new > memory/Cafe\u0301.md", "echo owner > \"$LIVE/memory/cafe\u0301.md\"", "memory/Cafe\u0301.md", "memory/cafe\u0301.md"},
		{"writer file", "", replace, "", "memory", ""},
		{"reviewer file", "", "echo new > memory/build.md", replace, "memory", ""},
		{"missing folder", "", "mv memory topics", "", "memory", ""},
		{"empty folder", "", "mv memory topics; mkdir memory", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, "original", tc.writer, tc.reviewer)
			for _, name := range []string{"build.md", "release.md", tc.original} {
				if name != "" {
					testutil.WriteFile(t, filepath.Join(f.Bot.Home, "memory", name), "old\n")
				}
			}
			d := Prepare(t.Context(), f.Snapshot)
			if d.Status != "" || d.Cut == f.Through {
				t.Fatal(d.Result)
			}
			before := f.files()
			got := f.apply(t.Context(), d)
			if tc.first == "" {
				delete(before, "memory/build.md")
				delete(before, "memory/release.md")
				if got.Status != "applied" || got.History == "" || got.Through != d.Cut {
					t.Fatal(got)
				}
			} else if got.Status != "conflict" || got.History != "" || got.Through != f.Through ||
				!strings.Contains(got.Reason, tc.first) || !strings.Contains(got.Reason, tc.second) || f.history()[0].Author != "owner" {
				t.Fatal(got)
			}
			if !maps.Equal(before, f.files()) {
				t.Fatal(f.files())
			}
		})
	}
}

func TestCommitFailure(t *testing.T) {
	for _, stage := range []string{"before", "after", "empty"} {
		t.Run(stage, func(t *testing.T) {
			f := setup(t, "old\n", "echo new > MEMORY.md; mkdir memory/detail; echo nested > memory/detail/new", "")
			before := f.files()
			d := Prepare(t.Context(), f.Snapshot)
			if d.Status != "" {
				t.Fatal(d)
			}
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			script := `#!/bin/sh
if [ "` + stage + `" = empty ]; then
  if [ "$3" = update-index ] && [ -d "${1#--git-dir=}/../pending" ]; then exit 0; fi
  exec "` + git + `" "$@"
fi
case " $* " in
  *" commit "*)
    if [ "` + stage + `" = after ]; then "` + git + `" "$@" || exit 1; fi
    exit 22 ;;
esac
exec "` + git + `" "$@"
`
			if err := os.WriteFile(filepath.Join(f.log, "git"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", f.log+":"+os.Getenv("PATH"))
			if stage != "after" {
				if _, err := d.Apply(t.Context()); err == nil || d.Status != "" || d.Through != f.Through || !maps.Equal(f.files(), before) || len(f.history()) != 2 {
					t.Fatal(d.Result, err)
				}
				if _, err := os.Stat(filepath.Join(f.Bot.Home, "memory/detail")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("created directory survived rollback")
				}
				if err := os.Remove(filepath.Join(f.log, "git")); err != nil {
					t.Fatal(err)
				}
			}
			if got := f.apply(t.Context(), d); got.Status != "applied" || got.Through != d.Cut || got.History != f.history()[0].ID || f.files()["MEMORY.md"] != "new\n" || len(f.history()) != 3 {
				t.Fatal(got)
			}
		})
	}
}

func TestOutcomes(t *testing.T) {
	for _, tc := range []struct{ name, writer, reviewer, response, status string }{
		{"writer", "echo bad > MEMORY.md; echo broken >&2; exit 2", "", "", "failed"},
		{"reviewer", "echo bad > MEMORY.md", "echo broken >&2; exit 3", "", "failed"},
		{"timeout", "echo bad > MEMORY.md", "sleep 10", "", "failed"},
		{"invalid", "echo bad > MEMORY.md", "", "not JSON", "failed"},
		{"missing soul", "echo bad > MEMORY.md", "", `{"verdict":"keep","summary":"a"}`, "failed"},
		{"null", "echo bad > MEMORY.md", "", `{"verdict":"keep","summary":"a","soul":null}`, "failed"},
		{"extra", "echo bad > MEMORY.md", "", `{"verdict":"keep","summary":"a","soul":"","x":"no"}`, "failed"},
		{"verdict", "echo bad > MEMORY.md", "", `{"verdict":"no","summary":"a","soul":""}`, "failed"},
		{"length", "echo bad > MEMORY.md", "", `{"verdict":"keep","summary":"` + strings.Repeat("а", 401) + `","soul":""}`, "failed"},
		{"ambiguous", "printf 'A\\nX\\n' > MEMORY.md; printf 'Y\\nX\\n' > \"$LIVE/MEMORY.md\"", "", "", "conflict"},
		{"revert", "echo bad > MEMORY.md", "printf 'X\\nX\\n' > MEMORY.md", `{"verdict":"reverted","summary":"reverted","soul":""}`, "unchanged"},
		{"empty", "", "", "", "unchanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, "X\nX\n", tc.writer, tc.reviewer)
			if tc.response != "" {
				t.Setenv("REVIEW", tc.response)
			}
			before := f.files()
			ctx := t.Context()
			if tc.name == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Second)
				defer cancel()
			}
			got := f.apply(ctx, Prepare(ctx, f.Snapshot))
			if tc.status == "conflict" {
				before["MEMORY.md"] = "Y\nX\n"
			}
			if tc.name == "timeout" && !strings.Contains(got.Reason, "deadline exceeded") {
				t.Fatal(got)
			}
			if tc.status == "unchanged" {
				if got.Through.Run.Key != "r_err" {
					t.Fatal(got)
				}
			} else if got.Through != f.Through || got.Reason == "" {
				t.Fatal(got)
			}
			if got.Status != tc.status || got.History != "" || !maps.Equal(before, f.files()) {
				t.Fatal(got)
			}
			for _, e := range f.history() {
				if e.Author != "owner" {
					t.Fatalf("unexpected commit: %+v", e)
				}
			}
		})
	}
}

func TestPiPasses(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, valid := range []bool{true, false} {
		f := setup(t, "old\n", "", "")
		f.Bot.Agent = agent.Profile{Agent: "pi", Model: "lab/plain"}
		f.Bot.Tidy.Review = agent.Profile{Agent: "pi", Model: "lab/reason", Effort: "high"}
		script := `#!/bin/sh
set -eu
test "$HERDR_BOT_BG" = tidy
test -f skills/herdr-memory/SKILL.md
args="--mode json --no-session --no-extensions --no-mcp --no-context-files --skill ./skills"
guard="$XDG_DATA_HOME/herdr-tools/pi-guard.js"
test -s "$guard"
if [ "$*" = "$args --model lab/plain --extension $guard" ]; then
  cat > "$LOG/writer.prompt"
  echo draft > MEMORY.md
  answer='"writer done"'
else
  test "$*" = "$args --model lab/reason --thinking high --extension $guard"
  cat > "$LOG/reviewer.prompt"
  test "$(cat MEMORY.md)" = draft
  echo fixed > MEMORY.md
  answer=$PI_REVIEW
fi
echo '{"type":"turn_end","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"text","text":"draft"}]}}'
printf '{"type":"turn_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":%s}]}}\n' "$answer"
echo '{"type":"agent_settled","aborted":false}'
`
		if err := os.WriteFile(filepath.Join(f.log, "pi"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		review := os.Getenv("REVIEW")
		if !valid {
			review = "not JSON"
		}
		data, _ := json.Marshal(review)
		t.Setenv("PI_REVIEW", string(data))
		got := f.apply(t.Context(), Prepare(t.Context(), f.Snapshot))
		if valid {
			if got.Status != "applied" || got.Review.Verdict != "fixed" || f.files()["MEMORY.md"] != "fixed\n" {
				t.Fatal(got)
			}
		} else if got.Status != "failed" || got.Reason != "invalid reviewer answer" || f.files()["MEMORY.md"] != "old\n" {
			t.Fatal(got)
		}
		if strings.Contains(f.read("writer.prompt"), schema) || !strings.Contains(f.read("reviewer.prompt"), schema) || !strings.Contains(f.read("reviewer.prompt"), "+draft") {
			t.Fatal("wrong schema or diff")
		}
	}
}

func TestReviewProfileAndSize(t *testing.T) {
	for _, text := range []string{"я\n12345", "я\n1234"} {
		f := setup(t, "абвгдежзи\n", "echo working > MEMORY.md", "printf '%s' '"+text+"' > MEMORY.md")
		f.Bot.Tidy.Review = agent.Profile{Agent: "claude", Model: "opus", Effort: "medium"}
		got := f.apply(t.Context(), Prepare(t.Context(), f.Snapshot))
		chars := len([]rune(text))
		if got.Status != "applied" || got.Before != (Size{Chars: 10, Lines: 1}) || got.After != (Size{Chars: chars, Lines: 2}) || got.Warning != (chars == 6) || got.Review.Verdict != "fixed" {
			t.Fatal(got)
		}
		if args := f.read("reviewer.args"); !strings.Contains(args, "claude -p --permission-mode bypassPermissions --output-format json --model opus --effort medium --json-schema") {
			t.Fatal(args)
		}
	}
}

func TestSkip(t *testing.T) {
	f := setup(t, "old", "", "")
	f.Bot.Tidy.Review = agent.Profile{Agent: "claude"}
	f.Limits = map[string]botrun.Limit{}
	now := time.Now()
	reset := now.Add(time.Hour)
	window := limits.Window{Group: limits.GroupWeekly, UsedPercent: 90, ResetsAt: &reset}
	for _, app := range []string{"codex", "claude"} {
		f.Limits[app] = botrun.Limit{}.Update(now, limits.Report{Provider: app, Windows: []limits.Window{window}})
		got := f.apply(t.Context(), Prepare(t.Context(), f.Snapshot))
		if got.Status != "skipped" || got.Reason != "limit" || got.Through != f.Through || got.LimitNote != reset.Format(time.RFC3339Nano) {
			t.Fatal(app, got)
		}
		delete(f.Limits, app)
	}
	later := reset.Add(time.Hour)
	f.Limits["codex"], f.Limits["claude"] = botrun.Limit{Reset: reset}, botrun.Limit{Reset: later}
	if got := Prepare(t.Context(), f.Snapshot); got.LimitNote != later.Format(time.RFC3339Nano) {
		t.Fatal(got)
	}
	clear(f.Limits)
	window.ResetsAt = nil
	f.Limits["claude"] = botrun.Limit{}.Update(now, limits.Report{Provider: "claude", Windows: []limits.Window{window}})
	got := f.apply(t.Context(), Prepare(t.Context(), f.Snapshot))
	if got.Status != "unchanged" || got.LimitNote == "" {
		t.Fatal(got)
	}
	f.Through = got.Through
	got = f.apply(t.Context(), Prepare(t.Context(), f.Snapshot))
	if got.Status != "skipped" || got.Reason != "nothing_new" || got.Through != f.Through {
		t.Fatal(got)
	}
}

func TestG15Fixture(t *testing.T) {
	var s Snapshot
	body, err := os.ReadFile("testdata/g15.json")
	if err != nil || json.Unmarshal(body, &s) != nil {
		t.Fatal(err)
	}
	text, _ := s.material()
	for _, part := range []string{"2026-12-12", "лимит 17", "make test", "QUESTION_42", "TASK_85", "UNDONE_91"} {
		if !strings.Contains(text, part) {
			t.Fatal(part, text)
		}
	}
	if strings.Count(text, "ERR_IO") != 2 {
		t.Fatal(text)
	}
}
