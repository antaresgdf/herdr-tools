import "../../tools/fakes/hooks.mjs";
import { beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API, PINNED } from "./tools.js";

const { Sessions, opening } = await import("./sessions.js");

const cx = { notify() {}, spawn(fn) { cx.last = fn(this); } };
const session = { agent: "claude", id: "s1", title: "Fix it", folder: "/w/app", state: "closed", machine: null, updated_at: "2026-12-17T10:00:00Z" };

beforeEach(() => {
  Object.assign(herdr, { ran: [], calls: [], machines: [], panes: [], shared: {}, readTextFile: null, spaces: [
    { id: "a", folder: "/w", machine: null, active: true }, { id: "b", folder: "/w/app", machine: null }, { id: "v", folder: "/w/app", machine: "vps" }] });
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2), args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "1.0.0", api: API }), stderr: "" };
    const on = options.on ?? null;
    herdr.calls.push([on, ...args]);
    return { code: 0, stderr: "", stdout: JSON.stringify(herdr.answer(on, args)) };
  };
});

const project = { id: "P", project: "/w/app", chats: [
  { id: "s1", title: "Build", agent: "codex", at: "2026-12-18T10:00:00Z" },
  { id: "unused", title: "", agent: "claude", at: "2026-12-19T10:00:00Z" },
] };

test("project chats and local and remote terminals share one page ordered by activity", async () => {
  herdr.readTextFile = async () => JSON.stringify({ bots: [project, { id: "B", chats: [{ ...project.chats[0], id: "home" }] }] });
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.answer = (on) => ({ sessions: on ? [{ ...session, updated_at: "2026-12-20T10:00:00Z" }]
    : Array.from({ length: 49 }, (_, i) => ({ ...session, id: "s" + (i + 1) })) });
  const page = new Sessions();
  page.load(cx);
  await cx.last;
  const { rows, more } = page.page();
  assert.equal(rows.length, 50);
  assert.equal(more, true);
  assert.deepEqual(rows.slice(0, 3).map(s => [s.machine, s.title, s.id]),
    [["vps", "Fix it", "s1"], [null, "Build", "s1"], [null, "Fix it", "s1"]]);
  assert.equal(rows[1].state, "closed");
  page.limit += 50;
  page.load(cx);
  await cx.last;
  assert.equal(page.page().rows.length, 51);
  assert.equal(page.page().more, false);
  assert.ok(herdr.calls.some(c => c.join(" ") === "vps sessions list -limit 100"));
  const count = herdr.calls.length;
  page.open(cx, rows[1]);
  assert.equal(herdr.ran[0].name, "herdr-bots.chat_P_s1");
  herdr.shared["bots.projects"] = { pane: { conversation: "s1", agent: "codex" } };
  herdr.panes = [{ mod: "herdr-bots", tab: "t", pane: "pane" }];
  herdr.spaces = [{ id: "b", tabs: [{ id: "t" }] }];
  assert.equal(page.page().rows[1].state, "open");
  page.open(cx, rows[1]);
  assert.deepEqual(herdr.ran.slice(1).map(r => r.name), ["space.select", "tab.select", "pane.focus"]);
  assert.equal(herdr.calls.length, count, "neither action runs a terminal CLI");
});

test("a capped snapshot loads the full chat list only for local projects", async () => {
  herdr.readTextFile = async () => JSON.stringify({ bots: [{ id: "B" }, { ...project, chats: [] }], more: true });
  herdr.answer = (_on, args) => args[0] === "chats" ? { conversations: project.chats } : { sessions: [] };
  const page = new Sessions();
  page.load(cx);
  await cx.last;
  assert.deepEqual(herdr.calls.filter(c => c[1] === "chats"), [[null, "chats", "-json", "-bot", "P"]]);
  assert.deepEqual(page.page().rows.map(s => s.title), ["Build"]);
});

test("a broken chat snapshot leaves terminal sessions available", async () => {
  herdr.readTextFile = async () => "{";
  herdr.answer = () => ({ sessions: [session] });
  const page = new Sessions();
  page.load(cx);
  await cx.last;
  assert.deepEqual(page.projects.problems, ["Cannot read project chats."]);
  assert.deepEqual(page.page().rows, [session]);
});

test("a failed project leaves the other projects available across pages", async () => {
  herdr.readTextFile = async () => JSON.stringify({ bots: [{ ...project, id: "bad", project: "/gone" }, project], more: true });
  const conversations = Array.from({ length: 55 }, (_, i) => ({ ...project.chats[0], id: "c" + i }));
  herdr.answer = (_on, args) => {
    if (args.at(-1) === "bad") throw new Error("missing");
    return args[0] === "chats" ? { conversations } : { sessions: [] };
  };
  const page = new Sessions();
  page.load(cx);
  await cx.last;
  assert.deepEqual(page.projects.problems, ["Cannot read chats in /gone"]);
  assert.equal(page.page().rows.length, 50);
  assert.equal(page.page().more, true);
  page.limit += 50;
  page.load(cx);
  await cx.last;
  assert.equal(page.page().rows.length, 55);
  assert.equal(page.page().more, false);
});

test("an open session is shown, a closed one goes on in its folder, an uncertain one opens as a copy", () => {
  assert.deepEqual(opening({ ...session, state: "open", terminal: "t1" }).command, ["agent.focus", { terminal: "t1" }]);
  assert.deepEqual(opening({ ...session, state: "open", terminal: "t1", machine: "vps" }).command, ["agent.focus", { terminal: "vps/t1" }]);
  assert.deepEqual(opening(session), { label: "Continue", command: ["tab.new", { space: "b", folder: "/w/app", argv: ["claude", "--resume", "s1"] }] });
  assert.deepEqual(opening({ ...session, machine: "vps", state: "maybe" }).command,
    ["tab.new", { space: "v", folder: "/w/app", argv: ["claude", "--resume", "s1", "--fork-session"] }]);
  const codex = { ...session, agent: "codex", folder: "/w/new" };
  assert.deepEqual(opening(codex).command, ["space.new", { folder: "/w/new", machine: "", argv: ["codex", "resume", "s1"] }]);
  assert.deepEqual(opening({ ...codex, state: "maybe" }).command[1].argv, ["codex", "fork", "s1"]);
  assert.equal(opening({ ...session, missing: true }).command, null);
});

test("a click looks again: a session opened meanwhile is shown, one that became uncertain waits for a second click", async () => {
  const page = new Sessions();
  let state = { state: "open", terminal: "t9" };
  herdr.answer = () => ({ sessions: [{ ...session, ...state }], hooks: [], more: false, problems: [] });
  page.places = [{ machine: null, sessions: [session] }];
  page.open(cx, session);
  await cx.last;
  assert.deepEqual(herdr.ran, [{ name: "agent.focus", args: { terminal: "t9" } }]);
  state = { state: "maybe" };
  page.open(cx, session);
  await cx.last;
  assert.equal(herdr.ran.length, 1);
  assert.match(page.error, /changed meanwhile/);
  const fresh = { ...page.places[0].sessions[0], machine: null };
  page.open(cx, fresh);
  await cx.last;
  assert.deepEqual(herdr.ran[1].args.argv, ["claude", "--resume", "s1", "--fork-session"]);
});

test("a failed hook change keeps its error and the previous switch state", async () => {
  const page = new Sessions();
  const hook = { agent: "codex", on: false };
  page.places = [{ machine: null, sessions: [], hooks: [hook] }];
  const exec = herdr.exec;
  herdr.exec = async (cmd, argv, options) => argv.includes("hook")
    ? { code: 1, stdout: "", stderr: "herdr-agents: Codex did not trust the hook" } : exec(cmd, argv, options);
  page.hook(cx, null, hook, true);
  await cx.last;
  assert.equal(page.error, "Codex did not trust the hook");
  assert.equal(page.places[0].hooks[0].on, false);
});

test("one machine's failure leaves the other sessions, the hook is set on its machine", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  herdr.answer = (on) => on ? "broken" : { sessions: [session], hooks: [], more: false, problems: [] };
  const exec = herdr.exec;
  herdr.exec = async (cmd, argv, options = {}) => options.on && argv.includes("sessions") && argv.includes("list")
    ? { code: 1, stdout: "", stderr: "herdr-agents: no hc" } : exec(cmd, argv, options);
  const page = new Sessions();
  page.load(cx);
  await cx.last;
  assert.deepEqual(page.places.map((p) => p.error ?? p.sessions.length), [1, "no hc"]);
  page.hook(cx, "vps", { agent: "codex" }, true);
  await cx.last;
  assert.ok(herdr.calls.some((c) => c.join(" ") === "vps sessions hook -agent codex on"));
});
