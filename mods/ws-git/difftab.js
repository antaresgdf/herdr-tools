// The diff tab: one file's change in a Herdr tab of the space, wide enough
// for the code (difftabs.js says which tab a diff goes to).
import { div } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { checking, focused, panes, props, run, setShared, shared, spaces, theme } from "herdr";
import { diffModel, diffView } from "./diff.js";
import { diffArgs, diffKey, diffSide, diffTabName, liveRegistry, placeDiff, sameRoot } from "./difftabs.js";
import { wsJSON } from "./ws.js";
import { iconButton, note, spinner, split, EDGE } from "./ui.js";
import { MODS } from "./contracts.js";
import { onMain } from "./navigation.js";
import { DiskWatch, places, gitMatters } from "./watch.js";

// Shared keys of this mod's copies.
const TABS = "ws-git.diffs"; // the open diff tabs: {pane: {key}}
const REQUEST = "ws-git.diff"; // the next diff for a diff tab: {pane, diff, at}
const CHANGED = "ws-git.changed"; // the Repos panel changed a repository: {machine, dir, at}

// A tab or icon button has 6 px before its glyph: this puts the glyph on the EDGE.
const ICON_INSET = EDGE - 6;

// openDiff shows a diff in the shown space's diff tab, or in a new one.
export function openDiff(diff) {
  const space = spaces().find((s) => s.active);
  if (!space) return;
  const tabs = new Set(space.tabs.map((t) => t.id));
  const registry = /** @type {Record<string, {key: string}>} */ (shared(TABS) ?? {});
  const open = panes().filter((p) => p.mod === MODS.wsGit && tabs.has(p.tab) && registry[p.pane])
    .map((p) => ({ pane: p.pane, tab: p.tab, key: registry[p.pane].key }));
  const place = placeDiff(open, diffKey(diff));
  if (place.action === "open") {
    onMain(["tab.new", { name: diffTabName(diff), space: space.id, mod: MODS.wsGit, props: { view: "diff", diff }, focus: true }]);
    return;
  }
  const steps = [];
  if (place.action === "reuse") steps.push({ key: REQUEST, value: { pane: place.pane, diff, at: Date.now() } });
  onMain(...steps, ["tab.select", { id: place.tab }], ["pane.focus", { pane: place.pane }]);
}

// markChanged tells the diff tabs of dir on machine to read their diff again.
export function markChanged(machine, dir) {
  setShared(CHANGED, { machine, dir, at: Date.now() });
}

export class DiffTab {
  constructor(cx) {
    this.diff = props().diff;
    this.pane = null;
    this.tab = null;
    this.registered = null; // the key in TABS, when it is there
    this.named = null; // the name given to the tab
    this.shown = false; // the tab was the space's shown one at the last render
    // Requests and changes from before this copy started are old.
    this.requestAt = Date.now();
    this.changedAt = /** @type {any} */ (shared(CHANGED))?.at ?? 0;
    this.seq = 0;
    this.loading = false;
    this.error = null;
    this.data = null;
    this.model = null;
    this.disk = new DiskWatch((paths, cx) => this.diskChanged(paths, cx));
    this.root = null; // the project or task root whose repositories the places are of
    /** @type {import("./watch.js").Place[]} */
    this.places = []; // the diff's repository (watch.js)
    if (!checking()) this.load(cx);
  }

  // follow keeps the repository of a shown uncommitted change followed: its
  // folder, and the .git folder of a worktree. A commit's diff does not change.
  follow(cx) {
    const d = this.diff;
    if (!this.shown || d.hash || d.machine !== null) {
      this.disk.stop();
      this.root = null;
      return;
    }
    this.disk.start(cx);
    const root = `${d.dir}\0${d.repo}`;
    if (root === this.root) return;
    this.root = root;
    cx.spawn(async (cx) => {
      let found = [];
      try {
        const status = await wsJSON(d.dir, ["status", "--json"], { on: null });
        const path = status.repos.find((r) => r.repo === d.repo)?.path;
        if (path) found = await places([path]);
      } catch { /* ↻ and the next show read the diff */ }
      if (this.root !== root) return;
      this.places = found;
      this.disk.follow([...new Set(found.flatMap((p) => [p.real, p.git]).filter(Boolean))]);
      cx.notify(); // the watches start from render
    });
  }

  // diskChanged reads the diff again when its file changed, or what Git has staged.
  async diskChanged(paths, cx) {
    const [repo] = this.places;
    const file = `${repo?.real}/${this.diff.path}`;
    const git = (path) => repo?.git && (path === repo.git || path.startsWith(`${repo.git}/`)) && gitMatters(path, this.places);
    if (paths.some((path) => path === file || path === repo?.real || git(path))) await this.read(cx);
  }

  // load reads the diff and shows that it does. It runs during render too, where
  // cx.notify() is not allowed: cx.spawn starts it at once.
  load(cx) {
    // A tab from before diffs named their machine does not say it.
    if (this.diff.machine === undefined) {
      this.error = "This diff tab does not say which machine it is of: open the diff again from Repos.";
      return;
    }
    this.loading = true;
    this.error = null;
    cx.spawn(async (cx) => this.read(cx));
  }

  // read reads the diff; only the newest read lands, and what is shown stays until then.
  async read(cx) {
    const seq = ++this.seq, diff = this.diff;
    try {
      const data = await wsJSON(diff.dir, diffArgs(diff), { on: diff.machine });
      if (seq !== this.seq) return;
      if (!Array.isArray(data?.lines)) throw new Error("ws printed an unknown diff format: install the herdr-tools release these mods came with");
      this.data = data;
      this.model = diffModel(data.lines);
      this.error = null;
    } catch (e) {
      if (seq !== this.seq) return;
      this.data = null;
      this.model = null;
      this.error = e.message;
    }
    this.loading = false;
    cx.notify();
  }

  // claim finds this copy's pane: a new tab has the keyboard, a restored one
  // is the only diff pane no copy owns.
  claim() {
    if (this.pane) return;
    const registry = shared(TABS) ?? {};
    const free = panes().filter((p) => p.mod === MODS.wsGit && !registry[p.pane]);
    const pane = free.find((p) => p.pane === focused()?.pane) ?? (free.length === 1 ? free[0] : null);
    this.pane = pane?.pane ?? null;
  }

  // sync runs at the start of render: it follows requests and changes,
  // names the tab and records it. No cx.notify() here.
  sync(cx) {
    if (checking()) return;
    this.claim();
    if (!this.pane) {
      // Whether the tab shows is not known without its pane: it follows the disk all the same.
      this.shown = true;
      this.follow(cx);
      return;
    }
    const req = /** @type {any} */ (shared(REQUEST));
    if (req?.pane === this.pane && req.at > this.requestAt) {
      this.requestAt = req.at;
      this.diff = req.diff;
      this.data = null;
      this.model = null;
      this.load(cx);
    }
    const changed = /** @type {any} */ (shared(CHANGED));
    if (changed && changed.at > this.changedAt) {
      this.changedAt = changed.at;
      if (sameRoot(this.diff, changed.machine, changed.dir)) this.load(cx);
    }
    this.tab = panes().find((p) => p.pane === this.pane)?.tab ?? null;
    // Shown again: the files may have changed meanwhile.
    const shown = Boolean(spaces().some((s) => s.active && s.tabs.some((t) => t.id === this.tab && t.active)));
    if (shown && !this.shown && (this.data || this.error)) this.load(cx);
    this.shown = shown;
    this.follow(cx);
    // The pane's header names the file in its repository, the tab the file and the side.
    const name = diffTabName(this.diff);
    if (this.tab && name !== this.named) {
      this.named = name;
      run("pane.rename", { pane: this.pane, name: `${this.diff.repo}/${this.diff.path}` });
      run("tab.rename", { id: this.tab, name });
    }
    const key = diffKey(this.diff);
    if (key !== this.registered) {
      this.registered = key;
      setShared(TABS, liveRegistry(shared(TABS), new Set(panes().map((p) => p.pane)), this.pane, { key }));
    }
  }

  closeView() {
    this.disk.stop();
    if (!this.pane || checking()) return;
    const live = new Set(panes().map((p) => p.pane));
    live.delete(this.pane);
    setShared(TABS, liveRegistry(shared(TABS), live));
  }

  render(cx) {
    this.sync(cx);
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const d = this.diff;
    const [folder, name] = split(d.path);
    const old = this.data?.file?.old_path;
    const subtitle = [d.repo, diffSide(d), old ? `${old} → ${d.path}` : folder].filter(Boolean).join(" · ");
    return v_flex().id("ws-diff-tab").size_full().min_h(0).overflow_hidden().bg(t.surface).text_color(t.foreground).text_size(12.5)
      .child(h_flex().flex_none().pl(EDGE).pr(ICON_INSET).py(6).gap(6).items_center()
        .child(v_flex().flex_1().min_w(0)
          .child(div().text_size(13).font_semibold().truncate().child(name))
          .child(div().text_size(11).text_color(t.dim).truncate().child(subtitle)))
        .when(this.loading, (el) => el.child(h_flex().role("status").child(spinner(t))))
        .child(iconButton(t, "ws-diff-reload", "↻", "Refresh", (_e, cx) => this.load(cx), { disabled: this.loading })))
      .when(Boolean(this.error), (el) => el.child(div().px(EDGE).pb(6).role("alert").child(note(t, this.error, t.blocked))))
      .child(this.body(t));
  }

  body(t) {
    const d = this.data;
    if (!d) return div().flex_1();
    const line = (text) => div().px(EDGE).py(6).child(note(t, text, t.dim));
    if (d.binary) return v_flex().flex_1().child(line("Binary file · no text diff"));
    if (d.lines.length === 0) return v_flex().flex_1().child(line("No text change: mode or type only, or an empty file"));
    return v_flex().flex_1().min_h(0).border_t(1).border_color(t.border)
      .child(diffView("ws-diff", this.model, t))
      .when(Boolean(d.truncated), (el) => el.child(line("Truncated: long lines are cut and only the first 1,500 lines are shown.")));
  }
}
