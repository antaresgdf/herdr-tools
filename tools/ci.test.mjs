import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { copyTree, script } from "./ci.mjs";

test("the checked copy has changed and new files as they are now, not ignored or deleted ones", (t) => {
  const top = mkdtempSync(join(tmpdir(), "ci-test-"));
  t.after(() => rmSync(top, { recursive: true, force: true }));
  const root = join(top, "root"), dir = join(top, "copy");
  execFileSync("git", ["init", "--quiet", root]);
  for (const name of ["changed", "deleted"]) writeFileSync(join(root, name), "old");
  writeFileSync(join(root, ".gitignore"), "ignored\n");
  execFileSync("git", ["add", "."], { cwd: root });
  writeFileSync(join(root, "changed"), "now");
  rmSync(join(root, "deleted"));
  for (const name of ["new file", "ignored"]) writeFileSync(join(root, name), name);
  copyTree(root, dir);
  assert.deepEqual(readdirSync(dir).sort(), [".gitignore", "changed", "new file"]);
  assert.equal(readFileSync(join(dir, "changed"), "utf8"), "now");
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
