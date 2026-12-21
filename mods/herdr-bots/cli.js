import { exec, hc, home, window, writeTextFile } from "herdr";
import { tool } from "./env.js";
import { apiProblem, NOT_FOUND, notInstalledMessage, SCRIPT } from "./tools.js";
import { gone } from "./state.js";

export const root = () => home() + "/.local/share/herdr-bots";
export const runFile = (run, file, folder = "files") => `${root()}/state/runs/${run}/${folder}/${file}`;
const name = "herdr-bots";
// Use the same local install as env.js even when Herdr has a different XDG_DATA_HOME.
const local = `l=$(readlink "$HOME/.local/bin/herdr-tools") || exit ${NOT_FOUND}
f="\${l%/current/bin/herdr-tools}/versions/$1/bin/$0"
shift
[ -x "$f" ] || exit ${NOT_FOUND}
PATH="$HOME/.local/bin:$PATH" exec "$f" "$@"`;

export async function version(mode = "action") {
  const r = mode === "install" ? await tool(name, ["version"], { on: null })
    : await exec("sh", ["-c", SCRIPT, name, "version"], { timeout: 15000 });
  const problem = apiProblem(name, null, r);
  if (mode === "probe" && problem?.install) return null;
  if (problem) throw new Error(problem.message);
  return JSON.parse(r.stdout);
}

export async function core(command, ...args) {
  const r = await hc([command, "--json", ...args]);
  if (command === "get" && r.code === 3) return null;
  if (r.code) throw new Error(JSON.parse(r.stderr).error.message);
  const data = JSON.parse(r.stdout);
  return command === "get" && data.state !== "live" ? null : data;
}

export async function connectTelegram(b) {
  const release = await version();
  const connect = `(${local}) || {
  echo "Connection failed. Close this tab to try again."
  stty -echo
  exec cat >/dev/null
}`;
  return core("run", "--bg", "--rm", "--no-parent", "--no-notify",
    "--label", "herdr.bot=" + b.id, "--label", "herdr.bot.kind=connect",
    "sh", "-c", connect, name, release.version, "connect", "telegram", "-bot", b.id);
}

export function cli(command, ...args) {
  return run(command === "agent ls" ? "ws" : name, [...command.split(" "), "-json", ...args]);
}

export function runDoctor(id, fix) {
  return cli("doctor", ...(fix ? ["-fix"] : []), ...(id ? ["-bot", id] : []));
}

export function botModels(bot, args) {
  return run("ws", ["-C", bot ? bot.project ?? root() + "/bots/" + bot.slug : home(), ...args]);
}

async function run(binary, argv) {
  const flags = ["-c", local, binary, (await version()).version, ...argv];
  const { code, stdout, stderr } = await exec("sh", flags, { timeout: 30000 });
  if (code === NOT_FOUND) throw new Error(notInstalledMessage(binary, null));
  if (code === 3) throw Object.assign(new Error(gone), { code });
  if (code) {
    if (binary === "ws") throw new Error(stderr.trim());
    const { message, hint } = JSON.parse(stderr).error;
    throw Object.assign(new Error([message, code !== 4 && hint].filter(Boolean).join(" ")), { code });
  }
  return JSON.parse(stdout);
}

export async function desktop(path, reveal = false) {
  const r = window().platform === "macos" ? await exec("open", reveal ? ["-R", path] : [path])
    : await exec("xdg-open", [reveal ? path.slice(0, path.lastIndexOf("/")) : path]);
  if (r.code) throw new Error(r.stderr.trim());
}

export async function answer(args, values, secret) {
  const json = JSON.stringify(values);
  if (!secret) return cli("answer", ...args, "-answers", json);
  // exec has no stdin. Keep the payload out of argv and outside the journal.
  const dir = await exec("mktemp", ["-d"]);
  if (dir.code) throw new Error("Cannot prepare a private answer");
  const folder = dir.stdout.trim();
  const path = folder + "/answers";
  try {
    await writeTextFile(path, json, null);
    return await cli("answer", ...args, "-answers-file", path);
  } finally {
    await exec("rm", ["-f", path]);
    await exec("rmdir", [folder]);
  }
}
