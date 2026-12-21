import { test } from "node:test";
import assert from "node:assert/strict";
import { loginDialog, newTaskDialog, openTaskDialog, reposDialog, spaceDialog, wsPlace } from "./dialogs.js";

test("wsPlace reads a space's project from the sidebar's ws.spaces", () => {
  const spaces = {
    root: { project: "DRAIK", task: "", group: JSON.stringify([null, "/w/DRAIK"]) },
    task: { project: "DRAIK", task: "DRAIK-524", group: JSON.stringify(["mini", "/w/DRAIK"]) },
    broken: { project: "X", task: null, group: "not json" },
  };
  assert.deepEqual(wsPlace("root", spaces), { project: "DRAIK", task: null, root: "/w/DRAIK", machine: null });
  assert.deepEqual(wsPlace("task", spaces), { project: "DRAIK", task: "DRAIK-524", root: "/w/DRAIK", machine: "mini" });
  assert.equal(wsPlace("broken", spaces), null);
  assert.equal(wsPlace("other", spaces), null);
  assert.equal(wsPlace(undefined, spaces), null);
  assert.equal(wsPlace("root", undefined), null);
});

test("dialog specs open ws-git views with their machine", () => {
  assert.deepEqual(spaceDialog({ dir: "/w", machine: undefined }).props, { view: "space", dir: "/w", machine: null });
  assert.deepEqual(spaceDialog({ dir: "/w", machine: "mini", create: false }).props, { view: "space", dir: "/w", machine: "mini", create: false });
  assert.deepEqual(reposDialog({ root: "/w/P" }).props, { view: "repos", root: "/w/P", machine: null });
  assert.deepEqual(newTaskDialog({ dir: "/w/P", machine: "mini" }).props, { view: "task", dir: "/w/P", machine: "mini" });
  assert.deepEqual(openTaskDialog({ dir: "/w/P" }).props, { view: "up", dir: "/w/P", machine: null });
  assert.deepEqual(openTaskDialog({ dir: "/w/P", remove: "T-1" }).props, { view: "up", dir: "/w/P", machine: null, remove: "T-1" });
  assert.deepEqual(loginDialog({ machine: "mini" }).props, { view: "login", machine: "mini" });
  for (const spec of [loginDialog({ machine: "mini" }), spaceDialog({ dir: "/" }), newTaskDialog({ dir: "/" }), openTaskDialog({ dir: "/" }), reposDialog({ root: "/" })]) {
    assert.equal(spec.mod, "ws-git");
    assert.equal(spec.kind, "dialog");
    assert.equal(spec.height, undefined);
  }
});
