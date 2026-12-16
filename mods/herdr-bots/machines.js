// Generated from shared/machines.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Running a program on another machine from a mod. herdr-core there runs at
// most 16 execs at once for every client and mod, and refuses the 17th at
// once ("16 execs are running already") instead of queueing it. So one copy
// of a mod runs at most AT_ONCE on a machine and queues the rest. A machine
// whose layout Herdr reports unavailable is not asked at all.
import { exec, machines } from "herdr";

// Execs one copy of a mod runs at once on one machine: the four mods that run
// programs elsewhere (code, ws-git, sheet-side-ws, herdr-agents) take at most
// 12 of herdr-core's 16 there, which leaves room for agents and the user's own
// hc. The sidebar's git looks go through it too (sheet-side-ws/spaces.js).
export const AT_ONCE = 3;

// herdr-core's refusal: thrown by exec, or printed as JSON by hc.
const BUSY = /\d+ execs are running already/;

/** The machine cannot be asked, or stopped answering during a run. */
export class MachineAway extends Error {
  /** @param {string} machine @param {boolean} lost the connection went during a run */
  constructor(machine, lost) {
    super(lost
      ? `The connection to ${machine} was lost while a command ran there: what it did is unknown. Refresh to see.`
      : `${machine} is out of reach: connect it again in the Spaces list.`);
    this.name = "MachineAway";
    this.machine = machine;
    this.lost = lost;
  }
}

/** herdr-core on the machine runs as many execs as it takes. */
export class MachineBusy extends Error {
  /** @param {string} machine */
  constructor(machine) {
    super(`${machine} runs 16 commands already (herdr-core's limit): try again when one is done.`);
    this.name = "MachineBusy";
    this.machine = machine;
  }
}

/** Herdr reports the machine's layout unavailable: its core does not answer. */
export function away(machine) {
  return machines().some((m) => m.name === machine && m.layout === "unavailable");
}

/**
 * refusal tells a failed run that never got to its program from the
 * program's own failure: herdr-core there refused it (MachineBusy), or the
 * machine went away (MachineAway). null: the program's answer.
 * @param {string} machine @param {{ code: number, stderr: string }} r
 */
export function refusal(machine, r) {
  if (r.code === 0) return null;
  if (BUSY.test(r.stderr) && r.stderr.includes('"kind":"unavailable"')) return new MachineBusy(machine);
  if (away(machine)) return new MachineAway(machine, true);
  return null;
}

// machine -> {running, waiting: resolve functions}
const slots = new Map();

function acquire(machine) {
  const s = slots.get(machine) ?? { running: 0, waiting: [] };
  slots.set(machine, s);
  if (s.running < AT_ONCE) {
    s.running++;
    return Promise.resolve();
  }
  // The slot passes straight to the waiter: running stays as it is.
  return new Promise((resolve) => s.waiting.push(resolve));
}

function release(machine) {
  const s = slots.get(machine);
  const next = s.waiting.shift();
  if (next) next();
  else if (--s.running === 0) slots.delete(machine);
}

/**
 * exec with the machine always named: `on` null runs it here. On another
 * machine it waits for one of AT_ONCE slots and rejects with MachineAway
 * when Herdr reports the machine unavailable, before or after the run, and
 * with MachineBusy when herdr-core there runs 16 execs already.
 * @param {string} command @param {string[]} args
 * @param {{ on: string | null, cwd?: string, timeout?: number }} options
 */
export async function execOn(command, args, { on, cwd, timeout }) {
  const opts = {};
  if (cwd) opts.cwd = cwd;
  if (timeout) opts.timeout = timeout;
  if (!on) return exec(command, args, opts);
  if (away(on)) throw new MachineAway(on, false);
  await acquire(on);
  try {
    // The machine may have gone while this waited for a slot: nothing ran then.
    if (away(on)) throw new MachineAway(on, false);
    const r = await exec(command, args, { ...opts, on });
    // A failure that is herdr-core's refusal, or the machine going away during
    // the run, is not the program's answer.
    const refused = refusal(on, r);
    if (refused) throw refused;
    return r;
  } catch (e) {
    if (e instanceof MachineBusy || e instanceof MachineAway) throw e;
    if (BUSY.test(String(e?.message ?? e))) throw new MachineBusy(on);
    if (away(on)) throw new MachineAway(on, true);
    throw e;
  } finally {
    release(on);
  }
}

/**
 * Runs fn while it holds one of the machine's slots: for a program that
 * reaches the machine without execOn, such as a local `hc exec --on` that
 * takes stdin. Rejects with MachineAway when Herdr reports the machine
 * unavailable before fn starts.
 * @template T @param {string} machine @param {() => Promise<T>} fn @returns {Promise<T>}
 */
export async function holdSlot(machine, fn) {
  if (away(machine)) throw new MachineAway(machine, false);
  await acquire(machine);
  try {
    if (away(machine)) throw new MachineAway(machine, false);
    return await fn();
  } finally {
    release(machine);
  }
}

/** Execs of this copy running on the machine now and waiting for a slot, for tests. */
export function load(machine) {
  const s = slots.get(machine);
  return { running: s?.running ?? 0, waiting: s?.waiting.length ?? 0 };
}
