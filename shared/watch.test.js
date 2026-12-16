// Following folders on disk, with real repositories and Herdr's watchFolder faked.
import "../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, realpathSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fake as herdr } from "../tools/fakes/herdr.mjs";

const { DiskWatch, places, gitMatters } = await import("./watch.js");
const settle = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };

// disk fakes watchFolder: touch(folder, paths) tells the pending watch of folder; sleeps ends every cx.sleep by hand.
function disk(t) {
  const pending = new Map(), slept = [];
  let wake = [];
  herdr.watchFolder = (folder) => {
    if (pending.get(folder) === "fails") return Promise.reject(new Error("no such folder"));
    let end;
    const p = Object.assign(new Promise((resolve) => { end = resolve; }), { cancel() { pending.delete(folder); end([]); } });
    pending.set(folder, (paths) => { pending.delete(folder); end(paths); });
    return p;
  };
  t.after(() => { herdr.watchFolder = null; });
  const cx = { spawn: (fn) => fn(cx), notify() {}, sleep: (ms) => new Promise((r) => { slept.push(ms); wake.push(r); }) };
  const pass = async () => { for (let i = 0; i < 6; i++) { const w = wake; wake = []; for (const r of w) r(); await settle(); } };
  return { pending, slept, cx, pass, touch: (folder, paths) => pending.get(folder)(paths) };
}

test("a burst of changes is told once, and one made while the view reads is told after", async (t) => {
  const d = disk(t), told = [];
  let read;
  const w = new DiskWatch((paths) => { told.push(paths); return new Promise((r) => { read = r; }); });
  w.follow(["/p"]);
  w.start(d.cx);
  d.touch("/p", ["/p/a", "/p/b"]);
  await d.pass();
  assert.deepEqual(told, [["/p/a", "/p/b"]]);
  d.touch("/p", ["/p/c"]);
  await d.pass();
  assert.equal(told.length, 1, "one look at a time");
  read();
  await d.pass();
  assert.deepEqual(told[1], ["/p/c"]);
});

test("a folder that cannot be followed is looked at again later, and followed once it can be", async (t) => {
  const d = disk(t), told = [];
  const w = new DiskWatch((paths) => { told.push(paths); });
  d.pending.set("/gone", "fails");
  w.follow(["/gone"]);
  w.start(d.cx);
  await settle();
  assert.deepEqual(told, []);
  assert.deepEqual(d.slept, [10_000]);
  d.pending.delete("/gone");
  await d.pass();
  assert.deepEqual(told, [["/gone"]], "what changed meanwhile is unknown: all of it");
  d.touch("/gone", ["/gone/x"]);
  await d.pass();
  assert.deepEqual(told[1], ["/gone/x"]);
});

test("follow keeps a followed folder, lets the others go, and stop tells nothing more", async (t) => {
  const d = disk(t), told = [];
  const w = new DiskWatch((paths) => { told.push(paths); });
  w.follow(["/a", "/b"]);
  w.start(d.cx);
  const a = d.pending.get("/a");
  w.follow(["/a", "/c"]);
  w.start(d.cx);
  assert.deepEqual([...d.pending.keys()], ["/a", "/c"]);
  assert.equal(d.pending.get("/a"), a, "not followed twice");
  d.touch("/a", ["/a/x"]);
  await settle();
  w.stop();
  await d.pass();
  assert.deepEqual(told, []);
  assert.equal(d.pending.size, 0);
});

test("follow starts nothing by itself: what it is called from may end, and only render starts watches", (t) => {
  const d = disk(t), w = new DiskWatch(() => {});
  w.follow(["/a"]);
  assert.equal(d.pending.size, 0);
  w.start(d.cx);
  w.start(d.cx);
  assert.deepEqual([...d.pending.keys()], ["/a"]);
  w.stop();
});

test("a worktree's index and HEAD are found in its repository, and a link's real folder", async () => {
  herdr.exec = (cmd, argv) => new Promise((resolve) => execFile(cmd, argv, (e, stdout, stderr) => resolve({ code: e ? 1 : 0, stdout, stderr })));
  const top = realpathSync(mkdtempSync(join(tmpdir(), "watch-")));
  const git = (...args) => execFileSync("git", ["-c", "user.name=t", "-c", "user.email=t@t", ...args], { cwd: top, stdio: "ignore" });
  git("init", "repo");
  git("-C", "repo", "commit", "--allow-empty", "-m", "init");
  git("-C", "repo", "worktree", "add", "../task one", "-b", "one");
  mkdirSync(join(top, "plain"));
  symlinkSync(join(top, "task one"), join(top, "link"));
  const common = join(top, "repo/.git"), own = join(common, "worktrees/task-one");
  assert.deepEqual(await places(["repo", "link", "plain", "none"].map((d) => join(top, d))), [
    { real: join(top, "repo"), git: common, common },
    { real: join(top, "task one"), git: own, common },
    { real: join(top, "plain"), git: null, common: null },
    { real: null, git: null, common: null },
  ]);
});

test("only changes in .git that Git's answers depend on count", () => {
  const main = { real: "/p/repo", git: "/p/repo/.git", common: "/p/repo/.git" };
  const task = { real: "/p/one", git: "/p/repo/.git/worktrees/one", common: "/p/repo/.git" };
  const counts = (rel, ...list) => gitMatters(`/p/repo/.git/${rel}`, list);
  for (const rel of ["index", "HEAD", "refs/heads/main", "packed-refs", "FETCH_HEAD"]) assert.ok(counts(rel, main), rel);
  for (const rel of ["index.lock", "objects/ab/cd", "fsmonitor--daemon/cookies/1", "worktrees/one/index"]) assert.ok(!counts(rel, main), rel);
  assert.ok(counts("worktrees/one/index", main, task));
  assert.ok(!counts("worktrees/two/index", main, task));
  assert.ok(gitMatters("/p/repo/main.go", [main]), "a file of the checkout");
});
