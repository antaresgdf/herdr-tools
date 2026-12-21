import { test } from "node:test";
import assert from "node:assert/strict";
import { behind, CHECK_EVERY, checkDue, entryOf, headline, machineOfCommand, noticeCommand, signature, versions } from "./machineupdate.js";

const report = (...parts) => ({ machine: "vps", parts });
const core = { part: "core", name: "Herdr core", here: "0.1.23", there: "0.1.22", state: "behind", update: true };
const tools = { part: "tools", name: "herdr-tools", here: "0.10.0", there: "0.10.0", state: "current", update: false };
const codex = { part: "codex", name: "Codex", there: "0.143.0", state: "behind", update: true, detail: "its help lacks --no-daemon" };

test("a connected machine is checked when never checked, an hour on, or when its hc changed", () => {
  const m = { name: "vps", state: "connected", version: "0.1.23" };
  const now = 10 * CHECK_EVERY;
  assert.equal(checkDue(undefined, m, now), true);
  assert.equal(checkDue({ at: now - 60_000, core: "0.1.23" }, m, now), false);
  assert.equal(checkDue({ at: now - CHECK_EVERY, core: "0.1.23" }, m, now), true);
  assert.equal(checkDue({ at: now - 60_000, core: "0.1.22" }, m, now), true, "updated from another computer");
  assert.equal(checkDue(undefined, { ...m, state: "needs_login" }, now), false);
});

test("the notice and the row say what is behind, once per set of versions", () => {
  assert.deepEqual(behind(report(core, tools, codex)).map((p) => p.part), ["core", "codex"]);
  assert.equal(headline(report(tools)), "");
  assert.equal(headline(report(core, tools)), "Herdr core is behind this computer");
  assert.equal(headline(report(core, codex)), "2 parts are behind this computer");
  assert.equal(signature(report(core, tools, codex)), "core:0.1.22>0.1.23 codex:0.143.0>");
  assert.equal(signature(report(core)), signature(report({ ...core, detail: "other words" })));
  assert.notEqual(signature(report(core)), signature(report({ ...core, here: "0.1.24" })));
  assert.equal(signature(undefined), "");
  assert.equal(versions(core), "0.1.22 → 0.1.23");
  assert.equal(versions(tools), "0.10.0");
  assert.equal(versions(codex), "0.143.0");
});

test("a new check keeps what the person was told of", () => {
  const e = entryOf({ at: 1, told: "core:0.1.22>0.1.23" }, 9, { report: report(core), core: "0.1.22" });
  assert.deepEqual(e, { at: 9, report: report(core), core: "0.1.22", told: "core:0.1.22>0.1.23" });
  assert.deepEqual(entryOf(undefined, 9, { error: "vps: timed out" }), { at: 9, error: "vps: timed out" });
});

test("the notice's command names its machine, dots and all", () => {
  for (const name of ["192.168.0.10", "box", "дом"]) assert.equal(machineOfCommand(noticeCommand(name)), name);
  assert.equal(noticeCommand("a.b").includes("."), false);
  assert.equal(machineOfCommand("toggle"), null);
  assert.equal(machineOfCommand("update_zz"), null);
});
