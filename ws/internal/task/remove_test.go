package task

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"herdr-tools/ws/internal/gitx"
	"herdr-tools/ws/internal/testutil"
)

func TestRemoveCleanTask(t *testing.T) {
	f := newFixture(t)
	p := load(t, f)
	tk := up(t, p, "T-1")
	if err := Remove(context.Background(), p, "T-1", RemoveOptions{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if exists(tk.Dir) {
		t.Fatal("task root must be gone")
	}
	if exists(p.TasksDir()) {
		t.Fatal("empty tasks folder must be gone")
	}
	for _, r := range p.Repos {
		list, err := gitx.Worktrees(context.Background(), p.RepoDir(r))
		if err != nil || len(list) != 1 {
			t.Fatalf("%s worktrees %+v err %v", r, list, err)
		}
		if !hasBranch(t, p.RepoDir(r)) {
			t.Fatalf("%s: branch must stay without -delete-branches", r)
		}
	}
}

func TestRemoveKeepsNonemptyTasksDir(t *testing.T) {
	p := load(t, newFixture(t))
	up(t, p, "T-1")
	up(t, p, "T-2")
	if err := Remove(t.Context(), p, "T-1", RemoveOptions{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	assertComplete(t, p, "T-2")

	keep := filepath.Join(p.TasksDir(), ".keep")
	testutil.WriteFile(t, keep, "mine\n")
	if err := Remove(t.Context(), p, "T-2", RemoveOptions{Force: true}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !exists(keep) {
		t.Fatal("force must keep files outside the task root")
	}
}

func TestRemoveRefuses(t *testing.T) {
	cases := []struct {
		name  string
		dirty func(t *testing.T, tk *Task)
		want  string
	}{
		{"untracked", func(t *testing.T, tk *Task) {
			testutil.WriteFile(t, filepath.Join(tk.RepoDir("api"), "new.txt"), "x\n")
		}, "1 untracked file;"},
		{"changed", func(t *testing.T, tk *Task) {
			testutil.WriteFile(t, filepath.Join(tk.RepoDir("api"), "README.md"), "changed\n")
		}, "1 changed file;"},
		{"unpushed", func(t *testing.T, tk *Task) {
			testutil.WriteFile(t, filepath.Join(tk.RepoDir("api"), "new.txt"), "x\n")
			testutil.Commit(t, tk.RepoDir("api"), "work")
		}, "1 commit not on origin, kept on branch T-1"},
		{"unknown file", func(t *testing.T, tk *Task) {
			testutil.WriteFile(t, filepath.Join(tk.Dir, "notes.md"), "mine\n")
		}, "is not made by ws"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p := load(t, f)
			tk := up(t, p, "T-1")
			tc.dirty(t, tk)
			var out bytes.Buffer
			err := Remove(context.Background(), p, "T-1", RemoveOptions{}, &out)
			if !errors.Is(err, ErrRefused) || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("err %v, output %q, want %q", err, out.String(), tc.want)
			}
			for _, r := range []string{"api", "web"} {
				if branchOf(t, tk.RepoDir(r)) != "T-1" {
					t.Fatalf("%s worktree must stay", r)
				}
			}

			if err := Remove(context.Background(), p, "T-1", RemoveOptions{Force: true}, io.Discard); err != nil {
				t.Fatalf("force: %v", err)
			}
			if exists(tk.Dir) {
				t.Fatal("force must remove the task root")
			}
		})
	}
}

func TestRemoveKeepsForeignFolder(t *testing.T) {
	f := newFixture(t)
	p := load(t, f)
	tk := up(t, p, "T-1")
	api := tk.RepoDir("api")
	testutil.Git(t, p.RepoDir("api"), "worktree", "remove", api)
	testutil.Git(t, tk.Dir, "init", "--quiet", api)
	var out bytes.Buffer
	err := Remove(context.Background(), p, "T-1", RemoveOptions{Force: true}, &out)
	if !errors.Is(err, ErrRefused) || !strings.Contains(out.String(), "is not a worktree of") {
		t.Fatalf("err %v output %q", err, out.String())
	}
}

func TestRemoveDeletesMergedBranchesOnly(t *testing.T) {
	f := newFixture(t)
	p := load(t, f)
	tk := up(t, p, "T-1")
	// api: work merged into master on the remote.
	testutil.WriteFile(t, filepath.Join(tk.RepoDir("api"), "done.txt"), "x\n")
	testutil.Commit(t, tk.RepoDir("api"), "done")
	testutil.Git(t, tk.RepoDir("api"), "push", "--quiet", "origin", "HEAD:master", "HEAD:T-1")
	// web: work that is pushed but not merged.
	testutil.WriteFile(t, filepath.Join(tk.RepoDir("web"), "wip.txt"), "x\n")
	testutil.Commit(t, tk.RepoDir("web"), "wip")
	testutil.Git(t, tk.RepoDir("web"), "push", "--quiet", "--set-upstream", "origin", "T-1")

	var out bytes.Buffer
	err := Remove(context.Background(), p, "T-1", RemoveOptions{DeleteBranches: true, Fetch: true}, &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if hasBranch(t, p.RepoDir("api")) {
		t.Fatal("api branch is merged and must be deleted")
	}
	if !hasBranch(t, p.RepoDir("web")) || !strings.Contains(out.String(), "kept branch T-1 in web") {
		t.Fatalf("web branch is not merged and must stay; output %q", out.String())
	}
}

func TestRemoveMissingTask(t *testing.T) {
	p := load(t, newFixture(t))
	if err := Remove(context.Background(), p, "T-9", RemoveOptions{Force: true}, io.Discard); err == nil {
		t.Fatal("want error")
	}
}

func TestInspectRemovalChangesNothingAndSortsProblems(t *testing.T) {
	f := newFixture(t)
	p := load(t, f)
	tk := up(t, p, "T-1")

	r, err := InspectRemoval(context.Background(), p, "T-1", false)
	if err != nil || len(r.Problems) != 0 || r.Blocked() || !slices.Equal(r.Worktrees, []string{"api", "web"}) || r.Root != p.Root || r.Dir != tk.Dir {
		t.Fatalf("clean: %+v %v", r, err)
	}

	// Changes are forceable; a folder that is not a worktree is not.
	testutil.WriteFile(t, filepath.Join(tk.RepoDir("api"), "new.txt"), "x\n")
	web := tk.RepoDir("web")
	testutil.Git(t, p.RepoDir("web"), "worktree", "remove", web)
	testutil.Git(t, tk.Dir, "init", "--quiet", web)
	if r, err = InspectRemoval(context.Background(), p, "T-1", false); err != nil {
		t.Fatal(err)
	}
	forceable := map[string]bool{}
	for _, pr := range r.Problems {
		forceable[pr.Repo] = pr.Forceable
		if pr.Repo == "api" && (pr.Kind != "changes" || !slices.Equal(pr.Files, []string{"new.txt"})) {
			t.Fatalf("api problem must name the file it deletes: %+v", pr)
		}
	}
	if len(r.Problems) != 2 || !forceable["api"] || forceable["web"] || !r.Blocked() {
		t.Fatalf("problems: %+v", r.Problems)
	}
	if r, err = InspectRemoval(context.Background(), p, "T-1", true); err != nil || len(r.Problems) != 1 || r.Problems[0].Repo != "web" {
		t.Fatalf("force keeps only the blocking problem: %+v %v", r, err)
	}
	if !exists(filepath.Join(tk.RepoDir("api"), "new.txt")) {
		t.Fatal("inspection must change nothing")
	}
}
