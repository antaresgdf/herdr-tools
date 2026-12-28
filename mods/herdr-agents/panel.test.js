import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { fake } from "../../tools/fakes/herdr.mjs";
import { railText } from "./usage.js";

const { UsagePanel } = await import("./panel.js");
const { default: HerdrAgents } = await import("./main.js");

test("checking the settings view starts no background work, while a live view loads agents and clones", async () => {
  const tasks = [];
  const cx = { spawn(fn) { tasks.push(fn(this)); }, notify() {} };
  fake.checking = true;
  try {
    const check = new HerdrAgents();
    check.init({}, cx);
    check.render(cx);
    assert.equal(tasks.length, 0);
  } finally {
    fake.checking = false;
  }
  const live = new HerdrAgents();
  live.init({}, cx);
  await Promise.all(tasks);
  assert.equal(tasks.length, 2);
  assert.deepEqual(live.view.agents, []);
  assert.equal(live.view.driftError, null);
});

test("the sidebar shows every window in group order, including saved windows after a failure", () => {
  const panel = new UsagePanel({}, null, false);
  panel.windowRow = (_t, _id, _tip, w) => w.name;
  const rows = (report) => panel.providerRows({}, { key: "claude", name: "Claude Code" }, report, {}, 0);
  const windows = [
    { name: "5h", group: "session", used_percent: 14, active: false },
    { name: "7d", group: "weekly", used_percent: 40.7, active: true },
    { name: "7d Fable", group: "weekly", used_percent: 6.9, severity: "normal", active: false },
  ];
  assert.deepEqual(rows({ windows }), ["5h", "7d", "7d Fable"]);
  assert.equal(railText({ windows }), "14·41");
  const saved = [{ name: "Extra", group: "extra", used_percent: 40 }, ...windows];
  assert.deepEqual(rows({ code: "network", windows: saved }), ["5h", "7d", "7d Fable", "Extra"]);
  panel.windowRow = (_t, _id, tip, _w, _now, _lead, marked) => ({ tip, marked });
  const pending = rows({ provider: "claude", code: "expired", windows, fetched_at: "2026-12-10T12:00:00Z" });
  assert.deepEqual(pending.map((row) => row.marked), [true, false, false]);
  assert.match(pending[0].tip, /Sign-in expired: start the agent · Last updated/);
  panel.row = (_t, _id, tip) => ({ tip, child() { return this; } });
  assert.deepEqual(rows({ code: "network", windows: [] }).map((row) => row.tip), ["Claude Code\nOffline"]);
});
