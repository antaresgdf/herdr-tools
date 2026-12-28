# Herdr + ws

Herdr as a place to work on code with agents: a sidebar that groups spaces by
`ws` project and task, a code editor whose files open as Herdr tabs beside the
terminals and agents, a Repos panel that stages, commits and shows history and
diffs without a terminal, plan limits and token use, and local Claude Code and
Codex [bots](docs/bots.md) with memory and automations.
A `ws` task is a branch with its own worktree in every repository of a project,
and its own space with an agent in it.

![Herdr + ws](preview.png)

## What you see

- **Sidebar, left, 268px** (`sheet-side-ws`, a fork of Herdr's `sheet-side`):
  the top bar (46px), then Spaces grouped by ws project, each project's tasks
  under it with a branch mark, and Agents below; under them a 60px strip of
  plan limits (`herdr-agents`, view `usage`) and the 32px footer. A machine
  from `hc machine ls` shows **Log in** when it needs a login and **Update**
  when it is behind this computer.
- **Tab row, 46px** with space tabs (`sheet-tabs-ws`, a fork of `sheet-tabs`),
  a separate group of bot tabs, then **Files**, **Repos** and **Bots**.
- **The sheet** shows the active space tab's panes or a bot terminal or file.
  The buttons toggle a 368px panel column on the right.
- **Files panel:** Files (tree with git status colors), Search (ripgrep),
  Problems and References from language servers.
- **Editor tabs:** each open file is a Herdr tab with the `code` mod as its only
  pane: syntax colors, find and replace, Quick Open (⌘P), go to definition,
  references, rename, Markdown preview, images.
- **Repos panel:** `ws status` of the focused space's project or task: each
  repository with branch, ahead and behind, changes; Fetch, Pull, Push, History.
  A repository opens on Changes (stage, discard, commit, a generated commit
  message), History with its graph, Branches, Tags. A file's diff opens in a tab
  of the space, one diff tab per space.
- **Bots panel** with Home Chat, items, questions in Needs you and results in
  Inbox. A bot can work on a schedule, on Herdr events or when a PR needs attention.
- **Dialogs** include New task, Open task, New space, Repositories (add, clone,
  remove, check and fix a project), Agents settings, New bot and Bots settings.

## How it behaves

- Agent status (working, blocked, done, idle) shows in the sidebar's Agents list
  and on tabs as in Herdr's own layout.
- The first time a mod runs a CLI and finds it missing (or of another API), it
  installs the herdr-tools release named in its `release.js` from this
  repository's GitHub Releases, after checking SHA256SUMS against the SHA-256
  written there; Herdr's notifications say so. On a Mac without git of its own it
  links the release's git into `~/.local/bin`, and it puts `~/.local/bin` in the
  login shell's PATH (three marked lines in `~/.zprofile` or `~/.profile`) when
  that PATH lacks it; a notification then offers to restart Herdr.
- A space on another machine (`hc machine ls`) gets the same release there
  through `herdr-tools install -on`.
- The Repos panel refreshes every 10 seconds while shown; it keeps what it shows
  while a tab without a terminal (a file, a diff) has the keyboard.
- The layout starts a local Bots daemon in an `hc` terminal. Bot tabs leave the
  space and its Files and Repos context in place. Closing a bot tab leaves the
  terminal running except for the temporary **Connect…** terminal.
  Nightly memory reviews appear in Inbox with Diff and Undo
  when files change.

## Built from

- Layout `layouts/herdr-ws.json`, a clone of Herdr's `main`: root row of
  `sidebar` and `work`. Below `tabs-row`, `main-stack` switches between `main`
  and `bot-area`. The `panel-body` stack holds `code`, `ws-git` and `bots`.
- The seven mods are `code`, `ws-git`, `herdr-agents`, `herdr-bots`,
  `sheet-side-ws`, `sheet-tabs-ws` and `new-menu-ws`. The shipped `sheet-pane`
  draws pane headers. Shared modules are copies of `shared/` with the header
  `// Generated from shared/…`.
- The mods run the herdr-tools release (`ws`, `herdr-agents`, `herdr-bots`,
  `herdr-tools`, `rg`, the language-server daemon on Node), `git`, `sh`, `hc`,
  `open` or `xdg-open`. `herdr-agents` reads the Claude Code, Codex and OpenCode
  sign-ins to ask `api.anthropic.com`, `chatgpt.com`, `opencode.ai`, `api.z.ai`
  and `open.bigmodel.cn` for plan limits, and model prices from
  `raw.githubusercontent.com`. When Claude access expires, it starts Claude Code
  to renew access and check limits without sending a chat message.
- Pasting images in bot and project chats uses `osascript` on macOS, `wl-paste`
  (from `wl-clipboard`) on Wayland or `xclip` on X11.
- [keys.json](keys.json) holds [editor keys](docs/code.md#keys-in-the-editor)
  (`mod:code`), three global keys (⇧⌘E, ⇧⌘F, ⇧⌘M) and the [layout keys](docs/bots.md#home-chat-and-tabs)
  (`layout:herdr-ws`) for ⌘W, ⌘T, ⌘N, ⌃Tab, ⌃⇧Tab, ⇧⌘[ / ⇧⌘], ⌥⌘[ / ⌥⌘],
  ⌘[ / ⌘], ⌘1–9 and ⌃1–9.

## Watch out

- On upgrade, have the owner merge the new layout bindings into Herdr's
  `keys.json` and keep `cmd-w` as `code.close` in `mod:code`. Without the new
  bindings, ⌘W in the bot area closes the hidden space tab.
- Bots run agents without a sandbox or per-action approvals. Let the owner
  create bots and confirm trust and hooks. Bots log plain-text conversations
  under `~/.local/share/herdr-bots/`, check plan limits and use `gh` to watch PRs.
  Let the owner [connect Telegram](docs/bots.md#telegram) and confirm their own account if desired.
- The forks of shipped mods (`sheet-side-ws`, `sheet-tabs-ws`,
  `new-menu-ws`) are made from Herdr 0.1.21's; another Herdr version may change
  the shipped mods they copy.
- Linux needs the system's git. macOS needs nothing: the release carries git
  2.56.1 (dugite-native, without Git Credential Manager), used only where the
  Mac has no git of its own.
- The CLIs come from GitHub Releases: a computer without access to github.com
  can install from a dist folder (`make install` in a checkout).
- A space on another machine (ssh) gets its language servers there, through a port
  forwarded on hc's ssh connection; one reached with `--via` gets editing, the tree
  and search.

## Done when

- `herdr-app check` passes for each of the seven mods and `layout.switch
  {name: "herdr-ws"}` shows the sidebar and the tab row with Files, Repos and Bots.
  The Bots button opens the panel with Bots and Inbox.
- Within a minute of the first start, `herdr-tools doctor` reports the release
  and every CLI as ok.
- In a git checkout, Repos shows its branch; a click on a changed file opens its
  diff in a tab; ⌘P in an editor tab finds a file.
