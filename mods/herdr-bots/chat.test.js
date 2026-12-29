import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import "../../tools/fakes/hooks.mjs";
import { fake } from "../../tools/fakes/herdr.mjs";
import { tabId, notices, parseStatus, updated } from "./state.js";
import { decode, readPage, stepTitle, transcript } from "./transcript.js";

const modules = {
  herdr: `export const hc = () => {}, terminals = () => [], window = () => ({ visible:f.visible, platform:"macos" }),
    layout = () => ({id:"main-stack",active:"bot-area",children:[{id:"bot-area",active:f.view}]}),
    readTextFile = path => f.read(path), pickFiles = async () => f.picked, knownAgents = async () => f.known;`,
  "gpui-kit": "export const div = f.element, image = path => { f.images.push(path); return f.element(); }, svg = f.element;",
  "gpui-base": `export const v_flex = f.element, h_flex = f.element, TextView = { markdown: (_, text) => f.element().child(text) };
  export const Textarea = { new: f.element }, Popover = { new: f.element };
  export const Scrollbar = { vertical: id => { f.bars.push(id); return f.element(); } };
  export const ScrollHandle = { new: () => ({
    offset() { return {y:this.y ?? 100}; }, viewport_size:()=>({height:100}), content_size() { return {height:this.content ?? 200}; }, release(){}, scroll_to_item(){}
  }) };
  import { InputState as Base } from "${new URL("../../tools/fakes/gpui-base.mjs", import.meta.url)}";
  export class InputState extends Base {
    release() { this.closed=true; }
    on(key, fn) { if (key === "change" || key === "paste_other") this[key] = fn; }
    set_value(text) { super.set_value(text); this.change?.({}, {notify(){}}); }
  }
  export const TextareaState = InputState;`,
};
const ids = new WeakMap();
fake.element = () => {
  const el = new Proxy({}, { get: (_, key) => (value, fn) => {
    if (key === "id") ids.set(el, value);
    const id = ids.get(el);
    if (key === "child" && typeof value === "string") fake.text.push(value);
    if (key === "child" && fake.scrollers.includes(id)) fake.rows.push(ids.get(value));
    if (key === "when" && value) fn(el);
    if (key === "on_click") fake.clicks.set(id, value);
    if (key === "on_action") fake.actions.set(value, fn);
    if (key === "min_h" && id?.startsWith("feed-")) fake.feedMin = value;
    if (key === "overflow_y_scroll") fake.scrollers.push(id);
    if (key === "h") fake.heights.set(id, value);
    if (key === "on_size_change") fake.sizes.set(id, value);
    if (key === "on_scroll_wheel") fake.wheels.set(id, value);
    if (key === "on_mouse_down") fake.presses.set(id, fn);
    return el;
  } });
  return el;
};
registerHooks({ resolve(name, ctx, next) {
  if (!(name in modules)) return next(name, ctx);
  const file = new URL(`../../tools/fakes/${name}.mjs`, import.meta.url);
  const source = `export * from "${file}"; const f = globalThis.__herdrFake; ${modules[name]}`;
  return { shortCircuit: true, url: "data:text/javascript," + encodeURIComponent(source) };
} });
const { Chat, Conversation } = await import("./chat.js");
const { summary, turnTitle } = await import("./transcript.js");
const question = await import("./question.js");
const { attach } = await import("./composer.js");
const { Button, feed, command } = await import("./button.js");
const { openChat, closeBot, closeTerminals } = await import("./open.js");
const fixture = name => JSON.parse(readFileSync(new URL(`./fixtures/${name}.json`, import.meta.url)));
const ok = value => ({ code: 0, stdout: JSON.stringify(value) });
const flush = () => new Promise(resolve => setImmediate(resolve));
const tab = { owner: "B", title: "Scout", conversation: "A" };
const snap = { bot: "B", conversation: "A", run: "R", attempt: 1, through: "p1", revision: "D:01", state: "running",
  canStop: true, diagnosis: { trusted: true }, queued: 0 };
const cx = { notify() {}, spawn(fn) { fn(this); }, bind_keys(keys) { this.keys = keys; }, stop_propagation() {},
  focus_handle: () => ({ focus() { fake.focusedCard = true; }, is_focused: () => true }), write_to_clipboard(text) { fake.copied = text; },
  timer: { after(_ms, fn) { (cx.later ??= []).push(() => fn(cx)); }, every(ms, fn) { cx.tick = () => fn(cx); return { cancel() {} }; } } };
function setup(handler = () => ok({})) {
  const calls = [];
  fake.visible = true;
  fake.view = "bot-chat";
  fake.ran = [];
  fake.shared = { "bots.tabs": [tab], "bots.tab": tabId(tab) };
  fake.read = async () => JSON.stringify(snap);
  feed.stopped = false;
  feed.unread.clear();
  fake.exec = async (cmd, args) => {
    if (args.at(-1) === "version") return ok(fixture("version"));
    let flags = [cmd, ...args];
    if (cmd === "sh") {
      if (args[2] === "paste-image") flags = ["paste-image"];
      else if (args[2] === "preview-image") flags = ["preview-image", args.at(-1)];
      else flags = args.slice(4);
    }
    calls.push(flags);
    return handler(flags);
  };
  const c = new Conversation(tab);
  c.snapshot = snap;
  c.through = snap.through;
  return { calls, c };
}

function draw(c) {
  fake.text = [];
  fake.images = [];
  fake.bars = [];
  fake.scrollers = [];
  fake.rows = [];
  fake.feedMin = undefined;
  fake.clicks = new Map();
  fake.actions = new Map();
  fake.heights = new Map();
  fake.sizes = new Map();
  fake.wheels = new Map();
  fake.presses = new Map();
  fake.rootId = ids.get(Chat.prototype.render.call({ current: c, asking: cx.focus_handle() }, {}, cx));
  return fake.text;
}

test("reply files open and reveal their own run paths, removed files have no actions", async () => {
  const { c, calls } = setup();
  const files = ["1/report.pdf", "2/report.pdf"];
  c.events = [{ event: "final", pos: "p1", run: "R", text: "", files }];
  const text = draw(c);
  assert.equal(text.filter(t => t === "report.pdf").length, 2);
  assert.equal(text.filter(t => t === "Show in Finder").length, 2);
  const path = "/Users/me/.local/share/herdr-bots/state/runs/R/files/2/report.pdf";
  fake.clicks.get(path)({}, cx);
  fake.clicks.get("reveal-" + path)({}, cx);
  await flush();
  assert.deepEqual(calls, [["open", path], ["open", "-R", path]]);
  c.events = [{ ...c.events[0], filesUnavailable: true }];
  assert.ok(draw(c).some(t => t.includes("report.pdf") && t.includes("removed")));
  assert.ok(!fake.clicks.has(path) && !fake.clicks.has("reveal-" + path));
});

test("history previews open their original attachments and release only temporary copies", async () => {
  let seq = 0;
  const { c, calls } = setup(([cmd]) => cmd === "preview-image" ? { code: 0, stdout: "image-" + ++seq + ".png" } : ok({}));
  const chat = new Chat(cx);
  chat.conversations.set(c.id, c);
  c.events = [
    { event: "message", author: "owner", pos: "p1", run: "R", text: "", files: ["1/shot.PNG", "2/shot.PNG"] },
    { event: "message_added", pos: "p2", run: "R", added: "S", text: "Look", files: ["another.jpg"] },
    { event: "final", pos: "p3", run: "R", text: "", files: ["attempt-2/image.webp"] },
  ];
  const paths = ["R/input/1/shot.PNG", "R/input/2/shot.PNG", "S/input/another.jpg", "R/files/attempt-2/image.webp"]
    .map(p => "/Users/me/.local/share/herdr-bots/state/runs/" + p);
  draw(c);
  const tiles = () => paths.map(p => fake.heights.get("preview-" + p));
  const reserved = tiles();
  assert.ok(reserved.every(h => h > 0), "the feed keeps room for an image before it loads");
  for (const path of paths) {
    const load = fake.sizes.get("preview-" + path);
    load({}, cx);
    load({}, cx);
  }
  await flush();
  assert.deepEqual(calls, paths.map(p => ["preview-image", p]));
  const previews = paths.map((_, i) => "data/herdr-bots/previews/image-" + (i + 1) + ".png");
  assert.ok(draw(c).includes("Look"));
  assert.deepEqual(fake.images, previews);
  assert.deepEqual(tiles(), reserved, "a loaded image does not move the text under it");
  fake.clicks.get("preview-" + paths[1])({}, cx);
  fake.clicks.get("reveal-" + paths[3])({}, cx);
  await flush();
  assert.deepEqual(calls.slice(-2), [["open", paths[1]], ["open", "-R", paths[3]]]);
  c.events = [{ ...c.events[0], filesUnavailable: true }, ...c.events.slice(1)];
  assert.ok(draw(c).includes("shot.PNG · File removed"));
  assert.deepEqual(fake.images, previews.slice(2));
  await chat.close();
  assert.deepEqual(calls.at(-1), ["rm", "-f", ...previews.map(p => fake.appHome + "/" + p)]);
});

test("unreadable images stay open to a click and a late preview is discarded on close", async () => {
  const late = Promise.withResolvers();
  const { c, calls } = setup(([cmd, file]) => {
    if (cmd !== "preview-image") return ok({});
    if (file.endsWith("late.gif")) return late.promise;
    throw new Error("unreadable");
  });
  const chat = new Chat(cx);
  chat.conversations.set(c.id, c);
  c.events = [{ event: "message", author: "owner", pos: "p1", run: "R", text: "", files: ["bad.jpg", "late.gif", "file.pdf", "../skip.png"] }];
  draw(c);
  for (const [id, load] of fake.sizes) if (id?.startsWith("preview-")) load({}, cx);
  await flush();
  assert.equal(calls.length, 2);
  const reserved = fake.heights.get("preview-" + calls[0][1]);
  assert.ok(draw(c).includes("bad.jpg"));
  assert.ok(reserved > 0 && fake.heights.get("preview-" + calls[0][1]) === reserved);
  assert.ok(fake.clicks.has("preview-" + calls[0][1]));
  assert.ok(!fake.sizes.has("preview-" + calls[0][1]));
  await chat.close();
  late.resolve({ code: 0, stdout: "late.gif" });
  await flush();
  assert.deepEqual(calls.slice(2), [["rm", "-f", fake.appHome + "/data/herdr-bots/previews/late.gif"]]);
});

test("Go command receipts and journal link one message", async () => {
  const { chat, send, page } = fixture("chat-commands");
  const { events } = await readPage(async () => page, page.through);
  assert.equal(events.length, 1);
  assert.equal(events[0].bot, chat.bot);
  assert.equal(events[0].conversation, chat.conversation);
  assert.equal(send.conversation, chat.conversation);
  assert.equal(events[0].run, send.id);
  assert.equal(events[0].messageId, send.messageId);
  assert.equal(events[0].text, "Hello");
});

test("chat sources expand the full prompt and omit the introduction", () => {
  const { c } = setup();
  c.events = [
    { author: "job", kind: "start", text: "greeting instruction" },
    { author: "schedule", automationName: "Standup", text: "Prepare report" },
    { author: "event", text: "Project changed" },
    { author: "worker", item: 12, text: "Checks passed" },
    { author: "owner", item: 7, text: "Yes" },
    { author: "owner", via: "telegram", text: "Hello" },
    { author: "owner", via: "panel", text: "My draft" },
  ].map((e, i) => ({ ...e, event: "message", pos: String(i) }));
  const text = draw(c);
  for (const title of ["Scheduled · Standup", "Event", "Worker report · #12", "Item · #7", "Telegram", "My draft"])
    assert.ok(text.includes(title), title);
  for (const e of c.events.slice(0, -1)) assert.ok(!text.includes(e.text));
  fake.clicks.get("B/A/1")({}, cx);
  assert.ok(draw(c).includes("Prepare report"));
  fake.clicks.get("B/A/1")({}, cx);
  assert.ok(!draw(c).includes("Prepare report"));
});

test("questions come one at a time, digits choose and the last answer sends them all", async () => {
  const { c, calls } = setup();
  const fields = ["First", "Second", "Third"].map(id => ({ id, question: id, options: [{ label: "Yes", description: "Approve" }, { label: "No" }], free: id === "Third" }));
  fake.read = async () => JSON.stringify({ ...snap, questions: [{ questionId: "q", fields }] });
  await c.update(() => true);
  const q = c.question;
  assert.ok(draw(c).includes("First") && !fake.text.includes("Second") && fake.text.includes("1 of 3") && fake.text.includes("Approve"));
  assert.ok(!fake.clicks.has("send"), "the composer is still there");
  cx.later = [];
  fake.clicks.get("option-0")({}, cx);
  assert.equal(q.index, 0);
  cx.later.shift()();
  assert.equal(q.index, 1);
  // A changed mind within the pause keeps the question.
  draw(c);
  fake.clicks.get("option-1")({}, cx);
  fake.clicks.get("option-1")({}, cx);
  cx.later.shift()();
  assert.equal(q.index, 1);
  fake.clicks.get("step1")({}, cx);
  assert.equal(q.index, 2);
  q.fields[2].picked = "No";
  q.fields[2].input.set_value("Maybe");
  assert.deepEqual(question.answers(q.fields[2]), ["Maybe"]);
  draw(c);
  fake.clicks.get("answer")({}, cx);
  assert.equal(q.index, 1, "the gap is shown before sending");
  draw(c);
  fake.clicks.get("option-0")({}, cx);
  cx.later.shift()();
  draw(c);
  fake.clicks.get("answer")({}, cx);
  await flush();
  assert.deepEqual(JSON.parse(calls[0].at(-1)), { First: ["Yes"], Second: ["Yes"], Third: ["Maybe"] });
});

test("partial label appears only once the streaming turn ends", () => {
  const { c } = setup();
  const part = { event: "text", pos: "p1", run: "R", attempt: 1, itemId: "a", text: "One", partial: true };
  c.events = [part];
  c.snapshot = { ...snap, tail: { itemId: "a", text: " more", offset: 3 } };
  assert.ok(draw(c).includes("One more"));
  assert.ok(!fake.text.includes("Partial reply"));
  c.events.push({ event: "final", pos: "p2", run: "R", attempt: 1, status: "interrupted", partial: true });
  assert.ok(draw(c).includes("Partial reply"));
});

test("conversation keys include the owner, wait for the editor, close without Stop and remove only that bot", () => {
  const { calls } = setup();
  const other = { ...tab, owner: "C" }, file = { path: "/bot/notes" };
  fake.shared["bots.tabs"].push(file, other);
  fake.view = "bot-code";
  fake.shared["bots.tab"] = file.path;
  openChat({ id: "B", name: "Scout" }, "A");
  assert.equal(fake.shared["bots.tab"], file.path);
  assert.equal(fake.ran.at(-1).name, "code.leave");
  assert.deepEqual(fake.shared["bots.next"].at(-2), ["layout.select", { stack: "bot-area", child: "bot-chat" }]);
  fake.view = "bot-chat";
  openChat({ id: "B", name: "Scout" }, "second");
  closeBot("B/second");
  closeTerminals([{}], "B");
  assert.deepEqual(fake.shared["bots.tabs"], [file, other]);
  assert.deepEqual(calls, []);
  assert.ok(!fake.ran.some(r => r.name === "agent.focus"));
});

test("status without terminal or hooks keeps chat questions distinct from Items and opens the notification", () => {
  setup();
  const raw = fixture("status"), b = raw.bots[0];
  delete b.chat;
  delete b.running;
  delete b.hooks;
  Object.assign(b, { questions: 1, questionChats: ["new-r_2"], mainConversation: "home", workers: [], items: [], needsYou: 1 });
  raw.bots = [b];
  feed.status = parseStatus(JSON.stringify(raw), Date.parse(raw.daemon.tickAt));
  const s = updated(feed.status, { bot: b.id, n: 1, ask: { askedAt: "2026-01-01", question: "When?" } });
  assert.equal(s.needs, 2);
  const notice = notices(s, []).fresh.find(n => n.key.startsWith("chat_"));
  assert.ok(notice);
  command(notice.key);
  assert.equal(fake.shared["bots.tab"], b.id + "/new-r_2");
  assert.deepEqual(fake.ran.at(-2).args, { stack: "bot-area", child: "bot-chat" });
});

test("large UTF-8 fragments span forward pages at one upper bound", async () => {
  const text = "🙂".repeat(51200);
  const a = '{"event":"final","text":"' + text.slice(0, 40000);
  const b = text.slice(40000) + '"}';
  const left = { pos: "p1", fragment: a, part: 1 };
  const right = { pos: "p2", fragment: b, part: 2, last: true, offset: Buffer.byteLength(a) };
  for (const after of [null, "p0"]) {
    const calls = [];
    const page = await readPage(async (through, from) => {
      calls.push([through, from]);
      return from === "p2" ? { through: "p3", events: [right], historyTruncated: true }
        : { through: "p3", events: [left], next: "p2", hasMore: true };
    }, undefined, after);
    assert.equal(page.events[0].text, text);
    assert.equal(page.events[0].pos, "p1");
    assert.equal(page.truncated, true);
    assert.deepEqual(calls, [[undefined, after], ["p3", "p2"]]);
  }
  await assert.rejects(readPage(async () => ({ events: [], hasMore: true, next: "p1" }), "p3", "p1"), /did not advance/);
  assert.throws(() => decode([left, { ...right, offset: a.length }]), /Missing part/);
  assert.throws(() => decode([left]), /Incomplete/);
});

const work = rows => rows.filter(r => r.event === "turn").map(r => r.details.map(e => e.text ?? summary(e.steps)));

test("text, live tail, final, interrupted attempt and pending messages reconcile without duplicates", () => {
  const event = { run: "R", attempt: 1, messageId: "m" };
  const events = [{ ...event, event: "message", text: "Hi", author: "owner" },
    { ...event, event: "text", text: "🌿", itemId: "a" }];
  const live = { ...snap, tail: { itemId: "a", offset: 4, text: "hello" } };
  const pending = new Map([["m", event], ["n", { messageId: "n", text: "next" }]]);
  const history = transcript(events);
  const rows = () => history.read(live, pending), shown = () => rows().filter(r => r.event !== "turn").map(r => r.text);
  assert.deepEqual(shown(), ["Hi", "next"]);
  assert.deepEqual(work(rows()), [["🌿hello"]]);
  events.push({ ...event, event: "text", ...live.tail });
  assert.deepEqual(work(rows()), [["🌿hello"]]);
  events.push({ ...event, event: "final", text: "Done", status: "done" });
  assert.deepEqual(shown(), ["Hi", "Done", "next"]);
  assert.deepEqual(work(rows()), []);
  events.push({ ...event, event: "text", attempt: 2, partial: true, text: "Part", itemId: "a" },
    { ...event, event: "final", attempt: 2, status: "error", reconcile: true, partial: true });
  assert.deepEqual(shown().slice(1, 3), ["Done", "Part"]);
  assert.match(shown()[3], /Check completed actions before continuing/);
  assert.equal(transcript([]).read({ ...snap, queue: [{ messageId: "n" }] }, pending).some(r => r.messageId === "n"), false, "a queued message is listed above the composer");
});

test("2,000 tool events make one line with its failures", () => {
  const events = [];
  for (let i = 0; i < 1000; i++) {
    events.push({ event: "tool_started", itemId: i, kind: "command", input: "npm test" });
    events.push({ event: "tool_finished", itemId: i, status: i === 900 ? "error" : "done" });
  }
  const [turn] = transcript(events).read({ ...snap, run: "other" }, new Map());
  assert.equal(turn.details.length, 1);
  assert.equal(summary(turn.details[0].steps), "Ran 1000 commands");
  assert.equal(turn.details[0].steps.filter(s => s.failed).length, 1);
  assert.equal(stepTitle(turn.details[0].steps[900]), "Failed npm test");
  const [other] = transcript([{ event: "tool_finished", name: "fileChange", status: "interrupted", files: ["file.js"] }]).read({ ...snap, run: "other" }, new Map());
  assert.equal(summary(other.details[0].steps), "Interrupted file.js");
});

test("redraws, live text and new commands never replay a long journal", () => {
  const { c } = setup();
  const tool = { run: "R", attempt: 1, name: "commandExecution" };
  const input = "/bin/zsh -lc 'echo first\n" + "x".repeat(4096) + "'";
  let reads = 0;
  for (let i = 0; i < 240; i++) {
    c.events.push({ ...tool, event: "tool_started", itemId: i, get input() { reads++; return input; } },
      { ...tool, event: "tool_finished", itemId: i, status: "done" });
  }
  assert.ok(draw(c).includes("Ran 240 commands"));
  const rows = c.rows(), before = reads;
  assert.ok(before > 0);
  const { steps } = rows[0].details[0];
  assert.ok(steps.every(s => s.title === undefined));
  let checks = 0;
  Object.defineProperty(steps[1], "failed", { get() { checks++; return false; } });
  draw(c);
  assert.equal(c.rows(), rows);
  assert.equal(checks, 0, "the clock does not recount failures");
  c.snapshot = { ...snap, tail: { itemId: "t", text: "Busy" } };
  assert.ok(draw(c).includes("Busy"));
  c.pending.set("m", { messageId: "m", text: "Next", files: [] });
  assert.ok(draw(c).includes("Next"));
  c.pending.clear();
  c.events.push({ ...tool, event: "tool_started", itemId: 240, input });
  assert.ok(draw(c).includes("Running 241 commands"));
  assert.ok(!fake.text.includes("Next"));
  c.events.push({ ...tool, event: "tool_finished", itemId: 240, status: "error" });
  assert.ok(draw(c).includes("Ran 241 commands · 1 failed"));
  assert.equal(reads, before);
});

test("temporary tools and UTF-8 tails never overwrite the journal", () => {
  const { c } = setup(), e = { run: "R", attempt: 1 };
  const tool = { ...e, event: "tool_started", itemId: "t", name: "commandExecution", input: "make", pos: "1" };
  c.events = [tool, { ...e, event: "text", itemId: "a", text: "я🙂", pos: "2" }];
  c.snapshot = { ...snap, tools: [{ ...tool, input: "make test" }, { ...tool, itemId: "u", input: "ls" }],
    tail: { itemId: "a", offset: 2, text: "!" } };
  assert.deepEqual(work(c.rows()), [["Running make test", "я!", "Running ls"]]);
  c.snapshot = snap;
  assert.deepEqual(work(c.rows()), [["Running make", "я🙂"]]);
  c.events.push({ ...e, event: "tool_finished", itemId: "t", status: "done" });
  c.snapshot = { ...snap, tools: [tool], tail: { itemId: "a", offset: 6, text: " done" } };
  assert.deepEqual(work(c.rows()), [["Ran make", "я🙂 done"]]);
  c.events.push({ ...e, event: "final", status: "done", text: "Done" });
  assert.deepEqual(work(c.rows()), [["Ran make"]]);
  assert.ok(!c.rows()[0].live);
});

test("a run of steps reads as a sentence in the order of work", () => {
  const steps = [["Read", "a"], ["commandExecution", "make"], ["fileChange", "", ["a", "b"]], ["Read", "b"], ["fileChange", "", ["a"]], ["mcp__lab__ask", ""]]
    .map(([name, input, files], i) => ({ event: "tool_finished", itemId: i, name, input, files, run: "Q" }));
  const history = transcript(steps);
  const line = () => summary(history.read(snap, new Map())[0].details[0].steps);
  assert.equal(line(), "Read 2 files, ran 1 command, edited 2 files, and used 1 tool");
  steps.push({ event: "tool_started", itemId: 9, name: "Grep", input: "x", run: "Q" });
  assert.match(line(), /^Reading 2 files, .* and searching 1 time$/);
  assert.equal(summary(transcript([{ event: "tool_started", name: "mcp__lab__ask", run: "Q" }]).read(snap, new Map())[0].details[0].steps), "Using mcp__lab__ask");
});

test("the turn folds its work, keeps the answer, decisions and errors, and times itself", () => {
  const { c } = setup();
  const e = { run: "R", attempt: 1 }, at = s => new Date(Date.UTC(2026, 0, 1, 0, 0, s)).toISOString();
  c.events = [{ ...e, event: "message", pos: "1", author: "owner", text: "Go", at: at(0) }, { ...e, event: "accepted", pos: "2", at: at(1) },
    { ...e, event: "text", pos: "3", itemId: "a", text: "Looking around" }, { ...e, event: "tool_finished", pos: "4", itemId: "t", name: "commandExecution", input: "make" },
    { ...e, event: "warning", pos: "5", reason: "index.lock" },
    { ...e, event: "question", pos: "6", questionId: "q", fields: [{ id: "x", question: "Color?" }] },
    { ...e, event: "question_answered", pos: "7", questionId: "q", fields: [{ id: "x", answers: ["Blue"] }] },
    { ...e, event: "text", pos: "8", itemId: "b", text: "All good" }];
  assert.ok(draw(c).some(t => t.startsWith("Working for ")));
  for (const text of ["Looking around", "Ran make", "index.lock", "Color? · Blue", "All good"]) assert.ok(fake.text.includes(text), text);
  c.events.push({ ...e, event: "final", pos: "9", itemId: "b", status: "done", text: "All good", at: at(73) });
  c.snapshot = { ...snap, state: "idle", canStop: false };
  assert.ok(draw(c).includes("Worked for 1m 12s"));
  assert.equal(fake.text.filter(t => t === "All good").length, 1);
  for (const text of ["Looking around", "Ran make", "index.lock"]) assert.ok(!fake.text.includes(text), text);
  assert.ok(fake.text.includes("Color? · Blue"));
  fake.clicks.get("B/A/turn/R/1")({}, cx);
  assert.ok(draw(c).includes("Ran make") && fake.text.includes("index.lock"));
  fake.clicks.get("copy-B/A/9")({}, cx);
  assert.equal(fake.copied, "All good");
  const two = [{ question: "Color?" }, { question: "Key?", secret: true }], answered = [{ answers: ["Blue", "Red"] }, { secret: true }];
  const notes = last => transcript([{ ...e, event: "question", questionId: "z", fields: two }, { ...e, ...last, questionId: "z" }]).read({ run: "other" }, new Map()).filter(r => r.event === "note").map(r => r.text);
  assert.deepEqual(notes({ event: "question_answered", fields: answered }), ["Color? · Blue, Red\nKey? · ••••"]);
  assert.deepEqual(notes({ event: "question_closed" }), ["Color? · Closed\nKey? · Closed"]);
  assert.equal(turnTitle({ at: at(0), endedAt: at(5), status: "canceled" }), "Interrupted after 5s");
  assert.equal(turnTitle({ at: at(0), endedAt: at(3725), status: "error" }), "Failed after 1h 2m");
});

test("an agent switch and a silent turn are visible, the first agent is not announced", () => {
  const e = { run: "R", attempt: 1 };
  const events = [{ event: "conversation_created", pos: "0" }, { event: "segment_started", pos: "1", agent: "codex" },
    { event: "segment_started", pos: "2", agent: "claude" }, { ...e, event: "accepted", pos: "3", handoff: { from: "codex", messages: 1, omitted: true } },
    { ...e, event: "final", pos: "4", status: "done", silent: true }, { event: "segment_started", pos: "5", agent: "claude", reason: "fresh" }];
  const { c } = setup();
  c.events = events;
  const text = draw(c);
  assert.ok(text.includes("Switched to Claude Code · 1 earlier message passed on, long history shortened"));
  assert.ok(text.includes("New Claude Code session") && text.includes("Nothing to report"));
  assert.ok(!text.some(t => t.includes("Switched to Codex")));
});

test("a covered chat keeps its selection and catches up without refocusing", async () => {
  setup(() => ok({ through: "p1", events: [] }));
  const chat = new Chat(cx);
  const questions = [{ questionId: "q", fields: [{ id: "choice", question: "Color?" }] }];
  let reads = 0;
  fake.read = async () => JSON.stringify({ ...snap, questions, revision: "D:0" + ++reads, queue: reads > 1 ? [{ messageId: "w", text: "Waiting", editable: true }] : [] });
  chat.select(tab, cx);
  await flush();
  const c = chat.current, timer = chat.timer, question = c.question;
  c.input.focus = () => assert.fail("stole focus");
  c.input.set_value("Draft");
  c.scroll.y = 20;
  c.follow = false;
  c.expanded.add("step");
  question.fields[0].input.set_value("Blue");
  fake.visible = false;
  assert.ok(draw(c).includes("Color?"));
  Object.create(Button.prototype).render({}, cx);
  assert.equal(chat.current, c);
  cx.tick();
  assert.equal(chat.timer, timer);
  assert.equal(chat.current, c);
  assert.equal(reads, 1);
  fake.visible = true;
  cx.tick();
  await flush();
  assert.ok(draw(chat.current).includes("Waiting"));
  assert.equal(reads, 2);
  assert.equal(c.input.value(), "Draft");
  assert.equal(c.scroll.offset().y, 20);
  assert.equal(c.follow, false);
  assert.ok(c.expanded.has("step"));
  assert.equal(c.question, question);
  assert.equal(c.question.fields[0].input.value(), "Blue");
  assert.ok(feed.unread.has(c.id));
  chat.close();
});

test("a chat restored before the window shows loads by itself", async () => {
  setup(() => ok({ through: "p1", events: [{ pos: "p0", event: { event: "final", text: "Hello" } }], first: "p0" }));
  fake.visible = false;
  const chat = new Chat(cx);
  chat.select(tab, cx);
  await flush();
  fake.visible = true;
  cx.tick();
  await flush();
  assert.ok(draw(chat.current).includes("Hello"));
  chat.close();
});

test("only cursor changes launch a page request, even across a burst and hidden tab", async () => {
  const { calls } = setup(args => ok({ through: args[args.indexOf("-through") + 1], events: [], first: "p0" }));
  const chat = new Chat(cx);
  let snapshot = snap, reads = 0;
  fake.read = async () => { reads++; return JSON.stringify(snapshot); };
  chat.select(tab, cx);
  await flush();
  const a = chat.current;
  a.input.set_value("Draft");
  a.scroll.y = 20;
  a.leave();
  snapshot = { ...snap, revision: "D:02", tail: { text: "Streaming" } };
  for (let i = 0; i < 100; i++) chat.refresh();
  cx.tick();
  await flush();
  assert.equal(reads, 2);
  assert.equal(calls.length, 1);
  assert.equal(a.follow, false);
  assert.ok(feed.unread.has("B/A"));
  fake.visible = false;
  chat.refresh();
  cx.tick();
  assert.equal(reads, 2);
  fake.visible = true;
  fake.shared["bots.tab"] = "B/C";
  snapshot = { ...snap, conversation: "C" };
  chat.select({ ...tab, conversation: "C" }, cx);
  await flush();
  assert.equal(chat.current.input.value(), "");
  assert.ok(!feed.unread.has("B/C"));
  fake.shared["bots.tab"] = "B/A";
  snapshot = { ...snap, revision: "D:03", through: "p3" };
  chat.select(tab, cx);
  await flush();
  assert.equal(chat.current.input.value(), "Draft");
  assert.equal(chat.current.scroll.offset().y, 20);
  assert.deepEqual(calls.at(-1).slice(-4), ["-through", "p3", "-after", "p1"]);
  snapshot = snap;
  chat.refresh();
  cx.tick();
  await flush();
  assert.equal(chat.current.through, "p3");
  chat.close();
});

test("the pub watch filters chat-only changes and refreshes both views for the root", async () => {
  setup();
  let send, status = 0, chats = 0;
  fake.watchFolder = () => new Promise(resolve => { send = resolve; });
  const b = Object.create(Button.prototype);
  b.dir = "/pub";
  b.refresh = () => status++;
  feed.chat = { refresh() { chats++; } };
  b.watch(cx);
  for (const path of ["/pub/chat-B-A.json", "/pub/chat-B-C.json", "/pub"]) {
    send([path]);
    await flush();
  }
  fake.view = "bot-code";
  send(["/pub/chat-B-A.json"]);
  await flush();
  assert.deepEqual([status, chats], [1, 2]);
  assert.ok(feed.unread.has("B/A"));
  send([]);
  feed.chat = null;
});

test("send retries a lost acknowledgement with one id and preserves a newer draft", async () => {
  let finish;
  const { calls, c } = setup(() => new Promise(resolve => { finish = resolve; }));
  c.input.set_value("First");
  c.send(cx);
  c.send(cx);
  await flush();
  assert.equal(calls.length, 1);
  finish({ code: 0, stdout: "" });
  await flush();
  assert.ok(c.sendError);
  assert.equal(c.input.value(), "First");
  c.send(cx, true);
  await flush();
  assert.deepEqual(calls[1], calls[0]);
  assert.deepEqual(calls[1].slice(-4), ["-via", "panel", "-text", "First"]);
  c.input.set_value("Second");
  c.input.set_value("First");
  finish(ok({ conversation: "A", messageId: c.retry.messageId }));
  await flush();
  assert.equal(c.input.value(), "First");
  assert.equal(c.pending.size, 1);
});

test("multi-field questions answer once, ignore revoked clicks and reject a late response", async () => {
  const { calls, c } = setup(() => ({ code: 4, stderr: JSON.stringify({ error: { message: "late" } }) }));
  const question = { questionId: "q", fields: [{ id: "color", multiSelect: true }, { id: "name", free: true }] };
  fake.read = async () => JSON.stringify({ ...snap, questions: [question] });
  await c.update(() => true);
  const q = c.question;
  q.fields[0].selected.add("Red");
  q.fields[0].selected.add("Blue");
  c.control(cx, "answer", q);
  assert.equal(calls.length, 0);
  q.fields[1].input.set_value("Scout");
  c.control(cx, "answer", q);
  c.control(cx, "answer", q);
  await flush();
  assert.equal(calls.length, 1);
  assert.deepEqual(JSON.parse(calls[0].at(-1)), { color: ["Red", "Blue"], name: ["Scout"] });
  assert.match(c.actionError, /closed/);
  assert.equal(q.closed, true);
  fake.read = async () => JSON.stringify({ ...snap, revision: "D:02", questions: [] });
  await c.update(() => true);
  c.control(cx, "answer", q);
  await flush();
  assert.equal(calls.length, 1);
  assert.ok(q.fields.every(f => f.input.closed));
});

test("an answer that never arrived can be sent again, a withdrawn message gets a new id", async () => {
  const { c, calls } = setup(() => ({ code: 7, stderr: JSON.stringify({ error: { message: "no daemon" } }) }));
  fake.read = async () => JSON.stringify({ ...snap, questions: [{ questionId: "q", fields: [{ id: "a", free: true }] }] });
  await c.update(() => true);
  c.question.fields[0].input.set_value("Blue");
  for (let i = 1; i < 3; i++) {
    c.control(cx, "answer", c.question);
    await flush();
    assert.equal(calls.length, i);
    assert.equal(c.question.sent, false);
  }
  const s = setup(() => ({ code: 4, stderr: JSON.stringify({ error: { message: "taken" } }) }));
  s.c.input.set_value("Go");
  s.c.send(cx);
  await flush();
  assert.equal(s.c.retry, null);
  assert.ok(draw(s.c).some(t => t.includes("removed from the queue")) && !fake.clicks.has("retry-send"));
  s.c.send(cx);
  await flush();
  const id = args => args[args.indexOf("-message-id") + 1];
  assert.notEqual(id(s.calls[0]), id(s.calls[1]));
});

test("Stop withdraws a masked question synchronously and targets exactly one attempt", async () => {
  const { c, calls } = setup();
  fake.read = async () => JSON.stringify({ ...snap, questions: [{ questionId: "q", fields: [{ id: "key", secret: true }] }] });
  await c.update(() => true);
  const q = c.question;
  assert.equal(q.fields[0].input.masked, true);
  c.control(cx, "stop");
  c.control(cx, "stop");
  assert.equal(c.question, null);
  c.control(cx, "answer", q);
  await flush();
  assert.deepEqual(calls, [["stop", "-json", "-bot", "B", "-conversation", "A", "-run", "R", "-attempt", "1"]]);
});

test("Allow and start alone grants trust, while Retry keeps the original permissions", async () => {
  const { calls, c } = setup();
  c.snapshot = { ...snap, diagnosis: { trusted: false, home: "/bots/scout" } };
  assert.equal(c.state(), "trust");
  assert.equal(c.enabled(), false);
  c.control(cx, "trust");
  c.control(cx, "trust");
  await flush();
  c.snapshot = { ...snap, state: "waiting_login" };
  assert.equal(c.enabled(), false);
  c.control(cx, "retry");
  await flush();
  assert.deepEqual(calls, [["chat", "-json", "-bot", "B", "-trust"], ["chat", "-json", "-bot", "B"]]);
});

test("private answers never enter argv or the transcript and are removed on refusal", async () => {
  const { calls, c } = setup(([cmd]) => cmd === "mktemp" ? { code: 0, stdout: "/private/dir\n" }
    : cmd === "answer" ? { code: 2, stderr: JSON.stringify({ error: { message: "invalid" } }) } : ok({}));
  let written;
  fake.writeTextFile = (...args) => { written = args; };
  const q = { questionId: "q", fields: [{ id: "key", secret: true }] };
  fake.read = async () => JSON.stringify({ ...snap, questions: [q] });
  await c.update(() => true);
  c.question.fields[0].input.set_value("private value");
  c.control(cx, "answer", c.question);
  await flush();
  assert.deepEqual(written, ["/private/dir/answers", '{"key":["private value"]}', null]);
  assert.ok(!JSON.stringify(calls).includes("private value"));
  assert.deepEqual(calls[1].slice(-2), ["-answers-file", "/private/dir/answers"]);
  assert.deepEqual(calls.slice(-2), [["rm", "-f", "/private/dir/answers"], ["rmdir", "/private/dir"]]);
  assert.equal(c.question.sent, false);
  const rows = transcript([{ ...q, event: "question" }, { ...q, event: "question_answered" },
    { ...q, event: "question_closed" }]).read(snap, new Map());
  assert.deepEqual(rows.filter(r => r.event === "note").map(r => r.text), ["Question · ••••"]);
});

test("visible questions are seen without a toast, other conversations still notify", async () => {
  setup();
  const b = Object.create(Button.prototype);
  b.check = async () => {};
  const raw = fixture("status");
  raw.bots = [{ ...raw.bots[0], id: "B", telegram: null, chat: null, running: [], questions: 2, questionChats: ["A", "other"], workers: [], items: [] }];
  fake.read = async () => JSON.stringify(raw);
  fake.notes = [];
  fake.closed = [];
  b.refresh(cx);
  await flush();
  const chats = () => fake.notes.filter(n => n.body === "Open chat to answer").map(n => n.action.name);
  assert.deepEqual(chats(), ["herdr-bots.chat_B_other"]);
  fake.visible = false;
  b.refresh(cx);
  await flush();
  assert.equal(chats().length, 1);
  raw.bots[0].questionChats = [];
  b.refresh(cx);
  await flush();
  assert.equal(chats().length, 1);
  raw.bots[0].questionChats = ["A"];
  b.refresh(cx);
  await flush();
  assert.equal(chats().at(-1), "herdr-bots.chat_B_A");
  assert.deepEqual(fake.closed, ["1"]);
  fake.visible = true;
  b.refresh(cx);
  await flush();
  assert.deepEqual(fake.closed, ["1", "2"]);
});

function bots(agent, extra = {}) {
  feed.status = { bots: [{ id: "B", name: "Scout", slug: "scout", mainConversation: "A", chats: [{ id: "A", title: "Hi", main: true }], agent, ...extra }] };
}

test("the agent line shows what the next message uses", () => {
  const { c } = setup();
  const actualProfile = { agent: "codex", model: "m", effort: "high" };
  bots({ agent: "codex" });
  c.snapshot = { ...snap, profile: { agent: "codex" }, diagnosis: { trusted: true, actualProfile, modelName: "Lab Model" } };
  assert.ok(draw(c).includes("Codex · Lab Model · high"));
  bots({ agent: "codex", model: "other", effort: "low" });
  assert.ok(draw(c).includes("Codex · other · low"));
  c.snapshot.queue = [{ messageId: "q", text: "Later", choice: { agent: "claude", model: "opus" } }];
  assert.ok(draw(c).includes("Claude Code · opus"));
  // A separate run keeps the agent of its automation.
  bots({ agent: "codex" }, { mainConversation: "other" });
  c.snapshot = { ...snap, dedicated: true, profile: { agent: "claude", model: "opus" } };
  assert.ok(draw(c).includes("Claude Code · opus") && !fake.clicks.has("pick-codex"));
  feed.status = null;
});

const specs = ["codex", "claude", "pi"].map(key => ({ key, name: { codex: "Codex", claude: "Claude Code", pi: "Pi" }[key], roles: key === "pi" ? ["worker"] : ["bot"], modelFlags: true }));
const models = { models: [{ id: "opus", name: "Opus", efforts: [{ id: "high" }, { id: "low" }] }], agentDefault: { model: "opus", effort: "high" } };

test("another agent is confirmed first and travels with the next message", async () => {
  const { c, calls } = setup(args => ok(args[0] === "agent" ? specs : args.includes("models") ? models
    : args[0] === "send" ? { conversation: "A", messageId: args[args.indexOf("-message-id") + 1] } : {}));
  bots({ agent: "codex" });
  fake.known = specs.map(s => ({ key: s.key, installed: true }));
  const { Picker } = await import("./picker.js");
  c.picker = new Picker(cx, async () => models, (cx, p) => c.choose(cx, p));
  c.picker.show(cx, c.profile(), c.pick);
  await flush();
  await flush();
  assert.ok(draw(c).includes("Claude Code") && !fake.clicks.has("pick-pi"), "only agents with bot chat");
  fake.clicks.get("pick-claude")({}, cx);
  await flush();
  assert.equal(c.pick, null);
  draw(c);
  fake.clicks.get("model-opus")({}, cx);
  draw(c);
  fake.clicks.get("effort-low")({}, cx);
  assert.equal(c.pick, null);
  draw(c);
  fake.clicks.get("use-agent")({}, cx);
  assert.ok(draw(c).includes("Switch Scout to Claude Code?"));
  fake.clicks.get("switch-agent")({}, cx);
  assert.deepEqual(c.pick, { agent: "claude", model: "opus", effort: "low" });
  assert.ok(draw(c).includes("next message") && !calls.some(a => a[0] === "set" || a[0] === "send"));
  c.input.set_value("Go");
  c.send(cx);
  await flush();
  assert.deepEqual(calls.at(-1).slice(-8), ["-text", "Go", "-agent", "claude", "-model", "opus", "-effort", "low"]);
  assert.equal(c.pick, null);
  // A look at another agent changes nothing.
  const kept = { agent: "codex", model: "opus", effort: "low" };
  bots(kept);
  c.picker.show(cx, kept, null);
  c.picker.agent(cx, "claude");
  c.picker.agent(cx, "codex");
  assert.deepEqual(c.picker.fields.profile, kept);
  assert.equal(c.pick, null);
  bots({ agent: "codex" });
  // The model of the same agent needs no confirmation, the old choice no flags.
  c.picker.show(cx, { agent: "codex" }, null);
  c.picker.fields.choose("model", "opus", cx);
  assert.deepEqual(c.pick, { agent: "codex", model: "opus" });
  c.picker.fields.choose("model", "", cx);
  assert.equal(c.pick, null);
  feed.status = null;
});

test("a signed-out chat switches its agent at once", async () => {
  const { c, calls } = setup();
  bots({ agent: "codex" });
  c.snapshot = { ...snap, state: "waiting_login", canStop: false };
  assert.equal(c.enabled(), false);
  c.choose(cx, { agent: "claude" });
  await flush();
  assert.deepEqual(calls, [["set", "-json", "-bot", "B", "-agent", "claude", "-model", "", "-effort", ""]]);
  feed.status = null;
});

test("another chat has its own agent, title and menu", async () => {
  const { c, calls } = setup(args => ok(args[1] === "new" ? { bot: "B", conversation: "C" } : {}));
  const agent = { agent: "codex" }, main = { id: "H", title: "Old", main: true };
  bots(agent, { mainConversation: "H", chats: [main, { id: "A", title: "Plan" }] });
  c.snapshot = { ...snap, state: "waiting_login", canStop: false, title: "Plan", profile: { agent: "claude" } };
  c.menu = true;
  assert.ok(draw(c).includes("Plan") && !fake.text.includes("Home Chat"));
  assert.equal(c.profile().agent, "claude");
  c.choose(cx, { agent: "codex", model: "m" });
  fake.clicks.get("promote")({}, cx);
  fake.clicks.get("new-chat")({}, cx);
  await flush();
  assert.deepEqual(calls, [
    ["chats", "set", "-json", "-bot", "B", "-conversation", "A", "-agent", "codex", "-model", "m", "-effort", ""],
    ["chats", "main", "-json", "-bot", "B", "-conversation", "A"],
    ["chats", "new", "-json", "-bot", "B"],
  ]);
  assert.equal(fake.shared["bots.tab"], "B/C");
  fake.shared["bots.tab"] = tabId(tab);
  // Home Chat and the runs of automations have no such command.
  bots(agent, { mainConversation: "H", chats: [main] });
  c.snapshot.dedicated = true;
  c.menu = true;
  draw(c);
  assert.ok(!fake.clicks.has("promote"));
  bots(agent);
  c.snapshot.dedicated = false;
  c.menu = true;
  assert.ok(draw(c).includes("Home Chat") && !fake.clicks.has("promote"));
  feed.status = null;
});

test("files are attached once, sent by path and kept after a failure", async () => {
  let fail = true;
  const { c, calls } = setup(args => fail ? { code: 1, stderr: JSON.stringify({ error: { message: "disk full" } }) }
    : ok({ conversation: "A", messageId: args[args.indexOf("-message-id") + 1] }));
  fake.picked = ["/tmp/a.png", "/tmp/b.txt"];
  draw(c);
  fake.clicks.get("attach")({}, cx);
  await flush();
  draw(c);
  fake.clicks.get("attach")({}, cx);
  await flush();
  assert.deepEqual(c.files, fake.picked);
  draw(c);
  fake.clicks.get("drop-/tmp/b.txt")({}, cx);
  c.send(cx);
  await flush();
  assert.deepEqual(c.files, ["/tmp/a.png"]);
  assert.match(c.sendError, /disk full/);
  fail = false;
  draw(c);
  fake.clicks.get("retry-send")({}, cx);
  await flush();
  assert.deepEqual(calls[1], calls[0]);
  assert.deepEqual(calls[1].slice(-4), ["-text", "", "-file", "/tmp/a.png"]);
  assert.deepEqual(c.files, []);
  assert.ok(draw(c).includes("a.png"), "the message shows its file before the journal does");
  // A file added while the first one is on its way stays for the next message.
  c.files = ["/tmp/a.png"];
  c.send(cx);
  attach(c, ["/tmp/b.txt"]);
  await flush();
  assert.ok(!calls.at(-1).includes("/tmp/b.txt"));
  assert.deepEqual(c.files, ["/tmp/b.txt"]);
});

test("Enter waits for the image and a retry uses the same private copy", async () => {
  const paste = Promise.withResolvers();
  let fail = true, messageId;
  const { c, calls } = setup(args => {
    if (args[0] === "paste-image") return paste.promise;
    if (args[0] === "preview-image") return { code: 0, stdout: "preview.png" };
    if (args[0] === "rm") return ok({});
    if (args[0] === "chats") return ok({ through: "p2", events: [{ pos: "p2", event: {
      event: "message", author: "owner", run: "S", messageId, text: "Look", files: ["image-1.png"],
    } }] });
    messageId = args[args.indexOf("-message-id") + 1];
    return fail ? { code: 1, stderr: JSON.stringify({ error: { message: "disk full" } }) }
      : ok({ conversation: "A", messageId });
  });
  const chat = new Chat(cx);
  chat.conversations.set(c.id, c);
  const enter = cx.keys.find(k => k.keystroke === "enter");
  assert.equal(enter.context, "BotMessage > Input");
  c.input.set_value("Look");
  c.input.paste_other({}, cx);
  assert.ok(draw(c).includes("Pasting image…"));
  assert.ok(!fake.clicks.has("send"));
  fake.actions.get(enter.action)({}, cx);
  assert.deepEqual(calls, [["paste-image"]]);
  paste.resolve({ code: 0, stdout: "image-1.png\n" });
  await flush();
  const path = fake.appHome + "/data/herdr-bots/clipboard/image-1.png";
  assert.deepEqual(c.files, [path]);
  draw(c);
  assert.deepEqual(fake.images, ["data/herdr-bots/clipboard/image-1.png"]);
  fake.actions.get(enter.action)({}, cx);
  await flush();
  assert.deepEqual(calls[1].slice(-4), ["-text", "Look", "-file", path]);
  assert.deepEqual(c.files, [path]);
  assert.equal(c.input.value(), "Look");
  fail = false;
  draw(c);
  fake.clicks.get("retry-send")({}, cx);
  await flush();
  assert.deepEqual(calls.slice(2), [calls[1], ["rm", "-f", path]]);
  assert.equal(c.images.size, 0);
  assert.deepEqual(c.files, []);
  assert.ok(draw(c).includes("image-1.png"));
  fake.read = async () => JSON.stringify({ ...snap, through: "p2", revision: "D:02" });
  await c.update(() => true);
  draw(c);
  fake.sizes.get("preview-/Users/me/.local/share/herdr-bots/state/runs/S/input/image-1.png")({}, cx);
  await flush();
  assert.equal(draw(c).filter(t => t === "Look").length, 1);
  assert.deepEqual(fake.images, ["data/herdr-bots/previews/preview.png"]);
  await chat.close();
});

test("overlapping pastes keep their order and skip failed reads", async () => {
  const first = Promise.withResolvers(), second = Promise.withResolvers(), third = Promise.withResolvers();
  const reads = [first, second, third];
  const { c, calls } = setup(args => args[0] === "paste-image" ? reads.shift().promise
    : ok({ conversation: "A", messageId: args[args.indexOf("-message-id") + 1] }));
  for (let i = 0; i < 3; i++) c.input.paste_other({}, cx);
  assert.equal(reads.length, 0);
  third.resolve({ code: 0, stdout: "third.png" });
  second.resolve({ code: 1, stderr: "Read failed" });
  await flush();
  c.send(cx);
  assert.equal(calls.length, 3);
  assert.deepEqual(c.files, []);
  first.resolve({ code: 0, stdout: "first.png" });
  await flush();
  const dir = fake.appHome + "/data/herdr-bots/clipboard/";
  assert.deepEqual(c.files, [dir + "first.png", dir + "third.png"]);
  assert.equal(c.actionError, "Read failed");
  c.send(cx);
  await flush();
  assert.deepEqual(calls[3].slice(-4), ["-file", dir + "first.png", "-file", dir + "third.png"]);
});

test("removing a pasted image cancels its retry and never deletes picked files", async () => {
  let seq = 0;
  const { c, calls } = setup(([cmd]) => {
    if (cmd === "paste-image") return { code: 0, stdout: `image-${++seq}.png` };
    return cmd === "rm" ? ok({}) : { code: 1, stderr: JSON.stringify({ error: { message: "failed" } }) };
  });
  attach(c, ["/tmp/original.png"]);
  c.input.paste_other({}, cx);
  c.input.paste_other({}, cx);
  await flush();
  const [original, a, b] = c.files;
  assert.ok(a && b && a !== b);
  c.send(cx);
  await flush();
  draw(c);
  assert.ok(fake.clicks.has("retry-send"));
  fake.clicks.get("drop-" + a)({}, cx);
  fake.clicks.get("drop-" + original)({}, cx);
  await flush();
  assert.deepEqual(c.files, [b]);
  assert.deepEqual(calls.filter(a => a[0] === "rm"), [["rm", "-f", a]]);
  draw(c);
  assert.ok(!fake.clicks.has("retry-send"));
  assert.equal(fake.images.length, 1);
});

test("a failed paste preserves the draft and queue edits never read the clipboard", async () => {
  const { c, calls } = setup(() => ({ code: 1, stderr: "No supported image on the clipboard." }));
  c.input.set_value("Draft");
  c.edit(cx, { messageId: "q", text: "Waiting" });
  c.input.paste_other({}, cx);
  assert.deepEqual(calls, []);
  c.cancelEdit(cx);
  c.input.paste_other({}, cx);
  await flush();
  assert.ok(draw(c).includes("No supported image on the clipboard."));
  assert.equal(c.input.value(), "Draft");
  assert.deepEqual(c.files, []);
  assert.ok(fake.clicks.has("send"));
});

test("a paste belongs to its original chat, including when the view closes mid-read", async () => {
  const paste = Promise.withResolvers();
  const { c, calls } = setup(([cmd]) => cmd === "paste-image" ? paste.promise : ok({}));
  const chat = new Chat(cx), other = new Conversation({ ...tab, conversation: "other" });
  chat.conversations.set(c.id, c);
  chat.conversations.set(other.id, other);
  chat.current = c;
  c.input.paste_other({}, cx);
  chat.current = other;
  paste.resolve({ code: 0, stdout: "first.png" });
  await flush();
  assert.equal(c.files.length, 1);
  assert.deepEqual(other.files, []);
  const [first] = c.files;
  const second = Promise.withResolvers();
  const exec = fake.exec;
  fake.exec = (cmd, args) => cmd === "sh" ? second.promise : exec(cmd, args);
  other.input.paste_other({}, cx);
  await chat.close();
  second.resolve({ code: 0, stdout: "second.png" });
  await flush();
  assert.deepEqual(calls.slice(1), [["rm", "-f", first], ["rm", "-f", first.replace("first", "second")]]);
  assert.deepEqual(other.files, []);
});

test("closing a chat keeps an image until the pending send settles", async () => {
  const sent = Promise.withResolvers();
  const { c, calls } = setup(([cmd]) => {
    if (cmd === "paste-image") return { code: 0, stdout: "shot.png" };
    return cmd === "send" ? sent.promise : ok({});
  });
  const chat = new Chat(cx);
  chat.conversations.set(c.id, c);
  c.input.paste_other({}, cx);
  await flush();
  const [path] = c.files;
  c.send(cx);
  await flush();
  draw(c);
  assert.ok(!fake.clicks.has("drop-" + path));
  await chat.close();
  assert.deepEqual(calls.map(a => a[0]), ["paste-image", "send"]);
  sent.resolve({ code: 1, stderr: JSON.stringify({ error: { message: "failed" } }) });
  await flush();
  assert.deepEqual(calls.slice(2), [["rm", "-f", path]]);
});

test("a queued message is edited in place and the draft returns", async () => {
  let taken = false;
  const { c, calls } = setup(() => taken ? { code: 4, stderr: JSON.stringify({ error: { message: "taken" } }) } : ok({ ok: true }));
  c.snapshot = { ...snap, queue: [{ messageId: "m", text: "First\nline", editable: true }, { messageId: "n", text: "Told by phone", editable: false }] };
  c.input.set_value("Draft");
  assert.ok(draw(c).includes("2 messages wait for this turn") && !fake.clicks.has("edit-n"));
  fake.clicks.get("edit-m")({}, cx);
  assert.equal(c.input.value(), "First\nline");
  c.input.set_value("Second");
  c.send(cx);
  await flush();
  assert.deepEqual(calls, [["queue", "edit", "-json", "-bot", "B", "-conversation", "A", "-message-id", "m", "-text", "Second"]]);
  assert.equal(c.input.value(), "Draft");
  // Taken meanwhile: an untouched text gives way to the draft, a changed one stays.
  for (const [typed, left] of [[null, "Draft"], ["Rewritten", "Rewritten"]]) {
    c.input.set_value("Draft");
    c.edit(cx, c.snapshot.queue[0]);
    if (typed) c.input.set_value(typed);
    fake.read = async () => JSON.stringify({ ...snap, queue: [] });
    const { snapshot } = c;
    await c.update(() => true);
    assert.equal(c.editing, null);
    assert.equal(c.input.value(), left);
    assert.match(c.actionError, /already taken/);
    c.snapshot = snapshot;
  }
  // Editing another message keeps the draft, and a refused edit returns to the owner.
  c.input.set_value("Draft");
  c.edit(cx, c.snapshot.queue[0]);
  c.edit(cx, { messageId: "o", text: "Other" });
  c.cancelEdit(cx);
  assert.equal(c.input.value(), "Draft");
  calls.length = 1;
  taken = true;
  c.edit(cx, c.snapshot.queue[0]);
  c.input.set_value("Too late");
  c.send(cx);
  await flush();
  assert.equal(c.input.value(), "Too late\n\nDraft");
  calls.length = 1;
  draw(c);
  fake.clicks.get("remove-m")({}, cx);
  await flush();
  assert.equal(calls[1][1], "rm");
  assert.match(c.actionError, /already taken/);
});

test("a queued message joins the running turn", async () => {
  const { c, calls } = setup();
  const queue = [{ messageId: "a", text: "A", editable: true, addable: true }, { messageId: "b", text: "B", editable: true }];
  c.snapshot = { ...snap, canAdd: true, queue };
  draw(c);
  assert.ok(!fake.clicks.has("now-b"), "a message with its own agent waits for its turn");
  fake.clicks.get("now-a")({}, cx);
  await flush();
  assert.deepEqual(calls, [["queue", "now", "-json", "-bot", "B", "-conversation", "A", "-message-id", "a", "-run", snap.run, "-attempt", String(snap.attempt)]]);
  c.snapshot = { ...snap, canAdd: true, queue: [{ ...queue[0], editable: false, addable: false, adding: true }] };
  assert.ok(draw(c).includes("The agent reads it at its next step"));
  assert.ok(!fake.clicks.has("now-a") && !fake.clicks.has("remove-a"));
  c.snapshot.queue.push(queue[1]);
  draw(c);
  assert.ok(fake.clicks.has("edit-b") && !fake.clicks.has("up-b"), "nothing goes before a message the agent has");
  c.snapshot = { ...snap, queue };
  draw(c);
  assert.ok(!fake.clicks.has("now-a"), "this turn takes no messages");
  // The journal keeps it with the turn, its files stay with its own run.
  const e = { run: "R", attempt: 1 }, text = { ...e, event: "text", itemId: "t", text: "Working" };
  const rows = transcript([{ ...e, event: "message", messageId: "m", author: "owner", text: "Go" }, text,
    { ...e, event: "message_added", messageId: "a", added: "Q", author: "owner", text: "A", files: ["a.png"] },
    { ...e, event: "final", status: "done", text: "Done" }]).read({ run: "other" }, new Map([["a", { messageId: "a", text: "A" }]]));
  assert.deepEqual(rows.filter(r => r.event !== "turn").map(r => [r.event, r.run, r.text]), [["message", "R", "Go"], ["message", "Q", "A"], ["final", "R", "Done"]]);
});

test("a paused queue waits for Resume and the owner changes its order", async () => {
  const { c, calls } = setup();
  const queue = ["a", "b"].map(id => ({ messageId: id, text: id, editable: true }));
  c.snapshot = { ...snap, queue };
  assert.ok(draw(c).includes("2 messages wait for this turn") && !fake.clicks.has("resume-queue"));
  assert.ok(!fake.clicks.has("up-a"), "the first message has nowhere to go");
  fake.clicks.get("up-b")({}, cx);
  c.snapshot = { ...snap, state: "paused", canStop: false, paused: true, queue: queue.slice(1) };
  assert.ok(draw(c).includes("Paused · 1 message waits") && fake.text.includes("Queue paused"));
  fake.clicks.get("resume-queue")({}, cx);
  await flush();
  const at = ["-json", "-bot", "B", "-conversation", "A"];
  assert.deepEqual(calls, [["queue", "move", ...at, "-message-id", "b", "-before", "a"], ["queue", "resume", ...at]]);
  c.snapshot = { ...c.snapshot, state: "error", reason: "session_lost" };
  draw(c);
  assert.ok(fake.clicks.has("continue") && !fake.clicks.has("resume-queue"), "a lost session has one way on");
});

test("Resume is available when only an automation is paused", async () => {
  const { c, calls } = setup();
  c.snapshot = { ...snap, state: "error", canStop: false, paused: true, queued: 1, queue: [] };
  assert.ok(draw(c).includes("Paused · 1 run waits"));
  fake.clicks.get("resume-queue")({}, cx);
  await flush();
  assert.deepEqual(calls, [["queue", "resume", "-json", "-bot", "B", "-conversation", "A"]]);
});

test("a withdrawn message leaves the feed, a taken one stays until the journal has it", async () => {
  const { c } = setup();
  c.pending.set("m", { messageId: "m", text: "Hi", files: [] });
  const show = async (revision, queue) => {
    fake.read = async () => JSON.stringify({ ...snap, revision, queue });
    await c.update(() => true);
    return c.pending.has("m");
  };
  assert.equal(await show("D:02", []), true);
  assert.ok(draw(c).includes("Hi"));
  assert.equal(await show("D:03", [{ messageId: "m", text: "Hi" }]), true);
  assert.equal(await show("D:04", []), false);
});

test("a lost agent session continues only on request, with the same message", async () => {
  const { c, calls } = setup(args => ok({ conversation: "A", messageId: args[args.indexOf("-message-id") + 1] }));
  c.events = [{ event: "message", pos: "1", run: "L", messageId: "l", author: "owner", text: "Go on", files: ["a.png"] },
    { event: "final", pos: "2", run: "L", status: "error", reason: "session_lost" }];
  c.snapshot = { ...snap, run: "L", state: "error", reason: "session_lost", canStop: false };
  c.input.set_value("Draft");
  assert.ok(draw(c).includes("Continue from history"));
  fake.clicks.get("continue")({}, cx);
  fake.clicks.get("continue")({}, cx);
  await flush();
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].slice(-5), ["-text", "Go on", "-file", "/Users/me/.local/share/herdr-bots/state/runs/L/input/a.png", "-fresh"]);
  assert.equal(c.input.value(), "Draft");
});

test("one button stops an idle composer and queues a draft", async () => {
  const { c, calls } = setup(args => ok({ conversation: "A", messageId: args[args.indexOf("-message-id") + 1] }));
  draw(c);
  fake.clicks.get("send")({}, cx);
  await flush();
  assert.equal(calls[0][0], "stop");
  c.stopping = null;
  c.input.set_value("More");
  draw(c);
  fake.clicks.get("send")({}, cx);
  await flush();
  assert.equal(calls[1][0], "send");
});

test("a text prepared elsewhere waits in Home Chat after the draft", async () => {
  setup(() => ok({ through: "p1", events: [] }));
  bots({ agent: "codex" });
  const chat = new Chat(cx);
  chat.select(tab, cx);
  await flush();
  chat.current.input.set_value("Draft");
  feed.messages.set("B", "Set up an automation that ");
  // A queued message under edit is not the place for it.
  chat.current.editing = { messageId: "m" };
  chat.tick(cx);
  assert.equal(chat.current.input.value(), "Draft");
  chat.current.editing = null;
  chat.tick(cx);
  chat.tick(cx);
  assert.equal(chat.current.input.value(), "Draft\n\nSet up an automation that ");
  chat.close();
  feed.status = null;
});

test("the whole feed loads before scrolling, even across ten pages", async () => {
  const { calls } = setup(args => {
    const i = args.includes("-after") ? Number(args.at(-1)) : 0;
    return ok({ through: "p1", events: [{ pos: String(i), event: { event: "message", text: "Line " + i, author: "owner" } }],
      next: String(i + 1), hasMore: i < 9 });
  });
  const chat = new Chat(cx);
  chat.select(tab, cx);
  await flush();
  const c = chat.current;
  assert.deepEqual(calls[0], ["chats", "show", "-json", "-bot", "B", "-conversation", "A", "-view", "feed", "-through", "p1"]);
  assert.equal(calls.length, 10);
  assert.ok(draw(c).includes("Line 0") && fake.text.includes("Line 9"));
  c.scroll.y = 0;
  c.scroll.content = 100;
  chat.tick(cx);
  c.scroll.content = 3000;
  c.leave();
  chat.tick(cx);
  chat.tick(cx);
  await flush();
  assert.equal(calls.length, 10);
  await chat.close();
});

const folded = [
  { event: "message", pos: "m", author: "owner", text: "Start" },
  { event: "accepted", run: "R", attempt: 1, pos: "a", at: "2026-01-01T10:00:00Z" },
  { event: "details", run: "R", attempt: 1, pos: "b" },
  { event: "final", run: "R", attempt: 1, pos: "f", at: "2026-01-01T10:00:12Z", itemId: "reply", text: "Done", status: "done" },
];
const details = { through: "f", events: [
  { pos: "b", event: { event: "tool_started", run: "R", attempt: 1, name: "commandExecution", itemId: "t", input: "make" } },
  { pos: "c", event: { event: "tool_finished", run: "R", attempt: 1, itemId: "t", output: "ok" } },
  { pos: "d", event: { event: "text", run: "R", attempt: 1, itemId: "reply", text: "Done" } },
] };
const turnID = "B/A/turn/R/1";

test("long chats keep older rows mounted across redraws and release them on close", async () => {
  const events = [...folded];
  for (let i = 1; i < 180; i++) {
    for (const e of folded) events.push({ ...e, run: "R" + i, pos: e.pos + i });
  }
  const { calls } = setup(args => args.includes("journal") ? ok(details)
    : ok({ events: events.map(event => ({ event, pos: event.pos })), through: "p1" }));
  fake.read = async () => JSON.stringify({ ...snap, state: "idle" });
  const views = [];
  let redraws = 0;
  const parent = { ...cx, notify() { redraws++; }, new(Row, props) {
    const view = new Row();
    view.init(props, this);
    view.release = () => { view.released = true; };
    views.push(view);
    return view;
  } };
  const chat = new Chat(parent);
  chat.select(tab, parent);
  await flush();
  const c = chat.current;
  const count = views.length;
  assert.equal(count, c.rows().length - 2, "the last turn and its reply stay in the parent");
  assert.ok(!draw(c).includes("Ran make"));
  assert.equal(fake.rows.length, 541);
  assert.equal(fake.text.filter(t => t === "Done").length, 1, "only the latest answer draws with the composer");
  c.retain(parent);
  assert.equal(views.length, count);
  for (const view of views) view.render();
  assert.equal(fake.text.filter(t => t === "Done").length, 180);
  const before = redraws;
  c.scroll.content = 20000;
  c.scroll.y = 19830;
  fake.sizes.get("row-B/A/f179")({ height: 200 }, cx);
  fake.clicks.get(turnID)({}, cx);
  await flush();
  assert.ok(redraws > before);
  assert.deepEqual(c.anchor, { key: "f179", offset: 50 });
  draw(c);
  views[1].render();
  assert.ok(fake.text.includes("Ran make"));
  assert.equal(calls.length, 2);
  await chat.close();
  assert.ok(views.every(view => view.released));
});

test("expansion reads just that turn once, joins tools and keeps the final answer separate", async () => {
  const result = Promise.withResolvers();
  const { c, calls } = setup(() => result.promise);
  c.events = [...folded, { event: "warning", run: "R", attempt: 1, pos: "w", reason: "Cleanup failed" }];
  assert.ok(draw(c).includes("Worked for 12s") && fake.text.includes("Done"));
  assert.equal(calls.length, 0);
  const click = () => fake.clicks.get(turnID)({}, cx);
  click();
  assert.ok(draw(c).includes("Loading steps…"));
  click();
  assert.ok(!draw(c).includes("Loading steps…"));
  click();
  await flush();
  assert.deepEqual(calls, [["chats", "show", "-json", "-bot", "B", "-conversation", "A", "-view", "journal", "-through", "f", "-after", "b"]]);
  result.resolve(ok(details));
  await flush();
  assert.ok(draw(c).includes("Ran make"));
  assert.equal(fake.text.filter(t => t === "Cleanup failed").length, 1);
  assert.equal(fake.text.filter(t => t === "Done").length, 1);
  fake.clicks.get(turnID + "/b")({}, cx);
  assert.ok(draw(c).includes("ok"));
  click();
  c.events.push({ event: "message", pos: "g", text: "Next", author: "owner" });
  assert.ok(!draw(c).includes("Ran make"));
  click();
  await flush();
  assert.ok(draw(c).includes("Ran make"));
  assert.equal(calls.length, 1);
  assert.equal(c.through, "p1");
});

test("unavailable details can be retried and a late result respects a jump to the end", async () => {
  const retry = Promise.withResolvers();
  const { c, calls } = setup(() => calls.length === 1 ? ok({ events: [], through: "f" }) : retry.promise);
  c.events = folded;
  draw(c);
  fake.clicks.get(turnID)({}, cx);
  await flush();
  assert.ok(draw(c).includes("Retry") && fake.text.includes("Done"));
  fake.clicks.get(turnID + "-retry")({}, cx);
  c.rejoin();
  retry.resolve(ok(details));
  await flush();
  assert.ok(draw(c).includes("Ran make"));
  assert.equal(c.follow, true);
  assert.ok(!c.anchor);
});

test("late details above the viewport preserve the row and offset the reader reached", async () => {
  const result = Promise.withResolvers();
  const { c } = setup(() => result.promise);
  c.events = folded;
  draw(c);
  fake.clicks.get(turnID)({}, cx);
  assert.equal(c.follow, false);
  draw(c);
  c.scroll.content = 420;
  c.scroll.y = 232;
  fake.sizes.get("row-B/A/f")({ height: 200 }, cx);
  result.resolve(ok(details));
  await flush();
  assert.deepEqual(c.anchor, { key: "f", offset: 32 });
  const targets = [];
  c.scroll.scroll_to_item = i => targets.push(i);
  draw(c);
  assert.deepEqual(targets, [2]);
  assert.equal(fake.rows[3], "row-B/A/f");
  assert.equal(c.follow, false);
});

test("finishing a live turn keeps the steps open for a reader away from the end", async () => {
  for (const follow of [true, false]) {
    const { c, calls } = setup(() => ok({ through: "p2", events: [details.events[1], { event: folded.at(-1), pos: "f" }] }));
    c.events = [folded[0], folded[1], { ...details.events[0].event, pos: "b" }];
    c.follow = follow;
    assert.ok(draw(c).includes("Running make"));
    fake.read = async () => JSON.stringify({ ...snap, state: "idle", canStop: false, through: "p2", revision: "D:02" });
    await c.update(() => true);
    assert.deepEqual(calls[0].slice(-6), ["-view", "journal", "-through", "p2", "-after", "p1"]);
    assert.equal(draw(c).includes("Ran make"), !follow);
    assert.equal(c.follow, follow);
    assert.ok(fake.text.includes("Done"));
  }
});

test("a daemon restart during a tool call still pairs its start and finish", async () => {
  for (const snapshot of [undefined, { ...snap, state: "checking", status: "running" }]) {
    const { c, calls } = setup(args => ok({ through: "p2", events: args.includes("journal")
      ? [details.events[1], { event: folded.at(-1), pos: "f" }] : [{ event: folded.at(-1), pos: "f" }] }));
    c.snapshot = snapshot;
    c.events = [folded[0], folded[1], { ...details.events[0].event, pos: "b" }];
    fake.read = async () => JSON.stringify({ ...snap, state: "idle", through: "p2", revision: "E:01" });
    await c.update(() => true);
    assert.deepEqual(calls[0].slice(-6), ["-view", "journal", "-through", "p2", "-after", "p1"]);
    assert.deepEqual(work(c.rows()), [["Ran make"]]);
  }
});

test("only an owner Stop says Stopped", () => {
  const { c } = setup();
  c.events = ["interrupted", "", "before_send"].map((reason, i) => ({ event: "final", run: String(i), pos: String(i), status: "canceled", reason }));
  c.events.push({ event: "final", run: "timer", pos: "4", status: "timeout" });
  const text = draw(c);
  assert.equal(text.filter(t => t === "Stopped").length, 2);
  assert.ok(text.includes("Turn interrupted. Check completed actions before continuing."));
  assert.ok(text.includes("The turn timed out."));
});

test("command title skips the shell and expansion shows the exact invocation", () => {
  const { c } = setup();
  const input = "/bin/zsh -lc 'herdr-bots item add --title Checks\necho done'";
  c.events = [{ event: "tool_finished", pos: "p", name: "commandExecution", input }];
  c.expanded.add("B/A/turn/undefined/undefined");
  assert.ok(draw(c).includes("Ran herdr-bots item add --title Checks"));
  assert.ok(!fake.text.includes(input));
  fake.clicks.get("B/A/turn/undefined/undefined/p")({}, cx);
  assert.ok(draw(c).includes(input));
  c.events = [{ ...c.events[0], input: "/bin/bash -c 'echo hi' && echo outside" }];
  assert.ok(draw(c).includes("Ran " + c.events[0].input));
});

test("command titles unquote shell escapes only inside a single shell argument", () => {
  for (const escape of ["'\"'\"'", "'\\''"]) {
    const input = "/bin/bash -lc 'echo " + escape + "hi" + escape + "\necho next'";
    const [row] = transcript([{ event: "tool_finished", kind: "command", input }]).read({}, new Map());
    const [step] = row.details[0].steps;
    assert.equal(stepTitle(step), "Ran echo 'hi'");
    assert.equal(step.input, input);
  }
  const input = "sh -c 'echo test' && echo 'other'";
  const [row] = transcript([{ event: "tool_finished", kind: "command", input }]).read({}, new Map());
  assert.equal(summary(row.details[0].steps), "Ran " + input);
});

test("empty Ready chat runs doctor once, replaces actionable results after Fix", async () => {
  const before = { message: "Old hooks", findings: [{ message: "Old hooks", action: "Remove generated files", fixable: true }] };
  const after = { message: "Fixed", repairs: [{ outcome: "fixed", message: "Removed hooks" }], findings: [] };
  const { c, calls } = setup(args => ok(args.includes("-fix") ? after : before));
  c.snapshot = { ...snap, state: "idle", canStop: false };
  c.menu = true;
  assert.ok(draw(c).includes("Run doctor") && fake.text.includes("Send a message to get started."));
  fake.clicks.get("doctor")({}, cx);
  fake.clicks.get("doctor")({}, cx);
  await flush();
  assert.ok(draw(c).includes("Remove generated files"));
  assert.equal(fake.feedMin, "40%");
  fake.clicks.get("doctor-fix")({}, cx);
  await flush();
  assert.ok(draw(c).includes("Removed hooks"));
  assert.ok(!fake.clicks.has("doctor-fix") && !fake.text.includes("Old hooks"));
  assert.deepEqual(calls, [["doctor", "-json", "-bot", "B"], ["doctor", "-json", "-fix", "-bot", "B"]]);
});

test("typing redraws the chat only when the send button changes", () => {
  const { c } = setup();
  let draws = 0;
  const counting = { notify() { draws++; } };
  const type = text => { c.input.text = text; c.input.change({}, counting); };
  for (const text of ["H", "He", "Hel", "", " ", "x"]) type(text);
  assert.equal(draws, 3);
});

test("the chat root keeps its identity when the send button toggles", () => {
  const { c } = setup();
  c.snapshot = { ...snap, state: "idle", canStop: false };
  c.events = [{ event: "final", pos: "p1", run: "R", text: "x".repeat(4097) }];
  for (const text of ["", "a", ""]) {
    c.input.set_value(text);
    draw(c);
    assert.equal(fake.clicks.has("send"), !!text);
    assert.equal(fake.rootId, "chat-" + c.id);
  }
});

test("a long reply keeps its row identity and only the last row pins the end", () => {
  const { c } = setup();
  c.snapshot = { ...snap, state: "idle", canStop: false };
  c.events = [{ event: "final", pos: "p1", run: "R", text: "x".repeat(4097) }];
  draw(c);
  const [reply] = fake.rows;
  assert.ok(reply && fake.sizes.has(reply));
  c.pending.set("m", { messageId: "m", text: "Hi", files: [] });
  draw(c);
  assert.equal(fake.rows[0], reply);
  const targets = [];
  c.scroll.scroll_to_item = i => targets.push(i);
  c.scroll.y = 0;
  fake.sizes.get(reply)({ height: 300 }, cx);
  assert.deepEqual(targets, []);
  assert.ok(fake.rows[1] && fake.sizes.has(fake.rows[1]));
  fake.sizes.get(fake.rows[1])({ height: 50 }, cx);
  assert.deepEqual(targets, [2]);
});

test("a message sent into an idle chat stays in the feed and brings the feed to its end", async () => {
  const { c } = setup(args => ok({ conversation: "A", messageId: args[args.indexOf("-message-id") + 1] }));
  const idle = { ...snap, state: "idle", canStop: false, queue: [] };
  c.snapshot = idle;
  c.scroll.y = 20;
  c.follow = false;
  c.input.set_value("Hi");
  c.send(cx);
  assert.equal(c.follow, true, "the owner's own message brings the feed to its end before the CLI answers");
  await flush();
  const [id] = c.pending.keys(), queue = [{ messageId: id, text: "Hi", editable: true }];
  const shown = () => { const text = draw(c); return { hi: text.filter(t => t === "Hi").length, waits: text.some(t => /wait/.test(t)) }; };
  c.snapshot = { ...idle, state: "queued", queue };
  assert.deepEqual(shown(), { hi: 1, waits: false }, "on its way into an idle chat it stays in the feed");
  c.snapshot = { ...snap, queue };
  assert.deepEqual(shown(), { hi: 1, waits: true }, "behind a running turn it waits above the composer");
});

test("the feed keeps to its end when the composer or queue changes its height", () => {
  const { c } = setup();
  const asked = [];
  c.scroll.scroll_to_item = index => asked.push(index);
  c.snapshot = { ...snap, state: "idle", canStop: false };
  c.events = [{ event: "message", pos: "1", run: "R", messageId: "m", author: "owner", text: "Hi" }];
  draw(c);
  const resized = () => { asked.length = 0; fake.sizes.get("feed-" + c.id)({}, cx); return [...asked]; };
  c.scroll.y = 100;
  assert.deepEqual(resized(), [], "at the end nothing moves");
  c.scroll.y = 20;
  assert.deepEqual(resized(), [1], "a taller composer brings back the end");
  c.follow = false;
  assert.deepEqual(resized(), [], "a feed the owner scrolled away stays put");
});

test("new output keeps a following reader at the end, also in a frame that lags behind it", () => {
  const { c } = setup();
  c.scroll.y = 20;
  c.received();
  assert.equal(c.follow, true);
  assert.ok(!feed.unread.has(c.id));
  c.leave();
  c.received();
  assert.ok(feed.unread.has(c.id), "a reader scrolled away gets the unread mark");
});

test("only the reader's own upward scroll leaves the end, and the end follows again", () => {
  const { c } = setup();
  let draws = 0;
  const counting = { notify() { draws++; } };
  const at = (y, content = 200) => { c.scroll.y = y; c.scroll.content = content; c.watch(counting); return c.follow; };
  at(100);
  assert.equal(at(100, 260), true, "a growing reply is not the reader scrolling");
  assert.equal(at(90, 240), true, "a feed that changed its size does not count as a scroll up");
  assert.equal(at(138, 240), true, "rounding near the end still counts as the end");
  assert.equal(at(100, 240), false, "scrolling up through an unchanged feed leaves the end");
  assert.equal(c.jump, false, "the jump waits until more than 48 px are below");
  assert.equal(at(60, 240), false);
  assert.equal(c.jump, true);
  assert.equal(draws, 1);
  assert.equal(at(50, 240), false, "moving away does not follow again");
  assert.equal(at(140, 240), true, "reaching the end follows again");
  assert.equal(c.jump, false);
  assert.equal(draws, 2);
});

test("a wheel up or a press away from the end leaves it, a press at the end does not", () => {
  const { c } = setup();
  c.events = [{ event: "final", pos: "p1", run: "R", text: "Hello" }];
  draw(c);
  const wheel = fake.wheels.get("feed-" + c.id), press = fake.presses.get("feed-" + c.id);
  wheel({ delta: { y: -10 } }, cx);
  assert.equal(c.follow, true, "scrolling down keeps following");
  press({}, cx);
  assert.equal(c.follow, true, "a click at the end, on a fold say, keeps following");
  wheel({ delta: { y: 10 } }, cx);
  assert.equal(c.follow, false);
  c.rejoin();
  c.scroll.y = 20;
  press({}, cx);
  assert.equal(c.follow, false);
});

test("a shorter feed cannot rejoin on its own, and a wheel burst schedules one check", () => {
  const { c } = setup();
  c.scroll.y = 30;
  c.leave();
  c.watch(cx);
  c.scroll.content = 130;
  c.watch(cx);
  assert.equal(c.follow, false);
  draw(c);
  const wheel = fake.wheels.get("feed-" + c.id), checks = [];
  const context = { timer: { after(_ms, fn) { checks.push(fn); } } };
  for (let i = 0; i < 50; i++) wheel({ delta: { y: -1 } }, context);
  assert.equal(c.follow, true);
  assert.equal(checks.length, 1);
  checks[0](cx);
  wheel({ delta: { y: 1 } }, context);
  assert.equal(c.follow, false);
  assert.equal(checks.length, 2);
  c.scroll.content = 100;
  c.scroll.y = 0;
  c.watch(cx);
  assert.equal(c.follow, true, "a chat that fits entirely in the viewport still follows new messages");
});

test("the jump to the latest floats over the feed and brings it to its end", () => {
  const { c } = setup();
  c.events = [{ event: "final", pos: "p1", run: "R", text: "Hello" }];
  draw(c);
  assert.ok(!fake.clicks.has("latest"), "a following feed has no jump");
  c.leave();
  c.scroll.y = 20;
  feed.unread.add(c.id);
  draw(c);
  fake.clicks.get("latest")({}, cx);
  assert.equal(c.follow, true);
  assert.ok(!feed.unread.has(c.id));
});

test("the feed has one scroll position, the handle's, with a bar of the same name", () => {
  const { c } = setup();
  c.events = [{ event: "final", pos: "p1", run: "R", text: "Hello" }];
  draw(c);
  assert.ok(fake.scrollers.includes("feed-" + c.id), "a plain scroll area keeps no position of its own");
  assert.ok(fake.bars.includes("feed-" + c.id));
});
