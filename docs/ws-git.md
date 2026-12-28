# The ws-git mod

**English** | [Русский](ws-git.ru.md)

A Herdr mod on top of the [`ws`](../ws/README.md) CLI. `ws` does all the work; the mod shows it.
A `ws` project is a monorepo (the project folder is its only repository) or a multi-repo
(a clone of each repository in its own subfolder). A task is a branch with the task's name and a worktree
in `<project>.tasks/<task>/`: in a monorepo it is the worktree itself, in a multi-repo a folder with the
worktrees of all repositories.

The mod used to be called `multirepo`: if a `multirepo` folder is left in `~/.config/herdr-app/mods/`, delete it.

- **Repos button** between Files and [Bots](bots.md) in the tab row. Shows and hides the Repos panel.
  Herdr remembers the open panel for each space. While viewing a bot tab, Repos keeps the space's folder and machine.
- **Repos panel** in the panel stack on the right. Shows `ws status` of the project or task of the focused
  terminal. In a space on another machine every read and action of the panel and of its diff tabs runs `ws` on
  that machine, and the header names it. Labels: `no commits` — the repository has no commits yet; this is a state, not an error (tasks wait
  for the first one: commit on the repository screen or "Empty first commit" in Repositories…); `local` — no
  origin (fetch, pull and push skip it; add one on the Branches tab); `no base` — no base (for example,
  `origin/HEAD` is not set). Follows the disk while shown: a change in a
  worktree, a commit, a fetch or a switch made in a terminal shows within about a second, on the repository screen and
  in History too. On another machine it refreshes every 10 seconds. Buttons History, Fetch, Pull, Push; in the
  header Refresh, Open task… and, in a task, Remove task…. A click on a repository opens its screen; the terminal
  button in the row opens a terminal in its folder.
  - `↓2` means the current branch lacks two commits from its upstream. `base ↓3` counts missing commits
    from the base separately. When the base is the upstream, only `↓` appears. Hover to see the branch name.
  - **Fetch** updates the local references to remote branches. **History → Incoming** lists each missing commit
    once and refreshes when Fetch finishes, even if you opened it during the fetch.
- **Repository screen** (`repo.js`), tabs:
  - Changes: Staged / Changes / Conflicts, stage and unstage one file or all, discard with confirmation
    (lists the files; untracked files are deleted), commit of the staged changes. A click on a file opens its
    diff in a tab (see below). The message is multi-line (grows from 3 to 10 lines), ⌘↵ commits. Under the field:
    the subject length (git does not limit it) and a warning when the second line is not empty.
    **✦ Generate** runs `ws message`: the project's commit agent writes a message from the staged diff in the
    style of the repository's history; the text you typed is its hint. The result replaces the field, Undo
    brings back the previous text, Cancel stops waiting. Only the Commit button commits.
    The button is off until an agent can write: the project's commit agent, its task agent or the default agent
    of Agents settings. Its tooltip says what to choose and where. After changing `.ws.json` in a terminal, press ↻.
  - History: history with a branch graph; Task / All / Incoming, an All branches checkbox.
  - Branches: the **Origin** block — its URL or "None"; Change… / Add origin… (`ws repo origin`): git checks the
    URL first (`ls-remote`), `.ws.json` records it for new clones, all tasks use it at once.
    Below: local and remote branches, Switch in the main clones. A task has no switch: a task is one branch
    in all repositories.
  - Tags: a new annotated tag on HEAD or on a commit (Tag this commit… in a commit), Push,
    delete with confirmation and an "also on origin" checkbox.
- **Commit history** (`history.js`) right in the panel, without a terminal. The data comes from `ws log`,
  `ws show` and `ws diff`.
  - List: one repository (the History tab of the repository screen) or all repositories in one timeline by
    commit time (the History button). Tabs Task (commits over the base, only in a task), All, Incoming (what
    upstream or the base has and HEAD lacks). `↑` marks a commit that `ws push` will send. 100 commits at a
    time, then Load more.
  - Commit: author, date, message, files with `+/−`. A merge is compared with its first parent.
  - A click on a commit's file opens its diff in a tab.
- **Diff tab** (`difftab.js`): a file's diff opens in a Herdr tab of the current space, not in the narrow panel.
  The diff has line numbers, at most 1500 lines and 4000 bytes per line. The pane title is `repo/path`, the tab
  name is the file and the side: `(staged)`, `(unstaged)` or a short commit hash. A space has one diff tab, like
  the preview in VS Code: the next diff replaces its content, a diff that is already open is only selected. The
  diff reloads when its file or the index changes on disk (on this computer), on ↻, after stage, unstage, discard
  and commit in the panel, and when the tab is shown again.
  While a tab without a terminal (a diff, an editor file) of the same space has the focus, the Repos panel keeps
  the previous project and does not reset its screen.
- **Palette**: "ws: New task…", "ws: Open task…", "ws: Repos panel", "ws: Commit history", "ws: New space…",
  "ws: Repositories…".
- **New task dialog** (`task.js`): **+** in the tab row, the project space menu, "ws: New task…".
  Task name, Branch from (`ws up --base`; empty — origin's default branch) and what to start in the task's
  space: Terminal or an agent. Choose an installed agent enabled in Agents settings. Registered agents
  need the `task` role in `ws agent ls -json`. Other Herdr commands start as is.
  The dialog selects the project's agent (`agents.task`) with its model and effort, or the default agent
  if the project has none. If the chosen agent is unavailable, the dialog explains why and selects Terminal.
  For agents with model and effort settings, `ws agent argv` applies your overrides for this task.
  Use Open task for an existing task. After `ws up`
  the task's space opens, with the agent in its first tab, as in Orca and Conductor. A failed `setup` keeps the
  worktree: the space opens and the dialog shows the error.
- **New space dialog** (`space.js`): **+** in Spaces and "ws: New space…". The folder field holds the current
  space's folder (Enter accepts it). When Herdr reaches other machines, a row of machines picks where the space
  goes; another machine's folder starts at its home. Browse… opens the system folder picker here, and on another
  machine lists its folders below the field (`herdr-tools fs ls`, git checkouts and ws projects marked): a click
  goes into a folder. "Open without ws" makes another machine's folder absolute there first.
  `ws init -dry-run` looks at the folder, and the next step depends on what is in it:
  - a git clone (the top of a main checkout, not a linked worktree and not a submodule) — the "monorepo
    project" step: `setup` (proposed from the lock file) and the git-ignored `.env` files the worktrees get
    copies of;
  - a folder with git clones and no `.ws.json` — the "multi-repo project" step: which clones join the project,
    the `setup` and `.env` copies of each, what tasks get as links (`link`) and as copies (`copy`);
  - a folder without git, or one that does not exist — the "New project" step: Monorepo (`git init` or a clone
    by URL into the folder itself) or Multi-repo (clones by URL and new empty repositories). The "empty first
    commit" checkbox is on: tasks branch from a commit. It runs `ws init -create`; on failure everything done
    is removed.
  "Create project" runs `ws init` and shows the **Agents** step: agent, model and effort for New tasks and for Commit
  messages, as in Repositories. Save and open writes them (`ws repo agents`), Skip opens the space without them.
  A project or a task opens at once if an agent can write its commit messages, else after the same step. A clone that
  cannot become a project (a folder inside a clone, a linked worktree) opens at once. The space menu item "Make ws project…"
  opens the same steps without a new space.
- **Repositories dialog** (`compose.js`): the pencil next to a project in Spaces, the "Repositories…" menu item
  or "ws: Repositories…". The project's repositories (`ws repo ls`): the clone's origin (for a missing clone,
  the URL from `.ws.json`), editing of origin and setup (pencil; a new origin runs `ws repo origin`, then
  `ws repo set`), copies, tasks with their worktrees, removal. Clones in the folder outside the project — Add.
  Clone by URL. Create — a new empty repository with a first commit (`ws repo new -first-commit`). A repository
  without commits is marked "no commits yet" with an "Empty first commit" button (`ws repo first-commit`); it does
  not go to Problems. `ws check` findings with a fix button (`ws fix`) and Fix all; findings without a fix are
  marked "Solve it by hand". In a monorepo only setup: the set of repositories does not change.
  The **Agents** section holds the project's settings (`agents` in `.ws.json`, `ws repo agents`): agent, model
  and effort for New tasks and for Commit messages. If the task agent lacks the `commit` role,
  choose a separate agent for Commit messages. The dialog explains unavailable roles.
  Here and in **New task**, `ws agent models` asks Codex, Claude Code or Pi in the project root on the project's
  machine, including over SSH. Search by name or ID. For an unlisted ID, type it and select **Use “…”**,
  even if the list failed to load. With **Model** set to **Agent default**, **Effort** offers the levels of
  the current model when known. Choosing a level alone leaves the model up to the agent at launch.
  A saved value missing from the list stays in use until you change it.
  Pi uses `provider/id` for the model and `--thinking` for effort. If the list is empty, sign in with
  `/login` in Pi on that machine and retry. Pi may silently choose another level if yours is unavailable.
  Changing the model clears effort. Switching agents clears both fields, except when you return to the
  project's agent in **New task**, which restores its saved model and effort. In **Repositories**, use
  **Reset** to restore the saved profiles.
  **Save agents** appears after an edit and writes only the profiles you changed.
- **Removing a repository from the project**: `ws repo rm -dry-run` shows the tasks with its worktree. If there
  are any, the dialog asks: keep the worktrees until the tasks are removed, or remove them now; you cannot remove
  without an answer. The "Also move the folder to the Trash" checkbox is off by default. Problems (changes,
  unpushed commits, stash, kept worktrees) block the button and are listed.
- After a project changes, the dialogs write shared `ws.compose.at`: the sidebar reads `ws where` and `ws check`
  again.
- **Open task dialog**: the project's tasks (`ws ls`) and a name field. Runs `ws up` and opens the task's space,
  or switches to it when it is already open. `ws` runs on the space's machine (`props.machine`).
- **Machine dialogs**: Log in and Update (`login.js`, `update.js`) open from a machine in the sidebar; see
  [the sidebar](sidebar.md#how-it-works). "Unlock the SSH key" (`unlock.js`) opens when git on another machine
  waits for a key's passphrase (`herdr-tools unlock -on`); after the unlock the panel repeats the run.
- **`dialogs.js`** — the specs of the mod's dialogs (New space, Repositories, New task, Open task, Log in,
  Update) and `wsPlace`: the space's project from shared `ws.spaces`. Its only import is `contracts.js`:
  `sheet-side-ws` and `new-menu-ws` get a copy of both.
- **Removing a task**: `×` next to a task in the dialog or Remove task… in the panel. First `ws rm --dry-run`
  shows which worktrees go away, which spaces close and what would be lost (changes, untracked files, unpushed
  commits). Then the Remove anyway button (`--force`). Problems that `--force` does not lift (someone else's
  folder, a locked worktree) block the removal. A checkbox deletes branches already merged into the base. After
  the removal the spaces in the task's folder close.

## Install

Installed with the whole environment: see [README](../README.md#install). `ui.js`, `catalog.js`, `dialogs.js`,
`contracts.js` and the other files listed for `ws-git` in [`shared/manifest.json`](../shared/manifest.json) are
copies from `shared/`: edit them there, then run `make sync-shared`.

The button and the panel need blocks in the layout. The `herdr-ws` layout is in [`layouts/`](../layouts/herdr-ws.json).
It is a clone of `main` with these changes:

- the `tabs` row is wrapped in a `tabs-row` row with a `ws-button` block on the right:
  `{"mod": "ws-git", "props": {"view": "button"}}`. The mod sets the block's width itself (`layout.resize`):
  the width of the Repos button plus a 4 px gap before Bots. The Bots block leaves 12 px to the window edge.
- the `panel-body` stack gets the block `{"id": "ws-git", "content": {"mod": "ws-git", "props": {"view": "panel"}}}`;
- the built-in Changes panel is removed from the stack: the repository screen stages and commits;
- the sidebar is the [`sheet-side-ws`](sidebar.md) mod: spaces grouped by ws project.

`sheet-tabs` draws the panel buttons in the tab row from shared `workspace.panels`. The mod keeps this list
equal to the panels of the `panel-body` stack plus its own, so the buttons of a removed panel disappear.

The panel's spacing is the same as in Files and Changes: a 32 px header, text 14 px from the edge, row
highlight at 6 px, fields and confirmations at 10 px (the `EDGE`, `LIST`, `ROW`, `BOX` constants in `ui.js`).

Turn it on: `herdr-app do layout.switch --name herdr-ws`.
