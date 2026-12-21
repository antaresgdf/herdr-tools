import { test } from "node:test";
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import * as state from "./state.js";

const fixture = (name) => JSON.parse(readFileSync(new URL(`./fixtures/${name}.json`, import.meta.url)));
const raw = fixture("status"), now = Date.parse(raw.daemon.tickAt);
const parse = (s = raw, at = now) => state.parseStatus(JSON.stringify(s), at);
const bot = raw.bots[0], run = bot.running[0];
const first = fixture("inbox-show");

test("the palette has all four routes, with no arguments to lose", () => {
  const mod = JSON.parse(readFileSync(new URL("./mod.json", import.meta.url)));
  assert.deepEqual(mod.palette.map(p => [p.title, p.command]), [
    ["Bots: Show panel", "herdr-bots.panel"], ["Bots: New bot…", "herdr-bots.new"],
    ["Bots: Inbox", "herdr-bots.inbox"], ["Bots: Open chat…", "herdr-bots.chat"],
  ]);
});

test("A.8 sorts by attention before availability, with complete counters", () => {
  const s = parse({ ...raw, more: true, inbox: { unread: 1540, items: [] } });
  assert.deepEqual(s.bots.map(b => b.state), ["blocked", "error", "error", "not_ready", "pending", "working", "paused", "next", "idle"]);
  assert.equal(s.bots[0].name, "Петрович");
  assert.equal(s.needs, 2);
  assert.equal(s.inbox.unread, 1540);
  assert.equal(s.more, true);
  assert.equal(s.failed, true);
  assert.equal(parse({ ...raw, bots: [bot] }).failed, false);
  assert.equal(parse(raw, now + 90000).stopped, false);
  assert.equal(parse(raw, now + 90001).stopped, true);
  assert.equal(parse({ ...raw, bots: [] }).needs, 0);
  assert.throws(() => state.parseStatus("{", now), /status.json/);
});

test("a blocked chat counts once before session_start and while running", () => {
  const chat = { terminal: "t1", status: "blocked" };
  const snapshot = (running) => parse({ ...raw, bots: [{ ...bot, items: [], needsYou: running.includes(run) ? 2 : 1,
    ready: false, paused: true, chat, running }], inbox: { items: [], unread: 0 } });
  const before = snapshot([]), during = snapshot([{ ...chat, run: run.run }]);
  for (const s of [before, during]) {
    assert.equal(s.needs, 1);
    assert.equal(s.bots[0].blocked.length, 1);
    assert.equal(s.bots[0].state, "blocked");
    assert.equal(state.notices(s, []).fresh.length, 1);
  }
  assert.equal(state.notices(during, state.notices(before, []).keys).fresh.length, 0);
  assert.equal(snapshot([run]).bots[0].blocked.length, 2);
});

test("questions, blocks and unread results or errors notify, with distinct addresses", () => {
  const s = parse(), { keys, fresh } = state.notices(s, []);
  const tidy = fixture("inbox-tidy");
  assert.ok(s.inbox.items.some(i => i.id === tidy.id && !i.read));
  assert.ok(!keys.some(key => key.endsWith(tidy.id)));
  assert.equal(fresh.length, 5);
  assert.equal(new Set(keys).size, 5);
  assert.ok(keys.includes(`blocked_${bot.id}_${run.terminal}`));
  assert.ok(keys.includes(`inbox_${bot.id}_${first.id}`));
  assert.equal(state.notices(parse(), JSON.parse(JSON.stringify(keys))).fresh.length, 0);
  const gone = state.notices(parse({ ...raw, bots: [{ ...bot, running: [], items: [], needsYou: 0 }], inbox: { items: [] } }), keys);
  assert.equal(gone.keys.length, 0);
  assert.equal(state.notices(s, gone.keys).fresh.length, 5);
});

test("an unread result returning to the latest thousand does not notify twice", () => {
  const rows = Array.from({ length: 1001 }, (_, i) => ({ ...first, id: "r_" + i }));
  const snapshot = (items, unread, seen) => state.notices({
    bots: [{ ...bot, blocked: [], items: [] }], inbox: { items, unread },
  }, seen);
  const before = snapshot(rows.slice(1), 1000, []);
  const arrival = snapshot(rows.slice(0, 1000), 1001, before.keys);
  assert.equal(arrival.fresh.length, 1);
  rows[0].read = true;
  const after = snapshot(rows, 1000, arrival.keys);
  assert.deepEqual(after.fresh, []);
  assert.deepEqual(after.keys, before.keys);
});

test("G.13 counts questions separately from unique blocked terminals and never as Inbox", () => {
  const [question] = bot.items, chat = { ...run };
  const s = parse({ ...raw, bots: [{ ...bot, chat, running: [run, ...raw.bots[2].running] }, ...raw.bots.slice(1)] });
  assert.equal(s.needs, 2);
  assert.equal(s.bots[0].blocked.length, 1);
  assert.equal(s.bots[0].state, "blocked");
  assert.match(s.bots[0].info, /1 question.*waits for input/);
  assert.deepEqual(s.inbox, raw.inbox);
  assert.ok(!JSON.stringify(s.inbox).includes(question.ask.question));
  const working = raw.bots[2];
  const one = parse({ ...raw, bots: [working, { ...bot, needsYou: 1, running: working.running }] });
  assert.equal(one.bots[0].id, bot.id);
  assert.equal(one.bots[0].state, "blocked");
  assert.equal(one.bots[0].info, "1 question");
  const { keys, fresh } = state.notices(s, []);
  const notice = fresh.find(n => n.body.includes(question.ask.question));
  assert.deepEqual(state.questionTarget(notice.key), { page: "item", bot: bot.id, n: 41 });
  s.bots[0].items[0].ask.askedAt = "2026-12-12T11:57:00.000000001+03:00";
  const again = state.notices(s, keys).fresh;
  assert.equal(again.length, 1);
  assert.deepEqual(state.questionTarget(again[0].key), state.questionTarget(notice.key));
});

test("A.8 previews match the open items and H.6 groups them independently of CLI order", () => {
  const all = fixture("item-list");
  assert.ok(all.every(i => Date.parse(i.updatedAt) <= now));
  assert.deepEqual(bot.items, all.filter(i => !i.closedAt).map(({ bot, description, doneMeans, createdAt, updatedAt, chat, ...i }) => i));
  const sections = state.sections([...all, { n: 30, status: "canceled" }]);
  assert.deepEqual(Object.keys(sections), ["needs_you", "working", "waiting", "planned", "finished"]);
  assert.deepEqual(Object.values(sections).map(items => items.map(i => i.n)), [[41], [40], [42], [43], [39, 30]]);
  assert.equal(state.label("canceled"), "Dropped");
  assert.equal(state.explain("item_closed"), "Item closed");
});

test("filter before paging, keep newest first and mark only unread ids on that page", () => {
  const rows = fixture("inbox");
  const all = state.page(rows, {});
  assert.deepEqual(all.items.map(x => x.at), rows.map(x => x.at).sort().reverse());
  assert.equal(all.unread.length, 4);
  assert.deepEqual(state.page(rows, { filter: bot.id, unread: true }).unread, [first.id, fixture("inbox-tidy").id]);
  assert.equal(state.page([], {}).items.length, 0);
  const many = Array.from({ length: 1201 }, (_, i) => ({ ...rows[0], id: String(i), preview: "界".repeat(300) }));
  const found = [];
  for (let i = 0; found.length < many.length; i++) {
    const p = state.page(many, { index: i });
    assert.deepEqual(p.unread, p.items.map(x => x.id));
    assert.ok(p.unread.length > 0);
    found.push(...p.unread);
  }
  assert.equal(new Set(found).size, many.length);
});

test("the preview, full card, chat and automation refer to the same run", () => {
  const { run, journal } = fixture("chats-show");
  assert.equal(first.id, run.id);
  assert.equal(first.run, run.id);
  assert.equal(first.body, run.result.text);
  assert.equal(journal[1].text, first.body);
  assert.equal(journal[0].text, run.prompt);
  assert.equal(fixture("chats").runs[1].id, run.id);
  const [done, group, probe] = fixture("automations-runs");
  assert.equal(done.id, run.id);
  assert.equal(group.count, 3);
  assert.equal(group.reason, "paused");
  assert.equal(probe.source, "job");
  assert.equal(state.duration(run), "2m 04s");
  const old = now - 31 * 86400000;
  assert.equal(state.available(new Date(old).toISOString(), 30, now), false);
  assert.equal(state.available(new Date(old).toISOString(), 90, now), true);
  assert.equal(state.available(undefined, 30, now), true);
});

test("M2a statuses, failure reasons and limit notes are human readable", () => {
  for (const [key, value] of Object.entries({ working: "Working", running: "Working", error: "Failed", timeout: "Timed out",
    done: "Done", idle: "Idle", paused: "Paused", skipped: "Skipped", queued: "Queued", blocked: "Needs you",
    not_ready: "Not ready", pending: "Getting started", ready: "Ready" })) assert.equal(state.label(key), value);
  for (const code of ["paused", "not_ready", "missed", "precheck", "precheck_error", "descendant", "removed", "nothing_new",
    "hook_missing", "exited", "delivery_unknown", "empty_answer", "stale"]) assert.match(state.explain(code), /^[A-Z][^_]+$/);
  assert.equal(state.explain("rate", "60s"), "Less than 60 seconds since last run");
  assert.equal(state.explain("rate", "20/h"), "20 runs in one hour");
  assert.match(state.explain("limit", raw.daemon.tickAt), /^Limit reached .+\d\d:\d\d/);
  assert.equal(state.explain("delivery_unknown"), "Delivery unconfirmed");
  assert.equal(state.explain("hook_missing"), "Missing answer");
});

test("a quoted reply is a separate, bounded block, even with nested markers", () => {
  const text = state.quote("why?", "<<<>>>🙂".repeat(1000));
  assert.equal(Array.from(text.slice(4)).length, 4096);
  assert.ok(text.startsWith("why?\n<<<\n＜＜＜＞＞＞🙂"));
  assert.ok(text.endsWith("\n>>>"));
});

import "../../tools/fakes/hooks.mjs";
import { registerHooks } from "node:module";
import { fake } from "../../tools/fakes/herdr.mjs";
import { API } from "./tools.js";

// This mod needs a controllable clock, status file and terminal list.
const source = `
  export * from "${new URL("../../tools/fakes/herdr.mjs", import.meta.url)}";
  const f = globalThis.__herdrFake;
  export const terminals = () => f.terminals;
  export const hc = async args => (f.hcArgs = args, {code: 0, stdout: JSON.stringify({state:"live", address:"t28", labels:{"herdr.bots":"daemon"}})});
  export const checking = () => f.checking;
  export const readTextFile = path => f.read(path);
`;
registerHooks({ resolve(name, ctx, next) {
  return name === "herdr" ? { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(source) } : next(name, ctx);
} });
const { Button, command, feed } = await import("./button.js");
const { Panel } = await import("./panel.js");
const { acknowledge, readCard } = await import("./inbox.js");
const { cli, connectTelegram } = await import("./cli.js");
const flush = () => new Promise(resolve => setImmediate(resolve));
const cx = { spawn(fn) { fn(this); }, timer: { every(ms, fn) { assert.equal(ms, 30000); cx.tick = () => fn(cx); } }, notify() {} };
const ok = data => ({ code: 0, stdout: JSON.stringify(data), stderr: "" });
const version = { version: "0.9.1", api: API };
function respond(fn) {
  const calls = [];
  fake.exec = async (cmd, flags, opts) => {
    if (flags.at(-1) === "version") return ok(version);
    assert.equal(cmd, "sh");
    assert.deepEqual(flags.slice(2, 4), ["herdr-bots", version.version]);
    assert.equal(opts.timeout, 30000);
    const args = flags.slice(4);
    calls.push(args);
    return fn(args);
  };
  return calls;
}

test("checking does not start timers, reads, CLI calls or commands", () => {
  fake.checking = true;
  new Button({});
  fake.checking = false;
  assert.equal(fake.notes.length, 0);
  assert.equal(fake.ran.length, 0);
  assert.deepEqual(fake.shared, {});
});

test("each action checks the actual release without installing a replacement", async () => {
  let reads = 0;
  const calls = respond(() => ok([]));
  const exec = fake.exec;
  fake.exec = (cmd, args, ...rest) => {
    if (args.at(-1) === "version") reads++;
    return exec(cmd, args, ...rest);
  };
  await cli("chats", "-bot", bot.id, "-all");
  assert.equal(reads, 1);
  assert.deepEqual(calls, [["chats", "-json", "-bot", bot.id, "-all"]]);
  fake.exec = async () => { reads++; return ok({ ...version, api: 0 }); };
  await assert.rejects(cli("chat", "-bot", bot.id), /API/);
  assert.equal(reads, 2);
  assert.equal(calls.length, 1);
});

test("a local action follows the install link but stays on the version it checked", async () => {
  const home = mkdtempSync(join(tmpdir(), "bots-panel-"));
  const data = join(home, "tools data"), bin = join(data, "versions", version.version, "bin");
  mkdirSync(bin, { recursive: true });
  mkdirSync(join(home, ".local/bin"), { recursive: true });
  symlinkSync(join(data, "current/bin/herdr-tools"), join(home, ".local/bin/herdr-tools"));
  writeFileSync(join(bin, "herdr-bots"), '#!/bin/sh\nprintf \'["%s","%s"]\' "$1" "$WS_UNATTENDED"\n', { mode: 0o755 });
  fake.exec = async (cmd, args) => {
    if (args.at(-1) === "version") return ok(version);
    const env = { PATH: "/usr/bin:/bin", HOME: home, XDG_DATA_HOME: join(home, "other") };
    const r = spawnSync(cmd, args, { env, encoding: "utf8" });
    assert.equal(r.status, 0, r.stderr);
    return { ...r, code: r.status };
  };
  assert.deepEqual(await cli("inbox"), ["inbox", ""]);
  await connectTelegram(bot);
  const argv = fake.hcArgs.slice(fake.hcArgs.indexOf("sh") + 1);
  for (const code of [0, 1]) {
    writeFileSync(join(bin, "herdr-bots"), '#!/bin/sh\necho "Result $CODE"\nexit "$CODE"\n');
    const child = spawn("sh", argv, { env: { HOME: home, PATH: "/bin:/usr/bin", CODE: String(code) }, timeout: 3000 });
    let output = "";
    for await (const chunk of child.stdout) {
      output += chunk;
      if (output.includes("Close this tab")) child.stdin.end();
    }
    assert.ok(output.includes("Result " + code));
    assert.equal(output.includes("Close this tab"), code === 1);
    assert.equal(child.signalCode, null);
  }
});

test("one watch, independent timer, read failure, retry and a new window", async () => {
  let text = null, fail = false, watches = 0, changed;
  fake.read = async path => {
    assert.equal(path, "/Users/me/.local/share/herdr-bots/state/pub/status.json");
    if (fail) throw new Error("`herdr.readTextFile`: Permission denied (os error 13)");
    return text;
  };
  fake.watchFolder = async path => {
    assert.equal(path, "/Users/me/.local/share/herdr-bots/state/pub");
    if (!watches++) throw new Error("watch unavailable");
    return new Promise(r => { changed = r; });
  };
  new Button(cx);
  await flush();
  assert.equal(feed.status, null);
  assert.equal(feed.error, "");
  const snapshot = structuredClone(raw);
  snapshot.daemon.tickAt = new Date(Date.now() - 92000).toISOString();
  text = JSON.stringify(snapshot);
  cx.tick();
  await flush();
  assert.equal(feed.status.stopped, true);
  assert.equal(fake.notes.length, 5);
  assert.equal(watches, 2);
  fail = true;
  cx.tick();
  await flush();
  assert.equal(feed.error, "status.json · Permission denied");
  assert.equal(watches, 2);
  fail = false;
  snapshot.daemon.tickAt = new Date().toISOString();
  snapshot.daemon.inboxError = "read /data/state/inbox.jsonl: permission denied";
  text = JSON.stringify({ ...snapshot, inbox: { unread: 0, items: [] } });
  cx.tick();
  await flush();
  assert.equal(feed.error, snapshot.daemon.inboxError);
  assert.equal(fake.notes.length, 5);
  delete snapshot.daemon.inboxError;
  snapshot.more = true;
  snapshot.inbox.items = [];
  snapshot.bots[0].waiting = [];
  const calls = respond(a => {
    if (a[0] === "chats") return ok(a[3] === bot.id ? fixture("chats") : { conversations: [], runs: [] });
    if (a[0] === "inbox") return ok(fixture("inbox"));
    if (a[0] === "work") return ok(raw.bots.find(b => b.id === a[4]).workers);
    return ok(a[4] === bot.id ? fixture("item-list") : []);
  });
  text = JSON.stringify(snapshot);
  changed(["/Users/me/.local/share/herdr-bots/state/pub/status.json"]);
  await flush();
  assert.equal(feed.status.stopped, false);
  assert.deepEqual(feed.status.inbox.items, fixture("inbox"));
  assert.deepEqual(feed.status.bots[0].waiting.map(r => r.id), bot.waiting.map(r => r.id).reverse());
  assert.deepEqual(calls.sort(), [["inbox", "-json", "-recent"], ...raw.bots.flatMap(b => [
    ["item", "list", "-json", "-bot", b.id, "-brief"], ["work", "list", "-json", "-bot", b.id], ["chats", "-json", "-bot", b.id],
  ])].sort());
  assert.equal(feed.error, "");
  new Button(cx);
  await flush();
  assert.equal(fake.notes.length, 5);
  assert.ok(fake.shared["workspace.panels"].includes("bots"));
});

test("a slow refresh publishes its result or error before reading the latest revision", async () => {
  const b = Object.create(Button.prototype), events = [], loads = [];
  b.check = async (_, event) => events.push(event);
  feed.status = null;
  let revision = 0;
  fake.read = async () => JSON.stringify({ ...raw, more: true, revision, bots: [] });
  respond(() => new Promise(resolve => loads.push(resolve)));
  b.refresh(cx);
  await flush();
  for (revision = 1; revision <= 2; revision++) {
    b.refresh(cx, "start");
    b.refresh(cx, "timer");
    await flush();
    assert.equal(loads.length, 1);
    loads.shift()(revision === 1 ? ok([]) : { code: 1, stderr: JSON.stringify({ error: { message: "Inbox offline" } }) });
    await flush();
    assert.equal(feed.status.revision, 0);
    assert.equal(feed.error, revision === 1 ? "" : "Inbox offline");
  }
  loads.shift()(ok([]));
  await flush();
  assert.deepEqual(events, ["", "start", "start"]);
  assert.equal(feed.status.revision, 2);
  assert.equal(feed.error, "");
});

test("notification commands carry the whole target and reject a lost terminal", () => {
  feed.status = parse();
  const events = state.notices(feed.status, []).keys;
  const deliver = id => command(events.find(k => k.endsWith("_" + id)));
  fake.terminals = [{ address: run.terminal, state: "live", labels: { "herdr.bot": bot.id } }];
  deliver(run.terminal);
  assert.deepEqual(fake.ran.at(-1), { name: "agent.focus", args: { terminal: run.terminal } });
  deliver(first.id);
  assert.deepEqual(fake.shared["bots.view"], { page: "inbox", bot: bot.id, id: first.id });
  command(events.find(k => k.startsWith("item_")));
  assert.deepEqual(fake.shared["bots.view"], { page: "item", bot: bot.id, n: 41 });
  fake.terminals = [];
  deliver(run.terminal);
  assert.equal(fake.shared["bots.view"].page, "gone");
  command("new");
  assert.equal(fake.overlays.at(-1).props.view, "dialog");
  assert.equal(fake.overlays.at(-1).kind, "dialog");
});

test("G.13 restores blocked workers through more without a chat, counts each once and opens the right tab", async () => {
  const w = { ...bot.workers[0], status: "blocked" };
  const short = { ...raw, more: true, bots: [{ ...bot, chat: null, running: [], workers: [], items: [] }] };
  fake.read = async () => JSON.stringify(short);
  respond(([cmd]) => ok(cmd === "work" ? [w] : cmd === "item" ? fixture("item-list") : cmd === "chats" ? { conversations: [], runs: [] } : []));
  const button = Object.create(Button.prototype);
  button.refresh(cx);
  await flush();
  const s = feed.status, [b] = s.bots;
  assert.equal(s.needs, 2);
  assert.equal(b.state, "blocked");
  assert.match(b.info, /1 question.*worker.*waits for input/);
  assert.deepEqual(b.blocked, [w]);
  const { fresh, keys } = state.notices(s, []);
  assert.equal(fresh.length, 2);
  const notice = fresh.find(n => n.key === `blocked_${bot.id}_${w.terminal}`);
  assert.match(notice.body, /#40 worker.*waits for input/);
  assert.equal(state.notices(s, keys).fresh.length, 0);
  assert.equal(state.updated(s, { ...b.items[0], status: "working", ask: undefined }).needs, 1);
  fake.terminals = [{ address: w.terminal, state: "live", labels: { "herdr.bot.worker": bot.id } }];
  command(notice.key);
  assert.deepEqual(fake.ran.at(-1), { name: "agent.focus", args: { terminal: w.terminal } });
  fake.terminals = [];
  command(notice.key);
  assert.equal(fake.shared["bots.view"].page, "gone");
});

test("only expansion reads a full card and its attachments", async () => {
  const calls = respond(args => ok(fixture(args[0] + "-show")));
  const card = await readCard(bot, first.id);
  assert.deepEqual(card.run.result.files, ["1/standup.md"]);
  assert.deepEqual(calls, [
    ["inbox", "show", "-json", "-bot", bot.id, first.id],
    ["chats", "show", "-json", "-bot", bot.id, "-view", "summary", "-run", first.run],
  ]);
  respond(() => ({ code: 3, stderr: JSON.stringify(fixture("error")) }));
  await assert.rejects(readCard(bot, first.id), /No longer available/);
  const old = { ...first, read: true, at: new Date(Date.now() - 32 * 86400000).toISOString() };
  const oldCalls = respond(a => a[0] === "inbox" ? ok(old) : { code: 3 });
  assert.deepEqual(await readCard(bot, first.id), { item: old });
  assert.equal(oldCalls.length, 2);
});

test("an acknowledgement sends only the ids the user saw, even if another result arrived", async () => {
  feed.status = parse();
  const ids = state.page(feed.status.inbox.items, {}).unread;
  feed.status.inbox.items.push({ ...first, id: "another" });
  feed.status.inbox.unread++;
  const calls = respond(() => ok([]));
  const p = new Panel();
  acknowledge(p, ids, cx);
  await flush();
  assert.deepEqual(calls, [["inbox", "-json", "-recent", "-ack", ids[0], "-ack", ids[1], "-ack", ids[2], "-ack", ids[3]]]);
  assert.equal(feed.status.inbox.unread, 1);
  assert.equal(feed.status.inbox.items.at(-1).read, false);
});

test("a task stays busy across unrelated ticks, ends on success, CLI error or timeout", async () => {
  let finish;
  const p = new Panel();
  respond(() => new Promise(resolve => { finish = resolve; }));
  p.doctor(bot, cx);
  await flush();
  p.path = { page: "list" };
  p.load(cx, bot, "tick");
  assert.ok(p.busy);
  finish(ok({ message: "Hooks connected", findings: [] }));
  await flush();
  assert.equal(p.report.report.message, "Hooks connected");
  assert.ok(!p.busy);
  respond(() => ({ code: 1, stderr: JSON.stringify({ error: { kind: "execution", message: "Cannot read.", hint: "Check permissions." } }) }));
  p.doctor(bot, cx);
  await flush();
  assert.equal(p.error, "Cannot read. Check permissions.");
  assert.ok(!p.busy);
  respond(() => Promise.reject(new Error("herdr.exec: sh took longer than 30 s and was stopped")));
  p.chat(bot, cx);
  await flush();
  assert.equal(p.error, "Command timed out");
  assert.ok(!p.busy);
});

test("an accepted request polls chats show once per tick until final", async () => {
  const p = new Panel();
  p.path = { page: "journal", run: first.run };
  const states = ["queued", "deferred_limit", "running", "waiting_limit", "running", "done"];
  const calls = respond(() => ok({ run: { status: states.shift() }, journal: [] }));
  for (const tick of [1, 1, 2, 3, 4, 5, 6, 7]) {
    p.load(cx, bot, tick);
    await flush();
  }
  assert.equal(calls.length, 6);
  assert.ok(calls.every(a => a.includes("-view") && a.includes("journal")));
  assert.equal(p.detail.value.run.status, "done");
  assert.equal(p.detail.loading, false);
});

test("a working item omitted from the snapshot restores the bot's status after more", async () => {
  const job = fixture("item-list").find(i => i.status === "working");
  const short = { ...raw, more: true, bots: [{ ...bot, running: [], needsYou: 0, items: [] }] };
  fake.read = async () => JSON.stringify(short);
  respond(a => ok(a[0] === "item" ? [job] : a[0] === "work" ? [] : a[0] === "chats" ? { conversations: [], runs: [] } : fixture("inbox")));
  const b = Object.create(Button.prototype);
  b.refresh(cx);
  await flush();
  assert.equal(feed.status.bots[0].state, "working");
  assert.equal(feed.status.bots[0].info, job.title);
});

test("G.13 reads 500 long questions through more and pages all of them in bounded batches", async () => {
  const [item] = fixture("item-list");
  const items = Array.from({ length: 500 }, (_, n) => ({ ...item, n: n + 1, ask: { ...item.ask, question: "я".repeat(1100) } }));
  assert.ok(Buffer.byteLength(JSON.stringify(items)) > 1 << 20);
  const short = { ...raw, bots: [{ ...bot, needsYou: 501, items: [] }], more: true };
  fake.read = async () => JSON.stringify(short);
  const calls = respond(a => ok(a[0] === "item" ? items : a[0] === "work" ? [] : a[0] === "chats" ? { conversations: [], runs: [] } : fixture("inbox")));
  const b = Object.create(Button.prototype);
  b.release = raw.daemon.version;
  feed.stopped = true;
  b.refresh(cx);
  await flush();
  assert.deepEqual(calls, [["inbox", "-json", "-recent"], ["item", "list", "-json", "-bot", bot.id, "-brief"],
    ["work", "list", "-json", "-bot", bot.id], ["chats", "-json", "-bot", bot.id]]);
  assert.equal(feed.status.needs, 501);
  const questions = state.sections(feed.status.bots[0].items).needs_you, seen = [];
  for (let index = 0; ; index++) {
    const batch = state.portion(questions, index, 10);
    assert.equal(batch.items.length, 10);
    for (const q of batch.items) {
      assert.equal(q.ask.question.length, 1100);
      seen.push(q.n);
    }
    if (index + 1 === batch.pages) break;
  }
  assert.deepEqual(seen, items.map(i => i.n));
  assert.equal(state.notices(feed.status, []).fresh.filter(n => state.questionTarget(n.key)).length, 500);
});

test("both answer paths pin the old card and recover a changed question even with the same options", async () => {
  const { answer } = await import("./ask.js");
  for (const option of [undefined, "Завтра"]) {
    const p = new Panel(), [i] = bot.items;
    p.path = { page: "list" };
    feed.status = parse();
    const fresh = fixture("item-show");
    fresh.ask.question = "Перенести запуск?";
    fresh.ask.askedAt = "2026-12-12T11:57:00.000000002+03:00";
    const calls = respond(args => args[1] === "show" ? ok(fresh) : {
      code: 2, stderr: JSON.stringify({ error: { message: "Question changed", hint: "Run herdr-bots -h for usage." } }),
    });
    const draft = { input: { value: () => "  мой ответ  " } };
    answer(p, cx, bot, i, draft, option);
    await flush();
    assert.deepEqual(calls, [
      ["item", "answer", "-json", "-bot", bot.id, "-via", "panel", "-asked-at", i.ask.askedAt,
        option ? "-option" : "-text", option ?? "  мой ответ  ", "41"],
      ["item", "show", "-json", "-bot", bot.id, "-brief", "41"],
    ]);
    assert.equal(draft.error, "Question changed");
    assert.deepEqual(feed.status.bots[0].items[0].ask, fresh.ask);
    assert.equal(feed.status.needs, 2);
  }
});

test("a refused answer retains its draft and reason, retry removes the question and only its count", async () => {
  const { answer } = await import("./ask.js");
  const p = new Panel(), draft = { input: { value: () => "Позже" } };
  p.path = { page: "list" };
  feed.status = parse();
  const b = feed.status.bots[0], i = b.items[0];
  respond(() => ({ code: 1, stderr: JSON.stringify({ error: { message: "Cannot write." } }) }));
  answer(p, cx, b, i, draft);
  await flush();
  assert.equal(draft.error, "Cannot write.");
  assert.equal(draft.input.value(), "Позже");
  assert.ok(!p.busy);
  respond(a => ok(a[1] === "show" ? { ...i, bot: b.id, status: "working", ask: undefined } : { id: "run1" }));
  answer(p, cx, b, i, draft);
  await flush();
  assert.equal(feed.status.needs, 1);
  assert.equal(feed.status.bots[0].needsYou, 1);
  assert.equal(feed.status.bots[0].info, "Run 18 waits for input");
  assert.equal(state.sections(feed.status.bots[0].items).needs_you.length, 0);
  assert.deepEqual(feed.status.inbox, raw.inbox);
});

test("comment, close, drop and reopen use the item's UUID and warn only for active linked one-shots", async () => {
  const { change } = await import("./ask.js");
  const p = new Panel(), i = fixture("item-show");
  p.path = { page: "item", bot: i.bot, n: i.n };
  feed.status = parse();
  p.comment.set_value("Тесты прошли");
  let rules = [{ id: "a_1", name: "Wake", enabled: true, trigger: { once: true }, item: i.n }];
  rules.push({ ...rules[0], item: 42 }, { ...rules[0], enabled: false }, { ...rules[0], trigger: { schedule: "hourly" } });
  const calls = respond(a => ok(a[0] === "automations" ? rules : a[0] === "work" ? bot.workers : a[1] === "show" ? i : { id: "run" }));
  const send = async (action, confirmed) => { change(p, cx, bot, i, action, confirmed); await flush(); };
  await send("comment");
  assert.equal(p.comment.value(), "");
  await send("done");
  assert.deepEqual(p.confirm, { action: "done", once: [{ id: "a_1", name: "Wake" }], workers: [] });
  assert.equal(calls.length, 4);
  await send("done", true);
  assert.ok(!p.confirm);
  rules = rules.slice(1);
  await send("set");
  await send("cancel");
  assert.deepEqual(p.confirm, { action: "cancel", once: [], workers: [] });
  await send("cancel", true);
  assert.ok(p.confirm);
  p.reason.set_value("Duplicate");
  await send("cancel", true);
  await send("set");
  await send("done");
  const args = (action, ...extra) => ["item", action, "-json", "-bot", bot.id, "-via", "panel", ...extra, "41"];
  const reopen = ["item", "set", "-json", "-bot", bot.id, "-status", "working", "41"];
  assert.deepEqual(calls.filter(a => a[0] === "item" && a[1] !== "show"), [
    args("comment", "-text", "Тесты прошли"), args("done"), reopen, args("cancel", "-reason", "Duplicate"), reopen, args("done"),
  ]);
});

test("a successful comment leaves the next draft in the field", async () => {
  const { change } = await import("./ask.js");
  const p = new Panel(), i = fixture("item-show");
  p.path = { page: "item", bot: i.bot, n: i.n };
  const calls = respond(() => ok({ id: "run" }));
  p.comment.set_value("First");
  change(p, cx, bot, i, "comment");
  p.comment.set_value("Second");
  await flush();
  assert.deepEqual(calls.map(a => a.at(-2)), ["First"]);
  assert.equal(p.comment.value(), "Second");
});

test("the item and home screen read details on ticks and keep the user's comment", async () => {
  const p = new Panel();
  feed.status = parse();
  const calls = respond(a => ok(fixture(a[0] === "chats" ? "chats" : a[0] + "-" + a[1])));
  p.path = { page: "home", bot: bot.id };
  p.load(cx, bot, 1);
  await flush();
  assert.deepEqual(p.detail.value.items, fixture("item-list"));
  p.detail = null;
  p.path = { page: "item", bot: bot.id, n: 41 };
  p.comment.set_value("Draft");
  for (const tick of [1, 1, 2]) { p.load(cx, bot, tick); await flush(); }
  assert.equal(p.comment.value(), "Draft");
  assert.deepEqual(p.detail.value.item, fixture("item-show"));
  const show = ["item", "show", "-json", "-bot", bot.id, "41"];
  assert.deepEqual(calls.filter(a => a[0] === "item"), [["item", "list", "-json", "-bot", bot.id, "-brief", "-all"], show, show]);
});

test("Open chat asks for the main address again without starting a job", async () => {
  const p = new Panel();
  fake.shared["bots.tabs"] = [];
  const calls = respond(() => ok({ bot: bot.id, conversation: "main" }));
  for (let i = 0; i < 2; i++) {
    p.chat(bot, cx);
    await flush();
  }
  assert.deepEqual(calls, Array(2).fill(["chat", "-json", "-bot", bot.id]));
  assert.deepEqual(fake.shared["bots.tabs"], [{ owner: bot.id, title: bot.name, conversation: "main" }]);
  assert.equal(fake.shared["bots.tab"], bot.id + "/main");
  assert.deepEqual(fake.ran.at(-2).args, { stack: "bot-area", child: "bot-chat" });
});

test("closing an unanswered item removes its card and count before the next tick, also with more", async () => {
  const p = new Panel(), i = fixture("item-show");
  feed.status = parse({ ...raw, more: true });
  p.path = { page: "item", bot: bot.id, n: i.n };
  const closed = { ...i, closedAt: i.updatedAt, status: "done", ask: undefined };
  respond(([cmd, sub]) => ok(cmd === "chats" ? fixture("chats") : cmd === "automations" || cmd === "work" ? [] : sub === "show" ? closed : { id: "run" }));
  const { change } = await import("./ask.js");
  change(p, cx, bot, i, "done");
  await flush();
  p.load(cx, bot, now);
  await flush();
  assert.equal(p.detail.value.item.status, "done");
  assert.equal(feed.status.needs, 1);
  assert.equal(feed.status.bots[0].needsYou, 1);
  assert.deepEqual(state.sections(feed.status.bots[0].items).finished.map(x => x.n), [41]);
  assert.ok(!state.notices(feed.status, []).fresh.some(n => state.questionTarget(n.key)));
});

test("an item answer that wakes a run refreshes its activity and available run links", async () => {
  const p = new Panel(), i = fixture("item-show");
  feed.status = parse();
  p.path = { page: "item", bot: bot.id, n: i.n };
  let sent = false;
  const { answer } = await import("./ask.js");
  const calls = respond(([cmd, sub]) => {
    if (cmd === "automations") return ok([]);
    if (cmd === "chats") return ok({ conversations: [], sessions: [], runs: sent ? [{ id: "wake" }] : [] });
    if (sub === "answer") { sent = true; return ok({ id: "wake" }); }
    return ok(sent ? { ...i, status: "working", ask: undefined, events: [...i.events, { kind: "answer", run: "wake" }] } : i);
  });
  p.load(cx, bot, now);
  await flush();
  answer(p, cx, bot, i, {}, "Завтра");
  await flush();
  p.load(cx, bot, now);
  await flush();
  const { item, chats } = p.detail.value;
  assert.equal(item.events.at(-1).run, "wake");
  assert.deepEqual(chats.runs, [{ id: "wake" }]);
  assert.equal(calls.filter(a => a[0] === "item" && a[1] === "show").length, 2);
});
