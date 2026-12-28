// ws-git in a space on another machine: ws runs on that machine, and the
// diffs of one path on two machines are not the same diff.
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { findNode } from "./area.js";
import { API, PINNED } from "./tools.js";
import { diffKey, sameRoot } from "./difftabs.js";

const agentFakes = {
  herdr: "export const knownAgents = opts => globalThis.__herdrFake.known(opts);",
  "gpui-kit": "export const div = globalThis.__herdrFake.element;",
  "gpui-base": `export const h_flex = globalThis.__herdrFake.element, v_flex = h_flex;
    export const Popover = { new: id => h_flex().id(id) }, ScrollHandle = { new: () => ({scroll_to_item() {}}) };`,
};
herdr.element = () => {
  let id;
  const el = new Proxy({}, { get: (_, key) => (value, fn) => {
    if (key === "id") id = value;
    if (key === "when" && value) fn(el);
    if (key === "overflow_y_scrollbar") herdr.scrollers?.push(id);
    if (key === "tooltip") herdr.tips?.set(id, value);
    if (key === "on_click" || key === "on_open_change") herdr.actions?.set(id, value);
    if (key === "child" && typeof value === "string") herdr.text?.push(value);
    return el;
  } });
  return el;
};
const hooks = registerHooks({ resolve(name, ctx, next) {
  if (!(name in agentFakes)) return next(name, ctx);
  const file = new URL(`../../tools/fakes/${name}.mjs`, import.meta.url);
  return { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(`export * from "${file}";` + agentFakes[name]) };
} });
const { NewTask } = await import("./task.js");
const { Composition } = await import("./compose.js");
const { NewSpace } = await import("./space.js");
const { Nav } = await import("./history.js");
const { commitProblem } = await import("./profiles.js");
const { default: WsGit } = await import("./main.js");
hooks.deregister();
const { ws, wsCall, wsJSON, RUN_TIMEOUT } = await import("./ws.js");

// Every exec lands here: {on, name, args, timeout}; ws answers its version and echoes the machine.
function fakeExec(reply = (_args, on) => ({ on })) {
  const ran = [];
  herdr.notes = [];
  herdr.shared = {};
  herdr.machines = [];
  herdr.exec = async (_cmd, argv, options = {}) => {
    // Another machine runs the release in use here: PINNED takes its version and mark first.
    const [name, ...rest] = argv.slice(2);
    const on = options.on ?? null;
    // Another machine runs the release by its version, this computer the one in use.
    assert.equal(argv[1] === PINNED, on !== null, `${on ?? "here"} runs ${argv[1] === PINNED ? "PINNED" : "SCRIPT"}`);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    ran.push({ on, name, args, timeout: options.timeout });
    return { code: 0, stdout: JSON.stringify(await reply(args, on)), stderr: "" };
  };
  return ran;
}

test("ws runs on the machine it is given, and here for null", async () => {
  const ran = fakeExec();
  assert.deepEqual(await wsJSON("/home/me/shop", ["status", "--json"], { on: "vps" }), { on: "vps" });
  assert.deepEqual(await wsJSON("/home/me/shop", ["status", "--json"], { on: null }), { on: null });
  assert.deepEqual(await wsCall("/home/me/shop", ["commit", "-r", "api", "-m", "x"], { on: "vps" }), { ok: true });
  assert.deepEqual(ran.map((r) => [r.on, r.args.slice(0, 3).join(" ")]), [
    ["vps", "-C /home/me/shop status"],
    [null, "-C /home/me/shop status"],
    ["vps", "-C /home/me/shop commit"],
  ]);
});

test("a ws run without a timeout of its own gets one long enough for another machine", async () => {
  const ran = fakeExec();
  await ws("/p", ["status"], { on: "vps" });
  await ws("/p", ["fetch"], { on: "vps", timeout: 300_000 });
  assert.deepEqual(ran.map((r) => r.timeout), [RUN_TIMEOUT, 300_000]);
  assert.ok(RUN_TIMEOUT > 30_000, "longer than exec's default");
});

test("one path on two machines gives two diffs; a change touches the diffs of its machine only", () => {
  const change = { dir: "/home/me/shop", repo: "api", path: "main.go", staged: false };
  const here = { ...change, machine: null }, there = { ...change, machine: "vps" };
  assert.notEqual(diffKey(here), diffKey(there));
  assert.ok(sameRoot(there, "vps", "/home/me/shop"));
  assert.ok(!sameRoot(there, null, "/home/me/shop"));
  assert.ok(!sameRoot(here, "vps", "/home/me/shop"));
});

test("a failure on another machine names it, and a git sign-in failure says how to fix it there", async () => {
  const { explain, failureOn, commitAgent } = await import("./ws.js");
  assert.equal(explain("vps is out of reach: connect it again in the Spaces list.", "vps"), "vps is out of reach: connect it again in the Spaces list.", "a text that names the machine is not named again");
  assert.equal(explain("vps2 is out of reach", "vps"), "On vps: vps2 is out of reach", "another machine's name does not count");
  assert.equal(explain("api: error: rejected", "api"), "On api: api: error: rejected", "a repository named as the machine does not count");
  assert.equal(explain("installing herdr-tools on api: no space", "api"), "installing herdr-tools on api: no space");
  assert.equal(explain(explain("boom", "vps"), "vps"), "On vps: boom", "explained once");
  assert.equal(explain("Could not check its agents: vps is out of reach", "vps"), "Could not check its agents: vps is out of reach");
  assert.equal(explain("The connection to vps was lost.", "vps"), "The connection to vps was lost.");
  assert.equal(explain("cannot reach vps.example.com", "vps"), "On vps: cannot reach vps.example.com", "a host name is not the machine");
  assert.doesNotMatch(explain("npm ERR! Authentication failed: token expired", "vps"), /gh auth/, "not every authentication failure is git's");
  // git prints the sign-in failure first and "…and the repository exists." last.
  const clone = { code: 128, stdout: "", stderr: "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.\n\nPlease make sure you have the correct access rights\nand the repository exists.\n" };
  assert.match(failureOn(clone, "vps"), /^On vps: and the repository exists\. git on vps signs in with that machine's own keys/);
  assert.equal(failureOn(clone, null), "and the repository exists.");
  // A key that waits for its passphrase is not a missing one: git's own words about access follow ws's.
  const locked = "api: error: git pull --quiet --ff-only (in /shop/api): the SSH key /home/me/.ssh/id_rsa was not unlocked within 10s: its agent asks for the passphrase on this machine's own screen";
  const said = explain("some repositories failed.", "vps", `${locked}\nfatal: Could not read from remote repository.\n`);
  assert.equal(said, "On vps: some repositories failed. Enter its passphrase in the dialog, or run ssh-add in a terminal on vps, then try again.");
  assert.equal(commitAgent(null, "claude"), "claude", "here, Agents settings' own default");
  assert.equal(commitAgent([{ key: "claude", installed: true }], "claude"), "claude");
  assert.equal(commitAgent([{ key: "claude", installed: false }, { key: "codex", installed: true }], "claude"), null, "not installed there: ws asks the project's agent or says none");
  assert.equal(commitAgent([], null), null);
  assert.equal(explain("nothing is staged", null), "nothing is staged");
  assert.equal(explain("nothing is staged", "vps"), "On vps: nothing is staged");
  const push = explain("api: error: git@github.com: Permission denied (publickey).", "vps");
  assert.match(push, /^On vps: api: error: .*Permission denied/);
  assert.match(push, /git on vps signs in with that machine's own keys/);
  assert.match(explain("fatal: could not read Username for 'https://github.com': terminal prompts disabled", "vps"), /gh auth setup-git/);
});

// A cx whose spawned tasks the test can wait for.
function fakeCx() {
  const tasks = [];
  return { cx: { spawn: (fn) => { const p = fn(cxRef.cx); tasks.push(p); return p; }, notify() {} }, done: () => Promise.all(tasks) };
}
const cxRef = { cx: null };

const agentSpecs = () => JSON.parse(readFileSync(new URL("../herdr-bots/fixtures/agents.json", import.meta.url)));

async function projectDialog(View, agents, models, specs = agentSpecs()) {
  const known = [];
  herdr.known = async opts => {
    known.push(opts.on);
    return [...specs, { key: "other", name: "Other" }].map(s => ({ ...s, installed: true, run: [s.program ?? s.key] }));
  };
  const root = "/srv/shop";
  herdr.props = { machine: "vps", root, dir: root + "/src" };
  const ran = fakeExec(([, , cmd, sub, ...rest]) => {
    if (cmd === "agent" && sub === "ls") return specs;
    if (cmd === "agent" && sub === "models") return models(rest[1]);
    if (cmd === "agent" && sub === "argv") return rest;
    if (cmd === "repo" && sub === "ls") return { root, agents, repos: [], unlisted: [] };
    if (cmd === "repo" && sub === "agents") agents[rest[0].slice(1)] = JSON.parse(rest[1]);
    return [];
  });
  const handle = { focus() {}, is_focused: () => false };
  const cx = { spawn(fn) { fn(this); }, notify() {}, focus_handle: () => handle };
  const d = new View(handle, cx);
  const draw = () => {
    herdr.actions = new Map();
    herdr.scrollers = [];
    herdr.text = [];
    if (View === Composition) d.agentsSection({}, false);
    else d.render();
    return herdr.text.join("\n");
  };
  const flush = () => new Promise(resolve => setImmediate(resolve));
  await flush();
  assert.deepEqual(known, ["vps"]);
  assert.ok(!(d.agentsError || d.agents.error));
  return { d, ran, draw, async click(id, value = {}) {
    draw();
    assert.ok(herdr.actions.has(id), id);
    herdr.actions.get(id)(value, cx);
    await flush();
    return draw();
  } };
}

test("remote Task and Commit share a catalog, Reset restores both and Save agents sends only the changed profile", async () => {
  const task = { agent: "codex", model: "old", effort: "high" }, commit = { agent: "codex", model: "saved", effort: "ultra" };
  const { d, ran, draw, click } = await projectDialog(Composition, { task, commit }, () => ({ models: [{ id: "new", name: "New" }] }));
  assert.match(draw(), /Model ‘old’[\s\S]*Model ‘saved’/);
  assert.equal(herdr.actions.has("ws-agents-save"), false);
  assert.deepEqual(ran.filter(r => r.args[3] === "models").map(r => [r.on, ...r.args]), [
    ["vps", "-C", "/srv/shop", "agent", "models", "-agent", "codex", "-json"],
  ]);
  await click("ws-agents-task-claude");
  assert.deepEqual(d.agents.fields.task.profile, { agent: "claude" });
  assert.deepEqual(d.agents.fields.commit.profile, commit);
  await click("ws-agents-reset");
  assert.deepEqual(d.agents.fields.task.profile, task);
  assert.equal(herdr.actions.has("ws-agents-save"), false);
  await click("ws-agents-task-model-popup", true);
  d.agents.fields.task.search.set_value("partial");
  draw();
  assert.equal(herdr.actions.has("ws-agents-save"), false);
  d.agents.fields.task.search.set_value("");
  await click("ws-agents-task-model-option-new");
  assert.ok(!ran.some(r => r.args[3] === "agents"));
  await click("ws-agents-save");
  assert.deepEqual(d.agents.fields.commit.profile, commit);
  await click("ws-agents-commit-none");
  await click("ws-agents-save");
  assert.deepEqual(ran.filter(r => r.args[3] === "agents").map(r => [r.on, ...r.args]), [
    ["vps", "-C", "/srv/shop", "repo", "agents", "-task", '{"agent":"codex","model":"new"}'],
    ["vps", "-C", "/srv/shop", "repo", "agents", "-commit", "null"],
  ]);
});

test("New task scrolls the form with the selected agent's settings", async () => {
  const view = await projectDialog(NewTask, { task: { agent: "claude" } }, () => ({ models: [] }));
  view.draw();
  assert.ok(herdr.scrollers.includes("ws-task-body"));
});

test("remote New task, Task and Commit can set effort without pinning the agent default model", async () => {
  const task = { agent: "claude" }, commit = { agent: "claude" };
  const models = () => ({ models: [{ id: "haiku", resolved: "haiku-5", name: "Haiku", efforts: [{ id: "low" }] }],
    agentDefault: { model: "haiku-5", effort: "low" } });
  const view = await projectDialog(NewTask, { task }, models);
  assert.match(view.draw(), /Agent default · Haiku/);
  await view.click("ws-task-agent-effort-popup", true);
  await view.click("ws-task-agent-effort-option-low");
  assert.deepEqual(await view.d.argv(), ["-agent", "claude", "-effort", "low", "--", "claude"]);
  const { click, ran } = await projectDialog(Composition, { task, commit }, models);
  await click("ws-agents-task-refresh");
  assert.ok(!herdr.actions.has("ws-agents-save"));
  for (const role of ["task", "commit"]) {
    await click("ws-agents-" + role + "-effort-popup", true);
    await click("ws-agents-" + role + "-effort-option-low");
  }
  assert.ok(!ran.some(r => r.args[3] === "agents"));
  await click("ws-agents-save");
  const profile = '{"agent":"claude","effort":"low"}';
  assert.deepEqual(ran.filter(r => r.args[3] === "agents").map(r => [r.on, ...r.args]), [
    ["vps", "-C", "/srv/shop", "repo", "agents", "-task", profile, "-commit", profile],
  ]);
  for (const run of [...view.ran, ...ran].filter(r => r.args[3] === "models")) {
    assert.deepEqual([run.on, run.args[1]], ["vps", "/srv/shop"]);
  }
});

test("Pi offers login for an empty catalog and warns about a saved thinking level without changing it", async () => {
  const task = { agent: "pi", model: "other/plain", effort: "high" };
  const settings = await projectDialog(Composition, { task }, () => ({ models: [] }));
  assert.match(settings.draw(), /No models listed\. Sign in with \/login in Pi\./);
  await settings.click("ws-agents-commit-pi");
  assert.deepEqual(settings.d.agents.fields.commit.profile, { agent: "pi" });
  const { d, draw } = await projectDialog(NewTask, { task }, () =>
    ({ models: [{ id: task.model, name: "Plain", efforts: [{ id: "xhigh" }] }] }));
  assert.match(draw(), /Saved effort ‘high’ isn’t listed\. Kept until you change it\. Pi may use a different level\./);
  assert.deepEqual(await d.argv(), ["-agent", "pi", "-model", "other/plain", "-effort", "high", "--", "pi"]);
});

test("Task accepts a plain registered command and an unknown one, Commit accepts neither", async () => {
  const task = { agent: "nova" };
  const settings = await projectDialog(Composition, { task }, () => ({ models: [] }));
  const reason = agentSpecs().find(s => s.key === "nova").unavailable.commit;
  assert.ok(settings.draw().includes(reason));
  assert.ok(!settings.ran.some(r => r.args[3] === "models"));
  assert.ok(herdr.actions.has("ws-agents-task-nova") && herdr.actions.has("ws-agents-task-other"));
  assert.ok(!herdr.actions.has("ws-agents-commit-nova") && !herdr.actions.has("ws-agents-commit-other"));
  assert.ok(!(await settings.click("ws-agents-commit-claude")).includes(reason));
  assert.ok((await settings.click("ws-agents-commit-none")).includes(reason));
  const { d, click, ran } = await projectDialog(NewTask, { task }, () => assert.fail("no model query"));
  assert.deepEqual(await d.argv(), ["nova-cli"]);
  await click("ws-task-start-other");
  assert.deepEqual(await d.argv(), ["other"]);
  assert.ok(!ran.some(r => ["models", "argv"].includes(r.args[3])));
});

test("an agent without Task cannot be selected even as a saved default", async () => {
  const specs = agentSpecs(), nova = specs.find(s => s.key === "nova");
  nova.roles = ["bot"];
  nova.unavailable.task = "Choose another agent or Terminal for this task.";
  for (const View of [NewTask, Composition]) {
    const { d, draw } = await projectDialog(View, { task: { agent: "nova" } }, () => assert.fail("no model query"), specs);
    assert.ok(draw().includes(nova.unavailable.task));
    assert.ok(!herdr.actions.has(View === NewTask ? "ws-task-start-nova" : "ws-agents-task-nova"));
    if (View === NewTask) assert.equal(await d.argv(), null);
  }
});

test("New task restores the project profile after switching agents even when the SSH model query fails", async () => {
  const task = { agent: "codex", model: "custom", effort: "old" };
  const argv = ["-agent", "codex", "-model", "custom", "-effort", "old", "--", "codex"];
  const { d, ran, draw, click } = await projectDialog(NewTask, { task }, () => {
    throw new Error("Connection lost");
  });
  assert.match(draw(), /Couldn’t load models on vps\.[\s\S]*Connection lost/);
  assert.deepEqual(await d.argv(), argv);
  assert.match(await click("ws-task-start-other"), /Effort is managed by this agent\./);
  assert.deepEqual(await d.argv(), ["other"]);
  for (const key of ["terminal", "claude"]) {
    await click("ws-task-start-" + key);
    assert.deepEqual(await d.argv(), key === "terminal" ? null : ["claude"]);
    const text = await click("ws-task-start-codex");
    assert.deepEqual(d.fields.profile, task);
    assert.match(text, /the project's agent[\s\S]*custom[\s\S]*old/);
    assert.deepEqual(await d.argv(), argv);
  }
  assert.deepEqual(ran.filter(r => r.args[3] === "models").map(r => [r.on, ...r.args]), [
    ["vps", "-C", "/srv/shop", "agent", "models", "-agent", "codex", "-json"],
    ["vps", "-C", "/srv/shop", "agent", "models", "-agent", "claude", "-json"],
  ]);
});

test("commit messages come from the project's commit agent, its task agent, then the default one; else the text says what to choose", () => {
  const specs = agentSpecs(), claude = { agent: "claude" }, nova = { agent: "nova" };
  const problem = (agents, preferred = null, known = null) => commitProblem({ agents, specs, known }, preferred);
  for (const ok of [problem({ commit: claude }), problem({ task: claude }), problem({}, "codex"), problem({ commit: claude, task: nova }, "nova"),
    problem({}, "codex", [{ key: "codex", installed: true }])]) assert.equal(ok, "");
  const where = /Choose one in “ws: Repositories…” → Agents → Commit messages\.$/;
  for (const none of [problem({}), problem({}, "codex", [{ key: "codex", installed: false }])]) {
    assert.match(none, /^No agent writes commit messages yet\./);
    assert.match(none, where);
  }
  for (const [text, name] of [[problem({ task: nova }, "claude"), "Nova"], [problem({}, "nova"), "Nova"], [problem({}, "other"), "other"]]) {
    assert.ok(text.startsWith(name + " can’t write commit messages."), text);
    assert.match(text, where);
  }
});

// spaceDialog is New space on vps; init answers ws init -dry-run, agents are the profiles .ws.json has.
function spaceDialog({ init, agents = {}, props = {}, preferred = null, fail = "" }) {
  const root = "/srv/shop", specs = agentSpecs();
  herdr.known = async () => specs.map((s) => ({ ...s, installed: true }));
  const ran = fakeExec(([, , cmd, sub]) => {
    if (cmd === fail) throw new Error("Connection lost");
    if (cmd === "init" && sub === "-dry-run") return init;
    if (cmd === "agent") return sub === "ls" ? specs : { models: [{ id: "haiku", name: "Haiku" }] };
    return { root, agents };
  });
  herdr.shared["agents.default"] = preferred;
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.props = { dir: root, machine: "vps", overlay: "9", ...props };
  herdr.ran = [];
  herdr.closed = [];
  const handle = { focus() {}, is_focused: () => false };
  const cx = { spawn(fn) { fn(this); }, notify() {}, focus_handle: () => handle };
  const d = new NewSpace(handle);
  const draw = () => { herdr.actions = new Map(); herdr.tips = new Map(); d.render(); };
  const settle = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); draw(); };
  return { d, cx, ran, settle, opened: () => herdr.ran.filter((r) => r.name === "space.new").map((r) => r.args.folder),
    async click(id) { draw(); assert.ok(herdr.actions.has(id), id); herdr.actions.get(id)({}, cx); await settle(); } };
}
const MONO = { kind: "repo", dir: "/srv/shop", mono: { name: "shop", url: "", copy: [] } };
const PROJECT = { kind: "project", dir: "/srv/shop", root: "/srv/shop", project: "shop" };

test("a new project asks for its agents before its space opens; Save waits for a choice and says so", async () => {
  const s = spaceDialog({ init: MONO, preferred: "claude" });
  await s.click("ws-space-next");
  await s.click("ws-space-make");
  assert.equal(s.d.step, "agents");
  assert.deepEqual(s.opened(), []);
  assert.ok(!herdr.actions.has("ws-space-agents-save"));
  assert.equal(herdr.tips.get("ws-space-agents-save"), "Choose an agent above, or press Skip");
  await s.click("ws-agents-commit-claude");
  s.d.agents.fields.commit.choose("model", "haiku", s.cx);
  await s.click("ws-space-agents-save");
  assert.deepEqual(s.ran.filter((r) => r.args[3] === "agents").map((r) => [r.on, ...r.args]), [
    ["vps", "-C", "/srv/shop", "repo", "agents", "-commit", '{"agent":"claude","model":"haiku"}'],
  ]);
  assert.deepEqual(s.opened(), ["/srv/shop"]);
  assert.deepEqual(herdr.closed, ["9"]);
});

test("Skip opens the new project's space without agents; a space already there only closes the dialog", async () => {
  for (const [props, opened] of [[{}, ["/srv/shop"]], [{ create: false }, []]]) {
    const s = spaceDialog({ init: MONO, props });
    await s.click("ws-space-next");
    await s.click("ws-space-make");
    await s.click("ws-space-agents-skip");
    assert.deepEqual(s.opened(), opened);
    assert.deepEqual(herdr.closed, ["9"]);
    assert.ok(!s.ran.some((r) => r.args[3] === "agents"));
  }
});

test("an existing project asks for agents only when none can write commit messages", async () => {
  for (const [options, asks] of /** @type {[any, boolean][]} */ ([[{}, true], [{ agents: { task: { agent: "nova" } } }, true],
    [{ agents: { commit: { agent: "claude" } } }, false], [{ preferred: "claude" }, false], [{ fail: "repo" }, false]])) {
    const s = spaceDialog({ init: PROJECT, ...options });
    await s.click("ws-space-next");
    assert.equal(s.d.step, asks ? "agents" : "folder", JSON.stringify(options));
    assert.deepEqual(s.opened(), asks ? [] : ["/srv/shop"], JSON.stringify(options));
  }
});

test("✦ Generate is off until an agent can write commit messages, and its tooltip says what to do", async () => {
  const { Drafts } = await import("./drafts.js");
  const { InputState } = await import("gpui-base");
  const drafts = new Drafts(Object.fromEntries(["commit", "tagName", "tagMessage", "origin"].map((n) => [n, InputState.new()])));
  herdr.shared = {};
  let agents = {}, broken = false;
  const asked = [];
  const cx = { spawn(fn) { fn(this); }, notify() {} };
  const nav = new Nav({ dir: "/shop", machine: null, inTask: false, drafts, close() {}, call: async () => ({ ok: true }), ws: async (args) => {
    asked.push(args[0]);
    if (args[0] === "changes") return { files: [{ path: "a.js", index: "M", worktree: "" }], branch: "main" };
    if (broken && args[0] === "repo") throw new Error("boom");
    if (args[0] === "message") return { message: "Add a", profile: agents.commit };
    return args[0] === "repo" ? { agents } : agentSpecs();
  } }, Nav.repo("api", false), cx);
  const draw = async () => {
    for (let i = 0; i < 2; i++) {
      herdr.actions = new Map();
      herdr.tips = new Map();
      nav.render(cx);
      if (!i) for (let j = 0; j < 5; j++) await new Promise((r) => setImmediate(r));
    }
    return { on: herdr.actions.has("ws-commit-generate"), tip: herdr.tips.get("ws-commit-generate") };
  };
  let g = await draw();
  assert.equal(g.on, false);
  assert.match(g.tip, /^No agent writes commit messages yet\. Choose one in “ws: Repositories…”/);
  const reads = () => asked.filter((a) => a === "repo").length;
  await draw();
  assert.equal(reads(), 1, "asked once, not on every redraw");
  // A dialog saved the project's agents: the button follows without ↻.
  agents = { commit: { agent: "claude" } };
  herdr.shared["ws.compose.at"] = 1;
  g = await draw();
  assert.equal(g.on, true);
  herdr.actions.get("ws-commit-generate")({}, cx);
  await draw();
  assert.equal(nav.inputs.commit.value(), "Add a");
  broken = true;
  herdr.shared["ws.compose.at"] = 2;
  g = await draw();
  assert.equal(g.on, false);
  assert.match(g.tip, /boom\. Press ↻ to try again\.$/);
  broken = false;
  herdr.actions.get("ws-reload")({}, cx);
  assert.equal((await draw()).on, true);
});

test("a new space goes to another machine Herdr reaches, and Browse… lists that machine's folders", async () => {
  herdr.machines = [{ name: null, layout: "ready" }, { name: "vps", layout: "ready" }, { name: "old", layout: "unavailable" }];
  herdr.props = { dir: "/Users/me/Work" };
  const dialog = new NewSpace({ focus() {} });
  assert.deepEqual(dialog.reachable(), [null, "vps"], "a machine Herdr cannot reach is not offered");
  const f = fakeCx();
  cxRef.cx = f.cx;
  dialog.pick("vps", f.cx);
  assert.equal(dialog.folder.value(), "~", "another machine's folders start at its home");
  const listing = { dir: "/home/me", parent: "/home", folders: [{ name: "shop", git: false, ws: true }], limited: false };
  const ran = [];
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    ran.push({ on: options.on ?? null, args });
    return { code: 0, stdout: JSON.stringify(listing), stderr: "" };
  };
  await dialog.browse(f.cx);
  await f.done();
  assert.deepEqual(ran, [{ on: "vps", args: ["fs", "ls", "--", "~"] }]);
  assert.equal(dialog.folder.value(), "/home/me", "the folder becomes the machine's absolute one");
  assert.deepEqual(dialog.listing.folders.map((x) => x.name), ["shop"]);
});

test("a folder opened without ws on another machine is made absolute there first", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.props = { dir: "~/shop", machine: "vps" };
  herdr.ran = [];
  const dialog = new NewSpace({ focus() {} });
  const ran = [];
  herdr.exec = async (cmd, argv, options = {}) => {
    ran.push({ cmd, argv, on: options.on ?? null });
    return { code: 0, stdout: "/home/me/shop\n", stderr: "" };
  };
  const f = fakeCx();
  cxRef.cx = f.cx;
  dialog.openPlain(f.cx);
  await f.done();
  assert.equal(ran.length, 1);
  assert.equal(ran[0].on, "vps");
  assert.deepEqual(ran[0].argv.slice(-1), ["shop"], "~/ counts from the machine's home, where exec starts");
  assert.deepEqual(herdr.ran.find((r) => r.name === "space.new")?.args, { name: "shop", folder: "/home/me/shop", machine: "vps" });
});

test("a listing that comes after the path was typed over keeps the typed path; one after another machine was picked does not land", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }, { name: "box", layout: "ready" }];
  herdr.props = { dir: "~", machine: "vps" };
  const dialog = new NewSpace({ focus() {} });
  let answer;
  herdr.exec = (_cmd, argv) => {
    if (argv.includes("version")) return Promise.resolve({ code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" });
    return new Promise((resolve) => { answer = resolve; });
  };
  const f = fakeCx();
  cxRef.cx = f.cx;
  dialog.list("~", f.cx);
  await new Promise((r) => setImmediate(r));
  dialog.folder.set_value("/srv/typed");
  answer({ code: 0, stdout: JSON.stringify({ dir: "/home/me", parent: "/home", folders: [], limited: false }), stderr: "" });
  await f.done();
  assert.equal(dialog.folder.value(), "/srv/typed", "the typed path stays");
  dialog.list("~", f.cx);
  await new Promise((r) => setImmediate(r));
  dialog.pick("box", f.cx);
  answer({ code: 1, stdout: "", stderr: "herdr-tools: vps: boom\n" });
  await f.done();
  assert.equal(dialog.error, null, "vps's failure does not show once box is picked");
  assert.equal(dialog.listingBusy, false);
});

test("Repos reserves its measured width plus a 4px gap before Bots", () => {
  const button = Object.create(WsGit.prototype);
  herdr.ran = [];
  button.fitBlock(71.5);
  button.fitBlock(80);
  assert.deepEqual(herdr.ran, [
    { name: "layout.resize", args: { id: "ws-button", px: 76 } },
    { name: "layout.resize", args: { id: "ws-button", px: 84 } },
  ]);
});

test("the Repos block starts at 76px before measurement", () => {
  const layout = JSON.parse(readFileSync(new URL("../../layouts/herdr-ws.json", import.meta.url), "utf8"));
  assert.equal(findNode(layout, "ws-button").size.px, 76);
});

// reposPanel is the Repos panel with its runs held back until the test answers them.
function reposPanel() {
  const panel = Object.create(WsGit.prototype);
  const tasks = [], runs = [];
  const cx = { spawn: (fn) => { const p = fn(cx); tasks.push(p); return p; }, notify() {}, timer: { every() {} } };
  herdr.shared = {};
  herdr.notes = [];
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.exec = (_cmd, argv, options = {}) => {
    if (argv.includes("version")) return Promise.resolve({ code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" });
    return new Promise((resolve) => runs.push({ on: options.on ?? null, args: argv.slice(argv.indexOf("-C")), answer: (stdout, code = 0) => resolve({ code, stdout, stderr: "" }) }));
  };
  const settle = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };
  const at = (machine, folder) => {
    herdr.spaces = [{ id: machine ?? "here", machine, folder, tabs: [], active: true }];
    herdr.focused = { space: machine ?? "here", pane: "p", terminal: "t", cwd: folder, machine };
    panel.renderPanel(cx);
  };
  panel.initPanel(cx);
  return { panel, cx, runs, settle, at };
}
const report = (dir, repos = []) => JSON.stringify({ dir, project: "shop", task: "", repos });

test("Repos shows incoming commits from the upstream and a distinct base after Fetch", async () => {
  const { panel, cx, runs, settle, at } = reposPanel();
  at("vps", "/shop");
  await settle();
  runs[0].answer(report("/shop"));
  await settle();
  panel.op("fetch", cx);
  await settle();
  runs[1].answer("api: fetched\n");
  await settle();
  const base = "origin/main", upstream = "origin/fix";
  runs[2].answer(report("/shop", [
    { repo: "api", base, upstream, behind: 2, base_behind: 0 },
    { repo: "web", base, upstream, behind: 1, base_behind: 3 },
    { repo: "app", base, upstream: base, behind: 4, base_behind: 4 },
    { repo: "lib", base, base_behind: 5 },
  ]));
  await settle();
  herdr.text = [];
  herdr.tips = new Map();
  at("vps", "/shop");
  assert.deepEqual(herdr.text.filter((s) => s.includes("↓")), ["↓2", "↓1", "base ↓3", "↓4", "base ↓5"]);
  assert.match(herdr.tips.get("ws-badge-↓2"), /origin\/fix/);
  assert.match(herdr.tips.get("ws-badge-base ↓3"), /origin\/main/);
  herdr.focused = null;
});

test("Fetch refreshes Incoming opened while it runs, even without a disk notification", async () => {
  for (const machine of [null, "vps"]) {
    const { panel, cx, runs, settle, at } = reposPanel();
    at(machine, "/shop");
    await settle();
    runs[0].answer(report("/shop"));
    await settle();
    panel.op("fetch", cx);
    await settle();
    const history = { ...Nav.log(false), range: "incoming" };
    panel.openNav(history, cx);
    await settle();
    runs[2].answer('{"commits":[]}');
    await settle();
    assert.deepEqual(history.data.commits, []);
    if (!machine) panel.diskChanged(["/shop/api/.git/refs/remotes/origin/fix"], cx);
    runs[1].answer("api: fetched\n");
    await settle();
    assert.deepEqual(runs[3].args, runs[2].args);
    runs[3].answer('{"commits":[{"hash":"abc"}]}');
    await settle();
    assert.deepEqual(history.data.commits, [{ hash: "abc" }]);
    herdr.focused = null;
  }
});

test("a move to another machine drops the last place's report at once: no Push goes to the place left", async () => {
  const { panel, cx, runs, settle, at } = reposPanel();
  at(null, "/shop");
  await settle();
  runs[0].answer(report("/shop"));
  await settle();
  assert.equal(panel.report.dir, "/shop");
  at("vps", "/shop");
  assert.equal(panel.report, null);
  panel.op("push", cx);
  await settle();
  assert.deepEqual(runs.map((r) => [r.on, r.args.slice(2).join(" ")]), [[null, "status --json"], ["vps", "status --json"]], "nothing is pushed while the new place loads");
  // History asked for meanwhile waits for that report, and is the machine's.
  herdr.shared["ws-git.history"] = { repo: null, at: 1 };
  at("vps", "/shop");
  assert.equal(panel.nav, null);
  runs[1].answer(report("/shop"));
  await settle();
  at("vps", "/shop");
  assert.equal(panel.nav.machine, "vps");
  await settle();
  assert.ok(runs.length > 2 && runs.slice(2).every((r) => r.on === "vps"), "its screens ask that machine");
  herdr.focused = null;
});

test("a status that comes after the move does not land on the same path of another machine", async () => {
  const { panel, runs, settle, at } = reposPanel();
  at(null, "/shop");
  await settle();
  at("vps", "/shop");
  await settle();
  runs[0].answer(report("/shop"));
  await settle();
  assert.equal(panel.report, null);
  runs[1].answer(report("/shop"));
  await settle();
  assert.equal(panel.report.dir, "/shop");
  herdr.focused = null;
});

test("a run that waited for a locked key opens the passphrase dialog, and runs again once it is unlocked", async () => {
  const { panel, cx, runs, settle, at } = reposPanel();
  at("vps", "/shop");
  await settle();
  runs[0].answer(report("/shop"));
  await settle();
  herdr.overlays = [];
  panel.op("pull", cx);
  await settle();
  runs[1].answer("api: error: git pull (in /shop/api): the SSH key /home/me/.ssh/id_rsa was not unlocked within 10s: its agent asks\n", 1);
  await settle();
  assert.equal(herdr.overlays.length, 1);
  assert.equal(herdr.overlays[0].height, undefined);
  assert.deepEqual(herdr.overlays[0].props, { view: "unlock", machine: "vps", key: "/home/me/.ssh/id_rsa", again: { dir: "/shop", op: "pull" } });
  runs[2].answer(report("/shop"));
  await settle();
  const pulls = () => runs.filter((r) => r.args.includes("pull")).length;
  // A key of another machine or project: not this panel's run.
  herdr.shared["ws-git.unlocked"] = { machine: "box", again: { dir: "/shop", op: "pull" }, at: 1 };
  at("vps", "/shop");
  herdr.shared["ws-git.unlocked"] = { machine: "vps", again: null, at: 2 };
  at("vps", "/shop");
  await settle();
  assert.equal(pulls(), 1);
  herdr.shared["ws-git.unlocked"] = { machine: "vps", again: { dir: "/shop", op: "pull" }, at: 3 };
  at("vps", "/shop");
  at("vps", "/shop");
  await settle();
  assert.equal(pulls(), 2, "once");
  herdr.focused = null;
});

test("the passphrase goes to herdr-tools through one local connection, and is in no argument, shared state or message", async () => {
  const { createServer } = await import("node:net");
  const { UnlockKey } = await import("./unlock.js");
  const answers = [{ ok: false, error: "the passphrase is wrong: неверно" }, { ok: true }];
  const got = [];
  const server = createServer((socket) => {
    let text = "";
    socket.on("data", (d) => {
      text += d;
      if (text.split("\n").length < 3) return;
      got.push(text);
      socket.end(JSON.stringify(answers[got.length - 1]) + "\n");
    });
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", () => r()));
  const ran = fakeExec();
  const exec = herdr.exec;
  herdr.exec = async (cmd, argv, options) => {
    const r = await exec(cmd, argv, options);
    return argv.includes("unlock") ? { ...r, stdout: JSON.stringify({ port: /** @type {any} */ (server.address()).port, token: "TOKEN" }) } : r;
  };
  herdr.closed = [];
  herdr.props = { machine: "vps", key: "/home/me/.ssh/id_rsa", again: { dir: "/shop", op: "pull" }, overlay: "7" };
  const dialog = new UnlockKey({});
  assert.equal(/** @type {any} */ (dialog.input).masked, true);
  const f = fakeCx();
  cxRef.cx = f.cx;
  dialog.submit(f.cx); // nothing typed
  assert.equal(dialog.busy, false);
  for (const secret of ["wrong пароль", "right пароль"]) {
    dialog.input.set_value(secret);
    dialog.submit(f.cx);
    assert.equal(dialog.input.value(), "", "the field is empty at once");
    await f.done();
    if (secret.startsWith("wrong")) {
      assert.equal(dialog.error, "the passphrase is wrong: неверно");
      assert.deepEqual(herdr.closed, [], "it asks again");
    }
  }
  server.close();
  assert.deepEqual(got, ["TOKEN\nwrong пароль\n", "TOKEN\nright пароль\n"]);
  assert.deepEqual(herdr.closed, ["7"]);
  assert.deepEqual(ran.map((r) => [r.on, r.args]), [[null, ["unlock", "-on", "vps", "/home/me/.ssh/id_rsa"]], [null, ["unlock", "-on", "vps", "/home/me/.ssh/id_rsa"]]]);
  const { at, ...unlocked } = herdr.shared["ws-git.unlocked"];
  assert.ok(at);
  assert.deepEqual(unlocked, { machine: "vps", again: { dir: "/shop", op: "pull" } });
  assert.doesNotMatch(JSON.stringify([herdr.shared, herdr.notes, herdr.overlays, ran]), /пароль/);
  herdr.props = {};
});

test("what a push left behind prints is not the next place's; its failure is still said", async () => {
  const { panel, cx, runs, settle, at } = reposPanel();
  at("vps", "/shop");
  await settle();
  runs[0].answer(report("/shop"));
  await settle();
  panel.op("push", cx);
  await settle();
  at(null, "/shop");
  runs[1].answer("api: error: rejected\n", 1);
  await settle();
  assert.deepEqual(panel.output, []);
  assert.equal(herdr.notes.length, 1);
  assert.equal(herdr.notes[0].title, "ws push in vps:/shop");
  assert.match(herdr.notes[0].body, /api: error: rejected/);
  herdr.focused = null;
});

test("the texts typed for a repository stay with it: another machine's, project's or repository's fields have their own", async () => {
  const { Drafts } = await import("./drafts.js");
  const { InputState } = await import("gpui-base");
  const names = ["commit", "tagName", "tagMessage", "origin"];
  const drafts = new Drafts(Object.fromEntries(names.map((n) => [n, InputState.new()])));
  const cx = { spawn() {}, notify() {} };
  const open = (machine, dir, repo) => new Nav({ dir, machine, inTask: false, drafts, ws: async () => ({}), call: async () => ({ ok: true }), close() {} }, Nav.repo(repo, false), cx);
  const here = open(null, "/shop", "api");
  here.inputs.commit.set_value("local message");
  here.inputs.tagName.set_value("v1");
  for (const [machine, dir, repo] of [["vps", "/shop", "api"], [null, "/other", "api"], [null, "/shop", "web"]]) {
    const nav = open(machine, dir, repo);
    assert.deepEqual(names.map((n) => nav.inputs[n].value()), ["", "", "", ""], `${machine} ${dir} ${repo}`);
    nav.inputs.commit.set_value(`for ${repo} of ${dir} on ${machine}`);
  }
  // What ends after the panel moved on lands in its own repository's text.
  here.draft("api").set("commit", "written by the agent");
  assert.equal(drafts.inputs.commit.value(), "for web of /shop on null");
  const back = open(null, "/shop", "api");
  assert.equal(back.inputs.commit.value(), "written by the agent");
  assert.equal(back.inputs.tagName.value(), "v1");
  // From the log of all repositories a commit's screen shows its repository's texts.
  const log = new Nav({ dir: "/shop", machine: "vps", inTask: false, drafts, ws: async () => ({}), call: async () => ({ ok: true }), close() {} }, Nav.log(false), cx);
  log.push({ kind: "commit", repo: "api", hash: "abc" }, cx);
  assert.equal(log.inputs.commit.value(), "for api of /shop on vps");
  // Back from a screen of another repository: the one shown has its own again.
  log.stack = [Nav.repo("web", false)];
  log.push({ kind: "commit", repo: "api", hash: "abc" }, cx);
  log.back(cx);
  assert.equal(log.inputs.commit.value(), "");
});
