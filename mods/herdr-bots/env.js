// Generated from shared/env.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Running herdr-tools' CLIs from a mod, here or on another machine (tools.js
// says where they are). Every CLI's API is checked once per machine. Here,
// where the CLIs are missing or offer another API, the release these mods
// name (release.js) is installed with the install script (bootstrap.js).
// Another machine runs the release in use here, by its version, which
// herdr-tools install -on from here puts beside any others there.
import { checking, exec, notify, setShared, shared } from "herdr";
import { execOn } from "./machines.js";
import { NOT_FOUND, apiProblem, lastLine, notInstalledMessage, toolCommand } from "./tools.js";
import { RELEASE } from "./release.js";
import { INSTALL, installArgs } from "./bootstrap.js";
import { KEYS } from "./contracts.js";

const INSTALL_TIMEOUT = 600_000; // exec's longest: a download of about 50 MB and its unpacking

// After a failed install the next try waits this long, then longer: every
// call in between fails at once with the same error instead of sending the
// release again.
export const RETRY_AFTER = [60_000, 300_000, 900_000, 3_600_000];

/** @typedef {{ on: string | null, cwd?: string, timeout?: number }} RunOptions `on`: the machine, null for this computer. */
/** @typedef {{ version: string, mark: boolean } | null} Pin */

/** @param {string} name @param {string[]} args @param {RunOptions} options @param {Pin} [pin] */
function run(name, args, options, pin = null) {
  const [command, argv] = toolCommand(name, args, pin);
  return execOn(/** @type {string} */ (command), /** @type {string[]} */ (argv), options);
}

// Machine ("" here) -> {job, at}: the install this copy started there, and
// when it ended well. A check that found the CLIs missing before then (it was
// under way meanwhile) takes that install instead of starting another.
const installs = new Map();
// Machine ("" here) -> {count, at, message, job}: the failed installs since the last check that passed.
const failures = new Map();

// countFailure counts a failed install on machine key, once per install: several
// checks waiting on one install count it once.
function countFailure(key, job, message) {
  const last = failures.get(key);
  if (job && last?.job === job) return;
  failures.set(key, { count: (last?.count ?? 0) + 1, at: Date.now(), message, job });
}

// Several mods start at once and all find the CLIs missing: the install
// script lets one install at a time, and only the first mod to start it says
// so (shared KEYS.installing: machine -> when it started).
function first(key) {
  const started = /** @type {Record<string, number>} */ (shared(KEYS.installing) ?? {});
  if (Date.now() - (started[key] ?? 0) < INSTALL_TIMEOUT) return false;
  setShared(KEYS.installing, { ...started, [key]: Date.now() });
  return true;
}

function done(key) {
  const { [key]: _, ...rest } = /** @type {Record<string, number>} */ (shared(KEYS.installing) ?? {});
  setShared(KEYS.installing, rest);
}

/**
 * @param {string | null} on @param {string} version the release to install: RELEASE here, the one in use here elsewhere
 * @param {number} seen when the caller found the CLIs missing
 */
function install(on, version, seen) {
  const key = on ?? "";
  const failed = failures.get(key);
  if (failed && Date.now() - failed.at < RETRY_AFTER[Math.min(failed.count, RETRY_AFTER.length) - 1]) {
    return Promise.reject(new Error(failed.message));
  }
  const last = installs.get(key);
  if (last && (!last.at || last.at >= seen)) return last.job;
  const where = on ? ` on ${on}` : "";
  const says = first(key);
  const say = (n) => { if (says) notify({ title: "herdr-tools", ...n }); };
  const job = (async () => {
    say({ body: `Installing herdr-tools ${version}${where}…`, level: "info" });
    const r = on
      ? await run("herdr-tools", ["install", "-on", on], { on: null, timeout: INSTALL_TIMEOUT })
      : await exec("sh", ["-c", INSTALL, "herdr-tools-install", ...installArgs(RELEASE)], { timeout: INSTALL_TIMEOUT });
    if (r.code !== 0) {
      const by = on ? ` (by hand: herdr-tools install -on ${on})` : "";
      throw new Error(`installing herdr-tools${where}: ${lastLine(r)}${by}`);
    }
    // The install here says when the login shell got ~/.local/bin: Herdr reads that PATH when it starts.
    const restart = !on && /restart Herdr/.test(r.stdout);
    say({
      body: `herdr-tools ${version} is installed${where}.${restart ? " Restart Herdr so its programs find ws and git." : ""}`,
      level: "success",
      ...(restart ? { action: { name: "app.restart" } } : {}),
    });
  })();
  const entry = { job, at: 0 };
  // The failures are forgotten only when a check passes (checkAPI): an install
  // that ran but did not help is a failure too, and the waits keep growing.
  job.then(() => {
    entry.at = Date.now();
    if (says) done(key);
  }, (e) => {
    installs.delete(key);
    countFailure(key, job, e.message);
    if (says) done(key);
    say({ body: e.message, level: "error" });
  });
  installs.set(key, entry);
  return job;
}

/** @param {string} name @param {string | null} on @param {Pin} pin */
const version = (name, on, pin) => run(name, name === "ws" ? ["version", "-json"] : ["version"], { on, timeout: 15_000 }, pin && { ...pin, mark: true });

// CLI and machine -> the check of its API, made once: resolves with the pin
// that runs it there (null here); a failed check is made again next time.
const checks = new Map();
// The version herdr-tools here printed at its check.
let hereVersion = null;

/** @param {string} name @param {string | null} on @returns {Promise<Pin>} */
function checkAPI(name, on) {
  const key = `${name}\0${on ?? ""}`;
  if (!checks.has(key)) {
    const check = (async () => {
      // Another machine runs the release in use here: herdr-tools here says which.
      const pin = on ? { version: await localVersion(), mark: false } : null;
      const seen = Date.now();
      let r = await version(name, on, pin);
      let problem = apiProblem(name, on, r);
      if (problem?.install && !checking()) {
        await install(on, pin?.version ?? RELEASE.version, seen);
        r = await version(name, on, pin);
        problem = apiProblem(name, on, r);
      }
      if (problem) {
        // The release here may have changed while Herdr runs: the next check reads it again.
        if (on) checks.delete("herdr-tools\0");
        // An install that ran and did not help counts as a failed one: the next waits (RETRY_AFTER).
        if (problem.install && !checking()) countFailure(on ?? "", installs.get(on ?? "")?.job, problem.message);
        throw new Error(problem.message);
      }
      failures.delete(on ?? "");
      if (!on && name === "herdr-tools") hereVersion = JSON.parse(r.stdout).version;
      return pin;
    })();
    check.catch(() => checks.delete(key));
    checks.set(key, check);
  }
  return checks.get(key);
}

// The version of the release in use here, installing it first when the CLIs are missing.
async function localVersion() {
  await checkAPI("herdr-tools", null);
  return /** @type {string} */ (hereVersion);
}

// A release that was on a machine at the check is gone (the machine was
// rebuilt, or the release removed there): check, and install, once more. Only
// PINNED's own 127 counts, which prints nothing; a program's 127 is its answer.
/** @param {string} name @param {string[]} args @param {RunOptions} options */
async function runChecked(name, args, options) {
  const r = await run(name, args, options, await checkAPI(name, options.on));
  if (!options.on || r.code !== NOT_FOUND || r.stdout || r.stderr) return r;
  checks.delete(`${name}\0${options.on ?? ""}`);
  // The release here may have changed since: the machine gets the one in use now.
  checks.delete("herdr-tools\0");
  return run(name, args, options, await checkAPI(name, options.on));
}

/**
 * Runs CLI `name` (ws, herdr-agents, herdr-tools) with `args` on machine
 * `options.on` (null: this computer) and resolves with exec's result. Installs
 * herdr-tools there first when it is missing or offers another API. Rejects
 * when that fails or the machine is out of reach (machines.js).
 * @param {string} name @param {string[]} args @param {RunOptions} options
 */
export async function tool(name, args, options) {
  return runChecked(name, args, options);
}

/**
 * The command and arguments that run CLI `name` with `args` on another
 * machine, checked (and installed) there first like tool() does: for a
 * caller that runs them itself, such as `hc exec --on M -i` with stdin.
 * @param {string} name @param {string[]} args @param {string} on @param {{ recheck?: boolean }} [options]
 * @returns {Promise<[string, string[]]>}
 */
export async function toolArgv(name, args, on, { recheck = false } = {}) {
  // recheck: the caller's run found the release gone there (PINNED's 127).
  if (recheck) {
    checks.delete(`${name}\0${on}`);
    checks.delete("herdr-tools\0"); // the release here may have changed since
  }
  const [command, argv] = toolCommand(name, args, await checkAPI(name, on));
  return [/** @type {string} */ (command), /** @type {string[]} */ (argv)];
}

/**
 * Runs rg from herdr-tools' release on machine `options.on`, installing the
 * release first like tool() does.
 * @param {string[]} args @param {RunOptions} options
 */
export async function rg(args, options) {
  const { on } = options, key = on ?? "";
  const find = async () => run("rg", args, options, await checkAPI("herdr-tools", on));
  // SCRIPT's and PINNED's own 127, which print nothing: no rg there.
  const gone = (r) => r.code === NOT_FOUND && !r.stdout && !r.stderr;
  let r = await find();
  if (gone(r) && !checking()) {
    // The whole release may have gone since the check: checked, and installed, once more.
    const seen = Date.now(), failed = failures.get(key);
    checks.delete(`herdr-tools\0${key}`);
    checks.delete("herdr-tools\0");
    r = await find();
    // herdr-tools is there and its rg is not: the check cannot see that, so the release is put back whole.
    if (gone(r)) {
      // The check that passed forgot the installs that did not bring rg back: they still make the next one wait.
      if (failed && !failures.has(key)) failures.set(key, failed);
      await install(on, on ? await localVersion() : RELEASE.version, seen);
      r = await find();
      if (gone(r)) countFailure(key, installs.get(key)?.job, notInstalledMessage("rg", on));
    }
  }
  if (r.code === NOT_FOUND) throw new Error(notInstalledMessage("rg", on));
  return r;
}
