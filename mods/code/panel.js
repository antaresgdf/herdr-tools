// The editor's side panel, a block of the layout's BLOCKS.panelBody stack:
// Files (explorer.js), Search (find in files with ripgrep), Problems (the
// language servers' diagnostics) and References (results of Find All
// References and of several definitions). It follows the shown space.
import { div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input, v_virtual_list } from "gpui-base";
import { theme, focused, shared, setShared, checking, layout } from "herdr";
import { Explorer } from "./explorer.js";
import { LspClient } from "./lsp.js";
import { Replies } from "./dialogs.js";
import * as io from "./io.js";
import { relative } from "./lib/paths.js";
import { diagnosticCounts } from "./lib/status.js";
import { FILES, PANEL, PANEL_BLOCK, spaceOf, workspaceOf, openFile } from "./context.js";
import { icon, toolButton, textToggle, rangeText, severityColor } from "./widgets.js";
import { fill, spinner } from "./ui.js";
import { BLOCKS } from "./contracts.js";

const TABS = [["files", "Files"], ["search", "Search"], ["problems", "Problems"], ["references", "References"]];
const ROW = 22;

function findNode(node, id) {
  if (!node || typeof node !== "object") return null;
  if (node.id === id) return node;
  for (const child of node.children ?? []) {
    const found = findNode(child, id);
    if (found) return found;
  }
  return null;
}

export function panelShown() {
  const root = layout();
  const panel = findNode(root, BLOCKS.panel), body = findNode(root, BLOCKS.panelBody);
  return Boolean(panel && !panel.hidden && body?.active === PANEL_BLOCK);
}


// How long the Files panel waits before it asks again for a workspace whose machine was away or busy.
const FOLLOW_RETRY = 5000;
// How long a machine whose language servers cannot be reached (--via) rests before the panel asks again.
const REFUSED_RETRY = 5 * 60_000;
export class Panel {
  constructor(cx) {
    this.handle = cx.focus_handle();
    this.replies = new Replies();
    this.tab = localStorage.getItem("tab") ?? "files";
    this.explorer = new Explorer(this);
    this.search = { query: InputState.new({ placeholder: "Search" }), include: InputState.new({ placeholder: "files to include, such as src/**" }), exclude: InputState.new({ placeholder: "files to exclude" }), caseSensitive: false, wholeWord: false, regex: false, filters: false, result: null, running: false, waiting: false, collapsed: new Set() };
    // Keep bot selections and their undo history out of the input used on other machines.
    this.query = this.search.query;
    this.botQuery = InputState.new({ placeholder: "Search" });
    this.inputs = [this.query, this.botQuery, this.search.include, this.search.exclude];
    for (const input of this.inputs) {
      input.on("change", (_e, cx) => this.scheduleSearch(cx));
      input.on("submit", (_e, cx) => { this.runSearch(cx); cx.notify(); });
    }
    this.references = null;
    // Machine ("" here) -> path -> the diagnostics its language servers sent.
    this.diagnostics = new Map();
    this.clients = new Map(); // machine ("" here) -> the LspClient that brings them
    this.lastPanel = /** @type {any} */ (shared(PANEL))?.stamp;
    if (checking()) return;
    this.clientFor(null, cx);
  }

  // clientFor makes the client of a machine's language servers for its
  // diagnostics, once: this computer's at start, connected at once; another
  // machine's when its workspace shows, connected only while a file of that
  // machine is open (inUse), so showing a space there starts no daemon.
  clientFor(machine, cx) {
    const key = machine ?? "";
    if (this.clients.has(key) || checking()) return;
    const found = new Map();
    this.diagnostics.set(key, found);
    const client = new LspClient((method, params, cx) => {
      if (method === "diagnostics") {
        if (params.items.length) found.set(params.path, params.items); else found.delete(params.path);
        cx.notify();
      }
    }, machine);
    this.clients.set(key, client);
    client.start(cx);
    if (!machine) client.ready().catch(() => { /* no daemon: no problems shown */ });
  }

  // inUse connects the clients of machines with open files, making them when
  // missing, and lets the others go: their daemon may then exit when idle.
  inUse(cx) {
    const files = /** @type {Record<string, any>} */ (shared(FILES) ?? {});
    const open = new Set(Object.values(files).map((f) => f.machine ?? "").filter(Boolean));
    for (const key of open) this.clientFor(key, cx);
    for (const [key, client] of this.clients) {
      if (!key) continue;
      if (open.has(key)) {
        // A machine that refused (--via) is asked again by the panel only after REFUSED_RETRY: it may be re-added over ssh.
        const resting = client.refused && Date.now() - client.refusedAt < REFUSED_RETRY;
        if (!client.wanted && !resting) client.ready().catch(() => { /* not there yet: Problems stay empty */ });
      } else {
        client.dispose();
        this.clients.delete(key);
        this.diagnostics.delete(key);
      }
    }
  }

  // follow keeps the panel on the shown space's workspace.
  follow(cx) {
    const space = spaceOf(focused()?.space);
    if (!space) return;
    const key = `${space.id}\0${space.machine ?? ""}`;
    if (this.followKey === key && !this.followAgain) return;
    // Until the new space's workspace is known, the last one's tree is nobody's: a click there would act on the place left.
    if (this.followKey !== key) this.explorer.leave();
    this.followKey = key;
    this.followAgain = false;
    cx.spawn(async (cx) => {
      try {
        const ws = await workspaceOf(space);
        if (this.followKey !== key) return;
        if (ws) this.explorer.show({ ...ws, space: space.id }, cx);
        else this.explorer.unavailable(null); // a space without a folder
      } catch (e) {
        if (this.followKey !== key) return;
        this.explorer.unavailable(String(e?.message ?? e));
        // A machine away or busy comes back: look again while this space stays
        // focused. Only the newest wait asks: a space left and focused again starts one more.
        const wait = (this.followWait = (this.followWait ?? 0) + 1);
        cx.notify();
        await cx.sleep(FOLLOW_RETRY);
        if (this.followKey === key && wait === this.followWait) this.followAgain = true;
      }
      cx.notify();
    });
  }

  applyRequest(cx) {
    const req = /** @type {any} */ (shared(PANEL));
    if (!req || req.stamp === this.lastPanel) return;
    this.lastPanel = req.stamp;
    if (req.bot) setShared(PANEL, null);
    this.setTab(req.tab);
    if (req.tab === "search") {
      if (req.bot || req.query) {
        this.search.query = req.bot ? this.botQuery : this.query;
        this.search.query.set_value(req.query);
      }
      if (req.include !== undefined) { this.search.include.set_value(req.include); this.search.filters = true; }
      if (req.bot || this.search.query.value()) this.runSearch(cx);
      this.search.query.focus();
    } else if (req.tab === "references") {
      this.references = { title: req.title, symbol: req.symbol, space: req.space, machine: req.machine, root: req.root, locations: req.locations, collapsed: new Set() };
    } else if (req.tab === "files" && req.reveal) {
      this.explorer.reveal(req.reveal, cx);
    }
  }

  setTab(tab) {
    this.tab = tab;
    localStorage.setItem("tab", tab);
  }

  // --- search ---

  scheduleSearch(cx) {
    const gen = (this.searchGen = (this.searchGen ?? 0) + 1);
    cx.timer.after(350, (cx) => { if (gen === this.searchGen) { this.runSearch(cx); cx.notify(); } });
  }

  runSearch(cx) {
    const s = this.search, ws = this.explorer.ws;
    if (ws?.machine && s.query === this.botQuery) {
      this.botQuery.set_value("");
      s.query = this.query;
      s.query.set_value("");
    }
    const query = s.query.value();
    const gen = (this.searchGen = (this.searchGen ?? 0) + 1);
    s.waiting = Boolean(query && !ws); // the workspace is being worked out: render runs it then
    if (!query || !ws) { s.result = null; s.error = null; s.running = false; return; }
    s.running = true;
    s.error = null;
    cx.spawn(async (cx) => {
      try {
        const result = await io.searchText(ws.root, { query, caseSensitive: s.caseSensitive, wholeWord: s.wholeWord, regex: s.regex, include: s.filters ? s.include.value() : "", exclude: s.filters ? s.exclude.value() : "" }, ws.machine);
        if (gen !== this.searchGen) return;
        s.result = { ...result, ws };
        s.collapsed = new Set();
      } catch (e) {
        if (gen === this.searchGen) { s.error = String(e?.message ?? e); s.result = null; }
      }
      if (gen === this.searchGen) s.running = false;
      cx.notify();
    });
  }

  renderSearch(t) {
    const s = this.search;
    const field = (id, state, extra) => h_flex().id(id).h(28).px(6).gap(4).items_center().rounded(5).border_1().border_color(t.input).bg(t.background)
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .child(Input.new(state).flex_1().text_size(12.5)).when(Boolean(extra), (el) => el.children(extra));
    const toggle = (key, text, label) => textToggle(t, `s-${key}`, text, label, s[key], (_e, cx) => { s[key] = !s[key]; this.runSearch(cx); });
    const r = s.result;
    const items = [];
    if (r) {
      for (const f of r.files) {
        items.push({ key: `f:${f.path}`, file: f });
        if (!s.collapsed.has(f.path)) f.matches.forEach((m, i) => items.push({ key: `m:${f.path}:${i}`, file: f, match: m }));
      }
    }
    const row = (it) => it.match
      ? h_flex().h(ROW).pl(30).pr(8).gap(6).items_center().rounded(4).text_size(12)
        .child(div().w(34).flex_none().text_right().text_size(11).text_color(t.dim).child(String(it.match.line + 1)))
        .child(rangeText(it.match.text.trimStart().slice(0, 300), shiftRanges(it.match), t).flex_1().text_color(t.muted))
      : h_flex().h(ROW).px(6).gap(5).items_center().rounded(4).text_size(12)
        .child(icon(s.collapsed.has(it.file.path) ? "chevron-right" : "chevron-down", 12).text_color(t.dim))
        .child(div().flex_none().child(it.file.path.slice(it.file.path.lastIndexOf("/") + 1)))
        .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(t.dim).child(it.file.path.includes("/") ? it.file.path.slice(0, it.file.path.lastIndexOf("/")) : ""))
        .child(div().px(5).rounded(8).bg(t.raised).text_size(10.5).text_color(t.muted).child(String(it.file.matches.length)));
    const summary = s.error ? s.error : s.waiting ? this.explorer.why() : s.running ? null : r ? (r.total ? `${r.total} result${r.total === 1 ? "" : "s"} in ${r.files.length} file${r.files.length === 1 ? "" : "s"}${r.truncated ? " (first results only: refine the search)" : ""}` : "No results.") : "";
    return v_flex().size_full().min_h(0)
      .child(v_flex().flex_none().px(10).pt(8).pb(6).gap(6)
        .child(field("s-query", s.query, [toggle("caseSensitive", "Aa", "Match Case"), toggle("wholeWord", "ab", "Match Whole Word"), toggle("regex", ".*", "Use Regular Expression")]))
        .child(h_flex().gap(6).items_center()
          .child(div().id("s-filters").text_size(11).text_color(t.dim).cursor_pointer().hover((st) => st.text_color(t.foreground))
            .on_click((_e, cx) => { s.filters = !s.filters; cx.notify(); }).child(s.filters ? "Hide filters" : "Filters…"))
          .child(div().flex_1())
          .when(s.running, (el) => el.child(spinner(t, 11))))
        .when(s.filters, (el) => el.child(field("s-include", s.include)).child(field("s-exclude", s.exclude)))
        .when(Boolean(summary), (el) => el.child(div().text_size(11).text_color(s.error ? t.ansi1 : t.dim).child(summary))))
      .child(items.length
        ? fill(v_virtual_list("search-results", items.length, ROW, (i) => items[i].key, (range) => items.slice(range.start, range.end).map(row))
          .on_item_click((key, cx) => {
            const it = items.find((x) => x.key === key);
            if (!it) return;
            if (!it.match) { if (s.collapsed.has(it.file.path)) s.collapsed.delete(it.file.path); else s.collapsed.add(it.file.path); cx.notify(); return; }
            const ws = r.ws;
            openFile({ space: ws.space, root: ws.root, machine: ws.machine, path: `${ws.root}/${it.file.path}`, line: it.match.line + 1, column: it.match.ranges[0] ? it.match.ranges[0].start + 1 : 1, preview: true });
          }), "search-results")
        : div().flex_1());
  }

  // --- problems and references ---

  // diagnosticsOf gives the diagnostics of a workspace's files, from the
  // language servers of its machine: a folder here with the same path as one
  // there has its own.
  diagnosticsOf(ws) {
    return (ws && this.diagnostics.get(ws.machine ?? "")) ?? new Map();
  }

  // problemCounts counts errors and warnings per file and folder of workspace ws.
  problemCounts(ws) {
    const out = new Map();
    for (const [path, items] of this.diagnosticsOf(ws)) {
      const rel = relative(ws.root, path);
      if (rel === null) continue;
      const { errors, warnings } = diagnosticCounts(items);
      if (!errors && !warnings) continue;
      const parts = rel.split("/");
      for (let i = 1; i <= parts.length; i++) {
        const key = parts.slice(0, i).join("/");
        const c = out.get(key) ?? { errors: 0, warnings: 0 };
        out.set(key, { errors: c.errors + errors, warnings: c.warnings + warnings });
      }
    }
    return out;
  }

  renderProblems(t) {
    const ws = this.explorer.ws;
    const items = [];
    for (const [path, list] of [...this.diagnosticsOf(ws)].sort(([a], [b]) => a.localeCompare(b))) {
      const rel = ws ? relative(ws.root, path) : null;
      if (rel === null) continue;
      const shown = list.filter((d) => d.severity <= 2);
      if (!shown.length) continue;
      items.push({ key: `f:${path}`, path, rel, count: shown.length });
      for (const [i, d] of shown.sort((a, b) => a.severity - b.severity || a.range.start.line - b.range.start.line).entries()) items.push({ key: `d:${path}:${i}`, path, d });
    }
    if (!items.length) return div().p(14).text_size(12).text_color(t.dim).child("No problems have been detected in the open files.");
    const row = (it) => it.d
      ? h_flex().h(ROW).pl(22).pr(8).gap(6).items_center().text_size(12)
        .child(icon(it.d.severity === 1 ? "error" : "alert", 12).text_color(severityColor(it.d.severity, t)))
        .child(div().flex_1().min_w(0).truncate().child(it.d.message.split("\n")[0]))
        .child(div().flex_none().text_size(11).text_color(t.dim).child(`${it.d.source ? it.d.source + " " : ""}[${it.d.range.start.line + 1}, ${it.d.range.start.character + 1}]`))
      : h_flex().h(ROW).px(6).gap(6).items_center().text_size(12)
        .child(icon("file", 12).text_color(t.muted)).child(div().flex_none().child(it.rel.slice(it.rel.lastIndexOf("/") + 1)))
        .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(t.dim).child(it.rel.includes("/") ? it.rel.slice(0, it.rel.lastIndexOf("/")) : ""))
        .child(div().px(5).rounded(8).bg(t.raised).text_size(10.5).child(String(it.count)));
    return fill(v_virtual_list("problems", items.length, ROW, (i) => items[i].key, (range) => items.slice(range.start, range.end).map(row))
      .on_item_click((key) => {
        const it = items.find((x) => x.key === key);
        if (!it) return;
        const at = it.d ? it.d.range.start : { line: 0, character: 0 };
        openFile({ space: ws.space, root: ws.root, machine: ws.machine, path: it.path, line: at.line + 1, column: at.character + 1, preview: true });
      }), "problems");
  }

  // openReference shows a place of the results, which are of the machine they were asked on.
  openReference(path, at) {
    const { space, machine, root } = this.references;
    openFile({ space, root, machine, path, line: at.line + 1, column: at.character + 1, preview: true });
  }

  renderReferences(t) {
    const r = this.references;
    if (!r) return div().p(14).text_size(12).text_color(t.dim).child("Use Find All References (⇧F12) in the editor.");
    const byPath = new Map();
    for (const l of r.locations) (byPath.get(l.path) ?? byPath.set(l.path, []).get(l.path)).push(l);
    const items = [];
    for (const [path, list] of byPath) {
      const rel = (r.root && relative(r.root, path)) ?? path; // root null: its machine is away, not asked yet
      items.push({ key: `f:${path}`, path, rel, count: list.length });
      if (!r.collapsed.has(path)) list.forEach((l, i) => items.push({ key: `l:${path}:${i}`, path, l }));
    }
    const row = (it) => it.l
      ? h_flex().h(ROW).pl(30).pr(8).gap(6).items_center().text_size(12)
        .child(div().w(34).flex_none().text_right().text_size(11).text_color(t.dim).child(String(it.l.range.start.line + 1)))
        .child(rangeText((it.l.preview ?? "").trimStart().slice(0, 300), previewRange(it.l), t).flex_1().text_color(t.muted))
      : h_flex().h(ROW).px(6).gap(5).items_center().text_size(12)
        .child(icon(r.collapsed.has(it.path) ? "chevron-right" : "chevron-down", 12).text_color(t.dim))
        .child(div().flex_none().child(it.rel.slice(it.rel.lastIndexOf("/") + 1)))
        .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(t.dim).child(it.rel.includes("/") ? it.rel.slice(0, it.rel.lastIndexOf("/")) : ""))
        .child(div().px(5).rounded(8).bg(t.raised).text_size(10.5).child(String(it.count)));
    return v_flex().size_full().min_h(0)
      .child(div().px(12).py(6).text_size(11.5).text_color(t.muted).child(`${r.title}${r.symbol ? ` of ${r.symbol}` : ""}: ${r.locations.length} in ${byPath.size} file${byPath.size === 1 ? "" : "s"}`))
      .child(fill(v_virtual_list("refs", items.length, ROW, (i) => items[i].key, (range) => items.slice(range.start, range.end).map(row))
        .on_item_click((key, cx) => {
          const it = items.find((x) => x.key === key);
          if (!it) return;
          if (!it.l) { if (r.collapsed.has(it.path)) r.collapsed.delete(it.path); else r.collapsed.add(it.path); cx.notify(); return; }
          this.openReference(it.path, it.l.range.start);
        }), "refs"));
  }

  render(cx) {
    this.replies.poll();
    this.follow(cx);
    this.inUse(cx);
    this.applyRequest(cx);
    const ws = this.explorer.ws;
    if (ws && (this.search.waiting || ws.machine && this.search.query === this.botQuery)) this.runSearch(cx);
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    // The badge counts the errors of the workspace shown, as the list does.
    const problems = [...this.diagnosticsOf(ws)].filter(([path]) => ws && relative(ws.root, path) !== null)
      .reduce((n, [, l]) => n + diagnosticCounts(l).errors, 0);
    const tabs = TABS.filter(([id]) => id !== "references" || this.references);
    const tab = (id, label) => h_flex().id(`ptab-${id}`).h(26).px(8).gap(5).items_center().rounded(6).cursor_pointer().text_size(12)
      .when(this.tab === id, (el) => el.bg(t.selected).text_color(t.foreground)).when(this.tab !== id, (el) => el.text_color(t.muted).hover((s) => s.bg(t.hover)))
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_click((_e, cx) => { this.setTab(id); if (id === "search") this.search.query.focus(); cx.notify(); })
      .child(label)
      .when(id === "problems" && problems > 0, (el) => el.child(div().px(5).rounded(8).bg(t.ansi1).text_color(t.background).text_size(10).child(String(problems))));
    const body = this.tab === "search" ? this.renderSearch(t) : this.tab === "problems" ? this.renderProblems(t) : this.tab === "references" ? this.renderReferences(t) : this.explorer.render(t, cx);
    return v_flex().id("code-panel").size_full().min_h(0).text_color(t.foreground).text_size(12.5)
      .track_focus(this.handle)
      .on_key_down((e, cx) => { if (this.tab === "files") this.explorer.key(e, cx); })
      .on_mouse_down("left", () => { if (this.tab === "files" && !this.explorer.inline) this.handle.focus(); })
      .child(h_flex().h(32).flex_none().px(8).gap(2).items_center().children(tabs.map(([id, label]) => tab(id, label))))
      .child(div().flex_1().min_h(0).child(body));
  }

  close() {
    this.explorer.stopFollowing();
    for (const client of this.clients.values()) client.dispose();
    for (const input of this.inputs) input.release();
  }
}

// shiftRanges moves a match's ranges by the indentation trimmed from its line.
function shiftRanges(match) {
  const cut = match.text.length - match.text.trimStart().length;
  return match.ranges.map((r) => ({ start: Math.max(0, r.start - cut), end: Math.max(0, r.end - cut) }));
}

function previewRange(l) {
  const text = l.preview ?? "";
  const cut = text.length - text.trimStart().length;
  if (l.range.start.line !== l.range.end.line) return [];
  return [{ start: Math.max(0, l.range.start.character - cut), end: Math.max(0, l.range.end.character - cut) }];
}
