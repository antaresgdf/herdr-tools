// Command ws works with a multi-repo project as one: a task root holds a git
// worktree of every repository on the task's branch.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"herdr-tools/ws/internal/change"
	"herdr-tools/ws/internal/gitssh"
	"herdr-tools/ws/internal/gitx"
	"herdr-tools/ws/internal/history"
	"herdr-tools/ws/internal/ops"
	"herdr-tools/ws/internal/patch"
	"herdr-tools/ws/internal/project"
	"herdr-tools/ws/internal/task"
)

const usage = `usage: ws [-C dir] <command> [flags] [args]

Run ws in a project root (a folder with .ws.json) or in one of its task roots.
In a monorepo project -r may be left out: it names the only repository.

commands:
  init            make a git checkout a monorepo project, or a folder of git clones a
                  multi-repo project (-dry-run: only look; -create: a new project)
  repo ...        list, add, clone, change or remove the project's repositories
  check           compare .ws.json, the tasks and the disk; offer fixes
  fix ID...       apply fixes that ws check offers (-all: every one)
  up [TASK]       create the task root, or complete and check an existing one
                  (TASK defaults to the current task)
  rm TASK         remove a task root and its worktrees
  ls              list the project's tasks
  where           show the project and task a folder is in, reading no repository
  status          show every repository of the current task or project
  fetch           fetch origin in every repository
  pull            fast-forward every repository that has an upstream
  push            push every repository that has unpushed commits
  exec -- CMD...  run CMD in every repository
  log             list commits of every repository, or of one with -r
  show COMMIT     show a commit of the repository named by -r
  diff COMMIT PATH
                  show the change of PATH in a commit of the repository named by -r;
                  with -staged or -worktree, its uncommitted change

  one repository, named by -r:
  changes         list staged, unstaged and untracked files
  stage [PATH...] / unstage [PATH...]
                  stage or unstage the changes of paths (-all: every change)
  discard PATH... drop unstaged changes; untracked files are deleted
  commit -m MSG   commit the staged changes
  message         ask the project's commit agent for a message of the staged changes
  branches        list local and remote branches
  switch BRANCH   check out a branch in a main checkout of the project
  tags            list tags
  tag NAME [COMMIT]
                  make an annotated tag (-m MSG); -d deletes, -push sends it to origin

  agent ...       list agents and roles, query models or build a task command
  trash PATH...   move paths to the system's Trash
  version         print the build and the API it offers the mods (-json)

Run ws <command> -h for its flags.
`

// errUsage marks a command line error; ws exits with 2.
var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	dir, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "ws:", err)
		return 1
	}
	if len(args) >= 2 && args[0] == "-C" {
		dir, args = args[1], args[2:]
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(stderr, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	// git starts this one for ws (gitssh.Env); usage does not name it.
	if args[0] == gitssh.Command {
		return gitssh.Run(ctx, args[1:], gitssh.SignLimit, os.Stdin, stdout, stderr)
	}
	c := &cli{ctx: ctx, dir: dir, stdout: stdout, stderr: stderr}
	commands := map[string]func([]string) error{
		"up": c.up, "rm": c.rm, "ls": c.ls, "where": c.where, "status": c.status,
		"fetch": c.fetch, "pull": c.pull, "push": c.push, "exec": c.exec,
		"log": c.log, "show": c.show, "diff": c.diff,
		"changes": c.changes, "stage": c.stage, "unstage": c.unstage, "discard": c.discard, "commit": c.commit,
		"branches": c.branches, "switch": c.switchBranch, "tags": c.tags, "tag": c.tag,
		"init": c.initProject, "repo": c.repoCommand, "check": c.check, "fix": c.fix,
		"trash": c.trash, "version": c.version, "agent": c.agentCommand, "message": c.message,
	}
	cmd, ok := commands[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(stderr, "ws: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	switch err := cmd(args[1:]); {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	default:
		_, _ = fmt.Fprintln(stderr, "ws:", err)
		return 1
	}
}

type cli struct {
	ctx            context.Context
	dir            string
	stdout, stderr io.Writer
}

func (c *cli) flags(name, args string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(c.stderr, "usage: ws %s %s\n", name, args)
		fs.PrintDefaults()
	}
	return fs
}

func (c *cli) parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return flag.ErrHelp
		}
		return errUsage
	}
	return nil
}

func (c *cli) usageError(fs *flag.FlagSet, msg string) error {
	_, _ = fmt.Fprintln(c.stderr, "ws:", msg)
	fs.Usage()
	return errUsage
}

func (c *cli) up(args []string) error {
	fs := c.flags("up", "[flags] [TASK]")
	base := fs.String("base", "", "start new branches from `ref` instead of origin's default branch")
	setupAll := fs.Bool("setup", false, "run setup commands in every worktree of the task")
	noSetup := fs.Bool("no-setup", false, "run no setup commands")
	noFetch := fs.Bool("no-fetch", false, "do not fetch before creating worktrees")
	dryRun := fs.Bool("dry-run", false, "show the plan and change nothing (implies -no-fetch)")
	asJSON := fs.Bool("json", false, "print the plan as JSON; command output goes to stderr")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if *setupAll && *noSetup {
		return c.usageError(fs, "-setup and -no-setup exclude each other")
	}
	p, cur, err := task.Resolve(c.dir)
	if err != nil {
		return err
	}
	var name string
	switch {
	case fs.NArg() == 1:
		name = fs.Arg(0)
	case fs.NArg() == 0 && cur != nil:
		name = cur.Name
	default:
		return c.usageError(fs, "name one task")
	}
	opts := task.UpOptions{Base: *base, Fetch: !*noFetch && !*dryRun}
	switch {
	case *setupAll:
		opts.Setup = task.SetupAll
	case *noSetup:
		opts.Setup = task.SetupNone
	}
	pl, err := task.Prepare(c.ctx, p, name, opts)
	if err != nil {
		return err
	}
	log := c.stdout
	if *asJSON {
		log = c.stderr
	}
	if !*asJSON {
		// The plan goes first: setup commands print below it.
		printPlan(c.stdout, pl, *dryRun)
	}
	apply := !*dryRun && len(pl.Problems) == 0
	var applyErr error
	if apply {
		applyErr = task.Apply(c.ctx, pl, log)
	}
	if *asJSON {
		if err := c.printJSON(upResult{Plan: pl, Applied: apply, Error: errString(applyErr)}); err != nil {
			return err
		}
	}
	if len(pl.Problems) > 0 {
		return errors.New("the task root has problems; nothing was changed")
	}
	return applyErr
}

type upResult struct {
	*task.Plan
	Applied bool   `json:"applied"`
	Error   string `json:"error,omitempty"`
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func printPlan(w io.Writer, pl *task.Plan, dryRun bool) {
	state := "existing"
	if pl.New {
		state = "new"
	}
	_, _ = fmt.Fprintf(w, "task %s (%s): %s\n", pl.Task, state, pl.Dir)
	for _, pr := range pl.Problems {
		_, _ = fmt.Fprintf(w, "  ! %s\n", describe(pr.Repo, pr.Path, pr.Message))
	}
	if len(pl.Problems) > 0 {
		return
	}
	if len(pl.Actions) == 0 {
		_, _ = fmt.Fprintln(w, "  complete, nothing to do")
		return
	}
	mark := "+"
	if dryRun {
		mark = "would"
	}
	for _, a := range pl.Actions {
		_, _ = fmt.Fprintf(w, "  %s %s %s\n", mark, a.Kind, describe(a.Repo, a.Path, a.Detail))
	}
}

func describe(repo, path, msg string) string {
	if repo != "" {
		return fmt.Sprintf("%s: %s (%s)", repo, msg, path)
	}
	return fmt.Sprintf("%s (%s)", msg, path)
}

func (c *cli) rm(args []string) error {
	fs := c.flags("rm", "[flags] TASK")
	force := fs.Bool("force", false, "remove worktrees with changes or unpushed commits, and unknown files")
	deleteBranches := fs.Bool("delete-branches", false, "delete task branches merged into their base")
	noFetch := fs.Bool("no-fetch", false, "do not fetch before checking merges")
	dryRun := fs.Bool("dry-run", false, "show what stops the removal and change nothing")
	asJSON := fs.Bool("json", false, "print the check and its result as JSON; progress goes to stderr")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return c.usageError(fs, "name one task")
	}
	p, _, err := task.Resolve(c.dir)
	if err != nil {
		return err
	}
	name := fs.Arg(0)
	if !*dryRun && !*asJSON {
		return task.Remove(c.ctx, p, name, task.RemoveOptions{
			Force: *force, DeleteBranches: *deleteBranches, Fetch: !*noFetch,
		}, c.stdout)
	}
	r, err := task.InspectRemoval(c.ctx, p, name, *force)
	if err != nil {
		return err
	}
	res := rmResult{Removal: r}
	if !*dryRun && len(r.Problems) == 0 {
		err := task.Remove(c.ctx, p, name, task.RemoveOptions{
			Force: *force, DeleteBranches: *deleteBranches, Fetch: !*noFetch,
		}, c.stderr)
		res.Removed, res.Error = !exists(r.Dir), errString(err)
	}
	if *asJSON {
		if err := c.printJSON(res); err != nil {
			return err
		}
	} else {
		for _, pr := range r.Problems {
			_, _ = fmt.Fprintf(c.stdout, "  ! %s\n", describe(pr.Repo, pr.Path, pr.Message))
		}
		if len(r.Problems) == 0 {
			_, _ = fmt.Fprintf(c.stdout, "would remove %s and the worktrees of %s\n", r.Dir, strings.Join(r.Worktrees, ", "))
		}
	}
	switch {
	case len(r.Problems) > 0:
		return task.ErrRefused
	case res.Error != "":
		return errors.New(res.Error)
	}
	return nil
}

// rmResult is the JSON of ws rm.
type rmResult struct {
	*task.Removal
	Removed bool   `json:"removed"` // the task root is gone
	Error   string `json:"error,omitempty"`
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

type taskSummary struct {
	Task      string   `json:"task"`
	Dir       string   `json:"dir"`
	CreatedAt string   `json:"created_at"`
	Repos     []string `json:"repos"`
	Changed   int      `json:"changed"`
	Unpushed  int      `json:"unpushed"`
	Errors    int      `json:"errors"`
}

func (c *cli) ls(args []string) error {
	fs := c.flags("ls", "[flags]")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	p, _, err := task.Resolve(c.dir)
	if err != nil {
		return err
	}
	tasks, errs := task.List(p)
	summaries := make([]taskSummary, 0, len(tasks))
	for _, t := range tasks {
		s := taskSummary{Task: t.Name, Dir: t.Dir, CreatedAt: t.State.CreatedAt.Local().Format("2006-01-02 15:04"), Repos: t.Repos()}
		for _, rs := range ops.Status(c.ctx, t.Targets()) {
			switch {
			case rs.Error != "":
				s.Errors++
			case rs.Changed+rs.Untracked > 0:
				s.Changed++
			}
			if rs.Unpushed > 0 {
				s.Unpushed++
			}
		}
		summaries = append(summaries, s)
	}
	if *asJSON {
		if err := c.printJSON(summaries); err != nil {
			return err
		}
	} else {
		tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "TASK\tCREATED\tREPOS\tWITH CHANGES\tUNPUSHED\tERRORS")
		for _, s := range summaries {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%d\n", s.Task, s.CreatedAt, len(s.Repos), s.Changed, s.Unpushed, s.Errors)
		}
		_ = tw.Flush()
	}
	for _, err := range errs {
		_, _ = fmt.Fprintln(c.stderr, "ws: skipped:", err)
	}
	if len(errs) > 0 {
		return errors.New("some folders of the tasks folder are not valid tasks")
	}
	return nil
}

// whereReport is the JSON of ws where.
type whereReport struct {
	Project string `json:"project"` // project folder name
	Root    string `json:"root"`    // project root
	Task    string `json:"task"`    // empty in the project root
	Dir     string `json:"dir"`     // task root, or project root
	Mono    bool   `json:"mono"`    // a monorepo project
}

// where tells which project and task the folder is in. Outside any project it
// prints null with --json and succeeds: that is an answer, not a failure.
func (c *cli) where(args []string) error {
	fs := c.flags("where", "[flags]")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return c.usageError(fs, "where takes no arguments; use -C dir")
	}
	p, cur, err := task.Resolve(c.dir)
	if errors.Is(err, task.ErrOutside) {
		if *asJSON {
			return c.printJSON(nil)
		}
		_, _ = fmt.Fprintln(c.stdout, "not in a ws project")
		return nil
	}
	if err != nil {
		return err
	}
	report := whereReport{Project: p.Name(), Root: p.Root, Dir: p.Root, Mono: p.Mono()}
	if cur != nil {
		report.Task, report.Dir = cur.Name, cur.Dir
	}
	if *asJSON {
		return c.printJSON(report)
	}
	if report.Task == "" {
		_, _ = fmt.Fprintf(c.stdout, "project %s (%s)\n", report.Project, report.Root)
	} else {
		_, _ = fmt.Fprintf(c.stdout, "project %s, task %s (%s)\n", report.Project, report.Task, report.Dir)
	}
	return nil
}

// scope is what a repository command works on.
type scope struct {
	project *project.Project
	task    *task.Task // nil for the main checkouts of the project
	targets []ops.Target
}

// targets returns the worktrees of the task named by -t, else of the
// current task, else the main checkouts of the project.
func (c *cli) targets(name string) ([]ops.Target, error) {
	sc, err := c.scope(name)
	if err != nil {
		return nil, err
	}
	return sc.targets, nil
}

func (c *cli) scope(name string) (*scope, error) {
	p, cur, err := task.Resolve(c.dir)
	if err != nil {
		return nil, err
	}
	if name != "" {
		if cur, err = task.Open(p, name); err != nil {
			return nil, err
		}
	}
	if cur != nil {
		return &scope{project: p, task: cur, targets: cur.Targets()}, nil
	}
	targets, err := projectTargets(c.ctx, p)
	if err != nil {
		return nil, err
	}
	return &scope{project: p, targets: targets}, nil
}

// projectTargets are the main checkouts of p. A checkout without a base
// still works with every command that does not need one.
func projectTargets(ctx context.Context, p *project.Project) ([]ops.Target, error) {
	out := make([]ops.Target, 0, len(p.Repos))
	for _, r := range p.Repos {
		t := ops.Target{Repo: r, Dir: p.RepoDir(r)}
		base, err := gitx.DefaultBase(ctx, t.Dir)
		var ge *gitx.Error
		switch {
		case err == nil:
			t.Base = base
		case errors.As(err, &ge):
			return nil, err // git itself failed, such as a missing checkout
		default:
			t.BaseError = err.Error()
		}
		out = append(out, t)
	}
	return out, nil
}

// statusReport is the JSON of ws status.
type statusReport struct {
	Project string           `json:"project"`        // project folder name
	Root    string           `json:"root"`           // project root
	Task    string           `json:"task,omitempty"` // empty for the main checkouts
	Dir     string           `json:"dir"`            // task root, or project root
	Repos   []ops.RepoStatus `json:"repos"`
}

func (c *cli) status(args []string) error {
	fs := c.flags("status", "[flags]")
	name := fs.String("t", "", "use the worktrees of `task`")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	sc, err := c.scope(*name)
	if err != nil {
		return err
	}
	list := ops.Status(c.ctx, sc.targets)
	if *asJSON {
		report := statusReport{Project: sc.project.Name(), Root: sc.project.Root, Dir: sc.project.Root, Repos: list}
		if sc.task != nil {
			report.Task, report.Dir = sc.task.Name, sc.task.Dir
		}
		return c.printJSON(report)
	}
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "REPO\tBRANCH\tBASE\t+/-BASE\tUPSTREAM\t+/-UP\tUNPUSHED\tCHANGED\tUNTRACKED")
	failed := false
	var notes []string
	for _, s := range list {
		if s.Error != "" {
			failed = true
			_, _ = fmt.Fprintf(tw, "%s\terror: %s\n", s.Repo, s.Error)
			continue
		}
		branch := s.Branch
		if s.Detached {
			branch = "(detached)"
		}
		upstream, upCounts := "-", "-"
		if s.Upstream != "" {
			upstream, upCounts = s.Upstream, fmt.Sprintf("+%d/-%d", s.Ahead, s.Behind)
		}
		base := cmp.Or(s.Base, "-")
		switch {
		case s.Unborn:
			branch += " (no commits yet)"
		case s.Local:
			upstream = "(no origin)"
		}
		if s.BaseError != "" {
			notes = append(notes, s.Repo+": "+s.BaseError)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t+%d/-%d\t%s\t%s\t%d\t%d\t%d\n",
			s.Repo, branch, base, s.BaseAhead, s.BaseBehind, upstream, upCounts, s.Unpushed, s.Changed, s.Untracked)
	}
	_ = tw.Flush()
	for _, n := range notes {
		_, _ = fmt.Fprintln(c.stdout, "note:", n)
	}
	if failed {
		return errors.New("some repositories could not be read")
	}
	return nil
}

func (c *cli) fetch(args []string) error {
	return c.simple("fetch", args, func(t []ops.Target) []ops.Outcome { return ops.Fetch(c.ctx, t) })
}

func (c *cli) pull(args []string) error {
	return c.simple("pull", args, func(t []ops.Target) []ops.Outcome { return ops.Pull(c.ctx, t) })
}

func (c *cli) push(args []string) error {
	fs := c.flags("push", "[flags]")
	name := fs.String("t", "", "use the worktrees of `task`")
	dryRun := fs.Bool("dry-run", false, "ask git what it would push")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	targets, err := c.targets(*name)
	if err != nil {
		return err
	}
	return c.report(ops.Push(c.ctx, targets, ops.PushOptions{DryRun: *dryRun}))
}

func (c *cli) simple(cmd string, args []string, op func([]ops.Target) []ops.Outcome) error {
	fs := c.flags(cmd, "[flags]")
	name := fs.String("t", "", "use the worktrees of `task`")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	targets, err := c.targets(*name)
	if err != nil {
		return err
	}
	return c.report(op(targets))
}

func (c *cli) report(outcomes []ops.Outcome) error {
	failed := 0
	for _, o := range outcomes {
		switch {
		case o.Err != nil:
			failed++
			_, _ = fmt.Fprintf(c.stdout, "%s: error: %v\n", o.Repo, o.Err)
		case o.Skipped:
			_, _ = fmt.Fprintf(c.stdout, "%s: skipped, %s\n", o.Repo, o.Message)
		default:
			_, _ = fmt.Fprintf(c.stdout, "%s: %s\n", o.Repo, o.Message)
		}
	}
	if failed > 0 {
		return fmt.Errorf("failed in %d of %d repositories", failed, len(outcomes))
	}
	return nil
}

func (c *cli) exec(args []string) error {
	fs := c.flags("exec", "[flags] -- CMD [ARG...]")
	name := fs.String("t", "", "use the worktrees of `task`")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return c.usageError(fs, "name a command to run")
	}
	targets, err := c.targets(*name)
	if err != nil {
		return err
	}
	failed := 0
	outcomes := ops.Exec(c.ctx, targets, fs.Args())
	for _, o := range outcomes {
		_, _ = fmt.Fprintf(c.stdout, "==> %s\n", o.Repo)
		_, _ = c.stdout.Write(o.Output)
		if len(o.Output) > 0 && !strings.HasSuffix(string(o.Output), "\n") {
			_, _ = fmt.Fprintln(c.stdout)
		}
		if o.Err != nil {
			failed++
			_, _ = fmt.Fprintf(c.stdout, "%s: %v\n", o.Repo, o.Err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("failed in %d of %d repositories", failed, len(outcomes))
	}
	return nil
}

func (c *cli) log(args []string) error {
	fs := c.flags("log", "[flags]")
	name := fs.String("t", "", "use the worktrees of `task`")
	repo := fs.String("r", "", "list only `repo`")
	rangeName := fs.String("range", string(history.RangeAll), "commits to list: all (from HEAD), task (beyond the base) or incoming (on the upstream or the base, not on HEAD)")
	limit := fs.Int("n", 100, "list at most `count` commits")
	graph := fs.Bool("graph", false, "lay out the commit graph (needs -r)")
	allRefs := fs.Bool("branches", false, "with -range all, list every branch, remote branch and tag, not only HEAD")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return c.usageError(fs, "log takes no arguments")
	}
	c.monoRepo(repo)
	if *graph && *repo == "" {
		return c.usageError(fs, "-graph needs one repository: name it with -r")
	}
	rng, err := history.ParseRange(*rangeName)
	if err != nil {
		return c.usageError(fs, err.Error())
	}
	if *limit < 1 {
		return c.usageError(fs, "-n must be at least 1")
	}
	if *allRefs && rng != history.RangeAll {
		return c.usageError(fs, "-branches goes with -range all only")
	}
	targets, err := c.targets(*name)
	if err != nil {
		return err
	}
	if *repo != "" {
		t, err := pick(targets, *repo)
		if err != nil {
			return err
		}
		targets = []ops.Target{t}
	}
	page, err := history.Log(c.ctx, targets, history.LogOptions{Range: rng, Limit: *limit, AllRefs: *allRefs, Graph: *graph})
	if err != nil {
		return err
	}
	if *asJSON {
		if err := c.printJSON(page); err != nil {
			return err
		}
	} else {
		tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
		for _, e := range page.Commits {
			mark := " "
			if e.Unpushed {
				mark = "↑"
			}
			refs := make([]string, 0, len(e.Refs))
			for _, r := range e.Refs {
				refs = append(refs, r.Name)
			}
			decoration := ""
			if len(refs) > 0 {
				decoration = "(" + strings.Join(refs, ", ") + ") "
			}
			_, _ = fmt.Fprintf(tw, "%s\t%.10s\t%s\t%s %s%s\n", e.Repo, e.Hash, time.Unix(e.CommitTime, 0).Format("2006-01-02 15:04"), mark, decoration, e.Subject)
		}
		_ = tw.Flush()
		if page.More {
			_, _ = fmt.Fprintf(c.stdout, "… more: ws log -n %d\n", *limit*2)
		}
		for _, e := range page.Errors {
			_, _ = fmt.Fprintf(c.stdout, "%s: error: %s\n", e.Repo, e.Error)
		}
	}
	if len(page.Errors) > 0 {
		return fmt.Errorf("failed in %d of %d repositories", len(page.Errors), len(targets))
	}
	return nil
}

func (c *cli) show(args []string) error {
	fs := c.flags("show", "-r REPO [flags] COMMIT")
	name := fs.String("t", "", "use the worktrees of `task`")
	repo := fs.String("r", "", "the commit's `repo`")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	c.monoRepo(repo)
	if *repo == "" || fs.NArg() != 1 {
		return c.usageError(fs, "name a repository with -r and one commit")
	}
	t, err := c.repoTarget(*name, *repo)
	if err != nil {
		return err
	}
	d, err := history.Show(c.ctx, t.Repo, t.Dir, fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return c.printJSON(d)
	}
	_, _ = fmt.Fprintf(c.stdout, "commit %s\nAuthor: %s <%s>\nDate:   %s\n\n", d.Hash, d.AuthorName, d.AuthorEmail, time.Unix(d.AuthorTime, 0).Format(time.RFC1123Z))
	for line := range strings.SplitSeq(d.Message, "\n") {
		_, _ = fmt.Fprintf(c.stdout, "    %s\n", line)
	}
	_, _ = fmt.Fprintln(c.stdout)
	tw := tabwriter.NewWriter(c.stdout, 0, 4, 2, ' ', 0)
	for _, f := range d.Files {
		counts := fmt.Sprintf("+%d -%d", f.Added, f.Deleted)
		if f.Binary {
			counts = "binary"
		}
		path := f.Path
		if f.OldPath != "" {
			path = f.OldPath + " → " + f.Path
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", f.Status, counts, path)
	}
	return tw.Flush()
}

func (c *cli) diff(args []string) error {
	fs := c.flags("diff", "-r REPO [flags] (COMMIT PATH | -staged PATH | -worktree PATH)")
	name := fs.String("t", "", "use the worktrees of `task`")
	repo := fs.String("r", "", "the `repo`")
	staged := fs.Bool("staged", false, "show the staged change of PATH")
	worktree := fs.Bool("worktree", false, "show the unstaged change of PATH")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	uncommitted := *staged || *worktree
	c.monoRepo(repo)
	switch {
	case *staged && *worktree:
		return c.usageError(fs, "-staged and -worktree exclude each other")
	case *repo == "":
		return c.usageError(fs, "name a repository with -r")
	case uncommitted && fs.NArg() != 1:
		return c.usageError(fs, "name one path")
	case !uncommitted && fs.NArg() != 2:
		return c.usageError(fs, "name a commit and a path")
	}
	t, err := c.repoTarget(*name, *repo)
	if err != nil {
		return err
	}
	var p patch.Patch
	var out any
	if uncommitted {
		if p, err = change.Diff(c.ctx, t.Dir, fs.Arg(0), *staged); err != nil {
			return err
		}
		out = changeDiff{Repo: t.Repo, Path: fs.Arg(0), Staged: *staged, Patch: p}
	} else {
		d, err := history.Diff(c.ctx, t.Repo, t.Dir, fs.Arg(0), fs.Arg(1))
		if err != nil {
			return err
		}
		p, out = d.Patch, d
	}
	if *asJSON {
		return c.printJSON(out)
	}
	switch {
	case p.Binary:
		_, _ = fmt.Fprintln(c.stdout, "binary file")
	case len(p.Lines) == 0:
		_, _ = fmt.Fprintln(c.stdout, "no text change")
	}
	for _, line := range p.Lines {
		_, _ = fmt.Fprintln(c.stdout, line)
	}
	if p.Truncated {
		_, _ = fmt.Fprintf(c.stdout, "… truncated at %d lines of %d bytes\n", patch.MaxLines, patch.MaxLineBytes)
	}
	return nil
}

// changeDiff is the JSON of ws diff -staged and -worktree.
type changeDiff struct {
	Repo   string `json:"repo"`
	Path   string `json:"path"`
	Staged bool   `json:"staged"`
	patch.Patch
}

// repoTarget is repo among the targets of the task named by name, the
// current task or the project.
func (c *cli) repoTarget(name, repo string) (ops.Target, error) {
	targets, err := c.targets(name)
	if err != nil {
		return ops.Target{}, err
	}
	return pick(targets, repo)
}

// monoRepo fills an empty -r in a monorepo project with its only
// repository. Elsewhere -r stays required; a failure to read the project
// shows up in the command itself.
func (c *cli) monoRepo(repo *string) {
	if *repo != "" {
		return
	}
	if p, _, err := task.Resolve(c.dir); err == nil && p.Mono() {
		*repo = p.Name()
	}
}

func pick(targets []ops.Target, repo string) (ops.Target, error) {
	for _, t := range targets {
		if t.Repo == repo {
			return t, nil
		}
	}
	return ops.Target{}, fmt.Errorf("no repository %q here", repo)
}

func (c *cli) printJSON(v any) error {
	enc := json.NewEncoder(c.stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("print JSON: %w", err)
	}
	return nil
}
