// Files on this computer (on: null) or on another machine (on: its name),
// through `exec`. Reading and listing work the same everywhere; writing uses
// writeTextFile here (atomic, refuses a stale snapshot) and `hc exec -i … herdr-tools fs write`
// for another machine, after checking the file did not change.
import { exec, writeTextFile, appHome, notify, window } from "herdr";
import * as fs from "fs/promises";
import { sortEntries, parseStatus } from "./lib/tree.js";
import { filesArgs, rgArgs, parseRg } from "./lib/search.js";
import { fromBase64 } from "./lib/bytes.js";
import { dirname, join } from "./lib/paths.js";
import { rg, tool, toolArgv } from "./env.js";
import { execOn, holdSlot, refusal, MachineAway, MachineBusy } from "./machines.js";

export { MachineAway, MachineBusy };
import { NOT_FOUND } from "./tools.js";
import { utf8Length } from "./lib/text.js";
import { openCommand } from "./lib/desktop.js";
import { NOT_INSTALLED } from "./tools.js";
import { pruneIndex, diagramArgs, diagramFiles, pngArgs, regionFile, cacheFile, staleRegions, BACKDROP_PX } from "./lib/diagrams.js";

// Limits: the editor edits up to EDIT_LIMIT and shows up to READ_LIMIT
// read-only, without highlighting; exec returns at most 8 MiB.
export const EDIT_LIMIT = 2 * 1024 * 1024;
export const READ_LIMIT = 7 * 1024 * 1024;
export const IMAGE_LIMIT = 5 * 1024 * 1024;
const PER_FOLDER = 3000;

// herdr-tools fs write's exit code for a file that changed since it was read.
const FS_CONFLICT = 4;

export class ConflictError extends Error {
  constructor(path) {
    super(`${path} changed on disk`);
    this.name = "ConflictError";
  }
}


// sh runs script on machine `on` (null: this computer).
/** @param {string} script @param {string[]} args @param {string | null} on @param {number} [timeout] */
async function sh(script, args, on, timeout = 30000) {
  return execOn("sh", ["-c", script, "herdr-code", ...args], { on, timeout });
}

// git runs with ~/.local/bin first in PATH, as the CLIs do (tools.js): a Mac
// without a git of its own has the release's git linked there.
/** @param {string[]} args @param {{ on: string | null, cwd?: string, timeout?: number }} options */
function git(args, options) {
  return execOn("sh", ["-c", 'PATH="$HOME/.local/bin:$PATH" exec git "$@"', "git", ...args], options);
}

function failed(r, what) {
  return new Error((r.stderr || r.stdout || `${what} failed`).trim());
}

// Pairs of NUL-ended fields: "D" path starts a folder ("X" path: not a
// folder), then "d" or "f" and a name per entry.
const LIST = 'max=$1; shift; for d in "$@"; do [ -d "$d" ] || { printf "X\\0%s\\0" "$d"; continue; }; printf "D\\0%s\\0" "$d"; n=0; '
  + 'for p in "$d"/* "$d"/.[!.]* "$d"/..?*; do [ -e "$p" ] || [ -L "$p" ] || continue; '
  + 'if [ -d "$p" ]; then k=d; else k=f; fi; printf "%s\\0%s\\0" "$k" "${p##*/}"; n=$((n+1)); [ "$n" -ge "$max" ] && break; done; done';

// listDirs lists folders in one exec: Map path → {entries (sorted:
// [{name, dir}]), limited (stopped at the per-folder limit)}, or null for a
// path that is not a folder.
export async function listDirs(paths, on) {
  const r = await sh(LIST, [String(PER_FOLDER), ...paths], on);
  if (r.code !== 0) throw failed(r, "Listing folders");
  const out = new Map(), fields = r.stdout.split("\0");
  let current = null;
  for (let i = 0; i + 1 < fields.length; i += 2) {
    const kind = fields[i], value = fields[i + 1];
    if (kind === "X") { out.set(value, null); current = null; }
    else if (kind === "D") { current = []; out.set(value, current); }
    else if (current) current.push({ name: value, dir: kind === "d" });
  }
  for (const [path, list] of out) if (list) out.set(path, { entries: sortEntries(list), limited: list.length >= PER_FOLDER });
  return out;
}

// The first line says what the file is; text follows it. No more bytes than the
// size counted are read: a file being appended to gives what it was then, and
// its text and size agree (head takes no count of 0 on a Mac).
const READ = 'f=$1; [ -e "$f" ] || { echo missing; exit 0; }; [ -d "$f" ] && { echo dir; exit 0; }; '
  + 's=$(wc -c < "$f" | tr -d " "); m=$s; [ "$m" = 0 ] && { echo "text 0"; exit 0; }; [ "$m" -gt 8000 ] && m=8000; '
  + 'n=$(head -c "$m" "$f" | LC_ALL=C tr -d "\\000" | wc -c | tr -d " "); '
  + '[ "$n" -ne "$m" ] && { echo "binary $s"; exit 0; }; [ "$s" -gt "$2" ] && { echo "large $s"; exit 0; }; '
  + 'echo "text $s"; head -c "$s" "$f"';

// readFile reads a file for the editor: {kind: "text", size, raw} or
// {kind: "binary" | "large" | "missing" | "dir", size}. On another machine
// it also gives the file's stamp (size and modification time), which
// statStamp compares and writeFile expects.
/** @param {string} path @param {string | null} on @returns {Promise<{ kind: string, size: number, raw?: string, stamp?: string }>} */
export async function readFile(path, on) {
  if (on) {
    const r = await tool("herdr-tools", ["fs", "read", "-limit", String(READ_LIMIT), "--", path], { on, timeout: 60000 });
    if (r.code !== 0) throw failed(r, "Reading the file");
    const nl = r.stdout.indexOf("\n");
    const [kind, size, mark] = r.stdout.slice(0, nl < 0 ? undefined : nl).split(" ");
    const stamp = kind === "missing" ? null : mark;
    if (kind !== "text") return { kind, size: Number(size) || 0, stamp };
    return { kind, size: Number(size), raw: r.stdout.slice(nl + 1), stamp };
  }
  const r = await sh(READ, [path, String(READ_LIMIT)], on, 60000);
  if (r.code !== 0) throw failed(r, "Reading the file");
  const nl = r.stdout.indexOf("\n");
  const [kind, size] = r.stdout.slice(0, nl < 0 ? undefined : nl).split(" ");
  if (kind !== "text") return { kind, size: Number(size) || 0 };
  return { kind, size: Number(size), raw: r.stdout.slice(nl + 1) };
}

// filePlace says where a file of this computer really is: {folder, file}, its
// folder without links, and the file a link names (the path itself for none).
// Changes on disk are told by these paths.
/** @param {string} path @returns {Promise<{ folder: string, file: string }>} */
export async function filePlace(path) {
  const r = await sh('cd "$1" 2>/dev/null && printf "%s\\0" "$(pwd -P)"; [ -L "$2" ] && readlink -f -- "$2"; exit 0', [dirname(path), path], null);
  const [folder, link] = r.stdout.includes("\0") ? r.stdout.split("\0") : [dirname(path), ""];
  return { folder, file: link.replace(/\n$/, "") || join(folder, path.slice(path.lastIndexOf("/") + 1)) };
}

// statStamp gives the stamp of a file on another machine, null when it is
// missing: one cheap exec that tells whether a file changed, before reading it.
/** @param {string} path @param {string} on @returns {Promise<string | null>} */
export async function statStamp(path, on) {
  const r = await tool("herdr-tools", ["fs", "stat", "--", path], { on, timeout: 30000 });
  if (r.code !== 0) throw failed(r, "Checking the file");
  const [s] = JSON.parse(r.stdout);
  return s.kind === "missing" ? null : s.stamp;
}

// writeFile writes raw over the file the editor read. expected is what it
// read: the text here (null: no file), the stamp on another machine (null: no
// file). A file that changed meanwhile is not written: ConflictError. On
// another machine herdr-tools fs write checks and writes in one step, there,
// and the new stamp comes back.
/** @param {string} path @param {string} raw @param {string | null} expected @param {string | null} on @returns {Promise<string | undefined>} */
export async function writeFile(path, raw, expected, on) {
  if (!on) {
    try {
      await writeTextFile(path, raw, expected);
    } catch (e) {
      // writeTextFile rejects a stale snapshot and any other failure alike: the
      // file tells them apart. One that is no text any more is not the one read.
      const now = await readFile(path, on).catch(() => null);
      const current = now?.kind === "missing" ? null : now?.raw;
      if (now && current !== expected) throw new ConflictError(path);
      throw e;
    }
    return;
  }
  const dir = `${appHome()}/data/code/tmp`;
  await fs.mkdir(dir, { recursive: true });
  const tmp = `${dir}/${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
  await fs.writeFile(tmp, raw);
  try {
    // -size: a stream cut short (hc or Herdr stopped mid-save) writes nothing there.
    const args = ["fs", "write", ...(expected === null ? ["-new"] : ["-expect", expected]), "-size", String(utf8Length(raw)), "--", path];
    // Herdr's exec takes no stdin: hc here sends the file there, in one of the machine's slots.
    const send = async (recheck) => {
      const [command, argv] = await toolArgv("herdr-tools", args, on, { recheck });
      return holdSlot(on, () => exec("sh", ["-c", 'f=$1 m=$2; shift 2; exec hc exec --on "$m" --timeout 60 -i -- "$@" < "$f"', "herdr-code", tmp, on, command, ...argv], { timeout: 70000 }));
    };
    let r = await send(false);
    // PINNED's own 127 (it prints nothing): the release went from the machine; check, install, once more.
    if (r.code === NOT_FOUND && !r.stdout && !r.stderr) r = await send(true);
    const refused = refusal(on, r);
    if (refused) throw refused;
    let out = null;
    try { out = JSON.parse(r.stdout); } catch { /* hc's own failure, or no output */ }
    // fs write's conflict prints the file's stat; hc's own failures (an unknown machine) exit 4 too.
    if (r.code === FS_CONFLICT && typeof out?.stamp === "string") throw new ConflictError(path);
    if (r.code !== 0 || typeof out?.stamp !== "string") throw failed(r, "Writing the file");
    return out.stamp;
  } finally {
    await fs.unlink(tmp).catch(() => {});
  }
}

export async function createFile(path, on) {
  const r = await sh('[ -e "$1" ] && { echo "$1 already exists" >&2; exit 1; }; mkdir -p "$(dirname "$1")" && : > "$1"', [path], on);
  if (r.code !== 0) throw failed(r, "Creating the file");
}

export async function createFolder(path, on) {
  const r = await sh('[ -e "$1" ] && { echo "$1 already exists" >&2; exit 1; }; mkdir -p "$1"', [path], on);
  if (r.code !== 0) throw failed(r, "Creating the folder");
}

export async function rename(from, to, on) {
  const r = await sh('[ -e "$2" ] && { echo "$2 already exists" >&2; exit 1; }; mkdir -p "$(dirname "$2")" && mv -- "$1" "$2"', [from, to], on);
  if (r.code !== 0) throw failed(r, "Renaming");
}

// trash moves a path to the system's Trash with ws trash, so it can be brought back.
export async function trash(path, on) {
  const r = await tool("ws", ["trash", path], { on, timeout: 60000 });
  if (r.code !== 0) throw failed(r, "Moving to the Trash");
}

// readImage returns an image's bytes, read as base64 (exec gives text).
export async function readImage(path, on) {
  const r = await sh('s=$(wc -c < "$1" | tr -d " "); [ "$s" -gt "$2" ] && { echo "large $s"; exit 0; }; echo ok; base64 < "$1"', [path, String(IMAGE_LIMIT)], on, 60000);
  if (r.code !== 0) throw failed(r, "Reading the image");
  const nl = r.stdout.indexOf("\n");
  const head = r.stdout.slice(0, nl);
  if (head !== "ok") return { large: Number(head.split(" ")[1]) };
  return { bytes: fromBase64(r.stdout.slice(nl + 1)) };
}

// cacheImage puts an image where `image()` can show it: images only load
// from the app's folder. Named by content, so a changed file shows anew.
export async function cacheImage(bytes, ext) {
  let h = 0x811c9dc5;
  for (let i = 0; i < bytes.length; i += Math.max(1, bytes.length >> 16)) h = Math.imul(h ^ bytes[i], 0x01000193);
  const name = `${(h >>> 0).toString(36)}-${bytes.length.toString(36)}.${ext}`;
  const dir = `${appHome()}/data/code/images`;
  await fs.mkdir(dir, { recursive: true });
  const full = `${dir}/${name}`;
  if (!(await fs.exists(full))) await fs.writeFile(full, bytes);
  return `data/code/images/${name}`;
}

// The diagram cache: SVGs named by diagramKey, and index.json with each one's last use.
const DIAGRAMS = "data/code/diagrams";

// MissingRenderer says the diagram renderer (herdr-tools' merman package) is not installed.
export class MissingRenderer extends Error {}

// cachedDiagram is the cached SVG of a diagram key (its path for image() and
// its text), or null. herdr-tools writes the files whole (rename), so a file
// there is complete.
export async function cachedDiagram(key) {
  const path = `${DIAGRAMS}/${diagramFiles(key).svg}`;
  const full = `${appHome()}/${path}`;
  if (!(await fs.exists(full))) return null;
  return { path, svg: await fs.readFile(full, "utf8") };
}

// drawDiagram runs herdr-tools diagram on this computer (files on other
// machines too: the preview has their text) into the cache file name.
// Rejects with MissingRenderer, or with the renderer's message.
async function drawDiagram(source, appearance, name, browser) {
  await fs.mkdir(`${appHome()}/${DIAGRAMS}`, { recursive: true });
  const path = `${DIAGRAMS}/${name}`;
  const r = await tool("herdr-tools", diagramArgs(appearance, source, { out: `${appHome()}/${path}`, browser }), { on: null, timeout: 30_000 });
  if (r.code === NOT_INSTALLED) throw new MissingRenderer("The diagram renderer is not installed.");
  if (r.code !== 0) throw new Error(r.stderr.trim().replace(/^herdr-tools: /, "") || `herdr-tools diagram exited with code ${r.code}`);
  return path;
}

// renderDiagram renders a Mermaid diagram for the preview and caches it under key.
export async function renderDiagram(source, appearance, key) {
  const path = await drawDiagram(source, appearance, diagramFiles(key).svg, false);
  return { path, svg: await fs.readFile(`${appHome()}/${path}`, "utf8") };
}

// drawPng runs herdr-tools diagram -png into the cache file name and returns
// its path for image() and the diagram's viewBox.
async function drawPng(source, appearance, name, options) {
  await fs.mkdir(`${appHome()}/${DIAGRAMS}`, { recursive: true });
  const path = `${DIAGRAMS}/${name}`;
  // herdr-tools gives both of its renderer runs 20 s in all.
  const r = await tool("herdr-tools", pngArgs(appearance, source, { ...options, out: `${appHome()}/${path}` }), { on: null, timeout: 30_000 });
  if (r.code === NOT_INSTALLED) throw new MissingRenderer("The diagram renderer is not installed.");
  if (r.code !== 0) throw new Error(r.stderr.trim().replace(/^herdr-tools: /, "") || `herdr-tools diagram exited with code ${r.code}`);
  const [x, y, width, height] = JSON.parse(r.stdout).viewBox;
  return { path, view: { x, y, width, height } };
}

// viewerBackdrop is the full-screen view's PNG of the whole diagram and its
// viewBox, from the cache when it is there.
export async function viewerBackdrop(source, appearance, key) {
  const files = diagramFiles(key);
  const png = `${appHome()}/${DIAGRAMS}/${files.backdrop}`, json = `${appHome()}/${DIAGRAMS}/${files.view}`;
  const old = (await fs.exists(json)) ? await fs.readFile(json, "utf8") : null;
  if (old !== null && (await fs.exists(png))) {
    try {
      return { path: `${DIAGRAMS}/${files.backdrop}`, view: JSON.parse(old) };
    } catch { /* cut short when Herdr stopped: drawn again below */ }
  }
  const drawn = await drawPng(source, appearance, files.backdrop, { max: BACKDROP_PX });
  // Written whole, and only over the file as read: another copy's equal one stands.
  await writeTextFile(json, JSON.stringify(drawn.view), old).catch(() => null);
  return drawn;
}

// viewerRegion draws the n-th sharp PNG of a part of a diagram for the
// full-screen view that started at view (ms).
export async function viewerRegion(source, appearance, key, view, n, region, px) {
  return (await drawPng(source, appearance, regionFile(key, view, n), { region, px })).path;
}

// dropRegion deletes one sharp PNG of a full-screen view.
export async function dropRegion(path) {
  await fs.unlink(`${appHome()}/${path}`).catch(() => null); // gone already
}

// dropStaleRegions deletes the sharp PNGs of key that views which ended (Herdr
// closed them) left behind; open views keep theirs (staleRegions).
export async function dropStaleRegions(key) {
  const dir = `${appHome()}/${DIAGRAMS}`;
  if (!(await fs.exists(dir))) return;
  for (const f of staleRegions(await fs.readdir(dir), key, Date.now(), 3_600_000)) await fs.unlink(`${dir}/${f}`).catch(() => null);
}

// dropDiagram deletes a cached SVG that cannot be shown (no size), so the next
// look renders it anew.
export async function dropDiagram(key) {
  await fs.unlink(`${appHome()}/${DIAGRAMS}/${diagramFiles(key).svg}`).catch(() => null); // gone already
}

// diagramGone says the cached SVG of a key is no longer there: another copy
// pruned it while this one showed it.
export async function diagramGone(key) {
  return !(await fs.exists(`${appHome()}/${DIAGRAMS}/${diagramFiles(key).svg}`));
}

// openDiagramInBrowser renders a diagram as an HTML page with its text as text
// (to select and find) and opens it in the system's browser, from the cache
// when it is there.
export async function openDiagramInBrowser(source, appearance, key) {
  const name = diagramFiles(key).page;
  const full = `${appHome()}/${DIAGRAMS}/${name}`;
  if (!(await fs.exists(full))) await drawDiagram(source, appearance, name, true);
  await openOnDesktop(full);
}

// touchDiagrams records the diagrams' use now and deletes those unused for
// CACHE_DAYS (lib/diagrams.js). Copies share the index: the last write wins,
// and a file another copy wrote counts as used now.
export async function touchDiagrams(keys, attempts = 3) {
  const dir = `${appHome()}/${DIAGRAMS}`;
  if (!(await fs.exists(dir))) return;
  const indexFile = `${dir}/index.json`;
  const before = (await fs.exists(indexFile)) ? await fs.readFile(indexFile, "utf8") : null;
  let index = {};
  // An index that does not parse (edited by hand) is rewritten: every file counts as used now.
  try { index = before ? JSON.parse(before) : {}; } catch { index = {}; }
  const now = Date.now();
  for (const key of keys) for (const file of Object.values(diagramFiles(key))) index[file] = now;
  const files = (await fs.readdir(dir)).filter(cacheFile);
  const { keep, remove } = pruneIndex(index, files, now);
  // The index first, replaced whole and only if no other copy wrote it since:
  // a copy that just used a file has it in its index, and then nothing goes.
  // A copy that wrote first wins; this one tries again on its index.
  try {
    await writeTextFile(indexFile, JSON.stringify(keep), before);
  } catch {
    if (attempts > 1) await touchDiagrams(keys, attempts - 1);
    return;
  }
  for (const file of remove) await fs.unlink(`${dir}/${file}`).catch(() => null); // another copy removed it first
}

// listFiles lists a workspace's files for Quick Open, relative to root.
export async function listFiles(root, on) {
  const r = await rg(filesArgs, { cwd: root, on, timeout: 60000 });
  if (r.code !== 0 && r.code !== 1) throw failed(r, "Listing files");
  return r.stdout.split("\n").filter(Boolean).map((p) => p.replace(/^\.\//, ""));
}

export async function searchText(root, options, on) {
  const r = await rg(rgArgs(options), { cwd: root, on, timeout: 120000 });
  if (r.code === 1) return { files: [], total: 0, truncated: false };
  if (r.code !== 0 && !r.stdout) throw failed(r, "Searching");
  return parseRg(r.stdout);
}

// repositories finds the Git repositories of a workspace: the root itself,
// else, in a ws project or task (.ws.json, .ws-task.json), its immediate
// subfolders that are repositories. Other folders (a home folder) have none:
// scanning every clone under them would keep Git busy.
export async function repositories(root, on) {
  const r = await sh('[ -e "$1/.git" ] && { echo; exit 0; }; [ -e "$1/.ws.json" ] || [ -e "$1/.ws-task.json" ] || exit 0; '
    + 'for d in "$1"/*/; do [ -e "$d.git" ] && { d=${d%/}; echo "${d##*/}"; }; done; exit 0', [root], on);
  if (r.code !== 0) return [];
  if (r.stdout === "\n") return [""];
  return r.stdout.split("\n").filter(Boolean);
}

// gitStatus reads the status of each repository: [{repo, status}].
export async function gitStatus(root, repos, on) {
  const out = [];
  for (const repo of repos) {
    const r = await git(["--no-optional-locks", "-c", "core.fsmonitor=false", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching"],
      { cwd: join(root, repo), on, timeout: 30000 }).catch((e) => {
      // A machine away or busy: no partial markers; the caller keeps the last ones.
      if (e instanceof MachineAway || e instanceof MachineBusy) throw e;
      return null;
    });
    if (r?.code === 0) out.push({ repo, status: parseStatus(r.stdout) });
  }
  return out;
}

// editorconfigs reads the .editorconfig files from path's folder up to "/":
// [{dir, text}], nearest first.
export async function editorconfigs(path, on) {
  const r = await sh('d=$(dirname "$1"); while :; do [ -f "$d/.editorconfig" ] && { printf "%s\\0" "$d"; cat "$d/.editorconfig"; printf "\\0"; }; [ "$d" = / ] && break; d=$(dirname "$d"); done; exit 0', [path], on);
  const fields = r.stdout.split("\0"), out = [];
  for (let i = 0; i + 1 < fields.length; i += 2) out.push({ dir: fields[i], text: fields[i + 1] });
  return out;
}

// workspaceRoot is the folder a workspace shows for dir: the ws project or
// task it is in, else its Git repository, else dir itself.
// A machine away or busy rejects: no root is worked out from a run that did not happen.
export async function workspaceRoot(dir, on) {
  const unless = (e) => { if (e instanceof MachineAway || e instanceof MachineBusy) throw e; return null; };
  const ws = await tool("ws", ["-C", dir, "where", "--json"], { on, timeout: 10000 }).catch(unless);
  if (ws?.code === 0) {
    const where = JSON.parse(ws.stdout || "null");
    if (where?.dir) return { root: where.dir, name: where.task || where.project };
  }
  const top = await git(["rev-parse", "--show-toplevel"], { cwd: dir, on, timeout: 10000 }).catch(unless);
  const root = top?.code === 0 ? top.stdout.trim() : dir;
  return { root, name: root.slice(root.lastIndexOf("/") + 1) || root };
}

// readLines reads some lines of many files in one exec: requests are
// [{path, lines: [0-based]}]; returns Map path → sparse array of lines.
export async function readLines(requests, on) {
  const out = new Map();
  if (!requests.length) return out;
  const args = requests.flatMap((r) => [r.path, ` ${r.lines.map((l) => l + 1).join(" ")} `]);
  const mark = "\u0001file ";
  const script = 'while [ $# -gt 1 ]; do printf "\\001file %s\\n" "$1"; '
    + 'awk -v want="$2" \'index(want, " " NR " ") { print NR "\\t" $0 }\' "$1" 2>/dev/null; shift 2; done; exit 0';
  const r = await sh(script, args, on, 60000);
  let current = null;
  for (const line of r.stdout.split("\n")) {
    if (line.startsWith(mark)) { current = []; out.set(line.slice(mark.length), current); continue; }
    const tab = line.indexOf("\t");
    if (current && tab > 0) current[Number(line.slice(0, tab)) - 1] = line.slice(tab + 1);
  }
  return out;
}

// probe says what a path is without reading it: "missing", "dir",
// "binary" or "text".
export async function probe(path, on) {
  const r = await sh('[ -e "$1" ] || { echo missing; exit 0; }; [ -d "$1" ] && { echo dir; exit 0; }; '
    + 'm=$(head -c 8000 "$1" | wc -c | tr -d " "); n=$(head -c 8000 "$1" | LC_ALL=C tr -d "\\000" | wc -c | tr -d " "); '
    + '[ "$n" -ne "$m" ] && echo binary || echo text', [path], on);
  return r.stdout.trim();
}

export async function exists(path, on) {
  const r = await sh('[ -e "$1" ]', [path], on);
  return r.code === 0;
}

// openOnDesktop opens a URL or path with this computer's desktop, or shows a
// file in its folder (reveal); a failure is shown, not swallowed.
export async function openOnDesktop(target, reveal = false) {
  const platform = window()?.platform;
  const cmd = platform ? openCommand(platform, target, reveal) : null;
  if (!cmd) {
    notify({ title: "Cannot open", body: `Opening ${target} is not supported here.`, level: "warning" });
    return;
  }
  try {
    const r = await exec(cmd[0], cmd[1], { timeout: 15000 });
    if (r.code !== 0) throw new Error(r.stderr.trim() || `${cmd[0]} exited with code ${r.code}`);
  } catch (e) {
    notify({ title: `Cannot open ${target}`, body: String(e?.message ?? e), level: "error" });
  }
}
