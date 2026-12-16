// Changes on this computer's disk in the Files panel and the editor: real
// files and repositories, with Herdr's watchFolder faked (it names real paths).
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, realpathSync, renameSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";

const { Explorer } = await import("./explorer.js");
const { FileView } = await import("./editor.js");

const run = (cmd, argv, options = {}) => new Promise((resolve) => execFile(cmd, argv, { cwd: options.cwd }, (e, stdout, stderr) => resolve({ code: e ? 1 : 0, stdout, stderr })));

// until waits for what the panel reads from disk by itself.
async function until(what, why) {
  for (let i = 0; i < 400; i++) {
    if (what()) return;
    await new Promise((r) => setTimeout(r, 10));
  }
  assert.fail(why);
}

function setup(t) {
  const top = realpathSync(mkdtempSync(join(tmpdir(), "disk-")));
  herdr.appHome = mkdtempSync(join(tmpdir(), "herdr-app-"));
  herdr.exec = run;
  const pending = new Map();
  herdr.watchFolder = (folder) => {
    let end;
    const p = Object.assign(new Promise((resolve) => { end = resolve; }), { cancel() { pending.delete(folder); end([]); } });
    pending.set(folder, end);
    return p;
  };
  t.after(() => {
    herdr.watchFolder = null;
    rmSync(top, { recursive: true });
  });
  // notify renders, as Herdr does: the watches start only there. The test sets cx.render.
  /** @type {any} */
  const cx = { spawn: (fn) => fn(cx), notify: () => cx.render?.(), sleep: () => new Promise((r) => setTimeout(r, 1)), timer: { every() {}, after() {} } };
  // touch tells the watch of the folder that holds paths, as Herdr does.
  const touch = async (folder, ...paths) => {
    await until(() => pending.has(folder), `${folder} is followed`);
    const end = pending.get(folder);
    pending.delete(folder);
    end(paths);
  };
  return { top, cx, pending, touch };
}

function worktree(top) {
  const git = (dir, ...args) => execFileSync("git", ["-c", "user.name=t", "-c", "user.email=t@t", ...args], { cwd: join(top, dir), stdio: "ignore" });
  mkdirSync(join(top, "repo"));
  git("repo", "init");
  git("repo", "commit", "--allow-empty", "-m", "init");
  git("repo", "worktree", "add", "../task", "-b", "task");
  return (...args) => git("task", ...args);
}

test("a commit in a worktree's terminal clears its markers: its .git folder is followed too", async (t) => {
  const { top, cx, touch, pending } = setup(t);
  const git = worktree(top), root = join(top, "task"), own = join(top, "repo/.git/worktrees/task");
  writeFileSync(join(root, "a.txt"), "a\n");
  const explorer = new Explorer({ tab: "files" });
  cx.render = () => explorer.pump(cx);
  explorer.show({ root, name: "task", machine: null, space: "s" }, cx);
  explorer.pump(cx);
  await until(() => explorer.decor.status("a.txt"), "the new file is marked");
  git("add", "a.txt");
  git("commit", "-m", "a");
  await touch(own, join(own, "index"));
  await until(() => !explorer.decor.status("a.txt"), "the marker goes");
  explorer.stopFollowing();
  assert.equal(pending.size, 0);
});

test("a workspace opened through a link shows a file made in it", async (t) => {
  const { top, cx, touch } = setup(t);
  mkdirSync(join(top, "real"));
  const root = join(top, "link");
  symlinkSync(join(top, "real"), root);
  const explorer = new Explorer({ tab: "files" });
  cx.render = () => explorer.pump(cx);
  explorer.show({ root, name: "link", machine: null, space: "s" }, cx);
  explorer.pump(cx);
  await until(() => explorer.listings.has(""), "the folder is listed");
  writeFileSync(join(top, "real/new.txt"), "");
  await touch(root, join(top, "real/new.txt"));
  await until(() => explorer.listings.get("").some((e) => e.name === "new.txt"), "the file shows");
  explorer.stopFollowing();
});

// open shows path in an editor, its language servers left out.
async function open(path, cx) {
  herdr.props = { path, root: null, machine: null };
  const view = new FileView({ ...cx, focus_handle: () => ({}), spawn() {} });
  view.lsp = null;
  cx.render = () => view.disk.start(cx);
  await view.load(cx);
  herdr.props = {};
  return view;
}

test("a clean editor follows the disk, one with unsaved text keeps it and offers the reload", async (t) => {
  const { top, cx, touch } = setup(t);
  mkdirSync(join(top, "real"));
  symlinkSync(join(top, "real"), join(top, "link"));
  const real = join(top, "real/a.txt");
  writeFileSync(real, "one\n");
  const view = await open(join(top, "link/a.txt"), cx), doc = view.doc;
  assert.equal(doc.text(), "one\n");
  writeFileSync(real, "two\n");
  await touch(join(top, "real"), real);
  await until(() => doc.text() === "two\n", "the new text shows");
  doc.state.set_value("mine\n");
  doc.updateDirty();
  writeFileSync(`${real}.tmp`, "three\n");
  renameSync(`${real}.tmp`, real);
  await touch(join(top, "real"), `${real}.tmp`, real);
  await until(() => doc.conflict, "the bar shows");
  assert.equal(doc.conflict.kind, "disk");
  assert.equal(doc.text(), "mine\n", "the unsaved text stays");
  await view.useDisk(cx);
  assert.equal(doc.text(), "three\n");
  assert.equal(doc.conflict, null);
  view.disk.stop();
});

test("a file that a link names is followed where it is", async (t) => {
  const { top, cx, touch } = setup(t);
  for (const d of ["shared", "project"]) mkdirSync(join(top, d));
  const target = join(top, "shared/rules.txt");
  writeFileSync(target, "one\n");
  symlinkSync("../shared/rules.txt", join(top, "project/rules.txt"));
  const view = await open(join(top, "project/rules.txt"), cx);
  writeFileSync(target, "two\n");
  await touch(join(top, "shared"), target);
  await until(() => view.doc.text() === "two\n", "the new text shows");
  view.disk.stop();
});

test("a file that was missing opens when it is made; an image shows anew, and as missing once deleted", async (t) => {
  const { top, cx, touch } = setup(t);
  const text = join(top, "later.txt"), picture = join(top, "p.svg");
  const later = await open(text, cx);
  assert.equal(later.doc.kind, "missing");
  writeFileSync(text, "here\n");
  await touch(top, text);
  await until(() => later.doc.kind === "text", "the file shows");
  assert.equal(later.doc.text(), "here\n");
  later.disk.stop();

  writeFileSync(picture, "<svg/>");
  const view = await open(picture, cx), { src } = view.doc.image;
  writeFileSync(picture, "<svg></svg>");
  await touch(top, picture);
  await until(() => view.doc.image.src !== src, "the new picture shows");
  rmSync(picture);
  await touch(top, picture);
  await until(() => view.doc.kind === "missing", "it is gone");
  view.disk.stop();
});

test("a change made while the file loads is looked at once it is loaded", async (t) => {
  const { top, cx } = setup(t);
  const path = join(top, "a.txt");
  writeFileSync(path, "one\n");
  herdr.exec = async (cmd, argv, options) => {
    const r = await run(cmd, argv, options);
    if (r.stdout.startsWith("text ") && r.stdout.endsWith("one\n")) {
      writeFileSync(path, "two\n");
      await view.reloadFromDisk(cx); // the watch tells it now
    }
    return r;
  };
  herdr.props = { path, root: null, machine: null };
  const view = new FileView({ ...cx, focus_handle: () => ({}), spawn() {} });
  view.lsp = null;
  await view.load(cx);
  assert.equal(view.doc.text(), "two\n");
  view.disk.stop();
  herdr.props = {};
});
