// Changes on this computer's disk in the Repos panel and the diff tab: ws and
// Herdr's watchFolder are faked, the repositories are real.
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API } from "./tools.js";
import { BLOCKS, MODS } from "./contracts.js";

const { default: WsTasks } = await import("./main.js");
const { DiffTab } = await import("./difftab.js");
const { Nav } = await import("./history.js");

async function until(what, why) {
  for (let i = 0; i < 400; i++) {
    if (what()) return;
    await new Promise((r) => setTimeout(r, 10));
  }
  assert.fail(why);
}
const quiet = () => new Promise((r) => setTimeout(r, 60));

// setup makes a task root whose worktree api belongs to a clone elsewhere, shown in a space.
function setup(t) {
  const top = realpathSync(mkdtempSync(join(tmpdir(), "ws-disk-")));
  const git = (...args) => execFileSync("git", ["-c", "user.name=t", "-c", "user.email=t@t", ...args], { cwd: top, stdio: "ignore" });
  mkdirSync(join(top, "task"));
  git("init", "clone");
  git("-C", "clone", "commit", "--allow-empty", "-m", "init");
  git("-C", "clone", "worktree", "add", "../task/api", "-b", "one");
  const dir = join(top, "task"), common = join(top, "clone/.git"), own = join(common, "worktrees/api");
  const ran = [];
  const answers = {
    status: () => ({ dir, project: "shop", task: "one", repos: [{ repo: "api", path: join(dir, "api"), branch: "one", changed: 0, untracked: 0 }] }),
    changes: () => ({ branch: "one", files: [] }),
    log: () => ({ commits: [] }),
    diff: () => ({ lines: [] }),
  };
  herdr.machines = [];
  herdr.shared = {};
  herdr.exec = (cmd, argv, options = {}) => {
    const at = argv.indexOf("-C");
    if (argv.includes("version")) return Promise.resolve({ code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" });
    if (at < 0) return new Promise((resolve) => execFile(cmd, argv, { cwd: options.cwd }, (e, stdout, stderr) => resolve({ code: e ? 1 : 0, stdout, stderr })));
    const name = argv[at + 2];
    ran.push(name);
    return Promise.resolve({ code: 0, stdout: JSON.stringify(answers[name]()), stderr: "" });
  };
  const pending = new Map();
  herdr.watchFolder = (folder) => {
    let end;
    const p = Object.assign(new Promise((resolve) => { end = resolve; }), { cancel() { pending.delete(folder); end([]); } });
    pending.set(folder, end);
    return p;
  };
  herdr.window = { visible: true };
  herdr.layout = { id: BLOCKS.panel, children: [{ id: BLOCKS.panelBody, active: BLOCKS.reposPanel }] };
  herdr.spaces = [{ id: "s", machine: null, folder: dir, active: true, tabs: [{ id: "tab", active: true }] }];
  herdr.focused = { space: "s", pane: "p", terminal: "t", cwd: dir, machine: null };
  t.after(() => {
    Object.assign(herdr, { watchFolder: null, window: null, layout: null, spaces: [], panes: [], focused: null, props: {}, shared: {} });
    rmSync(top, { recursive: true });
  });
  const ticks = [];
  // notify renders, as Herdr does: the watches start only there. The test sets cx.render.
  /** @type {any} */
  const cx = { spawn: (fn) => fn(cx), notify: () => cx.render?.(), sleep: () => new Promise((r) => setTimeout(r, 1)), timer: { every: (_ms, fn) => { ticks.push(fn); } } };
  const touch = async (folder, ...paths) => {
    await until(() => pending.has(folder), `${folder} is followed`);
    const end = pending.get(folder);
    pending.delete(folder);
    end(paths);
  };
  const count = (name) => ran.filter((r) => r === name).length;
  return { dir, common, own, cx, pending, ran, count, answers, touch, ticks };
}

async function panelOf(s) {
  const panel = Object.create(WsTasks.prototype);
  panel.initPanel(s.cx);
  panel.renderPanel(s.cx);
  await until(() => panel.report, "the status is read");
  panel.renderPanel(s.cx);
  await until(() => panel.places.length, "the repositories' places are known");
  panel.renderPanel(s.cx);
  return panel;
}

test("Repos shows a change in a worktree and a commit made in a terminal at once", async (t) => {
  const s = setup(t), panel = await panelOf(s);
  assert.deepEqual([...s.pending.keys()].sort(), [s.common, s.dir].sort());
  const changed = { ...s.answers.status() };
  changed.repos = [{ ...changed.repos[0], changed: 3 }];
  s.answers.status = () => changed;
  await s.touch(s.dir, join(s.dir, "api/main.go"));
  await until(() => panel.report.repos[0].changed === 3, "the new status shows");
  assert.equal(panel.loading, false, "quietly");
  const read = s.count("status");
  await s.touch(s.common, join(s.common, "objects/ab/cd"), join(s.common, "worktrees/other/index"));
  await quiet();
  assert.equal(s.count("status"), read, "Git's objects and another task's index change nothing here");
  await s.touch(s.common, join(s.own, "index"));
  await until(() => s.count("status") > read, "the commit is read");
  panel.disk.stop();
});

test("a repository's screen follows the disk, and its other tabs are read when they show", async (t) => {
  const s = setup(t), panel = await panelOf(s);
  panel.openNav(Nav.repo("api", true), s.cx);
  const screen = panel.nav.top(), { changes, history } = screen.parts;
  panel.nav.load(history, s.cx);
  await until(() => changes.data && history.data, "both are read");
  const logs = s.count("log");
  s.answers.changes = () => ({ branch: "one", files: [{ path: "a.go", index: "", worktree: "M" }] });
  await s.touch(s.dir, join(s.dir, "api/a.go"));
  await until(() => changes.data.files.length === 1, "the change shows");
  assert.equal(s.count("log"), logs);
  assert.equal(history.stale, true);
  screen.tab = "history";
  panel.nav.freshen(s.cx);
  await until(() => s.count("log") > logs && !history.stale, "History is read when it shows");
  panel.disk.stop();
});

test("a part a command runs for is not read under it", async (t) => {
  const s = setup(t), panel = await panelOf(s);
  panel.openNav(Nav.repo("api", true), s.cx);
  const { changes } = panel.nav.top().parts;
  await until(() => changes.data, "the changes are read");
  changes.busy = "Committing…";
  const read = s.count("changes");
  await panel.nav.diskChanged(s.cx);
  assert.equal(s.count("changes"), read);
  panel.disk.stop();
});

test("a change while the panel is hidden is read when it shows again", async (t) => {
  const s = setup(t), panel = await panelOf(s);
  herdr.layout.hidden = true;
  const read = s.count("status");
  await s.touch(s.dir, join(s.dir, "api/main.go"));
  await until(() => panel.stale, "it is remembered");
  assert.equal(s.count("status"), read);
  herdr.layout.hidden = false;
  panel.renderPanel(s.cx);
  await until(() => s.count("status") > read, "it is read");
  panel.disk.stop();
});

test("a shown diff follows its file and what is staged, a commit's diff nothing", async (t) => {
  const s = setup(t);
  herdr.panes = [{ pane: "d", tab: "tab", mod: MODS.wsGit }];
  const diff = { machine: null, dir: s.dir, repo: "api", path: "main.go", staged: false };
  herdr.props = { view: "diff", diff };
  const tab = new DiffTab(s.cx);
  s.cx.render = () => tab.render(s.cx);
  tab.render(s.cx);
  await until(() => s.pending.size === 2, "the worktree and its .git folder are followed");
  assert.deepEqual([...s.pending.keys()].sort(), [join(s.dir, "api"), s.own].sort());
  const read = s.count("diff");
  await s.touch(join(s.dir, "api"), join(s.dir, "api/other.go"));
  await quiet();
  assert.equal(s.count("diff"), read, "another file");
  await s.touch(join(s.dir, "api"), join(s.dir, "api/main.go"));
  await until(() => s.count("diff") === read + 1, "its file");
  await s.touch(s.own, join(s.own, "index"));
  await until(() => s.count("diff") === read + 2, "the index");
  tab.diff = { ...diff, hash: "abc" };
  tab.render(s.cx);
  assert.equal(s.pending.size, 0);
});

test("a diff tab that does not know its pane, as one restored with Herdr, follows the disk too", async (t) => {
  const s = setup(t);
  herdr.panes = [{ pane: "d", tab: "tab", mod: MODS.wsGit }];
  herdr.shared = { "ws-git.diffs": { d: { key: "the last session's" } } };
  herdr.props = { view: "diff", diff: { machine: null, dir: s.dir, repo: "api", path: "main.go", staged: false } };
  const tab = new DiffTab(s.cx);
  s.cx.render = () => tab.render(s.cx);
  tab.render(s.cx);
  assert.equal(tab.pane, null);
  await until(() => s.pending.size === 2, "it follows");
  const read = s.count("diff");
  await s.touch(join(s.dir, "api"), join(s.dir, "api/main.go"));
  await until(() => s.count("diff") > read, "its file");
  tab.closeView();
  assert.equal(s.pending.size, 0);
});
