import { test } from "node:test";
import assert from "node:assert/strict";
import { activityTab, machineChoices, setDefault, setEnabled, settingsDialog, settingsRows, taskAgents, visibleAgents, visibleCache } from "./catalog.js";
import { DEFAULT_INTERVAL, FORMAT, answered, asking, byGroup, describe, hasPlanLimits, listed, merged, nextAsk, problem, railLevel, railText, resetAt, resetIn, seriesSlot, slots, toAsk, usageSettings, enabledProviders, waitMin, withChoice, windowLevel } from "./usage.js";
import { ActivityLog, bySpace, dayKey, diffAgents, durations, expired, lastStates, machineOf, parseLog, placeName, serial, serialize, span } from "./activity.js";
import { compact, days, money, summarize } from "./stats.js";
import { Actions, action, cliArgs, rows } from "./skills.js";

process.env.TZ = "UTC";

const agent = (key, installed = true, name = key) => ({ key, name, installed, run: [key] });

test("visibleAgents drops turned-off agents and puts the default first", () => {
  const list = [agent("claude"), agent("codex"), agent("pi")];
  assert.deepEqual(visibleAgents(list, ["codex"], "pi").map((a) => a.key), ["pi", "claude"]);
  assert.deepEqual(visibleAgents(list, null, "codex").map((a) => a.key), ["codex", "claude", "pi"]);
  assert.deepEqual(visibleAgents(list, undefined, "gone").map((a) => a.key), ["claude", "codex", "pi"]);
  // A default that is turned off is not shown.
  assert.deepEqual(visibleAgents(list, ["pi"], "pi").map((a) => a.key), ["claude", "codex"]);
});

test("turning the default agent off clears the default", () => {
  assert.deepEqual(setEnabled([], "codex", "codex", false), { disabled: ["codex"], preferred: null });
  assert.deepEqual(setEnabled(["pi", "codex"], "claude", "codex", true), { disabled: ["pi"], preferred: "claude" });
  assert.deepEqual(setDefault(["codex"], null, "codex"), { disabled: [], preferred: "codex" });
  assert.deepEqual(setDefault([], "codex", "codex"), { disabled: [], preferred: null });
});

test("settingsRows lists installed agents first, by name", () => {
  const out = settingsRows([agent("zed", true, "Zed"), agent("amp", false, "Amp"), agent("bob", true, "Bob")], ["zed"], "bob");
  assert.deepEqual(out.map((a) => [a.key, a.enabled, a.preferred]), [["bob", true, true], ["zed", false, false], ["amp", true, false]]);
});

const programs = [
  { key: "codex", name: "Codex", icon: "icons/codex.svg", tint: false, installed: true },
  { key: "claude", name: "Claude Code", icon: "icons/claude.svg", tint: false, installed: false },
  { key: "opencode", name: "OpenCode", icon: "icons/opencode.svg", tint: true, installed: true },
];
const detected = [{ provider: "claude", signed_in: true }, { provider: "codex", signed_in: false }, { provider: "opencode", signed_in: true }, { provider: "next", signed_in: false }];
const found = { at: 0, providers: describe(detected, programs), error: null };

test("describe keeps herdr-agents' order and takes Herdr's name and icon", () => {
  assert.deepEqual(found.providers.map((p) => [p.key, p.name, p.icon, p.tint, p.signed_in, p.installed]), [
    ["claude", "Claude Code", "icons/claude.svg", false, true, false],
    ["codex", "Codex", "icons/codex.svg", false, false, true],
    ["opencode", "OpenCode", "icons/opencode.svg", true, true, true],
    ["next", "next", null, false, false, false],
  ]);
});

test("usage settings turn on the agents signed in here, every 5 minutes", () => {
  assert.equal(DEFAULT_INTERVAL, 5);
  assert.deepEqual(usageSettings(undefined, undefined), { providers: {}, interval: 5 });
  const s = usageSettings(undefined, found);
  assert.deepEqual(s.providers, { claude: true, codex: false, opencode: true, next: false });
  assert.deepEqual(enabledProviders(s), ["claude", "opencode"]);
  assert.equal(usageSettings({ interval: 15 }, found).interval, 15);
  assert.equal(usageSettings({ interval: 7 }, found).interval, 5);
});

test("the person's choice wins over the sign-in, and only choices are saved", () => {
  const raw = withChoice(withChoice(undefined, "claude", false, true), "codex", true, false);
  assert.deepEqual(raw, { providers: { claude: false, codex: true } });
  assert.deepEqual(enabledProviders(usageSettings(raw, found)), ["codex", "opencode"]);
  // An agent that signs in later is on: nothing was saved for it.
  const later = { ...found, providers: found.providers.map((p) => (p.key === "next" ? { ...p, signed_in: true } : p)) };
  assert.deepEqual(enabledProviders(usageSettings(raw, later)), ["codex", "opencode", "next"]);
  assert.equal(withChoice({ interval: 10 }, "claude", true, true).interval, 10);
});

test("a choice back to the default is dropped: the agent follows its sign-in again", () => {
  const off = withChoice(undefined, "claude", false, true);
  const back = withChoice(off, "claude", true, true);
  assert.deepEqual(back, { providers: {} });
  // Claude signs out later: it goes off by itself.
  const signedOut = { ...found, providers: found.providers.map((p) => (p.key === "claude" ? { ...p, signed_in: false } : p)) };
  assert.deepEqual(enabledProviders(usageSettings(back, signedOut)), ["opencode"]);
  assert.deepEqual(withChoice({ providers: { codex: true }, interval: 1 }, "codex", false, false), { providers: {}, interval: 1 });
});

test("an agent without a plan that has limits is left out of the sidebar", () => {
  assert.equal(hasPlanLimits({ provider: "opencode", code: "unsupported", windows: [] }), false);
  assert.equal(hasPlanLimits({ provider: "codex", code: "signed_out", windows: [] }), true);
  assert.equal(hasPlanLimits({ provider: "claude", windows: [] }), true);
  assert.equal(hasPlanLimits(undefined), true);
});

test("Usage settings list the agents that are on, signed in or installed", () => {
  assert.deepEqual(listed(found, usageSettings(undefined, found)).map((p) => p.key), ["claude", "codex", "opencode"]);
  assert.deepEqual(listed(found, usageSettings(withChoice(undefined, "next", true, false), found)).map((p) => p.key), ["claude", "codex", "opencode", "next"]);
  assert.deepEqual(listed(undefined, usageSettings(undefined, undefined)), []);
});

test("an agent keeps its color slot by its place among the agents found", () => {
  assert.equal(seriesSlot(found.providers, "claude"), 0);
  assert.equal(seriesSlot(found.providers, "opencode"), 2);
  assert.equal(seriesSlot(found.providers, "gemini"), 4);
  assert.equal(seriesSlot(undefined, "claude"), 0);
});

test("a refusal doubles the wait up to an hour and keeps Retry-After", () => {
  const now = 1_000_000;
  assert.equal(waitMin(5, 0), 5);
  assert.equal(waitMin(5, 3), 40);
  assert.equal(waitMin(5, 9), 60);
  assert.equal(waitMin(90, 4), 90);
  const once = answered(undefined, { code: "rate_limited" }, now);
  assert.deepEqual(once, { at: now, failures: 1, refused: true, until: now });
  assert.equal(nextAsk(once, 5), now + 10 * 60_000);
  const twice = answered(once, { code: "rate_limited", retry_after: 7200 }, now);
  assert.equal(twice.failures, 2);
  assert.equal(nextAsk(twice, 5), now + 7_200_000);
  assert.equal(nextAsk(answered(undefined, { code: "network" }, now), 1), now + 2 * 60_000);
  // Errors that do not refuse the ask do not back off.
  assert.equal(answered(undefined, { code: "expired" }, now).failures, 0);
  assert.equal(answered(undefined, { code: "cli" }, now).refused, false);
});

test("after a refusal the wait comes back one step per answer, not at once", () => {
  // The 429 came back because one success reset the wait to the interval.
  const now = 1_000_000;
  let ask = answered(undefined, { code: "rate_limited" }, now);
  ask = answered(ask, { code: "rate_limited" }, now);
  assert.equal(ask.failures, 2);
  ask = answered(ask, { code: "" }, now);
  assert.deepEqual(ask, { at: now, failures: 1, refused: false, until: 0 });
  assert.equal(nextAsk(ask, 5), now + 10 * 60_000);
  ask = answered(ask, { code: "" }, now);
  assert.equal(nextAsk(ask, 5), now + 5 * 60_000);
});

test("Claude retries offline on schedule but respects Retry-After", () => {
  const now = 1_000_000;
  const due = (claude, ms, force = false) => toAsk({ format: FORMAT, asks: { claude } }, ["claude"], 5, now + ms, force);
  let ask;
  for (const code of ["network", "network", "unavailable"]) {
    ask = answered(ask, { provider: "claude", code }, now);
    assert.deepEqual(due(ask, 1), []);
    assert.deepEqual(due(ask, 1, true), ["claude"]);
    assert.deepEqual(due(ask, 5 * 60_000), ["claude"]);
  }
  ask = answered(ask, { provider: "claude", code: "rate_limited", retry_after: 900 }, now);
  assert.deepEqual(due(ask, 14 * 60_000, true), []);
  assert.deepEqual(due(ask, 15 * 60_000), ["claude"]);
  assert.equal(answered(undefined, { provider: "codex", code: "network" }, now).refused, true);
});

test("an offline moment keeps the wait Claude built up after refusals", () => {
  const now = 1_000_000;
  let ask;
  for (let i = 0; i < 3; i++) ask = answered(ask, { provider: "claude", code: "rate_limited" }, now);
  for (const code of ["network", "unavailable", "expired"]) {
    ask = answered(ask, { provider: "claude", code }, now);
    assert.equal(nextAsk(ask, 5), now + 40 * 60_000, code);
  }
  ask = answered(ask, { provider: "claude" }, now);
  assert.equal(nextAsk(ask, 5), now + 20 * 60_000);
});

test("a Claude sign-in that cannot be renewed is tried less often and says what to do", () => {
  const now = 1_000_000;
  const expired = { provider: "claude", code: "expired" };
  const waits = [];
  let ask;
  for (let i = 0; i < 4; i++) {
    ask = answered(ask, expired, now);
    waits.push((nextAsk(ask, 5) - now) / 60_000);
  }
  assert.deepEqual(waits, [10, 20, 20, 20]);
  assert.deepEqual(toAsk({ format: FORMAT, asks: { claude: ask } }, ["claude"], 5, now + 1, true), ["claude"], "Refresh now still asks");
  assert.equal(problem(expired), "Sign-in expired: start the agent");
});

test("toAsk asks each provider on its own schedule", () => {
  const now = 10_000_000;
  const enabled = ["claude", "codex"];
  assert.deepEqual(toAsk(undefined, enabled, 5, now), enabled);
  // State of an older format is asked again at once.
  assert.deepEqual(toAsk({ format: FORMAT - 1, asks: { claude: { at: now, failures: 0 } } }, enabled, 5, now), enabled);
  const state = {
    format: FORMAT,
    asks: {
      claude: answered(undefined, { code: "rate_limited", retry_after: 600 }, now - 60_000),
      codex: answered(undefined, { code: "" }, now - 6 * 60_000),
    },
  };
  // Claude waits after its 429; Codex is due and is asked alone.
  assert.deepEqual(toAsk(state, enabled, 5, now), ["codex"]);
  // Refresh now asks Codex, but never a provider that still waits after a refusal.
  state.asks.codex = answered(undefined, { code: "" }, now);
  assert.deepEqual(toAsk(state, enabled, 5, now), []);
  assert.deepEqual(toAsk(state, enabled, 5, now, true), ["codex"]);
  assert.deepEqual(toAsk(state, enabled, 5, now + 8 * 60_000), ["codex"]);
  assert.deepEqual(toAsk(state, enabled, 5, now + 9 * 60_000), ["claude", "codex"]);
  // A new interval applies at once.
  assert.deepEqual(toAsk(state, enabled, 1, now + 60_000), ["codex"]);
  // A provider being asked is not asked again by another copy of the panel.
  const marked = { format: FORMAT, asks: { codex: asking(undefined, now) } };
  assert.deepEqual(toAsk(marked, ["codex"], 1, now + 1000), []);
  assert.deepEqual(asking(state.asks.claude, now + 5).failures, 1);
});

test("merged keeps the last numbers through a transient failure", () => {
  const w = [{ name: "5h", group: "session", used_percent: 40 }];
  const last = [
    { provider: "claude", account: "A", plan: "max", windows: w, fetched_at: "t0" },
    { provider: "codex", plan: "plus", windows: w, fetched_at: "t0" },
  ];
  const limited = { provider: "claude", account: "A", windows: [], code: "rate_limited", retry_after: 0, fetched_at: "t1" };
  assert.deepEqual(merged(last, [limited], ["claude", "codex"]), [
    { ...limited, plan: "max", windows: w, fetched_at: "t0" },
    last[1],
  ]);
  // After a sign-in with another account the old one's numbers say nothing.
  const signedIn = [{ provider: "claude", account: "A", windows: w, fetched_at: "t0" }];
  const other = { provider: "claude", account: "B", windows: [], code: "network", fetched_at: "t1" };
  assert.deepEqual(merged(signedIn, [other], ["claude"]), [other]);
  assert.deepEqual(merged(signedIn, [{ ...other, account: "A" }], ["claude"])[0].windows, w, "the same account keeps them");
  // A sign-in problem clears the numbers; disabled providers go; order follows the providers.
  const expired = { provider: "codex", windows: [], code: "expired" };
  assert.deepEqual(merged(last, [expired], ["codex"]), [expired]);
  const fresh = { provider: "claude", windows: w, fetched_at: "t2" };
  assert.deepEqual(merged([], [fresh], ["codex", "claude"]), [fresh]);
});

test("Claude keeps the last reading only for the same account until recovery", () => {
  const last = { provider: "claude", account: "A", plan: "max", windows: [{ name: "5h", group: "session", used_percent: 14 }], fetched_at: "2026-12-10T12:00:00Z" };
  let reports = [last];
  for (const code of ["network", "expired", "unavailable", "rate_limited", "http", "cli"]) {
    const failure = { provider: "claude", account: "A", code, windows: [] };
    reports = merged(reports, [failure], ["claude"]);
    assert.deepEqual(reports, [{ ...last, code }]);
    assert.equal(railText(reports[0]), "*14");
    assert.ok(problem(reports[0]).includes(new Date(last.fetched_at).toLocaleString()));
    for (const account of ["B", ""]) {
      const other = { ...failure, account };
      assert.deepEqual(merged(reports, [other], ["claude"]), [other]);
    }
    const unknown = { ...last, account: "" };
    assert.deepEqual(merged([unknown], [failure], ["claude"]), [failure]);
    const anonymous = { ...failure, account: "" };
    assert.deepEqual(merged([unknown], [anonymous], ["claude"]), [anonymous]);
  }
  for (const code of ["signed_out", "unauthorized"]) {
    const refused = { provider: "claude", account: "A", code, windows: [] };
    assert.deepEqual(merged(reports, [refused], ["claude"]), [refused]);
  }
  const fresh = { ...last, fetched_at: "2026-12-10T12:15:00Z", windows: [{ group: "session", used_percent: 17 }] };
  assert.deepEqual(merged(reports, [fresh], ["claude"]), [fresh]);
  assert.equal(railText(fresh), "17");
  assert.equal(problem(fresh), null);
});

test("resetIn words the time left", () => {
  const now = Date.parse("2026-12-10T12:00:00Z");
  assert.equal(resetIn("2026-12-10T12:00:20Z", now), "<1m");
  assert.equal(resetIn("2026-12-10T12:42:00Z", now), "42m");
  assert.equal(resetIn("2026-12-10T13:40:00Z", now), "1h 40m");
  assert.equal(resetIn("2026-12-12T16:00:00Z", now), "2d 4h");
  assert.equal(resetIn(null, now), "");
});

const win = (name, group, used, extra = {}) => ({ name, group, used_percent: used, ...extra });

test("windowLevel takes the higher of the provider's word and the thresholds", () => {
  assert.equal(windowLevel(win("5h", "session", 95)), "critical");
  assert.equal(windowLevel(win("5h", "session", 70)), "warning");
  assert.equal(windowLevel(win("5h", "session", 10, { severity: "normal" })), "normal");
  assert.equal(windowLevel(win("7d", "weekly", 10, { severity: "warning" })), "warning");
  assert.equal(windowLevel(win("7d", "weekly", 10, { severity: "limit_reached" })), "critical");
  assert.equal(problem({ code: "" }), null);
  assert.equal(problem({ code: "expired" }), "Sign-in expired: start the agent");
  assert.equal(problem({ code: "unsupported" }), "No plan limits");
});

test("the narrow rail shows the session and the fullest weekly window", () => {
  const report = { windows: [
    win("5h", "session", 13, { active: true }),
    win("7d", "weekly", 8),
    win("7d Fable", "weekly", 30),
    win("7d Opus", "weekly", 2, { severity: "warning" }),
    win("7d cowork", "weekly", 1),
    win("Extra", "extra", 75),
  ] };
  const s = slots(report);
  assert.equal(s.session.name, "5h");
  assert.equal(s.weekly.name, "7d Fable");
  assert.equal(railText(report), "13·30");
  assert.equal(railLevel(report), "warning");
  const codex = { windows: [win("7d", "weekly", 9)] };
  assert.equal(slots(codex).session, null);
  assert.equal(railText(codex), "9");
  assert.equal(railText({ windows: [] }), "–");
});

test("byGroup orders session, weekly, extra, other and keeps the provider's order inside", () => {
  const out = byGroup([win("x", "other", 1), win("Extra", "extra", 1), win("7d", "weekly", 1), win("7d Fable", "weekly", 1), win("5h", "session", 1)]);
  assert.deepEqual(out.map((w) => w.name), ["5h", "7d", "7d Fable", "Extra", "x"]);
});

const live = (address, status, extra = {}) => ({ address, status, space_name: "api", tab_name: "1", program: { key: "claude" }, ...extra });

test("diffAgents records changes, new agents and agents that went away", () => {
  let { events, next } = diffAgents(new Map(), [live("t1", "working")], 1000);
  assert.deepEqual(events, [{ t: 1000, agent: "t1", space: "api", tab: "1", program: "claude", from: null, to: "working" }]);
  ({ events, next } = diffAgents(next, [live("t1", "working")], 2000));
  assert.deepEqual(events, []);
  ({ events, next } = diffAgents(next, [live("t1", "blocked"), live("t2", "idle")], 3000));
  assert.deepEqual(events.map((e) => [e.agent, e.from, e.to]), [["t1", "working", "blocked"], ["t2", null, "idle"]]);
  ({ events } = diffAgents(next, [live("t2", "idle")], 4000));
  assert.deepEqual(events.map((e) => [e.agent, e.from, e.to]), [["t1", "blocked", null]]);
});

test("durations add up time per status within the range", () => {
  const ev = [
    { t: 0, agent: "t1", from: null, to: "working", space: "api" },
    { t: 60_000, agent: "t1", from: "working", to: "blocked" },
    { t: 90_000, agent: "t1", from: "blocked", to: "working" },
    { t: 150_000, agent: "t1", from: "working", to: null },
    { t: 100_000, agent: "t2", from: null, to: "idle" },
  ];
  const out = durations(ev, 30_000, 200_000);
  assert.equal(out[0].agent, "t1");
  assert.deepEqual(out[0].ms, { working: 30_000 + 60_000, blocked: 30_000, done: 0, idle: 0 });
  assert.equal(out[0].space, "api");
  assert.deepEqual(out[1].ms.idle, 100_000);
});

test("log lines survive a round trip; broken lines are skipped", () => {
  const ev = [{ t: 1, agent: "a", to: "idle" }, { t: 2, agent: "b", to: null }];
  assert.deepEqual(parseLog(serialize(ev) + '{"t":3,"ag'), ev);
  assert.equal(serialize([]), "");
});

test("expired keeps the last days of files", () => {
  const names = ["2026-11-26.jsonl", "2026-11-27.jsonl", "2026-12-10.jsonl", "notes.txt"];
  assert.deepEqual(expired(names, "2026-12-10", 14), ["2026-11-26.jsonl"]);
  assert.equal(dayKey(Date.parse("2026-12-10T23:59:00Z")), "2026-12-10");
  assert.equal(span(45_000), "45s");
  assert.equal(span(3 * 3600_000 + 5 * 60_000), "3h 05m");
});

test("summarize groups tokens and keeps unpriced tokens apart", () => {
  const rows_ = [
    { day: "2026-12-09", provider: "claude", model: "opus", project: "/w/api", input: 10, output: 20, cache_read: 100, cache_write: 5, turns: 2, cost: 1.5 },
    { day: "2026-12-10", provider: "codex", model: "gpt", project: "/w/web/", input: 50, output: 5, cache_read: 0, cache_write: 0, turns: 1, cost: null },
    { day: "2026-12-10", provider: "claude", model: "opus", project: "/w/api", input: 1, output: 1, cache_read: 0, cache_write: 0, turns: 1, cost: 0.5 },
  ];
  const s = summarize(rows_, "2026-12-08", "2026-12-10");
  assert.equal(s.total.cost, 2);
  assert.equal(s.total.unpriced, 55);
  assert.deepEqual(s.days.map((d) => d.day), ["2026-12-08", "2026-12-09", "2026-12-10"]);
  assert.deepEqual(Object.keys(s.days[0].by), []);
  assert.equal(s.days[2].by.claude.cost, 0.5);
  assert.equal(s.models[0].model, "opus");
  assert.deepEqual(s.projects.map((p) => p.name), ["api", "web"]);
  assert.equal(s.providers.codex.turns, 1);
  assert.equal(days("2026-12-30", "2027-01-02").length, 4);
});

test("compact and money", () => {
  assert.equal(compact(950), "950");
  assert.equal(compact(1234), "1.2k");
  assert.equal(compact(56_000), "56k");
  assert.equal(compact(4_100_000), "4.1M");
  assert.equal(compact(2_000_000_000), "2.0B");
  assert.equal(money(3.456), "$3.46");
  assert.equal(money(548.9), "$549");
});

test("skill cells offer the action their state needs", () => {
  assert.equal(action("missing").label, "Install");
  assert.equal(action("outdated").label, "Update");
  assert.equal(action("installed").verb, "remove");
  assert.deepEqual(action("modified").args, ["-force"]);
  assert.deepEqual(cliArgs(action("modified"), "herdr-core", "claude"), ["skills", "install", "-skill", "herdr-core", "-target", "claude", "-force"]);
  const report = { targets: [
    { id: "agents", dir: "/h/.agents/skills", agents: [], skills: { "herdr-app": "missing", "herdr-core": "missing" } },
    { id: "claude", dir: "/h/.claude/skills", agents: ["claude"], skills: { "herdr-app": "outdated", "herdr-core": "installed" } },
  ] };
  const r = rows(report, { claude: "Claude Code" }, "/h");
  assert.equal(r[1].dir, "~/.claude/skills");
  assert.deepEqual(r[1].agents, ["Claude Code"]);
});

// A failed action used to vanish: reading the folders again cleared its error.
test("a failed skill action keeps its error on its cell until the next action", async () => {
  const actions = new Actions();
  const running = actions.run("claude/herdr-app", () => Promise.reject(new Error("cannot write")));
  assert.equal(actions.busy, "claude/herdr-app");
  assert.equal(await running, false);
  assert.equal(actions.busy, null);
  assert.equal(actions.failure("claude/herdr-app"), "cannot write");
  assert.equal(actions.failure("agents/herdr-app"), null);
  assert.equal(await actions.run("agents/herdr-app", async () => {}), true);
  assert.equal(actions.failure("claude/herdr-app"), null);
});

test("visibleCache filters every machine's cached list", () => {
  const cache = { "": [agent("claude"), agent("codex")], vps: [agent("codex"), agent("pi")] };
  assert.deepEqual(Object.fromEntries(Object.entries(visibleCache(cache, ["codex"], "pi")).map(([m, l]) => [m, l.map((a) => a.key)])),
    { "": ["claude"], vps: ["pi"] });
  assert.equal(visibleCache(undefined, ["codex"], null), undefined);
});

const t0 = Date.parse("2026-12-10T10:00:00Z");

test("ActivityLog compares agents seen before the file was read", () => {
  const log = new ActivityLog(t0);
  log.observe([live("t1", "working")], t0 + 1);
  assert.deepEqual(log.writes(), []);
  log.load("");
  const [w] = log.writes();
  assert.equal(w.day, "2026-12-10");
  assert.deepEqual(parseLog(w.text).map((e) => [e.agent, e.from, e.to]), [["t1", null, "working"]]);
});

test("ActivityLog adds nothing on reload when no status changed", () => {
  const saved = serialize([{ t: t0, agent: "t1", from: null, to: "working", space: "api", tab: "1", program: "claude" }]);
  const log = new ActivityLog(t0 + 1000);
  log.load(saved);
  log.observe([live("t1", "working")], t0 + 2000);
  assert.deepEqual(log.writes(), []);
  log.observe([live("t1", "blocked")], t0 + 3000);
  assert.deepEqual(parseLog(log.writes()[0].text).map((e) => [e.from, e.to]), [[null, "working"], ["working", "blocked"]]);
});

test("ActivityLog stop ends every watched agent, and a restart starts them again", () => {
  const log = new ActivityLog(t0);
  log.load("");
  log.observe([live("t1", "working"), live("t2", "idle")], t0);
  log.stop(t0 + 60_000);
  const text = log.writes()[0].text;
  assert.deepEqual(parseLog(text).filter((e) => e.stop).map((e) => [e.agent, e.to]), [["t1", null], ["t2", null]]);
  assert.equal(lastStates(parseLog(text)).size, 0);
  const next = new ActivityLog(t0 + 120_000);
  next.load(text);
  next.observe([live("t1", "working")], t0 + 120_000);
  const events = parseLog(next.writes()[0].text);
  assert.deepEqual(events.at(-1), { t: t0 + 120_000, agent: "t1", space: "api", tab: "1", program: "claude", from: null, to: "working" });
  // The minute nothing watched is not counted.
  assert.equal(durations(events, t0, t0 + 180_000)[0].ms.working, 60_000 + 60_000);
});

test("ActivityLog starts a new day with every agent's status at midnight", () => {
  const evening = Date.parse("2026-12-10T23:59:00Z");
  const log = new ActivityLog(evening);
  log.load("");
  log.observe([live("t1", "working")], evening);
  log.writes();
  log.observe([live("t1", "working")], evening + 120_000);
  const writes = log.writes();
  assert.deepEqual(writes.map((w) => w.day), ["2026-12-10", "2026-12-11"]);
  const today = parseLog(writes[1].text);
  assert.deepEqual(today.map((e) => [e.t, e.from, e.to]), [[Date.parse("2026-12-11T00:00:00Z"), "working", "working"]]);
  // A failed write is kept for the next try.
  log.failed(writes[0]);
  assert.deepEqual(log.writes().map((w) => w.day), ["2026-12-10"]);
});

test("activityTab finds the Activity tab of the shown space only", () => {
  const space = { tabs: [{ id: "a" }, { id: "b" }] };
  const panes = [{ tab: "a", mod: null }, { tab: "x", mod: "herdr-agents" }, { tab: "b", mod: "herdr-agents" }];
  assert.equal(activityTab(space, panes), "b");
  assert.equal(activityTab(space, panes.slice(0, 2)), null);
  assert.equal(activityTab(undefined, panes), null);
});

test("resetAt words when a window starts over, in local time", () => {
  const now = Date.parse("2026-12-10T12:00:00Z"); // a Thursday
  assert.equal(resetAt("2026-12-10T17:20:00Z", now), "17:20");
  assert.equal(resetAt("2026-12-12T07:05:00Z", now), "Sat 07:05");
  assert.equal(resetAt("2026-12-17T10:00:00Z", now), "Dec 17");
  assert.equal(resetAt(null, now), "");
  assert.equal(resetAt("not a time", now), "");
});

test("taskAgents offers installed agents not turned off and picks the default one", () => {
  const list = [
    { key: "claude", installed: true, run: ["claude"] },
    { key: "codex", installed: true, run: ["codex"] },
    { key: "pi", installed: false, run: ["pi"] },
    { key: "amp", installed: true, run: ["amp"] },
  ];
  const { agents, selected } = taskAgents(list, ["amp"], "codex");
  assert.deepEqual(agents.map((a) => a.key), ["codex", "claude"]);
  assert.equal(selected, "codex");
  assert.equal(taskAgents(list, [], null).selected, null);
  assert.equal(taskAgents(list, [], "pi").selected, null, "an agent that is not installed starts nothing");
  assert.equal(taskAgents(list, [], "pi").missing, "pi", "and the dialog can say so");
  assert.equal(taskAgents(list, [], "codex").missing, null);
  assert.equal(taskAgents(list, [], null).missing, null, "no default, nothing missing");
  assert.deepEqual(taskAgents([], [], "codex"), { agents: [], selected: null, missing: "codex" });
});

test("settingsDialog opens Agents settings at a tab", () => {
  assert.deepEqual(settingsDialog("usage"), { mod: "herdr-agents", kind: "dialog", width: 640, props: { view: "settings", tab: "usage" } });
  assert.deepEqual(settingsDialog().props, { view: "settings" });
});

test("serial runs calls one after another, even when an earlier one is slower or fails", async () => {
  const order = [];
  let n = 0;
  const run = serial(async () => {
    const i = ++n;
    await new Promise((r) => setTimeout(r, i === 1 ? 30 : 1));
    order.push(i);
    if (i === 2) throw new Error("write failed");
  });
  const calls = [run(), run().catch(() => order.push("caught")), run()];
  await Promise.all(calls);
  assert.deepEqual(order, [1, 2, "caught", 3]);
});

test("agents of one space name on two machines are two groups, each named with its machine", () => {
  assert.equal(machineOf("vps/t7"), "vps");
  assert.equal(machineOf("t7"), null);
  assert.equal(placeName("shop", "t1"), "shop");
  assert.equal(placeName("shop", "vps/t1"), "shop · vps");
  const groups = bySpace([
    { address: "t1", space_name: "shop" },
    { address: "vps/t2", space_name: "shop" },
    { address: "t3", space_name: "shop" },
  ]);
  assert.deepEqual(groups.map(([label, list]) => [label, list.map((a) => a.address)]), [["shop", ["t1", "t3"]], ["shop · vps", ["vps/t2"]]]);
});

test("machineChoices offers this computer, the machines Herdr reaches, and the picked one even when it went away", () => {
  const list = [{ name: null, layout: "ready" }, { name: "vps", layout: "ready" }, { name: "old", layout: "unavailable" }];
  assert.deepEqual(machineChoices(list, null), [null, "vps"]);
  assert.deepEqual(machineChoices(list, "old"), [null, "vps", "old"]);
  assert.deepEqual(machineChoices([{ name: null, layout: "ready" }], "gone"), [null, "gone"]);
});
