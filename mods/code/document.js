// One open file of an editor group: what it is, its editor state, and its
// relation to the file on disk (saved, changed on disk, in conflict) and to
// its backup (unsaved text kept across restarts, as VS Code's hot exit).
import { EditorState } from "gpui-base";
import { settings, theme, appHome } from "herdr";
import * as fs from "fs/promises";
import * as io from "./io.js";
import { fromDisk, toDisk, utf8Length, detectIndent, hash } from "./lib/text.js";
import { resolve as resolveEditorconfig } from "./lib/editorconfig.js";
import { languageOf, extension, initialMode } from "./lib/lang.js";
import { imageSize } from "./lib/bytes.js";

const BACKUPS = () => `${appHome()}/data/code/backups`;

export function syntaxColors(t) {
  return {
    keyword: t.ansi5, string: t.ansi2, comment: t.dim, function: t.ansi4, type: t.ansi3, number: t.ansi1,
    constant: t.ansi6, boolean: t.ansi6, "string.escape": t.ansi6, operator: t.muted, punctuation: t.muted,
    heading: t.ansi4, strong: t.foreground, code: t.ansi2, quote: t.dim, list: t.ansi5, link: t.ansi4,
  };
}

// editKind is the kind of a file on disk (io.readFile) for editing it: its own,
// or why its text must not be edited: "encoded" (not UTF-8: a save would change
// its bytes) or "large" (over io.EDIT_LIMIT).
/** @param {{ kind: string, size: number, raw?: string }} file */
function editKind(file) {
  if (file.kind !== "text") return file.kind;
  if (utf8Length(file.raw) !== file.size) return "encoded";
  return file.size > io.EDIT_LIMIT ? "large" : "text";
}

// conflictWith is the conflict with the file as it is on disk now (io.readFile):
// {kind, raw, stamp} over a text (raw null: the file is gone), which can be
// compared and overwritten; {kind: "replaced", now, stamp} over what cannot be
// edited (editKind, a folder), which the editor's text is never written over.
/** @param {"save" | "disk"} kind @param {{ kind: string, size: number, raw?: string, stamp?: string | null }} file */
function conflictWith(kind, file) {
  const stamp = file.stamp ?? null, now = editKind(file);
  if (now === "text") return { kind, raw: file.raw, stamp };
  if (now === "missing") return { kind, raw: null, stamp: null };
  return { kind: "replaced", now, stamp };
}

// saveSettings are a file's indentation and what a save changes, from its .editorconfig, else guessed from text.
async function saveSettings(path, machine, text) {
  const ec = resolveEditorconfig(path, await io.editorconfigs(path, machine).catch(() => []));
  const guess = detectIndent(text);
  return {
    tabs: ec.tabs ?? guess.tabs, size: ec.size ?? guess.size,
    trimTrailingWhitespace: ec.trimTrailingWhitespace, insertFinalNewline: ec.insertFinalNewline,
  };
}

// changeOnDisk writes change(text) over a file no editor has open: the text on
// disk, which the language server's positions count in, never unsaved text
// kept in a backup. That stays, and the editor offers it when the file opens.
// Returns why the file was not changed, or null.
/** @param {string} path @param {string | null} machine @param {(text: string) => string} change @returns {Promise<string | null>} */
export async function changeOnDisk(path, machine, change) {
  const file = await io.readFile(path, machine), kind = editKind(file);
  if (kind === "missing") return "is not there any more";
  if (kind !== "text") return "cannot be edited here";
  const { text, format } = fromDisk(file.raw);
  const raw = toDisk(change(text), format, await saveSettings(path, machine, text));
  try {
    await io.writeFile(path, raw, machine ? file.stamp : file.raw, machine);
    return null;
  } catch (e) {
    if (e instanceof io.ConflictError) return "changed on disk meanwhile";
    throw e;
  }
}

function backupKey(machine, path) {
  return hash(`${machine ?? ""}\0${path}`).toString(36);
}

export class Doc {
  constructor(path, machine) {
    this.path = path;
    this.machine = machine;
    this.lang = languageOf(path);
    this.kind = "loading"; // loading | text | image | binary | large | missing | dir | error
    this.state = null;
    this.readonly = false;
    this.notice = null; // why a text file is read-only
    this.size = 0;
    this.format = { bom: false, eol: "\n" };
    this.diskRaw = null; // the file's text as last read or written
    // On another machine: the file's stamp (size and modification time) as last
    // read or written, null for no file. A poll compares it before it reads.
    this.diskStamp = null;
    // The stamp of the file shown without its text (an image, a binary file, none
    // yet), or undefined when it was not read. A poll compares it (changed).
    this.seenStamp = undefined;
    this.gen = 0; // raised by every save and reload: a read that started before one is stale
    this.lastText = ""; // the editor's text when it closed
    this.savedText = ""; // the editor's text that matches diskRaw
    this.dirty = false;
    this.conflict = null; // {kind: "save" | "disk" | "replaced" (conflictWith) | "deleted" | "restored"}
    // Unsaved texts of earlier sessions whose file changed since, newest first: on
    // offer until the person restores or discards each, whatever happens to the file.
    this.kept = [];
    this.settings = { tabs: false, size: 2, trimTrailingWhitespace: false, insertFinalNewline: null };
    this.mode = initialMode(this.lang.viewer);
    this.image = null;
    this.error = null;
    this.lsp = null; // {server, root} once a language server has the file
    this.diagnostics = [];
    this.saving = false;
    this.running = null; // the last save, running or ended
  }

  get name() {
    return this.path.slice(this.path.lastIndexOf("/") + 1);
  }

  get editable() {
    return this.kind === "text" && !this.readonly;
  }

  // load reads the file; onChange(doc, cx) is called on every edit.
  async load(onChange) {
    try {
      if (this.lang.viewer === "image") return await this.loadImage();
      const file = await io.readFile(this.path, this.machine);
      this.seenStamp = file.stamp ?? null;
      this.size = file.size;
      const now = editKind(file);
      const backup = await this.readBackup();
      // Unsaved text of a file that is gone, or that cannot be edited now: the
      // editor shows that text, over no file.
      const only = now !== "text" && backup !== null;
      if (file.kind !== "text" && !only) { this.kind = file.kind; return; }
      const { text, format } = fromDisk(only ? "" : file.raw);
      this.format = format;
      this.diskRaw = only ? null : file.raw;
      this.diskStamp = only ? null : file.stamp ?? null;
      this.savedText = text;
      if (!only && now === "encoded") {
        this.readonly = true;
        this.notice = "This file is not UTF-8: it is shown read-only, as the editor would change its bytes on save.";
      } else if (!only && now === "large") {
        this.readonly = true;
        this.notice = `Large file (${(file.size / 1048576).toFixed(1)} MB): read-only, without highlighting.`;
      }
      let value = text;
      if (backup) {
        this.kept = backup.kept;
        if (only) {
          value = backup.text ?? this.kept.shift();
          this.conflict = now === "missing" ? { kind: "restored" } : conflictWith("disk", file);
        } else if (backup.text !== null && backup.base === hash(file.raw)) {
          value = backup.text;
          this.conflict = { kind: "restored" };
        } else if (backup.text !== null) {
          this.kept.unshift(backup.text);
        }
      }
      this.settings = await saveSettings(this.path, this.machine, value);
      const s = /** @type {any} */ (settings());
      this.state = EditorState.new({
        language: (only ? utf8Length(value) : file.size) > io.EDIT_LIMIT ? "text" : this.lang.grammar,
        value, readonly: this.readonly, font_family: s.font_family, font_size: s.font_size,
        tab_size: this.settings.size, hard_tabs: this.settings.tabs, syntax: syntaxColors(theme()),
      });
      this.dirty = value !== this.savedText;
      this.state.on("change", (_e, cx) => onChange(this, cx));
      this.kind = "text";
    } catch (e) {
      this.kind = "error";
      this.error = String(e?.message ?? e);
    }
  }

  // changed says whether a file shown without its text may be another one now,
  // to load again: on another machine a stat tells. Such a file has no unsaved text.
  async changed() {
    if (!this.machine) return true;
    const stamp = await io.statStamp(this.path, this.machine);
    return stamp !== this.seenStamp;
  }

  async loadImage() {
    if (this.machine) this.seenStamp = await io.statStamp(this.path, this.machine);
    let r;
    try {
      r = await io.readImage(this.path, this.machine);
    } catch (e) {
      if (await io.exists(this.path, this.machine)) throw e;
      this.kind = "missing";
      return;
    }
    if (r.large) { this.kind = "large"; this.size = r.large; return; }
    const ext = extension(this.path);
    this.image = { src: await io.cacheImage(r.bytes, ext), size: r.bytes.length, dims: ext === "svg" ? null : imageSize(r.bytes) };
    this.size = r.bytes.length;
    this.kind = "image";
  }

  // text is the editor's text; once it closed, the one it closed with: a save may still run.
  text() {
    return this.state ? this.state.value() : this.lastText;
  }

  // updateDirty compares the editor's text with the saved one: undoing back
  // to it makes the file clean again.
  updateDirty() {
    const was = this.dirty;
    this.dirty = this.state ? this.state.value() !== this.savedText : false;
    return was !== this.dirty;
  }

  // save writes the editor's text in the file's format. A file changed on
  // disk since it was read is not overwritten: conflict is set instead, and
  // keepMine makes the version it shows the one the next save writes over.
  async save() {
    if (!this.editable || this.saving) return false;
    this.running = this.saveNow();
    return this.running;
  }

  async saveNow() {
    this.saving = true;
    // The bar says so: saving makes the file again. One that came back meanwhile is a conflict.
    if (this.conflict?.kind === "deleted") this.acceptDeletion();
    try {
      const text = this.state.value();
      const raw = toDisk(text, this.format, this.settings);
      const stamp = await this.write(raw);
      this.gen++;
      if (this.machine) this.diskStamp = stamp ?? null;
      // Rules applied on save (trailing whitespace, final newline) change the text too.
      const shown = fromDisk(raw).text;
      // Text typed while the save ran (a round trip on another machine) stays, and stays unsaved.
      const typed = this.text() !== text;
      if (shown !== text && !typed) this.setText(shown);
      this.diskRaw = raw;
      this.savedText = shown;
      this.dirty = this.text() !== shown;
      this.conflict = null;
      // A backup made during the save names the old file as its base: the typed text gets a new one.
      if (this.dirty) await this.backup().catch(() => {});
      else await this.dropBackup();
      return true;
    } catch (e) {
      if (e instanceof io.ConflictError) {
        // What is there now cannot be read: no conflict to resolve, the error says why; the text stays unsaved.
        this.conflict = conflictWith("save", await io.readFile(this.path, this.machine));
        return false;
      }
      throw e;
    } finally {
      this.saving = false;
      // Not over a conflict this save raised: its bar already shows the disk's text.
      const again = this.reloadAgain && !this.conflict;
      this.reloadAgain = false;
      // Before the save returns: the editor draws what it left, a conflict too. A text
      // taken from disk here is for the editor to pass on (reloadedText): it has the language server.
      if (again && await this.reload().catch(() => false /* the next change on disk or poll tries again */)) this.reloadedText = true;
    }
  }

  // write puts raw in the file when it is still the one read: here its text is
  // compared; on another machine its stamp, which a touch or a new mode changes
  // too, so there a refused write looks whether the text is the same after all.
  /** @param {string} raw @returns {Promise<string | undefined>} */
  async write(raw) {
    if (!this.machine) return io.writeFile(this.path, raw, this.diskRaw, null);
    try {
      return await io.writeFile(this.path, raw, this.diskStamp, this.machine);
    } catch (e) {
      if (!(e instanceof io.ConflictError) || this.diskRaw === null) throw e;
      const now = await io.readFile(this.path, this.machine);
      if (!this.sameText(now)) throw e;
      this.diskStamp = now.stamp ?? null;
      return io.writeFile(this.path, raw, this.diskStamp, this.machine);
    }
  }

  // sameText says whether a file on disk (io.readFile) holds the text the editor
  // last read or wrote. Bytes that are not UTF-8 read as the same replacement
  // character whatever they are: such a text is the same as none, unless the
  // editor only shows it.
  sameText(file) {
    return file.kind === "text" && file.raw === this.diskRaw && (this.readonly || editKind(file) !== "encoded");
  }

  // acceptDeletion: the file is gone and the editor knows; the next save makes it.
  acceptDeletion() {
    this.conflict = null;
    this.diskRaw = null;
    this.diskStamp = null;
  }

  // setText replaces the editor's text, keeping the cursor where it was.
  setText(text) {
    if (!this.state) { this.lastText = text; return; }
    const sel = this.state.selected_range();
    this.state.set_value(text);
    const at = Math.min(sel.start, text.length);
    this.state.set_selected_range({ start: at, end: at });
  }

  // reload takes the file from disk. A clean buffer follows the disk; a
  // dirty one keeps its text and reports the change as a conflict; discard
  // gives up the text the editor has now, not one typed while the file is read.
  // Returns true when the editor's text changed.
  async reload({ discard = false } = {}) {
    if (this.kind !== "text" || !this.state) return false;
    if (this.saving) { this.reloadAgain = true; return false; } // save looks again when it ends
    const gen = this.gen, before = this.state.value();
    // On another machine a stat first: an unchanged file is not read again.
    // A change already shown as a conflict is not read again either.
    if (this.machine && !discard && (this.diskStamp ?? this.conflict?.stamp) && this.conflict?.kind !== "deleted") {
      const stamp = await io.statStamp(this.path, this.machine);
      const known = (this.dirty || this.conflict?.kind === "replaced") && stamp === this.conflict?.stamp;
      if (stamp !== null && (stamp === this.diskStamp || known)) return false;
    }
    const file = await io.readFile(this.path, this.machine);
    // A save or another reload landed while this read: what it read may be older.
    // A change on disk while a save runs is looked at again when it ends (save).
    if (gen !== this.gen || this.saving) {
      if (this.saving) this.reloadAgain = true;
      return false;
    }
    if (!this.state) return false; // closed meanwhile
    const typed = this.state.value() !== before;
    if (typed) this.dirty = this.state.value() !== this.savedText;
    const giveUp = discard && !typed;
    // A file the editor already knows is gone (the deleted bar was answered) raises no bar again.
    if (file.kind === "missing") {
      if (this.diskRaw !== null) this.conflict = { kind: "deleted" };
      else if (this.onDisk()) this.conflict = null; // the file in conflict went: a save makes it
      return false;
    }
    const same = this.sameText(file);
    // A text that must not be edited is shown only where the editor is read-only
    // already, or wrote it itself (a text that grew over the limit here).
    if (!same && (file.kind !== "text" || (!this.readonly && editKind(file) !== "text"))) {
      this.conflict = conflictWith("disk", file);
      return false;
    }
    if (same && !giveUp) {
      // The text the editor started from is there (again): nothing is in conflict with it.
      if (this.onDisk() || this.conflict?.kind === "deleted") this.conflict = null;
      // Touched, not changed: the new stamp spares the next poll a read.
      this.diskStamp = file.stamp ?? null;
      return false;
    }
    if (this.dirty && !giveUp) {
      this.conflict = conflictWith("disk", file);
      return false;
    }
    const { text, format } = fromDisk(file.raw);
    this.gen++;
    this.format = format;
    this.diskRaw = file.raw;
    this.diskStamp = file.stamp ?? null;
    this.savedText = text;
    this.size = file.size;
    this.conflict = null;
    this.setText(text);
    this.dirty = false;
    await this.dropBackup();
    return true;
  }

  // onDisk says whether the conflict is with a file on disk (conflictWith).
  onDisk() {
    return ["save", "disk", "replaced"].includes(this.conflict?.kind);
  }

  // keepMine resolves a conflict with the disk's text for the editor: the
  // version shown becomes the base, so the next save overwrites that one, and
  // a later change is a new conflict. shown is the conflict the person decided
  // on: a poll may have put a newer one in place since.
  keepMine(shown = this.conflict) {
    if (shown?.raw === undefined) return;
    this.diskRaw = shown.raw;
    this.diskStamp = shown.stamp;
    this.savedText = fromDisk(this.diskRaw ?? "").text;
    this.conflict = null;
    this.updateDirty();
  }

  // restoreKept puts the newest kept text in the editor; unsaved text it replaces is kept in its place.
  async restoreKept() {
    const text = this.kept.shift();
    if (text === undefined) return;
    if (this.dirty) this.kept.push(this.state.value());
    this.setText(text);
    this.updateDirty();
    await this.backup();
  }

  async discardKept() {
    this.kept.shift();
    await this.backup();
  }

  backupFile() {
    return `${BACKUPS()}/${backupKey(this.machine, this.path)}.json`;
  }

  // readBackup gives what backup wrote, or null: {text (null: none unsaved), base, kept}.
  async readBackup() {
    try {
      const data = JSON.parse(await fs.readFile(this.backupFile(), "utf8"));
      if (data?.path !== this.path) return null;
      const text = typeof data.text === "string" ? data.text : null, kept = data.kept ?? [];
      return text === null && !kept.length ? null : { text, base: data.base, kept };
    } catch {
      return null;
    }
  }

  // backup keeps the unsaved text, and the kept texts not answered yet, for the next start.
  async backup() {
    if (!this.dirty) return this.dropBackup();
    await this.writeBackup({ base: hash(this.diskRaw ?? ""), text: this.text() });
  }

  // dropBackup forgets the editor's own text (saved, or given up); kept texts
  // stay. It does not fail what it follows, a save that worked: a backup left
  // behind offers a text again that was answered, at worst.
  async dropBackup() {
    await (this.kept.length ? this.writeBackup({}) : fs.unlink(this.backupFile())).catch(() => {});
  }

  async writeBackup(own) {
    await fs.mkdir(BACKUPS(), { recursive: true });
    await fs.writeFile(this.backupFile(), JSON.stringify({ path: this.path, machine: this.machine, ...own, kept: this.kept, at: Date.now() }));
  }

  release() {
    this.lastText = this.text();
    this.state?.release();
    this.state = null;
  }
}
