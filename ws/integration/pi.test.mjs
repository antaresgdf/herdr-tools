import { spawnSync } from "node:child_process";
import assert from "node:assert/strict";
import test from "node:test";

test("Pi checks the exact provider and model only at startup", () => {
  const script = `
    import guard from "${new URL("../internal/agent/pi-guard.js", import.meta.url)}";
    let start;
    guard({ on(name, fn) { if (name === "session_start") start = fn; } });
    if (process.argv[1] === "missing") process.exit(1);
    const model = JSON.parse(process.argv[1]);
    start({ reason: "startup" }, { model });
    start({ reason: "new" }, { model: { provider: "other", id: "changed" } });
  `;
  const expected = "lab/~family/reason:7b";
  for (const model of [undefined, null, { provider: "other", id: expected }, { provider: "lab", id: "~family/reason:7b-v2" },
    { provider: "lab", id: "~family/reason:7b" }]) {
    const run = spawnSync(process.execPath, ["--input-type=module", "-e", script, "--", JSON.stringify(model) ?? "missing", "--model", expected], { encoding: "utf8" });
    const actual = model ? model.provider + "/" + model.id : "none";
    if (actual === expected) assert.equal(run.status, 0, run.stderr);
    else {
      assert.equal(run.status, 78);
      assert.equal(run.stderr.trim(), `Pi expected ${expected}, got ${actual}. No request sent.`);
    }
  }
});
