import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { registerHooks } from "node:module";
import { tmpdir } from "node:os";
import "../../tools/fakes/hooks.mjs";
import { fake } from "../../tools/fakes/herdr.mjs";
import { parseStatus, label, color, summary } from "./state.js";

const fixture = name => JSON.parse(readFileSync(new URL(`./fixtures/${name}.json`, import.meta.url)));
const bot = fixture("show"), card = fixture("inbox-tidy"), history = fixture("history"), diff = fixture("history-diff");
const [night, edit, owner, undo, undone, first] = history;
// Local time, without the fixture's offset: the panel words it as Dec 9 in any time zone.
undo.time = undone.undoneAt = "2026-12-09T14:05:00";
const source = {
  herdr: `export const terminals = () => globalThis.__herdrFake.terminals ?? [], hc = () => globalThis.__herdrFake.daemon, window = () => ({ platform: 'macos' });
    export const checking = () => !!globalThis.__herdrFake.checking;
    export const knownAgents = async () => globalThis.__herdrFake.known;
    export const layout = () => globalThis.__herdrFake.layout;
    export const readTextFile = path => globalThis.__herdrFake.read(path);`,
  "gpui-kit": "export const div = globalThis.__herdrFake.element;",
  "gpui-base": `const el = globalThis.__herdrFake.element;
    export const h_flex = el, v_flex = el, Switch = { new: id => el().id(id) }, Popover = Switch;
    export const ScrollHandle = { new: () => ({ scroll_to_item() {} }) };
    export const v_virtual_list = (id, count, height, key, draw) => el().children(draw({start:0,end:count}));`,
};

// Exercise the actual controls, including conditional buttons and deferred diff rows.
fake.element = () => {
  let id, disabled;
  const el = new Proxy({}, { get(_, key) {
    return (...args) => {
      const [value, fn] = args;
      if (key === "id") id = value;
      if (key === "tooltip" && id) fake.tooltips.set(id, value);
      if (key === "disabled") disabled = value;
      if (key === "when" && value) fn(el);
      if (key === "child" && typeof value === "string") fake.text.push(value);
      if (!disabled && ["on_click", "on_change", "on_open_change"].includes(key)) fake.actions.set(id, value);
      if (key === "on_key_down") fake.actions.set(id + "-key", value);
      return el;
    };
  } });
  return el;
};
registerHooks({ resolve(name, ctx, next) {
  if (name.startsWith("./") && ctx.parentURL.endsWith("?reload")) return next(name + "?reload", ctx);
  if (!(name in source)) return next(name, ctx);
  const file = new URL(`../../tools/fakes/${name}.mjs`, import.meta.url);
  return { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(`export * from "${file}";` + source[name]) };
} });
const { Dialog } = await import("./dialog.js");
const { Panel } = await import("./panel.js");
const { Button, feed } = await import("./button.js");

const cx = { notify() {}, stop_propagation() {}, timer: { after() {} }, spawn(fn) { fn(this); }, focus_handle: () => ({ focus() {}, is_focused: () => false }) };
const flush = () => new Promise(resolve => setImmediate(resolve));
const ok = data => ({ code: 0, stdout: JSON.stringify(data) });
const error = (code, message) => ({ code, stderr: JSON.stringify({ error: { message } }) });

function respond(handler = () => null, models = () => ok({ models: [] })) {
  const calls = [];
  fake.specs = fixture("agents");
  fake.known = [{ key: "codex", name: "Codex", installed: true }, { key: "claude", name: "Claude Code", installed: true }];
  fake.shared["agents.default"] = null;
  fake.shared["agents.disabled"] = [];
  fake.exec = async (_, flags) => {
    if (flags.at(-1) === "version") return ok(fixture("version"));
    const args = flags.slice(4);
    if (flags[2] === "ws") return args[0] === "-C" ? models(args)
      : ok(fake.specs);
    calls.push(args);
    const result = handler(args);
    if (result) return result;
    const name = args[1] === "-json" ? args[0] : args[0] + "-" + args[1];
    if (name === "doctor") return ok({ agent: args.at(-1), status: "signed_in" });
    if (name === "inbox-show") return ok(card);
    if (name === "history") return ok(history);
    if (name === "send") return ok({ id: "r_reply" });
    return ok(fixture(name));
  };
  return calls;
}
function setup(handler, models) {
  const calls = respond(handler, models);
  const raw = fixture("status");
  feed.status = parseStatus(JSON.stringify(raw), Date.parse(raw.daemon.tickAt));
  return calls;
}
function withBotRole(key) {
  const spec = fake.specs.find(s => s.key === key);
  spec.roles.push("bot");
  delete spec.unavailable.bot;
}

function draw(view) {
  fake.text = [];
  fake.tooltips = new Map();
  fake.actions = new Map();
  view.render({}, cx);
  return fake.text.join("\n");
}
async function click(view, id, value = {}) {
  draw(view);
  assert.ok(fake.actions.has(id), `Missing ${id} in ${[...fake.actions.keys()]}`);
  fake.actions.get(id)(value, cx);
  await flush();
  return draw(view);
}
async function dialog(section = "memory") {
  const d = new Dialog({ section, bot: bot.id, overlay: "test" }, cx);
  await flush();
  draw(d);
  return d;
}
async function inbox(id = card.id) {
  fake.shared["bots.view"] = { page: "inbox", id, bot: bot.id };
  const p = new Panel();
  draw(p);
  await flush();
  draw(p);
  return p;
}

test("history loads on demand, follows canUndo and shows each file from its own first hunk", async () => {
  const calls = setup();
  const d = await dialog();
  assert.ok(!calls.some(a => a[0] === "history"));
  const text = await click(d, "history");
  assert.match(text, /3,828 \/ 6,000 characters · 41 lines/);
  assert.match(text, /4m 00s/);
  assert.match(text, /Undone Dec 9/);
  assert.deepEqual(history.map(r => r.canUndo), [true, true, true, false, false, false]);
  for (const r of [night, edit, owner, undo, undone, first]) {
    assert.ok(fake.actions.has("diff-" + r.id));
    assert.equal(fake.actions.has("undo-" + r.id), r.canUndo);
  }
  assert.deepEqual(calls.filter(a => a[0] === "history"), [["history", "-json", "-bot", bot.id]]);
  await click(d, "diff-" + night.id);
  assert.deepEqual(calls.at(-1), ["history", "diff", "-json", "-bot", bot.id, night.id]);
  assert.deepEqual(diff.map(f => f.path), night.paths);
  assert.deepEqual(diff.map(f => f.status), ["M", "A", "D"]);
  for (const [i, f] of diff.entries()) {
    const shown = await click(d, `path-${night.id}-${i}`);
    assert.ok(f.lines[0].startsWith("@@ "));
    for (const line of f.lines) assert.ok(shown.includes(line.startsWith("@@") ? line : line.slice(1)));
    for (const other of diff) if (other !== f) assert.ok(!shown.includes(other.lines[0]));
    assert.doesNotMatch(shown, /diff --git|-- a\/|\+\+ b\/|\/dev\/null/);
  }
  assert.equal(calls.filter(a => a[1] === "diff").length, 1);
});

test("history distinguishes an empty list, a read error and retained or expired runs", async () => {
  let response = ok([]);
  const completed = { id: edit.run, endedAt: new Date().toISOString() };
  setup(a => a[0] === "history" ? response : a[0] === "chats" ? ok({ conversations: [], runs: [completed] }) : null);
  const d = await dialog();
  assert.match(await click(d, "history"), /No results/);
  await click(d, "history");
  response = error(1, "Cannot read history");
  assert.doesNotMatch(await click(d, "history"), /No results/);
  assert.match(draw(d), /Cannot read history/);
  await click(d, "history");
  response = ok([undone, edit].map(r => ({ ...r, time: "2020-01-01T03:00:00Z" })));
  assert.doesNotMatch(await click(d, "history"), /Cannot read history/);
  assert.ok(!fake.actions.has("source-" + undone.id));
  await click(d, "source-" + edit.id);
  assert.equal(fake.shared["bots.view"].run, edit.run);
});

test("a failed run lookup leaves file history and its actions available", async () => {
  setup(a => a[0] === "chats" ? error(1, "Cannot read runs") : null);
  const d = await dialog();
  assert.match(await click(d, "history"), /Cannot read runs/);
  assert.ok(fake.actions.has("diff-" + edit.id));
  assert.ok(fake.actions.has("undo-" + edit.id));
  assert.ok(!fake.actions.has("source-" + edit.id));
});

test("Undo conflicts and other failures stay on their rows, only Ask sends the quoted multi-file diff", async () => {
  const calls = setup(a => a[0] === "undo" ? a.at(-1) === night.id
    ? error(4, "conflicting changes in MEMORY.md, memory/old.md") : error(1, "Cannot write SOUL.md") : null);
  const d = await dialog();
  await click(d, "history");
  await click(d, "undo-" + night.id);
  const shown = await click(d, "undo-" + owner.id);
  assert.match(shown, /MEMORY.md, memory\/old.md[\s\S]*Ask the bot to undo[\s\S]*memory\/import.md[\s\S]*Cannot write SOUL.md/);
  assert.ok(!fake.actions.has("ask-" + owner.id));
  assert.ok(!calls.some(a => a[0] === "send"));
  await click(d, "ask-" + night.id);
  const sent = calls.filter(a => a[0] === "send");
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0].slice(0, -1), ["send", "-json", "-bot", bot.id, "-via", "panel", "-text"]);
  const [request, data] = sent[0].at(-1).split("\n<<<\n");
  assert.match(request, /undo/i);
  assert.match(data, /MEMORY.md[\s\S]*memory\/api.md[\s\S]*memory\/old.md[\s\S]*-Run ＜＜＜local＞＞＞ tests.\n>>>$/);
  assert.equal(fake.shared["bots.view"].run, "r_reply");
});

test("the full tidy card outlives its run, shows the warning and proposal and refreshes Undo", async () => {
  let entries = history;
  const calls = setup(a => {
    if (a[0] === "inbox") return ok({ ...card, read: true, at: "2020-01-01T03:04:00Z" });
    if (a[0] === "history" && a[1] !== "diff") return ok(entries);
    if (a[0] === "undo") { entries = [{ ...night, canUndo: false, undoneAt: undo.time }]; return ok({ id: undo.id }); }
  });
  const p = await inbox();
  const text = draw(p);
  assert.deepEqual(card.tidy, bot.tidy.last);
  assert.equal(card.tidy.history, night.id);
  for (const word of ["Updated", "Reviewer · Corrected", card.tidy.review.summary, "5,800 → 3,828 characters · 62 → 41 lines",
    "MEMORY.md shrank by 34%.", card.tidy.review.soul, "Open SOUL.md", "Diff", "Undo"]) assert.ok(text.includes(word), word);
  assert.ok(!calls.some(a => a[0] === "chats"));
  assert.match(await click(p, "diff-" + night.id), /@@ -3,4/);
  assert.match(await click(p, "undo-" + night.id), /Undone Dec 9/);
  assert.deepEqual(calls.filter(a => a[0] === "undo"), [["undo", "-json", "-bot", bot.id, night.id]]);
  assert.ok(!fake.actions.has("undo-" + night.id));
  assert.ok(fake.actions.has("diff-" + night.id));
});

test("unchanged summaries have neither Undo nor a warning, failures are errors", async () => {
  const tidy = { ...card.tidy, status: "unchanged", history: undefined, warning: false, after: card.tidy.before,
    review: { verdict: "reverted", summary: "No edits needed", soul: "" } };
  const calls = setup(() => ok({ ...card, tidy, body: tidy.review.summary }));
  const text = draw(await inbox());
  assert.match(text, /No changes[\s\S]*Reverted/);
  assert.doesNotMatch(text, /Undo|Diff|SOUL|shrank|Ask the bot/);
  assert.equal(calls.length, 1);
  for (const [status, title] of [["conflict", "Conflicting edits"], ["failed", "Failed"]]) {
    assert.equal(label(status), title);
    assert.equal(color({ blocked: "red" }, status), "red");
    setup(a => a[0] === "inbox" ? ok({ ...card, kind: "error", tidy: { status }, body: "Cannot apply changes" })
      : ok({ run: { id: card.run, status: "error", tidy: { status } } }));
    const failure = draw(await inbox());
    assert.match(failure, /Failed[\s\S]*Cannot apply changes[\s\S]*Open run/);
    assert.doesNotMatch(failure, /Undo|Diff|SOUL|shrank/);
  }
});

test("Memory explains both limit checks and shows a reset only when available", async () => {
  const data = fixture("show");
  data.tidy.last = { status: "skipped", reason: "limit", limitNote: "network unknown reset" };
  setup(a => a[0] === "show" ? ok(data) : null);
  const d = await dialog();
  assert.match(draw(d), /Limit reached · Could not fetch plan limits · Unknown limit reset time/);
  d.bot.tidy.last.limitNote = data.tidy.nextAt;
  assert.match(draw(d), /Limit reached · .*\d\d:\d\d/);
});

test("a missing manual job stops polling and releases Tidy now", async () => {
  const calls = setup(a => {
    if (a[0] === "tidy") return ok({ id: "r_lost" });
    if (a[0] === "chats") return error(3, "gone");
  });
  const d = await dialog();
  assert.match(await click(d, "tidy-now"), /No longer available/);
  assert.ok(fake.actions.has("tidy-now"));
  feed.status.daemon.tickAt = "next";
  draw(d);
  await flush();
  assert.equal(calls.filter(a => a[0] === "chats").length, 1);
});

async function pick(d, field, value) {
  await click(d, field + "-popup", true);
  return click(d, field + (value ? "-option-" + value : "-default"));
}

test("loading never blocks creation or selects a reviewer effort without evidence", async () => {
  let finish, reads = 0;
  const calls = setup(a => a[0] === "new" ? error(1, "Try again") : null, () => {
    reads++;
    return new Promise(resolve => { finish = resolve; });
  });
  const d = await dialog("new");
  assert.match(await click(d, "next"), /Loading models from Codex…/);
  assert.match(draw(d), /Choose a model to set effort\./);
  assert.ok(!fake.actions.has("profile-effort-popup"));
  assert.ok(fake.actions.has("create"));
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  d.purpose.set_value("Help");
  await pick(d, "profile-model", "");
  await click(d, "profile-model-popup", true);
  d.fields.search.set_value("custom");
  await click(d, "profile-model-use");
  assert.deepEqual(d.reviewer.profile, { agent: "codex", model: "custom" });
  await click(d, "create");
  assert.deepEqual(calls.at(-1).slice(-7), ["-review-agent", "codex", "-review-model", "custom", "-review-effort", "", "scout"]);
  finish(ok({ models: [{ id: "custom", name: "Custom", efforts: [{ id: "high" }] }] }));
  await flush();
  assert.equal(d.reviewer.profile.effort, "high");
  await click(d, "change-review");
  await pick(d, "review-model", "");
  await click(d, "create");
  assert.deepEqual(calls.at(-1).slice(-7), ["-review-agent", "codex", "-review-model", "", "-review-effort", "", "scout"]);
  assert.equal(reads, 1);
});

test("New bot and Reviewer offer the current model’s levels but save only explicit choices", async () => {
  const levels = ["low", "medium", "high", "xhigh", "max", "ultra", "persistent"];
  const models = [
    { id: "luna", name: "Luna", default: true, efforts: levels.slice(0, 5).map(id => ({ id })) },
    { id: "astra", name: "Astra", efforts: levels.map(id => ({ id })) },
  ];
  const calls = setup(a => a[0] === "new" ? error(1, "Try again") : null,
    () => ok({ models, agentDefault: { model: "astra", effort: "high" } }));
  const d = await dialog("new");
  await click(d, "next");
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  const text = await click(d, "profile-refresh");
  assert.match(text, /Agent default · Astra/);
  assert.match(text, /Agent default · high/);
  await click(d, "change-review");
  await click(d, "profile-effort-popup", true);
  assert.deepEqual(d.fields.options("effort").map(e => e.id), ["", ...levels]);
  assert.deepEqual(d.fields.profile, { agent: "codex" });
  assert.deepEqual(d.reviewer.profile, { agent: "codex" });
  assert.ok(!calls.some(a => ["new", "set"].includes(a[0])));
  await click(d, "profile-effort-option-persistent");
  await pick(d, "review-effort", "ultra");
  await click(d, "create");
  assert.deepEqual(calls.at(-1).slice(5), ["-agent", "codex", "-model", "", "-effort", "persistent",
    "-tidy=true", "-review-agent", "codex", "-review-model", "", "-review-effort", "ultra", "scout"]);
  await pick(d, "profile-model", "luna");
  assert.deepEqual(d.fields.options("effort").map(e => e.id), ["", ...levels.slice(0, 5)]);
  await click(d, "profile-model-popup", true);
  d.fields.search.set_value("private");
  const manual = await click(d, "profile-model-use");
  assert.match(manual, /private.*isn’t listed/);
  assert.doesNotMatch(manual, /Saved model/);
  assert.ok(!fake.actions.has("profile-effort-popup"));
});

test("Overview and Memory refresh without saving, even with a known agent default", async () => {
  for (const [section, field, prefix] of [["overview", "profile", "-"], ["memory", "review", "-review-"]]) {
    const saved = { ...bot, tidy: { ...bot.tidy, review: { agent: "codex" } } };
    const calls = setup(a => ["show", "set"].includes(a[0]) ? ok(saved) : null, () =>
      ok({ models: [{ id: "m", name: "M", efforts: [{ id: "high" }] }], agentDefault: { model: "m" } }));
    const d = await dialog(section);
    await click(d, field + "-refresh");
    await click(d, field + "-effort-popup", true);
    assert.ok(!calls.some(a => a[0] === "set"));
    await click(d, field + "-effort-option-high");
    assert.deepEqual(calls.filter(a => a[0] === "set").map(a => a.slice(4)),
      [[prefix + "agent", "codex", prefix + "model", "", prefix + "effort", "high"]]);
  }
});

test("old ws and unknown defaults never borrow levels from the recommended model", async () => {
  const models = [{ id: "m", name: "M", default: true, efforts: [{ id: "max" }] }];
  for (const agentDefault of [undefined, { model: "missing" }]) {
    setup(undefined, () => ok({ models, agentDefault }));
    const d = await dialog("overview");
    assert.match(draw(d), /Choose a model to set effort/);
    assert.ok(!fake.actions.has("profile-effort-popup"));
    assert.deepEqual(d.fields.options("effort").map(e => e.id), [""]);
  }
});

test("a configured effort outside the list is explained and never added to the options", async () => {
  setup(undefined, () => ok({ models: [{ id: "m", name: "M", efforts: [{ id: "low" }] }],
    agentDefault: { model: "m", effort: "max" } }));
  const d = await dialog("overview");
  assert.match(draw(d), /Configured effort ‘max’ isn’t listed/);
  assert.deepEqual(d.fields.options("effort").map(e => e.id), ["", "low"]);
});

test("model search matches name and ID, keeps order and descriptions, and commits only a confirmed choice", async t => {
  const { InputState } = await import("gpui-base");
  t.mock.method(InputState.prototype, "on", function (name, fn) { this[name] = fn; });
  const models = [
    { id: "a-1", name: "Bright", resolved: "full-name", description: "Fast model",
      efforts: [{ id: "ultra", description: "More time" }, { id: "low", description: "Less time" }] },
    { id: "a-2", name: "Slow", efforts: [{ id: "persistent" }] },
    { id: "plain", name: "Plain" },
  ];
  const calls = setup(a => a[0] === "set" ? ok(bot) : null, () => ok({ models }));
  withBotRole("claude");
  const d = await dialog("overview");
  const type = value => {
    d.fields.search.set_value(value);
    d.fields.search.change({}, cx);
    return draw(d);
  };
  const menu = await click(d, "profile-model-popup", true);
  assert.match(menu, /Agent default[\s\S]*Bright · a-1 · full-name\nFast model[\s\S]*Slow · a-2/);
  assert.match(type("bRi"), /Bright[\s\S]*Use “bRi”/);
  assert.ok(!fake.actions.has("profile-model-option-a-2"));
  assert.doesNotMatch(type("a-2"), /Use “|Bright/);
  assert.ok(fake.actions.has("profile-model-option-a-2"));
  await click(d, "profile-model-menu-key", { key: "escape" });
  assert.equal(d.fields.open, null);
  assert.ok(!calls.some(a => a[0] === "set"));
  await click(d, "profile-model-popup", true);
  type("a-");
  d.fields.search.submit({}, cx);
  await flush();
  assert.equal(d.fields.profile.model, "a-1");
  const levels = await click(d, "profile-effort-popup", true);
  assert.match(levels, /Agent default[\s\S]*ultra\nlow/);
  assert.doesNotMatch(levels, /More time|Less time/);
  assert.ok(fake.tooltips.get("profile-effort-option-ultra").includes("More time"));
  assert.doesNotMatch(levels, /persistent/);
  await click(d, "profile-effort-menu-key", { key: "down", keystroke: "down" });
  assert.match(await click(d, "profile-effort-menu-key", { key: "enter" }), /More time/);
  await pick(d, "profile-model", "a-1");
  assert.equal(d.fields.profile.effort, "ultra");
  await pick(d, "profile-model", "a-2");
  assert.deepEqual(d.fields.profile, { agent: "codex", model: "a-2" });
  const other = await click(d, "profile-effort-popup", true);
  assert.match(other, /persistent/);
  assert.doesNotMatch(other, /ultra|Less time/);
  await click(d, "profile-effort-option-persistent");
  assert.match(await pick(d, "profile-model", "plain"), /This model has no effort setting\./);
  await click(d, "claude");
  assert.deepEqual(calls.filter(a => a[0] === "set").map(a => a.slice(4)), [
    ["-agent", "codex", "-model", "a-1", "-effort", ""],
    ["-agent", "codex", "-model", "a-1", "-effort", "ultra"],
    ["-agent", "codex", "-model", "a-2", "-effort", ""],
    ["-agent", "codex", "-model", "a-2", "-effort", "persistent"],
    ["-agent", "codex", "-model", "plain", "-effort", ""],
    ["-agent", "claude", "-model", "", "-effort", ""],
  ]);
});

test("Overview serializes a model change and the next choice of effort", async () => {
  let finish;
  const calls = setup(a => {
    if (a[0] === "set") return a.at(-1) ? ok(bot) : new Promise(resolve => { finish = resolve; });
  }, () => ok({ models: [{ id: "m", name: "Model", efforts: [{ id: "max" }] }] }));
  const d = await dialog("overview");
  await pick(d, "profile-model", "m");
  await pick(d, "profile-effort", "max");
  assert.equal(calls.filter(a => a[0] === "set").length, 1);
  finish(ok(bot));
  await flush();
  assert.deepEqual(calls.filter(a => a[0] === "set").map(a => a.slice(4)), [
    ["-agent", "codex", "-model", "m", "-effort", ""],
    ["-agent", "codex", "-model", "m", "-effort", "max"],
  ]);
});

test("Memory keeps unlisted values, distinguishes an empty result from exit-zero errors, and accepts an explicit ID offline", async () => {
  const replies = [
    { models: [{ id: "sonnet", name: "Sonnet", efforts: [{ id: "low" }] }] },
    { models: [{ id: "other", name: "Other", efforts: [{ id: "max" }] }] },
    { models: [] },
    { models: [], code: "not_installed", error: "Missing binary" },
    { models: [], code: "signed_out", error: "Please log in" },
  ];
  const calls = setup(a => a[0] === "set" ? ok(bot) : null, () => ok(replies.shift()));
  const d = await dialog("memory");
  assert.match(draw(d), /Saved effort ‘high’ isn’t listed\. Kept until you change it\./);
  const missing = await click(d, "review-refresh");
  assert.match(missing, /Model ‘sonnet’ isn’t listed\. Kept until you change it\./);
  assert.match(missing, /high/);
  const efforts = await click(d, "review-effort-popup", true);
  assert.match(efforts, /Agent default/);
  assert.doesNotMatch(efforts, /max/);
  await click(d, "review-effort-popup", false);
  assert.match(await click(d, "review-refresh"), /Retry[\s\S]*No models listed\./);
  const absent = await click(d, "review-refresh");
  assert.match(absent, /Couldn’t load models on this computer\. Not installed\. Missing binary/);
  assert.doesNotMatch(absent, /isn’t listed|No models listed/);
  const offline = await click(d, "review-refresh");
  assert.match(offline, /Retry[\s\S]*Signed out\. Please log in/);
  assert.deepEqual(d.reviewer.profile, bot.tidy.review);
  await click(d, "review-model-popup", true);
  d.reviewer.search.set_value(" my/alias ");
  assert.match(draw(d), /Use “my\/alias”/);
  assert.ok(!calls.some(a => a[0] === "set"));
  await click(d, "review-model-use");
  assert.deepEqual(calls.filter(a => a[0] === "set"), [
    ["set", "-json", "-bot", bot.id, "-review-agent", "claude", "-review-model", "my/alias", "-review-effort", ""],
  ]);
  assert.equal(replies.length, 0);
});

test("a new reviewer follows supported models with high effort until edited independently", async () => {
  const levels = [{ id: "low" }, { id: "high" }];
  const calls = setup(a => a[0] === "new" ? error(2, 'review model "gpt-5": rejected') : null, args =>
    ok({ models: args.at(-2) === "claude" ? [{ id: "sonnet", name: "Sonnet", efforts: levels }, { id: "opus", name: "Opus", efforts: [{ id: "low" }] }]
      : [{ id: "gpt-5", name: "GPT-5", efforts: levels }] }));
  withBotRole("claude");
  const d = await dialog("new");
  await click(d, "next");
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  await click(d, "claude");
  await pick(d, "profile-model", "opus");
  assert.deepEqual(d.reviewer.profile, { agent: "claude", model: "opus" });
  await pick(d, "profile-model", "sonnet");
  await pick(d, "profile-effort", "low");
  assert.deepEqual(d.reviewer.profile, { agent: "claude", model: "sonnet", effort: "high" });
  assert.match(draw(d), /Claude Code · sonnet · high/);
  assert.ok(!fake.actions.has("review-codex"));
  await click(d, "profile-model-popup", true);
  await click(d, "profile-model-menu-key", { key: "tab" });
  assert.equal(d.fields.open, null);
  assert.equal(d.fields.profile.model, "sonnet");
  assert.match(await click(d, "change-review"), /Reviewer agent[\s\S]*Reviewer model[\s\S]*Reviewer effort/);
  await click(d, "review-codex");
  await pick(d, "review-model", "gpt-5");
  await pick(d, "review-effort", "low");
  await pick(d, "profile-model", "opus");
  const form = await click(d, "create");
  assert.match(form, /Reviewer model[\s\S]*review model "gpt-5": rejected[\s\S]*Reviewer effort/);
  assert.doesNotMatch(form, /Channels/);
  assert.match(form, /2 of 2 · From scratch/);
  assert.deepEqual(calls.filter(a => a[0] !== "doctor"), [["templates", "-json"], ["new", "-json", "-trust", "-name", "Scout", "-agent", "claude", "-model", "opus", "-effort", "",
    "-tidy=true", "-review-agent", "codex", "-review-model", "gpt-5", "-review-effort", "low", "scout"]]);
});

test("G.19 template checks are advisory and Back preserves the form before the first chat", async () => {
  const templates = fixture("templates");
  const calls = setup(a => a[0] === "chat" ? ok({ bot: fixture("new").id, conversation: "main" }) : null);
  const d = await dialog("new");
  const text = draw(d);
  assert.match(text, /1 of 2 · Choose a starting point[\s\S]*From scratch/);
  assert.match(text, /No automations\. Tell the bot what to do in your first chat\./);
  assert.doesNotMatch(text, /Requirements/);
  assert.ok(!fake.actions.has("create"));
  assert.deepEqual(templates.map(t => t.id), ["agent-watch", "pr-review", "standup"]);
  for (const t of templates) {
    assert.ok(text.includes(t.description));
    const selected = await click(d, "template-" + t.id);
    for (const r of t.requirements) {
      assert.ok(selected.includes(r.name));
      if (!r.ok) assert.ok(selected.includes(r.hint));
    }
    assert.match(selected, /You can finish setup in Home Chat before the trial\./);
    assert.doesNotMatch(selected, /Signed in/);
    assert.match(selected, t.requirements[0].ok ? /Ready/ : /Needs setup/);
  }
  await click(d, "next");
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  d.purpose.set_value("Review 'API' changes");
  await click(d, "back");
  assert.match(await click(d, "next"), /2 of 2 · Standup/);
  await click(d, "create");
  assert.deepEqual(calls.filter(a => a[0] !== "doctor"), [
    ["templates", "-json"], ["new", "-json", "-trust", "-name", "Scout", "-agent", "codex", "-model", "", "-effort", "", "-purpose", "Review 'API' changes",
      "-tidy=true", "-review-agent", "codex", "-review-model", "", "-review-effort", "", "-template", "standup", "scout"],
    ["chat", "-json", "-bot", fixture("new").id],
  ]);
});

test("Retry checks requirements again without changing the selected template", async () => {
  const templates = fixture("templates");
  const calls = setup(() => ok(templates));
  const d = await dialog("new");
  assert.match(await click(d, "template-pr-review"), /Install gh and run gh auth login/);
  templates[1].requirements[0].ok = true;
  assert.match(await click(d, "retry-templates"), /Ready/);
  assert.equal(d.template.id, "pr-review");
  assert.deepEqual(calls, [["templates", "-json"], ["templates", "-json"]]);
});

test("New bot picks the preferred or first installed bot agent and leaves an empty choice disabled", async () => {
  for (const [preferred, disabled, installed, want] of [
    ["claude", [], ["codex", "claude"], "claude"],
    ["codex", [], ["claude"], "claude"],
    ["codex", ["codex"], ["codex", "claude"], "claude"],
    ["codex", ["claude"], ["claude"], null],
    [null, [], [], null],
    [null, ["codex", "claude"], ["codex", "claude"], null],
  ]) {
    const calls = setup();
    fake.shared["agents.default"] = preferred;
    fake.shared["agents.disabled"] = disabled;
    fake.known.unshift({ key: "other", installed: true });
    for (const a of fake.known.slice(1)) a.installed = installed.includes(a.key);
    const d = await dialog("new");
    const text = await click(d, "next");
    assert.equal(d.fields.agent, want);
    assert.equal(d.reviewer.agent, want);
    assert.equal(fake.actions.has("create"), !!want);
    assert.ok(!fake.actions.has("other"));
    for (const key of disabled) assert.ok(!fake.actions.has(key));
    if (!want) {
      assert.match(text, /Install .*Codex.*Agents/);
      assert.ok(!calls.some(a => a[0] === "doctor"));
    } else {
      assert.deepEqual(calls.at(-1), ["doctor", "-json", "-agent", want]);
    }
  }
});

test("Pi is available for review only and reports unavailable sign-in and usage checks", async () => {
  const calls = setup(a => a[0] === "doctor" && a.at(-1) === "pi" ? ok({ status: "unavailable", login: "/login" })
    : a[0] === "new" ? error(1, "Stop after new") : null, args =>
    ok({ models: args.includes("pi") ? [{ id: "lab/plain", name: "Plain" }] : [] }));
  fake.known.unshift({ key: "pi", installed: true });
  fake.shared["agents.default"] = "pi";
  const d = await dialog("new");
  const form = await click(d, "next");
  assert.equal(d.fields.agent, "codex");
  assert.ok(!fake.actions.has("pi"));
  assert.ok(form.includes("Pi · " + fake.specs.find(s => s.key === "pi").unavailable.bot));
  await click(d, "change-review");
  const text = await click(d, "review-pi");
  assert.match(text, /Sign-in status unavailable\. Sign in with \/login in Pi\./);
  assert.match(text, /No usage checks or automatic resume\./);
  await click(d, "review-model-popup", true);
  assert.match(await click(d, "review-model-option-lab/plain"), /This model has no effort setting\./);
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  await click(d, "create");
  const args = calls.at(-1);
  assert.equal(args[args.indexOf("-agent") + 1], "codex");
  assert.equal(args[args.indexOf("-review-agent") + 1], "pi");
  assert.ok(args.includes("lab/plain") && !args.includes("high"));
});

test("New bot offers a registered bot without model flags and keeps nightly work off without a writer", async () => {
  const calls = setup(a => a[0] === "doctor" ? ok({ status: "unavailable" })
    : a[0] === "new" ? error(1, "Stop after new") : null, () => assert.fail("no model query"));
  withBotRole("nova");
  fake.known.push({ key: "nova", installed: true });
  fake.shared["agents.default"] = "nova";
  const d = await dialog("new");
  const text = await click(d, "next");
  assert.equal(d.fields.agent, "nova");
  for (const part of ["Nova", "Sign-in status unavailable", "No usage checks or automatic resume.",
    fake.specs.find(s => s.key === "nova").unavailable.writer]) assert.ok(text.includes(part), text);
  assert.ok(!fake.actions.has("change-review") && !fake.actions.has("profile-model-popup"));
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  await click(d, "create");
  assert.ok(calls.at(-1).includes("-tidy=false"));
});

test("a writer without the reviewer role waits for a choice, and a reviewer need not be a bot", async () => {
  const calls = setup(a => a[0] === "new" ? error(1, "Stop after new") : null);
  fake.known.unshift({ key: "nova", installed: true });
  const nova = fake.specs.find(s => s.key === "nova");
  nova.roles = ["reviewer"];
  nova.unavailable.bot = "Cannot start a chat.";
  const codex = fake.specs[1];
  codex.roles = ["bot", "writer"];
  codex.unavailable.reviewer = "Choose a reviewer to enable nightly tidy-up.";
  const d = await dialog("new");
  const text = await click(d, "next");
  assert.equal(d.fields.agent, "codex");
  assert.ok(text.includes(nova.unavailable.bot) && text.includes(codex.unavailable.reviewer));
  assert.ok(!fake.actions.has("nova") && !fake.actions.has("review-codex"));
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  await click(d, "create");
  assert.ok(calls.at(-1).includes("-tidy=false") && !calls.at(-1).includes("-review-agent"));
  await click(d, "review-nova");
  await click(d, "create");
  assert.ok(calls.at(-1).includes("-tidy=true") && calls.at(-1).includes("nova"));
});

test("Overview reports the atomic switch and both Tidy now entry points explain the restriction", async () => {
  const data = fixture("show"), reason = fixture("agents").find(s => s.key === "nova").unavailable.writer;
  const notice = "Nightly tidy-up was turned off. " + reason;
  const calls = setup(a => {
    if (a[0] === "show") return ok(data);
    if (a[0] === "set") {
      data.agent = { agent: "nova" };
      data.tidy.on = false;
      data.tidy.unavailable = reason;
      return ok({ ...data, notice });
    }
  });
  withBotRole("nova");
  fake.known.push({ key: "nova", installed: true });
  const d = await dialog("overview");
  assert.match(draw(d), /Selecting this agent turns off nightly tidy-up/);
  assert.ok((await click(d, "nova")).includes(notice));
  assert.equal(d.bot.tidy.on, false);
  assert.ok((await click(d, "bot-settings-memory")).includes(reason));
  assert.ok(!fake.actions.has("tidy") && !fake.actions.has("tidy-now") && fake.actions.has("review-nova"));
  assert.deepEqual(d.reviewer.profile, bot.tidy.review);
  await dialog("tidy");
  feed.status.bots.find(b => b.id === bot.id).tidy.unavailable = reason;
  fake.shared["bots.view"] = { page: "home", bot: bot.id };
  const panel = new Panel();
  draw(panel);
  await flush();
  assert.ok((await click(panel, "menu-" + bot.id)).includes(reason));
  assert.ok(!fake.actions.has("menu-Tidy now"));
  assert.deepEqual(calls.filter(a => a[0] === "set" || a[0] === "tidy"), [
    ["set", "-json", "-bot", bot.id, "-agent", "nova", "-model", "", "-effort", ""],
  ]);
});

test("sign-in is independent of models, retries and ignores a late answer after switching back", async () => {
  let finish;
  const replies = [new Promise(resolve => { finish = resolve; }),
    ok({ agent: "claude", status: "signed_out", login: "claude auth login" }),
    ok({ agent: "codex", status: "signed_out", action: "Set LAB_KEY for the bot." }),
    ok({ agent: "codex", status: "error", error: "invalid config" }),
    error(1, "doctor unavailable"), ok({ agent: "codex", status: "not_installed" }),
    ok({ agent: "codex", status: "signed_in" })];
  setup(a => a[0] === "doctor" ? replies.shift() : null, () => ok({ models: [{ id: "m", name: "M" }] }));
  withBotRole("claude");
  const d = await dialog("new");
  assert.match(await click(d, "next"), /Checking sign-in…/);
  assert.ok(fake.actions.has("create"));
  assert.match(await click(d, "claude"), /Sign in with claude auth login\./);
  await click(d, "codex");
  finish(ok({ agent: "codex", status: "signed_in" }));
  await flush();
  assert.match(draw(d), /Set LAB_KEY for the bot\./);
  assert.ok(fake.actions.has("create"));
  assert.match(await click(d, "retry-sign-in"), /Couldn’t check sign-in\.\nRetry/);
  assert.match(await click(d, "retry-sign-in"), /Couldn’t check sign-in\./);
  assert.equal(d.signIns.get("codex").error, "doctor unavailable");
  assert.match(await click(d, "retry-sign-in"), /Not installed/);
  const form = await click(d, "retry-sign-in");
  assert.match(form, /Signed in[\s\S]*Project hooks and MCP servers may run. Codex may mark this folder as trusted in its settings\./);
  assert.doesNotMatch(form, /^Hooks$|Waiting for the first reply\./m);
  assert.equal(replies.length, 0);
});

test("only a different reviewer has its own sign-in check and retry", async () => {
  let signedIn = false;
  const calls = setup(a => a[0] === "doctor" && a.at(-1) === "claude" && !signedIn
    ? ok({ agent: "claude", status: "signed_out", login: "claude auth login" }) : null);
  withBotRole("claude");
  const d = await dialog("new");
  await click(d, "next");
  await click(d, "change-review");
  assert.ok(!fake.actions.has("retry-review-sign-in"));
  assert.match(await click(d, "review-claude"), /Signed in[\s\S]*Reviewer agent[\s\S]*Sign in with claude auth login\./);
  signedIn = true;
  assert.doesNotMatch(await click(d, "retry-review-sign-in"), /Sign in with/);
  await click(d, "claude");
  assert.ok(!fake.actions.has("retry-review-sign-in"));
  assert.deepEqual(calls.filter(a => a[0] === "doctor").map(a => a.at(-1)), ["codex", "claude", "claude"]);
});

test("Open chat after partial success does not repeat new", async () => {
  const calls = setup(a => a[0] === "chat" ? error(1, "No daemon") : null);
  const d = await dialog("new");
  await click(d, "next");
  d.name.set_value("Scout");
  d.slug.set_value("scout");
  assert.match(draw(d), /~\/\.local\/share\/herdr-bots\/bots\/scout/);
  assert.match(await click(d, "create"), /Bot created\. Open Home Chat to finish setup\.[\s\S]*Open chat/);
  await click(d, "create");
  assert.deepEqual(calls.slice(-3).map(a => a[0]), ["new", "chat", "chat"]);
});

test("New bot uses exactly the returned templates and reports a failed lookup", async () => {
  const custom = { ...fixture("templates")[0], id: "custom", name: "My template" };
  setup(() => ok([custom]));
  const d = await dialog("new");
  assert.match(draw(d), /My template/);
  assert.ok(!fake.actions.has("template-pr-review"));
  await click(d, "template-custom");
  await click(d, "from-scratch");
  assert.match(await click(d, "next"), /2 of 2 · From scratch/);
  setup(() => error(1, "Could not check templates"));
  assert.match(draw(await dialog("new")), /Could not check templates/);
});

test("Overview ties session defaults to new chats and separate runs", async () => {
  setup();
  assert.match(draw(await dialog("overview")), /new chats and separate runs\./);
});

test("G.19 Overview creates only a missing Claude Code file, even for a Codex bot", async () => {
  const path = "/Users/me/.local/share/herdr-bots/bots/petrovich/.mcp.json";
  setup();
  let data = null;
  const writes = [];
  fake.read = async file => { assert.equal(file, path); return data; };
  fake.writeTextFile = async (file, text, expected) => { writes.push([file, JSON.parse(text), expected]); };
  for (data of [null, "", '{"mcpServers":{"mine":{}}}']) {
    fake.shared["bots.tab"] = null;
    const d = await dialog("overview");
    assert.match(draw(d), /Open \.mcp\.json[\s\S]*Claude Code/);
    await click(d, ".mcp.json");
    assert.equal(fake.shared["bots.tab"], path);
    assert.equal(fake.ran.at(-1).name, "code.focus");
    assert.deepEqual(writes, [[path, { mcpServers: {} }, null]]);
  }
  const d = await dialog("overview"), closed = fake.closed.length;
  fake.read = async () => { throw Error("`herdr.readTextFile`: Permission denied (os error 13)"); };
  assert.match(await click(d, ".mcp.json"), /\.mcp\.json · Permission denied/);
  fake.read = async () => null;
  fake.writeTextFile = async () => { throw Error("File already exists"); };
  assert.match(await click(d, ".mcp.json"), /File already exists/);
  assert.equal(fake.closed.length, closed);
});

const [deferred, interrupted] = fixture("automations-runs").slice(-2);
const date = at => {
  const d = new Date(at);
  return d.toLocaleString("en-US", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
};

test("the bot card opens the separate conversation that needs an answer", async () => {
  const calls = setup();
  const b = feed.status.bots[0];
  Object.assign(b, { mainConversation: "home", questions: 1, questionChats: ["new-r_2"] });
  fake.shared["bots.view"] = { page: "list" };
  const p = new Panel();
  assert.match(draw(p), /Answer in separate run/);
  await click(p, "question-new-r_2");
  assert.equal(fake.shared["bots.tab"], b.id + "/new-r_2");
  assert.ok(!calls.some(a => a[0] === "chat"));
});

test("a one-time run identifies the unready agent even when Home Chat is ready", () => {
  setup();
  const raw = fixture("status"), b = raw.bots[2], now = Date.parse(raw.daemon.tickAt);
  b.waiting = [{ id: "r_wait", automationName: "Review", status: "not_ready", agentName: "Claude Code" }];
  fake.shared["bots.view"] = { page: "list" };
  for (const [ready, running] of [[true, b.running], [true, []], [false, []]]) {
    const s = parseStatus(JSON.stringify({ ...raw, bots: [{ ...b, ready, running }], more: true }), now);
    s.bots[0].waiting = [deferred, interrupted];
    feed.status = summary(s, now);
    assert.deepEqual(feed.status.bots[0].waiting, [...b.waiting, deferred, interrupted]);
    const text = draw(new Panel());
    assert.match(text, /Review[\s\S]*Claude Code · Check setup in Home Chat/);
    assert.doesNotMatch(text, /NaN|Invalid Date/);
    if (!ready) assert.match(text, /Check setup in Home Chat\nOpen chat[\s\S]*Review/);
  }
});

test("G.18 both reset dates survive higher-priority states, a live terminal and a missing terminal", async () => {
  setup();
  const b = feed.status.bots[0];
  const p = new Panel();
  fake.shared["bots.view"] = { page: "list" };
  const list = draw(p);
  assert.match(list, /Needs you[\s\S]*Starts after reset[\s\S]*Resumes after reset/);
  for (const r of [deferred, interrupted]) {
    assert.equal(color({ ansi3: "yellow" }, r.status), "yellow");
    assert.ok(list.includes(date(r.resumeAt)));
    const raw = fixture("status");
    raw.bots = [{ ...b, running: [], workers: [], needsYou: 0, items: [], waiting: [r] }];
    const [idle] = parseStatus(JSON.stringify(raw), Date.now()).bots;
    assert.equal(idle.state, r.status);
    assert.equal(idle.info, r.automationName + " · " + date(r.resumeAt));
  }
  b.active.push({ terminal: interrupted.terminal, status: "idle", run: interrupted });
  for (const page of ["home", "chats"]) {
    fake.shared["bots.view"] = { page, bot: b.id };
    draw(p);
    await flush();
    const text = draw(p);
    for (const r of [deferred, interrupted]) {
      assert.ok(text.includes(label(r.status)), text);
      assert.ok(text.includes(date(r.resumeAt)), text);
    }
  }
  assert.equal(draw(p).match(/Run 3\b/g).length, 1);
  b.active.at(-1).status = "waiting_limit";
  assert.equal(draw(p).match(/Resumes after reset/g).length, 1);
  assert.ok(fake.actions.has("live-" + interrupted.terminal));
  delete b.active.at(-1).run;
  assert.equal(draw(p).match(/Resumes after reset/g).length, 1);
  b.active.at(-1).run = interrupted;
  await click(p, "open-" + interrupted.id);
  assert.deepEqual(fake.shared["bots.view"], { page: "journal", bot: b.id, run: interrupted.id });
});

for (const agent of ["claude", "codex"]) test("G.18 " + agent + " journal shows the interruption, reset and continuation in order", async () => {
  const { run, journal: [prompt, answer] } = fixture("chats-show");
  const resetAt = "2026-12-12T09:01:00+03:00", at = "2026-12-12T09:00:45+03:00";
  const interruption = { terminal: prompt.terminal, session: prompt.session, turn: prompt.turn, at, resetAt };
  const next = { ...prompt, origin: "job", terminal: "t20", turn: "next", at: resetAt,
    text: `[herdr-bots job: continue · ${resetAt} · run ${run.id}]\nYour usage limit has reset.` };
  Object.assign(run, { agent: { agent }, interruption, continuations: 1, terminal: next.terminal, turn: next.turn });
  const journal = [prompt, next, { ...answer, terminal: next.terminal, turn: next.turn }];
  if (agent === "claude") journal.splice(1, 0, { ...interruption, event: "limit", run: run.id });
  setup(a => a[0] === "chats" ? ok({ run, journal }) : null);
  fake.shared["bots.view"] = { page: "journal", bot: bot.id, run: run.id };
  const p = new Panel();
  draw(p);
  await flush();
  const text = draw(p);
  assert.equal(text.match(/Limit reached/g)?.length, 1, text);
  assert.ok(text.includes("Limit reached · Reset " + date(resetAt)), text);
  assert.match(text, /Собери[\s\S]*Limit reached[\s\S]*Resumed after reset[\s\S]*Your usage limit[\s\S]*Вчера/);
});

test("G.18 a second Codex limit keeps the first interruption before its continuation", async () => {
  const { run, journal: [prompt] } = fixture("chats-show");
  const next = { ...prompt, turn: "second", origin: "job", text: "[herdr-bots job: continue · reset · run " + run.id + "]\nResume." };
  const resetAt = "2026-12-12T13:00:00Z";
  Object.assign(run, { status: "waiting_limit", resumeAt: resetAt, continuations: 1,
    interruption: { turn: next.turn, at: run.endedAt, resetAt } });
  setup(a => a[0] === "chats" ? ok({ run, journal: [prompt, next] }) : null);
  fake.shared["bots.view"] = { page: "journal", bot: bot.id, run: run.id };
  const p = new Panel();
  draw(p);
  await flush();
  const text = draw(p);
  assert.match(text, /Собери[\s\S]*Limit reached[\s\S]*Resumed after reset[\s\S]*Limit reached · Reset/);
  assert.equal(text.match(/· Reset/g).length, 1);
});

test("G.18 skipped continuations explain what took priority or expired", async () => {
  const { explain } = await import("./state.js");
  assert.match(explain("superseded"), /newer message.*scheduled run/i);
  assert.match(explain("missed", "", interrupted.resumeAt), /24 hours/);
  assert.equal(explain("missed"), "Missed slot");
});

test("G.18 internal item waits use the run's deadline and never look for a removed rule", async () => {
  const item = fixture("item-list")[1];
  item.waiting = { wake: interrupted.id, note: "Usage limit resets at " + interrupted.resumeAt };
  item.events = [{ kind: "waiting", by: "herdr", run: interrupted.id, at: item.updatedAt, text: "Usage limit resets at " + deferred.resumeAt }];
  setup(([cmd, sub]) => cmd === "item" ? ok(sub === "list" ? [item] : item) : null);
  const p = new Panel();
  for (const page of ["home", "item"]) {
    fake.shared["bots.view"] = { page, bot: bot.id, n: item.n };
    draw(p);
    await flush();
    const text = draw(p);
    assert.doesNotMatch(text, /No longer available|r_[a-z0-9]{64}|T\d\d:\d\d:/);
    assert.match(text, /Limit reached/);
    assert.ok(text.includes(date(interrupted.resumeAt)));
    if (page === "item") assert.ok(text.includes(date(deferred.resumeAt)));
  }
});

test("G.13 the list pages concurrent waits and opens the selected journal", async () => {
  setup();
  const b = feed.status.bots[0];
  b.waiting = Array.from({ length: 11 }, (_, i) => ({ ...deferred, id: "r_" + i, number: i + 1 }));
  const p = new Panel();
  fake.shared["bots.view"] = { page: "list" };
  assert.equal(draw(p).match(/Starts after reset/g).length, 10);
  const last = await click(p, "next-waits-" + b.id);
  assert.match(last, /Run 11 ·/);
  await click(p, "wait-r_10");
  assert.deepEqual(fake.shared["bots.view"], { page: "journal", bot: b.id, run: "r_10", back: { page: "list" } });
});

test("G.18 an old retired rule, its expanded history and journal track a later reset and completion", async () => {
  const r = { ...interrupted, precheck: { command: "git status", code: 0, output: "changed files" } };
  const rows = [{ ...deferred, precheck: { command: "git status" } }, r];
  setup(([cmd, sub]) => cmd === "chats" ? ok(sub === "show" ? { run: r, journal: [] } : { conversations: [], runs: rows, sessions: [] })
    : sub === "list" ? ok([]) : sub === "runs" ? ok(rows) : null);
  const d = await dialog("automations");
  assert.match(draw(d), /Automation removed/);
  assert.ok(!fake.actions.has("run-" + r.automation));
  const text = await click(d, "row-" + r.automation);
  for (const run of rows) {
    assert.ok(text.includes(label(run.status)));
    assert.ok(text.includes(date(run.resumeAt)));
  }
  assert.equal(text.match(/Starts after reset/g).length, 1);
  assert.equal(text.match(/Resumes after reset/g).length, 1);
  assert.match(text, /changed files/);
  fake.shared["bots.view"] = { page: "journal", bot: bot.id, run: r.id };
  const p = new Panel();
  draw(p);
  await flush();
  assert.ok(draw(p).includes(date(r.resumeAt)));
  for (const status of ["waiting_limit", "running", "done"]) {
    r.status = status;
    r.resumeAt = "2026-12-14T18:00:00+03:00";
    if (status === "done") r.endedAt = new Date().toISOString();
    feed.status.daemon.tickAt = new Date(Date.parse(feed.status.daemon.tickAt) + 1000).toISOString();
    for (const view of [d, p]) {
      draw(view);
      await flush();
      const next = draw(view);
      assert.equal(next.includes("Resumes after reset"), status === "waiting_limit", next);
      if (status === "waiting_limit") assert.ok(next.includes(date(r.resumeAt)), next);
      else assert.ok(next.includes(label(status)), next);
    }
  }
});

test("Open run shows the reset in the journal even when the interrupted terminal is still live", async () => {
  setup();
  const d = await dialog("automations");
  d.snapshot.active.push({ terminal: interrupted.terminal, run: interrupted, status: "idle" });
  fake.terminals = [{ address: interrupted.terminal, state: "live" }];
  fake.shared["bots.view"] = { page: "list" };
  await click(d, "row-" + interrupted.automation);
  await click(d, "open-" + interrupted.id);
  assert.deepEqual(fake.shared["bots.view"], { page: "journal", bot: bot.id, run: interrupted.id });
});

test("G.18 Run now shows the precheck and the limit reset date", async () => {
  const reset = new Date(new Date().setHours(23, 59)).toISOString();
  const r = { ...fixture("automations-runs")[2], reason: "limit", resumeAt: reset, limitNote: reset };
  r.precheck.output = "2 changes";
  setup(([cmd, sub]) => sub === "run" ? ok({ id: r.id }) : cmd === "chats" && sub === "show" ? ok({ run: r }) : null);
  const d = await dialog("automations");
  await click(d, "row-" + r.automation);
  const text = await click(d, "run-" + r.automation);
  assert.ok(text.includes("2 changes · Limit reached · " + date(r.resumeAt)), text);
});

test("review resets and the nightly switch save separately, with errors at the field", async () => {
  const data = fixture("show");
  const calls = setup(a => {
    if (a.includes("-tidy=false")) { data.tidy.on = false; return ok(data); }
    if (a.includes("-review-effort")) return error(1, "Cannot save reviewer");
    if (a[0] === "show") return ok(data);
  });
  const d = await dialog("overview");
  await click(d, "bot-settings-memory");
  assert.deepEqual(d.reviewer.profile, bot.tidy.review);
  await pick(d, "review-effort", "");
  await click(d, "review-codex");
  const text = await click(d, "tidy", false);
  assert.match(text, /Cannot save reviewer/);
  assert.doesNotMatch(text, /Next ·/);
  assert.deepEqual(calls.filter(a => a[0] === "set"), [
    ["set", "-json", "-bot", bot.id, "-review-agent", "claude", "-review-model", "sonnet", "-review-effort", ""],
    ["set", "-json", "-bot", bot.id, "-review-agent", "codex", "-review-model", "", "-review-effort", ""],
    ["set", "-json", "-bot", bot.id, "-tidy=false"],
  ]);
  await click(d, "MEMORY.md");
  assert.match(fake.shared["bots.tab"], /\/petrovich\/MEMORY.md$/);
});

test("Tidy now polls its own id once per tick and reloads open details on completion", async () => {
  const id = "r_manual";
  let status = "running";
  const calls = setup(a => {
    if (a[0] === "tidy") return ok({ id });
    if (a[0] === "chats" && a[1] === "show") return ok({ run: { id, status, tidy: { run: id, status: "skipped", reason: "nothing_new" } } });
  });
  const d = await dialog();
  await click(d, "history");
  assert.match(await click(d, "tidy-now"), /Working/);
  assert.ok(!fake.actions.has("tidy-now"));
  status = "skipped";
  for (const tick of [1, 2]) {
    feed.status.daemon.tickAt = String(tick);
    draw(d);
    await flush();
  }
  const text = draw(d);
  assert.match(text, /Skipped[\s\S]*Nothing new/);
  assert.match(text, /Updated[\s\S]*Reviewer · Corrected/);
  assert.deepEqual(calls.filter(a => a[0] === "tidy"), [["tidy", "-json", "-bot", bot.id]]);
  assert.deepEqual(calls.filter(a => a[0] === "chats" && a[1] === "show"), Array(2).fill(["chats", "show", "-json", "-bot", bot.id, "-view", "summary", "-run", id]));
  for (const key of ["show", "history"]) assert.equal(calls.filter(a => a[0] === key).length, 2);
});

test("a state read failure takes priority over agent setup in the list and on the bot page", async () => {
  setup();
  const raw = fixture("status"), b = raw.bots.at(-1);
  Object.assign(b, { ready: false, error: "open state.json: permission denied" });
  feed.status = parseStatus(JSON.stringify({ ...raw, bots: [b] }), Date.parse(raw.daemon.tickAt));
  for (const page of ["list", "home"]) {
    fake.shared["bots.view"] = { page, bot: b.id };
    const p = new Panel();
    draw(p);
    await flush();
    assert.match(draw(p), /state.json: permission denied/);
    assert.doesNotMatch(draw(p), /Check setup in Home Chat/);
  }
});

for (const status of ["error", "timeout"]) test("Run reports " + status + " in the journal", async () => {
  const item = { ...fixture("inbox-show"), kind: "error", body: status };
  const run = { id: item.run, source: "owner", prompt: "Hello", status };
  if (status === "error") run.reason = item.body = "hc unavailable";
  setup(a => ok(a[0] === "chats" ? { run, journal: [] } : item));
  const p = await inbox(item.id);
  if (status === "timeout") assert.match(draw(p), /30-minute limit/);
  fake.shared["bots.view"] = { page: "journal", bot: bot.id, run: run.id };
  draw(p);
  await flush();
  assert.doesNotMatch(draw(p), /still open/);
  assert.match(draw(p), status === "error" ? /hc unavailable/ : /30-minute limit/);
});

test("the bot page links to Memory and the menu starts a tidy job with the selected bot", async () => {
  const calls = setup(a => {
    if (a[0] === "tidy") return ok({ id: night.run });
    if (a[0] === "chats" && a[1] === "show") return ok({ run: { id: night.run, status: "done", tidy: card.tidy } });
  });
  fake.shared["bots.view"] = { page: "home", bot: bot.id };
  const p = new Panel();
  draw(p);
  await flush();
  const text = await click(p, "Memory");
  assert.match(text, /3,828 characters/);
  assert.equal(fake.overlays.at(-1).props.section, "memory");
  await click(p, "menu-" + bot.id);
  await click(p, "menu-Tidy now");
  const d = new Dialog(fake.overlays.at(-1).props, cx);
  await flush();
  assert.equal(d.section, "memory");
  assert.match(draw(d), /Updated/);
  assert.deepEqual(calls.filter(a => a[0] === "tidy"), [["tidy", "-json", "-bot", bot.id]]);
  await click(await inbox(), "SOUL.md");
  assert.match(fake.shared["bots.tab"], /\/petrovich\/SOUL.md$/);
});

test("G.17 shows two workers under one item, opens one tab per terminal and stops only after confirmation", async () => {
  let refuse = true;
  const calls = setup(a => a[0] === "work" ? refuse ? error(3, "gone") : ok({ ok: true }) : null);
  const b = feed.status.bots[0], [w] = b.workers;
  w.startedAt = new Date(Date.now() - 18 * 60000).toISOString();
  b.workers.push({ ...w, terminal: "t52", name: "", status: null, cwd: "/tmp/scratch", task: undefined });
  fake.terminals = b.workers.map(({ terminal }) => ({ address: terminal, state: "live", labels: { "herdr.bot.worker": b.id } }));
  fake.shared["bots.tabs"] = [];
  fake.shared["bots.view"] = { page: "home", bot: b.id };
  const p = new Panel();
  draw(p);
  await flush();
  const text = draw(p);
  assert.match(text, /Разобрать отчёт[\s\S]*Build[\s\S]*repo \/ fix[\s\S]*scratch[\s\S]*Waiting/);
  assert.match(text, /18m/);
  assert.match(text, /Unknown/);
  assert.equal(text.match(/PR #87/g)?.length, 1);
  assert.equal(text.match(/Stop worker…/g)?.length, 2);
  const exec = fake.exec;
  let url;
  fake.exec = (cmd, args) => cmd === "open" ? (url = args[0], ok({})) : exec(cmd, args);
  await click(p, "pr-40-0");
  assert.equal(url, "https://github.com/acme/api/pull/87");
  for (const id of ["t51", "t52", "t51"]) {
    await click(p, "worker-" + id);
    assert.deepEqual(fake.ran.at(-1), { name: "agent.focus", args: { terminal: id } });
  }
  assert.deepEqual(fake.shared["bots.tabs"].map(t => t.terminal), ["t51", "t52"]);
  const { Tabs } = await import("./tabs.js");
  assert.match(draw(new Tabs()), /#40 worker/);
  assert.match(await click(p, "stop-t51"), /Stop worker[\s\S]*Cancel/);
  await click(p, "cancel-stop-t51");
  assert.ok(!calls.some(a => a[0] === "work"));
  await click(p, "stop-t52");
  assert.match(await click(p, "confirm-stop-t52"), /No longer available/);
  assert.equal(fake.shared["bots.tabs"].length, 2);
  refuse = false;
  await click(p, "confirm-stop-t52");
  assert.deepEqual(calls.filter(a => a[0] === "work"), Array(2).fill(["work", "stop", "-json", "-bot", b.id, "t52"]));
  assert.deepEqual(fake.shared["bots.tabs"].map(t => t.terminal), ["t51"]);
  assert.ok(!fake.actions.has("worker-t52"));
  assert.ok(fake.actions.has("worker-t51"));
});

test("worker links and reports in an item distinguish live and unavailable terminals", async () => {
  const i = fixture("item-show"), at = i.updatedAt;
  i.links.push({ kind: "worker", ref: "t51", k: 1 }, { kind: "task", ref: "/repo.tasks/fix" });
  i.events.push({ at, by: "herdr", kind: "link", text: "worker t51" }, { at, by: "herdr", kind: "working", text: "" },
    { at, by: "worker", kind: "comment", text: "Tests passed" });
  setup(a => a[0] === "item" ? ok(i) : null);
  const b = feed.status.bots[0];
  b.workers[0].item = i.n;
  fake.terminals = [{ address: "t51", state: "live", labels: { "herdr.bot.worker": b.id } }];
  fake.shared["bots.view"] = { page: "item", bot: b.id, n: i.n };
  const p = new Panel();
  draw(p);
  await flush();
  const text = draw(p);
  assert.match(text, /repo \/ fix[\s\S]*Stop worker…[\s\S]*Activity[\s\S]*Worker\nTests passed/);
  assert.doesNotMatch(text, /Automation removed/);
  await click(p, "link-2");
  assert.deepEqual(fake.ran.at(-1), { name: "agent.focus", args: { terminal: "t51" } });
  await click(p, "stop-t51");
  assert.match(draw(p), /Cancel\nStop worker/);
  await click(p, "cancel-stop-t51");
  feed.status.bots[0].workers = [];
  assert.match(draw(p), /Worker.*No longer available/);
  assert.ok(!fake.actions.has("link-2"));
});

test("Mark done and Drop item warn once about live workers and linked one-shots, even before the next tick", async () => {
  const i = fixture("item-show"), [w] = fixture("status").bots[0].workers;
  let rules = [{ name: "Release", item: i.n, trigger: { once: true }, enabled: true }];
  const calls = setup(([cmd, sub]) => {
    if (cmd === "automations") return ok(rules);
    if (cmd === "work") return ok([{ ...w, item: i.n, status: "done" }, { ...w, name: "Other", terminal: "t52" }]);
    if (cmd === "item" && sub !== "show") return ok({ id: "job" });
  });
  fake.shared["bots.view"] = { page: "item", bot: bot.id, n: i.n };
  const p = new Panel();
  draw(p);
  await flush();
  for (const action of ["done", "cancel"]) {
    const prompt = await click(p, action);
    assert.match(prompt, /also cancels “Release”[\s\S]*Build/);
    assert.doesNotMatch(prompt, /Other/);
    assert.deepEqual(calls.at(-1), ["work", "list", "-json", "-bot", bot.id]);
    await click(p, "dismiss");
  }
  assert.ok(!calls.some(a => a[0] === "item" && a[1] !== "show"));
  rules = [];
  assert.match(await click(p, "done"), /Mark this item done\?[\s\S]*Build/);
  await click(p, "confirm");
  assert.deepEqual(calls.at(-1), ["item", "done", "-json", "-bot", bot.id, "-via", "panel", String(i.n)]);
  assert.ok(!calls.some(a => a[1] === "stop"));
});

for (const action of ["cancel", "done"]) test(action + " asks again when the item warnings change", async () => {
  const i = fixture("item-show"), rules = [], workers = [];
  if (action === "done") workers.push({ terminal: "t51", item: i.n });
  const calls = setup(([cmd]) => cmd === "work" ? ok(workers) : cmd === "automations" ? ok(rules) : cmd === "item" ? ok(i) : null);
  fake.shared["bots.view"] = { page: "item", bot: bot.id, n: i.n };
  const p = new Panel();
  draw(p);
  await flush();
  await click(p, action);
  if (action === "cancel") p.reason.set_value("Superseded");
  calls.length = 0;
  rules.push({ id: "a_1", item: i.n, enabled: true, trigger: { once: true }, name: "Release" });
  workers.push({ terminal: "t52", item: i.n, name: "Build" });
  assert.match(await click(p, "confirm"), /also cancels “Release”[\s\S]*Build.*will stay open/);
  assert.ok(calls.some(a => a[1] === "show" && a.at(-1) === String(i.n)));
  rules[0].id = "a_2";
  assert.match(await click(p, "confirm"), /also cancels “Release”/);
  workers.length = 0;
  assert.doesNotMatch(await click(p, "confirm"), /will stay open/);
  rules.length = 0;
  assert.doesNotMatch(await click(p, "confirm"), /also cancels|will stay open/);
  assert.ok(!calls.some(a => a[1] === action));
  await click(p, "confirm");
  const args = action === "cancel" ? ["-reason", "Superseded"] : [];
  assert.deepEqual(calls.at(-1), ["item", action, "-json", "-bot", bot.id, "-via", "panel", ...args, String(i.n)]);
});

test("Connect waits for the editor to approve leaving a bot file", async () => {
  setup();
  delete feed.status.bots[0].telegram;
  fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-code" }] };
  await click(await dialog("channels"), "connect");
  delete fake.layout;
  assert.equal(fake.ran.at(-1).name, "code.leave");
  assert.deepEqual(fake.shared["bots.next"].at(-1), ["herdr-bots.connect_" + bot.id]);
});

test("Channels takes the owner from the displayed private request, never its chat or a newer request", async () => {
  let refused = true;
  const calls = setup(a => a[0] === "connect" ? refused ? error(2, "The request changed") : ok({ ok: true }) : null);
  const b = feed.status.bots[0];
  delete b.telegram;
  const d = await dialog("overview");
  const text = await click(d, "bot-settings-channels");
  assert.match(text, /Connect…[\s\S]*BotFather[\s\S]*hidden[\s\S]*\/start/);
  assert.ok(!fake.actions.has("owner"));
  await click(d, "connect");
  assert.deepEqual(fake.ran.at(-1), { name: "herdr-bots.connect_" + b.id, args: undefined });
  assert.ok(!calls.some(a => a[0] === "connect"));

  const pending = fixture("status").bots[1].telegram;
  const { request, ...waiting } = pending;
  b.telegram = waiting;
  const next = await dialog("channels");
  assert.match(draw(next), /Send \/start to @ScoutBot/);
  assert.ok(!fake.actions.has("owner"));
  b.telegram = pending;
  assert.match(draw(next), /Message received[\s\S]*Анна · ID 51000042[\s\S]*This is me/);
  const accept = fake.actions.get("owner");
  b.telegram = { ...pending, request: { ...request, user: request.user + 1 } };
  accept({}, cx);
  await flush();
  assert.deepEqual(calls.at(-1), ["connect", "telegram", "-json", "-bot", b.id, "-owner", String(request.user)]);
  assert.match(draw(next), /51000043[\s\S]*The request changed/);
  assert.ok(!fake.actions.has("telegram-tidy"));
  refused = false;
  assert.match(await click(next, "owner"), /Connected[\s\S]*Анна · ID 51000043/);
  assert.equal(calls.at(-1).at(-1), "51000043");
  assert.ok(!fake.actions.has("owner"));
});

test("Channels shows both storage types, changes only the night summary and confirms Disconnect", async () => {
  let refused = false;
  const calls = setup(a => a[0] === "show" ? ok({ ...bot, telegram: b.telegram })
    : ["set", "disconnect"].includes(a[0]) ? refused ? error(1, "Cannot save") : ok({ ok: true }) : null);
  const b = feed.status.bots[0];
  const d = await dialog("channels");
  const target = ["-bot", b.id, "-binding", b.telegram.binding];
  const text = draw(d);
  for (const word of ["Connected", "@PetrovichBot", "Анна · ID 51000042", "macOS Keychain", "Night tidy-up summary"])
    assert.ok(text.includes(word), word);
  assert.doesNotMatch(text, /BotFather|This is me|63000042/);
  b.telegram.storage = "file";
  assert.match(draw(d), /file.*0600/i);
  await click(d, "telegram-tidy", false);
  assert.equal(b.telegram.tidy, false);
  refused = true;
  assert.match(await click(d, "telegram-tidy", true), /Cannot save/);
  assert.equal(b.telegram.tidy, false);
  assert.deepEqual(calls.filter(a => a[0] === "set"), [false, true].map(v => ["set", "-json", ...target, "-telegram-tidy=" + v]));
  assert.match(await click(d, "disconnect"), /Disconnect.*@PetrovichBot[\s\S]*Cancel/);
  await click(d, "cancel");
  assert.ok(!calls.some(a => a[0] === "disconnect"));
  await click(d, "disconnect");
  assert.match(await click(d, "remove"), /Cannot save/);
  refused = false;
  assert.match(await click(d, "remove"), /Connect…/);
  assert.deepEqual(calls.at(-1), ["disconnect", "telegram", "-json", ...target]);
  assert.equal(d.section, "channels");
});

test("the bot and general settings follow each Telegram source including all three 409 explanations", async () => {
  setup();
  const d = await dialog("channels"), general = await dialog("general");
  const sources = feed.status.daemon.sources.telegram;
  for (const message of ["Remove the active Telegram webhook manually.", "Another client may be polling Telegram. Stop it and try again.",
    "Telegram conflict. Check for a webhook or another client.", "No network"]) {
    const conflict = message !== "No network";
    sources[bot.id] = { status: conflict ? "conflict" : "error", message, retryAt: "2026-12-13T13:05:00+03:00" };
    for (const view of [d, general]) {
      const shown = draw(view);
      assert.ok(shown.includes(conflict ? "Telegram conflict" : "Connection failed"));
      assert.ok(shown.includes(message));
      assert.match(shown, /Retry.*\d\d:\d\d/);
    }
    assert.match(draw(general), /Telegram · Смотритель\nConnected/);
  }
  sources[bot.id] = { status: "ok" };
  assert.doesNotMatch(draw(d), /conflict|No network|Retry/);
});

test("Telegram delivery appears in Automations and on the waiting item's rule", async () => {
  const rule = { ...fixture("automations-show"), id: fixture("item-list").find(i => i.waiting).waiting.wake, resultsTo: "telegram" };
  const item = { ...fixture("item-show"), links: [{ kind: "automation", ref: rule.id }] };
  setup(([cmd, sub]) => cmd === "automations" ? ok(sub === "list" ? [rule] : sub === "show" ? rule : [])
    : cmd === "item" && sub === "show" ? ok(item) : null);
  const d = await dialog("automations");
  assert.match(draw(d), /→ Telegram/);
  assert.match(await click(d, "row-" + rule.id), /A new conversation each time\nResults\nTelegram/);
  fake.shared["bots.view"] = { page: "home", bot: bot.id };
  const p = new Panel();
  draw(p);
  await flush();
  assert.match(draw(p), /Жду завершения CI.*→ Telegram/);
  p.go({ page: "item", bot: bot.id, n: item.n });
  draw(p);
  await flush();
  assert.ok(draw(p).includes(rule.name + " → Telegram"));
});

test("Not delivered links to its own error, expands on demand and follows only the retry job", async () => {
  const item = fixture("inbox-delivery"), { run } = fixture("chats-delivery");
  const { id, bot: owner, at, kind, title, read, body } = item;
  assert.notEqual(id, run.id);
  assert.equal(item.run, run.id);
  assert.equal(item.question, run.delivery.question);
  assert.equal(item.answer, run.result.text);
  assert.ok(body.includes(run.delivery.parts[0].error));
  let status = "queued";
  const calls = setup(([cmd]) => {
    if (cmd === "inbox") return ok({ ...item, retryable: status !== "done" });
    if (cmd === "retry") return ok({ id: "r_retry" });
    if (cmd === "chats") return ok({ run: { id: "r_retry", status } });
  });
  const preview = { id, bot: owner, at, kind, title, read, preview: body, run: run.id };
  feed.status.inbox.items = [preview];
  const { notices } = await import("./state.js");
  const { keys, fresh } = notices(feed.status, []);
  assert.equal(fresh.find(n => n.key === "inbox_" + owner + "_" + id)?.level, "error");
  assert.deepEqual(notices(feed.status, keys).fresh, []);
  fake.shared["bots.view"] = { page: "inbox" };
  const p = new Panel();
  assert.match(draw(p), /Not delivered/);
  assert.deepEqual(calls, []);
  await click(p, "show-" + id);
  await flush();
  const text = draw(p);
  for (const word of [item.question, item.answer, body, "Send again", "Mark read"]) assert.ok(text.includes(word), word);
  assert.doesNotMatch(text, /Ask the bot|Open run|Run doctor/);
  assert.deepEqual(calls, [["inbox", "show", "-json", "-bot", bot.id, id]]);
  await click(p, "retry");
  await flush();
  assert.match(draw(p), /Queued/);
  assert.ok(!fake.actions.has("retry"));
  assert.deepEqual(calls[1], ["retry", "-json", "-bot", bot.id, run.id]);
  for (const [next, expected] of [["running", /Working/], ["done", /Done/]]) {
    status = next;
    feed.status.daemon.tickAt = next;
    draw(p);
    await flush();
    assert.match(draw(p), expected);
    assert.ok(!fake.actions.has("retry"));
  }
  assert.deepEqual(calls.filter(a => a[0] === "chats"), Array(3).fill(["chats", "show", "-json", "-bot", bot.id, "-view", "summary", "-run", "r_retry"]));
  assert.deepEqual(calls.at(-1), calls[0]);
});

test("failed delivery keeps the event and error for permanent, expired and refused retries", async () => {
  const item = { ...fixture("inbox-delivery"), question: "Nightly tidy-up", body: "report.pdf exceeds 50 MB", retryable: false };
  const calls = setup(([cmd]) => cmd === "inbox" ? ok(item) : error(1, "Telegram retry already queued"));
  const text = draw(await inbox(item.id));
  assert.match(text, /Nightly tidy-up[\s\S]*report.pdf exceeds 50 MB/);
  assert.doesNotMatch(text, /Send again/);
  assert.equal(calls.length, 1);
  const expired = { ...item, question: undefined, answer: undefined };
  setup(() => ok(expired));
  assert.match(draw(await inbox(item.id)), /No longer available/);
  assert.ok(!fake.actions.has("retry"));
  setup(([cmd]) => cmd === "inbox" ? ok(fixture("inbox-delivery")) : error(1, "Telegram retry already queued"));
  const p = await inbox(item.id);
  const refused = await click(p, "retry");
  assert.match(refused, /Telegram retry already queued/);
  assert.ok(refused.includes(item.answer));
  const b = feed.status.bots[0], tg = b.telegram;
  delete b.telegram;
  assert.doesNotMatch(draw(p), /Send again/);
  b.telegram = { ...tg, binding: fixture("status").bots[1].telegram.binding };
  assert.doesNotMatch(draw(p), /Send again/);
});

test("a canceled retry keeps the original Telegram message and explains the skipped job", async () => {
  const item = fixture("inbox-delivery");
  setup(([cmd]) => cmd === "inbox" ? ok(item) : cmd === "retry" ? ok({ id: "r_retry" })
    : ok({ run: { id: "r_retry", status: "skipped", reason: "canceled" } }));
  const p = await inbox(item.id);
  item.retryable = false;
  await click(p, "retry");
  await flush();
  const text = draw(p);
  assert.match(text, /Skipped[\s\S]*Canceled/);
  assert.ok(text.includes(item.answer));
  assert.ok(!fake.actions.has("retry"));
});

test("Ask stays on the original result when a new card pushes it off the page", async () => {
  const item = fixture("inbox-show");
  const calls = setup(a => a[0] === "inbox" ? ok(item) : null);
  const items = feed.status.inbox.items = Array.from({ length: 20 }, (_, i) => ({ ...item, id: "other" + i }));
  items[19] = item;
  fake.shared["bots.view"] = { page: "inbox", id: item.id, bot: item.bot, back: { page: "inbox", index: 0 } };
  const p = new Panel();
  draw(p);
  await flush();
  await click(p, "ask");
  p.ask.set_value("Still waiting?");
  items.unshift({ ...item, id: "new", at: "2026-12-13T09:00:00Z" });
  draw(p);
  assert.ok(fake.actions.has("send"));
  assert.equal(p.ask.value(), "Still waiting?");
  fake.actions.get("send")({}, cx);
  await flush();
  const text = calls.find(a => a[0] === "send").at(-1);
  assert.ok(text.includes("Still waiting?") && text.includes(item.body));
});

test("Ask keeps a second draft typed during the send", async () => {
  const item = fixture("inbox-show");
  const calls = setup(a => a[0] === "inbox" ? ok(item) : null);
  const p = await inbox(item.id);
  await click(p, "ask");
  p.ask.release = () => {};
  p.ask.set_value("First");
  fake.actions.get("send")({}, cx);
  p.ask.set_value("Second");
  await flush();
  draw(p);
  assert.match(calls.find(a => a[0] === "send").at(-1), /First/);
  assert.equal(p.path.page, "inbox");
  assert.equal(p.ask.value(), "Second");
});

test("Ask sends the quoted result to its original bot", async () => {
  const item = fixture("inbox-show");
  const calls = setup(a => a[0] === "inbox" ? ok(item) : null);
  const p = await inbox(item.id);
  await click(p, "ask");
  p.ask.set_value("Explain");
  fake.actions.get("send")({}, cx);
  await flush();
  const send = calls.find(a => a[0] === "send");
  assert.equal(send[3], bot.id);
  assert.ok(send.at(-1).includes(item.body));
});

for (const op of ["edit", "run", "rm"]) test("automation " + op + " targets the displayed bot", async () => {
  const r = fixture("automations-show");
  const calls = setup(a => a[1] === op ? ok({ id: "r_test" }) : null);
  const d = await dialog("automations");
  const action = { edit: "toggle", run: "run", rm: "delete" }[op];
  await click(d, `menu-${r.id}-popup`, true);
  await click(d, `menu-${r.id}-${action}`);
  if (op === "rm") await click(d, "remove");
  assert.deepEqual(calls.find(a => a[1] === op).slice(2, 5), ["-json", "-bot", bot.id]);
});

test("a removed home cannot be recreated by Open .mcp.json", async () => {
  let removed = false;
  setup(a => removed && a[0] === "show" ? error(3, "gone") : null);
  const d = await dialog("overview");
  removed = true;
  let writes = 0;
  fake.read = async () => null;
  fake.writeTextFile = async () => writes++;
  assert.match(await click(d, ".mcp.json"), /No longer available/);
  assert.equal(writes, 0);
});

test("a session journal identifies the source of each prompt", async () => {
  const journal = ["agent", "job", "event", "schedule", "worker", "owner"].map(origin =>
    ({ at: card.at, event: "prompt", origin, text: "Hello" }));
  setup(a => a[0] === "chats" ? ok({ journal }) : null);
  fake.shared["bots.view"] = { page: "journal", bot: bot.id, session: "home" };
  const p = new Panel();
  draw(p);
  await flush();
  const text = draw(p);
  assert.match(text, /Agent[\s\S]*Job[\s\S]*Event[\s\S]*Schedule[\s\S]*Worker[\s\S]*You/);
  assert.equal(text.match(/You/g).length, 1);
});

for (const view of ["Inbox", "notifications"]) test(view + " excludes cards of a deleted bot", async () => {
  const { notices } = await import("./state.js");
  const raw = fixture("status");
  raw.bots.shift();
  feed.status = parseStatus(JSON.stringify(raw), Date.parse(raw.daemon.tickAt));
  fake.shared["bots.view"] = { page: "inbox" };
  if (view === "notifications") assert.ok(!notices(feed.status, []).keys.some(key => key.includes(bot.id)));
  else {
    assert.match(draw(new Panel()), /PR review/);
    assert.equal(feed.status.inbox.unread, 2);
  }
});

test("Inbox shows the full unread count when only recent cards are loaded", () => {
  setup();
  feed.status.inbox.unread = 10000;
  fake.shared["bots.view"] = { page: "inbox" };
  assert.match(draw(new Panel()), /Loaded 4 of 10000 unread/);
});

test("a deleted Inbox filter shows all bots and enables acknowledgement", async () => {
  setup();
  feed.status.bots.shift();
  feed.status.inbox.items = feed.status.inbox.items.filter(i => i.bot !== bot.id);
  fake.shared["bots.view"] = { page: "inbox", filter: bot.id, unread: true };
  const text = draw(new Panel());
  assert.match(text, /All bots[\s\S]*PR review/);
  assert.ok(fake.actions.has("ack-all"));
});

test("Chats shows the empty check count and opens the last run", async () => {
  const last = { ...fixture("chats").runs[1], status: "skipped", reason: "precheck", count: 43200 };
  setup(a => a[0] === "chats" ? ok({ conversations: [], sessions: [], runs: [last] }) : null);
  fake.shared["bots.view"] = { page: "chats", bot: bot.id };
  const p = new Panel();
  draw(p);
  await flush();
  assert.match(draw(p), /43,200/);
  await click(p, "past-" + last.id);
  assert.equal(p.path.run, last.id);
});

test("Chats lists every conversation with its state, opens one and starts a new one", async () => {
  const calls = setup(a => a[0] === "chats" ? ok(a[1] === "new" ? { bot: bot.id, conversation: "c3" } : fixture("chats")) : null);
  const [home, side] = feed.status.bots[0].chats;
  Object.assign(side, { state: "running" });
  fake.shared["bots.view"] = { page: "home", bot: bot.id };
  const p = new Panel();
  assert.match(draw(p), /Chats\n2/);
  fake.shared["bots.view"] = { page: "chats", bot: bot.id };
  draw(p);
  await flush();
  assert.match(draw(p), new RegExp(`Home Chat\n[\\s\\S]*${side.title}\nWorking\nClaude Code`));
  await click(p, "conversation-" + side.id);
  assert.equal(fake.shared["bots.tab"], bot.id + "/" + side.id);
  await click(p, "new-chat");
  assert.equal(fake.shared["bots.tab"], bot.id + "/c3");
  assert.ok(home.main);
});

test("Chats explains the latest rate limit in a group", async () => {
  const run = { ...fixture("chats").runs[1], status: "skipped", reason: "rate", limitNote: "60s", count: 2 };
  setup(a => a[0] === "chats" ? ok({ conversations: [], sessions: [], runs: [run] }) : null);
  fake.shared["bots.view"] = { page: "chats", bot: bot.id };
  const p = new Panel();
  draw(p);
  await flush();
  assert.match(draw(p), /Less than 60 seconds since last run · 2 total/);
});

for (const section of ["automations", "chats"]) test(section + " refreshes after an idle tick", async () => {
  const r = fixture("chats").runs[1], runs = [r];
  setup(a => a[0] === "chats" ? ok({ conversations: [], sessions: [], runs }) : null);
  feed.status.bots[0].waiting = [];
  fake.shared["bots.view"] = { page: "chats", bot: bot.id };
  const view = section === "chats" ? new Panel() : await dialog(section);
  draw(view);
  await flush();
  assert.match(draw(view), /Done/);
  runs.unshift({ ...r, id: "r_new", status: "error", createdAt: new Date(Date.parse(r.createdAt) + 1000).toISOString() });
  feed.status.daemon.tickAt = runs[0].createdAt;
  draw(view);
  await flush();
  assert.match(draw(view), /Failed/);
});

test("a finished run with a live terminal opens its journal in Chats, rules and items", async t => {
  const r = { ...fixture("chats").runs[1], createdAt: new Date().toISOString(), endedAt: new Date().toISOString() };
  const item = { ...fixture("item-show"), links: [{ kind: "run", ref: r.id }] };
  setup(([cmd, sub]) => cmd === "chats" ? ok({ conversations: [], sessions: [], runs: [r] })
    : cmd === "item" ? ok(item) : sub === "runs" ? ok([r]) : null);
  const b = feed.status.bots[0];
  b.running = b.active = [{ terminal: r.terminal, run: r, status: "idle" }];
  fake.terminals = [{ address: r.terminal, state: "live", labels: { "herdr.bot": b.id } }];
  for (const [page, key] of [["chats", "past-" + r.id], ["item", "link-0"], ["automations", "open-" + r.id]]) await t.test(page, async () => {
    fake.shared["bots.view"] = { page, bot: b.id, n: item.n };
    const view = page === "automations" ? await dialog(page) : new Panel();
    if (page === "automations") await click(view, "row-" + r.automation);
    else { draw(view); await flush(); }
    await click(view, key);
    assert.equal(fake.shared["bots.view"].run, r.id);
  });
});

test("Telegram poll failures reach the bot summary and the button", () => {
  for (const status of ["conflict", "error"]) {
    const raw = fixture("status"), b = raw.bots.at(-1);
    b.telegram = raw.bots[0].telegram;
    raw.daemon.sources.telegram[b.id] = { status, message: "Unavailable" };
    const s = parseStatus(JSON.stringify({ ...raw, bots: [b] }), Date.parse(raw.daemon.tickAt));
    assert.equal(s.failed, true);
    assert.equal(s.bots[0].state, "error");
    assert.match(s.bots[0].info, /Telegram/);
  }
});

test("Activity translates Herdr failures but preserves user and bot comments", async () => {
  const item = fixture("item-show");
  item.events = ["herdr", "owner", "bot"].map(by => ({ by, at: item.updatedAt, kind: "comment", text: "hook_missing" }));
  item.events.push({ by: "herdr", at: item.updatedAt, kind: "working", text: "a_123" });
  setup(a => a[0] === "item" ? ok(item) : null);
  fake.shared["bots.view"] = { page: "item", bot: bot.id, n: item.n };
  const p = new Panel();
  draw(p);
  await flush();
  const text = draw(p);
  assert.match(text, /Herdr\nMissing answer/);
  assert.equal(text.match(/hook_missing/g).length, 2);
  assert.match(text, /Working · Stopped waiting for the automation/);
  assert.doesNotMatch(text, /Automation removed/);
});

test("retained runs older than 30 days open in Chats, Inbox and Activity with their files", async () => {
  const { run } = fixture("chats-show"), item = fixture("item-show"), result = fixture("inbox-show");
  result.at = run.endedAt = new Date(Date.now() - 31 * 86400000).toISOString();
  item.events = [{ at: run.endedAt, by: "bot", kind: "comment", run: run.id, files: ["/files/standup.md"] }];
  setup(([cmd, sub]) => ok(cmd === "chats" ? sub === "show" ? { run } : { conversations: [], runs: [run], sessions: [] }
    : cmd === "item" ? item : cmd === "inbox" ? result : []));
  for (const read of [true, false]) {
    feed.status.inbox.items[0].read = result.read = read;
    const p = await inbox(result.id);
    assert.match(draw(p), /standup.md/);
    assert.ok(fake.actions.has("run"));
  }
  for (const page of ["chats", "item"]) {
    fake.shared["bots.view"] = { page, bot: bot.id, n: item.n };
    const p = new Panel();
    draw(p);
    await flush();
    draw(p);
    for (const key of page === "chats" ? ["past-" + run.id] : ["event-0-run", "event-0-file0"]) assert.ok(fake.actions.has(key), key);
  }
});

test("a purged run disables its result files and leaves the owner's attachments available", async () => {
  const item = fixture("item-show"), r = fixture("chats").runs[1];
  item.events = ["bot", "owner"].map(by => ({ by, at: r.endedAt, kind: "comment", run: r.id, text: "Report",
    files: [by === "owner" ? "/work/report.txt" : "/home/state/runs/" + r.id + "/files/1/report.txt"] }));
  setup(a => a[0] === "item" ? ok(item) : a[0] === "chats" ? ok({ conversations: [], sessions: [], runs: [] }) : null);
  fake.shared["bots.view"] = { page: "item", bot: bot.id, n: item.n };
  const p = new Panel();
  draw(p);
  await flush();
  assert.match(draw(p), /report.txt · No longer available/);
  assert.ok(!fake.actions.has("event-0-file0"));
  assert.ok(fake.actions.has("event-1-file0"));
});

test("pane keys target the space only while it is visible", async t => {
  const { command } = await import("./button.js");
  const keys = JSON.parse(readFileSync(new URL("../../keys.json", import.meta.url)))["layout:herdr-ws"];
  const routes = [["cmd-shift-enter", "zoom"], ["cmd-d", "split", "right"], ["cmd-shift-d", "split", "down"]];
  for (const dir of ["up", "down", "left", "right"]) routes.push(["cmd-alt-" + dir, "go", dir], ["cmd-alt-shift-" + dir, "swap", dir]);
  routes.push(["cmd-shift-w", "close"]);
  for (const [key, op, direction] of routes) await t.test(key, () => {
    assert.match(keys[key], /^herdr-bots\./);
    const press = () => command(keys[key].split(".")[1]);
    fake.ran = [];
    press();
    assert.deepEqual(fake.ran, [{ name: "pane." + op, args: direction ? { direction } : undefined }]);
    for (const view of ["bot-code", "bot-term"]) {
      fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: view }] };
      fake.shared["bots.tabs"] = [{ path: "/bot/SOUL.md" }];
      fake.shared["bots.tab"] = "/bot/SOUL.md";
      fake.ran = [];
      press();
      delete fake.layout;
      assert.deepEqual(fake.ran.map(a => a.name), op !== "close" ? [] : view === "bot-code" ? ["code.leave"] : ["layout.select"]);
    }
  });
});

test("leaving a dirty file checks the terminal owner again after the dialog", async t => {
  t.after(() => { delete fake.layout; });
  const { FileView } = await import("../code/editor.js"), { openBot } = await import("./open.js");
  const { command } = await import("./button.js");
  for (const owner of ["other", bot.id]) {
    const t = { address: "t7", state: "live", created_ms: 15, labels: { "herdr.bot": bot.id } };
    fake.terminals = [t];
    fake.ran = [];
    fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-code" }] };
    fake.shared["bots.tab"] = "/bot/MEMORY.md";
    fake.shared["bots.tabs"] = [{ path: fake.shared["bots.tab"] }];
    openBot({ terminal: t.address, title: bot.name });
    const view = Object.assign(Object.create(FileView.prototype), { bot: true, disk: { stop() {} }, doc: { dirty: true, dropBackup() {}, release() {} },
      replies: { ask() { t.labels["herdr.bot"] = owner; return "discard"; } } });
    await view.command("leave", cx);
    for (const { name, args } of fake.ran) {
      if (name === "layout.select" && args.stack === "main-stack") fake.layout.active = args.child;
      if (name.startsWith("herdr-bots.")) command(name.slice("herdr-bots.".length));
    }
    assert.equal(fake.ran.some(a => a.name === "agent.focus"), owner === bot.id);
  }
});

test("a restored bot tab rejects a reused terminal address", async () => {
  const { openBot, botTabs } = await import("./open.js");
  const t = { address: "t5", state: "live", created_ms: 15, labels: { "herdr.bot": bot.id, "herdr.bot.kind": "chat" } };
  fake.terminals = [t];
  fake.shared["bots.tabs"] = [];
  openBot({ terminal: t.address, title: bot.name });
  assert.equal(fake.ran.at(-1).name, "agent.focus");
  const saved = JSON.parse(JSON.stringify(botTabs()[0]));
  for (const change of [{ labels: {} }, { labels: { "herdr.bot": "other" } }, { created_ms: 20 }]) {
    fake.terminals = [{ ...t, ...change }];
    fake.ran = [];
    openBot(saved);
    assert.ok(!fake.ran.some(a => a.name === "agent.focus"));
  }
});

test("without a space the selected live bot terminal stays visible", async () => {
  const { command, Button } = await import("./button.js");
  fake.focused = null;
  fake.terminals = [{ address: "t7", state: "live", labels: { "herdr.bot": bot.id, "herdr.bot.kind": "chat" }, created_ms: 10 }];
  fake.shared["bots.tabs"] = [];
  command("terminal_t7");
  fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-term" }] };
  fake.ran = [];
  const button = Object.create(Button.prototype);
  draw(button);
  const switches = fake.ran.filter(a => a.name === "layout.select");
  fake.terminals = [];
  draw(button);
  delete fake.layout;
  assert.equal(switches.length, 0);
  assert.equal(fake.ran.at(-1).args.child, "main");
});

test("bot file tabs identify their folder and show unsaved changes", async () => {
  const { command } = await import("./button.js");
  const { Tabs } = await import("./tabs.js");
  const { FileView } = await import("../code/editor.js");
  fake.shared["bots.tabs"] = [];
  for (const slug of ["one", "two"]) command("file_" + encodeURIComponent("/bots/" + slug + "/MEMORY.md"));
  const path = fake.shared["bots.tab"];
  const view = Object.assign(Object.create(FileView.prototype), { bot: true, path, disk: { start() {} }, replies: { poll() {} }, handled: new Set(), doc: {} });
  fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-code" }] };
  const titles = [];
  for (const dirty of [true, false]) {
    view.doc.dirty = dirty;
    view.sync(cx);
    titles.push(draw(new Tabs()));
  }
  delete fake.layout;
  assert.match(titles[0], /one\/MEMORY.md\n● two\/MEMORY.md/);
  assert.doesNotMatch(titles[1], /●/);
});

test("a bot draft restores only for its UUID, including a home replaced after restore", async t => {
  const { FileView } = await import("../code/editor.js");
  const { openFile } = await import("./open.js");
  const dir = fake.appHome = await mkdtemp(tmpdir() + "/herdr-bot-");
  t.after(() => rm(dir, { recursive: true }));
  openFile(bot, "MEMORY.md");
  const path = fake.shared["bots.tab"], writes = [];
  fake.exec = async () => ({ code: 0, stdout: "text 0\n" });
  fake.writeTextFile = async (file, text) => writes.push([file, text]);
  const open = async (config = JSON.stringify(bot)) => {
    fake.read = file => { assert.equal(file, path.replace("MEMORY.md", "bot.json")); return config; };
    const view = Object.assign(Object.create(FileView.prototype), { bot: true, machine: null });
    view.openDocument({});
    await view.doc.load(() => {});
    assert.equal(view.doc.kind, "text", view.doc.error);
    return view.doc;
  };
  const old = await open();
  old.state.set_value("Private draft");
  old.updateDirty();
  await old.backup();
  const restored = await open();
  assert.equal(restored.text(), "Private draft");
  const fresh = await open(JSON.stringify(fixture("status").bots[1]));
  assert.equal(fresh.text(), "");
  assert.deepEqual(fresh.kept, []);
  await assert.rejects(restored.save(), /bot has changed/i);
  assert.ok(await fresh.save());
  assert.deepEqual(writes, [[path, ""]]);
  const damaged = { "invalid JSON": "{", "missing id": "{}", "missing bot.json": null };
  for (const [reason, raw] of Object.entries(damaged)) await t.test(`${reason} allows edits without drafts`, async () => {
    const doc = await open(raw);
    assert.equal(doc.text(), "");
    doc.state.set_value("Rescue");
    doc.updateDirty();
    await doc.backup();
    assert.equal((await readdir(dir + "/data/code/backups")).length, 1);
    fresh.state.set_value("Unsaved");
    fresh.updateDirty();
    await assert.rejects(fresh.save(), /bot\.json/);
    assert.ok(fresh.dirty);
    assert.equal(fresh.text(), "Unsaved");
    fake.read = () => JSON.stringify(fixture("status").bots[1]);
    await doc.reload(false);
    await assert.rejects(doc.save(), /bot ID.*open/i);
    assert.ok(doc.dirty);
    assert.equal(doc.text(), "Rescue");
    assert.deepEqual(writes, [[path, ""]]);
  });
  fake.read = () => { throw new Error("Permission denied"); };
  await assert.rejects(fresh.save(), /bot\.json.*Permission denied/);
  fake.read = () => JSON.stringify(fixture("status").bots[1]);
  assert.ok(await fresh.save());
  assert.deepEqual(writes.at(-1), [path, "Unsaved"]);
});

for (const action of ["disconnect", "telegram-tidy"]) test(action + " refuses a replaced Telegram binding", async () => {
  const calls = setup(a => {
    if (a[0] === "show") return ok({ ...bot, telegram: current });
    current = { ...current, binding: "replacement", name: "NewBot" };
    return error(4, "The Telegram connection has changed.");
  });
  const b = feed.status.bots[0];
  const shown = b.telegram.binding;
  let current = b.telegram;
  const d = await dialog("channels");
  if (action === "disconnect") {
    await click(d, "disconnect");
    b.telegram = { ...current, binding: "replacement", name: "NewBot" };
  }
  const text = await click(d, action === "disconnect" ? "remove" : action, false);
  assert.match(text, /connection has changed/i);
  assert.match(text, /@NewBot/);
  assert.ok(!d.confirm);
  const command = calls.find(a => a[0] !== "show");
  assert.equal(command[command.indexOf("-binding") + 1], shown);
  assert.ok(b.telegram.tidy);
});

test("a connection removed during Disconnect returns Channels to Connect", async () => {
  const calls = setup(a => a[0] === "disconnect" ? error(4, "The Telegram connection has changed.") : null);
  const d = await dialog("channels");
  await click(d, "disconnect");
  const text = await click(d, "remove");
  assert.match(text, /connection has changed[\s\S]*Connect…/);
  assert.doesNotMatch(text, /@PetrovichBot|Disconnect/);
  assert.deepEqual(calls.at(-1), ["show", "-json", "-bot", bot.id]);
});

for (const section of ["overview", "memory"]) test(section + " keeps an absent agent visible without offering it", async () => {
  const data = fixture("show");
  const calls = setup(a => a[0] === "show" ? ok(data) : null);
  if (section === "overview") withBotRole("pi");
  fake.known.push({ key: "pi", installed: false });
  const id = section === "overview" ? "pi" : "review-pi";
  const d = await dialog(section);
  assert.match(draw(d), /Pi · Not installed/);
  assert.ok(!fake.actions.has(id));
  const saved = { agent: "pi", model: "lab/private", effort: "high" };
  if (section === "overview") data.agent = saved;
  else data.tidy.review = saved;
  const text = draw(await dialog(section));
  assert.match(text, /Pi · Not installed[\s\S]*lab\/private[\s\S]*high/);
  assert.ok(!fake.actions.has(id) && !calls.some(a => a[0] === "set"));
});

for (const section of ["overview", "memory"]) {
  const review = section === "memory", field = review ? "review" : "profile", prefix = review ? "review-" : "";
  test(section + " edits only its own saved disabled agent", async () => {
    const data = fixture("show");
    if (!review) [data.agent, data.tidy.review] = [data.tidy.review, data.agent];
    const calls = setup(a => ["show", "set"].includes(a[0]) ? ok(data) : null,
      () => ok({ models: [{ id: "opus", name: "Opus", efforts: [{ id: "high" }] }] }));
    if (!review) withBotRole("claude");
    fake.shared["agents.disabled"] = ["claude", "codex"];
    const d = await dialog(section);
    assert.ok(fake.actions.has(prefix + "claude"));
    assert.ok(!fake.actions.has(prefix + "codex"));
    await pick(d, field + "-model", "opus");
    await pick(d, field + "-effort", "high");
    assert.deepEqual(calls.at(-1).slice(-6), ["-" + prefix + "agent", "claude", "-" + prefix + "model", "opus", "-" + prefix + "effort", "high"]);
  });

  test(section + " retries knownAgents and restores the profile", async () => {
    setup();
    const known = fake.known;
    fake.known = Promise.reject(new Error("Unavailable"));
    const d = await dialog(section);
    assert.match(draw(d), /Unavailable/);
    fake.known = known;
    await click(d, "retry-agents");
    assert.ok(!fake.actions.has("retry-agents"));
    assert.ok(fake.actions.has(field + "-model-popup"));
  });
}

test("automation conditions name disabled agents from the full registry", async () => {
  const rules = fixture("automations-list");
  rules[1].trigger.on[0].app = "claude-code";
  setup(a => a[0] === "automations" ? ok(rules) : null);
  fake.shared["agents.disabled"] = ["claude"];
  assert.match(draw(await dialog("automations")), /When Claude Code finishes/);
});

test("Enter keeps the highlighted manual ID across a model list reply", async t => {
  const { InputState } = await import("gpui-base");
  t.mock.method(InputState.prototype, "on", function (name, fn) { this[name] = fn; });
  let finish;
  const calls = setup(a => a[0] === "set" ? ok(bot) : null, () => new Promise(resolve => { finish = resolve; }));
  const d = await dialog("overview");
  await click(d, "profile-model-popup", true);
  d.fields.search.set_value("gpt-5");
  d.fields.search.change({}, cx);
  assert.match(draw(d), /Use “gpt-5”/);
  finish(ok({ models: [{ id: "gpt-5.4", name: "GPT-5.4" }] }));
  await flush();
  draw(d);
  assert.equal(d.fields.options("model")[d.fields.index].id, "gpt-5");
  d.fields.search.submit({}, cx);
  await flush();
  assert.deepEqual(calls.at(-1).slice(4), ["-agent", "codex", "-model", "gpt-5", "-effort", ""]);
});

test("Tidy now waits for a successful reviewer save", async () => {
  let finish;
  const replies = [new Promise(resolve => { finish = resolve; }), ok(bot)];
  setup(a => a[0] === "set" ? replies.shift() : null);
  const d = await dialog();
  await click(d, "review-codex");
  assert.ok(!fake.actions.has("tidy-now"));
  finish(error(2, "Could not save reviewer"));
  await flush();
  assert.match(draw(d), /Could not save reviewer/);
  assert.ok(!fake.actions.has("tidy-now"));
  await click(d, "review-claude");
  assert.ok(fake.actions.has("tidy-now"));
});

for (const cause of ["agent ls", "knownAgents", "none installed"]) test("New bot retries " + cause + " without losing fields", async () => {
  setup();
  const { exec, known } = fake;
  if (cause === "agent ls") fake.exec = (c, args, opts) => args[5] === "ls" ? error(1, "Unavailable") : exec(c, args, opts);
  if (cause === "knownAgents") fake.known = Promise.reject(new Error("Unavailable"));
  if (cause === "none installed") fake.known = known.map(a => ({ ...a, installed: false }));
  const d = await dialog("new");
  await click(d, "next");
  assert.ok(!fake.actions.has("create"));
  d.name.set_value("Scout");
  d.slug.set_value("my-scout");
  d.purpose.set_value("Help");
  Object.assign(fake, { exec, known });
  await click(d, "retry-agents");
  assert.equal(d.fields.agent, "codex");
  assert.ok(fake.actions.has("create"));
  assert.deepEqual([d.name.value(), d.slug.value(), d.purpose.value()], ["Scout", "my-scout", "Help"]);
});

test("Chats shows the reason after a failed manual Pi prompt", async () => {
  const at = "2026-12-12T09:00:45+03:00";
  const journal = [{ at, event: "prompt", origin: "owner", text: "Question" }, { at, event: "turn_failed", reason: "canceled" }];
  setup(a => a[0] === "chats" ? ok({ journal }) : null);
  fake.shared["bots.view"] = { page: "journal", bot: bot.id, session: "manual" };
  const p = new Panel();
  draw(p);
  await flush();
  assert.match(draw(p), /Question[\s\S]*Canceled/);
});

test("Doctor shows opening warnings in settings and the bot menu", async () => {
  const report = fixture("doctor");
  setup(args => args[0] === "doctor" && !args.includes("-agent") ? ok(report) : null);
  const settings = await click(await dialog("overview"), "doctor");
  fake.shared["bots.view"] = { page: "list" };
  const p = new Panel();
  await click(p, "menu-" + bot.id);
  const panel = await click(p, "menu-Run doctor");
  for (const text of [settings, panel]) for (const warning of report.warnings) assert.ok(text.includes(warning));
});

test("settings and panel use the same Fix scope, including before the first status", async () => {
  const report = fixture("doctor");
  const calls = setup(args => args[0] === "doctor" && !args.includes("-agent")
    ? ok(args.includes("-fix") ? report : { message: "Stopped", findings: [{ message: "Stopped", action: "Start", fixable: true }] }) : null);
  const d = await dialog("overview");
  await click(d, "doctor");
  assert.match(await click(d, "doctor-fix"), /review your Codex hooks/);
  assert.ok(!fake.actions.has("doctor-fix"));
  fake.shared["bots.view"] = { page: "list" };
  const p = new Panel();
  await click(p, "menu-" + bot.id);
  await click(p, "menu-Run doctor");
  assert.match(await click(p, "doctor-fix"), /review your Codex hooks/);
  assert.ok(!fake.actions.has("doctor-fix"));
  feed.status = null;
  await click(p, "doctor-all");
  await click(p, "doctor-fix");
  const general = await dialog("general");
  await click(general, "doctor");
  await click(general, "doctor-fix");
  const run = ["doctor", "-json", "-fix"];
  assert.deepEqual(calls.filter(a => a.includes("-fix")), [[...run, "-bot", bot.id], [...run, "-bot", bot.id], run, run]);
});

const { default: Bots } = await import("./main.js");
function mount(Mod, view, section, overlay = "settings") {
  fake.props = { view, section, overlay, bot: section === "general" ? null : bot.id };
  const mod = new Mod();
  mod.init({}, { ...cx, bind_keys() {}, timer: { every() {} } });
  return mod;
}
function startButton(raw, read = async () => JSON.stringify(raw)) {
  raw.daemon.tickAt = new Date().toISOString();
  fake.daemon = ok({ address: "t27", state: "live", labels: { "herdr.bots": "daemon" } });
  fake.read = read;
  return mount(Bots, "button").view;
}

test("loading and checking the mod leave the window's feed unset", () => {
  fake.checking = true;
  mount(Bots, "button");
  fake.checking = false;
  assert.equal(globalThis[Symbol.for("herdr-bots.feed.v2")], undefined);
});

test("dialogs in a new module graph follow the original button's publications", async () => {
  respond();
  const raw = fixture("status");
  const button = startButton(raw);
  await flush();
  const { default: Reloaded } = await import("./main.js?reload");
  assert.notEqual((await import("./button.js?reload")).Button, Button);
  const views = {};
  for (const [section, data] of [
    ["overview", /bots\/petrovich/], ["automations", /Утренний обзор/], ["memory", /3,828 \/ 6,000 characters/],
    ["channels", /@PetrovichBot/], ["general", /PID 4182/],
  ]) {
    const d = views[section] = mount(Reloaded, "dialog", section).view;
    await flush();
    assert.match(draw(d), data);
  }
  raw.daemon.pid++;
  raw.bots[0].telegram.name = "RenamedBot";
  button.refresh(cx);
  await flush();
  assert.match(draw(views.channels), /@RenamedBot/);
  assert.match(draw(views.general), /PID 4183/);
});

test("read acknowledgements from another module graph survive a stale publication", async () => {
  respond();
  const raw = fixture("status");
  const button = startButton(raw);
  await flush();
  const { default: Reloaded } = await import("./main.js?reload");
  mount(Reloaded, "panel");
  const { markRead } = await import("./button.js?reload");
  const [item] = raw.inbox.items;
  markRead([item.id]);
  assert.equal(feed.status.inbox.items[0].read, true);
  button.refresh(cx);
  await flush();
  assert.equal(feed.status.inbox.items[0].read, true);
  assert.equal(feed.status.inbox.unread, raw.inbox.unread - 1);
});

test("the original folder watch refreshes the chat in a new module graph", async () => {
  respond();
  const tab = { owner: bot.id, conversation: "main" };
  fake.shared["bots.tabs"] = [tab];
  fake.shared["bots.tab"] = bot.id + "/main";
  fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-chat" }] };
  let send;
  fake.watchFolder = dir => new Promise(resolve => { send = () => resolve([dir + "/chat-" + bot.id + "-main.json"]); });
  startButton(fixture("status"));
  await flush();
  const { default: Reloaded } = await import("./main.js?reload");
  const chat = mount(Reloaded, "chat");
  send();
  await flush();
  assert.equal(chat.view.dirty, true);
  chat.close();
  delete fake.layout;
  delete fake.watchFolder;
});

test("closing an older chat leaves the current chat subscribed", () => {
  const older = mount(Bots, "chat"), current = mount(Bots, "chat");
  older.close();
  assert.equal(feed.chat, current.view);
  current.close();
  assert.equal(feed.chat, null);
});

test("the dialog waits for the first publication and loads once", async () => {
  const calls = respond();
  feed.status = null;
  const raw = fixture("status");
  let publish;
  startButton(raw, () => new Promise(resolve => { publish = resolve; }));
  const d = mount(Bots, "dialog", "overview").view;
  await flush();
  assert.match(draw(d), /Loading…/);
  assert.ok(!d.errors.load);
  assert.equal(calls.length, 0);
  publish(JSON.stringify(raw));
  await flush();
  draw(d);
  draw(d);
  await flush();
  assert.match(draw(d), /bots\/petrovich/);
  await flush();
  assert.equal(calls.filter(a => a[0] === "show").length, 1);
});

test("a failed show or a missing bot stays an error on subsequent renders", async () => {
  const calls = setup(() => error(1, "Cannot load bot"));
  for (const message of [/Cannot load bot/, /No longer available/]) {
    const d = await dialog("overview");
    assert.match(draw(d), message);
    await flush();
    feed.status.bots = [];
  }
  assert.equal(calls.length, 1);
});

test("reloading a Tidy now overlay does not repeat its command", async () => {
  const calls = setup(a => {
    if (a[0] === "tidy") return ok({ id: night.run });
    if (a[0] === "chats" && a[1] === "show") return ok({ run: { id: night.run, status: "queued" } });
  });
  const { default: Reloaded } = await import("./main.js?reload");
  const first = mount(Bots, "dialog", "tidy");
  await flush();
  first.close();
  const restored = mount(Reloaded, "dialog", "tidy");
  await flush();
  assert.match(draw(restored.view), /3,828 \/ 6,000 characters/);
  assert.equal(calls.filter(a => a[0] === "tidy").length, 1);
  restored.close();
  mount(Reloaded, "dialog", "tidy", "another");
  await flush();
  assert.equal(calls.filter(a => a[0] === "tidy").length, 2);
});

// ---- automations after Orca

const rules = fixture("automations-list");

test("the table shows the next run, finds by prompt and keeps row actions off the page", async () => {
  const list = [{ ...rules[0], nextAt: new Date(Date.now() + 2.5 * 3600000).toISOString() }, rules[1], { ...rules[1], id: "a_on", name: "On", enabled: true }];
  const calls = setup(a => a[1] === "list" ? ok(list) : a[1] === "edit" ? ok(list[0]) : null);
  const d = await dialog("automations");
  let text = draw(d);
  assert.match(text, /in 2h/);
  assert.match(text, /Paused/);
  assert.match(text, /Runs on events/);
  d.query.set_value("СВОДКУ");
  text = draw(d);
  assert.ok(text.includes(rules[0].name) && !text.includes(rules[1].name));
  d.query.set_value("nothing");
  assert.match(draw(d), /No automations match “nothing”/);
  d.query.set_value("");
  await click(d, `menu-${rules[0].id}-popup`, true);
  await click(d, `menu-${rules[0].id}-toggle`);
  assert.deepEqual(calls.find(a => a[1] === "edit").slice(-2), ["-enabled=false", rules[0].id]);
  assert.equal(d.rule, null);
  d.bot.paused = true;
  assert.match(draw(d), /All automations of this bot are paused/);
  assert.match(draw(d), /All paused/);
});

test("the page shows settings and history, Esc returns to the table", async () => {
  setup();
  const d = await dialog("automations");
  let text = await click(d, "row-" + rules[0].id);
  for (const part of ["Active", "Daily at 09:00", "A new conversation each time", "Inbox", "Собери утреннюю сводку"]) assert.ok(text.includes(part), part);
  let copied;
  fake.actions.get("copy-prompt")({}, { ...cx, timer: { after() {} }, write_to_clipboard(v) { copied = v; } });
  assert.equal(copied, rules[0].prompt);
  d.escape();
  text = draw(d);
  assert.ok(text.includes(rules[1].name));
});

const timers = { ...cx, timer: { after(_ms, fn) { fn(this.cx); } } };
timers.timer.cx = timers;
timers.spawn = fn => { fn(timers); };
async function press(d, id, value = {}) {
  draw(d);
  assert.ok(fake.actions.has(id), `Missing ${id} in ${[...fake.actions.keys()]}`);
  fake.actions.get(id)(value, timers);
  await flush();
  return draw(d);
}
// Without an offset the times are local, as the dialog shows them in any time zone.
const next = a => a[1] === "next" ? a.at(-1).includes("61") ? error(2, "-trigger: minute") : ok({ next: ["2026-12-16T09:00:00", "2026-12-17T09:00:00"] }) : null;

test("an empty list offers templates, a new automation is created with every choice", async t => {
  // Today's runs are worded without a date: keep both of `next` after today.
  t.mock.timers.enable({ apis: ["Date"], now: Date.parse("2026-12-15T12:00:00") });
  let added;
  const calls = setup(a => next(a) ?? (a[1] === "add" ? ok(added = { ...rules[0], id: "a_new", name: "New" }) : a[1] === "list" ? ok(added ? [added] : []) : a[1] === "show" ? ok(added)
    : a[0] === "chats" ? ok({ conversations: [], sessions: [], runs: [] }) : a[1] === "runs" ? ok([]) : null));
  const d = await dialog("automations");
  let text = await press(d, "template-1");
  const e = d.editor;
  assert.equal(e.name.value(), "Release readiness");
  assert.match(text, /Thursdays/);
  assert.match(text, /Next: Dec 16, 09:00, then Dec 17, 09:00/);
  await press(d, "cadence-popup", true);
  await press(d, "cadence-custom");
  assert.equal(e.cron.value(), "0 14 * * 4");
  e.plan.cron = "61 * * * *";
  e.check(timers);
  await flush();
  assert.match(draw(d), /Enter a valid schedule/);
  assert.ok(!fake.actions.has("save-rule"));
  await press(d, "cadence-popup", true);
  await press(d, "cadence-daily");
  await press(d, "own-claude");
  await press(d, "target-popup", true);
  await press(d, "target-none");
  e.precheck.set_value("git status --short");
  await press(d, "save-rule");
  const add = calls.find(a => a[1] === "add");
  assert.deepEqual(add.slice(2), ["-json", "-bot", bot.id, "-name", "Release readiness", "-prompt", e.values().prompt, "-trigger", "daily@14:00",
    "-precheck", "git status --short", "-runs-in", "new", "-results-to", "none", "-agent", "claude", "-model", "", "-effort", ""]);
  assert.equal(d.editor, null);
  assert.equal(d.rule, "a_new");
});

test("an edit sends only what changed and returns the bot's agent", async () => {
  const rule = { ...rules[0], agent: { agent: "claude", model: "opus" }, precheck: "check" };
  const calls = setup(a => next(a) ?? (a[1] === "list" ? ok([rule]) : a[1] === "show" || a[1] === "edit" ? ok(rule) : null));
  const d = await dialog("automations");
  await press(d, "row-" + rule.id);
  await press(d, "edit-" + rule.id);
  assert.ok(!fake.actions.has("save-rule"), "nothing to save yet");
  d.editor.name.set_value("Renamed");
  await press(d, "own-bot");
  await press(d, "save-rule");
  assert.deepEqual(calls.find(a => a[1] === "edit").slice(5), ["-name", "Renamed", "-agent", "", rule.id]);
});

test("events stay as they are in the editor and change in Home Chat", async () => {
  const calls = setup(a => a[1] === "edit" || a[1] === "show" ? ok(rules[1]) : a[0] === "chat" ? ok({ bot: bot.id, conversation: "C" }) : null);
  const d = await dialog("automations");
  await press(d, "row-" + rules[1].id);
  const text = await press(d, "edit-" + rules[1].id);
  assert.match(text, /When Codex finishes/);
  assert.ok(!fake.actions.has("cadence-popup") && !text.includes("PRECHECK"));
  d.editor.prompt.set_value("Other");
  await press(d, "save-rule");
  assert.deepEqual(calls.find(a => a[1] === "edit").slice(5), ["-prompt", "Other", rules[1].id]);
  await press(d, "edit-" + rules[1].id);
  await press(d, "edit-chat");
  assert.equal(feed.messages.get(bot.id), `Change the automation “${rules[1].name}”: `);
  assert.ok(!calls.some(a => a[0] === "send"));
  feed.messages.clear();
});

test("an unfinished automation survives closing, Esc asks before discarding it", async () => {
  setup(next);
  let d = await dialog("automations");
  await press(d, "create-rule");
  d.escape();
  assert.equal(d.editor, null, "an untouched form closes at once");
  await press(d, "create-rule");
  d.editor.name.set_value("Half done");
  d.editor.resultsTo = "none";
  d.dispose();
  d = await dialog("automations");
  assert.match(draw(d), /Your unsaved automation is back/);
  assert.equal(d.editor.name.value(), "Half done");
  assert.equal(d.editor.resultsTo, "none");
  d.escape();
  assert.match(draw(d), /Discard your changes/);
  await press(d, "cancel");
  assert.equal(d.editor.name.value(), "Half done");
  d.escape();
  await press(d, "remove");
  assert.equal(d.editor, null);
  assert.equal(feed.drafts.size, 0);
  d.dispose();
  assert.equal((await dialog("automations")).editor, null);
});

test("a returned draft keeps only the owner's edits over a rule changed meanwhile", async () => {
  let rule = rules[1];
  const calls = setup(a => next(a) ?? (a[1] === "list" ? ok([rule]) : a[1] === "show" || a[1] === "edit" ? ok(rule) : null));
  let d = await dialog("automations");
  await press(d, "row-" + rule.id);
  await press(d, "edit-" + rule.id);
  d.editor.name.set_value("Renamed");
  d.dispose();
  // The bot turned it into a scheduled rule with other text.
  rule = { ...rule, prompt: "New prompt", trigger: { schedule: "daily@18:00" }, precheck: "one\ntwo" };
  d = await dialog("automations");
  assert.equal(d.editor.prompt.value(), "New prompt");
  await press(d, "save-rule");
  assert.deepEqual(calls.find(a => a[1] === "edit").slice(5), ["-name", "Renamed", rule.id]);
  assert.equal(feed.drafts.size, 0);
});

test("a new automation keeps its draft while another rule is edited", async () => {
  setup(a => next(a) ?? (a[1] === "show" ? ok(rules[1]) : null));
  let d = await dialog("automations");
  await press(d, "create-rule");
  d.editor.name.set_value("Half done");
  d.dispose();
  d = new Dialog({ section: "automations", bot: bot.id, overlay: "test", rule: rules[1].id }, cx);
  await flush();
  assert.equal(d.editor, null);
  await press(d, "edit-" + rules[1].id);
  d.escape();
  d.back();
  await press(d, "create-rule");
  assert.equal(d.editor.name.value(), "Half done");
  d.compose(null);
  assert.equal(feed.drafts.size, 0);
});

test("closing during a save leaves no copy, a failed one returns, later typing continues", async () => {
  let finish;
  setup(a => next(a) ?? (a[1] === "add" ? new Promise(resolve => { finish = resolve; }) : null));
  const start = async () => {
    const d = await dialog("automations");
    if (!d.editor) await press(d, "create-rule");
    d.editor.name.set_value("Saved");
    d.editor.prompt.set_value("Do it");
    await press(d, "save-rule");
    return d;
  };
  let d = await start();
  d.dispose();
  assert.equal(feed.drafts.size, 0);
  finish(ok({ ...rules[0], id: "a_new" }));
  await flush();
  assert.equal(feed.drafts.size, 0);
  d = await start();
  d.dispose();
  finish(error(1, "disk full"));
  await flush();
  assert.equal(feed.drafts.size, 1);
  d = await start();
  d.editor.prompt.set_value("Do it well");
  finish(ok({ ...rules[0], name: "Saved", prompt: "Do it" }));
  await flush();
  assert.equal(d.editor.rule.id, rules[0].id);
  assert.equal(d.editor.prompt.value(), "Do it well");
  assert.deepEqual(d.editor.args(), ["-prompt", "Do it well"]);
  d.compose(null);
  assert.equal(feed.drafts.size, 0);
});

test("the page works without the agent list and says why it is missing", async () => {
  setup();
  fake.specs = null;
  const exec = fake.exec;
  fake.exec = async (cmd, flags) => flags[2] === "ws" ? { code: 1, stderr: "ws failed" } : exec(cmd, flags);
  const d = await dialog("automations");
  assert.match(draw(d), /ws failed/);
  assert.match(await press(d, "row-" + rules[0].id), /The bot’s own · codex|The bot’s own · claude/);
});

test("Ask leaves nothing behind when Home Chat does not open", async () => {
  setup(a => a[0] === "chat" ? error(7, "stopped") : null);
  const d = await dialog("automations");
  assert.match(await press(d, "ask"), /stopped/);
  assert.equal(feed.messages.size, 0);
});

test("an unreadable minute is refused, not rounded to the hour", async () => {
  const { parseSchedule, scheduleSpec } = await import("./forms.js");
  const plan = { ...parseSchedule("hourly"), preset: "hourly" };
  for (const [minute, spec] of [["00", "hourly"], ["0", "hourly"], ["05", "5 * * * *"], ["15", "15 * * * *"], [":15", ":15 * * * *"], ["abc", "abc * * * *"]])
    assert.equal(scheduleSpec({ ...plan, minute }), spec);
});
