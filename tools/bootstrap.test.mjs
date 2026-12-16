// The mods' install script (shared/bootstrap.js) against a fake dist folder:
// which archive it picks, what it checks, and what it runs.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { currentPlatform } from "./dist.mjs";
import { INSTALL, installArgs } from "../shared/bootstrap.js";

const sha = (path) => createHash("sha256").update(readFileSync(path)).digest("hex");
const clis = ["ws", "herdr-agents", "herdr-bots", "herdr-tools", "rg"];

function fakeDist() {
  const base = mkdtempSync(join(tmpdir(), "herdr-install-"));
  const { os, arch } = currentPlatform();
  const top = `herdr-tools-9.9.9-${os}-${arch}`;
  const stage = join(base, "stage", top, "bin");
  mkdirSync(stage, { recursive: true });
  const record = join(base, "ran.txt");
  // The fake herdr-tools records its arguments and what the release folder holds.
  writeFileSync(join(stage, "herdr-tools"), `#!/bin/sh\nprintf '%s\\n' "$@" > '${record}'\nls "$(dirname "$0")/.." >> '${record}'\n`);
  chmodSync(join(stage, "herdr-tools"), 0o755);
  const dist = join(base, "dist");
  mkdirSync(dist);
  execFileSync("tar", ["-czf", join(dist, `${top}.tar.gz`), "-C", join(base, "stage"), top]);
  writeFileSync(join(dist, "herdr-tools-lsp-node-1.tar.gz"), "not this one");
  const sums = [`${top}.tar.gz`, "herdr-tools-lsp-node-1.tar.gz"].map((n) => `${sha(join(dist, n))}  ${n}\n`).join("");
  writeFileSync(join(dist, "SHA256SUMS"), sums);
  return { base, dist, top, record, sums: sha(join(dist, "SHA256SUMS")) };
}

function install(base, args, extraEnv = {}) {
  return spawnSync("sh", ["-c", INSTALL, "herdr-tools-install", ...args], {
    env: { PATH: "/usr/bin:/bin:/usr/sbin:/sbin", HOME: join(base, "home"), ...extraEnv },
    encoding: "utf8",
  });
}

test("the script picks this computer's archive, checks it and runs its herdr-tools install with SHA256SUMS beside it", () => {
  const { base, dist, top, record, sums } = fakeDist();
  const r = install(base, [dist, sums, ""]);
  assert.equal(r.status, 0, r.stderr);
  const lines = readFileSync(record, "utf8").trim().split("\n");
  assert.deepEqual(lines.slice(0, 2), ["install", "-from"]);
  assert.match(lines[2], new RegExp(`/home/.local/share/herdr-tools/staging/install-[^/]+/${top}$`));
  assert.deepEqual(lines.slice(3, 5), ["-source", execFileSync("sh", ["-c", `cd '${dist}' && pwd -P`], { encoding: "utf8" }).trim()]);
  assert.ok(lines.includes("SHA256SUMS"), "the checked SHA256SUMS goes with the release");
  assert.ok(!existsSync(lines[2]), "the unpacked folder is cleaned up");
  assert.ok(!existsSync(join(base, "home/.local/share/herdr-tools/staging/install.lock")), "the lock is let go");
});

test("the script installs only the SHA256SUMS the mods name, and only archives it lists", () => {
  const { base, dist, top, record, sums } = fakeDist();
  assert.match(install(base, [dist, "f".repeat(64), ""]).stderr, /these mods expect f{64}/);
  assert.match(install(base, [dist, "", ""]).stderr, /give the SHA-256/);
  assert.ok(!existsSync(record), "nothing ran");
  writeFileSync(join(dist, "SHA256SUMS"), `${"0".repeat(64)}  ${top}.tar.gz\n`);
  const r = install(base, [dist, sha(join(dist, "SHA256SUMS")), ""]);
  assert.match(r.stderr, /SHA-256 is/);
  assert.ok(!existsSync(record), "nothing ran");
  assert.ok(sums);
});

test("the script does nothing when the named version is the one in use", () => {
  const { base, dist, record, sums } = fakeDist();
  const current = join(base, "home/.local/share/herdr-tools/current");
  mkdirSync(join(current, "bin"), { recursive: true });
  writeFileSync(join(current, "release.json"), `{\n  "version": "9.9.9"\n}\n`);
  for (const c of clis) writeFileSync(join(current, "bin", c), "", { mode: 0o755 });
  const r = install(base, installArgs({ url: dist, sums, version: "9.9.9" }));
  assert.equal(r.status, 0, r.stderr);
  assert.match(r.stderr, /9\.9\.9 is installed/);
  assert.ok(!existsSync(record), "nothing ran");
  assert.equal(install(base, installArgs({ url: dist, sums, version: "9.9.8" })).status, 0);
  assert.ok(existsSync(record), "another version installs");
});

test("the script installs the version in use again when one of its CLIs is gone", () => {
  for (const gone of clis) {
    const { base, dist, record, sums } = fakeDist();
    const current = join(base, "home/.local/share/herdr-tools/current");
    mkdirSync(join(current, "bin"), { recursive: true });
    writeFileSync(join(current, "release.json"), `{\n  "version": "9.9.9"\n}\n`);
    for (const c of clis) if (c !== gone) writeFileSync(join(current, "bin", c), "", { mode: 0o755 });
    const r = install(base, installArgs({ url: dist, sums, version: "9.9.9" }));
    assert.equal(r.status, 0, r.stderr);
    assert.ok(existsSync(record), `${gone} comes back`);
  }
});

test("the script refuses plain http and a missing folder", () => {
  const { base } = fakeDist();
  assert.match(install(base, ["http://example.com/x", "a", ""]).stderr, /refusing plain http/);
  assert.match(install(base, [join(base, "nowhere"), "a", ""]).stderr, /is not a folder/);
});
