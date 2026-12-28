// herdr-agents on another machine: Agents settings install skills there with
// that machine's herdr-agents, by the version in use here.
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API, PINNED } from "./tools.js";

const { cli } = await import("./cli.js");

test("cli runs herdr-agents on the machine it is given", async () => {
  herdr.machines = [{ name: "vps", layout: "ready" }];
  const ran = [];
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [name, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "1.0.0", api: API }), stderr: "" };
    ran.push({ on: options.on ?? null, name, args, pinned: argv[1] === PINNED });
    return { code: 0, stdout: JSON.stringify({ ok: true }), stderr: "" };
  };
  assert.deepEqual(await cli(["skills", "status", "-agents", "claude"], { on: "vps" }), { ok: true });
  assert.deepEqual(await cli(["skills", "status", "-agents", "claude"], { on: null }), { ok: true });
  assert.deepEqual(ran.map((r) => [r.on, r.pinned, r.args[0]]), [["vps", true, "skills"], [null, false, "skills"]]);
});

test("an account's limits show once; other accounts and sign-ins that name none show per machine", async () => {
  const { machineExtras, machineProviders, merged, listed, signedInElsewhere, usageSettings } = await import("./usage.js");
  const local = [{ provider: "claude", account: "A", windows: [{}] }];
  const machines = {
    vps: { reports: [
      { provider: "claude", account: "A", windows: [{}] }, // the same account as here
      { provider: "codex", account: "C", windows: [{}] },
      { provider: "opencode", windows: [{}] }, // no account named
      { provider: "claude", code: "expired", windows: [] }, // an error row says nothing about limits
    ] },
    box: { reports: [{ provider: "codex", account: "C", windows: [{}] }, { provider: "claude", code: "unsupported", windows: [] }] },
    gone: { reports: [{ provider: "codex", account: "Z", windows: [{}] }] },
  };
  const all = ["claude", "codex", "opencode"];
  const got = machineExtras(local, machines, ["vps", "box"], all).map(({ machine, report }) => `${report.provider}@${machine}`);
  assert.deepEqual(got, ["codex@box", "opencode@vps"], "box comes first by name; vps's codex is box's account; a machine Herdr no longer reaches shows nothing");
  assert.deepEqual(machineExtras(local, machines, ["vps", "box"], ["claude"]), [], "a provider turned off shows from no machine");
  // A saved reading here or on the first machine must not hide a fresh one.
  for (const code of ["expired", "unavailable", "network", "rate_limited", "http", "cli"]) {
    const saved = merged(local, [{ provider: "claude", account: "A", code, windows: [] }], ["claude"]);
    assert.equal(saved[0].windows.length, 1);
    assert.deepEqual(machineExtras(saved, machines, ["vps"], ["claude"]).map((e) => e.machine), ["vps"], code);
    assert.deepEqual(machineExtras([], { box: { reports: saved }, vps: machines.vps }, ["box", "vps"], ["claude"]).map((e) => e.machine), ["box", "vps"], code);
  }
  // One that could not be read here has no numbers to show: the machine's are not hidden by it.
  const unread = [{ provider: "claude", account: "A", code: "network", windows: [] }];
  assert.deepEqual(machineExtras(unread, machines, ["vps"], ["claude"]).map((e) => e.machine), ["vps"]);
  // Machines are asked for the providers on here, by the same switches.
  const found = { providers: [{ key: "claude", signed_in: true }, { key: "codex", signed_in: false }, { key: "opencode", signed_in: false }] };
  assert.deepEqual(machineProviders({}, found), ["claude"]);
  assert.deepEqual(machineProviders({ providers: { codex: true, claude: false } }, found), ["codex"]);
  // One signed in only on a machine is listed in the Usage settings, to be turned on and off.
  const elsewhere = signedInElsewhere({ vps: { signedIn: ["codex"] }, gone: { signedIn: ["opencode"] } }, ["vps"]);
  assert.deepEqual(elsewhere, ["codex"]);
  assert.deepEqual(listed(found, usageSettings({}, found), elsewhere).map((p) => p.key), ["claude", "codex"]);
  // A report a machine has not renewed for a while is not shown as its limits.
  const old = { vps: { reports: [{ provider: "codex", windows: [{}], fetched_at: "2026-12-01T00:00:00Z" }] } };
  assert.deepEqual(machineExtras([], old, ["vps"], ["codex"], Date.parse("2026-12-02T00:00:00Z")), []);
  assert.equal(machineExtras([], old, ["vps"], ["codex"], Date.parse("2026-11-30T00:00:00Z")).length, 1);
});

test("tokens of other machines join this computer's, their folders named with the machine", async () => {
  const { withMachines } = await import("./stats.js");
  const local = { rows: [{ day: "2026-12-10", provider: "claude", project: "/Users/me/shop" }], since: "2026-12-04" };
  const got = withMachines(local, [
    { machine: "vps", tokens: { rows: [{ day: "2026-12-11", provider: "codex", project: "/home/me/shop" }], since: "2026-12-01", pricing_error: "offline" } },
    { machine: "box", error: "herdr-agents is not installed" },
  ]);
  assert.deepEqual(got.rows.map((r) => r.project), ["/Users/me/shop", "vps:/home/me/shop"]);
  assert.equal(got.since, "2026-12-01");
  assert.equal(got.pricing_error, null, "costs here are fine");
  assert.deepEqual(got.machine_errors, ["vps: no cost estimate (offline)", "box: herdr-agents is not installed"]);
});

test("a failed remote CLI call cannot confirm the Claude account", async () => {
  const { fetchMachineLimits } = await import("./cli.js");
  herdr.machines = [{ name: null, layout: "ready" }, { name: "vps", layout: "ready" }, { name: "old", layout: "unavailable" }];
  herdr.shared["agents.limits.found"] = { at: Date.now(), providers: [{ key: "claude", signed_in: true }], error: null };
  herdr.shared["agents.limits.machines"] = { vps: { asks: {}, reports: [{ provider: "claude", windows: [{}] }] } };
  const ran = [];
  let fail = false;
  let claimed = null;
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "1.0.0", api: API }), stderr: "" };
    if (args.join(" ") === "limits detect") return { code: 0, stdout: JSON.stringify({ providers: [{ provider: "claude", signed_in: true }, { provider: "codex", signed_in: true }] }), stderr: "" };
    // The ask is marked before its answer: another copy of the panel skips it.
    claimed ??= herdr.shared["agents.limits.machines"].vps?.asks?.claude ?? null;
    ran.push({ on: options.on ?? null, args });
    if (fail) return { code: 1, stdout: "", stderr: "herdr-agents: boom\n" };
    return { code: 0, stdout: JSON.stringify({ reports: [{ provider: "claude", account: "B", windows: [{ name: "5h" }] }] }), stderr: "" };
  };
  await fetchMachineLimits();
  assert.deepEqual(ran.map((r) => [r.on, r.args.join(" ")]), [["vps", "limits -providers claude"]], "only machines Herdr reaches; not this computer; the providers on here");
  assert.ok(claimed?.at, "claimed before the answer");
  assert.deepEqual(herdr.shared["agents.limits.machines"].vps.signedIn, ["claude", "codex"], "the machine's sign-ins are noted");
  assert.equal(herdr.shared["agents.limits.machines"].vps.reports[0].account, "B");
  await fetchMachineLimits();
  assert.equal(ran.length, 1, "not again before the interval");
  fail = true;
  await fetchMachineLimits({ force: true });
  const vps = herdr.shared["agents.limits.machines"].vps;
  assert.equal(vps.reports[0].account, undefined);
  assert.deepEqual(vps.reports[0].windows, []);
  assert.equal(vps.reports[0].code, "cli");
  // Refused: a forced ask still waits.
  fail = false;
  const before = ran.length;
  herdr.shared["agents.limits.machines"].vps.asks.claude = { at: Date.now(), failures: 1, refused: true, until: Date.now() + 60_000 };
  await fetchMachineLimits({ force: true });
  assert.equal(ran.length, before, "a refused provider is not asked again before its wait");
  herdr.shared["agents.limits.settings"] = { providers: { claude: false } };
  await fetchMachineLimits({ force: true });
  assert.equal(ran.length, before, "nothing on: nothing asked");
  assert.ok(herdr.shared["agents.limits.machines"].vps.asks.claude.refused, "and the wait after the refusal stays");
});

test("an agent signed in only on another machine shows no 'not signed in' row here", async () => {
  const { shownHere } = await import("./usage.js");
  assert.equal(shownHere({ provider: "codex", code: "signed_out", windows: [] }, ["codex"]), false);
  assert.equal(shownHere({ provider: "codex", code: "signed_out", windows: [] }, []), true, "signed in nowhere: the row says so");
  assert.equal(shownHere({ provider: "codex", windows: [{}] }, ["codex"]), true);
  assert.equal(shownHere({ provider: "claude", code: "unsupported", windows: [] }, []), false);
});

test("with every limit off no machine is asked, unless the Usage settings look for sign-ins", async () => {
  const { fetchMachineLimits } = await import("./cli.js");
  herdr.machines = [{ name: "box", layout: "ready" }];
  herdr.shared = {
    "agents.limits.found": { at: Date.now(), providers: [{ key: "claude", signed_in: false }], error: null },
    "agents.limits.settings": {},
  };
  const ran = [];
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "1.0.0", api: API }), stderr: "" };
    ran.push([options.on ?? null, args.join(" ")]);
    return { code: 0, stdout: JSON.stringify({ providers: [{ provider: "claude", signed_in: true }] }), stderr: "" };
  };
  await fetchMachineLimits({ force: true });
  assert.deepEqual(ran, [], "nothing on: nothing asked, nothing installed there");
  await fetchMachineLimits({ detect: true });
  assert.deepEqual(ran, [["box", "limits detect"]]);
  assert.deepEqual(herdr.shared["agents.limits.machines"].box.signedIn, ["claude"]);
});

test("a look for sign-ins asked while another look runs is not lost in it", async () => {
  const { fetchMachineLimits } = await import("./cli.js");
  herdr.machines = [{ name: "box", layout: "ready" }];
  herdr.shared = {
    "agents.limits.found": { at: Date.now(), providers: [{ key: "claude", signed_in: false }], error: null },
    "agents.limits.settings": {},
  };
  const ran = [];
  herdr.exec = async (_cmd, argv, options = {}) => {
    const [, ...rest] = argv.slice(2);
    const args = argv[1] === PINNED ? rest.slice(2) : rest;
    if (args[0] === "version") return { code: 0, stdout: JSON.stringify({ version: "1.0.0", api: API }), stderr: "" };
    ran.push(args.join(" "));
    return { code: 0, stdout: JSON.stringify({ providers: [] }), stderr: "" };
  };
  await Promise.all([fetchMachineLimits(), fetchMachineLimits({ detect: true })]);
  assert.deepEqual(ran, ["limits detect"], "the tick asked nothing; the settings' look ran after it");
});
