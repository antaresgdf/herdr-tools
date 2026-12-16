import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { ROOT } from "./dist.mjs";
import { script, steps } from "./ci.mjs";

test("make ci runs the workflow's commands", () => {
  const workflow = readFileSync(join(ROOT, ".github/workflows/test.yml"), "utf8");
  const found = steps(workflow);
  assert.equal(found.length, workflow.match(/\brun:/g)?.length, "every run step is read");
  assert.ok(found.includes("make -C ws lint test"));
  assert.deepEqual(steps("steps:\n  - name: Lint\n    run: make lint\n  - run: make test\n"), ["make lint", "make test"]);
});

test("a run step it cannot read is an error, not a check left out", () => {
  assert.throws(() => steps("  - run: |\n      make lint\n"), /one-line/);
  assert.throws(() => steps("  - uses: actions/checkout@v4\n"), /no run steps/);
});

test("every command runs, and the failed ones are named", () => {
  const run = (...commands) => spawnSync("bash", ["-c", script(commands)], { encoding: "utf8" });
  const bad = run("echo 'one'", "exit 3", "echo two");
  assert.equal(bad.status, 1);
  assert.match(bad.stdout, /\none\n[\s\S]*\ntwo\n[\s\S]*FAILED:\n {2}exit 3\n$/);
  const good = run("echo one", "true");
  assert.equal(good.status, 0, good.stderr);
  assert.match(good.stdout, /All passed\.\n$/);
});
