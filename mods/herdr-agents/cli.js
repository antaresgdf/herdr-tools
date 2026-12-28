// Running the herdr-agents CLI (herdr-tools/ws) from the mod, and the plan
// limits every view shares.
import { knownAgents, machines, setShared, shared } from "herdr";
import { tool } from "./env.js";
import { FORMAT, FOUND, FOUND_TTL, LIMITS, MACHINE_LIMITS, SETTINGS, answered, asking, describe, enabledProviders, machineProviders, merged, toAsk, usageSettings } from "./usage.js";

// Claude Code gets 20 s for the limits and 5 more to save a renewed sign-in: herdr-agents must outlive both.
const LIMITS_TIMEOUT = 45_000;

// cli runs herdr-agents on machine `on` (null: this computer) and resolves
// with its JSON; rejects with its error.
/** @param {string[]} args @param {{ on: string | null, timeout?: number }} options */
export async function cli(args, { on, timeout = 30_000 }) {
  const r = await tool("herdr-agents", args, { on, timeout });
  if (r.code !== 0) {
    const line = r.stderr.trim().split("\n").filter(Boolean).at(-1);
    throw new Error(line?.replace(/^herdr-agents: /, "") || `herdr-agents exited with code ${r.code}`);
  }
  try {
    return JSON.parse(r.stdout);
  } catch {
    throw new Error("herdr-agents printed no JSON");
  }
}

let finding = null;

// findProviders shares the agents herdr-agents can ask for limits, whether
// each keeps a sign-in here, and Herdr's name and icon for it (shared FOUND).
// It looks again after FOUND_TTL, or when force. Calls while one runs share it.
export function findProviders({ force = false } = {}) {
  const prev = /** @type {any} */ (shared(FOUND));
  if (!force && prev && Date.now() - prev.at < FOUND_TTL) return Promise.resolve(prev);
  finding ??= (async () => {
    // Herdr's list only names the agents and gives their icons: without it the
    // limits still show, under the agents' keys.
    const [detected, programs] = await Promise.allSettled([cli(["limits", "detect"], { on: null }), knownAgents({ on: null })]);
    let found;
    if (detected.status === "rejected") {
      // The agents found before stay: a failed look says nothing about them.
      found = { at: Date.now(), providers: prev?.providers ?? [], error: detected.reason?.message ?? String(detected.reason) };
    } else {
      found = { at: Date.now(), providers: describe(detected.value.providers, programs.status === "fulfilled" ? programs.value : []), error: null };
      if (programs.status === "rejected") console.log(`herdr-agents: cannot list Herdr's agents: ${programs.reason?.message ?? programs.reason}`);
    }
    setShared(FOUND, found);
    return found;
  })().finally(() => { finding = null; });
  return finding;
}

let inFlight = null;

// fetchLimits asks the enabled providers whose time has come (see toAsk) and
// shares the reports (shared LIMITS: {format, at, reports, asks, error}).
// force: the person asked; providers waiting after a refusal still wait.
// Calls while one runs share it.
export function fetchLimits({ force = false } = {}) {
  inFlight ??= (async () => {
    const settings = usageSettings(shared(SETTINGS), await findProviders({ force }));
    const enabled = enabledProviders(settings);
    const prev = /** @type {any} */ (shared(LIMITS));
    // State of an older format goes, its waits included.
    const state = prev?.format === FORMAT ? prev : { format: FORMAT, at: null, reports: [], asks: {}, error: null };
    const reports = state.reports.filter((r) => enabled.includes(r.provider));
    const keys = toAsk(state, enabled, settings.interval, Date.now(), force);
    if (keys.length === 0) {
      if (state !== prev || reports.length !== state.reports.length) setShared(LIMITS, { ...state, reports });
      return;
    }
    const asks = { ...state.asks };
    for (const key of keys) asks[key] = asking(asks[key], Date.now());
    setShared(LIMITS, { ...state, reports, asks });

    let fresh;
    let error = null;
    try {
      ({ reports: fresh } = await cli(["limits", "-providers", keys.join(",")], { on: null, timeout: LIMITS_TIMEOUT }));
    } catch (e) {
      error = e.message;
      fresh = keys.map((provider) => ({ provider, windows: [], code: "cli", error: e.message }));
    }
    const now = Date.now();
    for (const r of fresh) asks[r.provider] = answered(asks[r.provider], r, now);
    setShared(LIMITS, { format: FORMAT, at: now, reports: merged(reports, fresh, enabled), asks, error });
  })().finally(() => { inFlight = null; });
  return inFlight;
}

// reachable are the other machines whose layout Herdr has: their limits and tokens are read too.
export const reachable = () => machines().filter((m) => m.name && m.layout === "ready").map((m) => /** @type {string} */ (m.name));

let machinesInFlight = null;

// fetchMachineLimits asks every machine Herdr reaches for the limits of the
// providers not turned off (machineProviders), with that machine's
// herdr-agents and sign-ins, on the same schedule and with the same waits
// after a refusal as here (toAsk, asking, answered, merged), and shares them
// (shared MACHINE_LIMITS). The asks are marked before the answers, so another
// copy of the panel does not ask too.
export function fetchMachineLimits({ force = false, detect = false } = {}) {
  // A call with its own reason to look (force, detect) runs after the one under way instead of joining it.
  if (machinesInFlight && (force || detect)) return machinesInFlight.catch(() => {}).then(() => fetchMachineLimits({ force, detect }));
  machinesInFlight ??= (async () => {
    const raw = shared(SETTINGS);
    const found = await findProviders();
    const interval = usageSettings(raw, found).interval;
    const keys = machineProviders(raw, found);
    const read = () => /** @type {Record<string, any>} */ ({ .../** @type {Record<string, any>} */ (shared(MACHINE_LIMITS) ?? {}) });
    const now = Date.now();
    // Nothing on: no machine is asked, and the waits after a refusal stay for
    // when it is on again. The Usage settings still look for sign-ins there (detect).
    if (!keys.length && !detect) return;
    await detectMachines(read, now);
    if (!keys.length) return;
    const plan = reachable()
      .map((machine) => /** @type {[string, string[]]} */ ([machine, toAsk({ format: FORMAT, asks: read()[machine]?.asks }, keys, interval, now, force)]))
      .filter(([, due]) => due.length > 0);
    if (!plan.length) return;
    const claimed = read();
    for (const [machine, due] of plan) {
      const asks = { ...claimed[machine]?.asks };
      for (const key of due) asks[key] = asking(asks[key], now);
      claimed[machine] = { ...claimed[machine], reports: claimed[machine]?.reports ?? [], asks };
    }
    setShared(MACHINE_LIMITS, claimed);
    const answers = await Promise.all(plan.map(async ([machine, due]) => {
      try {
        return { machine, fresh: (await cli(["limits", "-providers", due.join(",")], { on: machine, timeout: LIMITS_TIMEOUT })).reports };
      } catch (e) {
        return { machine, fresh: due.map((provider) => ({ provider, windows: [], code: "cli", error: e.message })) };
      }
    }));
    const state = read();
    const at = Date.now();
    for (const { machine, fresh } of answers) {
      const asks = { ...state[machine]?.asks };
      for (const r of fresh) asks[r.provider] = answered(asks[r.provider], r, at);
      state[machine] = { ...state[machine], asks, reports: merged(state[machine]?.reports ?? [], fresh, keys) };
    }
    setShared(MACHINE_LIMITS, state);
  })().finally(() => { machinesInFlight = null; });
  return machinesInFlight;
}

// detectMachines notes, every FOUND_TTL, which providers each reachable
// machine keeps a sign-in for (its limits detect): the Usage settings list
// them, so one signed in only there can be turned on.
async function detectMachines(read, now) {
  const due = reachable().filter((m) => !(now - (read()[m]?.detectedAt ?? 0) < FOUND_TTL));
  if (!due.length) return;
  const found = await Promise.all(due.map(async (machine) => {
    try {
      const { providers } = await cli(["limits", "detect"], { on: machine });
      return { machine, signedIn: providers.filter((p) => p.signed_in).map((p) => p.provider) };
    } catch {
      return { machine, signedIn: read()[machine]?.signedIn ?? [] };
    }
  }));
  const state = read();
  for (const { machine, signedIn } of found) state[machine] = { ...state[machine], signedIn, detectedAt: now };
  setShared(MACHINE_LIMITS, state);
}
