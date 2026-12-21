import "../../tools/fakes/hooks.mjs";
import { beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API, PINNED } from "./tools.js";

const { Sessions, opening } = await import("./sessions.js");

const cx = { notify() {}, spawn(fn) { cx.last = fn(this); } };
const session = { agent: "claude", id: "s1", title: "Fix it", folder: "/w/app", state: "closed", machine: null, updated_at: "2026-12-17T10:00:00Z" };

beforeEach(() => {
  Object.assign(herdr, { ran: [], calls: [], machines: [], spaces: [
    { id: "a", folder: "/w", machine: null, active: true }, { id: "b", folder: "/w/app", machine: null }, { id: "v", folder: "/w/app", machine: "vps" }] });
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2), args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "1.0.0", api: API }), stderr: "" };
    const on = options.on ?? null;
    herdr.calls.push([on, ...args]);
    return { code: 0, stderr: "", stdout: JSON.stringify(herdr.answer(on, args)) };
  };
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
