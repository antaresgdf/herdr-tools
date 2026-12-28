# herdr-tools

**English** | [Русский](README.ru.md)

[![Release](https://img.shields.io/github/v/release/antaresgdf/herdr-tools)](https://github.com/antaresgdf/herdr-tools/releases)
[![Herdr](https://img.shields.io/badge/Herdr-0.1.21-blue)](https://herdr.dev)
[![License: MIT](https://img.shields.io/badge/license-MIT-green)](LICENSE)

An environment for [Herdr](https://herdr.dev) that turns it into a place to work on code with agents:
tasks that span several repositories, a code editor, a git panel, a sidebar grouped by project, agent
settings, plan limits and [bots](docs/bots.md). The repository is a Herdr gallery entry laid out like Herdr's home folder
(`layouts/`, `mods/`, `keys.json`, `RECIPE.md`, `preview.png`).

![herdr-tools](preview.png)

- [Features](#features)
- [A typical task](#a-typical-task)
- [Install](#install)
- [What the mods do outside the window](#what-the-mods-do-outside-the-window)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License](#license)

## Features

Herdr gives you spaces, tabs, terminals and agents. herdr-tools adds what you need around them to take a
task from a branch to a pushed commit without leaving the window.

### Tasks across repositories: `ws`

A `ws` task is a branch with the task's name and its own worktree in every repository of a project, plus
its own space with an agent in it. A project is a monorepo or a folder of clones (multi-repo).

- **One step instead of many.** The **New task** dialog (or `ws up TASK`) creates the branch and worktree in
  each repository, links shared files (`AGENTS.md`, `.claude`), copies ignored files (`.env`), runs `setup`
  (`npm ci`, `pnpm install`…), opens the task's space and starts the project's agent with its model and effort.
- **Parallel agents do not collide.** Each task has its own folder and branch, so two agents never edit the
  same checkout.
- **Safe to clean up.** **Remove task** first shows what would be lost: changes, untracked files, unpushed
  commits. It deletes only what holds no work.
- **The project heals itself.** `ws check` compares `.ws.json`, the tasks' records and the disk, and finds
  moved projects, missing clones, stale links, a changed `setup`. `ws fix` repairs each finding that loses no work.

Details: [ws CLI](ws/README.md), [ws-git mod](docs/ws-git.md).

### Sidebar grouped by project

The sidebar (`sheet-side-ws`) groups spaces by `ws` project, with each task under its project and the same
color for the whole project. A folded project shows how many spaces it hides and their most urgent agent
status. `⚠ N` next to a project counts the `ws check` findings. You see at a glance which agent works on
which task. A machine from `hc machine ls` shows **Log in** when it needs a login and **Update** when it is behind
this computer. Details: [docs/sidebar.md](docs/sidebar.md#how-it-works).

### Git without a terminal: the Repos panel

The **Repos** panel shows `ws status` of the focused space: every repository with its branch, ahead and
behind, changes. Fetch, Pull and Push act on all repositories at once.

- Stage, unstage, discard and commit per repository; a conflict list.
- **✦ Generate** asks the project's commit agent for a message in the style of the repository's history.
- History with a branch graph, for one repository or all of them in one timeline.
- Branches, origin, tags; a file's diff opens in a tab of the space, one diff tab per space.
- The **Repositories** dialog adds, clones, creates and removes repositories and fixes `ws check` findings.

You review what an agent did and commit it in the same window where the agent runs. Details:
[docs/ws-git.md](docs/ws-git.md).

### Code editor in Herdr tabs

The `code` mod opens each file as a Herdr tab beside the terminals and agents of the space.

- Files tree with git status colors, project search (ripgrep), Quick Open (⌘P) for files, lines and symbols.
- Language servers: go to definition, references, rename, problems. They install on demand, with a click.
- Markdown preview with Mermaid diagrams, and images.
- ⌘-click on `path:line:col` in a terminal opens the file at that line.
- When an agent changes a file you have open, a clean buffer reloads; edited text gets a diff to choose from.
- Unsaved text survives a closed tab or a restart (hot exit).

You read and fix an agent's code without switching to another editor. Details: [docs/code.md](docs/code.md).

### Agents, limits and activity

The `herdr-agents` mod configures agents and shows what they cost.

- **Agents settings:** which agents the **+** menu offers, the default agent, Herdr's skills
  (`herdr-app`, `herdr-core`) installed into each agent's skills folder.
- **Project agents** (`.ws.json`): an agent, model and effort for new tasks and another for commit messages.
- **Limits:** the session and weekly plan limits of the agents signed in on this computer (Claude Code, Codex,
  OpenCode Go and GLM Coding Plan in OpenCode) under the agent list, with the time each window resets.
- **Agent activity:** agents now, time per status today, tokens and estimated cost for 7, 30 and 90 days
  by day, model and project.
- **Sessions** lists local project chats and terminal sessions with Claude Code and Codex on connected machines.
  Return to a chat with its history, or continue a terminal session in its folder.

You see how much of the plan is left before you start one more agent. Details: [docs/agents.md](docs/agents.md).

### Bots

Open **Bots** beside **Files** and **Repos** to give Claude Code, Codex or Pi a lasting Home Chat, memory and
skills on this computer. Ask a bot to report on a schedule, respond to Herdr events or watch a pull request.
Answer questions in **Needs you** and review results and nightly memory changes in **Inbox**.
Without a bot, the **+** menu opens a [chat in a project folder](docs/bots.md#chat-in-a-project-folder) with Claude Code
or Codex. Its agent asks before it acts, until you choose **Full permissions** for the folder.
Start with a [template](docs/bots.md#templates), delegate coding to [workers](docs/bots.md#workers) or connect a [private Telegram chat](docs/bots.md#telegram).

**Bots run with your permissions, without a sandbox or per-action approvals.** Read the
[trust and first-run guide](docs/bots.md#before-you-start) before creating one.

### Installs itself, checked

The mods install the CLIs they need from a pinned GitHub release on first start and verify it by SHA-256.
macOS needs no Xcode or Command Line Tools: the release carries git. A space on another machine
(`hc machine ls`) gets the same release there.

## A typical task

Step by step, with every button: [Getting started](docs/getting-started.md).

1. **+** in Spaces → pick a folder → **Create project**. `ws` proposes `setup` and the `.env` files to copy.
2. **New task** → name `PRJ-42`, pick an agent. The task's space opens with the agent running in it.
3. While the agent works, its status shows in the sidebar; the limits stay in sight.
4. **Repos** → open a repository → review diffs in a tab, stage, **✦ Generate**, **Commit**, **Push**.
5. **Remove task** after the merge: worktrees and spaces go away, and, when you tick the box, merged branches too.

## Install

You need only [Herdr](https://herdr.dev) 0.1.21. On Linux you also need `git` and `curl` or `wget`
(`sudo apt install git curl` or `sudo dnf install git curl`).
On macOS you need neither Xcode nor Command Line Tools: `git` comes with herdr-tools when the system has none.
If macOS offers to install Command Line Tools before the install (this is how `/usr/bin/git` answers without
them), you can decline.

Copy this line and give it to an agent in Herdr (Claude Code, Codex):

```
Read ~/.config/herdr-app/AGENTS.md, then add this layout: herdr.dev/layouts/antaresgdf/herdr-tools
```

Until the entry is in the gallery, use `github.com/antaresgdf/herdr-tools` in place of the herdr.dev address.

The agent follows the Herdr gallery rules. It reads the files and warns that the mods use the network and run
programs. Then it copies the `herdr-ws` layout and the seven mods from `mods/` into `~/.config/herdr-app/`, checks
them (`herdr-app check`) and switches to the layout. Your previous layout stays: `ctrl-shift-l` switches back.

The editor and layout keys are in [keys.json](keys.json). If the agent did not merge them into yours,
ask it to “merge keys.json from that repository into mine”. It asks before replacing a key you already use.

From here the mods install the programs themselves. On first start they find a CLI missing and download the
release from [GitHub Releases](https://github.com/antaresgdf/herdr-tools/releases) that the mods' `release.js`
names. The downloaded `SHA256SUMS` must have the SHA-256 written in `release.js`, and the archive the hash in
`SHA256SUMS`. So the install gets exactly the programs that the files the agent read name. Herdr's
notifications report the progress.

If the install added `~/.local/bin` to `PATH`, a notification offers to restart Herdr (a button in the
notification): Herdr reads the login shell's `PATH` when it starts, and until it restarts its agents and
terminals do not see `ws`, `herdr-bots` and `git`.

### What gets installed

| Where | What |
|---|---|
| `${XDG_DATA_HOME:-~/.local/share}/herdr-tools/versions/<version>/` | the release includes `bin/` (`ws`, `herdr-agents`, `herdr-bots`, `herdr-tools`, `rg`), `lspd/` and, on macOS, `git/` and `bin/git` |
| `…/herdr-tools/current` | link to the release in use; the mods run the CLIs from here |
| `…/herdr-tools/lsp/` | Node, language servers and the diagram renderer, on demand (see below) |
| `~/.local/bin/ws`, `~/.local/bin/herdr-bots`, `~/.local/bin/herdr-tools` | links to the CLIs for the terminal |
| `~/.local/share/herdr-bots/` | [Bot homes and private data](docs/bots.md#data-and-removal), independent of `XDG_DATA_HOME` |
| `~/.local/bin/git` | only on a Mac without its own `git` (no Command Line Tools): link to the release's `git` |
| login shell profile: `~/.zprofile` (zsh); the first of `~/.bash_profile`, `~/.bash_login`, `~/.profile` (bash); `~/.profile` (others) | only when the login shell's `PATH` lacks `~/.local/bin` (or has it after `/usr/bin` when `git` is installed): three lines marked `# herdr-tools`. fish is not edited: the install prints what to run (`fish_add_path`) |

The macOS `git` is the portable [dugite-native](https://github.com/desktop/dugite-native) build from GitHub
Desktop (git 2.56.1 and git-lfs) without Git Credential Manager. It stores no HTTPS passwords: use SSH
addresses or `gh auth setup-git`. If a system `git` appears later, the next install removes the link.
The installer refuses when `~/.local/bin` already holds someone else's file with the same name.

### Other machines

When a space is open on a machine from `hc machine ls`, or when Herdr reaches it and plan limits are on or the
Activity tab reads tokens (both are read there too), the mods install the release in use here there: the
archive for its platform travels in parts through `hc exec` and is checked there against `SHA256SUMS`. The mods
run that release there by its version, so computers with other releases can use the same machine: a release sent
from another computer goes in beside the others and leaves a newer one in use for that machine's own shell, and a
release no mod has asked for in 30 days goes at the next install. By hand: `herdr-tools install -on <machine>`, `herdr-tools doctor -on <machine>`,
`herdr-tools uninstall -on <machine> [-version V]`.

**Update** under a machine in the sidebar brings it up to this computer. It updates Herdr core, the release in use
here, the mods and layout of the Herdr window there, and the agents you choose. The sidebar checks each
connected machine every hour. Right-click the machine for **Check for updates…**. A part that is newer there stays.
Old mods go to a backup there first. By hand: `herdr-tools update -check -on <machine>` and
`herdr-tools update -on <machine> -step core|tools|mods|claude|codex`. `make install` builds the release for the
platforms of your machines, so they must be connected.

### Update and uninstall

Update: ask the agent to add the layout again and replace the old files. The new mods name a new release and
install it themselves. Roll back the same way, with the previous version's files from the repository's history:
the mods install the release their `release.js` names.

**On an existing installation, merge the new `layout:herdr-ws` bindings yourself** from
[keys.json](keys.json) into `~/.config/herdr-app/keys.json`. Keep `cmd-w` set to `code.close` in
`mod:code`. **Without the new bindings, ⌘W in the bot area closes the hidden space tab.**
See [Home Chat and tabs](docs/bots.md#home-chat-and-tabs) for the shortcuts.

```sh
herdr-tools doctor      # release, CLIs and their API, git, links, login shell PATH, LSP packages
herdr-tools uninstall   # links, profile lines, herdr-tools data folder
```

Uninstall in this order. First switch the layout (`ctrl-shift-l`) and remove the `herdr-ws` layout and the mods
from `~/.config/herdr-app/`, as for any gallery entry. Then run `herdr-tools uninstall`. If you start with
`uninstall`, the remaining mods install the release again on their next start. Uninstall stops the Bots
daemon and prints the bot data path. Bot data, chats and other bot terminals stay. To delete a bot,
use [Delete bot…](docs/bots.md#data-and-removal) before uninstalling.

### Language servers and diagrams on demand

The `lspd` daemon comes in the release; Node (≈45 MB) and each server are separate packages. When the editor
shows a file whose server is missing, the status bar shows **LSP: install …**: a click installs the package
(and Node, if it is not there yet) from the same source as the release, with a SHA-256 check.
The Mermaid renderer for the Markdown preview, [merman](https://github.com/Latias94/merman) (≈28 MB), is a
package of its own without Node: **Install merman** under a diagram installs it.
List: `herdr-tools lsp ls`.

## What the mods do outside the window

See [SECURITY.md](SECURITY.md) for file and network access and [Bots](docs/bots.md#before-you-start)
for the permissions you give a bot.

- They run programs: `git`, `sh`, `hc`, `open` (macOS) or `xdg-open` (Linux) and the release's CLIs. Installing
  the release also runs `curl` or `wget`, `tar`, `shasum` or `sha256sum`; the macOS Trash runs `osascript`.
- Pasting an image into a [bot or project chat](docs/bots.md#write-to-the-bot) runs `osascript` on macOS,
  `wl-paste` on Wayland or `xclip` on X11.
- `herdr-agents` reads the Claude Code sign-in (Keychain on macOS, `~/.claude/.credentials.json` on Linux),
  the Codex sign-in (`~/.codex/auth.json`) and OpenCode's sign-ins (`opencode.db`) and with these tokens asks
  `api.anthropic.com`, `chatgpt.com`, `opencode.ai`, `api.z.ai` and `open.bigmodel.cn` for the plan limits. When Claude
  access expires, it starts Claude Code to renew access and read limits without a chat message.
  It reads model prices from `raw.githubusercontent.com` (LiteLLM).
  Details: [docs/agents.md](docs/agents.md).
- With the switch under **Agent activity → Sessions** on, `herdr-agents` adds one `SessionStart` hook to
  `~/.claude/settings.json` or `~/.codex/hooks.json`. Codex notes its trust in `~/.codex/config.toml`.
- `ws message` (the **✦ Generate** button) sends the staged diff to the provider of the commit agent.
- The layout starts `herdr-bots` in a local `hc` terminal. Bots can run agents and shell commands,
  check plan limits and use `gh` to watch PRs. Conversations are logged in plain text.
- They install the herdr-tools release from GitHub when a CLI is missing or has another API (`shared/env.js`),
  and write to `~/.local/bin` and, when needed, the login shell profile (see [What gets installed](#what-gets-installed)).
- `herdr-tools lsp install` downloads packages from the release's source.

## Documentation

| Page | Kind | What it covers |
|---|---|---|
| [Getting started](docs/getting-started.md) | tutorial | first project, first task, first commit |
| [How-to guides](docs/how-to.md) | how-to | share the config, add repositories, change origin, remote machines, project agents, repair |
| [Troubleshooting](docs/troubleshooting.md) | how-to | `herdr-tools doctor`, PATH, tasks that refuse, Update on a machine, limits, language servers |
| [Concepts](docs/concepts.md) | explanation | projects and tasks, why a worktree per task, `ws check`, the release and its checks, clones of shipped mods |
| [Bots](docs/bots.md) | guide | `herdr-bots` panel and CLI, trust, chats, automations, items, Inbox, memory and Undo |
| [ws/README.md](ws/README.md) | reference | `ws` commands, `.ws.json` and `ws check` findings, plus the `herdr-agents`, `herdr-bots` and `herdr-tools` CLIs |
| [docs/ws-git.md](docs/ws-git.md) | reference | `ws-git` mod: Repos panel, history, diff tabs, New task, New space, Repositories |
| [docs/sidebar.md](docs/sidebar.md) | reference | `sheet-side-ws` mod: spaces grouped by project |
| [docs/code.md](docs/code.md) | reference | `code` mod: editor, Files panel, search, keys, limits |
| [docs/agents.md](docs/agents.md) | reference | `herdr-agents` mod: Agents settings, limits, activity; the **+** menu; clones of shipped mods |
| [lspd/README.md](lspd/README.md), [lspd/PROTOCOL.md](lspd/PROTOCOL.md) | reference | language-server daemon and its protocol |
| [Glossary](docs/glossary.md) | reference | terms, in English and Russian |
| [RECIPE.md](RECIPE.md) | gallery | the gallery entry for an agent: what the layout shows and how to check it |
| [CHANGELOG.md](CHANGELOG.md), [SECURITY.md](SECURITY.md) | project | changes per release; what the mods access and how to report a vulnerability |

Every page has a Russian translation next to it (`*.ru.md`), except `RECIPE.md`, `CHANGELOG.md` and the glossary,
which holds both languages. The English page is the source of truth.

## Contributing

Build, tests, the repository layout and the release process are in [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE). The releases contain third-party programs under their own licenses: ripgrep (MIT or Unlicense),
Node (MIT), `libatomic` from Debian (GPL with the GCC runtime library exception) and, on macOS, git (GPL-2.0)
from dugite-native: the release's `git/README` says where to get its sources.
