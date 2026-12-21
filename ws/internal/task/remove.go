package task

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"herdr-tools/ws/internal/fanout"
	"herdr-tools/ws/internal/gitx"
	"herdr-tools/ws/internal/ops"
	"herdr-tools/ws/internal/pathx"
	"herdr-tools/ws/internal/project"
)

// RemoveOptions tunes Remove.
type RemoveOptions struct {
	// Force removes worktrees with changes, untracked files or unpushed
	// commits, and unknown files of the task root. Commits stay on the branch.
	Force bool
	// DeleteBranches deletes each repository's task branch once it is merged
	// into the task's base. Unmerged branches are kept.
	DeleteBranches bool
	// Fetch fetches origin before checking merges for DeleteBranches.
	Fetch bool
}

// ErrRefused means Remove found problems and changed nothing.
var ErrRefused = errors.New("refused: nothing was removed")

// Removal is what Remove does to a task root, and what stops it.
type Removal struct {
	Task      string    `json:"task"`
	Dir       string    `json:"dir"`
	Root      string    `json:"root"`      // the project root
	Worktrees []string  `json:"worktrees"` // repositories whose worktree is removed
	Problems  []Problem `json:"problems"`  // Remove changes nothing while there is one
	task      *Task
}

// Blocked reports a problem that even --force does not override.
func (r *Removal) Blocked() bool {
	return slices.ContainsFunc(r.Problems, func(p Problem) bool { return !p.Forceable })
}

// InspectRemoval checks the task root of name for Remove and changes nothing.
// With force, the problems --force overrides are not reported.
func InspectRemoval(ctx context.Context, p *project.Project, name string, force bool) (*Removal, error) {
	t, err := Open(p, name)
	if err != nil {
		return nil, err
	}
	worktrees, problems, err := inspectRemoval(ctx, p, t, force)
	if err != nil {
		return nil, err
	}
	if problems == nil {
		problems = []Problem{}
	}
	return &Removal{Task: t.Name, Dir: t.Dir, Root: p.Root, Worktrees: worktrees, Problems: problems, task: t}, nil
}

// Remove deletes the task root of name and the worktrees in it. It checks
// everything first and changes nothing when it finds a problem.
func Remove(ctx context.Context, p *project.Project, name string, opts RemoveOptions, out io.Writer) error {
	r, err := InspectRemoval(ctx, p, name, opts.Force)
	if err != nil {
		return err
	}
	if len(r.Problems) > 0 {
		for _, pr := range r.Problems {
			_, _ = fmt.Fprintf(out, "problem: %s\n", formatProblem(pr))
		}
		return ErrRefused
	}
	t, worktrees := r.task, r.Worktrees
	if err := removeWorktrees(ctx, p, t, worktrees, opts.Force); err != nil {
		return fmt.Errorf("%w\nthe task root is kept; fix the cause and run ws rm %s again", err, name)
	}
	for _, repo := range t.Repos() {
		if _, err := gitx.Run(ctx, p.RepoDir(repo), "worktree", "prune"); err != nil {
			return err
		}
	}
	for _, repo := range worktrees {
		_, _ = fmt.Fprintf(out, "removed worktree %s\n", t.RepoDir(repo))
	}
	if err := os.RemoveAll(t.Dir); err != nil {
		return fmt.Errorf("remove task root: %w", err)
	}
	// Rmdir leaves nonempty folders and symlinks alone.
	_ = syscall.Rmdir(p.TasksDir())
	_, _ = fmt.Fprintf(out, "removed %s\n", t.Dir)
	if opts.DeleteBranches {
		return deleteBranches(ctx, p, t, opts.Fetch, out)
	}
	return nil
}

// inspectRemoval returns the repositories with a worktree in the task root
// and the problems that block removal.
func inspectRemoval(ctx context.Context, p *project.Project, t *Task, force bool) ([]string, []Problem, error) {
	repos, problems, err := removalEntries(p, t, force)
	if err != nil {
		return nil, nil, err
	}
	var targets []ops.Target
	for _, repo := range repos {
		pr, err := checkRemovable(ctx, p, t, repo)
		if err != nil {
			return nil, nil, err
		}
		if pr != nil {
			problems = append(problems, *pr)
			continue
		}
		targets = append(targets, ops.Target{Repo: repo, Dir: t.RepoDir(repo), Base: t.State.Repos[repo].Base})
	}
	if force {
		return repos, problems, nil
	}
	for _, s := range ops.Status(ctx, targets) {
		more, err := dirtyProblems(ctx, s, t.Name)
		if err != nil {
			return nil, nil, err
		}
		problems = append(problems, more...)
	}
	return repos, problems, nil
}

// removalEntries returns the repositories with a worktree in the task root,
// and the entries of a multi-repo task root that ws did not make. In a
// monorepo the task root is the worktree: git status covers its files.
func removalEntries(p *project.Project, t *Task, force bool) ([]string, []Problem, error) {
	if p.Mono() {
		return t.Repos(), nil, nil
	}
	var problems []Problem
	known := slices.Concat(t.Repos(), p.Repos, p.Config.Link, p.Config.Copy, []string{StateFile, ".DS_Store"})
	entries, err := os.ReadDir(t.Dir)
	if err != nil {
		return nil, nil, fmt.Errorf("read task root: %w", err)
	}
	repos := []string{}
	for _, e := range entries {
		name := e.Name()
		switch {
		case slices.Contains(p.Repos, name) || slices.Contains(t.Repos(), name):
			repos = append(repos, name)
		case !slices.Contains(known, name) && !force:
			problems = append(problems, Problem{Path: filepath.Join(t.Dir, name), Message: "is not made by ws; move it away or use --force",
				Forceable: true, Kind: "unknown", Files: []string{name}})
		}
	}
	return repos, problems, nil
}

// dirtyProblems reports what removing the worktree of s with --force would
// lose or leave behind.
func dirtyProblems(ctx context.Context, s ops.RepoStatus, branch string) ([]Problem, error) {
	base := Problem{Repo: s.Repo, Path: s.Path, Forceable: true}
	if s.Error != "" {
		p := base
		p.Kind, p.Message = "unreadable", "cannot read its state: "+s.Error+"; use --force to remove anyway"
		return []Problem{p}, nil
	}
	var out []Problem
	if s.Changed+s.Untracked > 0 {
		files, err := gitx.Status(ctx, s.Path)
		if err != nil {
			return nil, err
		}
		p := base
		p.Kind = "changes"
		var parts []string
		if s.Changed > 0 {
			parts = append(parts, count(s.Changed, "changed file"))
		}
		if s.Untracked > 0 {
			parts = append(parts, count(s.Untracked, "untracked file"))
		}
		p.Message = "has " + strings.Join(parts, " and ") + "; use --force to delete them"
		for _, f := range files[:min(len(files), MaxProblemFiles)] {
			p.Files = append(p.Files, f.Path)
		}
		out = append(out, p)
	}
	if s.Unpushed > 0 {
		p := base
		p.Kind = "unpushed"
		p.Message = fmt.Sprintf("has %s not on origin, kept on branch %s; use --force to remove the worktree anyway", count(s.Unpushed, "commit"), branch)
		out = append(out, p)
	}
	return out, nil
}

// count writes n with noun, in the plural unless n is 1.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// checkRemovable makes sure the folder is repo's worktree that git can remove.
func checkRemovable(ctx context.Context, p *project.Project, t *Task, repo string) (*Problem, error) {
	path, main := t.RepoDir(repo), p.RepoDir(repo)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", path, err)
	}
	if !info.IsDir() {
		return &Problem{Repo: repo, Path: path, Message: "is not a folder"}, nil
	}
	want, err := gitx.CommonDir(ctx, main)
	if err != nil {
		return nil, err
	}
	got, ok, err := gitx.RepoCommonDir(ctx, path)
	if err != nil {
		return nil, err
	}
	if !ok || !pathx.Same(got, want) {
		return &Problem{Repo: repo, Path: path, Message: "is not a worktree of " + main + "; ws does not delete it"}, nil
	}
	list, err := gitx.Worktrees(ctx, main)
	if err != nil {
		return nil, err
	}
	wt, ok := findWorktree(list, path)
	switch {
	case !ok:
		return &Problem{Repo: repo, Path: path, Message: "is not in the worktree list of " + main}, nil
	case wt.Locked:
		return &Problem{Repo: repo, Path: path, Message: fmt.Sprintf("is locked: run git -C %s worktree unlock %s", main, path)}, nil
	}
	return nil, nil
}

func removeWorktrees(ctx context.Context, p *project.Project, t *Task, repos []string, force bool) error {
	res := fanout.Map(ctx, repos, fanout.Limit, func(ctx context.Context, repo string) (struct{}, error) {
		args := []string{"worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		_, err := gitx.Run(ctx, p.RepoDir(repo), append(args, t.RepoDir(repo))...)
		return struct{}{}, err
	})
	var errs []error
	for i, r := range res {
		if r.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", repos[i], r.Err))
		}
	}
	return errors.Join(errs...)
}

// deleteBranches deletes the task branch in every repository where the
// task's base contains it.
func deleteBranches(ctx context.Context, p *project.Project, t *Task, fetch bool, out io.Writer) error {
	var errs []error
	for _, repo := range t.Repos() {
		main, base := p.RepoDir(repo), t.State.Repos[repo].Base
		url, err := gitx.OriginURL(ctx, main)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if fetch && url != "" {
			if _, err := gitx.Run(ctx, main, "fetch", "--quiet", "origin"); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		_, ok, err := gitx.Commit(ctx, main, "refs/heads/"+t.Name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		merged, err := gitx.IsAncestor(ctx, main, "refs/heads/"+t.Name, base)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !merged {
			_, _ = fmt.Fprintf(out, "kept branch %s in %s: not merged into %s\n", t.Name, repo, base)
			continue
		}
		if _, err := gitx.Run(ctx, main, "branch", "--quiet", "-D", t.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "deleted branch %s in %s\n", t.Name, repo)
	}
	return errors.Join(errs...)
}

func formatProblem(pr Problem) string {
	if pr.Repo != "" {
		return fmt.Sprintf("%s: %s %s", pr.Repo, pr.Path, pr.Message)
	}
	return pr.Path + " " + pr.Message
}
