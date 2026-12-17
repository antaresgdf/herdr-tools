// The whole test suite, before a commit:
//
//   node tools/ci.mjs          here (make ci)
//   node tools/ci.mjs linux    in an Ubuntu container (make ci-linux; docker)
//
// The commands run on a copy of the files a commit of everything would hold, in
// UTC and with an empty HOME, so what only this computer has (ignored files, its
// time zone, sign-ins, settings) does not help them pass.
// Every command runs, also after one failed.
import { execFileSync, spawnSync } from "node:child_process";
import { lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { ROOT } from "./dist.mjs";

const IMAGE = "herdr-tools-ci";
const ENV = { TZ: "UTC", CI: "true" };
const COMMANDS = [
  "node tools/sync-shared.mjs check",
  "node --test mods/ shared/ tools/",
  "make -C ws lint test",
  "make -C lspd lint test",
];

// COPYFILE_DISABLE: macOS's tar adds no ._ files for extended attributes.
const TAR = { maxBuffer: 2 ** 30, env: { ...process.env, COPYFILE_DISABLE: "1" } };

/** Copies root's files into dir: tracked and new ones as they are now, not the ignored or deleted. @param {string} root @param {string} dir */
export function copyTree(root, dir) {
  const listed = execFileSync("git", ["ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate"], { cwd: root, encoding: "utf8", maxBuffer: 2 ** 30 });
  const files = listed.split("\0").filter((f) => f && lstatSync(join(root, f), { throwIfNoEntry: false }));
  mkdirSync(dir, { recursive: true });
  const packed = execFileSync("tar", ["-cf", "-", "--null", "-T", "-"], { ...TAR, cwd: root, input: files.join("\0") });
  execFileSync("tar", ["-xf", "-", "-C", dir], { input: packed });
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

function here(dir, home) {
  // The caches of Go and npm hold downloads and builds, no settings: shared, to save time.
  const env = {
    ...ENV, HOME: home, PATH: process.env.PATH, TMPDIR: tmpdir(), LANG: "en_US.UTF-8",
    GOCACHE: out("go", ["env", "GOCACHE"]), GOMODCACHE: out("go", ["env", "GOMODCACHE"]), npm_config_cache: out("npm", ["config", "get", "cache"]),
  };
  return spawnSync("bash", ["-c", script(COMMANDS)], { cwd: dir, env, stdio: "inherit" });
}

function linux(dir) {
  if (spawnSync("docker", ["info"], { stdio: "ignore" }).status !== 0) throw new Error("docker does not answer: start it, then run make ci-linux again");
  const go = /^go (\S+)$/m.exec(readFileSync(join(dir, "ws/go.mod"), "utf8"))?.[1];
  if (!go) throw new Error("ws/go.mod names no Go version");
  execFileSync("docker", ["build", "-t", IMAGE, "--build-arg", `GO=${go}`, "-"],
    { input: readFileSync(join(dir, "tools/ci.Dockerfile")), stdio: ["pipe", "inherit", "inherit"] });
  const files = execFileSync("tar", ["-cf", "-", "-C", dir, "."], TAR);
  return spawnSync("docker", ["run", "--rm", "--init", "-i", ...Object.entries(ENV).flatMap(([k, v]) => ["-e", `${k}=${v}`]), IMAGE,
    "bash", "-c", `mkdir src && cd src && tar -xf - || exit 1\n${script(COMMANDS)}`], { input: files, stdio: ["pipe", "inherit", "inherit"] });
}

function main(where) {
  if (where !== undefined && where !== "linux") throw new Error("usage: node tools/ci.mjs [linux]");
  const top = mkdtempSync(join(tmpdir(), "herdr-tools-ci-"));
  try {
    const dir = join(top, "src"), home = join(top, "home");
    mkdirSync(home);
    copyTree(ROOT, dir);
    const r = where === "linux" ? linux(dir) : here(dir, home);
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
