import { test } from "node:test";
import assert from "node:assert/strict";
import "../tools/fakes/hooks.mjs";

const { ModelCatalog } = await import("./agents.js");
const specs = [{ key: "codex", modelFlags: true }, { key: "claude", modelFlags: true }];

function pending() {
  const requests = [], tasks = [];
  let changes = 0;
  const cx = { spawn(fn) { tasks.push(fn(cx)); }, notify() { changes++; } };
  const catalog = new ModelCatalog(args => new Promise(resolve => requests.push({ args, resolve })));
  return {
    catalog, cx, requests,
    select: (...agents) => catalog.select(cx, specs, ...agents),
    async finish(index, id) {
      requests[index].resolve({ models: [{ id, name: id }] });
      await tasks[index];
      return changes;
    },
  };
}

test("two profiles share in-flight and completed model lists, unknown agents never query", async () => {
  const p = pending();
  p.select("codex", "codex");
  p.select("claude", "codex");
  p.select("other", "codex");
  assert.deepEqual(p.requests.map(r => r.args), [
    ["agent", "models", "-agent", "codex", "-json"],
    ["agent", "models", "-agent", "claude", "-json"],
  ]);
  assert.equal(await p.finish(0, "shared"), 1);
  assert.equal(await p.finish(1, "stale"), 1);
  p.select(null);
  p.select("codex");
  assert.equal(p.requests.length, 2);
  assert.equal(p.catalog.models("codex")[0].id, "shared");
});

test("A → B → A and Retry discard late replies even for the same agent", async () => {
  const p = pending();
  p.select("codex");
  p.select("claude");
  p.select("codex");
  assert.equal(p.requests.length, 3);
  assert.equal(await p.finish(1, "old B"), 0);
  assert.equal(await p.finish(0, "old A"), 0);
  assert.equal(p.catalog.models("codex"), null);
  p.catalog.refresh(p.cx, "codex");
  assert.equal(await p.finish(3, "new A"), 1);
  assert.equal(await p.finish(2, "superseded A"), 1);
  assert.equal(p.catalog.models("codex")[0].id, "new A");
});

test("closing discards the result and a late profile cannot start another request", async () => {
  const p = pending();
  p.select("claude");
  p.catalog.close();
  p.select("codex");
  assert.equal(await p.finish(0, "late"), 0);
  assert.equal(p.requests.length, 1);
  assert.equal(p.catalog.models("claude"), null);
});
