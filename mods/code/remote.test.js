// The editor in a space on another machine: a machine away or busy rejects
// instead of giving a root worked out from runs that did not happen.
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API } from "./tools.js";
import { chmod, mkdtemp, readdir, readFile, writeFile, mkdir } from "node:fs/promises";
import { execFile } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";

const io = await import("./io.js");
const { workspaceRoot } = io;
const { MachineAway, MachineBusy } = await import("./machines.js");
const { Doc } = await import("./document.js");
const { PINNED } = await import("./tools.js");

test("a workspace on a machine away is not its folder: the lookup rejects", async () => {
  herdr.machines = [{ name: "vps", layout: "unavailable" }];
  herdr.exec = async () => { throw new Error("exec must not run"); };
  await assert.rejects(workspaceRoot("/home/me/shop/api", "vps"), MachineAway);
});

test("a busy machine rejects too, and a machine that answers gives the ws project", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = async (_cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    throw new Error("16 execs are running already");
  };
  await assert.rejects(workspaceRoot("/home/me/shop/api", "vps"), MachineBusy);
  herdr.exec = async (_cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    return { code: 0, stdout: JSON.stringify({ dir: "/home/me/shop", project: "shop" }), stderr: "" };
  };
  assert.deepEqual(await workspaceRoot("/home/me/shop/api", "vps"), { root: "/home/me/shop", name: "shop" });
});

// A machine with files: path -> {raw, stamp}. Calls lists the herdr-tools fs runs there.
function fakeFiles(files) {
  const calls = [];
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = async (_cmd, argv) => {
    const [, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    const path = args.at(-1);
    calls.push(args.slice(0, 2).join(" "));
    const f = files[path];
    if (args[1] === "stat") {
      return { code: 0, stdout: JSON.stringify([{ path, kind: f ? "file" : "missing", size: f ? f.raw.length : 0, stamp: f ? f.stamp : "" }]), stderr: "" };
    }
    if (args[1] === "read") {
      if (!f) return { code: 0, stdout: "missing 0 -\n", stderr: "" };
      if (f.kind) return { code: 0, stdout: `${f.kind} ${f.raw.length} ${f.stamp}\n`, stderr: "" };
      return { code: 0, stdout: `text ${f.size ?? f.raw.length} ${f.stamp}\n${f.raw}`, stderr: "" };
    }
    throw new Error(`unexpected ${args.join(" ")}`);
  };
  return calls;
}

function remoteDoc(path, raw, stamp) {
  const doc = new Doc(path, "vps");
  doc.kind = "text";
  doc.state = EditorStateFake(raw);
  doc.diskRaw = raw;
  doc.savedText = raw;
  doc.diskStamp = stamp;
  doc.format = { eol: "\n", bom: false };
  return doc;
}
const EditorStateFake = (text) => ({ text, value() { return this.text; }, set_value(t) { this.text = t; }, selected_range: () => ({ start: 0, end: 0 }), set_selected_range() {} });

test("an unchanged file on another machine is checked with a stat, not read again", async () => {
  const files = { "/p/a.go": { raw: "package a\n", stamp: "10:111" } };
  const calls = fakeFiles(files);
  const doc = remoteDoc("/p/a.go", "package a\n", "10:111");
  assert.equal(await doc.reload(), false);
  assert.deepEqual(calls, ["fs stat"]);
  files["/p/a.go"] = { raw: "package b\n", stamp: "10:222" };
  assert.equal(await doc.reload(), true);
  assert.deepEqual(calls, ["fs stat", "fs stat", "fs read"]);
  assert.equal(doc.state.value(), "package b\n");
  assert.equal(doc.diskStamp, "10:222");
});

test("a touched file is read once, and its new stamp spares the next poll the read", async () => {
  const files = { "/p/a.go": { raw: "x\n", stamp: "2:1" } };
  const calls = fakeFiles(files);
  const doc = remoteDoc("/p/a.go", "x\n", "2:1");
  files["/p/a.go"].stamp = "2:5";
  assert.equal(await doc.reload(), false);
  assert.equal(await doc.reload(), false);
  assert.deepEqual(calls, ["fs stat", "fs read", "fs stat"]);
});

test("a change shown as a conflict is not read again at every poll", async () => {
  const files = { "/p/a.go": { raw: "x\n", stamp: "2:1" } };
  const calls = fakeFiles(files);
  const doc = remoteDoc("/p/a.go", "x\n", "2:1");
  doc.state.set_value("mine\n");
  doc.dirty = true;
  files["/p/a.go"] = { raw: "agent\n", stamp: "6:9" };
  await doc.reload();
  assert.equal(doc.conflict.kind, "disk");
  await doc.reload();
  assert.deepEqual(calls, ["fs stat", "fs read", "fs stat"]);
  assert.equal(doc.state.value(), "mine\n", "the editor keeps its text");
});

test("a read that a save overtook does not put the old text back", async () => {
  const files = { "/p/a.go": { raw: "old\n", stamp: "4:1" } };
  fakeFiles(files);
  const doc = remoteDoc("/p/a.go", "old\n", "4:1");
  files["/p/a.go"] = { raw: "agent\n", stamp: "6:2" };
  const exec = herdr.exec;
  herdr.exec = async (cmd, argv, options) => {
    const r = await exec(cmd, argv, options);
    // The save lands while the read is under way.
    if (argv.includes("read")) { doc.gen++; doc.diskRaw = "saved\n"; doc.state.set_value("saved\n"); }
    return r;
  };
  assert.equal(await doc.reload(), false);
  assert.equal(doc.state.value(), "saved\n");
});

test("a write over a file that changed on the machine is a conflict", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  const sent = [];
  herdr.exec = async (cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    sent.push(argv);
    return { code: 4, stdout: JSON.stringify({ size: 6, stamp: "6:9:1:9" }), stderr: "" };
  };
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  await assert.rejects(io.writeFile("/p/a.go", "mine\n", "4:1", "vps"), io.ConflictError);
  // hc here sends the file to herdr-tools fs write there, which checks the stamp the editor read.
  // sh -c SCRIPT herdr-code TMP MACHINE sh -c PINNED herdr-tools VERSION MARK fs write …
  const [, script, , , machine, , , pinned, , , , ...args] = sent[0];
  assert.match(script, /hc exec --on "\$m" --timeout 60 -i/);
  assert.equal(machine, "vps");
  assert.equal(pinned, PINNED);
  assert.deepEqual(args.slice(-7), ["write", "-expect", "4:1", "-size", "5", "--", "/p/a.go"], "the size lets a cut stream write nothing");
  assert.deepEqual(await readdir(join(herdr.appHome, "data/code/tmp")), [], "the temporary file goes");
});

test("hc's own exit code 4 (an unknown machine) is an error, not a conflict", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = async (cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    return { code: 4, stdout: "", stderr: '{"error":{"kind":"machine_unknown","message":"no machine vps"}}' };
  };
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  await assert.rejects(io.writeFile("/p/a.go", "mine\n", "4:1", "vps"), (e) => !(e instanceof io.ConflictError) && /no machine vps/.test(e.message));
});

test("a release gone from the machine is checked again and the write sent once more", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  let writes = 0;
  herdr.exec = async (cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    writes++;
    return writes === 1 ? { code: 127, stdout: "", stderr: "" } : { code: 0, stdout: JSON.stringify({ size: 5, stamp: "5:2:3:4" }), stderr: "" };
  };
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  assert.equal(await io.writeFile("/p/a.go", "mine\n", "4:1", "vps"), "5:2:3:4");
  assert.equal(writes, 2);
});

test("the deleted bar, once answered, does not come back at the next poll", async () => {
  const calls = fakeFiles({});
  const doc = remoteDoc("/p/gone.go", "x\n", "2:1");
  await doc.reload();
  assert.equal(doc.conflict?.kind, "deleted");
  doc.conflict = null; doc.diskRaw = null; doc.diskStamp = null; // the bar's OK
  await doc.reload();
  assert.equal(doc.conflict, null);
  assert.ok(calls.length >= 2);
});

test("a buffer undone back to clean follows the disk again", async () => {
  const files = { "/p/a.go": { raw: "x\n", stamp: "s1" } };
  fakeFiles(files);
  const doc = remoteDoc("/p/a.go", "x\n", "s1");
  doc.dirty = true;
  files["/p/a.go"] = { raw: "agent\n", stamp: "s2" };
  await doc.reload();
  assert.equal(doc.conflict?.kind, "disk");
  doc.dirty = false; // undone
  assert.equal(await doc.reload(), true);
  assert.equal(doc.state.value(), "agent\n");
});

test("text typed while a save runs on the machine stays, and stays unsaved", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  const doc = remoteDoc("/p/a.go", "a\n", "s1");
  doc.state.set_value("a b\n");
  doc.dirty = true;
  doc.settings = { tabs: false, size: 2, trimTrailingWhitespace: false, insertFinalNewline: null };
  herdr.exec = async (cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    doc.state.set_value("a b c\n"); // a key pressed during the round trip
    return { code: 0, stdout: JSON.stringify({ size: 4, stamp: "s2" }), stderr: "" };
  };
  assert.equal(await doc.save(), true);
  assert.equal(doc.state.value(), "a b c\n");
  assert.equal(doc.diskRaw, "a b\n");
  assert.equal(doc.diskStamp, "s2");
  assert.equal(doc.dirty, true);
});

test("save rules apply to a save nobody typed through, and typed text stays when someone did", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  const trim = { tabs: false, size: 2, trimTrailingWhitespace: true, insertFinalNewline: null };
  let typing = null;
  herdr.exec = async (cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    if (typing) typing();
    return { code: 0, stdout: JSON.stringify({ size: 2, stamp: "s2" }), stderr: "" };
  };
  const quiet = remoteDoc("/p/a.go", "a\n", "s1");
  quiet.settings = trim;
  quiet.state.set_value("a   \n");
  quiet.dirty = true;
  await quiet.save();
  assert.equal(quiet.state.value(), "a\n", "the trimmed text shows");
  assert.equal(quiet.dirty, false);
  const busy = remoteDoc("/p/b.go", "b\n", "s1");
  busy.settings = trim;
  busy.state.set_value("b   \n");
  busy.dirty = true;
  typing = () => busy.state.set_value("b   c\n");
  await busy.save();
  assert.equal(busy.state.value(), "b   c\n", "the typed text is not replaced by the trimmed one");
  assert.equal(busy.diskRaw, "b\n");
  assert.equal(busy.dirty, true);
  const backups = await readdir(join(herdr.appHome, "data/code/backups"));
  assert.equal(backups.length, 1, "the typed text has a backup against the saved file");
});

test("the Files panel shows why a space on a machine away has no tree, drops the last tree, and asks again", async () => {
  const { Panel } = await import("./panel.js");
  const { Explorer } = await import("./explorer.js");
  herdr.focused = { space: "s1" };
  herdr.spaces = [{ id: "s1", machine: "vps", folder: "/home/me/shop", tabs: [], active: true }];
  herdr.machines = [{ name: "vps", layout: "unavailable" }];
  const panel = Object.create(Panel.prototype);
  panel.explorer = new Explorer(panel);
  panel.explorer.ws = { root: "/Users/me/other", machine: null }; // the space shown before
  const shown = [];
  panel.explorer.show = (ws) => shown.push(ws);
  const tasks = [];
  const cx = { spawn: (fn) => { const p = fn(cx); tasks.push(p); return p; }, notify() {}, sleep: async () => {} };
  panel.follow(cx);
  await Promise.all(tasks);
  assert.equal(panel.explorer.ws, null, "the other space's tree does not stay under this one");
  assert.match(panel.explorer.error, /vps is out of reach/);
  assert.equal(panel.followAgain, true, "it asks again");
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = async (_cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    return { code: 0, stdout: JSON.stringify({ dir: "/home/me/shop", project: "shop" }), stderr: "" };
  };
  panel.follow(cx);
  await Promise.all(tasks);
  assert.deepEqual(shown.map((w) => [w.root, w.machine]), [["/home/me/shop", "vps"]]);
  herdr.focused = null;
});

test("a file whose machine is away gets its workspace once the machine is back, not its own folder", async () => {
  const { FileView } = await import("./editor.js");
  const view = Object.create(FileView.prototype);
  view.path = "/home/me/shop/api/main.go";
  view.closed = false;
  view.root = null;
  herdr.machines = [{ name: "vps", layout: "unavailable" }];
  herdr.spaces = [{ id: "s2", machine: "vps", folder: "/home/me/shop/api", tabs: [] }];
  herdr.exec = async (_cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    return { code: 0, stdout: JSON.stringify({ dir: "/home/me/shop", project: "shop" }), stderr: "" };
  };
  let sleeps = 0;
  const tasks = [];
  const cx = {
    spawn: (fn) => { const p = fn(cx); tasks.push(p); return p; },
    notify() {},
    sleep: async () => { sleeps++; herdr.machines = [{ name: "vps", layout: "ready" }]; },
  };
  view.findRoot(herdr.spaces[0], cx);
  await Promise.all(tasks);
  assert.equal(sleeps, 1);
  assert.equal(view.root, "/home/me/shop");
});

test("language servers of another machine are reached through the port herdr-tools forwards here", async () => {
  const { fake: websocket } = await import("../../tools/fakes/websocket.mjs");
  const { LspClient, installPackage } = await import("./lsp.js");
  herdr.machines = [{ name: "vps", layout: "ready" }];
  const ran = [];
  let answer = { code: 0, stdout: JSON.stringify({ port: 51234, token: "t/k" }), stderr: "" };
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [name, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    ran.push({ on: options.on ?? null, name, args });
    return answer;
  };
  let url = null;
  websocket.connect = async (u) => { url = u; return { read: () => new Promise(() => {}), write: async () => {}, close: async () => {} }; };
  const client = new LspClient(() => {}, "vps");
  await client.connect();
  assert.deepEqual(ran.at(-1), { on: null, name: "herdr-tools", args: ["lsp", "remote", "-on", "vps"] }, "herdr-tools here starts the daemon there and the forward");
  assert.equal(url, "ws://127.0.0.1:51234/?token=t%2Fk");
  answer = { code: 3, stdout: "", stderr: "herdr-tools: not installed\n" };
  await assert.rejects(client.connect(), (e) => e.missing === "node" && /not installed on vps/.test(e.message));
  answer = { code: 0, stdout: "", stderr: "" };
  await installPackage("gopls", "vps");
  assert.deepEqual(ran.at(-1), { on: null, name: "herdr-tools", args: ["lsp", "install", "-on", "vps", "gopls"] }, "herdr-tools here installs them on the machine whose servers need them: it sends them from a folder release");
  await installPackage("gopls");
  assert.deepEqual(ran.at(-1), { on: null, name: "herdr-tools", args: ["lsp", "install", "gopls"] }, "here: here");
});

test("a package for a machine whose release is gone installs that release there again, then the package", async () => {
  const { installPackage } = await import("./lsp.js");
  herdr.machines = [{ name: "vps", layout: "ready" }];
  const ran = [];
  let versionsThere = 0;
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") { if (options.on) versionsThere++; return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" }; }
    ran.push(args.join(" "));
    return ran.length === 1
      ? { code: 6, stdout: "", stderr: "herdr-tools: the release in use here is not on the machine\n" }
      : { code: 0, stdout: "", stderr: "" };
  };
  await installPackage("gopls", "vps");
  assert.deepEqual(ran, ["lsp install -on vps gopls", "lsp install -on vps gopls"]);
  assert.ok(versionsThere >= 1, "the release there is checked again, which installs it when missing");
});

test("Problems of a workspace come from its machine's language servers, not from a folder here with the same path", async () => {
  const { Panel } = await import("./panel.js");
  const panel = Object.create(Panel.prototype);
  panel.diagnostics = new Map([["", new Map([["/srv/app/a.go", [{ severity: 1 }]]])], ["vps", new Map([["/srv/app/b.go", [{ severity: 2 }]]])]]);
  assert.deepEqual([...panel.diagnosticsOf({ root: "/srv/app", machine: null }).keys()], ["/srv/app/a.go"]);
  assert.deepEqual([...panel.diagnosticsOf({ root: "/srv/app", machine: "vps" }).keys()], ["/srv/app/b.go"]);
  assert.deepEqual([...panel.diagnosticsOf({ root: "/srv/app", machine: "box" }).keys()], [], "a machine not connected yet has none");
});

test("the panel connects to a machine's language servers only while a file of it is open", async () => {
  const { Panel } = await import("./panel.js");
  const panel = Object.create(Panel.prototype);
  panel.clients = new Map();
  panel.diagnostics = new Map();
  const made = [];
  panel.clientFor = function (machine) {
    if (this.clients.has(machine ?? "")) return;
    const client = { wanted: false, disposed: false, ready() { this.wanted = true; return Promise.resolve(); }, dispose() { this.disposed = true; } };
    made.push(client);
    this.clients.set(machine ?? "", client);
    this.diagnostics.set(machine ?? "", new Map());
  };
  herdr.shared["code.files"] = { p1: { path: "/home/me/a.go", machine: "vps" } };
  panel.inUse({});
  assert.equal(made.length, 1);
  assert.equal(made[0].wanted, true, "a file of vps is open: its servers are asked");
  herdr.shared["code.files"] = {};
  panel.inUse({});
  assert.equal(made[0].disposed, true, "no file of vps: its client goes, and the daemon there may exit when idle");
  assert.equal(panel.clients.size, 0);
});

test("a machine without an ssh connection of hc is not asked again for its language servers until a file asks", async () => {
  const { LspClient } = await import("./lsp.js");
  herdr.machines = [{ name: "fly", layout: "ready" }];
  let asked = 0;
  herdr.exec = async (_cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    asked++;
    return { code: 5, stdout: "", stderr: "herdr-tools: no ssh connection of hc to forward a port on: fly is reached with a command (--via)\n" };
  };
  const events = [];
  const client = new LspClient((method) => events.push(method), "fly");
  const tasks = [];
  const cx = { spawn: (fn) => { const p = fn(cx); tasks.push(p); return p; }, sleep: async () => {}, notify() {} };
  client.start(cx);
  await assert.rejects(client.ready(), /--via/);
  await new Promise((r) => setImmediate(r));
  assert.equal(asked, 1, "no retry on its own");
  assert.match(client.refused, /--via/, "the refusal is remembered");
  // The panel's render skips a refused client.
  const { Panel } = await import("./panel.js");
  const panel = Object.create(Panel.prototype);
  panel.clients = new Map([["fly", client]]);
  panel.diagnostics = new Map([["fly", new Map()]]);
  panel.clientFor = () => {};
  herdr.shared["code.files"] = { p1: { path: "/srv/a.go", machine: "fly" } };
  for (let i = 0; i < 3; i++) panel.inUse(cx);
  await new Promise((r) => setImmediate(r));
  assert.equal(asked, 1, "renders do not ask again");
  client.refusedAt -= 5 * 60_000 + 1; // later, the machine may have been re-added over ssh
  panel.inUse(cx);
  await new Promise((r) => setImmediate(r));
  assert.equal(asked, 2, "after a rest the panel asks once more");
  await assert.rejects(client.ready(), /--via/);
  await new Promise((r) => setImmediate(r));
  assert.equal(asked, 3, "a file that asks again asks once");
  client.closed = true;
  client.wake?.();
});

test("git markers of a machine that went away are kept, not cut to the repositories that answered", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  let n = 0;
  herdr.exec = async () => {
    if (++n === 2) herdr.machines = [{ name: "vps", layout: "unavailable" }];
    return n === 1 ? { code: 0, stdout: "", stderr: "" } : { code: 128, stdout: "", stderr: "connection closed" };
  };
  await assert.rejects(io.gitStatus("/srv/p", ["api", "web"], "vps"), MachineAway);
});

test("the tree keeps its git markers when the machine goes away, and a look asked meanwhile still runs", async () => {
  const { Explorer } = await import("./explorer.js");
  const ex = Object.create(Explorer.prototype);
  const old = { marker: "old" };
  ex.decor = old;
  ex.ws = { root: "/srv/p", machine: "vps" };
  ex.gitBusy = false;
  ex.gitAgain = false;
  herdr.machines = [{ name: "vps", layout: "unavailable" }];
  herdr.exec = async () => { throw new Error("exec must not run"); };
  const cx = { notify() {} };
  await ex.refreshGit(cx);
  assert.equal(ex.decor, old, "the markers stay");
  assert.equal(ex.gitBusy, false);
  // A look asked while one runs is not lost when that one fails.
  let looks = 0;
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = async () => {
    looks++;
    if (looks === 1) { ex.gitAgain = true; throw new Error("connection reset"); }
    return { code: 0, stdout: "\n", stderr: "" };
  };
  await ex.refreshGit(cx);
  assert.ok(looks >= 2, "the look asked meanwhile ran");
});

test("a release gone from the machine is installed there again before its language servers are asked again", async () => {
  const { LspClient } = await import("./lsp.js");
  herdr.machines = [{ name: "vps", layout: "ready" }];
  const ran = [];
  let versionsThere = 0;
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [name, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") { if (options.on) versionsThere++; return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" }; }
    ran.push(args.join(" "));
    return { code: 6, stdout: "", stderr: "herdr-tools: the release in use here is not on the machine\n" };
  };
  await assert.rejects(new LspClient(() => {}, "vps").connect(), /installed on vps again/);
  assert.ok(versionsThere >= 1, "the release there is checked again, which installs it when missing");
});

test("a terminal link to a file on a machine away opens it without taking its folder for the workspace", async () => {
  const { handleLink } = await import("./link.js");
  // A folder no other test looked at: workspaceOf caches roots per machine and folder.
  herdr.spaces = [{ id: "s9", machine: "vps", folder: "/home/me/linked", tabs: [] }];
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.ran = [];
  let probes = 0;
  herdr.exec = async (_cmd, argv) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    if (++probes === 1) { herdr.machines = [{ name: "vps", layout: "unavailable" }]; return { code: 0, stdout: "file\n", stderr: "" }; }
    throw new Error("exec must not run");
  };
  const res = await handleLink({ link: { kind: "file", path: "/home/me/linked/api/main.go", line: 3 }, source: { space: "s9", cwd: "/home/me/linked" } });
  assert.equal(res, "handled");
  const open = herdr.ran.find((r) => r.name === "tab.new" || r.name === "space.new" || r.args?.props?.view === "editor");
  assert.equal(open?.args?.props?.root, null, "no root yet: the editor finds it when the machine answers");
});

test("a change on disk read while a save runs is looked at again when the save ends", async () => {
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  const files = { "/p/r.go": { raw: "a\n", stamp: "s1" } };
  const calls = fakeFiles(files);
  const doc = remoteDoc("/p/r.go", "a\n", "s1");
  doc.settings = { tabs: false, size: 2, trimTrailingWhitespace: false, insertFinalNewline: null };
  doc.saving = true;
  files["/p/r.go"] = { raw: "agent\n", stamp: "s9" };
  assert.equal(await doc.reload(), false, "skipped while a save runs");
  assert.equal(doc.reloadAgain, true);
  doc.saving = false;
  doc.state.set_value("mine\n");
  doc.dirty = true;
  // The write lands (fakeFiles answers the read side; the write itself is faked here).
  const exec = herdr.exec;
  herdr.exec = async (cmd, argv, options) => argv.some((a) => a === "write")
    ? { code: 0, stdout: JSON.stringify({ size: 5, stamp: "s2" }), stderr: "" }
    : exec(cmd, argv, options);
  calls.length = 0;
  assert.equal(await doc.save(), true);
  await new Promise((r) => setImmediate(r));
  assert.equal(doc.reloadAgain, false);
  assert.ok(calls.includes("fs stat"), "the skipped look ran after the save");
});

// savingDoc is a document with unsaved text whose writes go to files, as fs write does them.
async function savingDoc(files, path, raw, stamp, text) {
  const calls = fakeFiles(files);
  const fsRuns = herdr.exec;
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  herdr.exec = async (cmd, argv, options) => {
    const at = argv.indexOf("write");
    if (at < 0) return fsRuns(cmd, argv, options);
    const args = argv.slice(at + 1), to = argv.at(-1), f = files[to];
    const expect = args[0] === "-new" ? undefined : args[1];
    calls.push(`fs write ${args[0] === "-new" ? "new" : expect}`);
    if (f?.stamp !== expect) return { code: 4, stdout: JSON.stringify({ stamp: f?.stamp ?? "" }), stderr: "" };
    if (herdr.failWrite) return { code: 1, stdout: "", stderr: herdr.failWrite };
    files[to] = { raw: "written", stamp: "w" };
    return { code: 0, stdout: JSON.stringify({ stamp: "w" }), stderr: "" };
  };
  const doc = remoteDoc(path, raw, stamp);
  doc.settings = { tabs: false, size: 2, trimTrailingWhitespace: false, insertFinalNewline: null };
  doc.state.set_value(text);
  doc.dirty = true;
  return { doc, calls };
}

test("a file that became binary, too large or a folder is neither shown as empty nor overwritten", async () => {
  for (const kind of ["binary", "large", "dir"]) {
    const files = { "/p/a.txt": { raw: "\0\0\0", stamp: "s2", kind } };
    const { doc, calls } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
    assert.equal(await doc.save(), false);
    assert.deepEqual(doc.conflict, { kind: "replaced", now: kind, stamp: "s2" });
    doc.keepMine(); // nothing to keep over: the base stays the text read
    assert.equal(doc.diskStamp, "s1");
    assert.equal(await doc.save(), false, "nor by a second save");
    assert.equal(files["/p/a.txt"].stamp, "s2");
    assert.equal(doc.state.value(), "mine\n", "the editor keeps its text");
    assert.equal(doc.dirty, true);
    // A poll finds it unchanged with a stat, and the bar goes once the text is back.
    calls.length = 0;
    await doc.reload();
    assert.deepEqual(calls, ["fs stat"]);
    files["/p/a.txt"] = { raw: "old\n", stamp: "s3" };
    await doc.reload();
    assert.equal(doc.conflict, null);
    assert.equal(await doc.save(), true);
  }
});

test("a clean editor says so too when its file became binary", async () => {
  const files = { "/p/a.txt": { raw: "\0", stamp: "s2", kind: "binary" } };
  fakeFiles(files);
  const doc = remoteDoc("/p/a.txt", "old\n", "s1");
  assert.equal(await doc.reload(), false);
  assert.equal(doc.conflict?.kind, "replaced");
  assert.equal(await doc.reload({ discard: true }), false, "there is no text to take from disk");
  assert.equal(doc.state.value(), "old\n");
});

test("here too a file that became binary is a conflict, not a failed write", async () => {
  herdr.exec = async () => ({ code: 0, stdout: "binary 3\n", stderr: "" });
  herdr.writeTextFile = async () => { throw new Error("stale snapshot"); };
  await assert.rejects(io.writeFile("/p/a.txt", "mine\n", "old\n", null), io.ConflictError);
  // A write that failed over the text read is that failure.
  herdr.exec = async () => ({ code: 0, stdout: "text 4\nold\n", stderr: "" });
  await assert.rejects(io.writeFile("/p/a.txt", "mine\n", "old\n", null), /stale snapshot/);
  herdr.writeTextFile = null;
});

test("a disk version that cannot be read is an error, not a conflict with an empty file", async () => {
  const files = { "/p/a.txt": { raw: "agent\n", stamp: "s2" } };
  const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  const runs = herdr.exec;
  herdr.exec = async (cmd, argv, options) => argv.includes("read") ? { code: 1, stdout: "", stderr: "permission denied" } : runs(cmd, argv, options);
  await assert.rejects(doc.save(), /permission denied/);
  assert.equal(doc.conflict ?? null, null);
  assert.equal(doc.dirty, true);
});

test("a touched file or a new mode is no conflict: the text read is still there", async () => {
  const files = { "/p/a.txt": { raw: "old\n", stamp: "s2" } };
  const { doc, calls } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  assert.equal(await doc.save(), true);
  assert.deepEqual(calls, ["fs write s1", "fs read", "fs write s2"]);
});

test("Reload from Disk takes the disk's text also when it is the text the editor started from", async () => {
  const files = { "/p/a.txt": { raw: "agent\n", stamp: "s2" } };
  const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  assert.equal(await doc.save(), false);
  assert.equal(doc.conflict.kind, "save");
  files["/p/a.txt"] = { raw: "old\n", stamp: "s3" }; // the agent took its change back
  assert.equal(await doc.reload({ discard: true }), true);
  assert.equal(doc.state.value(), "old\n");
  assert.equal(doc.dirty, false);
  assert.equal(doc.conflict, null);
  assert.equal(doc.diskStamp, "s3");
});

test("Overwrite with Mine writes over the version the dialog showed, and not over a later one", async () => {
  const { FileView } = await import("./editor.js");
  const files = { "/p/a.txt": { raw: "agent\n", stamp: "s2" } };
  const { doc, calls } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  const view = Object.create(FileView.prototype);
  view.doc = doc;
  let meanwhile = async () => { files["/p/a.txt"] = { raw: "agent again\n", stamp: "s3" }; await doc.reload(); };
  view.replies = { ask: async () => { await meanwhile(); return "mine"; } };
  doc.lsp = {};
  const told = [];
  view.lsp = { save: (_path, text) => told.push(text) };
  const cx = { notify() {} };
  await doc.save();
  await view.resolveConflict(cx);
  assert.deepEqual(told, [], "nothing was saved");
  assert.equal(files["/p/a.txt"].raw, "agent again\n", "the change nobody saw stays");
  assert.equal(doc.conflict.raw, "agent again\n", "and is the conflict now");
  meanwhile = async () => {};
  // A write that fails says so, and the choice stays open.
  herdr.notes = [];
  herdr.failWrite = "no space left on device";
  await view.resolveConflict(cx);
  assert.match(herdr.notes[0].body, /no space left/);
  assert.equal(doc.conflict.raw, "agent again\n");
  assert.equal(doc.dirty, true);
  herdr.failWrite = null;
  await view.resolveConflict(cx);
  assert.equal(calls.at(-1), "fs write s3");
  assert.equal(told.length, 1);
  assert.equal(doc.conflict, null);
  assert.equal(doc.dirty, false);
  // A file deleted there is made again.
  delete files["/p/a.txt"];
  doc.state.set_value("more\n");
  doc.dirty = true;
  assert.equal(await doc.save(), false);
  await view.resolveConflict(cx);
  assert.equal(calls.at(-1), "fs write new");
  assert.equal(doc.dirty, false);
});

test("a save over a file that became binary says so and offers no overwrite", async () => {
  const { FileView } = await import("./editor.js");
  const files = { "/p/a.txt": { raw: "\0", stamp: "s2", kind: "binary" } };
  const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  const view = Object.create(FileView.prototype);
  view.doc = doc;
  view.replies = { ask: async () => { throw new Error("no dialog"); } };
  herdr.notes = [];
  assert.equal(await view.save({ notify() {} }), false);
  assert.match(herdr.notes[0].body, /now a binary file/);
  assert.equal(files["/p/a.txt"].stamp, "s2");
});

test("a reference opens on the machine it was found on, never as the same path elsewhere", async () => {
  const { FileView } = await import("./editor.js");
  const { Panel } = await import("./panel.js");
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = async () => ({ code: 0, stdout: "", stderr: "" });
  herdr.shared = {};
  const view = Object.create(FileView.prototype);
  Object.assign(view, { path: "/shop/main.go", space: "s2", machine: "vps", root: "/shop" });
  view.doc = { state: EditorStateFake("x\n"), lsp: {}, text: () => "x\n", lang: {} };
  const start = { line: 0, character: 0 };
  view.lsp = { request: async () => [{ path: "/shop/main.go", range: { start, end: start } }] };
  await view.locate("references", { notify() {} });
  const panel = Object.create(Panel.prototype);
  panel.applyRequest({});
  assert.equal(panel.references.machine, "vps");

  const local = { id: "s1", folder: "/shop", tabs: [], active: true }, remote = { id: "s2", machine: "vps", folder: "/shop", tabs: [] };
  herdr.ran = [];
  herdr.notes = [];
  herdr.spaces = [local, remote];
  panel.openReference("/shop/main.go", start);
  const made = herdr.ran.find((r) => r.name === "tab.new");
  assert.deepEqual([made.args.space, made.args.props.machine], ["s2", "vps"]);
  // Its space closed: the shown one is of this computer, where /shop/main.go is another file.
  herdr.ran = [];
  herdr.spaces = [local];
  panel.openReference("/shop/main.go", start);
  assert.deepEqual(herdr.ran, []);
  assert.match(herdr.notes[0].body, /on vps/);
  // Another space on that machine shows: it opens there.
  herdr.spaces = [{ ...local, active: false }, { ...remote, id: "s3", active: true }];
  panel.openReference("/shop/main.go", start);
  assert.equal(herdr.ran.find((r) => r.name === "tab.new").args.space, "s3");
  herdr.spaces = [];
});

test("the Git look of a space left while it ran is followed by the new space's own", async () => {
  const { Explorer } = await import("./explorer.js");
  const explorer = new Explorer({});
  const cx = { notify() {} };
  const asked = [];
  let moveOn = null;
  herdr.exec = async (_cmd, argv) => {
    const root = argv.find((a) => a === "/old" || a === "/new");
    if (root) asked.push(root);
    moveOn?.();
    return { code: 0, stdout: "", stderr: "" };
  };
  explorer.ws = { root: "/old", machine: null };
  moveOn = () => {
    moveOn = null;
    explorer.ws = { root: "/new", machine: null };
    explorer.refreshGit(cx); // what showing the new space asks for
  };
  await explorer.refreshGit(cx);
  assert.equal(asked[0], "/old");
  assert.ok(asked.includes("/new"), "the new space's status is read");
  assert.equal(explorer.gitAgain, false);
  assert.equal(explorer.gitBusy, false);
});

test("a file that became non-UTF-8 or too large to edit is not taken into the editor", async () => {
  for (const [raw, now] of [["caf\ufffd\n", "encoded"], ["x".repeat(io.EDIT_LIMIT + 1), "large"]]) {
    const files = { "/p/a.txt": { raw, stamp: "s2" } }; // the fake's size counts \ufffd as one byte, as the file has it
    fakeFiles(files);
    const doc = remoteDoc("/p/a.txt", "old\n", "s1");
    assert.equal(await doc.reload(), false);
    assert.deepEqual(doc.conflict, { kind: "replaced", now, stamp: "s2" });
    assert.equal(doc.state.value(), "old\n");
  }
});

// openDoc opens path on vps as the editor does, with the backups of herdr.appHome.
async function openDoc(path) {
  const doc = new Doc(path, "vps");
  await doc.load(() => {});
  return doc;
}

// leaveUnsaved edits path and leaves: its text is in the backups.
async function leaveUnsaved(path, text) {
  const doc = await openDoc(path);
  doc.state.set_value(text);
  doc.updateDirty();
  await doc.backup();
}

test("kept text of an earlier session stays on offer whatever happens to the file", async () => {
  const files = { "/p/a.txt": { raw: "v1\n", stamp: "s1" } };
  fakeFiles(files);
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  await leaveUnsaved("/p/a.txt", "UNSAVED WORK");
  files["/p/a.txt"] = { raw: "v2\n", stamp: "s2" };
  const doc = await openDoc("/p/a.txt");
  assert.deepEqual(doc.kept, ["UNSAVED WORK"]);
  assert.equal(doc.state.value(), "v2\n");
  // The file changes again before the person answers: the editor follows it, the kept text stays.
  files["/p/a.txt"] = { raw: "v3\n", stamp: "s3" };
  assert.equal(await doc.reload(), true);
  assert.equal(doc.state.value(), "v3\n");
  assert.deepEqual(doc.kept, ["UNSAVED WORK"]);
  assert.deepEqual((await openDoc("/p/a.txt")).kept, ["UNSAVED WORK"], "on disk too");
  // Typing over it and leaving keeps both.
  doc.state.set_value("typed");
  doc.updateDirty();
  await doc.backup();
  const again = await openDoc("/p/a.txt");
  assert.equal(again.state.value(), "typed");
  assert.deepEqual(again.kept, ["UNSAVED WORK"]);
  // Restore puts it in the editor and keeps what it replaced; Discard forgets.
  await again.restoreKept();
  assert.equal(again.state.value(), "UNSAVED WORK");
  assert.deepEqual(again.kept, ["typed"]);
  await again.discardKept();
  assert.deepEqual(again.kept, []);
  await again.dropBackup();
  assert.deepEqual(await readdir(join(herdr.appHome, "data/code/backups")), []);
});

test("unsaved text of a file that is gone or became binary comes back when the file opens", async () => {
  const files = { "/p/a.txt": { raw: "v1\n", stamp: "s1" } };
  fakeFiles(files);
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  await leaveUnsaved("/p/a.txt", "UNSAVED WORK");
  files["/p/a.txt"] = { raw: "\0", stamp: "s2", kind: "binary" };
  let doc = await openDoc("/p/a.txt");
  assert.deepEqual([doc.kind, doc.state.value(), doc.conflict.kind, doc.dirty], ["text", "UNSAVED WORK", "replaced", true]);
  assert.equal(doc.diskRaw, null, "a save makes a file only where none is");
  delete files["/p/a.txt"];
  doc = await openDoc("/p/a.txt");
  assert.deepEqual([doc.kind, doc.state.value(), doc.conflict.kind, doc.dirty], ["text", "UNSAVED WORK", "restored", true]);
  await doc.dropBackup();
  assert.equal((await openDoc("/p/a.txt")).kind, "missing", "without unsaved text: what it is");
});

test("saving a deleted file makes it again, as its bar says, but not over one that came back", async () => {
  const files = {};
  const { doc, calls } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  await doc.reload();
  assert.equal(doc.conflict.kind, "deleted");
  assert.equal(await doc.save(), true);
  assert.equal(calls.at(-1), "fs write new");
  delete files["/p/a.txt"];
  await doc.reload();
  files["/p/a.txt"] = { raw: "back\n", stamp: "s9" };
  assert.equal(await doc.save(), false);
  assert.equal(doc.conflict.raw, "back\n");
});

test("a change on disk that the editor hears of during a save is looked at when the save ends", async () => {
  const { FileView } = await import("./editor.js");
  const files = { "/p/a.txt": { raw: "old\n", stamp: "s1" } };
  const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  const view = Object.create(FileView.prototype);
  view.doc = doc;
  const runs = herdr.exec;
  herdr.exec = async (cmd, argv, options) => {
    const r = await runs(cmd, argv, options);
    if (argv.includes("write")) {
      files["/p/a.txt"] = { raw: "agent\n", stamp: "s5" };
      await view.reloadFromDisk({ notify() {} });
    }
    return r;
  };
  assert.equal(await doc.save(), true);
  assert.equal(doc.state.value(), "agent\n", "by the time the save returns, so the editor draws it");
});

test("a file of this computer stays one when its space is closed and another machine's shows", async () => {
  const { FileView } = await import("./editor.js");
  herdr.spaces = [{ id: "s2", machine: "vps", folder: "/shop", tabs: [], active: true }];
  herdr.shared = {};
  const cx = { focus_handle: () => ({}), spawn() {}, timer: { every() {}, after() {} }, notify() {} };
  herdr.props = { path: "/shop/main.go", space: "gone", machine: null, root: "/shop" };
  assert.equal(new FileView(cx).machine, null);
  herdr.props = {};
  herdr.spaces = [];
});

test("references show by their full paths while the workspace is not known", async () => {
  const { Panel } = await import("./panel.js");
  const panel = Object.create(Panel.prototype);
  const start = { line: 0, character: 0 };
  panel.references = { title: "References", symbol: "x", root: null, collapsed: new Set(), locations: [{ path: "/shop/main.go", range: { start, end: start } }] };
  assert.doesNotThrow(() => panel.renderReferences({}));
});

test("a text the editor itself saved over the edit limit is no conflict", async () => {
  const big = "x".repeat(io.EDIT_LIMIT + 1);
  const files = { "/p/a.txt": { raw: big, stamp: "s2" } };
  fakeFiles(files);
  const doc = remoteDoc("/p/a.txt", big, "s1");
  assert.equal(await doc.reload(), false);
  assert.equal(doc.conflict, null);
});

// shExec runs exec's command for real, with bin first in PATH.
const shExec = (bin) => (cmd, argv) => new Promise((resolve) => execFile(cmd, argv, { env: { ...process.env, PATH: `${bin}:${process.env.PATH}` }, maxBuffer: 1 << 26 },
  (e, stdout, stderr) => resolve({ code: e ? e.code : 0, stdout, stderr })));

test("a file here that grows while it is read is text, as it was when its size was taken", async () => {
  const dir = await mkdtemp(join(tmpdir(), "herdr-read-"));
  // A wc that lets a log get a line right after it counted.
  await writeFile(join(dir, "wc"), `#!/bin/sh\n/usr/bin/wc "$@"\nprintf 'more\\n' >> "${dir}/log"\n`);
  await chmod(join(dir, "wc"), 0o755);
  herdr.exec = shExec(dir);
  for (const text of ["", "one\n", "é".repeat(6000)]) {
    await writeFile(join(dir, "log"), text);
    assert.deepEqual(await io.readFile(join(dir, "log"), null), { kind: "text", size: Buffer.byteLength(text), raw: text });
  }
  assert.match(await readFile(join(dir, "log"), "utf8"), /more\n$/, "the file did grow");
  // A file that cannot be read is an error, not an empty file.
  await chmod(join(dir, "log"), 0o000);
  herdr.exec = shExec("/usr/bin");
  await assert.rejects(io.readFile(join(dir, "log"), null), /[Pp]ermission denied/);
});

test("a save that worked is one, also when the kept texts cannot be written again", async () => {
  const files = { "/p/a.txt": { raw: "old\n", stamp: "s1" } };
  const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  doc.kept = ["UNSAVED WORK"];
  await mkdir(join(herdr.appHome, "data/code"), { recursive: true });
  await writeFile(join(herdr.appHome, "data/code/backups"), "a file where the folder goes");
  assert.equal(await doc.save(), true);
  assert.equal(doc.dirty, false);
  assert.deepEqual(doc.kept, ["UNSAVED WORK"]);
});

test("a large file opens without highlighting, non-UTF-8 or not", async () => {
  const { EditorState } = await import("gpui-base");
  const made = [], real = EditorState.new;
  EditorState.new = function (options) { made.push(options.language); return real.call(this, options); };
  const big = "x".repeat(io.EDIT_LIMIT + 1);
  fakeFiles({ "/p/a.js": { raw: big, stamp: "s1" }, "/p/b.js": { raw: big + "\ufffd", stamp: "s1" }, "/p/c.js": { raw: "x", stamp: "s1" },
    "/p/crlf.js": { raw: "x\r\n".repeat(io.EDIT_LIMIT / 3 + 1), stamp: "s1" } }); // over the limit on disk, under it in the editor
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  for (const p of ["/p/a.js", "/p/b.js", "/p/crlf.js", "/p/c.js"]) await openDoc(p);
  EditorState.new = real;
  assert.deepEqual(made.slice(0, 3), ["text", "text", "text"]);
  assert.notEqual(made[3], "text");
});

test("unsaved text over a file that cannot be edited: a poll is one stat, and the bar goes with the file", async () => {
  const files = { "/p/a.txt": { raw: "v1\n", stamp: "s1" } };
  const calls = fakeFiles(files);
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  await leaveUnsaved("/p/a.txt", "UNSAVED WORK");
  files["/p/a.txt"] = { raw: "caf\ufffd\n", stamp: "s2" };
  const doc = await openDoc("/p/a.txt");
  assert.equal(doc.conflict.now, "encoded");
  calls.length = 0;
  await doc.reload();
  await doc.reload();
  assert.deepEqual(calls, ["fs stat", "fs stat"]);
  delete files["/p/a.txt"];
  await doc.reload();
  assert.equal(doc.conflict, null);
  assert.equal(doc.state.value(), "UNSAVED WORK");
});

test("a backup of the release before kept texts is read", async () => {
  const files = { "/p/a.txt": { raw: "v1\n", stamp: "s1" } };
  fakeFiles(files);
  herdr.appHome = await mkdtemp(join(tmpdir(), "herdr-app-"));
  await leaveUnsaved("/p/a.txt", "UNSAVED WORK");
  const dir = join(herdr.appHome, "data/code/backups"), [name] = await readdir(dir);
  const { kept: _kept, ...old } = JSON.parse(await readFile(join(dir, name), "utf8"));
  await writeFile(join(dir, name), JSON.stringify(old));
  assert.equal((await openDoc("/p/a.txt")).state.value(), "UNSAVED WORK");
  files["/p/a.txt"] = { raw: "v2\n", stamp: "s2" };
  assert.deepEqual((await openDoc("/p/a.txt")).kept, ["UNSAVED WORK"]);
});

// renameView is an editor of /p/open.txt on vps whose language server's edit changes other files.
async function renameView() {
  const { FileView } = await import("./editor.js");
  const view = Object.create(FileView.prototype);
  Object.assign(view, { path: "/p/open.txt", machine: "vps", space: "s1", root: "/p", doc: { editable: true } });
  herdr.notes = [];
  herdr.shared = {};
  herdr.spaces = [];
  return view;
}
const fooToBar = (path) => ({ changes: [{ path, edits: [{ range: { start: { line: 0, character: 0 }, end: { line: 0, character: 3 } }, newText: "bar" }] }] });

// keepWrites makes the fake machine's files take the text written there.
function keepWrites(files) {
  const runs = herdr.exec;
  herdr.exec = async (cmd, argv, options) => {
    const r = await runs(cmd, argv, options);
    if (argv.includes("write") && r.code === 0) files[argv.at(-1)].raw = await readFile(argv[3], "utf8");
    return r;
  };
}

test("a rename changes a closed file's text on disk, and its unsaved text stays to be answered", async () => {
  const files = { "/p/a.js": { raw: "foo()\n", stamp: "s1" } };
  await savingDoc(files, "/p/x", "", "x", "");
  keepWrites(files);
  await leaveUnsaved("/p/a.js", "// draft\nfoo()\n");
  const view = await renameView();
  await view.applyEdit(fooToBar("/p/a.js"), { notify() {} });
  assert.equal(files["/p/a.js"].raw, "bar()\n", "the positions count in the disk's text");
  const doc = await openDoc("/p/a.js");
  assert.equal(doc.state.value(), "bar()\n");
  assert.deepEqual(doc.kept, ["// draft\nfoo()\n"]);
  // A file that went is not made again from its unsaved text.
  delete files["/p/a.js"];
  herdr.notes = [];
  await view.applyEdit(fooToBar("/p/a.js"), { notify() {} });
  assert.equal(files["/p/a.js"], undefined);
  assert.match(herdr.notes[0].body, /is not there any more: it was not changed/);
});

test("a rename goes to the editor that has the file open, in another space too, and only on this machine", async () => {
  const files = { "/p/a.js": { raw: "foo()\n", stamp: "s1" } };
  const { calls } = await savingDoc(files, "/p/x", "", "x", "");
  const view = await renameView();
  herdr.spaces = [{ id: "s1", machine: "vps", tabs: [] }, { id: "s2", machine: "vps", tabs: [{ id: "t2" }] }];
  herdr.panes = [{ pane: "p2", tab: "t2", mod: "code" }];
  herdr.shared = { "code.files": { p2: { path: "/p/a.js", machine: "vps", space: "s2" } } };
  await view.applyEdit(fooToBar("/p/a.js"), { notify() {} });
  assert.equal(herdr.shared["code.requests"].at(-1).pane, "p2");
  assert.ok(!calls.some((c) => c.startsWith("fs write")), "its text is the editor's to change");
  herdr.shared["code.files"].p2.machine = null; // the same path here
  herdr.shared["code.requests"] = [];
  await view.applyEdit(fooToBar("/p/a.js"), { notify() {} });
  assert.deepEqual(herdr.shared["code.requests"], []);
  assert.ok(calls.some((c) => c.startsWith("fs write")));
  herdr.panes = [];
  herdr.spaces = [];
});

test("text typed while Reload from Disk reads the file stays", async () => {
  for (const raw of ["agent\n", "old\n"]) {
    const files = { "/p/a.txt": { raw, stamp: "s2" } };
    const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
    doc.conflict = { kind: "disk", raw, stamp: "s2" };
    const runs = herdr.exec;
    herdr.exec = async (cmd, argv, options) => {
      const r = await runs(cmd, argv, options);
      if (argv.includes("read")) { doc.state.set_value("typed meanwhile\n"); doc.dirty = true; await doc.backup(); }
      return r;
    };
    assert.equal(await doc.reload({ discard: true }), false);
    assert.equal(doc.state.value(), "typed meanwhile\n");
    assert.equal(doc.dirty, true);
    assert.equal((await readdir(join(herdr.appHome, "data/code/backups"))).length, 1);
    herdr.exec = runs;
    doc.conflict ??= { kind: "disk", raw, stamp: "s2" };
    assert.equal(await doc.reload({ discard: true }), true, "asked again, it is given up");
    assert.equal(doc.state.value(), raw);
  }
});

test("bytes that are not UTF-8 are not the text they read as", async () => {
  // Read: "a" and U+FFFD, 4 bytes. Then the file has "a" and 0xff: the same text, 2 bytes.
  const text = "a\ufffd";
  for (const pollFirst of [false, true]) {
    const files = { "/p/a.txt": { raw: text, stamp: "s2", size: 2 } };
    const { doc } = await savingDoc(files, "/p/a.txt", text, "s1", "mine\n");
    if (pollFirst) await doc.reload();
    assert.equal(await doc.save(), false);
    assert.equal(await doc.save(), false);
    assert.deepEqual(doc.conflict, { kind: "replaced", now: "encoded", stamp: "s2" });
    assert.equal(files["/p/a.txt"].stamp, "s2");
  }
});

test("text typed during Save keeps its tab open, and the language server hears which text is in the file", async () => {
  const { FileView } = await import("./editor.js");
  const files = { "/p/a.txt": { raw: "old\n", stamp: "s1" } };
  const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
  const view = Object.create(FileView.prototype);
  const told = [];
  Object.assign(view, { doc, replies: { ask: async () => "save" }, lsp: { save: (_p, text) => told.push(["save", text]), change: (_p, text) => told.push(["change", text]) }, myTab: () => "t1" });
  doc.lsp = {};
  const runs = herdr.exec;
  herdr.exec = async (cmd, argv, options) => {
    if (argv.includes("write")) doc.state.set_value("mine\nmore\n");
    return runs(cmd, argv, options);
  };
  herdr.ran = [];
  await view.close({ notify() {} });
  assert.deepEqual(told, [["save", "mine\n"], ["change", "mine\nmore\n"]]);
  assert.deepEqual(herdr.ran, [], "the tab stays");
  herdr.exec = runs;
  files["/p/a.txt"].raw = "mine\n";
  await view.close({ notify() {} });
  assert.equal(herdr.ran[0]?.name, "tab.close", "nothing typed this time: it closes");
});

// filesPanel is the Files panel on /shop here; move shows the space of a machine whose workspace is not known yet.
async function filesPanel() {
  const { Panel } = await import("./panel.js");
  const { Explorer } = await import("./explorer.js");
  const panel = Object.create(Panel.prototype);
  panel.explorer = new Explorer(panel);
  panel.handle = { focus() {} };
  panel.tab = "files";
  const tasks = [];
  const cx = { spawn: (fn) => { const p = fn(cx); tasks.push(p); return p; }, notify() {}, sleep: async () => {}, timer: { every: () => ({ cancel() {} }) } };
  herdr.notes = [];
  herdr.ran = [];
  herdr.shared = {};
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.spaces = [{ id: "here", machine: null, folder: "/shop", tabs: [] }, { id: "there", machine: "vps", folder: "/shop", tabs: [] }];
  panel.followKey = "here\0";
  panel.explorer.show({ root: "/shop", name: "shop", machine: null, space: "here" }, cx);
  panel.explorer.listings.set("", [{ name: "a.go", dir: false }]);
  const move = (space) => { herdr.focused = { space }; panel.follow(cx); };
  return { panel, explorer: panel.explorer, cx, tasks, move };
}

test("a move to another space takes the tree away at once: no file operation goes to the place left", async () => {
  const { panel, explorer, cx, move } = await filesPanel();
  const ran = [];
  herdr.exec = (_cmd, argv, options = {}) => {
    if (argv.includes("version")) return Promise.resolve({ code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" });
    ran.push([options.on ?? null, argv.slice(2)]);
    return new Promise(() => {}); // the workspace of the next space is not answered yet
  };
  assert.equal(explorer.visible().length, 1);
  let answer;
  panel.replies = { ask: () => new Promise((resolve) => { answer = resolve; }) };
  const removing = explorer.remove("a.go", cx);
  move("there");
  assert.equal(explorer.ws, null);
  assert.deepEqual(explorer.visible(), []);
  answer("trash");
  await removing;
  await explorer.remove("a.go", cx);
  assert.ok(!ran.some(([, args]) => args.includes("trash")), "nothing is deleted at the place left");
  assert.match(herdr.notes[0].body, /a\.go was not moved to the Trash/);
  // The same folder here again (another space on it): its tree is back and looked at again.
  explorer.show({ root: "/shop", name: "shop", machine: null, space: "other" }, cx);
  assert.equal(explorer.visible().length, 1);
  assert.equal(explorer.refreshDue && explorer.watchDue, true);
  herdr.focused = null;
});

test("a file made at the place left does not open at the next; one that could not be made is said", async () => {
  for (const failed of [false, true]) {
    const { explorer, cx, tasks, move } = await filesPanel();
    let made;
    herdr.exec = (_cmd, argv) => {
      if (argv.includes("version")) return Promise.resolve({ code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" });
      if (argv.at(-1) === "/shop/new.go") return new Promise((resolve) => { made = resolve; });
      return new Promise(() => {});
    };
    explorer.inline = { mode: "newFile", parent: "", target: null, input: explorer.input, error: null };
    explorer.input.set_value("new.go");
    explorer.finishInline(cx);
    await new Promise((r) => setImmediate(r));
    move("there");
    made({ code: failed ? 1 : 0, stdout: "", stderr: failed ? "read-only file system" : "" });
    await tasks[0];
    assert.deepEqual(herdr.ran.filter((r) => r.name === "tab.new"), []);
    assert.equal(explorer.selected, null);
    assert.deepEqual(herdr.notes.map((n) => [n.title, n.body]), failed ? [["new.go in shop", "read-only file system"]] : []);
    herdr.focused = null;
  }
});

test("a space without a folder shows no tree", async () => {
  const { explorer, tasks, move } = await filesPanel();
  herdr.spaces = [{ id: "empty", machine: null, folder: null, tabs: [] }];
  move("empty");
  await Promise.all(tasks);
  assert.equal(explorer.ws, null);
  assert.equal(explorer.left, null);
  herdr.focused = null;
  herdr.spaces = [];
});

test("a file made nowhere is said also after leaving and coming back", async () => {
  const { explorer, cx, tasks, move } = await filesPanel();
  let made;
  herdr.exec = (_cmd, argv) => {
    if (argv.includes("version")) return Promise.resolve({ code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" });
    return argv.at(-1) === "/shop/new.go" ? new Promise((resolve) => { made = resolve; }) : new Promise(() => {});
  };
  explorer.inline = { mode: "newFile", parent: "", target: null, input: explorer.input, error: null };
  explorer.input.set_value("new.go");
  explorer.finishInline(cx);
  await new Promise((r) => setImmediate(r));
  move("there");
  explorer.show({ root: "/shop", name: "shop", machine: null, space: "here" }, cx);
  made({ code: 1, stdout: "", stderr: "no space left" });
  await tasks[0];
  assert.equal(herdr.notes[0]?.body, "no space left");
  herdr.focused = null;
});

test("a menu of a tree that is not shown any more does nothing", async () => {
  const { panel, explorer, cx, move } = await filesPanel();
  herdr.exec = () => new Promise(() => {});
  let answer;
  panel.replies = { ask: () => new Promise((resolve) => { answer = resolve; }) };
  const menu = explorer.menu("a.go", cx);
  move("there");
  explorer.show({ root: "/srv/other", name: "other", machine: "vps", space: "there" }, cx);
  answer("open");
  await menu;
  assert.deepEqual(herdr.ran, []);
  herdr.focused = null;
});

test("a tree left and shown again is followed once", async () => {
  const { explorer, cx } = await filesPanel();
  herdr.exec = () => new Promise(() => {});
  const waits = [];
  herdr.watchFolder = () => {
    let end;
    const p = Object.assign(new Promise((resolve) => { end = resolve; }), { cancel() { this.over = true; end([]); } });
    waits.push(p);
    return p;
  };
  explorer.watch(explorer.ws, cx);
  for (let i = 0; i < 3; i++) {
    explorer.leave();
    explorer.show({ root: "/shop", name: "shop", machine: null, space: "here" }, cx);
    explorer.pump(cx);
    await new Promise((r) => setImmediate(r));
  }
  assert.equal(waits.filter((w) => !w.over).length, 1);
  explorer.unavailable("away");
  await new Promise((r) => setImmediate(r));
  assert.equal(waits.filter((w) => !w.over).length, 0);
  herdr.watchFolder = null;
});

test("a search asked for while the workspace is worked out runs once it is known", async () => {
  const { InputState } = await import("gpui-base");
  const { panel, explorer, cx, tasks, move } = await filesPanel();
  panel.search = { query: InputState.new({ value: "needle" }), caseSensitive: false, wholeWord: false, regex: false, filters: false, result: null, running: false };
  const searched = [];
  let root;
  herdr.exec = async (_cmd, argv, options = {}) => {
    if (argv.includes("version")) return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    if (argv.some((a) => a.includes?.("needle"))) { searched.push(options.on ?? null); return { code: 1, stdout: "", stderr: "" }; }
    return new Promise((resolve) => { root = resolve; });
  };
  herdr.spaces[1].folder = "/srv/not-asked-yet";
  move("there");
  panel.runSearch(cx);
  assert.equal(panel.search.waiting, true);
  assert.equal(explorer.why(), "Looking for the folder…");
  for (let i = 0; i < 20 && !root; i++) await new Promise((r) => setImmediate(r));
  root({ code: 0, stdout: JSON.stringify({ dir: "/srv/not-asked-yet", project: "x" }), stderr: "" });
  await Promise.all(tasks);
  Object.assign(panel, { replies: { poll() {} }, inUse() {}, applyRequest() {}, diagnostics: new Map(), references: null, follow() {} });
  panel.render(cx);
  await new Promise((r) => setImmediate(r));
  await Promise.all(tasks.slice(0, 2));
  assert.deepEqual(searched, ["vps"]);
  assert.equal(panel.search.waiting, false);
  herdr.focused = null;
});

test("a file that changes while a language server's edit is written keeps that change", async () => {
  const { changeOnDisk } = await import("./document.js");
  const files = { "/p/a.js": { raw: "foo\n", stamp: "s1" } };
  await savingDoc(files, "/p/x", "", "x", "");
  const why = await changeOnDisk("/p/a.js", "vps", (text) => { files["/p/a.js"] = { raw: "agent\n", stamp: "s2" }; return text + "x"; });
  assert.equal(why, "changed on disk meanwhile");
  assert.equal(files["/p/a.js"].raw, "agent\n");
});

test("a save that ends after its editor closed leaves no backup of the text it saved, and keeps one typed after it", async () => {
  for (const later of [null, "mine\nmore\n"]) {
    const files = { "/p/a.txt": { raw: "old\n", stamp: "s1" } };
    const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
    doc.state.release = () => {};
    const runs = herdr.exec;
    herdr.exec = async (cmd, argv, options) => {
      const r = await runs(cmd, argv, options);
      if (argv.includes("write") && doc.state) {
        if (later) doc.state.set_value(later);
        await doc.backup(); // closeView
        doc.release();
      }
      return r;
    };
    assert.equal(await doc.save(), true);
    herdr.exec = runs;
    files["/p/a.txt"] = { raw: "mine\n", stamp: "w" };
    const again = await openDoc("/p/a.txt");
    assert.deepEqual([again.state.value(), again.kept, again.dirty], [later ?? "mine\n", [], later !== null]);
  }
});

test("closing a tab says its text is unsaved only when it is, also while a save runs", async () => {
  const { FileView } = await import("./editor.js");
  // The save ends while the backup is written, after the view closed, or not well; or none runs.
  for (const when of ["during", "after", "fails", "none"]) {
    const files = { "/p/a.txt": { raw: "old\n", stamp: "s1" } };
    const { doc } = await savingDoc(files, "/p/a.txt", "old\n", "s1", "mine\n");
    doc.state.release = () => {};
    const view = Object.create(FileView.prototype);
    Object.assign(view, { doc, pane: null, lsp: null, disk: { stop() {} } });
    const runs = herdr.exec;
    let go;
    const gate = new Promise((resolve) => { go = resolve; });
    herdr.exec = async (cmd, argv, options) => { if (argv.includes("write")) await gate; return runs(cmd, argv, options); };
    if (when === "fails") herdr.failWrite = "no space left";
    herdr.notes = [];
    const backup = doc.backup.bind(doc);
    const saving = when === "none" ? null : doc.save().catch(() => false);
    doc.backup = async () => { await backup(); if (when === "during") { go(); await saving; } };
    const closing = view.closeView();
    for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r));
    go();
    await Promise.all([closing, saving]);
    herdr.failWrite = null;
    const unsaved = when === "fails" || when === "none";
    assert.equal(herdr.notes.length, unsaved ? 1 : 0, when);
    const kept = await readdir(join(herdr.appHome, "data/code/backups")).catch(() => []);
    assert.equal(kept.length, unsaved ? 1 : 0, when);
  }
});

test("Go to Line addresses a bot editor without a pane by its local path", async () => {
  const { Picker } = await import("./picker.js");
  const path = "/bot/MEMORY.md";
  const picker = Object.assign(Object.create(Picker.prototype), {
    items: [{ key: "line", line: 3, column: 4 }], p: { pane: null, path, machine: null },
  });
  picker.choose(0);
  const req = herdr.shared["code.requests"].at(-1);
  assert.deepEqual([req.path, req.machine, req.line, req.column], [path, null, 3, 4]);
});

test("a local Mac link with different casing still checks the bot ID before saving", async (t) => {
  const { registerHooks } = await import("node:module");
  const api = new URL("../../tools/fakes/herdr.mjs", import.meta.url);
  const mac = `export * from "${api}";
    export const window = () => ({ platform: "macos" });
    export const readTextFile = async () => JSON.stringify({ id: "replacement" });`;
  const hooks = registerHooks({ resolve(id, ctx, next) {
    return id === "herdr" ? { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(mac) } : next(id, ctx);
  } });
  t.after(() => hooks.deregister());
  const { FileView } = await import("./editor.js?mac");
  const view = Object.assign(Object.create(FileView.prototype), { machine: null });
  view.openDocument({ path: "/Users/me/.local/share/Herdr-Bots/bots/demo/MEMORY.md" });
  view.doc.owner = "original";
  await assert.rejects(view.doc.write("private draft"), /bot has changed/);
});

test("Find in Files never submits a bot file selection to a remote space", async () => {
  const { FileView } = await import("./editor.js");
  const view = Object.assign(Object.create(FileView.prototype), { bot: true, doc: { state: {} }, selectionText: () => "private text" });
  for (const spaces of [[{ id: "remote", machine: "vps", active: true }], []]) {
    herdr.spaces = spaces;
    herdr.shared = {};
    await view.command("searchFiles");
    assert.equal(herdr.shared["code.panel"], undefined);
  }
});

test("a local bot search waiting for its workspace cannot resume on another machine", async () => {
  const { FileView } = await import("./editor.js"), { Panel } = await import("./panel.js");
  const view = Object.assign(Object.create(FileView.prototype), { bot: true, doc: { state: {} }, selectionText: () => "private text" });
  herdr.spaces = [{ id: "local", machine: null, active: true }];
  herdr.shared = {};
  const panel = new Panel({ focus_handle() {}, spawn() {} });
  await view.command("searchFiles");
  panel.applyRequest({});
  assert.equal(panel.search.query.value(), "private text");
  assert.doesNotMatch(JSON.stringify(herdr.shared), /private text/);
  assert.ok(panel.search.waiting);
  panel.explorer.ws = { machine: "vps", root: "/remote" };
  panel.runSearch({ spawn: () => assert.fail("sent to remote") });
  assert.equal(panel.search.waiting, false);
  herdr.spaces = [];
});

test("typing into a bot search without a selection stays local", async () => {
  const { FileView } = await import("./editor.js"), { Panel } = await import("./panel.js");
  herdr.spaces = [{ id: "local", machine: null, active: true }];
  for (const end of [0, 3]) {
    const doc = { state: { selected_range: () => ({ start: 0, end }) }, text: () => "a\nb" };
    const view = Object.assign(Object.create(FileView.prototype), { bot: true, doc });
    const panel = new Panel({ focus_handle() {}, spawn() {} });
    await view.command("searchFiles");
    panel.applyRequest({});
    assert.equal(panel.search.query, panel.botQuery);
    panel.search.query.set_value("private");
    panel.explorer.ws = { machine: "vps", root: "/remote" };
    panel.runSearch({ spawn: () => assert.fail("sent to remote") });
    assert.equal(panel.search.query.value(), "");
  }
  herdr.spaces = [];
});

test("edits to a bot selection stay local across timers, workspace changes and undo", async () => {
  const { FileView } = await import("./editor.js"), { Panel } = await import("./panel.js");
  const view = Object.assign(Object.create(FileView.prototype), { machine: null, selectionText: () => "private text" });
  const local = { machine: null, root: "/repo" }, remote = { machine: "vps", root: "/repo" };
  herdr.spaces = [{ id: "local", machine: null, active: true }];
  for (const initial of [null, local]) {
    const p = new Panel({ focus_handle() {}, spawn() {} });
    p.explorer.ws = initial;
    const sent = [];
    let fire;
    const cx = { notify() {}, spawn() { sent.push([p.explorer.ws.machine, p.search.query.value()]); },
      timer: { after(_, f) { fire = f; } } };
    view.bot = !initial;
    if (view.bot) view.doc = {};
    else view.openDocument({ path: "/Users/me/.local/share/herdr-bots/bots/demo/MEMORY.md" });
    view.doc.state = {};
    await view.command("searchFiles");
    p.applyRequest(cx);
    const field = p.search.query;
    field.set_value("privte text!");
    p.runSearch(cx);
    field.set_value("");
    p.runSearch(cx);
    field.set_value("text!");
    p.scheduleSearch(cx);
    p.explorer.ws = remote;
    fire(cx);
    assert.deepEqual(sent, initial ? [[null, "private text"], [null, "privte text!"]] : []);
    assert.notEqual(p.search.query, field);
    assert.equal(p.search.query.value(), "");
    p.search.query.set_value("public");
    p.runSearch(cx);
    assert.deepEqual(sent.at(-1), ["vps", "public"]);
  }
  herdr.spaces = [];
});

test("Quick Open fits the results in Herdr's dialog", async () => {
  const { FileView } = await import("./editor.js");
  const view = Object.assign(Object.create(FileView.prototype), { root: "/shop", doc: {} });
  view.openPicker("");
  assert.equal(herdr.overlays.pop().height, undefined);
});
