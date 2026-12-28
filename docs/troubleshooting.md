# Troubleshooting

**English** | [Русский](troubleshooting.ru.md)

Start with the check of the install:

```sh
herdr-tools doctor
```

Each line is `ok` or `FAIL`, a check name and a detail. The sections below follow the check names, then the
problems you can meet in the window.

## `herdr-tools doctor`

| Check | `FAIL` means | Do |
|---|---|---|
| `state`, `current`, `release` | no release is installed, `current` is not the one the last install recorded, or the release this `herdr-tools` runs from is broken (with `-on`: the one the mods here use) | restart Herdr: the mods install the release their `release.js` names; watch the notifications |
| `ws`, `herdr-agents`, `herdr-bots` | the CLI does not run, or its version or API differs from the release | restart Herdr after updating the mods |
| `agent claude`, `agent codex`, `agent pi` | the installed agent's help failed or lacks flags used by `ws` or `herdr-bots` | check the installed agent version and its help in a login shell |
| `rg` | ripgrep of the release does not run | install the release again (restart Herdr) |
| `git` | no `git` on `PATH` | Linux: install git (`sudo apt install git`); macOS: restart Herdr, the release brings git |
| `link <name>` | a link in `~/.local/bin` is missing or points outside the release | restart Herdr; if `~/.local/bin` holds someone else's file with that name, remove or rename it first |
| `login PATH` | the login shell's `PATH` lacks `~/.local/bin` | restart Herdr so the install adds it; for fish run `fish_add_path ~/.local/bin` |
| `lsp` | the language-server packages cannot be listed | install the release again |

## `ws: command not found` in a Herdr terminal

Herdr reads the login shell's `PATH` when it starts. After the first install, restart Herdr (the notification has
a button). In a terminal outside Herdr, open a new login shell. fish is not edited by the install: run
`fish_add_path ~/.local/bin` once.

## macOS asks to install Command Line Tools

`/usr/bin/git` asks this when Command Line Tools are not installed. You can decline: the release brings its own
git and links it into `~/.local/bin`, which the install puts before `/usr/bin`. Restart Herdr after the install
so the terminals find it.

## git asks for a password on HTTPS

The release's git for macOS has no credential manager. Use SSH addresses (`git@github.com:…`), or let `gh` handle
HTTPS: `gh auth setup-git`.

## No access to github.com

The mods download the release from GitHub Releases. On a computer without access:

1. On another computer, download the release's archive for this platform and `SHA256SUMS` into one folder.
2. Copy the folder and a checkout of this repository over.
3. In the checkout, install from the folder the same way the mods do:

   ```sh
   node tools/bootstrap.mjs /path/to/folder
   ```

The folder becomes the source of on-demand packages too: copy into it the packages of the release that you need
(language servers, `herdr-tools-lsp-merman-…` for diagrams).

`make install` in a checkout builds the release from source for this computer and the machines of
`hc machine ls`, and installs it here (needs Go and Node). A machine that is not connected stops it: then run
`make dist` and `node tools/bootstrap.mjs dist`.

## A new task refuses

| Message mentions | Cause | Do |
|---|---|---|
| `unborn` | a repository has no commits: tasks need a common commit to branch from | commit your files, or **Empty first commit** in Repositories (`ws repo first-commit NAME`) |
| `origin/HEAD` | origin has branches but no default branch is known | `git remote set-head origin --auto` in that repository |
| a task that exists | the name is taken | use **Open task…** |
| a problem list | `ws up` checks everything first and changes nothing on a problem | fix what it lists, or run `ws check` |

If `setup` fails, the worktree stays and the space opens: fix the cause and run `ws up --setup TASK`, or let the
`setup-changed` finding of `ws check` run it again.

## The Repos panel shows `no base`, `local` or `no commits`

- `no commits` — the repository has no commits yet. It is a state, not an error; tasks need a first commit.
- `local` — no origin: fetch, pull and push skip the repository. Add one on the **Branches** tab.
- `no base` — the base cannot be found, usually because `origin/HEAD` is not set:
  `git remote set-head origin --auto`.

## `ws rm` or Remove task refuses

It refuses while something would be lost: changes, untracked files, unpushed commits. Commit and push, or
read the list and click **Remove anyway** (`ws rm --force`). Problems that `--force` does not lift (someone
else's files in the task folder, a locked worktree) need a fix by hand.

## The sidebar does not group spaces

The sidebar asks `ws where` on the space's machine. If `ws` is not installed there, the spaces stay ungrouped:
run `herdr-tools install -on <machine>`. A space groups by the folder of its first terminal: `cd` into the
project in that terminal, or open the space in the project folder.

## A machine says it is out of reach, busy, or that herdr-tools did not install

- **"*machine* is out of reach"**: Herdr has no connection to the machine. Connect it again in the Spaces list;
  the mods do not ask a machine that is away.
- **"The connection to *machine* was lost while a command ran there"**: what the command did is unknown. Refresh
  (the Repos panel's ↻) and look before you repeat a push or a commit.
- **"*machine* runs 16 commands already"**: herdr-core there runs at most 16 programs at once for every client.
  Wait for an agent's or a build's command to finish.
- **"On *machine*: … git on *machine* signs in with that machine's own keys"**: fetch, pull and push of a space
  there run git there, with no terminal to ask in. Give that machine its own SSH key for the remote (and accept
  the remote's host key once: `ssh -T git@github.com` there), or run `gh auth setup-git` there for HTTPS.
- **"the SSH key … was not unlocked within 10s"**: the key on that machine has a passphrase, and its agent
  (gnome-keyring on a Linux desktop) asks for it on that machine's own screen. Enter it in
  the dialog that opens: it goes to `ssh-add` there, is stored nowhere, and the run is repeated. The key stays
  unlocked until you log out there. `ssh-add` in a terminal on that machine does the same.
- **✦ Generate on another machine** asks the commit agent installed and signed in there. Agents settings shows
  what that machine has; New task says when the default agent is not there.
- **"installing herdr-tools on *machine*: …"**: the mods try again after 1, 5, 15 and then 60 minutes, not at every
  click. Fix the cause (disk space, `~/.local/bin` not writable) and run `herdr-tools install -on <machine>`, then
  `herdr-tools doctor -on <machine>`. On Linux the machine needs its own git.

## Update on a machine refuses or fails

- **"has no archive for linux/amd64"** or **herdr-tools blocked: "make install builds it"**: the release here has no
  archive for the machine's platform. Connect the machine and run `make install` again. A machine that was not
  connected stops it, and the error names the machine. Or run `make dist`, then `node tools/bootstrap.mjs dist`.
- **"*machine* is needs login: connect it first"**: log in to the machine first.
- **Mods "not there: Herdr there has no herdr-ws layout"**: the first install there goes by hand, as on this computer.
  After that, Update keeps them in step.
- **Mods "newer there"**: another computer updated them. Update leaves them as they are.
- **An agent "runs there now"**: its update replaces the program it runs from. Close its sessions there and update again.
- **"did not come back with hc …"**: `hc machine update` copied hc but the machine did not reconnect within two
  minutes. Run `hc machine ls` and `hc machine login <machine>`.
- The mods replaced there are in `~/.local/share/herdr-tools/backups/mods-*.tar.gz` on that machine (the last three).
  To roll back, unpack one into `~/.config/herdr-app/` there.
- After Update, the dialog shows what `herdr-tools doctor -on <machine>` found.

## `⚠ N` next to a project

`ws check` found `N` differences between `.ws.json`, the tasks and the disk. Click the pencil to see them, with a
fix for each one that loses no work. The finding table is in the [ws reference](../ws/README.md#check-and-fix).

## ✦ Generate fails

- The button is off: its tooltip names the reason. No commit agent: set one in **Repositories → Agents**, or set a
  default agent in Agents settings.
- The agent is not signed in or not on `PATH`: run it once in a terminal.
- The agent's CLI changed its flags: `herdr-tools doctor` checks that the installed agents name the flags `ws`
  passes.
- The agent does not answer within 2 minutes: pick a faster model for commit messages.

## Bots stopped or a reply is missing

- **Bots daemon stopped** → wait 30 seconds after wake, then click **Start**. Check the connection
  and last update under **Bots settings** (gear). **Open terminal** there shows the daemon.
- If a bot stays silent, choose **Run doctor** in the chat header or bot menu. **Fix** applies available
  repairs and checks again. Follow the remaining actions and check **Chats** before sending another
  message. See [Bots diagnostics](bots.md#if-bots-stops-responding).
- If the list above the message field says **Paused**, the last turn was stopped or failed. Click **Resume** or write
  a new message. Telegram messages and automations of that chat wait too.
- If Codex reports `shell_environment_policy`, check `~/.codex/config.toml` and the project's
  `.codex/config.toml`. The bot checks the policy only when `inherit = "none"`, or when it has `include_only`,
  `exclude` or `filters`, or `set` changes `PATH` or `HOME`. With any other `inherit`, `"core"` included, and
  none of these, the check is skipped. Allow `HERDR_*`, `HOME` and `PATH` through any
  `include_only` or `filters` rules. Check that `exclude` and `set` leave the same home and that
  `herdr-bots` resolves to `~/.local/bin/herdr-bots`. Choose **Run doctor** for chat. For a worker,
  check its working directory and start the assignment again. If you use a private hc session,
  Codex commands also need that session's `HC_SESSION` and any custom XDG paths.
- If ⌘W closes the hidden space tab while you are in a bot tab, [merge the new keys](../README.md#update-and-uninstall).

## Limits show an error or nothing

- **Sign-in expired: start the agent**: run the agent once on that machine and sign in if it asks. For Claude the
  panel has already asked Claude Code to renew access, and that failed. Check the network and that `claude` is on
  the login shell's PATH. The panel tries again after two to four intervals, or at once with **Refresh now**.
  A `*` marks the last reading for the same account. Hover over it to see its timestamp.
- If the agent is signed out, sign in on that machine.
- An agent is missing from the block: only agents signed in here are on by default. Turn it on in
  **Agents settings → Usage**; `herdr-agents limits detect` shows what was found.
- OpenCode shows "Sign-in refused": the provider refused the key OpenCode keeps (`opencode auth login` again).
- HTTP 429 increases the wait up to an hour. **Refresh now** also respects this wait and `Retry-After`.
  A network error does not make the wait for Claude longer. Other agents wait longer after each failure.
- Run the request by hand to see the provider's answer:

  ```sh
  herdr-agents limits -providers claude,codex,opencode
  ```

## Sessions offers only Open a copy

**Open a copy** means a terminal in the session's folder runs the same agent without identifying its session.
If Herdr cannot tell which folder the terminal is in, it offers a copy for all unlabelled sessions of that agent
on this machine. Turn on the agent's switch under **Agent activity → Sessions** and restart the agent in that
terminal. The hook labels the terminal when the session starts. See [where the data comes from](agents.md#where-the-data-comes-from)
for cases where the hook cannot do this.

## A language server does not start

- The status bar shows **LSP: install …**: the package is not installed; click it.
- See the daemon and the servers: `herdr-tools lsp status`.
- Read the log: `~/.local/state/herdr-tools/lspd-<version>.log` (or `$XDG_STATE_HOME/herdr-tools/lspd-<version>.log`).
- Restart the daemon: `herdr-tools lsp stop`; the editor starts it again.
- A server that crashed five times in 3 minutes stays `failed` until the daemon restarts.
- In a space on another machine: "Language servers are not installed on *machine*" — install them from the status
  bar (they go to that machine; a release installed here from a dist folder sends them from it, so it must hold that machine's platform: `node tools/dist.mjs --all`). "no ssh connection of hc to forward a port on" — the
  machine is reached with `--via`: it has no language servers, and the editor asks again only when a file does, the Problems panel every 5 minutes.
  "none of hc's ssh connections reaches …" — the machine is not connected (`hc machine ls`). "hc keeps no ssh
  connection here yet" — hc is connecting; the editor asks again by itself.

## A diagram does not show

- The block shows its code and **Install merman**: the renderer is not installed; click the button.
- The block shows its code and **Diagram error: …**: merman cannot read the diagram. Check it from a terminal:
  `herdr-tools diagram 'flowchart LR; A-->B'`.
- A diagram is too small to read: point at it and click **Full Screen** (or double-click it), or switch the
  preview to full width; full screen zooms up to 800%.
- On Linux an error about `GLIBC_2.39` means the system is older than merman's build needs (Ubuntu 24.04,
  Debian 13); an error about fonts means Fontconfig finds no system font.

## After a Herdr update

Agents settings shows a warning when Herdr changed the shipped mods that the layout's clones copy. The layout
keeps working with the old copies. A new herdr-tools release brings updated clones; in a checkout,
`make sync-upstream` makes them (see [clones](agents.md#clones-of-shipped-mods)).

## Still stuck

Open an [issue](https://github.com/antaresgdf/herdr-tools/issues/new/choose) with the output of
`herdr-tools doctor` and `ws version -json`, your OS and the Herdr version.
