// Quick Open, as VS Code's: a file by fuzzy name ("main.go:12" goes to a
// line), ":" a line of the active file, "@" a symbol of the active file,
// "#" a symbol of the workspace.
import { div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input, v_virtual_list, VirtualListScrollHandle } from "gpui-base";
import { props, theme, closeOverlay, shared, notify } from "herdr";
import { listFiles } from "./io.js";
import { rank, parseLocation, matchScore } from "./lib/fuzzy.js";
import { LspClient, SYMBOL_KIND } from "./lsp.js";
import { openFile, postRequest, recentKey, RECENT } from "./context.js";
import { icon, highlighted } from "./widgets.js";
import { languageOf } from "./lib/lang.js";
import { fill, spinner } from "./ui.js";

const ROW = 30;
const fileLists = new Map(); // place (recentKey) → {at, files: Promise<string[]>}

function filesOf(root, machine) {
  const key = recentKey(machine, root);
  const cached = fileLists.get(key);
  if (cached && Date.now() - cached.at < 30000) return cached.files;
  const files = listFiles(root, machine);
  fileLists.set(key, { at: Date.now(), files });
  files.catch(() => fileLists.delete(key));
  return files;
}

function flatten(symbols, container = "", out = []) {
  for (const s of symbols ?? []) {
    out.push({ ...s, container: s.container ?? container });
    if (s.children?.length) flatten(s.children, s.name, out);
  }
  return out;
}

export class Picker {
  constructor(cx) {
    this.p = props();
    this.input = InputState.new({ value: this.p.prefix ?? "", placeholder: "Search files by name (: line, @ symbol, # workspace symbol)" });
    this.input.on("change", (_e, cx) => this.update(cx));
    this.input.on("submit", (_e, cx) => this.choose(this.selected, cx));
    this.input.focus();
    this.scroll = VirtualListScrollHandle.new();
    this.selected = 0;
    this.items = [];
    this.files = null;
    this.symbols = null;
    this.error = null;
    this.lsp = new LspClient(() => {}, this.p.machine ?? null);
    this.lsp?.start(cx);
    cx.spawn(async (cx) => {
      try { this.files = await filesOf(this.p.root, this.p.machine); } catch (e) { this.error = String(e?.message ?? e); }
      this.update(cx);
    });
    this.update(cx);
  }

  mode() {
    const v = this.input.value();
    return v[0] === ":" ? "line" : v[0] === "@" ? "outline" : v[0] === "#" ? "workspace" : "files";
  }

  update(cx) {
    const value = this.input.value(), mode = this.mode();
    this.selected = 0;
    this.scroll.scroll_to_item(0);
    if (mode === "files") this.items = this.fileItems(value);
    else if (mode === "line") {
      const n = Number(value.slice(1).split(":")[0]);
      this.items = [{ key: "line", label: n ? `Go to line ${n}` : "Type a line number to go to", line: n || null, column: Number(value.split(":")[2]) || null }];
    } else if (mode === "outline") this.outline(value.slice(1), cx);
    else this.workspace(value.slice(1), cx);
    cx.notify();
  }

  fileItems(value) {
    if (!this.files) return [];
    const { query, line, column } = parseLocation(value);
    const recent = (shared(RECENT) ?? {})[recentKey(this.p.machine, this.p.root)] ?? [];
    if (!query) {
      const set = new Set(this.files);
      return recent.filter((r) => set.has(r)).slice(0, 30).map((rel) => ({ key: rel, rel, recent: true, line, column }));
    }
    const recentRank = new Map(recent.map((r, i) => [r, recent.length - i]));
    return rank(query.replace(/\s+/g, ""), this.files, (f) => f, { limit: 300 })
      .map((r) => ({ ...r, score: r.score + (recentRank.get(r.item) ?? 0) * 0.5 }))
      .sort((a, b) => b.score - a.score)
      .map((r) => ({ key: r.item, rel: r.item, positions: r.positions, line, column }));
  }

  // outline loads the active file's symbols once, then filters them.
  outline(query, cx) {
    if (!this.p.path || !this.p.lsp || !this.lsp) { this.items = []; this.error = this.p.path ? "No language server for this file." : "No file is open."; return; }
    if (this.symbols) { this.items = this.symbolItems(this.symbols, query); return; }
    if (this.loadingSymbols) return;
    this.loadingSymbols = true;
    cx.spawn(async (cx) => {
      try {
        await this.lsp.ready();
        this.symbols = flatten(await this.lsp.request("documentSymbol", { path: this.p.path }));
      } catch (e) { this.error = String(e.message); this.symbols = []; }
      this.loadingSymbols = false;
      if (this.mode() === "outline") this.items = this.symbolItems(this.symbols, this.input.value().slice(1));
      cx.notify();
    });
  }

  workspace(query, cx) {
    if (!this.lsp || !this.p.path || !this.p.lsp) { this.items = []; this.error = "Open a file with a language server first: the workspace's server answers."; return; }
    // Each keystroke asks again; the daemon cancels the previous request.
    const gen = (this.wsGen = (this.wsGen ?? 0) + 1);
    cx.spawn(async (cx) => {
      try {
        await this.lsp.ready();
        const found = await this.lsp.request("workspaceSymbol", { path: this.p.path, query });
        if (gen === this.wsGen) this.items = this.symbolItems(found ?? [], query);
      } catch (e) { if (e.code !== -32800 && gen === this.wsGen) this.error = String(e.message); }
      cx.notify();
    });
  }

  symbolItems(symbols, query) {
    const list = query
      ? symbols.map((s) => ({ s, m: matchScore(query, s.name) })).filter((x) => x.m).sort((a, b) => b.m.score - a.m.score).slice(0, 300)
      : symbols.slice(0, 1000).map((s) => ({ s, m: null }));
    return list.map(({ s, m }, i) => ({
      key: `${i}:${s.path}:${s.selectionRange.start.line}:${s.name}`, symbol: s, positions: m?.positions,
    }));
  }

  choose(index, cx) {
    const item = this.items[index];
    if (!item) return;
    const p = this.p;
    if (item.rel !== undefined) {
      openFile({ space: p.space, root: p.root, machine: p.machine, path: `${p.root}/${item.rel}`, line: item.line, column: item.column });
    } else if (item.key === "line") {
      if (!item.line || !p.path) return;
      postRequest({ pane: p.pane, path: p.path, machine: p.machine, line: item.line, column: item.column });
    } else if (item.symbol) {
      const s = item.symbol;
      openFile({ space: p.space, root: p.root, machine: p.machine, path: s.path, line: s.selectionRange.start.line + 1, column: s.selectionRange.start.character + 1 });
    }
    closeOverlay(p.overlay);
  }

  move(by, cx) {
    if (!this.items.length) return;
    this.selected = (this.selected + by + this.items.length) % this.items.length;
    this.scroll.scroll_to_item(this.selected);
    cx.notify();
  }

  close() {
    this.input.release();
    this.lsp?.dispose();
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme()), mode = this.mode();
    const row = (item, i) => {
      const on = i === this.selected;
      const base = h_flex().h(ROW).px(10).gap(8).items_center().rounded(6).when(on, (el) => el.bg(t.selected));
      if (item.rel !== undefined) {
        const slash = item.rel.lastIndexOf("/");
        const name = item.rel.slice(slash + 1), dir = slash > 0 ? item.rel.slice(0, slash) : "";
        const namePos = (item.positions ?? []).filter((x) => x > slash).map((x) => x - slash - 1);
        const dirPos = (item.positions ?? []).filter((x) => x < slash);
        return base.child(icon(languageOf(name).viewer === "image" ? "image" : "file", 14).text_color(t.dim))
          .child(highlighted(name, namePos, t).flex_none())
          .child(highlighted(dir, dirPos, t, t.dim).text_size(11.5).truncate())
          .when(Boolean(item.recent), (el) => el.child(div().flex_1()).child(div().text_size(11).text_color(t.dim).child("recently opened")));
      }
      if (item.symbol) {
        const s = item.symbol;
        return base.child(div().w(80).flex_none().text_size(11).text_color(t.dim).child(SYMBOL_KIND[s.kind] ?? ""))
          .child(highlighted(s.name, item.positions, t).flex_none())
          .child(div().text_size(11.5).text_color(t.dim).truncate().child(mode === "workspace" ? `${s.container ? s.container + " · " : ""}${s.path.replace(this.p.root + "/", "")}` : s.container ?? ""));
      }
      return base.child(div().text_color(t.muted).child(item.label));
    };
    const empty = this.error ?? (mode === "files" ? (this.files ? (this.input.value() ? "No matching files" : "No recently opened files") : null) : this.loadingSymbols ? null : "No symbols");
    return v_flex().id("picker").size_full().bg(t.popover).text_color(t.foreground).text_size(12.5)
      .on_key_down((e, cx) => {
        if (e.keystroke === "down") { this.move(1, cx); cx.stop_propagation(); }
        else if (e.keystroke === "up") { this.move(-1, cx); cx.stop_propagation(); }
        else if (e.keystroke === "escape") closeOverlay(this.p.overlay);
      })
      .child(h_flex().h(44).flex_none().px(12).gap(8).items_center().border_b(1).border_color(t.border)
        .child(icon("search", 15).text_color(t.dim))
        .child(div().id("picker-field").flex_1().on_mouse_down("left", (_e, cx) => cx.stop_propagation()).child(Input.new(this.input).w_full().text_size(14))))
      .child(this.items.length
        ? fill(v_virtual_list("picker-list", this.items.length, ROW, (i) => this.items[i].key, (range) => this.items.slice(range.start, range.end).map((it, k) => row(it, range.start + k)))
          .track_scroll(this.scroll).on_item_click((key, cx) => this.choose(this.items.findIndex((it) => it.key === key), cx)), "picker-list")
          .flex_initial().h(this.items.length * ROW)
        : div().flex_1().p(16).text_color(t.dim).child(empty === null ? spinner(t, 14) : empty));
  }
}
