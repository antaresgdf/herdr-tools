// What GitHub runs on a push (.github/workflows/test.yml), before the push:
//
//   node tools/ci.mjs          here (make ci)
//   node tools/ci.mjs linux    in an Ubuntu container like GitHub's (make ci-linux; docker)
//
// The commands are the workflow's own. They run on a fresh clone of the last
// commit, in UTC and with an empty HOME, so what only this computer has (files
// not committed, its time zone, sign-ins, settings) does not help them pass.
// Every command runs, also after one failed: GitHub stops at the first.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { ROOT } from "./dist.mjs";

const IMAGE = "herdr-tools-ci";
const ENV = { TZ: "UTC", CI: "true", GITHUB_ACTIONS: "true" };

/** The commands of a workflow's run steps, in order. @param {string} workflow */
export function steps(workflow) {
  const commands = [...workflow.matchAll(/^\s*(?:- )?run:(.*)$/gm)].map((m) => m[1].trim());
  if (!commands.length) throw new Error("the workflow has no run steps");
  const odd = commands.find((c) => !c || /^[|>"']/.test(c));
  if (odd !== undefined) throw new Error(`tools/ci.mjs reads only one-line, unquoted run steps, not: run: ${odd}`);
  return commands;
}

const quote = (text) => `'${text.replaceAll("'", `'\\''`)}'`;

/** A bash script that runs every command and fails when one did, naming those. @param {string[]} commands */
export function script(commands) {
  return [
    "failed=()",
    ...commands.map((c) => `printf '\\n== %s\\n' ${quote(c)}; bash -e -c ${quote(c)} || failed+=(${quote(c)})`),
    'if [ ${#failed[@]} -gt 0 ]; then printf "\\nFAILED:\\n"; printf "  %s\\n" "${failed[@]}"; exit 1; fi',
    "printf '\\nAll passed.\\n'",
  ].join("\n");
}

const out = (command, args) => execFileSync(command, args, { cwd: ROOT, encoding: "utf8" }).trim();

function here(dir, home, commands) {
  // The caches of Go and npm hold downloads and builds, no settings: shared, to save time.
  const env = {
    ...ENV, HOME: home, PATH: process.env.PATH, TMPDIR: tmpdir(), LANG: "en_US.UTF-8",
    GOCACHE: out("go", ["env", "GOCACHE"]), GOMODCACHE: out("go", ["env", "GOMODCACHE"]), npm_config_cache: out("npm", ["config", "get", "cache"]),
  };
  return spawnSync("bash", ["-c", script(commands)], { cwd: dir, env, stdio: "inherit" });
}

function linux(dir, commands) {
  if (spawnSync("docker", ["info"], { stdio: "ignore" }).status !== 0) throw new Error("docker does not answer: start it, then run make ci-linux again");
  const go = /^go (\S+)$/m.exec(readFileSync(join(dir, "ws/go.mod"), "utf8"))?.[1];
  if (!go) throw new Error("ws/go.mod names no Go version");
  execFileSync("docker", ["build", "-t", IMAGE, "--build-arg", `GO=${go}`, "-"],
    { input: readFileSync(join(dir, "tools/ci.Dockerfile")), stdio: ["pipe", "inherit", "inherit"] });
  // COPYFILE_DISABLE: macOS's tar adds no ._ files for extended attributes.
  const files = execFileSync("tar", ["-cf", "-", "-C", dir, "."], { maxBuffer: 2 ** 30, env: { ...process.env, COPYFILE_DISABLE: "1" } });
  return spawnSync("docker", ["run", "--rm", "--init", "-i", ...Object.entries(ENV).flatMap(([k, v]) => ["-e", `${k}=${v}`]), IMAGE,
    "bash", "-c", `mkdir src && cd src && tar -xf - || exit 1\n${script(commands)}`], { input: files, stdio: ["pipe", "inherit", "inherit"] });
}

function main(where) {
  if (where !== undefined && where !== "linux") throw new Error("usage: node tools/ci.mjs [linux]");
  const top = mkdtempSync(join(tmpdir(), "herdr-tools-ci-"));
  try {
    const dir = join(top, "src"), home = join(top, "home");
    mkdirSync(home);
    execFileSync("git", ["clone", "--quiet", "--depth", "1", pathToFileURL(ROOT).href, dir], { stdio: "inherit" });
    console.log(`Checking ${out("git", ["log", "-1", "--format=%h %s"])}`);
    if (out("git", ["status", "--porcelain"])) console.log("Changes not committed are not checked.");
    const commands = steps(readFileSync(join(dir, ".github/workflows/test.yml"), "utf8"));
    const r = where === "linux" ? linux(dir, commands) : here(dir, home, commands);
    if (r.error) throw r.error;
    return r.status ?? 1;
  } finally {
    rmSync(top, { recursive: true, force: true });
  }
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  try {
    process.exitCode = main(process.argv[2]);
  } catch (e) {
    console.error(`ci: ${e.message}`);
    process.exitCode = 1;
  }
}
