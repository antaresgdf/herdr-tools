import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import "../../tools/fakes/hooks.mjs";
import { fake } from "../../tools/fakes/herdr.mjs";

const fixture = name => JSON.parse(readFileSync(new URL(`./fixtures/${name}.json`, import.meta.url)));
const version = fixture("version"), status = fixture("status"), bot = fixture("show"), created = fixture("new");
const rule = fixture("automations-show");
const terminal = { address: "t27", state: "live", name: "herdr-bots", labels: { "herdr.bots": "daemon" } };
const source = `
  export * from "${new URL("../../tools/fakes/herdr.mjs", import.meta.url)}";
  const f = globalThis.__herdrFake;
  export const knownAgents = async () => [{key:"codex", installed:true}, {key:"claude", installed:true}];
  export const terminals = () => f.terminals;
  export const hc = args => f.hc(args);
  export const readTextFile = async () => f.text;
`;
registerHooks({ resolve(name, ctx, next) {
  if (name === "gpui-base") return { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(`
    export * from "${new URL("../../tools/fakes/gpui-base.mjs", import.meta.url)}";
    export const ScrollHandle = { new: () => ({scroll_to_item() {}, release() {}}) };`) };
  return name === "herdr" ? { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(source) } : next(name, ctx);
} });
const { default: Bots } = await import("./main.js");
const { Button, feed } = await import("./button.js");
const { parseStatus } = await import("./state.js");
const { dialog: openDialog } = await import("./open.js");

test("bot dialogs let Herdr fit their content", () => {
  for (const section of ["general", "new", "overview"]) {
    openDialog(section);
    assert.equal(fake.overlays.pop().height, undefined);
  }
});

const ok = data => ({ code: 0, stdout: JSON.stringify(data), stderr: "" });
const error = (message, code = 1) => ({ code, stderr: JSON.stringify({ error: { message } }) });
const flush = () => new Promise(resolve => setImmediate(resolve));
const cx = {
  spawn(fn) { fn(this); }, notify() {}, focus_handle() { return { focus() {} }; },
  timer: { every(ms, fn) { cx.tick = () => fn(cx); }, after(ms, fn) { cx.after = () => fn(cx); } },
};
function respond(fn, models = () => ok({ models: [] })) {
  const calls = [];
  fake.exec = async (cmd, flags, opts) => {
    if (flags.at(-1) === "version") return ok(version);
    const args = cmd === "rm" ? [cmd, ...flags] : flags.slice(4);
    if (flags[2] === "ws") return args[0] === "-C" ? models(args, opts) : ok(fixture("agents"));
    calls.push(args);
    return fn(args);
  };
  return calls;
}
async function dialog(section, mod = new Bots()) {
  fake.props = { view: "dialog", section, bot: section === "new" || section === "general" ? null : bot.id, overlay: "d" };
  fake.terminals = [terminal];
  feed.status = parseStatus(JSON.stringify(status), Date.parse(status.daemon.tickAt));
  mod.init({}, cx);
  await flush();
  assert.ok(mod.view);
  return mod.view;
}

test("Bots reserves the measured width including icon, count, dot and trailing padding", () => {
  const b = Object.create(Button.prototype);
  fake.ran = [];
  for (const width of [94.5, 94.5, 59]) b.fitBlock(width);
  assert.deepEqual(fake.ran.map(x => x.args), [{ id: "bots-button", px: 107 }, { id: "bots-button", px: 71 }]);
});

test("creation validates both fields, puts mkdir errors on the slug and retries only chat", async () => {
  let taken = true, offline = true;
  const calls = respond(([cmd]) => cmd === "templates" ? ok(fixture("templates")) : cmd === "new" ? taken ? error("mkdir /bots/scout: file exists") : ok(created)
    : offline ? error("No daemon", 7) : ok({ bot: created.id, conversation: "main" }));
  const d = await dialog("new");
  d.name.set_value("  ");
  d.slug.set_value("Bad!");
  d.create(cx);
  assert.ok(d.errors.name && d.errors.slug);
  assert.deepEqual(calls, [["templates", "-json"]]);
  d.name.set_value(created.name);
  d.slug.set_value(created.slug);
  d.fields.choose("agent", "codex", cx);
  d.purpose.set_value("Привет!");
  d.create(cx);
  await flush();
  assert.match(d.errors.slug, /exists|taken|in use/);
  taken = false;
  d.create(cx);
  d.create(cx);
  await flush();
  assert.match(d.errors.chat, /No daemon/);
  offline = false;
  d.create(cx);
  await flush();
  assert.deepEqual(calls.slice(2), [
    ["new", "-json", "-trust", "-name", created.name, "-agent", "codex", "-model", "", "-effort", "", "-purpose", "Привет!",
      "-tidy=true", "-review-agent", "codex", "-review-model", "", "-review-effort", "", "scout"],
    ["chat", "-json", "-bot", created.id], ["chat", "-json", "-bot", created.id],
  ]);
  assert.equal(fake.shared["bots.tab"], created.id + "/main");
  assert.equal(fake.closed.at(-1), "d");
});

test("a bot queries locally in the user's home at step two, then in its own home, and stops on dialog close", async () => {
  const requests = [];
  let finish;
  respond(([cmd]) => ok(cmd === "show" ? bot : fixture(cmd)), (args, opts) => {
    requests.push([opts.on ?? null, ...args]);
    return new Promise(resolve => { finish = resolve; });
  });
  const d = await dialog("new");
  assert.deepEqual(requests, []);
  d.step = 2;
  d.loadModels(cx);
  await flush();
  d.close();
  const high = ok({ models: [{ id: "m", name: "Model", efforts: [{ id: "high" }] }] });
  finish(high);
  await flush();
  assert.equal(d.catalog.models("codex"), null);
  for (const section of ["overview", "memory"]) {
    const mod = new Bots(), view = await dialog(section, mod);
    mod.close();
    finish(high);
    await flush();
    assert.equal(view.catalog.models(view.fields.agent), null);
    assert.equal(view.catalog.models(view.reviewer.agent), null);
  }
  const home = "/Users/me/.local/share/herdr-bots/bots/" + bot.slug;
  assert.deepEqual(requests, [
    [null, "-C", "/Users/me", "agent", "models", "-agent", "codex", "-json"],
    [null, "-C", home, "agent", "models", "-agent", "codex", "-json"],
    [null, "-C", home, "agent", "models", "-agent", "claude", "-json"],
  ]);
});

test("daemon decisions use the actual CLI, live ownership, wake grace and explicit Start", async () => {
  const { decision } = await import("./daemon.js");
  const stale = { ...status, stopped: true };
  const other = { ...status, daemon: { ...status.daemon, version: "0.8" } };
  const pending = { tick: status.daemon.tickAt, until: 30000 };
  for (const [fields, want] of [
    [{ version: null }, "install"], [{ version: { ...version, api: 0 } }, "install"],
    [{ terminal: null, status: null, launch: true }, "start"], [{ terminal: null, launch: true }, "start"],
    [{ terminal: null }, "stopped"], [{ terminal: null, manual: true }, "start"],
    [{ status: null }, "wait"], [{ status: null, manual: true }, "restart"],
    [{}, "ready"], [{ status: other }, "restart"],
    [{ status: { daemon: { ...status.daemon, api: 0 } } }, "restart"],
    [{ status: stale, grace: true, manual: true }, "wait"],
    [{ status: stale }, "stopped"], [{ status: stale, manual: true }, "restart"],
    [{ pending, now: 1000 }, "wait"], [{ pending, now: 30000 }, "stopped"],
    [{ pending, now: 30000, manual: true }, "restart"],
    [{ pending: { ...pending, tick: "earlier" }, now: 1000 }, "ready"],
    [{ pending, status: other, now: 1000 }, "wait"],
    [{ pending, status: null, now: 30000 }, "stopped"],
    [{ terminal: { ...terminal, labels: {} }, manual: true, status: other }, "conflict"],
  ]) assert.equal(decision({ terminal, status, version, ...fields }), want, JSON.stringify(fields));
});

test("the button starts an absent daemon, checks the release and kills only its labelled address", async () => {
  feed.status = null;
  fake.text = null;
  let current = null;
  const calls = [];
  fake.hc = async args => {
    calls.push(args);
    if (args[0] === "get") return current ? ok(current) : error("No terminal", 3);
    if (args[0] === "kill") return ok({ ...current, state: "finished" });
    current = terminal;
    return ok(current);
  };
  respond(() => ok({}));
  const b = new Button(cx);
  await flush();
  const run = calls.find(a => a[0] === "run");
  for (const flag of ["--bg", "--no-parent", "--no-notify", "--name", "herdr-bots", "--label", "herdr.bots=daemon"]) assert.ok(run.includes(flag));
  assert.equal(run.at(-1), "serve");
  assert.match(run.at(-2), /^\/.*\/herdr-bots$/);
  const publish = async (release, age = 0) => {
    fake.text = JSON.stringify({ ...status, daemon: { ...status.daemon, version: release, tickAt: new Date(Date.now() - age).toISOString() } });
    cx.tick();
    await flush();
  };
  await publish(version.version);
  assert.equal(feed.starting, false);
  await publish(version.version, 100000);
  assert.equal(feed.stopped, true);
  assert.equal(calls.filter(a => a[0] === "kill").length, 0);
  fake.text = JSON.stringify({ ...status, daemon: { ...status.daemon, tickAt: new Date().toISOString() } });
  b.refresh(cx);
  await flush();
  assert.equal(feed.stopped, false);
  await publish("0.8");
  assert.deepEqual(calls.filter(a => a[0] === "kill").map(a => a.at(-1)), [terminal.address]);
  assert.equal(calls.filter(a => a[0] === "run").length, 2);
  await publish(version.version);
  current = { ...terminal, labels: {} };
  await publish("0.8");
  assert.equal(calls.filter(a => a[0] === "kill").length, 1);
  assert.match(feed.problem, /another|in use/i);
});

test("a truncated snapshot does not prevent the button from installing the missing CLI", async () => {
  let installed = 0;
  fake.text = JSON.stringify({ ...status, more: true, daemon: { ...status.daemon, tickAt: new Date().toISOString() } });
  fake.hc = async () => ok(terminal);
  fake.exec = async (_cmd, flags) => {
    if (flags[2] === "herdr-tools-install") { installed++; return ok({}); }
    if (!installed) return error("Not installed", 127);
    return ok(flags.at(-1) === "version" ? version : flags[4] === "inbox" ? fixture("inbox") : flags[4] === "chats" ? { conversations: [], runs: [] } : []);
  };
  new Button(cx);
  await flush();
  assert.equal(installed, 1);
  assert.equal(feed.error, "");
  assert.equal(feed.problem, "");
  assert.deepEqual(feed.status.inbox.items, fixture("inbox"));
});

test("folder names and names match bot.check", async () => {
  const { nameError, slugError } = await import("./forms.js");
  for (const slug of ["a", "0", "ab-", "a".repeat(20)]) assert.equal(slugError(slug), "");
  for (const slug of ["", "-a", "Петя", " a", "a ", "A", "a_b", "x".repeat(21)]) assert.ok(slugError(slug));
  assert.ok(nameError("\n \t"));
  assert.equal(nameError("猫 🐾"), "");
  assert.deepEqual(fixture("automations-list")[0], rule);
  assert.equal(created.setup, "pending");
  assert.equal(bot.id, status.bots[0].id);
});

test("triggers name the time, app and folder and preserve complex schedules", async () => {
  const { condition } = await import("./forms.js");
  for (const [schedule, text] of [
    ["hourly", "Hourly"], ["daily@08:05", "Daily at 08:05"], ["0 9 * * 1-5", "Weekdays at 09:00"],
    ["weekdays@09:00", "Weekdays at 09:00"], ["weekly@7@12:00", "Sundays at 12:00"],
    ["*/5  3 * * 0,1", "*/5  3 * * 0,1"],
  ]) assert.equal(condition({ schedule }), text);
  assert.equal(condition(fixture("automations-list")[1].trigger, fixture("agents")), "When Codex finishes in /work/acme-api");
  const on = [{ event: "herdr.agent_blocked", app: "claude-code" }, { event: "herdr.agent_error", project: "/a b" }];
  assert.match(condition({ once: true, on, by: status.daemon.tickAt }, fixture("agents")), /Once.*Claude Code waits for input.*or.*an agent fails in \/a b.*by .*\d\d:\d\d/);
});

test("history includes active runs, retired rules, grouped skips by lastAt and trials separately", async () => {
  const { history, rulesFor, precheck } = await import("./forms.js");
  const [done, group, trial] = fixture("automations-runs");
  const now = Date.parse(group.lastAt) + 7 * 86400000;
  const old = { ...trial, status: "running", endedAt: undefined };
  assert.deepEqual(history([group, done, trial, old], [], rule.id, now).map(r => r.id), [done.id, old.id]);
  const recent = { ...trial, createdAt: done.createdAt, endedAt: done.endedAt };
  const rows = history([group, recent], [], rule.id, now - 1);
  assert.equal(rows.length, 2);
  assert.equal(rows[1].count, 3);
  assert.equal(rows[1].at, group.lastAt);
  const retired = { ...old, automation: "once", automationName: "Go once" };
  const list = rulesFor([rule], [done, retired, { ...trial, automation: "past" }, { ...done, automation: "" }], now);
  assert.deepEqual(list.map(x => [x.name, !!x.removed]), [[rule.name, false], ["Go once", true]]);
  assert.equal(list[0].latest.id, done.id);
  const late = { ...trial, source: "schedule", reason: "rate", limitNote: "60s", endedAt: group.lastAt };
  assert.equal(rulesFor([], [late], now - 1)[0].latest.id, late.id);
  assert.equal(rulesFor([], [late], now).length, 0);
  const [merged] = history([{ ...group, reason: "rate" }], [trial, late], late.automation, now - 1);
  assert.equal(merged.id, late.id);
  assert.equal(merged.limitNote, "60s");
  assert.match(precheck(trial), /0.*No work/);
  assert.match(precheck({ precheck: { code: 1, output: "Error" }, reason: "precheck_error" }), /1.*Error.*Precheck failed/);
  assert.match(precheck({ precheck: { timedOut: true }, reason: "precheck_error" }), /timed out/i);
  assert.match(precheck({ precheck: { code: 0, output: "2 jobs" }, status: "running" }), /0.*2 jobs.*Started/);
});

test("Run now follows the queued id until completion without clearing an edit error", async () => {
  const { removal } = await import("./forms.js");
  let finished = false, removed = false;
  const task = { ...fixture("automations-runs")[2], createdAt: new Date().toISOString() };
  const calls = respond(([cmd, sub]) => {
    if (cmd === "show") return ok(bot);
    if (cmd === "chats") return sub === "show" ? ok({ run: finished ? task : { id: task.id, status: "running" } })
      : ok({ conversations: [], sessions: [], runs: [task] });
    if (sub === "list") return ok(removed ? [] : [rule]);
    if (sub === "show") return ok(rule);
    if (sub === "runs") return ok([task]);
    if (sub === "edit") return error("Cannot edit");
    if (sub === "run") return ok({ id: task.id });
    if (sub === "rm") removed = true;
    return ok({});
  });
  const d = await dialog("automations");
  d.edit(cx, rule, false);
  await flush();
  assert.equal(d.errors[rule.id], "Cannot edit");
  d.trial(cx, rule);
  await flush();
  assert.equal(d.busy.size, 0);
  assert.equal(d.errors[rule.id], "Cannot edit");
  assert.equal(d.trials[rule.id].status, "running");
  finished = true;
  for (const tick of [1, 2]) {
    feed.status.daemon.tickAt = new Date(tick).toISOString();
    d.render({}, cx);
    await flush();
  }
  assert.equal(d.trials[rule.id].precheck.code, 0);
  assert.deepEqual(calls.filter(a => a[1] === "show" && a[0] === "chats"),
    Array(2).fill(["chats", "show", "-json", "-bot", bot.id, "-view", "summary", "-run", task.id]));
  d.confirm = removal(bot, rule);
  d.remove(cx);
  await flush();
  assert.ok(removed && d.rules[0].removed);
  assert.ok(!d.errors[rule.id]);
  assert.deepEqual(calls.find(a => a[1] === "rm"), ["automations", "rm", "-json", "-bot", bot.id, rule.id]);
});

test("creation clears the rejected model once the next request reaches the folder check", async () => {
  let invalid = true;
  respond(() => error(invalid ? 'model "-oops": want a name' : "mkdir /bots/scout: file exists"));
  const d = await dialog("new");
  d.name.set_value(created.name);
  d.slug.set_value(created.slug);
  d.fields.choose("model", "-oops", cx);
  d.create(cx);
  await flush();
  assert.match(d.errors.agent, /model/);
  invalid = false;
  d.fields.choose("model", "gpt-5", cx);
  d.create(cx);
  await flush();
  assert.ok(!d.errors.agent && d.errors.slug);
});

test("rename, profile resets, pause and field errors are independent", async () => {
  const calls = respond(args => {
    if (args[0] === "chats") return ok(fixture("chats"));
    if (args.includes("-name")) return error("Name rejected");
    if (args.includes("-agent")) return ok({ ...bot, agent: { agent: "claude" } });
    return ok({ ...bot, paused: args.includes("-paused=true") });
  });
  const d = await dialog("overview");
  d.name.set_value("Draft");
  d.escape();
  assert.equal(d.name.value(), bot.name);
  assert.ok(!calls.some(a => a[0] === "set"));
  d.name.set_value("Другой");
  d.rename(cx);
  d.save(cx, "agent", { agent: "claude" });
  d.save(cx, "paused", true);
  await flush();
  assert.equal(d.errors.name, "Name rejected");
  assert.equal(d.bot.paused, true);
  assert.deepEqual(calls.filter(a => a[0] === "set"), [
    ["set", "-json", "-bot", bot.id, "-name", "Другой"],
    ["set", "-json", "-bot", bot.id, "-agent", "claude", "-model", "", "-effort", ""],
    ["set", "-json", "-bot", bot.id, "-paused=true"],
  ]);
  d.escape();
  assert.ok(!d.errors.name);
  d.name.set_value(" ");
  d.rename(cx);
  assert.ok(d.errors.name);
  d.name.set_value(bot.name);
  d.rename(cx);
  assert.equal(d.errors.name, "");
  assert.equal(calls.filter(a => a[0] === "set").length, 3);
});

test("returning to the name being saved cancels the queued rename", async () => {
  let finish;
  const calls = respond(a => a[0] === "set" ? new Promise(resolve => { finish = resolve; }) : ok(a[0] === "show" ? bot : fixture("chats")));
  const d = await dialog("overview");
  for (const name of ["Beta", "Gamma", "Beta"]) {
    d.name.set_value(name);
    d.rename(cx);
    await flush();
  }
  finish(ok({ name: "Beta" }));
  await flush();
  assert.deepEqual(calls.filter(a => a[0] === "set").map(a => a.at(-1)), ["Beta"]);
  assert.equal(d.name.value(), d.bot.name);
});

test("Delete bot closes its chat, run and worker tabs, leaving files and other chats alone", async () => {
  const { removal } = await import("./forms.js");
  respond(a => ok(a[0] === "show" ? bot : fixture("chats")));
  const d = await dialog("overview");
  const file = { path: "/home/SOUL.md" }, other = { terminal: "t3" };
  fake.shared["bots.tabs"] = [{ terminal: "t1" }, file, { terminal: "t2" }, { terminal: "t51" }, other];
  const { openBot } = await import("./open.js");
  fake.terminals = [{ address: "t52", state: "live", labels: { "herdr.bot.worker": bot.id } }];
  openBot({ terminal: "t52", title: "#40 worker" });
  fake.terminals = [];
  fake.shared["bots.tab"] = file.path;
  fake.shared["code.panel"] = { tab: "search", bot: true, query: "private text" };
  d.confirm = removal(d.bot);
  d.remove(cx);
  await flush();
  assert.doesNotMatch(JSON.stringify(fake.shared), /private text/);
  assert.deepEqual(fake.shared["bots.tabs"], [file, other]);
  assert.equal(fake.shared["bots.tab"], file.path);
});

test("only a completed bot deletion releases its open and hidden chats' temporary copies", async () => {
  const { Chat, Conversation } = await import("./chat.js");
  const { removal } = await import("./forms.js");
  let busy = true;
  const calls = respond(a => busy && a[0] === "rm" ? error("busy") : ok(a[0] === "show" ? bot : fixture("chats")));
  const d = await dialog("overview");
  const chat = new Chat({ ...cx, bind_keys() {} });
  const open = new Conversation({ owner: bot.id, conversation: "a" });
  const hidden = new Conversation({ owner: bot.id, conversation: "b" });
  const other = new Conversation({ owner: "other", conversation: "a" });
  for (const c of [open, hidden, other]) chat.conversations.set(c.id, c);
  chat.current = open;
  open.files = ["/picked.png", "/pasted.png"];
  open.images.set("/pasted.png", "pasted.png");
  hidden.previews.set("/source.png", { path: "/preview.png" });
  other.files = ["/other.png"];
  other.images.set("/other.png", "other.png");
  d.confirm = removal(d.bot);
  d.remove(cx);
  await flush();
  assert.equal(d.errors.remove, "busy");
  assert.equal(chat.conversations.size, 3);
  busy = false;
  d.remove(cx);
  await flush();
  assert.deepEqual(calls.filter(a => a[1] === "-f"), [["rm", "-f", "/pasted.png"], ["rm", "-f", "/preview.png"]]);
  assert.ok(open.closed && hidden.closed && !other.closed);
  assert.equal(chat.current, null);
  assert.deepEqual([...chat.conversations.keys()], [other.id]);
  assert.deepEqual(other.files, ["/other.png"]);
  await chat.close();
});

test("deletion pins the confirmation and a missing UUID closes the stale form", async () => {
  const { removal } = await import("./forms.js");
  const calls = respond(a => a[0] === "rm" ? error("missing", 3) : ok(a[0] === "show" ? bot : fixture("chats")));
  const d = await dialog("overview");
  d.confirm = removal(d.bot);
  for (const word of [bot.name, "terminal", "precheck", "Trash", "state", "journal", "history", "tidy", "scratch", "items", "runs", "attachments", "Inbox", "read", "cursors", "token"])
    assert.ok((d.confirm.title + d.confirm.text).includes(word), word);
  d.bot = { ...bot, id: "replacement" };
  d.remove(cx);
  await flush();
  assert.deepEqual(calls.at(-1), ["rm", "-json", "-bot", bot.id, "-yes"]);
  assert.equal(fake.closed.at(-1), "d");
  assert.equal(fake.shared["bots.view"].page, "list");
  assert.ok(fake.ran.some(x => x.name === "herdr-bots.refresh"));
});

test("new bot suggests a valid Latin slug until the first manual edit, including clearing it", async t => {
  const { InputState } = await import("gpui-base");
  t.mock.method(InputState.prototype, "on", function (name, fn) { this[name] = fn; });
  const d = await dialog("new");
  function edit(field, value) {
    field.set_value(value);
    field.change({}, cx);
  }
  edit(d.name, "Петрович");
  assert.equal(d.slug.value(), "");
  assert.equal(d.errors.slug, "Enter a folder name in Latin letters, e.g. petrovich.");
  edit(d.name, "  QA / Scout 2 ");
  assert.equal(d.slug.value(), "qa-scout-2");
  assert.equal(d.errors.slug, "");
  edit(d.name, "A".repeat(21));
  assert.equal(d.slug.value(), "a".repeat(20));
  edit(d.slug, "my-bot");
  edit(d.name, "New name");
  assert.equal(d.slug.value(), "my-bot");
  edit(d.slug, "");
  edit(d.name, "Another");
  assert.equal(d.slug.value(), "");
  assert.ok(d.errors.slug);
});

test("a one-shot pull request shows its reference and deadline", async () => {
  const { condition } = await import("./forms.js");
  assert.match(condition({ once: true, pr: "acme/api#87", by: status.daemon.tickAt }), /PR acme\/api#87.*by .*\d\d:\d\d/);
});

test("Connect runs the checked release in one disposable tab and cancel only kills that terminal", async () => {
  const { closeBot } = await import("./open.js");
  const args = respond(() => ok({}));
  feed.status = parseStatus(JSON.stringify(status), Date.parse(status.daemon.tickAt));
  delete feed.status.bots[0].telegram;
  const hc = [];
  const task = { address: "t55", state: "live", labels: { "herdr.bot": bot.id, "herdr.bot.kind": "connect" } };
  fake.terminals = [terminal];
  fake.shared["bots.tabs"] = [{ terminal: terminal.address }];
  fake.hc = async argv => {
    if (argv[0] === "get") return ok(task);
    hc.push(argv);
    return ok(task);
  };
  const b = Object.create(Button.prototype);
  const start = async () => { await b.connect(cx, bot.id); b.render({}, cx); };
  await start();
  await start();
  assert.equal(hc.length, 1);
  assert.deepEqual(fake.shared["bots.tabs"], [{ terminal: terminal.address }]);
  fake.terminals.push(task);
  b.render({}, cx);
  assert.equal(fake.shared["bots.tab"], task.address);
  await start();
  assert.equal(hc.length, 1);
  assert.deepEqual(hc[0].slice(-6), ["herdr-bots", version.version, "connect", "telegram", "-bot", bot.id]);
  for (const s of ["run", "--bg", "--rm", "--no-parent", "--no-notify", "herdr.bot=" + bot.id, "herdr.bot.kind=connect"])
    assert.ok(hc[0].includes(s), s);
  assert.deepEqual(args, []);
  assert.equal(fake.shared["bots.tab"], task.address);
  assert.ok(fake.ran.some(x => x.name === "agent.focus" && x.args.terminal === task.address));
  fake.terminals = [terminal];
  b.render({}, cx);
  assert.deepEqual(fake.shared["bots.tabs"], [{ terminal: terminal.address }]);
  fake.terminals.push(task);
  await start();
  closeBot(terminal.address);
  closeBot(task.address);
  assert.deepEqual(fake.ran.filter(x => x.name === "terminal.kill"), [{ name: "terminal.kill", args: { terminal: task.address } }]);
  assert.deepEqual(fake.shared["bots.tabs"], []);
  const mod = new Bots();
  mod.view = b;
  await start();
  fake.ran = [];
  fake.terminals = [{ ...terminal, address: task.address }];
  mod.close();
  assert.deepEqual(fake.ran, []);
  fake.terminals = [task];
  mod.close();
  assert.deepEqual(fake.ran, [{ name: "terminal.kill", args: { terminal: task.address } }]);
});

test("Connect retries when the first terminal disappeared before reaching the window", async () => {
  respond(() => ok({}));
  feed.status = parseStatus(JSON.stringify(status), Date.parse(status.daemon.tickAt));
  delete feed.status.bots[0].telegram;
  fake.shared["bots.tabs"] = [];
  const b = Object.create(Button.prototype);
  let starts = 0;
  fake.hc = async ([cmd]) => cmd === "get" ? { code: 3 } : ok({ address: "t" + ++starts });
  await b.connect(cx, bot.id);
  await b.connect(cx, bot.id);
  assert.equal(starts, 2);
});
