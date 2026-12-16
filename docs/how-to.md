# How-to guides

**English** | [Русский](how-to.ru.md)

Short recipes for common jobs in Herdr and the terminal. Run `ws` commands in the project root or a task
folder, or use `-C DIR` elsewhere. Flags go before the arguments. For the first steps, see
[Getting started](getting-started.md).

- [Share the project config with your team](#share-the-project-config-with-your-team)
- [Set up a teammate's copy of a multi-repo project](#set-up-a-teammates-copy-of-a-multi-repo-project)
- [Add a repository to a project](#add-a-repository-to-a-project)
- [Remove a repository from a project](#remove-a-repository-from-a-project)
- [Change a repository's setup or copied files](#change-a-repositorys-setup-or-copied-files)
- [Add or change origin](#add-or-change-origin)
- [Branch a task from another branch](#branch-a-task-from-another-branch)
- [Reopen a task](#reopen-a-task)
- [Set the project's agents from a terminal](#set-the-projects-agents-from-a-terminal)
- [Watch a pull request](#watch-a-pull-request)
- [Repair a project after a move](#repair-a-project-after-a-move)
- [Work on another machine](#work-on-another-machine)
- [Install a language server](#install-a-language-server)
- [Show Mermaid diagrams in Markdown](#show-mermaid-diagrams-in-markdown)

## Share the project config with your team

**Monorepo.** `ws` hides `.ws.json` through `.git/info/exclude`, so it stays out of commits. To share it:

1. Remove the `/.ws.json` line from `.git/info/exclude` of the main clone.
2. Commit `.ws.json`.

Teammates who clone the repository get the same `setup`, copied files and agents.

**Multi-repo.** The project root is not a repository. Keep `.ws.json` where the team keeps shared files (a wiki,
a tools repository) and give it to teammates; see the next guide.

## Set up a teammate's copy of a multi-repo project

1. Create an empty folder and put the shared `.ws.json` in it.
2. Open it in Herdr. The sidebar shows the project with `⚠ N`: a `missing-clone` finding for each repository.
3. Click the pencil, then **Fix all**. `ws` clones each repository from its `url`.

From a terminal:

```sh
mkdir ~/Work/shop && cp shop.ws.json ~/Work/shop/.ws.json
ws -C ~/Work/shop check
ws -C ~/Work/shop fix -all
```

## Add a repository to a project

In a multi-repo project, open **Repositories** (the pencil next to the project) and pick one:

- **Add** — a clone that is already in the project folder;
- **Clone** — a clone by URL into the project folder;
- **Create** — a new empty repository with a first commit.

```sh
ws repo add tools                          # a clone already in the root
ws repo clone git@github.com:acme/web.git  # clone and add
ws repo new -first-commit tools            # new empty repository
```

Existing tasks do not get the new repository at once: `ws check` reports them as `incomplete`. Fix the finding,
or run `ws up TASK`, to add the worktree to a task.

A monorepo has one repository: its project root.

## Remove a repository from a project

In **Repositories**, click the remove button of the repository. If tasks have its worktree, choose whether they
keep it until they are removed or lose it now. Tick "Also move the folder to the Trash" to delete the clone too.

```sh
ws repo rm -dry-run tools          # what would happen
ws repo rm -tasks keep tools       # tasks keep their worktrees; ws check shows them as retired
ws repo rm -tasks remove -trash tools
```

`ws` refuses while something would be lost: changes, unpushed commits, a stash.

## Change a repository's setup or copied files

In **Repositories**, click the pencil of the repository and edit **setup** and the copied files.

```sh
ws repo set -setup '["pnpm","install","--frozen-lockfile"]' -copy '[".env",".env.local"]' web
ws repo set -setup '[]' web        # no setup
```

Existing tasks keep their old setup: `ws check` reports `setup-changed`, and its fix runs the new `setup` in them.

## Add or change origin

On the repository's **Branches** tab, click **Change…** (or **Add origin…** for a local repository).

```sh
ws repo origin web git@github.com:acme/web.git
```

`ws` checks that the URL answers first, writes it to `.ws.json`, and all tasks use the new origin at once.

## Branch a task from another branch

In the **New task** dialog, put the branch in **Branch from**, for example `release/2.4` or `origin/feature-x`.

```sh
ws up --base release/2.4 PRJ-43
```

## Reopen a task

After a Herdr restart or after closing its space: **Open task…** in the project space menu, the **+** menu or the
Repos panel header. It lists the project's tasks; picking one opens its space, or switches to it when it is open.

```sh
ws ls          # the project's tasks
ws up PRJ-42   # check the task and add what it lacks
```

## Set the project's agents from a terminal

```sh
ws agent ls -json                                                 # roles, unavailable roles and modelFlags
ws agent models -agent claude                                     # models and their effort levels
ws repo agents -task '{"agent":"claude","model":"opus","effort":"high"}'
ws repo agents -commit '{"agent":"codex","model":"","effort":"low"}'
ws repo agents -commit null                                       # no commit profile
```

Choose an agent with the `task` role for new tasks and one with `commit` for commit messages.
Without a commit profile, `ws message` uses the task agent and model and lets the agent choose the effort.
If that agent lacks `commit`, set a separate commit profile. Without either profile, the panel passes
the default agent. For Pi, run `ws agent models -agent pi` and use the full `provider/id` as the model.

## Watch a pull request

With [a bot set up](bots.md#create-your-first-bot) and `gh` signed in, ask in Home Chat
“Watch acme/api#87 for item #1 for two hours. Put the item in Waiting and tell me how the checks end.”
To add just the one-time rule yourself, replace `scout`, `1` and the PR with your own values.

```sh
herdr-bots item list -bot scout
herdr-bots automations watch-pr -bot scout -item 1 -for 2h 'acme/api#87'
```

The command prints the rule ID. Linking a rule leaves the item's status alone. Look for the result
in **Inbox** and on the item. Omit `-item 1` to watch without an item, or `-for 2h` to wait without a deadline.

## Repair a project after a move

You moved `~/Work/shop` to `~/Projects/shop`, or renamed a clone. The tasks still point at the old places.

1. Open the new folder in Herdr. The sidebar shows `⚠ N` next to the project.
2. Click the pencil and then **Fix all**: `moved-project` records the new root, and `git worktree repair` fixes
   git's records.

```sh
ws check
ws fix -all
```

Move the task folders (`shop.tasks/`) together with the project.

## Work on another machine

Open a space on a machine from `hc machine ls`. The mods install the release in use here there: the archive is
checked by SHA-256 here and there and sent through `hc`. They run it there by its version, beside the releases of
other computers that use the machine. To install, check or remove by hand:

```sh
herdr-tools install -on build-box
herdr-tools doctor -on build-box
herdr-tools uninstall -on build-box -version 0.6.0   # one release no one uses
```

On Linux the machine needs its own git (`apt install git`): the release brings git to a Mac only.

`ws`, the Repos panel, the editor, the tree, search and the language servers work on that machine. The language
servers run there and are reached through a port forwarded on hc's ssh connection; a machine reached with `--via`
has none.

## Install a language server

Open a file of the language. If its server is missing, the status bar shows **LSP: install …**: click it. Or run
"Code: Install Language Server" from the palette, or:

```sh
herdr-tools lsp ls                 # the packages and whether they are installed
herdr-tools lsp install gopls
```

Node comes with the first package. To add a server that is not in the list, see
[lspd/README.md](../lspd/README.md#a-new-server).

## Show Mermaid diagrams in Markdown

Open a Markdown file with a ` ```mermaid ` block. The preview shows the diagram once its renderer is installed:
click **Install merman** under the block, or run:

```sh
herdr-tools lsp install merman
```

The renderer is a standalone package: it does not bring Node. To check a diagram from a terminal:
`herdr-tools diagram -appearance dark 'flowchart LR; A-->B' > a.svg`.

A large diagram is small in the page. Point at it and click **Full Screen** (or double-click it) to zoom and move
around it, or **Open in Browser** to read and search its text. For wide diagrams and tables, switch the preview to
the pane's full width with the toolbar button or "Code: Toggle Markdown Full Width".
