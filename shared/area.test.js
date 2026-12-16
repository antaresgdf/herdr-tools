import { test } from "node:test";
import assert from "node:assert/strict";
import { botView, mainRoute, spaceContext, tabStrip } from "./area.js";

test("the space strip fits its tabs and plus, sharing a narrow row equally", () => {
  assert.equal(tabStrip(875, 51, 151, 2).weight, Math.fround(203 / 672));
  assert.equal(tabStrip(875, 51, 470, 1).weight, Math.fround(522 / 353));
  assert.equal(tabStrip(295, 51, 470, 3).weight, 1);
});

test("every return, including reselecting a space, precedes the entire action", () => {
  const actions = [{ key: "request", value: 1 }, ["space.select", { id: "s" }]];
  const steps = [["layout.select", { stack: "main-stack", child: "main" }], ...actions];
  const root = { children: [{ id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-code" }] }] };
  assert.deepEqual(mainRoute(botView(root), actions), { wait: true, steps });
  assert.deepEqual(mainRoute("bot-term", actions), { wait: false, steps });
  root.children[0].active = "main";
  assert.deepEqual(mainRoute(botView(root), actions), { wait: false, steps: actions });
});

test("a bot never supplies its cwd to the space, even over a remote editor", () => {
  const spaces = [{ id: "mock/s", machine: "mock" }];
  const bot = { space: "mock/s", cwd: "/BOT", terminal: "t4", pane: null };
  for (const cwd of [null, "", "/remote"]) {
    const saved = spaceContext({ space: "mock/s", cwd, pane: "mock/p", terminal: null }, spaces);
    assert.equal(saved.machine, "mock");
    assert.equal(spaceContext(bot, spaces, saved).cwd, cwd);
    assert.equal(spaceContext(bot, spaces, saved).pane, "mock/p");
  }
});
