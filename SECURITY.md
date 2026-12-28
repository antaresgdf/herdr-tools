# Security

**English** | [Русский](SECURITY.ru.md)

## Supported versions

Only the latest release gets fixes. The mods install the release their `release.js` names, so an update of the
mods is an update of the programs.

## Report a vulnerability

Report it privately through GitHub: the repository's **Security** tab → **Report a vulnerability**. Do not open
a public issue. Say what is affected, how to reproduce it and what an attacker gains.

## What herdr-tools accesses

The mods run inside Herdr with your rights. Read this before you add the layout.

**Programs.** The mods run `git`, `sh`, `hc`, `open` (macOS) or `xdg-open` (Linux) and the release's CLIs
(`ws`, `herdr-agents`, `herdr-bots`, `herdr-tools`, `rg`). Installing the release runs `curl` or `wget`, `tar`, `shasum` or
`sha256sum`; the macOS Trash runs `osascript`. The Markdown preview runs the diagram renderer (merman) through
`herdr-tools diagram` once you install it.

**Chat images.** When you paste into a bot or project chat and the clipboard has no text, the mod
reads the local clipboard with `osascript` on macOS, `wl-paste` on Wayland or `xclip` on X11. It stores the
image in `data/herdr-bots/clipboard/` under Herdr's folder with mode `0600`. Removing the attachment or
confirming delivery deletes this temporary file. A failed send keeps it for retry. To show thumbnails, the mod
copies image attachments to `data/herdr-bots/previews/` with mode `0600`. Closing the chat view or deleting
a bot in the panel removes its temporary copies from both folders. A crash or a live reload of the mod can
leave files in either folder.

**Files written outside Herdr's folder.**

- `${XDG_DATA_HOME:-~/.local/share}/herdr-tools/` — the release, Node, language servers and the diagram renderer.
- `~/.local/bin/` — links to `ws`, `herdr-bots`, `herdr-tools` and, on a Mac without git, `git`. The installer never replaces
  a file it did not create.
- The login shell profile (`~/.zprofile`, `~/.bash_profile` or `~/.profile`) — three lines marked
  `# herdr-tools`, only when `PATH` lacks `~/.local/bin`.
- `~/.local/state/herdr-tools/` — the language-server daemon's state (mode `0600`) and log.
- `~/.local/share/herdr-bots/` — [bot homes and data](docs/bots.md#data-and-removal), including plain-text
  conversations, memory, hooks, history, items, run results, attachments and Telegram account and chat IDs.
- `~/.claude/settings.json` and `~/.codex/hooks.json` — one `SessionStart` hook, only when you turn it on under
  **Agent activity → Sessions**. It runs `herdr-tools session-hook`, which puts the session ID on the Herdr terminal
  and sends nothing. Codex notes your trust in `~/.codex/config.toml`. [Details](docs/agents.md#where-the-data-comes-from).
- The user cache folder (`~/Library/Caches/herdr-agents/` on macOS) — the token-count cache.
- In your projects: `.ws.json`, `.ws-task.json`, task folders `<project>.tasks/`, and what you ask for
  (commits, branches, removed worktrees).

**Bots.** The layout starts a local daemon in `hc`. Bots, workers and memory reviewers run Claude Code,
Codex or Pi with your permissions, without a sandbox or per-action approvals. They can read secrets, change
projects and send data over the network. Shell prechecks also run as you. Other processes running as
you can give the bot instructions, as can the [Telegram account](docs/bots.md#telegram) you confirm in **Channels**.
A [chat in a project folder](docs/bots.md#chat-in-a-project-folder) is different: its agent follows its own settings and asks
you, until you choose **Full permissions** for that folder.
When you [switch the agent](docs/bots.md#agent-and-model), an excerpt of the conversation goes to the new agent's
provider. Files you attach are copied to the run's folder and the agent can send their contents too.

For Codex turns eligible for automatic continuation, the daemon reads the local session log at the
path Codex reports. It checks the turn ID, completion error and usage windows
for a limit and reset time. The bot journal stores the path. The daemon does not copy the session log.
If it cannot read the session log, the daemon identifies the run by ID and omits the path from its own log.
For Claude Code the daemon reads the saved session in `~/.claude/projects/` to confirm the last turn before
resuming it and after a crash. It copies nothing from there except the final answer of an interrupted turn.

**Credentials.** `herdr-agents` reads the Claude Code sign-in (macOS Keychain item `Claude Code-credentials`,
on Linux `~/.claude/.credentials.json`), the Codex sign-in (`~/.codex/auth.json`) and OpenCode's sign-ins for
OpenCode Go and the GLM Coding Plan (`~/.local/share/opencode/opencode.db`, opened read-only, or `auth.json`).
It sends each token only to its own provider — `api.anthropic.com`, `chatgpt.com`, `opencode.ai`, `api.z.ai`
or `open.bigmodel.cn` — to read the plan limits. It does not write tokens or send a token known to be expired.
When Claude access expires, `herdr-agents limits` starts Claude Code in safe mode and asks for `get_usage`.
Claude Code handles renewal and saves its own credentials. The panel sends no chat message.

`herdr-bots` uses the same Claude Code and Codex sign-ins for plan limits. It stores the optional Telegram
token in macOS Keychain (`herdr-bots.telegram`, account = bot UUID) or in the bot's private state on Linux
(`telegram.token`, mode `0600`). Disconnecting or deleting the bot removes the token. Uninstalling keeps it.

**Network.**

| Destination | Why |
|---|---|
| `github.com` (Releases) | the release and the on-demand packages (language servers, diagram renderer) |
| `api.anthropic.com`, `chatgpt.com`, `opencode.ai`, `api.z.ai`, `open.bigmodel.cn` | plan limits |
| `raw.githubusercontent.com` | model prices (LiteLLM table), once a day |
| bot and reviewer providers | requests, project context, memory and review material |
| GitHub via `gh` | sign-in check, PR status, review requests and diffs |
| `api.telegram.org` (when connecting or connected) | bot token, polling, replies, files, questions, terminal alerts and optional nightly summaries |
| your git remotes | fetch, pull, push, `ws repo origin` checks |
| the commit agent's provider | `ws message` (**✦ Generate**) sends the staged diff, up to 60 KB |
| machines from `hc machine ls` | the release, sent through `hc`; **Update** also sends hc, the mods and layout of this computer's Herdr |

**Local services.** The language-server daemon listens on `127.0.0.1` only and refuses connections without the
token from its state file. While a dialog hands over the passphrase of another machine's SSH key, `herdr-tools
unlock` listens there too: for one connection with a one-time token, at most 30 seconds. The passphrase goes through
`hc` to `ssh-add` on that machine; it is in no file, argument, environment or shared state.
`herdr-tools login` takes the passphrase of a key here, or a machine's password, the same way and gives it to
`ssh-add` or ssh on this computer. A passphrase is stored only when you tick the macOS Keychain. An unknown or changed
server key is never accepted there: you decide in a terminal.

**Other machines.** In a space on a machine from `hc machine ls`, the mods run `ws`, `git`, `rg` and `sh` there
through `hc` and read what they print as data: JSON of a known shape, file text up to 7 MB, images up to 5 MB.
Nothing a machine prints runs here. git, `ws message` (**✦ Generate**) and pushes use that machine's own
credentials and agent sign-ins. Plan limits are read there too, with that machine's sign-ins, from that machine;
only a hash of the account's id comes back to tell accounts apart.
**Update** under a machine brings it up to this computer with `herdr-tools update`: `hc machine update` for
Herdr core, the release in use here, and this computer's Herdr mods and `herdr-ws` layout. The mods there go
first to `${XDG_DATA_HOME:-~/.local/share}/herdr-tools/backups/` there (the last three stay). It asks nothing of
the internet, except for the agents you tick: `claude update` or `codex update` runs there and downloads as it does
in a terminal.

## How the release is checked

1. The `release.js` of the mods holds the SHA-256 of the release's `SHA256SUMS`. You (or the agent that adds the
   layout) read it with the rest of the mods.
2. The install refuses a `SHA256SUMS` with another hash, and an archive whose hash differs from `SHA256SUMS`.
3. The on-demand packages (Node, language servers, the diagram renderer) are checked against the SHA-256 that the
   checked release lists for them.
4. On another machine the archive is checked again there before it is installed.

So the programs you run are exactly those that the reviewed files name. The releases are built with
`CGO_ENABLED=0` from this repository's sources; the third-party programs in them (ripgrep, Node, git for macOS, merman)
are pinned by SHA-256 in `tools/deps.json`.
