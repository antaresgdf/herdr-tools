# The herdr-agents mod

**English** | [Русский](agents.ru.md)

Agents in Herdr: which agents the **+** menu offers, Herdr's skills for them, the plan limits of the coding
agents (Claude Code, Codex, OpenCode), an activity dashboard. The `herdr-agents` CLI from [`ws`](../ws/README.md) provides the data; the mod shows it.

## What you see

- **Agents settings** — the gear in the Agents header (the `herdr-ws` sidebar) or "Agents settings…" in the palette.
  When Herdr reaches other machines, the *Agents* and *Skills* tabs have a row of machines: *Installed* and the
  skills are that machine's own (its `herdr-agents` reads and writes its home); the switches and the star apply to
  every machine.
  - *Agents*: agents from Herdr's `knownAgents()`, installed ones first. The switch removes an agent from the
    **+** menu on all machines. The star makes an agent the default one: first in the menu, on key 1.
    An agent that is turned off stops being the default.
  - *Skills*: the `herdr-app` and `herdr-core` skills for agents. Each folder gets its own copy, and installing
    into one does not change the others. `~/.agents/skills` is shared: Codex, Gemini, OpenCode, Amp, Copilot,
    Pi… read it. It is shown only when such an agent is installed. Claude Code, Cursor, Droid, Grok, Kiro and
    Antigravity have their own folders. A skill holds no guide: it loads the output of `herdr-app --skill` or
    `hc --skill`, so it does not go stale. States: Installed, Outdated (an old Herdr copy), Not installed,
    Not Herdr's (someone else's, including any link: replaced only after confirmation, a folder goes to the Trash,
    a link is deleted). An action's error stays under the skill's row until the next action.
  - *Usage*: the agents whose limits herdr-agents reads that are signed in, installed or turned on, and how often
    to ask (1, 5, 10, 15 or 30 minutes; every 5 minutes by default). An agent signed in here is on until it is
    turned off. Only a switch that differs from the sign-in is kept (shared `agents.limits.settings`): turned back,
    the agent follows its sign-in again. **Open Activity** there opens the Agent activity tab.
- **Limits block** under the agent list: a row per window — name, bar, percentage and when the window resets
  (`17:20` today, `Sun 07:00` in the coming days, `Dec 17` later). The provider's icon is on its first row.
  Other machines Herdr reaches are asked too, with their own `herdr-agents` and sign-ins, on the same schedule and
  waits, for the providers turned on here. Usage settings also list agents signed in only on another machine.
  Reports from other machines expire after three intervals. Fresh limits appear once per account. Other
  accounts get rows such as "Claude Code · vps". Sign-ins without an account ID (OpenCode) appear per machine.
  - Every window the provider reports gets a row, including per-model limits (`7d Fable`) and Extra.
  - The narrow panel shows the session and the fullest weekly window (`13·8`), colored by the window closest
    to its limit.
  - A row's tooltip: the plan and all windows with reset time and what is left until then; a click opens the
    dashboard. The block fits its height itself.
- **Agent activity** opens from the palette or the Limits block and reuses the tab in the current space.
  **Agents now** groups terminal agents and [project chats](bots.md#chat-in-a-project-folder) by status or space.
  Click a row to go to the terminal or chat. **Today** counts each conversation once, even if you close and
  reopen its tab while the agent works. A closed, idle [pinned chat](sidebar.md#how-it-works) adds no time.
  The page also shows limits, tokens and estimated cost at API prices
  for 7, 30 or 90 days by day, model and project folder.
- **Sessions** ("Agent sessions" in the palette) lists conversations with Claude Code and Codex by last activity,
  newest first. **Chat** marks a local project conversation. **Terminal** marks a session on this computer or
  another machine Herdr reaches.
  - **Show** goes to the open chat tab or terminal.
  - **Continue** reopens the same chat with its history and agent. For a terminal session it starts the agent
    in the session's folder, in a new tab of that folder's space or in a new space.
  - **Open a copy** — a terminal in that folder runs the same agent and does not say which session it has. The copy
    (`claude --resume ID --fork-session`, `codex fork ID`) has the whole conversation, and two programs never write to one session;
  - **Folder is gone** — the session's folder no longer exists; the button is off.

  If Herdr knows neither the terminal's folder nor its session, it offers **Open a copy** for that agent's
  unlabelled sessions on this machine. The page shows 50 sessions. **Show more** adds 50.

  In a Claude Code or Codex terminal, press Ctrl+V to paste a screenshot. A local agent reads the clipboard.
  In a terminal on another machine, Herdr copies the image there and pastes its path.
  [Project chats](bots.md#write-to-the-bot) show a thumbnail in the draft and in the sent message.

  To identify open terminal sessions, turn on the agent's switch under **Open sessions** on each machine.
  Herdr recognizes open chats by their tabs. See [below](#where-the-data-comes-from) how the switch works.

## Where the data comes from

- **Limits**: `herdr-agents limits detect` lists the agents it can ask and whether each keeps a sign-in with plan
  limits here, without the network; `herdr-agents limits -providers …` asks them. Only an agent signed in here is
  shown by default; the switch in *Usage* wins. An agent signed in without a plan that has limits (`unsupported`:
  an API key, an OpenCode login without Go) is left out of the block and Activity; *Usage* says why. Windows are labeled with a group (`session`, `weekly`, `extra`,
  `other`), a model or plan (`scope`), the provider's word (`severity`) and an `active` flag.
  - Claude Code — the `limits[]` list of the `GET https://api.anthropic.com/api/oauth/usage` answer (all limits,
    per model too) and `extra_usage`, with the token from the Keychain (`Claude Code-credentials`, asked for without
    its secret to detect it; on Linux `~/.claude/.credentials.json`). When the token expires, the panel asks
    Claude Code for `get_usage` without sending a chat message. Claude Code can renew its own token. The panel
    checks the account and expiry again and uses the returned limits without a second request.
  - Codex — `GET https://chatgpt.com/backend-api/wham/usage` with the token from `~/.codex/auth.json`. An API key
    has no plan limits.
  - OpenCode — its active sign-ins from `~/.local/share/opencode/opencode.db` (`$XDG_DATA_HOME`, `$OPENCODE_DB`),
    opened read-only; `auth.json` there for an older OpenCode. OpenCode Go (`opencode-go`, or the `opencode`
    login) — `GET https://opencode.ai/zen/go/v1/usage`: `5h`, `7d`, `Month`. GLM Coding Plan (`zai-coding-plan`,
    `zhipuai-coding-plan`) — `GET https://api.z.ai/api/monitor/usage/quota/limit` (`open.bigmodel.cn`): `5h`,
    `7d`, `MCP`. With two plans, each window names its plan.

  The block asks while the window is visible, every 5 minutes by default. HTTP 429 doubles the pause up to an
  hour and the block also respects `Retry-After`. Network failures double the pause for Codex and OpenCode, but
  not for Claude. After an unsuccessful renewal the pause for Claude grows to at most four intervals. The block
  keeps the last Claude reading only if both account IDs are known and match. Hover over the reading
  marked with `*` to see when it was fetched.
  A fresh reading of that account from another machine shows beside it. The pause is kept in shared
  `agents.limits` and survives a Herdr restart; only reports in the old format are asked again at once. The agents
  found are kept in shared `agents.limits.found` and looked for again every 5 minutes, on **Refresh now** and when
  *Usage* opens.
- **Sessions** reads project chat titles from the local `herdr-bots` status and requests the full list with
  `herdr-bots chats` when the snapshot is truncated. Empty conversations and bots' own chats stay out.
  For terminals, `herdr-agents sessions list` reads the titles from `~/.claude/projects` and asks Codex for its own list.
  The switch (`herdr-agents sessions hook -agent claude on`) adds one `SessionStart` hook to `~/.claude/settings.json` or
  `~/.codex/hooks.json` and changes nothing else there. For Codex it also asks Codex to trust this hook, which Codex
  notes in `config.toml`. If Codex refuses, Herdr removes the newly added hook and shows the error.
  The hook runs `herdr-tools session-hook`, which labels the Herdr terminal with the session ID and the agent's
  process ID. It sends nothing anywhere. The label counts only while that process lives.
  Turning the switch off or uninstalling herdr-tools removes the hook. Codex's note about trust stays and allows
  nothing without the hook. Herdr cannot see terminals outside Herdr. Check those before clicking **Continue**.
  Inside Herdr, the terminal can still lack a label in these cases.
  - The agent started before you enabled the hook.
  - Codex starts a session only after the first message.
  - With a shared `codex app-server`, the hook runs in the daemon. `codex --no-daemon` runs it in the terminal.
- **Tokens**: `herdr-agents tokens` reads `~/.claude/projects/**/*.jsonl` and `~/.codex/{sessions,archived_sessions}`,
  here and, through `hc`, on every machine Herdr reaches; a folder there is named `vps:/home/me/shop`.
  The cache (`~/Library/Caches/herdr-agents/tokens.gob`) remembers how far each file was read: the next pass reads
  only what was appended. A Claude answer copied into another transcript on resume counts once. For Codex the
  growth of `total_token_usage` counts; the event's time and total give it an id, so an answer copied into
  another transcript also counts once. A transcript whose beginning changed is read again. The cost comes from
  the LiteLLM table (once a day), per answer: a one-hour cache write at its own price
  (`cache_creation_input_token_cost_above_1hr`), a long prompt at the threshold price (`*_above_NNNk_tokens`).
  A model without a price, or an answer the table cannot price, leaves the row without a cost.
- **Activity**: the Limits block records agents' status changes in
  `~/.config/herdr-app/data/herdr-agents/activity/YYYY-MM-DD.jsonl` and keeps 14 days. It records only while the
  `herdr-ws` layout is shown: the block lives in it. When Herdr quits or the block goes away, each agent gets a
  `stop` event, so unobserved time does not count. A mod reload continues from the last statuses in the file and
  adds no events. After a Herdr crash the time until the next start counts toward the last status. At midnight a
  new file starts with the statuses of all agents.

## The + menu

`new-menu-ws` is a fork of the shipped `new-menu` (see below). Its items depend on the space (`wsmenu.js`):

- Terminal, agents (installed and not turned off, the default first, keys 1–9), **Agents settings…**.
  Agents that are not installed are not shown in the menu: you hide and show them in the settings.
  In a space on this computer Claude Code and Codex have two buttons. **Chat** (also the row and its key) opens a
  [chat in the folder](bots.md#chat-in-a-project-folder), **Terminal** starts the agent in a terminal.
- **New space…** — the ws-git wizard (a folder, then the project's repositories), not the built-in `space.new`.
  No ⌘N hint: the key still runs the built-in `space.new`.
- In a ws project (the sidebar's shared `ws.spaces`): **New task…** (`ws up` with an agent choice), **Open task…**,
  **Repositories…**.
- The menu offers no single-repository worktree: in a project it would bypass `ws`, and outside a project
  New / Open worktree is in the space menu in the sidebar.

The ws-git dialog specs are in `shared/dialogs.js`; the fork gets a copy (`shared/manifest.json`).

## Clones of shipped mods

The `herdr-ws` layout uses three forks of shipped mods (`tools/clones.json`) — `sheet-side-ws`,
`sheet-tabs-ws` and `new-menu-ws`. The tab row leaves room for [bot tabs](bots.md#home-chat-and-tabs),
clears the space tab highlight while a bot is selected and has its own popup for hidden tabs.

- **A fork** (`"fork": true`) is a clone we change. `upstream/<clone>/` holds the clone as it was made from the
  shipped mod the fork branched from. `make sync-upstream` does a three-way merge (`git merge-file`): the
  snapshot is the base, `mods/<clone>/` is our edits, the new shipped mod is theirs. A file we did not change is
  taken new; a file of our own (`wsmenu.js`) stays. A conflict, as in git, leaves markers in the file and exit
  code 1: resolve them and run `make check`. The snapshot is already new by then, so the next sync does not bring
  the same changes again.

- A clone is the shipped mod unchanged except for one line in each file: `from "herdr"` becomes
  `from "./herdr.js"`. The `shared/clone/herdr.js` shim exports all of Herdr's API except these:
  - `knownAgents()` without the turned-off agents and with the default agent first (`shared/catalog.js`);
  - `openOverlay()` opens the clones in place of the shipped mods: **+** in `sheet-tabs-ws` opens `new-menu-ws`,
    and `sheet-tabs-ws` opens its own menus;
  - `run()` first leaves the bot area for space and tab navigation (`tab.select`, `tab.prev`, `tab.next`,
    `tab.new`, `space.select`, `space.new`, `pane.focus`);
  - `shared`/`setShared` move the mod's own keys (`new-menu.agents` → `new-menu-ws.agents`), so the shipped menu
    of other layouts does not see the filtered cache.
- Each fork in `mods/<clone>/` includes our changes to the snapshot, the shim and its modules from `shared/`.
  In `mod.json`, `cloned_from` records the Herdr version and file hashes from `installed.json`.
- After a Herdr update the Agents settings dialog shows a warning when a shipped mod changed, and
  `make check-upstream` exits with code 1. Then:

  ```sh
  make sync-upstream   # refreshes snapshots, merges forks, runs make check
  ```

  The sync refuses and keeps the old snapshot when a shipped mod imports `herdr` other than in one line
  `from "herdr"`, or has a file with the name of a clone file.

## Install

Installed with the whole environment: see [README](../README.md#install). `ui.js`, `catalog.js` and `clones.js` are
copies from `shared/`.

## Development

- Pure logic without a `herdr` import: `shared/catalog.js`, `usage.js`, `activity.js`, `stats.js`, `skills.js`,
  `drift.js`, `shared/clone/clonekit.js`, `mods/new-menu-ws/wsmenu.js`; tests with `node --test`.
- `shared/catalog.js` is also copied into ws-git: the New task dialog takes agents from it (`taskAgents`).
- Views: `settings.js`, `panel.js`, `dashboard.js` (with `sessions.js`, its Sessions page); `main.js` picks one
  by `props().view` (`settings`, `usage`, `activity`).
- The Go part: `ws/internal/{limits,tokens,pricing,skills,sessions}`, the `ws/cmd/herdr-agents` command.
