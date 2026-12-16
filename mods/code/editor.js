// One open file in a Herdr tab or the bot area's static block.
// In a space the pane header shows the file's path.
// Below it come the toolbar, the banners, the find bar, the
// editor or viewer, the symbol description and the status bar. Language
// features go through the language-server daemon, lspd, of the file's machine.
//
// Herdr runs tasks spawned from init, render and event handlers, and from
// long-lived loops: work that starts later (loading, watching) is queued and
// spawned from render (sync). Render itself never calls cx.notify().
import { div, image } from "gpui-kit";
import { v_flex, h_flex, Editor, InputState, Input, TextView } from "gpui-base";
import {
  props, theme, settings, panes, spaces, window, shared, setShared, run, nextCommand, checking, openOverlay, notify, layout,
  home, readTextFile,
} from "herdr";
import { Doc, changeOnDisk } from "./document.js";
import { MarkdownPreview, widthMode, toggleWidth } from "./preview.js";
import { LspClient } from "./lsp.js";
import { Replies } from "./dialogs.js";
import { lineStarts, offsetToPos, posToOffset, findAll } from "./lib/text.js";
import { unified } from "./lib/diff.js";
import { relative, dirname, resolve as resolvePath } from "./lib/paths.js";
import { formatSize } from "./lib/bytes.js";
import { toggledMode } from "./lib/lang.js";
import { statusFields, fieldsRoom, fitFields, diagnosticAt } from "./lib/status.js";
import { fresh } from "./lib/requests.js";
import * as io from "./io.js";
import {
  REQUESTS, postRequest, takeRequests, claimPane, registerFile, unregisterFile, rememberRecent, showPanel, spaceOf, workspaceOf,
  openFile, liveFiles, navRecord, navGo, navState, editRecord, lastEdit,
} from "./context.js";
import { icon, toolButton, textToggle, severityColor } from "./widgets.js";
import { spinner } from "./ui.js";
import { BLOCKS, KEYS, MODS } from "./contracts.js";
import { botView } from "./area.js";
import { navigate } from "./navigation.js";
import { DiskWatch } from "./watch.js";

const LSP_DEBOUNCE = 200;
const BACKUP_DEBOUNCE = 1000;
// On another machine a shown file is checked every REMOTE_POLL (a stat, a read
// only when it changed), a file in a tab behind others every HIDDEN_POLL.
const REMOTE_POLL = 4000;
const HIDDEN_POLL = 30000;
const ROOT_RETRY = 5000; // a file's workspace, asked again while its machine is away or busy
// The status bar's padding and gap, and a guess at its text's character width (11.5 px text).
const STATUS_PAD = 12, STATUS_GAP = 14, STATUS_CHAR = 6.5;

/**
 * The open file, with the view state FileView keeps on it.
 * @typedef {Doc & {
 *   queued?: boolean,
 *   lspError?: string | null,
 *   reveal?: { line: number, character: number, end?: { line: number, character: number } } | null,
 *   revealDue?: boolean,
 *   editGen?: number,
 *   wrap?: boolean,
 *   zoom?: "fit" | "actual",
 * }} OpenDoc
 */

// replacedText says why the editor neither shows nor overwrites what the file became (conflict "replaced").
function replacedText(now) {
  const what = { binary: "a binary file", large: "too large for the editor", dir: "a folder", encoded: "not UTF-8 text" }[now] ?? now;
  return `On disk it is now ${what}. The editor keeps the text it had and does not write over that: copy the text to another file to keep it.`;
}

class BotDoc extends Doc {
  constructor(path, config) {
    super(path, null);
    this.config = config;
  }

  async botID() {
    try {
      const id = JSON.parse(await readTextFile(this.config))?.id;
      if (typeof id !== "string" || !id) throw new Error("Missing bot ID.");
      return id;
    } catch (e) {
      throw new Error(`Cannot verify bot.json: ${e.message}`);
    }
  }

  async readBackup() {
    this.owner = await this.botID().catch(() => null);
    return this.owner ? super.readBackup() : null;
  }

  async backup() {
    if (this.owner) await super.backup();
  }

  async dropBackup() {
    if (this.owner) await super.dropBackup();
  }

  backupFile() {
    return super.backupFile().replace(/\.json$/, `-${encodeURIComponent(this.owner)}.json`);
  }

  async write(raw) {
    if (!this.owner) throw new Error("The bot ID was unavailable when this file opened. Copy your edits before reopening it.");
    if (await this.botID() !== this.owner) throw new Error("The bot has changed. Reopen the file.");
    return super.write(raw);
  }
}

export class FileView {
  constructor(cx) {
    const p = props();
    this.bot = Boolean(p.bot);
    const space = this.bot ? null : spaceOf(p.space);
    this.space = space?.id ?? null;
    // The file's own machine, null for here: with its space closed, space is the shown one, maybe elsewhere.
    this.machine = "machine" in p ? p.machine : space?.machine ?? null;
    this.preview = Boolean(p.preview) && localStorage.getItem("pinned") !== "true";
    this.handle = cx.focus_handle();
    this.replies = new Replies();
    this.disk = new DiskWatch((paths, cx) => this.changedOnDisk(paths, cx));
    this.openDocument(p);
    this.servers = [];
    this.statusWidth = null; // the status bar's width in the pixels the view writes, for its fields to fit
    this.published = "";
    // Requests made before this copy started are old, except a recent one
    // for its file: the request that opened this tab (a line, the preview's place).
    this.handled = new Set();
    for (const r of /** @type {any[]} */ (shared(REQUESTS) ?? [])) {
      const opener = !r.pane && r.path === this.path && (r.machine ?? null) === this.machine && fresh(r);
      if (!opener) this.handled.add(r.id);
    }
    // The language servers of the file's machine: here, or there through a forwarded port.
    this.lsp = new LspClient((method, params, cx) => this.onLsp(method, params, cx), this.machine);
    if (checking()) return;
    // The find bar's fields: Herdr makes text states only in init or in
    // event handlers, and find opens from a key command.
    this.findQuery = InputState.new({ placeholder: "Find" });
    this.findReplace = InputState.new({ placeholder: "Replace" });
    this.findQuery.on("change", (_e, cx) => { this.refreshFind(); this.findStep(0, cx); });
    this.findQuery.on("submit", (e, cx) => this.findStep(e.shift ? -1 : 1, cx));
    this.findReplace.on("submit", (_e, cx) => this.replaceOne(cx));
    this.lsp?.start(cx);
    this.listen(cx);
    if (this.machine) {
      let last = 0;
      cx.timer.every(REMOTE_POLL, (cx) => {
        if (!this.shown() && Date.now() - last < HIDDEN_POLL) return;
        last = Date.now();
        this.pollDue = true;
        cx.notify();
      });
    }
    if (!this.root && space) this.findRoot(space, cx);
  }

  openDocument(p) {
    this.path = this.bot ? shared(KEYS.botsTab) : p.path;
    this.root = this.bot ? dirname(this.path) : p.root ?? null;
    let bots = home() + "/.local/share/herdr-bots/bots";
    const prefix = this.path.slice(0, bots.length);
    if (window()?.platform === "macos" && prefix.toLowerCase() === bots.toLowerCase()) bots = prefix;
    const slug = !this.machine && relative(bots, this.path)?.split("/")[0];
    this.doc = /** @type {OpenDoc} */ (slug ? new BotDoc(this.path, `${bots}/${slug}/bot.json`) : new Doc(this.path, this.machine));
    this.doc.queued = true;
    this.find = this.hover = this.cursor = this.lastPlace = this.markdown = null;
  }

  // findRoot works out the file's workspace. A machine away or busy is asked
  // again later instead of taking the file's folder for the workspace; any
  // other failure leaves the folder.
  findRoot(space, cx) {
    cx.spawn(async (cx) => {
      for (;;) {
        try {
          this.root = (await workspaceOf(space))?.root ?? dirname(this.path);
        } catch (e) {
          if ((e instanceof io.MachineAway || e instanceof io.MachineBusy) && !this.closed) {
            await cx.sleep(ROOT_RETRY);
            continue;
          }
          this.root = dirname(this.path);
        }
        cx.notify();
        return;
      }
    });
  }

  get name() {
    return this.path.slice(this.path.lastIndexOf("/") + 1);
  }

  rel(path = this.path) {
    return (this.root && relative(this.root, path)) || path;
  }

  focusedPane() {
    if (this.bot) return botView(layout()) === BLOCKS.botCode;
    return Boolean(this.pane && panes().find((p) => p.pane === this.pane)?.focused);
  }

  myTab() {
    return panes().find((p) => p.pane === this.pane)?.tab ?? null;
  }

  // shown says whether this file's tab is the selected one of the space on screen.
  shown() {
    const tab = this.myTab();
    return Boolean(tab && window()?.visible && spaces().some((s) => s.active && s.tabs?.some((t) => t.id === tab && t.active)));
  }

  // --- loading ---

  async load(cx) {
    const doc = this.doc;
    // Followed before it is read: a change in between is looked at below.
    if (!this.machine) await this.watch().catch(() => { /* read all the same */ });
    cx.notify();
    if (this.doc !== doc || this.closed) return;
    await doc.load((d, cx) => this.onEdit(cx));
    if (this.doc !== doc) return;
    if (this.bot && this.focusedPane()) this.focusEditor();
    cx.notify();
    await this.attachLsp(cx);
    if (this.changedWhileLoading) {
      this.changedWhileLoading = false;
      await this.reloadFromDisk(cx);
    }
  }

  // attachLsp hands the file to its language server, once the daemon runs.
  async attachLsp(cx) {
    const doc = this.doc;
    if (!this.lsp || doc.kind !== "text" || !doc.lang.lsp) return;
    try {
      await this.lsp.ready();
      doc.lsp = await this.lsp.open(doc.path, doc.lang.lsp, doc.text());
      doc.lspError = null;
    } catch (e) {
      doc.lspError = String(e?.message ?? e);
    }
    cx.notify();
  }

  // installLsp installs the LSP package the file waits for: the person clicked "LSP: install …".
  installLsp(pkg, cx) {
    if (this.installing) return;
    this.installing = pkg;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        await this.lsp.install(pkg);
        notify({ title: "Language features", body: `${pkg} is installed.`, level: "info" });
      } catch (e) {
        notify({ title: `Could not install ${pkg}`, body: String(e?.message ?? e), level: "error" });
      }
      this.installing = null;
      cx.notify();
    });
  }

  // reveal puts the cursor at `at` and gives the editor the keyboard, once
  // the editor has drawn: it scrolls to its selection only after layout.
  reveal(cx) {
    const doc = this.doc, at = doc.reveal;
    doc.reveal = null;
    doc.revealDue = false;
    const apply = (cx) => {
      if (!doc.state) return;
      if (at) {
        const text = doc.text();
        const offset = posToOffset(lineStarts(text), at, text.length);
        const end = at.end ? posToOffset(lineStarts(text), at.end, text.length) : offset;
        const sel = doc.state.selected_range();
        if (sel.start !== offset || sel.end !== end) doc.state.set_selected_range({ start: offset, end });
      }
      doc.state.focus();
      this.updateCursor();
      cx.notify();
    };
    cx.timer.after(40, apply);
    if (at) cx.timer.after(200, apply); // a large file's first layout takes longer
  }

  // focusEditor gives the editor the keyboard on the next render.
  focusEditor() {
    if (this.doc.state) this.doc.revealDue = true;
    else this.handle.focus();
  }

  // --- editing ---

  onEdit(cx) {
    const doc = this.doc;
    if (this.preview) this.keep();
    doc.editGen = (doc.editGen ?? 0) + 1;
    const gen = doc.editGen;
    cx.timer.after(LSP_DEBOUNCE, (cx) => {
      if (doc.editGen !== gen || !doc.state) return;
      const here = this.place();
      if (here && !this.bot) editRecord(this.space, here);
      const changed = doc.updateDirty();
      if (doc.lsp) this.lsp?.change(doc.path, doc.text());
      if (this.find) this.refreshFind();
      if (changed) cx.notify();
    });
    cx.timer.after(BACKUP_DEBOUNCE, () => {
      if (doc.editGen === gen && doc.state) doc.backup().catch(() => {});
    });
    if (!doc.dirty) { doc.dirty = true; cx.notify(); }
  }

  // keep turns a preview tab into a normal one (an edit or a second open does).
  keep() {
    if (!this.preview) return;
    this.preview = false;
    localStorage.setItem("pinned", "true");
  }

  async save(cx) {
    const doc = this.doc;
    if (!doc.editable) return false;
    try {
      const ok = await doc.save();
      if (ok) this.saved();
      if (!ok) await this.resolveConflict(cx);
      cx.notify();
      return ok;
    } catch (e) {
      notify({ title: `Cannot save ${doc.name}`, body: String(e?.message ?? e), level: "error" });
      return false;
    }
  }

  // saved tells the language server what the file holds now, then the text typed while it was written.
  saved() {
    const doc = this.doc;
    if (!doc.lsp) return;
    this.lsp?.save(doc.path, doc.savedText);
    if (doc.text() !== doc.savedText) this.lsp?.change(doc.path, doc.text());
  }

  // resolveConflict asks what to do when the file changed on disk since it
  // was read: compare, overwrite it with the editor's text, or take the disk's.
  async resolveConflict(cx) {
    const doc = this.doc, c = doc.conflict;
    if (c?.kind === "replaced") {
      notify({ title: `Cannot save ${doc.name}`, body: replacedText(c.now), level: "error" });
      return;
    }
    if (c?.raw === undefined) return; // no version on disk to compare with
    const disk = (c.raw ?? "").replace(/\r\n/g, "\n");
    const choice = await this.replies.ask("compare", {
      title: `${doc.name} changed on disk`,
      body: c.kind === "save" ? "The file was changed outside the editor after you opened it. Saving would overwrite that change." : "The file was changed outside the editor while you have unsaved changes.",
      diff: unified(disk, doc.text(), { from: `${doc.name} (on disk)`, to: `${doc.name} (editor)` }),
      buttons: [{ id: "cancel", label: "Cancel" }, { id: "disk", label: "Reload from Disk", kind: "danger" }, { id: "mine", label: "Overwrite with Mine", kind: "primary" }],
    }, { width: 0.7 });
    if (choice === "disk") return this.useDisk(cx);
    if (choice !== "mine") return;
    doc.keepMine(c);
    try {
      // Changed again since the dialog opened: a new conflict, shown by its bar.
      if (await doc.save()) this.saved();
    } catch (e) {
      doc.conflict ??= c; // not written: the choice stays open
      notify({ title: `Cannot save ${doc.name}`, body: String(e?.message ?? e), level: "error" });
    }
    cx.notify();
  }

  // useDisk gives up the editor's text for the disk's.
  async useDisk(cx) {
    const doc = this.doc;
    try {
      if (await doc.reload({ discard: true })) this.lsp?.change(doc.path, doc.text());
    } catch (e) {
      notify({ title: `Cannot read ${doc.name}`, body: String(e?.message ?? e), level: "error" });
    }
    cx.notify();
  }

  // The bot block stays mounted. Release its file before handing control back.
  async close(cx) {
    const doc = this.doc;
    if (doc.dirty) {
      const choice = await this.replies.ask("confirm", {
        title: `Save changes to ${doc.name}?`, body: "Your changes are lost if you don't save them.",
        buttons: [{ id: "cancel", label: "Cancel" }, { id: "discard", label: "Don't Save", kind: "danger" }, { id: "save", label: "Save", kind: "primary" }],
      }, { width: 420 });
      if (choice === "save") {
        if (!(await this.save(cx))) return;
        doc.updateDirty();
        if (doc.dirty) { // typed while the save ran: nobody was asked about that text
          notify({ title: `${doc.name} stays open`, body: "You typed while it was saved: that text is not saved yet.", level: "info" });
          return;
        }
      }
      else if (choice === "discard") { doc.dirty = false; await doc.dropBackup(); }
      else return;
    }
    if (this.bot) {
      this.disk.stop();
      if (doc.lsp) this.lsp.closeDoc(doc.path);
      doc.release();
      this.path = null;
      return true;
    }
    const tab = this.myTab();
    if (tab) run("tab.close", { id: tab, confirmed: true });
  }

  // --- disk changes ---

  // watch follows the file's folder (a busy workspace, a home folder, would
  // wake every editor), and the folder of the file a link names; on another
  // machine the file is polled.
  async watch() {
    const doc = this.doc, { folder, file } = await io.filePlace(this.path);
    if (this.doc !== doc || this.closed) return;
    const folders = [...new Set([folder, dirname(file)])];
    // A disk here may ignore the case of names: so does the comparison.
    this.places = new Set([...folders, `${folder}/${this.name}`, file].map((p) => p.toLowerCase()));
    this.disk.follow(folders);
  }

  async changedOnDisk(paths, cx) {
    if (paths.some((p) => this.places.has(p.toLowerCase()))) await this.reloadFromDisk(cx);
  }

  async reloadFromDisk(cx) {
    const doc = this.doc;
    if (doc.kind === "loading") { this.changedWhileLoading = true; return; }
    try {
      if (doc.kind !== "text") {
        if (await doc.changed() && this.doc === doc && !this.closed) await this.load(cx);
        return;
      }
      if (await doc.reload() && doc.lsp) this.lsp?.change(doc.path, doc.text());
    } catch { /* the next change or poll tries again */ }
    cx.notify();
  }

  // --- language features ---

  onLsp(method, params, cx) {
    if (method === "diagnostics" && params.path === this.path) this.doc.diagnostics = params.items;
    else if (method === "status") this.servers = params.servers;
    else if (method === "connected" && this.doc.lsp === null && this.doc.lspError) {
      // The daemon runs now (it was missing or away): hand it the file again.
      this.doc.lspError = null;
      cx.spawn(async (cx) => this.attachLsp(cx));
    }
    cx.notify();
  }

  position() {
    const text = this.doc.text();
    return offsetToPos(lineStarts(text), this.doc.state.selected_range().start);
  }

  place() {
    if (!this.doc.state) return null;
    const pos = this.position();
    return { path: this.path, machine: this.machine, line: pos.line, character: pos.character };
  }

  // goTo shows a location: here when it is this file, else in its tab.
  // Where the cursor was is recorded for Go Back.
  goTo(path, at, cx, { record = true, preview = true } = {}) {
    if (record) { const here = this.place(); if (here) navRecord(this.space, here); }
    if (path === this.path) {
      this.doc.reveal = { ...at, end: at };
      this.doc.revealDue = true;
      this.lastPlace = { path, machine: this.machine, ...at };
      cx.notify();
      return;
    }
    openFile({ space: this.space, root: this.root, machine: this.machine, path, line: at.line + 1, column: at.character + 1, preview });
  }

  go(by, cx) {
    const to = navGo(this.space, by, this.place());
    if (to) this.goTo(to.path, { line: to.line, character: to.character }, cx, { record: false, preview: false });
  }

  lspReady() {
    const doc = this.doc;
    if (!doc.state || !doc.lsp) {
      notify({ title: "Language features", body: doc.lang.lsp ? (doc.lspError ?? "The language server is starting…") : `No language server for ${doc.lang.label}.`, level: "info" });
      return false;
    }
    return true;
  }

  async locate(method, cx) {
    if (!this.lspReady()) return;
    const titles = { definition: "Definitions", typeDefinition: "Type definitions", implementation: "Implementations", references: "References" };
    try {
      const params = { path: this.path, ...this.position(), ...(method === "references" ? { includeDeclaration: false } : {}) };
      const locations = (await this.lsp.request(method, params)) ?? [];
      if (!locations.length) { notify({ title: titles[method], body: "None found.", level: "info", timeout: 2500 }); return; }
      if (locations.length === 1 && method !== "references") { this.goTo(locations[0].path, locations[0].range.start, cx); return; }
      showPanel("references", { title: titles[method], symbol: this.symbolAt(), space: this.space, machine: this.machine, root: this.root, locations: await this.withPreviews(locations) });
    } catch (e) {
      if (e.code !== -32800) notify({ title: titles[method], body: String(e.message), level: "error" });
    }
  }

  symbolAt() {
    const text = this.doc.text(), at = this.doc.state.selected_range().start;
    return /[\p{L}\p{N}_$]*$/u.exec(text.slice(Math.max(0, at - 80), at))[0] + /^[\p{L}\p{N}_$]*/u.exec(text.slice(at, at + 80))[0];
  }

  // withPreviews adds each location's line of text: this file's from the
  // editor, the others' from disk in one exec.
  async withPreviews(locations) {
    const want = new Map();
    for (const l of locations) if (l.path !== this.path) (want.get(l.path) ?? want.set(l.path, new Set()).get(l.path)).add(l.range.start.line);
    const lines = await io.readLines([...want].slice(0, 300).map(([path, set]) => ({ path, lines: [...set] })), this.machine).catch(() => new Map());
    const mine = this.doc.text().split("\n");
    for (const l of locations) l.preview = (l.path === this.path ? mine : lines.get(l.path) ?? [])[l.range.start.line] ?? "";
    return locations;
  }

  async showHover(cx) {
    if (!this.lspReady()) return;
    try {
      const r = await this.lsp.request("hover", { path: this.path, ...this.position() });
      this.hover = r?.markdown || "_No information._";
    } catch (e) {
      if (e.code !== -32800) this.hover = String(e.message);
    }
    cx.notify();
  }

  async renameSymbol(cx) {
    if (!this.lspReady()) return;
    const pos = this.position(), old = this.symbolAt();
    const name = await this.replies.ask("prompt", { title: "Rename symbol", value: old, select: { start: 0, end: old.length }, buttons: [{ id: "cancel", label: "Cancel" }, { id: "ok", label: "Rename", kind: "primary" }] }, { width: 420 });
    if (!name || name === old || name === "cancel") return;
    try {
      const edit = await this.lsp.request("rename", { path: this.path, ...pos, newName: name });
      await this.applyEdit(edit, cx);
    } catch (e) {
      notify({ title: "Rename symbol", body: String(e.message), level: "error" });
    }
  }

  // applyEdit applies a workspace edit: to this file and other open files in
  // their editors (they stay unsaved, as in VS Code), to other files on disk.
  async applyEdit(edit, cx, title = "Rename symbol") {
    let files = 0;
    // In any space: the server's positions count in the text an open editor has.
    const open = spaces().flatMap((s) => liveFiles(s.id)).filter((f) => (f.machine ?? null) === this.machine);
    for (const change of edit?.changes ?? []) {
      const other = change.path !== this.path && open.find((f) => f.path === change.path);
      if (change.path === this.path) this.applyEdits(change.edits);
      else if (other) postRequest({ pane: other.pane, edits: change.edits });
      else if (!(await this.editOnDisk(change))) continue;
      files++;
    }
    if (!files) notify({ title, body: "Nothing to change.", level: "info", timeout: 2000 });
    else if (files > 1 || edit.changes[0].path !== this.path) notify({ title, body: `Changed ${files} file${files === 1 ? "" : "s"}.`, level: "success", timeout: 2500 });
    cx.notify();
  }

  applyEdits(edits) {
    const doc = this.doc;
    if (!doc.editable) return;
    const sorted = [...edits].sort((a, b) => b.range.start.line - a.range.start.line || b.range.start.character - a.range.start.character);
    for (const e of sorted) {
      const text = doc.text(), starts = lineStarts(text);
      doc.state.set_selected_range({ start: posToOffset(starts, e.range.start, text.length), end: posToOffset(starts, e.range.end, text.length) });
      doc.state.replace(e.newText);
    }
  }

  // editOnDisk applies a change to a file that is not open; false, with a notification, when it cannot.
  async editOnDisk(change) {
    const sorted = [...change.edits].sort((a, b) => b.range.start.line - a.range.start.line || b.range.start.character - a.range.start.character);
    const why = await changeOnDisk(change.path, this.machine, (text) => {
      for (const e of sorted) {
        const starts = lineStarts(text);
        text = text.slice(0, posToOffset(starts, e.range.start, text.length)) + e.newText + text.slice(posToOffset(starts, e.range.end, text.length));
      }
      return text;
    });
    if (why) notify({ title: "Edit", body: `${this.rel(change.path)} ${why}: it was not changed.`, level: "error" });
    return !why;
  }

  // --- refactoring ---

  // selectionRange is the selection (or the cursor) as an LSP range.
  selectionRange() {
    const text = this.doc.text(), starts = lineStarts(text), sel = this.doc.state.selected_range();
    return { start: offsetToPos(starts, Math.min(sel.start, sel.end)), end: offsetToPos(starts, Math.max(sel.start, sel.end)) };
  }

  async format(cx) {
    if (!this.lspReady() || !this.doc.editable) return;
    try {
      const edits = await this.lsp.request("formatting", { path: this.path, tabSize: this.doc.settings.size, insertSpaces: !this.doc.settings.tabs });
      if (edits?.length) this.applyEdits(edits);
      else notify({ title: "Format Document", body: "Already formatted.", level: "info", timeout: 2000 });
    } catch (e) {
      notify({ title: "Format Document", body: String(e.message), level: "error" });
    }
    cx.notify();
  }

  // codeActions lists the language server's actions for the selection
  // (quick fixes, refactorings, source actions: `only` narrows the kind)
  // and applies the chosen one.
  /**
   * @param {string[] | null} only
   * @param {any} cx
   * @param {import("herdr").OverlaySpec["kind"]} [kind]
   */
  async codeActions(only, cx, kind = "dialog") {
    if (!this.lspReady()) return;
    const label = only?.[0] === "refactor" ? "Refactor" : only?.[0] === "source" ? "Source Action" : "Quick Fix";
    let actions;
    try {
      actions = (await this.lsp.request("codeActions", { path: this.path, range: this.selectionRange(), ...(only ? { only } : {}) })) ?? [];
    } catch (e) {
      notify({ title: label, body: String(e.message), level: "error" });
      return;
    }
    if (!actions.length) { notify({ title: label, body: "No actions available here.", level: "info", timeout: 2500 }); return; }
    const items = actions.map((a) => ({ id: a.id, label: (a.isPreferred ? "★ " : "") + a.title, disabled: a.disabled?.reason ?? false }));
    const choice = await this.replies.ask("menu", { items }, { kind, width: 380 });
    if (!choice) return;
    try {
      await this.applyEdit(await this.lsp.request("applyCodeAction", { id: choice }), cx, label);
    } catch (e) {
      notify({ title: label, body: String(e.message), level: "error" });
    }
  }

  // clipboard cuts, copies or pastes the selection, for the context menu.
  clipboard(action, cx) {
    const state = this.doc.state;
    if (!state) return;
    const sel = state.selected_range(), text = this.doc.text().slice(Math.min(sel.start, sel.end), Math.max(sel.start, sel.end));
    if (action !== "paste") { if (text) cx.write_to_clipboard(text); if (action === "cut" && this.doc.editable) state.replace(""); }
    else if (this.doc.editable) { const pasted = cx.read_from_clipboard(); if (pasted !== undefined) state.replace(pasted); }
    this.focusEditor();
    cx.notify();
  }

  // contextMenu is the editor's menu, as VS Code's: at the pointer for a
  // right click, centered from the keyboard (⇧F10). The cursor is where the
  // click put it; the actions work there.
  async contextMenu(cx, kind) {
    const doc = this.doc;
    if (!doc.state) return;
    const lsp = Boolean(doc.lsp) || "No language server for this file";
    const off = lsp === true ? false : lsp;
    const sel = doc.state.selected_range();
    const nav = navState(this.space);
    const items = [
      { id: "definition", label: "Go to Definition", keys: "F12", disabled: off },
      { id: "typeDefinition", label: "Go to Type Definition", disabled: off },
      { id: "implementation", label: "Go to Implementations", keys: "⌘F12", disabled: off },
      { id: "references", label: "Find All References", keys: "⇧F12", disabled: off },
      { separator: true },
      { id: "rename", label: "Rename Symbol", keys: "F2", disabled: off || (!doc.editable && "Read-only") },
      { id: "refactor", label: "Refactor…", keys: "⌃⇧R", disabled: off || (!doc.editable && "Read-only") },
      { id: "quickFix", label: "Quick Fix…", keys: "⌘.", disabled: off || (!doc.editable && "Read-only") },
      { id: "sourceAction", label: "Source Action…", disabled: off || (!doc.editable && "Read-only") },
      { id: "format", label: "Format Document", keys: "⇧⌥F", disabled: off || (!doc.editable && "Read-only") },
      { separator: true },
      { id: "cut", label: "Cut", keys: "⌘X", disabled: sel.start === sel.end || !doc.editable },
      { id: "copy", label: "Copy", keys: "⌘C", disabled: sel.start === sel.end },
      { id: "paste", label: "Paste", keys: "⌘V", disabled: !doc.editable },
      { separator: true },
      { id: "back", label: "Go Back", keys: "⌃-", disabled: !nav.back },
      { id: "forward", label: "Go Forward", keys: "⌃⇧-", disabled: !nav.forward },
      { id: "lastEdit", label: "Go to Last Edit Location", keys: "⌘K ⌘Q", disabled: !lastEdit(this.space) },
      { separator: true },
      { id: "find", label: "Find", keys: "⌘F" },
      { id: "replace", label: "Replace", keys: "⌥⌘F", disabled: !doc.editable },
      { id: "outline", label: "Go to Symbol in File…", keys: "⇧⌘O", disabled: off },
      { id: "searchFiles", label: "Find in Files", keys: "⇧⌘F" },
      { separator: true },
      { id: "copyPath", label: "Copy Path" },
      { id: "copyRel", label: "Copy Relative Path" },
      { id: "reveal", label: "Reveal in Files" },
      ...(doc.lang.viewer === "markdown" ? [{ separator: true }, { id: "preview", label: doc.mode === "preview" ? "Show Source" : "Open Preview", keys: "⇧⌘V" },
        ...(doc.mode === "preview" ? [{ id: "markdownWidth", label: widthMode() === "page" ? "Full Width" : "Page Width" }] : [])] : []),
    ];
    const choice = await this.replies.ask("menu", { items }, { kind, width: 260 });
    if (!choice) return;
    if (choice === "copyPath") cx.write_to_clipboard(this.path);
    else if (choice === "copyRel") cx.write_to_clipboard(this.rel());
    else await this.command(choice, cx);
    cx.notify();
  }

  // --- find in file ---

  openFind(replace, cx) {
    const doc = this.doc;
    if (!doc.state) return;
    if (!this.find) this.find = { caseSensitive: false, wholeWord: false, regex: false, matches: [], index: -1, showReplace: replace };
    this.find.showReplace = replace || this.find.showReplace;
    const sel = doc.state.selected_range();
    if (sel.end > sel.start && sel.end - sel.start < 200) {
      const picked = doc.text().slice(sel.start, sel.end);
      if (!picked.includes("\n")) this.findQuery.set_value(picked);
    }
    this.refreshFind();
    this.findQuery.focus();
    this.findQuery.set_selected_range({ start: 0, end: this.findQuery.value().length });
    cx.notify();
  }

  closeFind(cx) {
    if (!this.find) return;
    this.find = null;
    this.focusEditor();
    cx.notify();
  }

  refreshFind() {
    const f = this.find, doc = this.doc;
    if (!f || !doc.state) return;
    const found = findAll(doc.text(), this.findQuery.value(), f);
    f.invalid = found === null;
    f.matches = found ?? [];
    const at = doc.state.selected_range().start;
    f.index = f.matches.findIndex((m) => m.start >= at);
  }

  findStep(by, cx) {
    const f = this.find, doc = this.doc;
    if (!f || !doc.state || !f.matches.length) { cx.notify(); return; }
    if (by === 0) f.index = Math.max(0, f.index);
    else f.index = ((f.index < 0 ? 0 : f.index + by) + f.matches.length) % f.matches.length;
    const m = f.matches[f.index];
    doc.state.set_selected_range({ start: m.start, end: m.end });
    this.updateCursor();
    cx.notify();
  }

  replaceOne(cx) {
    const f = this.find, doc = this.doc;
    if (!f || !doc.editable || !f.matches.length) return;
    const sel = doc.state.selected_range();
    const current = f.matches.find((m) => m.start === sel.start && m.end === sel.end);
    if (current) doc.state.replace(this.replacement(current));
    this.refreshFind();
    this.findStep(current ? 0 : 1, cx);
  }

  replaceAll(cx) {
    const f = this.find, doc = this.doc;
    if (!f || !doc.editable) return;
    const list = [...f.matches].reverse();
    for (const m of list) {
      const by = this.replacement(m);
      doc.state.set_selected_range(m);
      doc.state.replace(by);
    }
    this.refreshFind();
    notify({ title: "Replace", body: `Replaced ${list.length} occurrence${list.length === 1 ? "" : "s"}.`, level: "info", timeout: 2000 });
    cx.notify();
  }

  replacement(m) {
    const f = this.find, by = this.findReplace.value();
    if (!f.regex) return by;
    const found = this.doc.text().slice(m.start, m.end);
    try { return found.replace(new RegExp(this.findQuery.value(), f.caseSensitive ? "u" : "iu"), by); } catch { return by; }
  }

  // --- commands ---

  listen(cx) {
    cx.spawn(async (cx) => {
      for (;;) {
        const command = await nextCommand();
        if (command === "focus") { this.focusEditor(); cx.notify(); continue; }
        if (!this.focusedPane()) continue;
        await this.command(command, cx);
        cx.notify();
      }
    });
  }

  async command(command, cx) {
    const doc = this.doc;
    switch (command) {
      case "save": return this.save(cx);
      case "saveAll": return this.bot ? this.save(cx) : this.saveAll();
      case "close": return this.bot ? undefined : this.close(cx);
      case "leave": {
        if (!this.bot) return;
        const steps = shared(KEYS.botsNext);
        setShared(KEYS.botsNext, null);
        if (await this.close(cx)) navigate({ steps });
        return;
      }
      case "keep": return this.keep();
      case "find": return this.openFind(false, cx);
      case "replace": return this.openFind(true, cx);
      case "findNext": return this.findStep(1, cx);
      case "findPrev": return this.findStep(-1, cx);
      case "quickOpen": return this.openPicker("");
      case "gotoLine": return this.openPicker(":");
      case "outline": return this.openPicker("@");
      case "symbols": return this.openPicker("#");
      case "definition": case "typeDefinition": case "implementation": case "references": return this.locate(command, cx);
      case "hover": return this.showHover(cx);
      case "rename": return this.renameSymbol(cx);
      case "back": return this.go(-1, cx);
      case "forward": return this.go(1, cx);
      case "searchFiles": {
        const bot = this.bot || doc instanceof BotDoc;
        if (bot && spaceOf(this.space)?.machine !== null)
          return notify({ title: "Find in Files", body: "Select a local space or use ⌘F to search this bot file.", level: "info" });
        return showPanel("search", { query: doc.state ? this.selectionText() : "", bot });
      }
      case "reveal": return showPanel("files", { reveal: this.path });
      case "markdownWidth": if (doc.lang.viewer === "markdown") toggleWidth(); return;
      case "preview": {
        const mode = toggledMode(doc.lang.viewer, doc.mode);
        if (mode !== doc.mode) { doc.mode = mode; this.focusEditor(); }
        // Opening the preview again renders the diagrams that failed: the cause may have passed.
        // A renderer installed from a terminal shows here too. Images are read anew: their files may have changed.
        if (mode === "preview") {
          this.markdown?.retry((d) => (d.state === "error" && !d.final) || d.state === "missing", cx);
          this.markdown?.reloadPictures(cx);
        }
        return;
      }
      case "wrap": if (doc.state) { doc.wrap = !doc.wrap; doc.state.set_soft_wrap(doc.wrap); } return;
      case "escape": if (this.hover) this.hover = null; else if (this.find) this.closeFind(cx); return;
      case "lastEdit": { const to = lastEdit(this.space); if (to) this.goTo(to.path, { line: to.line, character: to.character }, cx, { preview: false }); return; }
      case "format": return this.format(cx);
      case "installLsp": {
        const pkg = this.missingPackage(this.serverOf());
        if (pkg) this.installLsp(pkg, cx);
        else notify({ title: "Language features", body: `Nothing to install for ${doc.name}.`, level: "info" });
        return;
      }
      case "quickFix": return this.codeActions(null, cx);
      case "refactor": return this.codeActions(["refactor"], cx);
      case "sourceAction": return this.codeActions(["source"], cx);
      case "contextMenu": return this.contextMenu(cx, "dialog");
      case "cut": case "copy": case "paste": return this.clipboard(command, cx);
    }
  }

  // saveAll asks every open editor of the space to save.
  saveAll() {
    for (const f of liveFiles(this.space)) if (f.dirty) postRequest({ pane: f.pane, save: true });
  }

  selectionText() {
    const sel = this.doc.state.selected_range();
    const s = this.doc.text().slice(sel.start, sel.end);
    return s.includes("\n") ? "" : s;
  }

  openPicker(prefix) {
    // A file opened while its machine was away or busy has no workspace yet (findRoot): Quick Open would list the machine's home.
    if (!this.root) {
      notify({ title: "Quick Open", body: `The workspace of this file is not known yet: ${this.machine ?? "its machine"} has not answered.`, level: "info" });
      return;
    }
    openOverlay({
      mod: MODS.code, kind: "dialog", width: 640,
      props: { view: "picker", prefix, pane: this.pane, space: this.space, machine: this.machine, root: this.root, path: this.path, lsp: Boolean(this.doc.lsp) },
    });
  }

  // --- render ---

  // sync runs at the start of render: it claims the pane, follows requests,
  // starts queued work and publishes this file's state. No cx.notify() here.
  sync(cx) {
    this.replies.poll();
    if (checking()) return;
    if (this.bot && !this.path) this.openDocument(props());
    if (!this.bot && !this.pane) {
      this.pane = claimPane(this.space);
      if (this.pane) this.named = null;
    }
    const mine = (r) => (r.pane ? r.pane === this.pane : r.path === this.path && (r.machine ?? null) === this.machine);
    for (const req of takeRequests(mine, this.handled)) {
      if (req.line) this.doc.reveal = { line: req.line - 1, character: Math.max(0, (req.column ?? 1) - 1) };
      if (!req.edits && !req.save) this.doc.revealDue = true;
      if (req.pin) this.keep();
      if (req.edits) this.pendingEdits = [...(this.pendingEdits ?? []), req.edits];
      if (req.save) cx.spawn(async (cx) => this.save(cx));
      if (Number.isInteger(req.index)) this.moveTo = req.index;
    }
    // Edits wait for the text: a request can come before the file is read.
    // Applied from a timer: an edit fires the editor's change event, which
    // re-renders, and render must not.
    if (this.pendingEdits && this.doc.kind === "text") {
      const all = this.pendingEdits;
      this.pendingEdits = null;
      cx.timer.after(0, (cx) => { for (const edits of all) this.applyEdits(edits); cx.notify(); });
    }
    this.disk.start(cx);
    if (this.doc.queued) { this.doc.queued = false; cx.spawn(async (cx) => this.load(cx)); }
    else if (this.doc.revealDue && this.doc.kind === "text") this.reveal(cx);
    // The save took a change on disk after it (Doc.save): the language server gets the new text too.
    if (this.doc.reloadedText) {
      this.doc.reloadedText = false;
      if (this.doc.lsp) this.lsp?.change(this.doc.path, this.doc.text());
    }
    if (this.pollDue) {
      this.pollDue = false;
      if (!this.polling) { this.polling = true; cx.spawn(async (cx) => { try { await this.reloadFromDisk(cx); } finally { this.polling = false; } }); }
    }
    if (this.bot) {
      const tabs = /** @type {any[]} */ (shared(KEYS.botsTabs));
      const tab = tabs.find(t => t.path === this.path);
      if (tab && Boolean(tab.dirty) !== this.doc.dirty) {
        tab.dirty = this.doc.dirty;
        setShared(KEYS.botsTabs, tabs);
      }
      return;
    }
    if (!this.pane) return;
    const tab = this.myTab();
    // A preview takes the place of the one it replaced (tab.move counts from 1).
    if (tab && Number.isInteger(this.moveTo)) { run("tab.move", { id: tab, index: this.moveTo + 1 }); this.moveTo = null; }
    // The pane's name is its header (the file's path); the tab's, its name.
    const named = `${this.rel()}\0${this.doc.dirty}`;
    if (tab && named !== this.named) {
      this.named = named;
      run("pane.rename", { pane: this.pane, name: this.rel() });
      run("tab.rename", { id: tab, name: (this.doc.dirty ? "● " : "") + this.name });
    }
    const state = JSON.stringify([this.path, this.machine, this.space, this.preview, this.doc.dirty]);
    if (state !== this.published) {
      this.published = state;
      registerFile(this.pane, { path: this.path, machine: this.machine, space: this.space, preview: this.preview, dirty: this.doc.dirty });
      if (!this.preview && this.root) rememberRecent(this.machine, this.root, this.rel());
    }
  }

  // updateCursor follows the cursor for the status bar and for Go Back: a
  // move of more than 10 lines records where it was, as VS Code does.
  updateCursor() {
    const doc = this.doc;
    if (!doc.state) { this.cursor = null; return; }
    const sel = doc.state.selected_range();
    this.cursor = { ...offsetToPos(lineStarts(doc.text()), sel.end), selected: Math.abs(sel.end - sel.start) };
    const was = this.lastPlace;
    if (was && Math.abs(was.line - this.cursor.line) > 10) navRecord(this.space, was);
    this.lastPlace = { path: this.path, machine: this.machine, line: this.cursor.line, character: this.cursor.character };
  }

  render(cx) {
    this.sync(cx);
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme()), doc = this.doc;
    return v_flex().id("code-file").size_full().min_h(0).bg(t.background).text_color(t.foreground).text_size(12.5)
      .track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.keystroke === "escape" && (this.find || this.hover)) { this.command("escape", cx); cx.notify(); }
      })
      .child(this.renderToolbar(t))
      .when(Boolean(doc.conflict || doc.notice), (el) => el.child(this.renderBanner(t)))
      .when(doc.kept.length > 0, (el) => el.child(this.renderKept(t)))
      .when(Boolean(this.find && doc.state), (el) => el.child(this.renderFind(t)))
      .child(div().id("code-body").flex_1().min_h(0).relative()
        .on_mouse_up("left", (e, cx) => this.onEditorClick(e, cx))
        .on_mouse_down("right", (_e, cx) => { this.updateCursor(); cx.spawn(async (cx) => this.contextMenu(cx, "popup")); })
        .on_key_up((_e, cx) => { this.updateCursor(); cx.notify(); })
        .child(this.renderBody(t, cx)))
      .when(Boolean(this.hover), (el) => el.child(this.renderHover(t)))
      .child(this.renderStatus(t));
  }

  onEditorClick(e, cx) {
    const doc = this.doc;
    if (!doc.state) return;
    this.updateCursor();
    this.hover = null;
    const sel = doc.state.selected_range();
    if (e.modifiers.platform && sel.start === sel.end) cx.spawn(async (cx) => this.locate("definition", cx));
    cx.notify();
  }

  // renderBar is a line over the text: kind "info", "warning" or "error", actions [id, label, run(cx)].
  renderBar(t, id, kind, text, actions) {
    return h_flex().id(id).flex_none().min_h(32).px(12).py(4).gap(10).items_center()
      .bg(/** @type {import("gpui-kit").Color} */ (kind === "error" ? t.ansi1 + "22" : kind === "info" ? t.ansi4 + "1a" : t.blocked + "22")).border_b(1).border_color(t.border)
      .child(icon(kind === "error" ? "error" : kind === "info" ? "info" : "alert", 14).text_color(kind === "error" ? t.ansi1 : kind === "info" ? t.ansi4 : t.blocked))
      .child(div().flex_1().min_w(0).text_size(12).child(text))
      .children(actions.map(([id, label, fn]) => div().id(`ban-${id}`).px(8).h(22).flex().items_center().rounded(5).text_size(12)
        .border_1().border_color(t.input).cursor_pointer().hover((s) => s.bg(t.hover)).on_click((_e, cx) => { fn(cx); cx.notify(); }).child(label)));
  }

  // renderKept offers the newest unsaved text of an earlier session whose file changed since.
  renderKept(t) {
    const doc = this.doc, text = doc.kept[0];
    const act = (run) => (cx) => cx.spawn(async (cx) => {
      try {
        await run();
      } catch (e) {
        notify({ title: `The kept changes of ${doc.name}`, body: String(e?.message ?? e), level: "error" });
      }
      cx.notify();
    });
    return this.renderBar(t, "kept", "warning", "Unsaved changes from an earlier session are kept, but the file changed on disk since.", [
      ["compare", "Compare", () => this.replies.ask("compare", { title: `${doc.name}: kept changes`, diff: unified(doc.text(), text, { from: "editor", to: "kept changes" }), buttons: [{ id: "close", label: "Close", kind: "primary" }] }, { width: 0.7 })],
      ...(doc.editable ? [["restore", "Restore", act(() => doc.restoreKept())]] : []),
      ["discard", "Discard", act(() => doc.discardKept())]]);
  }

  renderBanner(t) {
    const doc = this.doc, c = doc.conflict;
    const bar = (kind, text, actions) => this.renderBar(t, "banner", kind, text, actions);
    if (!c) return bar("info", doc.notice, []);
    if (c.kind === "restored") return bar("info", "Unsaved changes from your last session were restored.", [["ok", "OK", () => { doc.conflict = null; }]]);
    if (c.kind === "deleted") return bar("warning", "The file was deleted on disk. Saving creates it again.", [["ok", "OK", () => doc.acceptDeletion()]]);
    if (c.kind === "replaced") return bar("warning", replacedText(c.now), []);
    return bar("warning", c.kind === "save" ? "The file changed on disk; it was not saved." : "The file changed on disk while you have unsaved changes.", [
      ["resolve", "Compare…", (cx) => cx.spawn(async (cx) => this.resolveConflict(cx))],
      ["reload", "Reload from Disk", (cx) => cx.spawn(async (cx) => this.useDisk(cx))],
      ["mine", "Keep Mine", () => doc.keepMine()]]);
  }

  renderFind(t) {
    const f = this.find;
    const count = f.invalid ? "Invalid regex" : this.findQuery.value() ? (f.matches.length ? `${f.index + 1} of ${f.matches.length}` : "No results") : "";
    const field = (id, state) => div().id(id).h(26).px(6).flex_1().min_w(80).flex().items_center().rounded(5).border_1().border_color(t.input).bg(t.background)
      .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .on_key_down((e, cx) => { if (e.keystroke === "escape") { cx.stop_propagation(); this.closeFind(cx); } })
      .child(Input.new(state).w_full().text_size(12.5));
    const toggle = (key, text, label) => textToggle(t, `f-${key}`, text, label, f[key], () => { f[key] = !f[key]; this.refreshFind(); });
    return v_flex().id("find").flex_none().px(10).py(6).gap(6).bg(t.chrome).border_b(1).border_color(t.border)
      .child(h_flex().gap(6).items_center()
        .child(toolButton(t, "f-more", f.showReplace ? "chevron-down" : "chevron-right", "Toggle Replace", () => { f.showReplace = !f.showReplace; }, { size: 20 }))
        .child(field("f-query", this.findQuery))
        .child(toggle("caseSensitive", "Aa", "Match Case")).child(toggle("wholeWord", "ab", "Match Whole Word")).child(toggle("regex", ".*", "Use Regular Expression"))
        .child(div().w(84).text_size(11.5).text_color(f.invalid ? t.ansi1 : t.muted).child(count))
        .child(toolButton(t, "f-prev", "arrow-up", "Previous Match (⇧⌘G)", (_e, cx) => this.findStep(-1, cx), { size: 22 }))
        .child(toolButton(t, "f-next", "arrow-down", "Next Match (⌘G)", (_e, cx) => this.findStep(1, cx), { size: 22 }))
        .child(toolButton(t, "f-close", "x", "Close (Esc)", (_e, cx) => this.closeFind(cx), { size: 22 })))
      .when(f.showReplace, (el) => el.child(h_flex().gap(6).items_center().pl(26)
        .child(field("f-replace", this.findReplace))
        .child(toolButton(t, "f-r1", "replace", "Replace", (_e, cx) => this.replaceOne(cx), { size: 22, disabled: !this.doc.editable }))
        .child(toolButton(t, "f-rall", "replace-all", "Replace All", (_e, cx) => this.replaceAll(cx), { size: 22, disabled: !this.doc.editable }))
        .child(div().w(88))));
  }

  renderBody(t, cx) {
    const doc = this.doc;
    if (doc.kind === "loading") return div().size_full().flex().items_center().justify_center().child(spinner(t, 16));
    if (doc.kind === "image") return this.renderImage(t);
    if (doc.kind === "text" && doc.lang.viewer === "markdown" && doc.mode === "preview") {
      this.markdown ??= new MarkdownPreview(`md-${this.pane}`, doc.name, (url, cx) => this.followLink(url, cx), { dir: dirname(this.path), machine: this.machine });
      this.markdown.update(doc.text(), t.background, cx);
      return div().id("md-wrap").size_full().overflow_y_scrollbar()
        .on_size_change((size, cx) => this.measureBody(size, cx))
        .child(this.markdown.render(t, this.bodySize?.width ?? null));
    }
    if (doc.kind === "text") return Editor.new(doc.state).size_full();
    const messages = {
      binary: `This file is binary (${formatSize(doc.size)}) and is not shown.`,
      large: `This file is too large to show (${formatSize(doc.size)}).`,
      missing: "This file does not exist.", dir: "This is a folder.", error: doc.error ?? "This file cannot be opened.",
    };
    return v_flex().size_full().items_center().justify_center().gap(8).text_color(t.muted)
      .child(icon(doc.kind === "error" ? "error" : "file", 28).text_color(t.dim))
      .child(div().child(messages[doc.kind] ?? doc.kind));
  }

  // measureBody keeps the body's size in the pixels the view writes:
  // on_size_change gives window pixels, which Herdr's zoom scales.
  measureBody({ width, height }, cx) {
    const zoom = /** @type {number} */ (settings().zoom);
    const size = { width: width / zoom, height: height / zoom };
    if (size.width === this.bodySize?.width && size.height === this.bodySize?.height) return;
    this.bodySize = size;
    cx.notify();
  }

  renderImage(t) {
    const doc = this.doc, img = doc.image;
    const box = this.bodySize ?? { width: 600, height: 400 };
    const natural = img.dims ?? { width: Math.min(box.width - 40, 512), height: Math.min(box.height - 40, 512) };
    const fit = Math.min(1, (box.width - 40) / natural.width, (box.height - 40) / natural.height);
    const scale = doc.zoom === "actual" ? 1 : fit;
    const zoom = doc.zoom === "actual" ? "100% · click to fit" : fit < 1 ? `${Math.round(fit * 100)}% · click for 100%` : "100%";
    return v_flex().id("img-wrap").size_full().bg(t.canvas)
      .on_size_change((size, cx) => this.measureBody(size, cx))
      .child(div().id("img-scroll").flex_1().min_h(0).overflow_scroll().flex().items_center().justify_center()
        .when(fit < 1, (el) => el.cursor_pointer().on_click((_e, cx) => { doc.zoom = doc.zoom === "actual" ? "fit" : "actual"; cx.notify(); }))
        .child(image(img.src).w(Math.max(1, natural.width * scale)).h(Math.max(1, natural.height * scale)).flex_none()))
      .child(h_flex().h(24).px(12).gap(12).items_center().text_size(11.5).text_color(t.muted).border_t(1).border_color(t.border)
        .child(div().child(img.dims ? `${img.dims.width} × ${img.dims.height}` : "SVG"))
        .child(div().child(formatSize(img.size)))
        .child(div().child(zoom)));
  }

  followLink(url, cx) {
    if (/^[a-z][a-z0-9+.-]*:/i.test(url) && !url.startsWith("file:")) { io.openOnDesktop(url); return; }
    const [target, anchor] = url.replace(/^file:\/\//, "").split("#");
    if (!target) return;
    const path = resolvePath(dirname(this.path), decodeURIComponent(target));
    const line = /^L(\d+)/.exec(anchor ?? "")?.[1];
    this.goTo(path, { line: line ? Number(line) - 1 : 0, character: 0 }, cx);
  }

  renderHover(t) {
    return div().id("hover").flex_none().max_h(200).overflow_y_scrollbar().px(14).py(8).bg(t.popover).border_t(1).border_color(t.border)
      .child(TextView.markdown(`hover-${this.pane}`, this.hover).selectable(true));
  }

  // renderToolbar holds the file's actions, as VS Code's editor title does:
  // navigation on the left; word wrap, the Markdown preview's width and the
  // Markdown preview toggle on the right.
  renderToolbar(t) {
    const doc = this.doc, nav = navState(this.space);
    const source = doc.kind === "text" && doc.mode === "source";
    return h_flex().id("toolbar").h(30).flex_none().px(6).gap(2).items_center().text_size(11.5).text_color(t.muted)
      .bg(t.chrome).border_b(1).border_color(t.border)
      .child(toolButton(t, "tb-back", "arrow-left", "Go Back (⌃-)", (_e, cx) => this.go(-1, cx), { size: 22, disabled: !nav.back }))
      .child(toolButton(t, "tb-fwd", "arrow-right", "Go Forward (⌃⇧-)", (_e, cx) => this.go(1, cx), { size: 22, disabled: !nav.forward }))
      .child(div().flex_1())
      .when(Boolean(source && doc.state), (el) => el.child(toolButton(t, "tb-wrap", "wrap", doc.wrap ? "Turn Off Word Wrap (⌥Z)" : "Word Wrap (⌥Z)",
        (_e, cx) => this.command("wrap", cx), { size: 22, active: doc.wrap })))
      .when(doc.kind === "text" && doc.lang.viewer === "markdown" && doc.mode === "preview", (el) => el.child(this.widthToggle(t)))
      .when(doc.kind === "text" && doc.lang.viewer === "markdown", (el) => el.child(this.modeToggle(t)));
  }

  // widthToggle switches every Markdown preview between a centered page and the pane's width.
  widthToggle(t) {
    const page = widthMode() === "page";
    return toolButton(t, "tb-width", page ? "width-full" : "width-page", page ? "Full Width" : "Page Width",
      (_e, cx) => this.command("markdownWidth", cx), { size: 22 });
  }

  // modeToggle switches a Markdown file between its preview and its source, as ⇧⌘V does.
  modeToggle(t) {
    const preview = this.doc.mode === "preview";
    return toolButton(t, "tb-mode", preview ? "code" : "book-open", preview ? "Show Source (⇧⌘V)" : "Open Preview (⇧⌘V)",
      (_e, cx) => this.command("preview", cx), { size: 22 });
  }

  // renderStatus is the status bar under the file. Its fields (lib/status.js)
  // give way from the least important when the bar is narrow; the message under
  // the cursor takes the space that is left.
  renderStatus(t) {
    const doc = this.doc, text = Boolean(doc.state), preview = doc.mode === "preview";
    const diagnostics = doc.diagnostics ?? [];
    const server = this.serverOf();
    const missing = this.missingPackage(server);
    const fields = statusFields({
      text, preview, cursor: this.cursor, settings: doc.settings, eol: doc.format.eol, language: doc.lang.label,
      lsp: doc.lang.lsp ? (missing ? this.installLabel(missing) : this.lspLabel(server)) : null, diagnostics,
    });
    const room = this.statusWidth === null ? null : fieldsRoom(this.statusWidth, { pad: STATUS_PAD, gap: STATUS_GAP });
    const shown = fitFields(fields, room, { charWidth: STATUS_CHAR, gap: STATUS_GAP });
    const here = text && !preview && this.cursor ? diagnosticAt(diagnostics, this.cursor.line) : null;
    const field = (f) => {
      if (f.id === "diagnostics") return this.diagnosticsItem(f, t);
      if (f.id === "lsp") return this.lspItem(f.text, server, missing, t);
      return div().id(`st-${f.id}`).flex_none().whitespace_nowrap().child(f.text);
    };
    const [before, after] = [shown.filter((f) => f.id === "diagnostics"), shown.filter((f) => f.id !== "diagnostics")];
    return h_flex().id("status").h(24).flex_none().px(STATUS_PAD).gap(STATUS_GAP).items_center().overflow_hidden()
      .text_size(11.5).text_color(t.muted).bg(t.chrome).border_t(1).border_color(t.border)
      .on_size_change(({ width }, cx) => {
        const w = width / /** @type {number} */ (settings().zoom); // window pixels, which Herdr's zoom scales
        if (w !== this.statusWidth) { this.statusWidth = w; cx.notify(); }
      })
      .children(before.map(field))
      .child(div().id("st-message").flex_1().min_w(0).truncate().text_color(here ? severityColor(here.severity, t) : t.muted)
        .child(here ? here.message.split("\n")[0] : ""))
      .children(after.map(field));
  }

  diagnosticsItem(f, t) {
    const label = `${f.errors} error${f.errors === 1 ? "" : "s"}, ${f.warnings} warning${f.warnings === 1 ? "" : "s"}. Show Problems (⇧⌘M)`;
    return h_flex().id("st-diagnostics").gap(8).flex_none().rounded(4).px(2).cursor_pointer().hover((s) => s.bg(t.hover))
      .role("button").accessibility_label(label).tooltip(label)
      .on_click(() => showPanel("problems"))
      .child(h_flex().gap(3).items_center().child(icon("error", 12).text_color(f.errors ? t.ansi1 : t.dim)).child(String(f.errors)))
      .child(h_flex().gap(3).items_center().child(icon("alert", 12).text_color(f.warnings ? t.blocked : t.dim)).child(String(f.warnings)));
  }

  // serverOf is the status of the server that has the file, if any.
  serverOf() {
    const doc = this.doc;
    return doc.lsp ? this.servers.find((s) => s.name === doc.lsp.server && s.root === doc.lsp.root) : null;
  }

  // missingPackage is the LSP package the file waits for: the Node runtime, or its server.
  missingPackage(server) {
    if (!this.doc.lang.lsp) return null;
    return this.lsp?.missing ?? (server?.state === "missing" ? server.package : null);
  }

  installLabel(missing) {
    return this.installing ? `LSP: installing ${this.installing}…` : `LSP: install ${missing}`;
  }

  // lspItem is the language-server field of the status bar; a missing LSP package is a
  // button that installs it, as the code.installLsp command does.
  lspItem(label, server, missing, t) {
    const item = div().id("st-lsp").flex_none().whitespace_nowrap().child(label);
    if (missing) {
      const hint = `${missing} is not installed. Click to install it from herdr-tools' package source.`;
      return item.text_color(t.ansi4).cursor_pointer().role("button").accessibility_label(hint).tooltip(hint)
        .on_click((_e, cx) => this.command("installLsp", cx)); // the code.installLsp command, the same path
    }
    return item.text_color(server?.state === "failed" || this.doc.lspError ? t.ansi1 : t.dim);
  }

  lspLabel(server) {
    const doc = this.doc;
    if (doc.lspError) return "LSP: unavailable";
    if (!doc.lsp) return this.lsp.connected ? "LSP: none" : "LSP: starting…";
    return server ? `${server.name}: ${server.state}` : doc.lsp.server;
  }

  async closeView() {
    this.closed = true;
    this.disk.stop();
    const doc = this.doc;
    if (doc.dirty) {
      await doc.backup().catch(() => {});
      if (!doc.dirty) await doc.dropBackup(); // a save ended while the backup was written
    }
    if (doc.lsp) this.lsp?.closeDoc(doc.path);
    doc.release();
    this.findQuery?.release();
    this.findReplace?.release();
    await this.lsp?.dispose();
    if (this.pane && !panes().some((p) => p.pane === this.pane)) unregisterFile(this.pane);
    // A save that still runs may yet write that text: it says itself when it cannot.
    if (doc.saving) await doc.running.catch(() => {});
    if (doc.dirty) {
      const body = doc instanceof BotDoc && !doc.owner ? "No draft was saved because the bot ID is unknown." : "They are kept: open the file again to get them back.";
      notify({ title: `${doc.name} was closed with unsaved changes`, body, level: "warning" });
    }
  }
}
