// Workspace spaces adapted from Herdr's shipped spaces mod. Spaces of a ws project sit under
// the project (see group.js), worktrees under their checkout,
// grouped by machine when more than one is known. After a space's name, the repo
// its first terminal is in now, only where unusual: branch, ahead/behind. Agent state lives in the agents list, not here. Click to
// switch, right-click for its menu, drag to reorder.

import { div, svg } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { spaces, machines, panes, run, openOverlay, exec, hc, shared, setShared, watchFolder, window, checking, layoutOptions, notify } from "./herdr.js";
import { arrange, topStatus } from "./group.js";
// dialogs.js is a copy of shared/dialogs.js: the ws-git mod's dialogs.
import { loginDialog, reposDialog, spaceDialog, updateDialog, WS_SPACES } from "./dialogs.js";
import { KEYS, MODS } from "./contracts.js";
import { tool } from "./env.js";
import { execOn, MachineAway, MachineBusy } from "./machines.js";
import { behind, CHECK_TIMEOUT, checkDue, entryOf, headline, noticeCommand, signature } from "./machineupdate.js";

// Where a space is now: its first terminal's live folder, else where it was made.
// `ps`: panes(), read once by the caller (each read copies every pane).
export function place(s, ps) {
  const tabs = new Set((s.tabs ?? []).map((c) => c.id));
  return ps.find((p) => tabs.has(p.tab) && p.cwd)?.cwd || s.folder;
}

// Shared KEYS.composeChanged changes when the ws-git mod's dialogs change a project.
const COMPOSE_CHANGED = KEYS.composeChanged;

// New space: a folder (the shown space's of that machine, else its home), then, for a
// folder of git clones, the ws project it becomes.
export function newSpace(machine) {
  const m = machine ?? null;
  const sp = spaces().filter(s => (s.machine ?? null) === m);
  const from = sp.find(s => s.active) ?? sp[0];
  openOverlay(spaceDialog({ machine: m, dir: from ? place(from, panes()) : "~" }));
}

// Makes the folder of space a ws project, keeping the space.
export function makeProject(space) {
  openOverlay(spaceDialog({ machine: space.machine, dir: place(space, panes()), create: false }));
}

// The repositories of the project at root.
export function openRepos(root, machine) {
  openOverlay(reposDialog({ root, machine }));
}

function spaceLocations(sp, ps) {
  const spaceByTab = new Map();
  const cwdBySpace = new Map();
  for (const s of sp) for (const tab of s.tabs ?? []) spaceByTab.set(tab.id, s.id);
  // Pane order decides the first live folder, even for a space with multiple tabs.
  for (const pane of ps) {
    const id = spaceByTab.get(pane.tab);
    if (id && pane.cwd && !cwdBySpace.has(id)) cwdBySpace.set(id, pane.cwd);
  }
  const locations = sp.map(s => {
    const machine = s.machine ?? null;
    const cwd = cwdBySpace.get(s.id) ?? s.folder;
    return { machine, cwd, key: JSON.stringify([machine, cwd]) };
  });
  return { spaceByTab, locations };
}
const RAIL_CELL = 32;
// A space's name and its git tail never shrink below this, so a short one ("api")
// stays readable instead of turning into an ellipsis next to a long branch.
const SIDE_MIN = 48;
const railCell = (el) => h_flex().flex_none().justify_center().child(el);
const base = (path) => path.replace(/\/+$/, "").split("/").pop();
// A repo's name from its git folder: the folder holding .git, a bare repo's own
// name, or the folder holding a hidden bare repo (<project>/.bare).
const repoName = (common) => {
  if (common.endsWith("/.git")) return base(common.slice(0, -5));
  const own = base(common);
  return own === ".bare" ? base(common.slice(0, -own.length - 1)) : own.replace(/\.git$/, "");
};
// Changes made outside Herdr (an editor's save, a commit in another app): looked
// for this often, in repos the list shows, while the window is in front.
const FALLBACK = 60000;
// Places looked at together (two git runs each). All at once, a few hundred spaces
// run out of the app's open files (256 when started from the Dock on macOS) or
// past a machine core's 16 running execs, and those spaces wait for FALLBACK.
const AT_ONCE = 6;

// Both runs, finished: a place isn't done while one of its runs still holds a slot.
async function both(a, b) {
  const done = await Promise.allSettled([a, b]);
  const failed = done.find((d) => d.status === "rejected");
  if (failed) throw failed.reason;
  return done.map((d) => /** @type {PromiseFulfilledResult<any>} */ (d).value);
}

// New spaces and projects take the least used color in this order: neighbours
// differ in hue, so the first projects never get cyan and blue side by side.
export const PALETTE = [
  ["ansi6", "Cyan"], ["ansi3", "Yellow"], ["ansi5", "Magenta"],
  ["ansi2", "Green"], ["ansi1", "Red"], ["ansi4", "Blue"],
];
export const DEFAULT_COLOR = PALETTE[0][0];
// A colored square with the space's first letter, or its leading emoji. Theme colors can be
// too pale under a letter, so color names map to one strong color per hue, light and dark alike.
const STRONG = { ansi6: "#1b8a7e", ansi3: "#c8653a", ansi4: "#3f74d9", ansi5: "#7461e0", ansi2: "#2f8f55", ansi1: "#c24f84" };
const lettersOn = () => layoutOptions().space_marks === "letter";
// The color a space shows: the swatches in its menu use the same one.
export const markFill = (t, color) => lettersOn() && STRONG[color ?? DEFAULT_COLOR] || colorFill(t, color);
const luminance = hex => {
  const [r, g, b] = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map(c => c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const letterMark = (name, fill, size, text) => h_flex().size(size).flex_none().rounded(5).bg(fill)
  .items_center().justify_center().text_size(text).font_bold()
  // White on the strong colors; on a custom color, whichever of white or near-black reads better.
  .text_color(/^#[0-9a-f]{6}$/i.test(fill) && !Object.values(STRONG).includes(fill) && luminance(fill) > 0.18 ? "#1b1b1b" : "#ffffff")
  .child(EMOJI.exec(name)?.[0] ?? ([...name][0]?.toUpperCase() ?? "?"));

const colorFill = (t, color) => typeof color === "string" && /^#[0-9a-f]{6}$/i.test(color)
  ? color : t[color ?? DEFAULT_COLOR] ?? t[DEFAULT_COLOR];

// Keep the whole leading emoji in the avatar (same rule in spaces and picker).
// Newer pictographs such as 🖥 may be drawn as emoji without VS16. A trailing
// selector, modifier or joiner can signal that we matched only part of a glyph.
const EMOJI = /^(?:[#*0-9]\uFE0F?\u20E3|\p{Regional_Indicator}{2}|(?:\p{Emoji_Presentation}|(?=[\u{1F000}-\u{1FFFF}])\p{Extended_Pictographic}|\p{Extended_Pictographic}(?=\uFE0F)|\p{Emoji_Modifier_Base}(?=\p{Emoji_Modifier}))\uFE0F?[\p{Emoji_Modifier}\u{E0020}-\u{E007F}]*(?:\u200D\p{Extended_Pictographic}\uFE0F?\p{Emoji_Modifier}?)*)(?![\p{Grapheme_Extend}\p{Emoji_Modifier}\u200D])/u;

// A space speaks up only when something in it needs you.
function glyph(status) {
  return status === "blocked" || status === "done" ? "●" : "·";
}

function tone(t, status) {
  return t[status] ?? t.unknown;
}

export async function coreMachines() {
  const result = await hc(["machine", "ls", "--json"]);
  return result.code === 0 ? (JSON.parse(result.stdout).machines ?? []).filter(m => !m.temporary) : null;
}

export class SpaceList {
  constructor(cx, persist) {
    this.persist = persist;
    this.git = {}; // location key -> { name, branch, ahead, behind, repo, linked }, null: not a repo
    this.ws = {}; // location key -> `ws where` ({ project, root, task, dir }), null: in no ws project
    this.groupOf = new Map(); // space -> its project's group, at the last arrange
    this.findings = {}; // project group -> what `ws check` found (a count), null: unknown
    this.checkedProject = {}; // project group -> when `ws check` last ran
    this.composeAt = shared(COMPOSE_CHANGED); // the last composition change seen
    this.loginAt = shared(KEYS.loggedIn); // the last login seen
    this.wsStale = new Set(); // places whose `ws where` is read again: a project changed
    this.published = ""; // the last KEYS.wsSpaces written, as JSON
    this.checked = {}; // location key -> when it was last looked at
    this.unsure = new Set(); // locations git couldn't answer for (a machine away)
    this.pending = new Set(); // locations to look at next
    this.busy = {}; // pane -> an agent working or a program in front of its shell
    this.ready = {}; // machine -> its layout was readable at the last look
    this.at = {}; // space -> its location key at the last look
    this.watching = new Map(); // local repos' pending folder watches
    // Spaces made while this runs wait (at most a moment) for their git, so a
    // worktree appears under its repo instead of jumping there.
    this.shown = new Set(spaces().map((s) => s.id));
    this.born = {};
    this.pressed = null;
    this.over = null;
    this.activeAt = -1; // the active space's place among the list's children (headers and rows), -1 when not drawn
    this.machines = [];
    this.machinesLoaded = false;
    this.updateChecks = new Set(); // machines herdr-tools update -check runs for now
    try {
      this.reconnecting = JSON.parse(localStorage.getItem("machines.reconnecting") ?? "{}");
      if (!this.reconnecting || typeof this.reconnecting !== "object" || Array.isArray(this.reconnecting)) this.reconnecting = {};
      for (const state of Object.values(this.reconnecting)) state.busy = false;
    } catch { this.reconnecting = {}; }
    try { this.folded = new Set(JSON.parse(localStorage.getItem("machines.folded") ?? "[]")); } catch { this.folded = new Set(); }
    try { this.projectsFolded = new Set(JSON.parse(localStorage.getItem("projects.folded") ?? "[]")); } catch { this.projectsFolded = new Set(); }
    if (checking()) return;
    this.refreshMachines(cx);
    cx.timer.every(15000, cx => { if (window()?.visible) this.refreshMachines(cx); });
    // Refresh only when the refs could have changed (see `due`).
    cx.timer.every(250, cx => { if (window()?.visible) this.checkNew(cx); });
  }

  save(key, value) {
    if (this.persist) localStorage.setItem(key, JSON.stringify(value));
  }

  checkNew(cx) {
    const now = Date.now();
    const sp = spaces(), ms = machines();
    for (const s of sp) if (!this.shown.has(s.id)) this.born[s.id] ??= now;
    const due = this.due(now, sp, panes(), ms);
    // A dialog made or changed a project: where spaces are and what ws check says change.
    const composed = shared(COMPOSE_CHANGED);
    if (composed !== this.composeAt) {
      this.composeAt = composed;
      this.wsStale = new Set(Object.keys(this.ws));
      for (const k of this.wsStale) due.add(k);
      this.checkedProject = {};
    }
    const loggedIn = shared(KEYS.loggedIn);
    if (loggedIn !== this.loginAt) {
      this.loginAt = loggedIn;
      this.refreshMachines(cx);
    }
    // The Update dialog checked or updated a machine: its header row changes.
    const updates = shared(KEYS.machineUpdates);
    if (updates !== this.updatesSeen) {
      this.updatesSeen = updates;
      cx.notify();
    }
    if (due.size) this.refreshGit(due, cx);
    this.checkProjects(now, cx);
    if (sp.some((s) => !this.shown.has(s.id)) || this.orderingDue(now, ms)) cx.notify();
  }

  // Places whose git could have changed: new ones (a new space, a cd), where a
  // command or an agent's turn just ended (a checkout, a commit, edits), those on
  // a machine that is back, and repos in view whose fallback is due.
  due(now, sp, ps, ms) {
    // Moved there: what it knew of that place may be old.
    const { spaceByTab, locations } = spaceLocations(sp, ps);
    const at = Object.fromEntries(sp.map((s, i) => [s.id, locations[i].key]));
    const placeByKey = new Map();
    for (const loc of locations) if (loc.cwd) placeByKey.set(loc.key, loc.machine);
    const keys = new Set(placeByKey.keys());
    for (const k of Object.keys(this.ws)) if (!keys.has(k)) delete this.ws[k];
    for (const k of Object.keys(this.git)) if (!keys.has(k)) {
      delete this.git[k];
      delete this.checked[k];
      this.unsure.delete(k);
    }
    const repos = new Set(Object.values(this.git).filter(Boolean).map((g) => g.repo));
    for (const [repo, pending] of this.watching) if (!repos.has(JSON.stringify([null, repo]))) {
      this.watching.delete(repo);
      pending.cancel();
    }
    const due = new Set([...keys].filter((k) => !(k in this.git)));
    for (const [id, k] of Object.entries(at)) if (this.at[id] && this.at[id] !== k && keys.has(k)) due.add(k);
    this.at = at;
    const busy = {};
    for (const p of ps) {
      const space = spaceByTab.get(p.tab);
      if (!p.terminal || !space) continue;
      busy[p.pane] = p.status === "working" || !(p.program?.shell || p.program?.agent);
      if (this.busy[p.pane] && !busy[p.pane]) this.sameRepo(at[space], keys).forEach((k) => due.add(k));
    }
    this.busy = busy;
    const returned = new Set();
    for (const m of ms) {
      const ready = m.layout === "ready";
      if (ready && this.ready[m.name] === false) returned.add(m.name);
      this.ready[m.name] = ready;
    }
    const active = window()?.active;
    for (const [key, machine] of placeByKey) {
      if (returned.has(machine)) due.add(key);
      if (active && (this.git[key] || this.unsure.has(key)) && !this.folded.has(machine)
        && now - (this.checked[key] ?? 0) > FALLBACK) due.add(key);
    }
    return due;
  }

  // `key` and the other places in its repo (a commit there moves their ahead/behind).
  sameRepo(key, keys) {
    const repo = this.git[key]?.repo;
    return [key, ...(repo ? [...keys].filter((k) => this.git[k]?.repo === repo) : [])];
  }

  // What `ws check` finds in each project in view: when it first shows, after a dialog
  // changed a project, and then every FALLBACK while the window is in front.
  checkProjects(now, cx) {
    const groups = new Set(this.groupOf.values());
    for (const g of Object.keys(this.findings)) if (!groups.has(g)) {
      delete this.findings[g];
      delete this.checkedProject[g];
    }
    const active = window()?.active;
    for (const g of groups) {
      const last = this.checkedProject[g];
      if (last !== undefined && !(active && now - last > FALLBACK)) continue;
      this.checkedProject[g] = now;
      const [on, root] = JSON.parse(g);
      cx.spawn(async cx => {
        try {
          const r = await tool("ws", ["-C", root, "check", "--json"], { cwd: root, on });
          this.findings[g] = r.code === 0 ? JSON.parse(r.stdout).findings.length : null;
        } catch {
          this.findings[g] = null;
        }
        cx.notify();
      });
    }
  }

  refreshMachines(cx) {
    cx.spawn(async cx => {
      try {
        const known = await coreMachines();
        if (known) {
          this.machines = known;
          this.machinesLoaded = true;
          // Another version may have re-paired the machine while this store was inactive.
          let repaired = false;
          for (const machine of known) {
            if (machine.state !== "connected" || !Object.hasOwn(this.reconnecting, machine.name)) continue;
            if (this.reconnecting[machine.name].busy) continue;
            delete this.reconnecting[machine.name];
            repaired = true;
          }
          if (repaired) this.save("machines.reconnecting", this.reconnecting);
          this.checkUpdates(known, cx);
        }
      } catch {}
      cx.notify();
    });
  }

  // checkUpdates compares each connected machine that is due (machineupdate.js)
  // with this computer, records it in shared KEYS.machineUpdates for the
  // header's Update and ws-git's dialog, and tells once of each new set of
  // versions behind, with a notice that opens the dialog.
  checkUpdates(known, cx) {
    const now = Date.now();
    for (const m of known) {
      if (this.updateChecks.has(m.name) || !checkDue(shared(KEYS.machineUpdates)?.[m.name], m, now)) continue;
      this.updateChecks.add(m.name);
      cx.spawn(async cx => {
        /** @type {{ report?: import("./machineupdate.js").Report, error?: string, core?: string }} */
        let found;
        try {
          const r = await tool("herdr-tools", ["update", "-check", "-on", m.name], { on: null, timeout: CHECK_TIMEOUT });
          if (r.code !== 0) throw new Error((r.stderr || r.stdout).trim().split("\n").at(-1) || `exit code ${r.code}`);
          found = { report: JSON.parse(r.stdout), core: m.version };
        } catch (e) {
          found = { error: String(e?.message ?? e), core: m.version };
        }
        this.updateChecks.delete(m.name);
        const all = shared(KEYS.machineUpdates) ?? {};
        const entry = entryOf(all[m.name], Date.now(), found);
        const sig = signature(entry.report);
        if (sig && sig !== entry.told) {
          entry.told = sig;
          notify({ title: `Update available on ${m.name}`, body: headline(entry.report), level: "info",
            action: { name: `${MODS.wsGit}.${noticeCommand(m.name)}` } });
        }
        setShared(KEYS.machineUpdates, { ...all, [m.name]: entry });
        cx.notify();
      });
    }
  }

  rebuilt(machine) {
    return machine?.state === "unreachable" && /^a different core answers there \("[^"]+"\)$/.test(machine.why ?? "");
  }

  reconnect(machine, cx) {
    const name = machine.name;
    if (this.reconnecting[name]?.busy) return;
    const state = this.reconnecting[name] ??= { machine, removed: false };
    state.busy = true;
    state.error = null;
    this.save("machines.reconnecting", this.reconnecting);
    cx.notify();
    cx.spawn(async cx => {
      try {
        const ask = async args => {
          const r = await hc([...args, "--json"]);
          if (r.code !== 0) {
            let error;
            try { error = JSON.parse(r.stdout || r.stderr).error?.message; } catch {}
            throw new Error(error || r.stderr || r.stdout || "Couldn't connect.");
          }
        };
        if (!state.removed) {
          await ask(["machine", "rm", name]);
          state.removed = true;
          this.save("machines.reconnecting", this.reconnecting);
        }
        const args = ["machine", "add"];
        if (machine.via) args.push("--via", machine.target);
        else args.push(machine.target);
        args.push("--name", name);
        if (machine.session) args.push("--session", machine.session);
        if (machine.temporary) args.push("--temp");
        await ask(args);
        this.folded.delete(name);
        this.save("machines.folded", [...this.folded]);
        delete this.reconnecting[name];
      } catch (e) {
        state.error = String(e.message ?? e);
        state.busy = false;
      }
      this.save("machines.reconnecting", this.reconnecting);
      this.refreshMachines(cx);
      cx.notify();
    });
  }

  // One look at a time, each place once however often it was asked for meanwhile.
  refreshGit(keys, cx) {
    for (const k of keys) this.pending.add(k);
    if (this.refreshing) return;
    this.refreshing = true;
    cx.spawn(async (cx) => {
      while (this.pending.size) {
        const keys = [...this.pending];
        this.pending.clear();
        let next = 0;
        await Promise.all(Array.from({ length: Math.min(AT_ONCE, keys.length) }, async () => {
          while (next < keys.length) await this.check(keys[next++], cx);
        }));
      }
      this.refreshing = false;
      cx.notify();
    });
  }

  // One place's ws project (once: it changes only with the place), then its git:
  // branch, ahead/behind, its repo. One run at a time, so a place holds at most two
  // of a machine core's running execs.
  async check(key, cx) {
    const [on, cwd] = JSON.parse(key);
    this.checked[key] = Date.now();
    this.unsure.delete(key);
    try {
      // A failed run (a broken task file) means no project to group by: the Repos panel
      // shows ws's own error. ws that can't start on a machine git then answers from is
      // not installed there: no project either. A machine away or busy is asked again.
      let unstarted = false;
      if (!(key in this.ws) || this.wsStale.has(key)) {
        try {
          const r = await tool("ws", ["-C", cwd, "where", "--json"], { cwd, on });
          this.ws[key] = r.code === 0 ? JSON.parse(r.stdout) : null;
          this.wsStale.delete(key);
        } catch (e) {
          if (e instanceof MachineAway || e instanceof MachineBusy) throw e;
          unstarted = true;
        }
      }
      // Ref-only reads avoid scanning the worktree or waking its index watch.
      // Two reads: a folder name may itself contain a newline.
      // Through execOn: with ws where, a place holds at most AT_ONCE of the machine core's execs.
      const [r, common] = await both(
        execOn("git", ["rev-parse", "--path-format=absolute", "--show-toplevel"], { cwd, on }),
        execOn("git", ["rev-parse", "--path-format=absolute", "--git-common-dir"], { cwd, on }),
      );
      if (unstarted) {
        this.ws[key] = null;
        this.wsStale.delete(key);
      }
      if (r.code !== 0 || common.code !== 0) {
        // Only git's own "no" is remembered as no repo; anything else is asked again.
        if (!/not a git repository/i.test(r.code !== 0 ? r.stderr : common.stderr)) {
          this.unsure.add(key);
          this.git[key] ??= null;
        } else this.git[key] = null;
        return;
      }
      // The repo's own .git folder names it; a worktree's top differs from it.
      const top = r.stdout.replace(/\n$/, ""), repo = common.stdout.replace(/\n$/, "");
      const [branch, counts] = await both(
        execOn("git", ["symbolic-ref", "-q", "HEAD"], { cwd, on }),
        execOn("git", ["rev-list", "--left-right", "--count", "HEAD...@{upstream}"], { cwd, on }),
      );
      const name = repoName(repo);
      const [ahead, behind] = counts.code === 0 ? counts.stdout.trim().split(/\s+/).map(Number) : [0, 0];
      const info = { name, branch: branch.code === 0 ? branch.stdout.trim().replace(/^refs\/heads\//, "") : "(detached)", ahead, behind, repo: JSON.stringify([on, repo]), linked: repo !== `${top}/.git` };
      this.git[key] = info;
      if (!on) this.watch(repo, cx);
    } catch {
      // Couldn't ask (the machine is away): keep what it showed, look again later.
      this.git[key] ??= null;
      this.unsure.add(key);
    }
  }

  watch(repo, cx) {
    if (this.watching.has(repo)) return;
    const pending = watchFolder(repo);
    this.watching.set(repo, pending);
    cx.spawn(async (cx) => {
      let current = pending;
      try {
        for (;;) {
          await current;
          if (this.watching.get(repo) !== current) return;
          const mine = JSON.stringify([null, repo]);
          const keys = Object.keys(this.git).filter((k) => this.git[k]?.repo === mine);
          if (!keys.length) break;
          this.refreshGit(keys, cx);
          current = watchFolder(repo);
          this.watching.set(repo, current);
        }
      } catch {}
      if (this.watching.get(repo) === current) this.watching.delete(repo);
    });
  }

  menu(w) {
    openOverlay({ mod: MODS.sidebar, kind: "popup", width: 216, height: 260, props: { menu: "space", space: w.id } });
  }

  orderingDue(now, ms) {
    return this.ordering && now - this.ordering.at >= 1000
      && this.ordering.machines.every(name => ms.some(m => m.name === name && m.layout === "ready"));
  }

  // Spaces in order: a ws project's under its root's space (or a ghost row), each worktree
  // space under its main checkout's. Rows carry `machine`; space rows also `w`, `g`, `tree`.
  ordered(sp, ms) {
    const { locations } = spaceLocations(sp, panes());
    const now = Date.now();
    const byId = new Map();
    const items = sp.map((w, i) => {
      const { key, cwd, machine } = locations[i];
      if (!this.shown.has(w.id) && ((key in this.git && key in this.ws) || now - (this.born[w.id] ??= now) > 1500))
        this.shown.add(w.id);
      const it = { id: w.id, machine, cwd, ws: this.ws[key] ?? null, git: this.git[key] ?? null };
      byId.set(w.id, { w, i, g: it.git, ws: it.ws });
      return it;
    });
    const arranged = arrange(items);
    this.groupOf = new Map(arranged.rows.flatMap(r => r.kind === "space" && r.group ? [[r.id, r.group]] : []));
    this.publish(arranged.rows, byId);
    const out = arranged.rows.map((r) => r.kind === "ghost" ? { ...r, ghost: true }
      : { ...byId.get(r.id), machine: byId.get(r.id).w.machine ?? null, tree: r.depth === 1, group: r.group, head: r.head });
    // Simulate the batch so later indexes include earlier moves. An attempted
    // write can lose a sync conflict: allow the echo to settle before retrying.
    const order = sp.map(w => w.id);
    const target = arranged.order;
    const key = JSON.stringify([order, target, ms]);
    if (order.every((id, i) => id === target[i])) {
      this.ordering = null;
    } else if (this.ordering?.key !== key || this.orderingDue(now, ms)) {
      const moved = new Set();
      this.ordering = { key, at: Date.now(), machines: [] };
      for (let i = 0; i < target.length; i++) {
        const from = order.indexOf(target[i]);
        if (from === i) continue;
        run("space.move", { id: target[i], index: i + 1 });
        moved.add(byId.get(target[i]).w.machine ?? null);
        order.splice(i, 0, order.splice(from, 1)[0]);
      }
      this.ordering.machines = [...moved];
    }
    // A ghost row shows once one of its spaces does.
    const shownGroups = new Set(out.filter(r => !r.ghost && r.group && this.shown.has(r.w.id)).map(r => r.group));
    return out.filter(r => r.ghost ? shownGroups.has(r.group) : this.shown.has(r.w.id));
  }

  // Each space's ws project for the agents list and the space menu (KEYS.wsSpaces), written
  // only when it changes: every write wakes every reader.
  publish(rows, byId) {
    const map = {};
    for (const r of rows) {
      if (r.kind !== "space" || !r.group) continue;
      const { ws } = byId.get(r.id);
      map[r.id] = { project: ws.project, task: ws.task, group: r.group };
    }
    const json = JSON.stringify(map);
    if (json === this.published) return;
    this.published = json;
    if (!checking()) setShared(WS_SPACES, map);
  }

  foldProject(group, cx) {
    this.projectsFolded.has(group) ? this.projectsFolded.delete(group) : this.projectsFolded.add(group);
    this.save("projects.folded", [...this.projectsFolded]);
    cx.notify();
  }

  // The rows, under a header per machine once one isn't this computer.
  grouped(t, collapsed, sp, ms, all, colorOf) {
    // A folded project shows its head only; the head counts its spaces and shows their most
    // urgent status, and is selected while it hides the active space.
    const members = new Map();
    for (const r of all) if (r.group && r.tree) members.set(r.group, [...(members.get(r.group) ?? []), r]);
    const rows = all.filter(r => !(r.tree && r.group && this.projectsFolded.has(r.group))).map(r => {
      if (!(r.ghost || r.head)) return r;
      const list = members.get(r.group) ?? [];
      const folded = this.projectsFolded.has(r.group);
      return { ...r, fold: { folded, count: list.length, status: topStatus(list.map(m => m.w.status)), hidesActive: folded && list.some(m => m.w.active) } };
    });
    const active = r => r.w?.active || r.fold?.hidesActive;
    const fromIndex = this.pressed === null ? -1 : sp.findIndex(s => s.id === this.pressed);
    const draw = (r, at) => {
      const fill = markFill(t, colorOf(r));
      if (r.ghost) return collapsed ? this.compactGhost(r, t, fill, at > 0) : this.ghost(r, t, fill);
      return collapsed ? this.compact(r, t, fill, at > 0) : this.row(r, t, fill, fromIndex, sp);
    };
    // Where the active space's row lands among the children this returns: the list scrolls by its direct
    // children, and machine headers, login notes and loading rows count too.
    this.activeAt = -1;
    let before = 0;
    const remote = [...new Set([...rows.map(r => r.machine).filter(Boolean), ...this.machines.map(m => m.name), ...Object.keys(this.reconnecting)])].sort();
    const loading = m => {
      const layout = ms.find(k => k.name === m)?.layout;
      return layout === "loading" || (!layout && this.machines.some(k => k.name === m && k.state === "connected"))
        || sp.some(s => (s.machine ?? null) === m && !this.shown.has(s.id));
    };
    const loadingRow = m => h_flex().id(`machine-loading-${m ?? "local"}`).h(28).flex_none().px(collapsed ? 0 : 8).items_center().when(collapsed, el => el.justify_center()).text_size(12).text_color(t.dim).child(collapsed ? "…" : "Loading…");
    if (!remote.length) {
      if (loading(null) && !rows.length) return [loadingRow(null)];
      this.activeAt = rows.findIndex(active);
      return rows.map(draw);
    }
    const machineNames = [null, ...remote];
    return machineNames.flatMap((m) => {
      const mine = rows.filter((r) => r.machine === m);
      const repair = this.reconnecting[m];
      const machine = this.machines.find(k => k.name === m) ?? repair?.machine;
      const connected = !m || machine?.state === "connected";
      const rebuilt = this.rebuilt(machine) || !!repair;
      const login = machine?.state === "needs_login" ? `hc machine login ${m}` : null;
      const logIn = () => openOverlay(loginDialog({ machine: m }));
      const report = m ? shared(KEYS.machineUpdates)?.[m]?.report : undefined;
      const updatable = connected && behind(report).length > 0;
      const update = () => openOverlay(updateDialog({ machine: m }));
      const folded = this.folded.has(m);
      const icon = svg(`mods/workspace-chrome/${m ? "server" : "monitor"}.svg`).size(13).flex_none();
      const badge = div().absolute().right(-3).bottom(-2).size(6).rounded(3).border_1().border_color(t.chrome).bg(connected ? t.ansi2 : t.dim);
      const head = h_flex().id(`machine-${m ?? "local"}`).h(26).flex_none().px(collapsed ? 0 : 8).gap(7).items_center().text_size(11).text_color(t.dim)
        .when(collapsed, el => el.mt(4).w(RAIL_CELL).justify_center().rounded(6).tooltip(login ? `${m} needs a login. Click to log in.`
          : updatable ? `${m}: ${headline(report)}. Click to update.`
          : m ? `${m} · ${connected ? "connected" : (machine?.state ?? "asleep").replace(/_/g, " ")}` : "This computer"))
        .cursor_pointer().hover(s => s.bg(t.hover))
        .when(Boolean(m), el => el.on_mouse_down("right", (_e, cx) => {
          cx.stop_propagation();
          openOverlay({ mod: MODS.sidebar, kind: "popup", width: 216, height: 80, props: { menu: "machine", machine: m } });
        }))
        .on_click((_e, cx) => {
          if (collapsed && login) { logIn(); return; }
          if (collapsed && updatable) { update(); return; }
          folded ? this.folded.delete(m) : this.folded.add(m);
          this.save("machines.folded", [...this.folded]);
          cx.notify();
        })
        .when(machine?.keeps_running_after_logout === false, el => el.child(div().id(`machine-logout-${m}`)
          .flex_none().text_color(t.blocked).tooltip("Agents stop when you disconnect. Click for the fix.")
          .on_click((_e, cx) => { cx.stop_propagation(); openOverlay({ mod: "machine-add", kind: "dialog", width: 560 }); }).child("⚠")))
        .when(!collapsed, el => el.child(icon))
        .when(collapsed, el => el.child(div().relative().flex_none().child(icon).when(Boolean(m), el => el.child(badge))
          .when(updatable, el => el.child(div().absolute().right(-3).top(-2).size(5).rounded_full().bg(t.accent)))))
        .when(!collapsed, el => el.child(div().flex_1().truncate().child(m ?? "This computer"))
          .when(!connected && !rebuilt && !login, el => el.child(div().flex_none().child((machine?.state ?? "asleep").replace(/_/g, " "))))
          .when(rebuilt, el => el.child(h_flex().flex_none().gap(3).items_center()
            .child(div().max_w(140).truncate().child(repair?.error || "rebuilt ·"))
            .child(div().id(`machine-connect-${m}`).text_color(repair?.error ? t.blocked : t.muted)
              .hover(s => s.text_color(t.foreground))
              .tooltip(repair?.error || "This machine was rebuilt or replaced. Click to connect to the new one.")
              .on_click((_e, cx) => { cx.stop_propagation(); this.reconnect(machine, cx); })
              .child(repair?.busy ? "Connecting…" : "Connect"))))
          .when(connected, el => el.child(div().id(`machine-add-${m ?? "local"}`).flex_none().px(4).rounded(4).hover(s => s.bg(t.hover).text_color(t.foreground))
            .on_click((_e, cx) => { cx.stop_propagation(); newSpace(m); }).child("+")))
          .child(div().size(6).rounded(3).flex_none().bg(connected ? t.ansi2 : t.dim))
          .child(svg(`mods/workspace-chrome/chevron-${folded ? "right" : "down"}.svg`).size(11).flex_none()));
      const empty = h_flex().id(`machine-new-${m ?? "local"}`).h(28).flex_none().px(collapsed ? 0 : 8).gap(7).items_center().rounded(7)
        .text_size(12).text_color(t.dim).hover(s => s.bg(t.hover).text_color(t.foreground))
        .on_click(() => newSpace(m))
        .when(collapsed, el => el.w(RAIL_CELL).rounded(6).justify_center().tooltip(`New space on ${m ?? "this computer"}`)
          .child(h_flex().size(18).rounded(5).border_1().border_color(t.dim).items_center().justify_center()
            .child(svg("mods/workspace-chrome/plus.svg").size(10))))
        .when(!collapsed, el => el.child(svg("mods/workspace-chrome/plus.svg").size(12)).child("New space there"));
      if (!collapsed && rebuilt) { before += 1; return [head]; }
      const cell = collapsed ? railCell : (el) => el;
      // Under the header, its text in line with the machine's name.
      const guidance = !collapsed && login ? [h_flex().h(28).flex_none().pl(28).pr(8).gap(4).items_center().text_size(11)
        .child(div().flex_1().min_w(0).truncate().text_color(t.blocked).child("Needs a login"))
        .child(h_flex().id(`machine-login-copy-${m}`).h(20).flex_none().px(5).items_center().rounded(5)
          .text_color(t.dim).cursor_pointer().hover(s => s.bg(t.hover).text_color(t.foreground))
          .tooltip(`Copy ${login}`)
          .on_click((_e, cx) => { cx.write_to_clipboard(login); this.copiedLogin = login; cx.notify(); })
          .child(this.copiedLogin === login ? "Copied" : "Copy"))
        .child(h_flex().id(`machine-login-${m}`).h(20).flex_none().px(7).items_center().rounded(5)
          .border_1().border_color(t.input).bg(t.raised).text_color(t.foreground).cursor_pointer().hover(s => s.bg(t.hover))
          .tooltip("With an SSH key or a password")
          .on_click(logIn)
          .child("Log in"))]
        : !collapsed && updatable ? [h_flex().h(28).flex_none().pl(28).pr(8).gap(4).items_center().text_size(11)
          .child(div().id(`machine-update-why-${m}`).flex_1().min_w(0).truncate().text_color(t.accent).tooltip(headline(report)).child("Update available"))
          .child(h_flex().id(`machine-update-${m}`).h(20).flex_none().px(7).items_center().rounded(5)
            .border_1().border_color(t.input).bg(t.raised).text_color(t.foreground).cursor_pointer().hover(s => s.bg(t.hover))
            .tooltip(`Bring ${m} up to this computer`)
            .on_click(update)
            .child("Update"))] : [];
      const items = [cell(head), ...guidance, ...(folded ? [] : mine.length ? mine.map(draw) : [loading(m) ? loadingRow(m) : cell(empty)])];
      const first = folded ? -1 : mine.findIndex(active);
      if (first >= 0) this.activeAt = before + 1 + guidance.length + first;
      before += items.length;
      return items;
    });
  }

  // Only what's unusual, after the name: "herdr \u00b7 spike \u21912 \u21931". The repo or
  // branch goes when the name already says it (a worktree is named after its branch),
  // and master/main go: nearly every space is on one. When the row is full, it
  // and the name both start from their text's width and give way in proportion.
  gitTail(g, tree, name, t) {
    const raw = g.branch ?? "detached";
    const fullName = name.toLowerCase();
    const emoji = EMOJI.exec(name)?.[0];
    const label = emoji ? name.slice(emoji.length).trim().toLowerCase() : fullName;
    const same = (a) => {
      const text = a.toLowerCase();
      return text === fullName || text === label;
    };
    const branch = same(raw) || raw === "master" || raw === "main" ? "" : raw;
    const repo = tree || same(g.name) ? "" : g.name;
    const where = [repo, branch].filter(Boolean).join(" \u00b7 ");
    return h_flex()
      .flex_auto()
      .min_w(where ? SIDE_MIN : 0)
      .gap(5)
      .justify_end()
      .items_center()
      .text_size(11.5)
      .text_color(t.dim)
      .when(Boolean(where), (el) => el.child(div().min_w(0).max_w(110).truncate().tooltip(where).child(where)))
      .when(g.ahead > 0, (el) => el.child(div().flex_none().child(`\u2191${g.ahead}`)))
      .when(g.behind > 0, (el) => el.child(div().flex_none().child(`\u2193${g.behind}`)));
  }

  // A project head's fold button, and while folded its space count and most urgent status.
  foldControl(r, t) {
    const { folded, count, status } = r.fold;
    return h_flex().flex_none().gap(5).items_center().text_size(11.5).text_color(t.dim)
      .when(folded, el => el.child(div().child(String(count)))
        .when(Boolean(status), el => el.child(div().text_color(tone(t, status)).child(glyph(status)))))
      .child(div().id(`project-fold-${r.group}`).px(2).rounded(4).cursor_pointer()
        .tooltip(folded ? "Show the project's spaces" : "Fold the project")
        .hover(s => s.bg(t.hover).text_color(t.foreground))
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .on_click((_e, cx) => { cx.stop_propagation(); this.foldProject(r.group, cx); })
        .child(svg(`mods/workspace-chrome/chevron-${folded ? "right" : "down"}.svg`).size(11)));
  }

  // A project head's pencil, which opens its repositories, and what `ws check` found there.
  projectControl(group, root, machine, t) {
    const found = this.findings[group];
    return h_flex().flex_none().gap(4).items_center().text_size(11.5).text_color(t.dim)
      .when(found > 0, el => el.child(div().id(`project-check-${group}`).flex_none().text_color(t.blocked)
        .tooltip(`ws check: ${found} ${found === 1 ? "problem" : "problems"}. Click to see ${found === 1 ? "it" : "them"}.`)
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .on_click((_e, cx) => { cx.stop_propagation(); openRepos(root, machine); })
        .child(`\u26a0 ${found}`)))
      .child(div().id(`project-edit-${group}`).px(2).rounded(4).cursor_pointer()
        .tooltip("Repositories of the project")
        .hover(s => s.bg(t.hover).text_color(t.foreground))
        .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .on_click((_e, cx) => { cx.stop_propagation(); openRepos(root, machine); })
        .child(svg("mods/workspace-chrome/square-pen.svg").size(11)));
  }

  // The head of a project whose root has no space: click to open one there.
  ghost(r, t, fill) {
    const letters = lettersOn();
    return h_flex().id(`project-${r.group}`).px(8).h(30).flex_none().gap(9).items_center().rounded(7)
      .when(r.fold.hidesActive, el => el.bg(t.selected))
      .when(!r.fold.hidesActive, el => el.hover(s => s.bg(t.hover)))
      .cursor_pointer().tooltip(`${r.root}: not open. Click to open it.`)
      .on_click(() => run("space.new", { name: r.project, folder: r.root, machine: r.machine ?? "" }))
      .child(div().flex_none().opacity(0.55).child(letters ? letterMark(r.project, fill, 18, 10.5)
        : h_flex().w(15).items_center().justify_center().child(div().size(9).rounded(3).bg(fill))))
      .child(div().flex_1().min_w(SIDE_MIN).truncate().text_color(t.dim).child(r.project))
      .child(this.projectControl(r.group, r.root, r.machine, t))
      .child(this.foldControl(r, t));
  }

  row(r, t, fill, fromIndex, sp) {
    const { w, i, g, tree } = r;
    const on = w.active || r.fold?.hidesActive;
    const emoji = EMOJI.exec(w.name)?.[0];
    const letters = lettersOn();
    return v_flex()
      .relative()
      .id(`space-${w.id}`)
      .px(8)
      .h(tree ? 28 : 30)
      .flex_none()
      .justify_center()
      .rounded(7)
      .when(on, (el) => el.bg(t.selected))
      .when(!on, (el) => el.hover((s) => s.bg(t.hover)))
      .when(this.pressed === w.id && this.over !== w.id, (el) => el.opacity(0.5))
      .when(this.pressed !== null && this.over === w.id && this.pressed !== w.id, (el) => el.child(
        div().absolute().left(0).right(0).h(2).bg(t.accent)
          .when(fromIndex < i, line => line.bottom(0))
          .when(fromIndex > i, line => line.top(0)),
      ))
      .on_mouse_down("left", () => {
        this.pressed = w.id;
        this.over = w.id;
      })
      .on_mouse_move((_e, cx) => {
        if (this.pressed === null) return;
        const source = sp.find(s => s.id === this.pressed);
        const over = source && (source.machine ?? null) === (w.machine ?? null) ? w.id : null;
        if (this.over !== over) {
          this.over = over;
          cx.notify();
        }
      })
      .on_mouse_up("left", (_e, cx) => {
        const from = this.pressed;
        const over = this.over;
        this.pressed = null;
        this.over = null;
        if (from !== null && over === w.id && from !== w.id) {
          const index = spaces().findIndex(s => s.id === w.id);
          if (index !== -1) run("space.move", { id: from, index: index + 1 });
        } else if (from === w.id) run("space.select", { id: w.id });
        cx.notify();
      })
      .on_mouse_down("right", () => this.menu(w))
      .child(
        h_flex()
          .gap(9)
          .items_center()
          .when(Boolean(tree), el => el.pl(22).child(svg("mods/workspace-chrome/branch.svg").size(13).flex_none()
            .text_color(r.group ? fill : t.dim)))
          .when(!tree && letters, el => el.child(letterMark(w.name, fill, 18, 10.5)))
          .when(!tree && !letters, el => el.child(h_flex().w(15).flex_none().items_center().justify_center()
            .child(emoji ? div().text_size(13).child(emoji) : div().size(9).rounded(3).bg(fill))))
          .child(div().flex_initial().min_w(SIDE_MIN).truncate().text_color(on ? t.foreground : t.muted).child(emoji && !tree ? w.name.slice(emoji.length).trimStart() : w.name))
          .child(g ? this.gitTail(g, tree, w.name, t) : div().flex_1())
          .when(Boolean(r.group) && !tree, el => el.child(this.projectControl(r.group, r.ws.root, w.machine ?? null, t)))
          .when(Boolean(r.fold), el => el.child(this.foldControl(r, t))),
      );
  }

  compact(r, t, fill, after) {
    const { w } = r;
    const emoji = EMOJI.exec(w.name)?.[0];
    const member = r.group && r.tree;
    return this.railGroup(r, t, after, h_flex()
      .id(`space-${w.id}`)
      .relative()
      .w(RAIL_CELL)
      .h(26)
      .rounded(6)
      .justify_center()
      .items_center()
      .when(w.active, (el) => el.bg(t.selected))
      .when(!w.active, (el) => el.hover((s) => s.bg(t.hover)))
      .on_click(() => run("space.select", { id: w.id }))
      .on_mouse_down("right", () => this.menu(w))
      .when(r.fold?.hidesActive, (el) => el.bg(t.selected))
      .tooltip(member ? `${r.ws.project} › ${w.name}` : r.fold?.folded ? `${w.name} (${r.fold.count} more)` : w.name)
      // The same mark as the open list (the color dot a size up), so a folded space is still recognised.
      // A project's members get a smaller one: they sit under their project's.
      .child(lettersOn() ? letterMark(w.name, fill, member ? 14 : 18, member ? 8.5 : 10.5)
        : emoji ? div().text_size(member ? 12 : 14).child(emoji)
        : div().size(member ? 8 : 12).rounded(member ? 3 : 4).bg(fill).opacity(w.active ? 1 : 0.75))
      .child(div().absolute().right(2).text_size(10).text_color(tone(t, r.fold?.folded ? r.fold.status : w.status))
        .child(glyph(r.fold?.folded ? r.fold.status : w.status))));
  }

  // A rail cell; a project's head gets a line above it when something comes before.
  railGroup(r, t, after, cell) {
    const head = r.ghost || r.head;
    return v_flex().flex_none().items_center()
      .when(head && after, el => el.child(div().w(20).h(1).mt(3).mb(3).bg(t.border)))
      .child(railCell(cell));
  }

  compactGhost(r, t, fill, after) {
    return this.railGroup(r, t, after, h_flex().id(`project-${r.group}`).w(RAIL_CELL).h(26).rounded(6)
      .justify_center().items_center().cursor_pointer()
      .when(r.fold.hidesActive, el => el.bg(t.selected))
      .when(!r.fold.hidesActive, el => el.hover(s => s.bg(t.hover)))
      .tooltip(`${r.project}: not open. Click to open it.`)
      .on_click(() => run("space.new", { name: r.project, folder: r.root, machine: r.machine ?? "" }))
      .child(div().opacity(0.55).child(lettersOn() ? letterMark(r.project, fill, 18, 10.5) : div().size(12).rounded(4).bg(fill))));
  }

  // A project's spaces share its color ("project.colors", by group); other spaces have their
  // own ("space.colors"). A new one gets the least used color, a project counting once.
  rows(t, collapsed, sp) {
    const ms = machines();
    const rows = this.ordered(sp, ms);
    const colors = { .../** @type {any} */ (shared("space.colors") ?? {}) };
    const projectColors = { .../** @type {any} */ (shared("project.colors") ?? {}) };
    const groupOf = this.groupOf;
    const groups = new Set(groupOf.values());
    let changed = false, projectsChanged = false;
    // Absent spaces can be on a machine whose layout has not loaded yet; a project's spaces
    // are known once ws answered for every place.
    if (sp.length && this.machinesLoaded && ms.length && ms.every(m => m.layout === "ready")
      && this.machines.every(m => m.state === "connected" && ms.some(slot => slot.name === m.name))) {
      const ids = new Set(sp.filter(p => !groupOf.has(p.id)).map(p => p.id));
      for (const id of Object.keys(colors)) {
        if (ids.has(id)) continue;
        delete colors[id];
        changed = true;
      }
      if (spaceLocations(sp, panes()).locations.every(l => l.key in this.ws)) {
        for (const group of Object.keys(projectColors)) {
          if (groups.has(group)) continue;
          delete projectColors[group];
          projectsChanged = true;
        }
      }
    }
    const counts = new Map(PALETTE.map(([token]) => [token, 0]));
    for (const color of [...Object.values(colors), ...Object.values(projectColors)]) if (counts.has(color)) counts.set(color, counts.get(color) + 1);
    const least = () => {
      let color = DEFAULT_COLOR;
      for (const [token, count] of counts) if (count < counts.get(color)) color = token;
      counts.set(color, counts.get(color) + 1);
      return color;
    };
    for (const group of groups) {
      if (projectColors[group]) continue;
      projectColors[group] = least();
      projectsChanged = true;
    }
    for (const p of sp) {
      if (groupOf.has(p.id) || colors[p.id] || p.name === "~") continue;
      colors[p.id] = least();
      changed = true;
    }
    if (changed) setShared("space.colors", colors);
    if (projectsChanged) setShared("project.colors", projectColors);
    const colorOf = r => r.group ? projectColors[r.group] : colors[r.w.id];
    return this.grouped(t, collapsed, sp, ms, rows, colorOf);
  }
}
