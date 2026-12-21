# Concepts

**English** | [Русский](concepts.ru.md)

Why herdr-tools works the way it does. For the steps, see [Getting started](getting-started.md); for every
command and option, see the [ws reference](../ws/README.md). Terms are in the [glossary](glossary.md).

## Mods show, CLIs do

herdr-tools has two halves. The **mods** run inside Herdr and draw the sidebar, the panels, the dialogs and the
editor. The **CLIs** (`ws`, `herdr-agents`, `herdr-bots`, `herdr-tools`) handle git, files and the network. A mod never
changes a repository itself: it runs `ws` and shows the JSON it prints.

This split has three effects:

- People and agents can also manage projects from a terminal. `ws up`, `ws status`,
  `ws commit` work the same with or without Herdr.
- A space on another machine works the same: the mod runs the CLI there through `hc`.
- The mods and the CLIs must agree on the commands and their JSON. That agreement is the **API** number. A mod
  that finds a CLI with another API installs the release it was made for.

## Projects

A `ws` project is a folder with a `.ws.json` file. It comes in two kinds:

- **Monorepo:** the folder is the main checkout of one repository.
- **Multi-repo:** the folder is not a git repository; it holds clones of several repositories side by side.
  `.ws.json` lists which clones belong to the project.

`.ws.json` is the **wanted** state: which repositories, their origin URLs, what a new task needs (`setup`,
files to copy or link) and which agents to use. `ws init` writes it from what it finds in the folder, and the
Repositories dialog edits it.

## Tasks

A task is one piece of work across the whole project: a branch with the task's name in **every** repository,
checked out in its own folder, `<project>.tasks/<task>/`.

```
~/Work/shop/                 project root: clones of api, web, .ws.json
~/Work/shop.tasks/PRJ-42/    task root: worktrees of api and web on branch PRJ-42
```

### Why a worktree per task

A git worktree is a second checkout of the same repository that shares its history. Giving each task its own
worktree means:

- **Agents run in parallel safely.** Two agents never edit the same files or fight over the current branch.
- **No stash and no switch.** Your main checkout stays as it is; the task's changes stay in the task's folder.
- **The task is ready to build.** `setup` installs dependencies in each new worktree, ignored files such as
  `.env` are copied, and shared files such as `AGENTS.md` or `.claude` are linked.
- **Cross-repository work stays together.** A change in `api` and the matching change in `web` share one
  branch name, one folder and one space.

### Link and copy

A task gets the project's files in two ways:

- **link** — a symbolic link to the file in the project root. Use it for what all tasks share and nobody edits
  per task: agent instructions, skills.
- **copy** — the task's own copy. Use it for what tools change per task: `.env`, `go.work`.

### The base

A new task branches from the repository's default branch on origin (`origin/HEAD`), or from the ref you give
(`ws up --base`). The branch has no upstream until the first `ws push` creates it on origin. A repository
without origin uses the current branch of the main clone as the base. A repository without commits cannot have
tasks: branches of parallel tasks without a common commit could not be merged, so `ws` asks for a first commit.

### A task's space

Herdr works in spaces. A task gets its own space in the task root, with the project's task agent started in it.
The sidebar asks `ws where` which project and task each space is in, and groups them.

## Safe by default

`ws` refuses rather than guesses when work could be lost:

- `ws up` checks everything first and changes nothing on any problem; on failure it rolls back what it did.
- `ws rm` refuses while a worktree has changes, untracked files or unpushed commits, unless you force it after
  seeing the list.
- `ws repo rm` asks what to do with the tasks that hold the repository.
- `init -create` is all or nothing.

### Three layers and `ws check`

A project can drift: you move a folder, delete a clone, edit `.ws.json`, a `setup` fails. `ws check` compares
three layers:

1. **wanted** — `.ws.json`;
2. **recorded** — each task's `.ws-task.json`;
3. **actual** — the folders and `git worktree list`.

Each difference is a finding. A finding that can be repaired without losing work has a fix (`ws fix`); one that
would delete work has none and asks you to decide. The sidebar shows the count as `⚠ N`.

## Agents in a project

A project names two agent profiles in `.ws.json`:

- **task** — starts in the space of each new task;
- **commit** — writes commit messages (`ws message`, the **✦ Generate** button).

A cheap fast model is often enough for commit messages, while tasks may need a stronger one. `ws message` gives
the agent the staged diff, the last commit subjects and the repository's commit conventions, so the message
follows the history's style. The diff goes to that agent's provider. The agent runs without tools and without a
saved session; only the **Commit** button commits.

## Bots across spaces

A [bot](bots.md) belongs to you across projects. Its Home Chat, runs and files have a separate group
of tabs. Selecting one leaves your space, its machine and its tabs in place. The bot works locally,
even when the space is on another machine.

The `herdr-bots` daemon runs in an `hc` terminal. It watches local agent events, schedules work and
collects answers through hooks. The window reads its status. An item records the outcome you asked for,
progress and pending decisions, so a new chat can pick up the work. Memory holds longer-lived facts.
The bot and its reviewer have your permissions. Their changes to memory go into a private file history
that you can inspect and undo.

## The release and its checks

A Herdr gallery entry is files: layouts, mods, keys. The programs those mods need are not in the entry. So the
mods install them: on first start a mod finds the CLI missing and installs the release that its `release.js`
names.

The chain of trust:

1. The agent that adds the layout reads the mods' files, `release.js` among them.
2. `release.js` holds the version, the GitHub address and the SHA-256 of the release's `SHA256SUMS`.
3. The downloaded `SHA256SUMS` must have that hash; each archive must have its hash in `SHA256SUMS`.

So you get exactly the programs that the files you reviewed name. To update, you add newer files; to roll
back, older ones. The same release goes to other machines through `hc`, checked again there.

## Clones of shipped mods

The layout needs changes in three of Herdr's own mods: the sidebar, the tab row and the **+** menu. Editing
Herdr's copies would break other layouts and be lost on the next Herdr update. So the layout uses copies with
their own names:

- a **clone** is the shipped mod unchanged, with its `herdr` import pointed at a small shim. The shim replaces
  `run()` (space and tab navigation first leaves the bot area), `knownAgents()` (no turned-off agents, the default
  agent first), `openOverlay()` (opens the clones in place of the shipped mods) and `shared()`/`setShared()` (the
  mod's own keys move to the clone's);
- a **fork** is a clone that herdr-tools changes further.

All three are forks, including `sheet-tabs-ws` for the bot tab group.
After a Herdr update, `make sync-upstream` copies the clones again and merges Herdr's changes into the forks with
a three-way merge. Details: [docs/agents.md](agents.md#clones-of-shipped-mods).

## Language servers

One daemon per user (`lspd`) runs the language servers for all projects, so two editor tabs of one project share
one server. Node and each server are separate packages, installed the first time a file needs them, with the same
SHA-256 checks as the release. Another machine (ssh) runs its own daemon in a terminal of hc there, reached through a port forwarded on hc's ssh
connection (`herdr-tools lsp remote`); a machine reached with `--via` has none.
