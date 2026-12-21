// The dialog that brings a machine up to this computer: what it chooses, the
// order it updates in, where it stops, and what it records for the sidebar.
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API } from "./tools.js";
import { KEYS } from "./contracts.js";
const { UpdateMachine, doctorFailures, firstChoice, stepsOf } = await import("./update.js");

const core = { part: "core", name: "Herdr core", here: "0.1.23", there: "0.1.22", state: "behind", update: true };
const tools = { part: "tools", name: "herdr-tools", here: "0.11.0", there: "0.10.0", state: "behind", update: true };
const mods = { part: "mods", name: "Mods", here: "0.11.0", there: "0.11.0", state: "current", update: false };
const codex = { part: "codex", name: "Codex", there: "0.143.0", state: "behind", update: true, detail: "its help lacks --no-daemon" };
const report = (...parts) => ({ machine: "box", parts });

test("herdr-tools' own parts are chosen at first; an agent is the person's choice", () => {
  assert.deepEqual([...firstChoice(report(core, tools, mods, codex))], ["core", "tools"]);
  assert.deepEqual(stepsOf(report(core, tools, mods, codex), new Set(["codex", "core", "mods"])), ["core", "codex"]);
});

test("doctor's failures are what it found wrong", () => {
  const out = JSON.stringify([{ name: "PATH", ok: true, detail: "" }, { name: "agent codex", ok: false, detail: "lacks --no-daemon" }]);
  assert.deepEqual(doctorFailures(out), ["agent codex: lacks --no-daemon"]);
});

// open runs the dialog over a herdr-tools that answers with answer(args).
async function open(answer) {
  const ran = [], tasks = [];
  Object.assign(herdr, { props: { machine: "box", overlay: "3" }, closed: [], notes: [], shared: {}, ran: [] });
  herdr.exec = async (_cmd, args) => {
    const rest = args.slice(3);
    if (rest[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "x", api: API }), stderr: "" };
    ran.push(rest.join(" "));
    return answer(rest);
  };
  const cx = { notify() {}, spawn: (fn) => { tasks.push(fn(cx)); } };
  const done = async () => { while (tasks.length) await tasks.shift(); };
  const dialog = new UpdateMachine({}, cx);
  await done();
  return { dialog, cx, done, ran };
}

const ok = (stdout = "") => ({ code: 0, stdout, stderr: "" });
const fail = (text) => ({ code: 1, stdout: "", stderr: `herdr-tools: ${text}\n` });

test("Update runs the chosen steps in order, then checks again and runs doctor there", async () => {
  let checks = 0;
  const { dialog, cx, done, ran } = await open((args) => {
    if (args[1] === "-check") return ok(JSON.stringify(++checks === 1 ? report(core, tools, mods, codex) : report({ ...core, there: "0.1.23", state: "current", update: false })));
    if (args[0] === "doctor") return { code: 1, stdout: JSON.stringify([{ name: "PATH", ok: false, detail: "no ~/.local/bin" }]), stderr: "" };
    return ok(`${args.at(-1)} updated\n`);
  });
  assert.deepEqual([...dialog.chosen], ["core", "tools"]);
  assert.deepEqual(herdr.shared[KEYS.machineUpdates].box.report, report(core, tools, mods, codex));
  dialog.update(cx);
  await done();
  assert.deepEqual(ran, [
    "update -check -on box",
    "update -on box -step core",
    "update -on box -step tools",
    "update -check -on box",
    "doctor -on box -json",
  ]);
  assert.deepEqual(dialog.steps, { core: { state: "done", text: "core updated" }, tools: { state: "done", text: "tools updated" } });
  assert.deepEqual(dialog.doctor, ["PATH: no ~/.local/bin"]);
  assert.equal(herdr.shared[KEYS.machineUpdates].box.core, "0.1.23");
  assert.equal(dialog.busy, "");
});

test("Update stops at the first step that fails, and says why", async () => {
  const { dialog, cx, done, ran } = await open((args) => {
    if (args[1] === "-check") return ok(JSON.stringify(report(core, tools)));
    return args.at(-1) === "core" ? fail("box did not come back with hc 0.1.23") : ok();
  });
  dialog.update(cx);
  await done();
  assert.deepEqual(ran, ["update -check -on box", "update -on box -step core", "update -check -on box"]);
  assert.deepEqual(dialog.steps, { core: { state: "failed", text: "box did not come back with hc 0.1.23" } });
  assert.equal(dialog.doctor, null);
});

test("retry skips completed steps even when the comparison after a partial update fails", async () => {
  let checks = 0;
  const { dialog, cx, done, ran } = await open((args) => {
    if (args[1] === "-check") {
      checks++;
      if (checks === 2) return fail("machine offline");
      return ok(JSON.stringify(checks === 1 ? report(core, tools) : report({ ...core, update: false }, { ...tools, update: false })));
    }
    if (args[0] === "doctor") return ok("[]");
    return args.at(-1) === "tools" && checks === 1 ? fail("upload failed") : ok();
  });
  dialog.update(cx);
  await done();
  assert.deepEqual(dialog.steps.tools, { state: "failed", text: "upload failed" });
  assert.equal(dialog.error, "machine offline");
  assert.deepEqual([...dialog.chosen], ["tools"]);
  dialog.update(cx);
  await done();
  assert.deepEqual(ran.filter(cmd => cmd.includes("-step")), ["update -on box -step core", "update -on box -step tools", "update -on box -step tools"]);
  assert.deepEqual(dialog.doctor, []);
});

test("a machine that cannot be compared says why, and keeps what the sidebar knew", async () => {
  const { dialog } = await open(() => fail("box is needs login: connect it first"));
  assert.equal(dialog.error, "box is needs login: connect it first");
  assert.equal(herdr.shared[KEYS.machineUpdates], undefined);
});
