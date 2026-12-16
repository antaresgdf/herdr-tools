# The sheet-side-ws mod (sidebar)

**English** | [Русский](sidebar.ru.md)

Herdr's sidebar (`sheet-side-ws`) that groups spaces by [`ws`](../ws/README.md) project.
It is a copy of the shipped `sheet-side` (`mod.clone`, Herdr 0.1.21) with project grouping.

```
▾ ■ DRAIK                      ← space at the project root
    ⎇ DRAIK-524                ← task, in the project's color
▸ ■ Demo              2   ●   ← root not open, group folded: number of spaces and the most urgent status
  ■ ~                          ← outside any project
```

## How it works

- For each place (machine and the live folder of the space's first terminal) the mod calls
  `ws where --json` once. The answer changes only with the place, so there is no polling.
- `group.js` builds the order without Herdr; `node --test` tests check it:
  - a group is a machine and a project root;
  - the header is the space open at the project root; without one, a pale row with the project name,
    and a click opens a space at the root;
  - under the header: the project's other spaces (main clones), then tasks;
    the spaces of one task stand together;
  - spaces outside projects nest by git, as in the shipped `sheet-side`: a linked worktree under its main clone.
- The mod keeps Herdr's order in line through `space.move`, as the shipped `sheet-side` does.
- A project has one color: shared `project.colors`, keyed by group. Picking a color in the menu of any space of
  the project colors the whole project. Spaces outside projects have their own color: `space.colors`.
- Folded projects are remembered (`projects.folded`). A folded header is highlighted when it hides the active space.
- Shared `ws.spaces` (`{spaceId: {project, task, group}}`) is the project of each space. The agent list labels
  groups from it (`DRAIK › DRAIK-524`), and the space menu finds the project's color.
- If `ws` cannot run on a machine that answers git, `ws` is not installed there: its spaces are not grouped.
- **+** in the Spaces header and next to a machine opens the ws-git New space dialog (pick a folder, then, for a
  folder with clones, the new project's repositories). Without the ws-git mod **+** does nothing.
- The pencil on a project header (and on the ghost row) opens the Repositories dialog. Next to it, `⚠ N` is the
  number of `ws check` findings. The check runs when the project appears, after a dialog changes the project
  (shared `ws.compose.at`) and once a minute while the window is in front.
- The gear in the Agents header opens Agents settings of the [`herdr-agents`](agents.md) mod. Under the agent
  list the layout puts its Usage block (`agent-usage`): plan limits and the agents' activity record.
- The menu of a project space: "Repositories…", "New task…", "Open task…", and in a task also "Remove task…"
  (`ws rm` with a check). A project has no single-repository worktree items: a task is a branch in all
  repositories, and `ws` creates and removes it. Outside a project: "Make ws project…" for a space outside git,
  Herdr's worktree items for git.
- Dialogs open from the specs in `dialogs.js` (a copy of `shared/dialogs.js`).
- A new project or space gets the least used color in the order Cyan, Yellow, Magenta, Green, Red, Blue:
  neighboring colors differ in hue.

## Install

Installed with the whole environment: see [README](../README.md#install).

The `layouts/herdr-ws.json` layout uses this mod, `code`, `ws-git`, `herdr-agents`, [`herdr-bots`](bots.md)
and the `sheet-tabs-ws` fork, which opens the `new-menu-ws` fork from **+**.
Installing overwrites `~/.config/herdr-app/layouts/herdr-ws.json`: edit `layouts/herdr-ws.json` in the repository.

## Herdr updates

`sheet-side-ws` is a fork of the shipped `sheet-side` (`tools/clones.json`, `"fork": true`), like `new-menu-ws`:
its files import the `./herdr.js` shim, and `upstream/sheet-side-ws/` holds the shipped mod the fork branched
from. After a Herdr update `make sync-upstream` merges the shipped mod's changes by a three-way merge
(see [clones](agents.md#clones-of-shipped-mods)). The new logic lives in `group.js`; the edits in `spaces.js`,
`agents.js` and `menus.js` are small, so conflicts are rare.
