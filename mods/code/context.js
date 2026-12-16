// Where the editor works and how its copies find each other.
//
// A workspace is a space's folder as the Explorer shows it: the ws task or
// project, else the Git repository, else the folder (io.workspaceRoot).
// Each space file has an editor pane in a Herdr tab. FILES lists them by pane.
// A single click replaces the previous clean preview tab.
import { spaces, panes, shared, setShared, run, notify } from "herdr";
import { onMain, spaceFocus } from "./navigation.js";
import { workspaceRoot } from "./io.js";
import * as nav from "./lib/history.js";
import * as requests from "./lib/requests.js";
import { BLOCKS, KEYS, MODS } from "./contracts.js";

export const FILES = KEYS.codeFiles; // {pane: {path, machine, space, preview, dirty}}
export const REQUESTS = "code.requests"; // queue (lib/requests.js) of {pane | path, line?, column? (1-based), index?, pin?, edits?, save?}
export const PANEL = "code.panel"; // {tab, query?, locations?, stamp}: what the panel shows next
export const RECENT = "code.recent"; // {recentKey(machine, root): [paths]}, most recent first
export const NAV = "code.nav"; // {space: {back, forward}}: Go Back / Go Forward places
export const EDITS = "code.edits"; // {space: [places]}: where text was changed, most recent last

// PANEL_BLOCK is the panel's block id in the layout's BLOCKS.panelBody stack.
export const PANEL_BLOCK = BLOCKS.codePanel;

const roots = new Map(); // `${machine}\0${dir}` → Promise<{root, name}>

export const newId = () => `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;

// spaceOf returns the space with id, or the shown one.
export function spaceOf(id) {
  const all = spaces();
  return all.find((s) => s.id === id) ?? all.find((s) => s.active) ?? null;
}

// contextDir is where the space works now: its focused terminal's folder
// when the focus is in it, else its first terminal's, else its own folder.
export function contextDir(space) {
  const f = spaceFocus();
  if (f?.space === space.id && f.cwd) return f.cwd;
  const tabs = new Set(space.tabs?.map((t) => t.id));
  const pane = panes().find((p) => tabs.has(p.tab) && p.cwd);
  return pane?.cwd ?? space.folder ?? null;
}

// workspaceOf resolves a space's workspace: {root, name, machine}.
export async function workspaceOf(space) {
  const dir = contextDir(space);
  if (!dir) return null;
  const machine = space.machine ?? null;
  const key = `${machine}\0${dir}`;
  if (!roots.has(key)) roots.set(key, workspaceRoot(dir, machine).catch((e) => { roots.delete(key); throw e; }));
  return { ...(await roots.get(key)), machine };
}

// liveFiles lists the open files of a space whose panes still exist:
// [{pane, tab, path, machine, preview, dirty}].
export function liveFiles(spaceId) {
  const space = spaceOf(spaceId);
  if (!space) return [];
  const tabs = new Set(space.tabs?.map((t) => t.id));
  const out = [];
  for (const [pane, entry] of Object.entries(shared(FILES) ?? {})) {
    const p = panes().find((x) => x.pane === pane && x.mod === MODS.code);
    if (p && tabs.has(p.tab)) out.push({ ...entry, pane, tab: p.tab });
  }
  return out;
}

// activeFile is the file of the space's focused editor pane, or null.
export function activeFile(spaceId) {
  const f = spaceFocus();
  if (!f?.pane || (spaceId && f.space !== spaceId)) return null;
  return (shared(FILES) ?? {})[f.pane]?.path ?? null;
}

// openFile shows a file in its own tab of the space: the tab it already
// has, else a new one; a preview replaces the space's clean preview tab.
// The file's pane gets the keyboard. A space that was closed gives way to the
// shown one, but not to one on another machine: there the same path is another file.
export function openFile({ space: spaceId, root, machine = null, path, line = null, column = null, preview = false }) {
  const space = spaceOf(spaceId);
  if (!space) return;
  if ((space.machine ?? null) !== machine) {
    const where = machine ?? "this computer";
    notify({ title: `Cannot open ${path.slice(path.lastIndexOf("/") + 1)}`, body: `It is on ${where}, and its space is closed: open a space on ${where} first.`, level: "info" });
    return;
  }
  const files = liveFiles(space.id);
  const open = files.find((f) => f.path === path && (f.machine ?? null) === machine);
  if (open) {
    onMain(request({ pane: open.pane, line, column, pin: !preview }),
      ["tab.select", { id: open.tab }], ["pane.focus", { pane: open.pane }]);
    return;
  }
  let index = null;
  const steps = [];
  const old = preview ? files.find((f) => f.preview && !f.dirty) : null;
  if (old && (space.tabs?.length ?? 0) > 1) {
    index = space.tabs.findIndex((t) => t.id === old.tab);
    steps.push(["tab.close", { id: old.tab, confirmed: true }]);
  }
  onMain(...steps, request({ path, machine, line, column, index }), ["tab.new", {
    name: path.slice(path.lastIndexOf("/") + 1), space: space.id, mod: MODS.code,
    props: { view: "editor", id: newId(), path, machine, root, space: space.id, preview }, focus: true,
  }]);
}

function request(req) {
  return { key: REQUESTS, value: requests.post(shared(REQUESTS), req) };
}

// postRequest asks an editor copy (by pane, or a new one by path) to act.
export function postRequest(req) {
  setShared(REQUESTS, request(req).value);
}

// takeRequests returns the requests for a copy it has not handled yet.
export function takeRequests(isMine, handled) {
  return requests.take(shared(REQUESTS), isMine, handled);
}

// claimPane finds the pane of a new editor copy: the code pane no other
// copy owns, the focused one first (a new tab has the keyboard).
export function claimPane(spaceId) {
  const owned = new Set(Object.keys(shared(FILES) ?? {}));
  const space = spaceOf(spaceId);
  const tabs = new Set(space?.tabs?.map((t) => t.id));
  const free = panes().filter((p) => p.mod === MODS.code && tabs.has(p.tab) && !owned.has(p.pane));
  return (free.find((p) => p.focused) ?? (free.length === 1 ? free[0] : null))?.pane ?? null;
}

// registerFile records (or updates) an open file; files whose pane is gone
// are forgotten.
export function registerFile(pane, entry) {
  const live = new Set(panes().map((p) => p.pane));
  const files = {};
  for (const [p, e] of Object.entries(shared(FILES) ?? {})) if (live.has(p)) files[p] = e;
  files[pane] = { ...files[pane], ...entry };
  setShared(FILES, files);
}

export function unregisterFile(pane) {
  const files = { .../** @type {any} */ (shared(FILES) ?? {}) };
  if (!(pane in files)) return;
  delete files[pane];
  setShared(FILES, files);
}

// recentKey names a workspace's place in RECENT and caches: one root on two machines is two places.
/** @param {string | null} machine @param {string} root */
export function recentKey(machine, root) {
  return machine ? `${machine}:${root}` : root;
}

/** @param {string | null} machine @param {string} root @param {string} rel */
export function rememberRecent(machine, root, rel) {
  const key = recentKey(machine, root);
  const all = /** @type {any} */ (shared(RECENT) ?? {});
  const list = [rel, ...(all[key] ?? []).filter((p) => p !== rel)].slice(0, 50);
  setShared(RECENT, { ...all, [key]: list });
}

// showPanel shows the editor's panel with one of its tabs ("files",
// "search", "problems", "references"); extra goes to that tab.
export function showPanel(tab, extra = {}) {
  setShared(PANEL, { tab, ...extra, stamp: Date.now() + Math.random() });
  run("layout.select", { stack: BLOCKS.panelBody, child: PANEL_BLOCK });
  run("layout.show", { id: BLOCKS.panel });
}

// navRecord notes the place before a jump in the space's history.
export function navRecord(spaceId, place) {
  const all = /** @type {any} */ (shared(NAV) ?? {});
  setShared(NAV, { ...all, [spaceId]: nav.record(all[spaceId] ?? nav.empty(), place) });
}

// navState says whether Go Back / Go Forward have somewhere to go.
export function navState(spaceId) {
  const s = (shared(NAV) ?? {})[spaceId];
  return { back: Boolean(s?.back?.length), forward: Boolean(s?.forward?.length) };
}

// editRecord notes where text was changed, for Go to Last Edit Location.
export function editRecord(spaceId, place) {
  const all = /** @type {any} */ (shared(EDITS) ?? {});
  const list = (all[spaceId] ?? []).filter((p) => !(p.path === place.path && Math.abs(p.line - place.line) < 2));
  setShared(EDITS, { ...all, [spaceId]: [...list, place].slice(-50) });
}

export function lastEdit(spaceId) {
  const list = (shared(EDITS) ?? {})[spaceId] ?? [];
  return list[list.length - 1] ?? null;
}

// navGo goes back (by < 0) or forward from `current`; returns the place to
// open, or null.
export function navGo(spaceId, by, current) {
  const all = /** @type {any} */ (shared(NAV) ?? {});
  const r = (by < 0 ? nav.back : nav.forward)(all[spaceId] ?? nav.empty(), current);
  if (!r.to) return null;
  setShared(NAV, { ...all, [spaceId]: r.state });
  return r.to;
}
