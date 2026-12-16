import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { choose, remove, live, matches, keyAction } from "./state.js";

const chat = { terminal: "t2", title: "Chat" };
const run = { terminal: "t5", title: "Run 1" };
const file = { path: "/tmp/AGENTS.md", title: "AGENTS.md" };
const tabs = [chat, run, file];

test("reopening uses address or full path, in place", () => {
  assert.deepEqual(choose(tabs, run), { tabs, selected: "t5" });
  assert.deepEqual(choose(tabs, file), { tabs, selected: file.path });
  assert.equal(choose(tabs, { ...file, path: "/bot/AGENTS.md" }).tabs.length, 4);
  assert.equal(choose(tabs, { ...chat, terminal: "t7" }).tabs.length, 4);
});

test("close by id keeps the selection or picks the next tab, then the previous", () => {
  assert.deepEqual(remove(tabs, "t2", "t5"), { tabs: [chat, file], selected: "t2" });
  assert.deepEqual(remove(tabs, "t5", "t5"), { tabs: [chat, file], selected: file.path });
  assert.equal(remove(tabs, file.path, file.path).selected, "t5");
  assert.deepEqual(remove([chat], "t2", "t2"), { tabs: [], selected: null });
});

test("only the live, focused address can stay on screen", () => {
  const tab = { ...run, owner: "bot", created: 42 };
  const terminals = [{ address: "t2", state: "finished" }, { address: "t5", state: "live", created_ms: 42, labels: { "herdr.bot": "bot" } }];
  assert.equal(live(terminals, "t2"), false);
  assert.equal(matches(terminals, tab, null), false);
  assert.equal(matches(terminals, tab, "t2"), false);
  assert.equal(matches(terminals, tab, "t5"), true);
  assert.equal(matches([], tab, "t5"), false);
});

test("layout keys retain the original space commands and route close through the button", () => {
  const keys = JSON.parse(readFileSync(new URL("../../keys.json", import.meta.url)));
  const layout = keys["layout:herdr-ws"];
  assert.equal(keys["mod:code"]["cmd-w"], "code.close");
  assert.equal(layout["cmd-w"], "herdr-bots.close");
  const check = (key, ...action) => {
    assert.match(layout[key], /^herdr-bots\./);
    assert.deepEqual(keyAction(layout[key].split(".")[1]), action);
  };
  for (let index = 1; index <= 9; index++) {
    check("cmd-" + index, "tab.select", { index });
    check("ctrl-" + index, "space.select", { index });
  }
  check("cmd-t", "tab.new");
  check("cmd-n", "space.new");
  check("ctrl-tab", "tab.next");
  check("ctrl-shift-tab", "tab.prev");
  for (const [prefix, kind] of [["cmd-shift-", "tab"], ["cmd-alt-", "space"], ["cmd-", "agent"]]) {
    check(prefix + "]", kind + ".next");
    check(prefix + "[", kind + ".prev");
  }
});
