// A chat in a space's tab (space.js): opening, its place, its name and what the strip shows.
import { test } from "node:test";
import assert from "node:assert/strict";
import "../../tools/fakes/hooks.mjs";
import { fake } from "../../tools/fakes/herdr.mjs";
import { chatTab, tabName } from "./project.js";
import { notices, parseStatus, tabStates } from "./state.js";

const { SpaceChat } = await import("./space.js");
const { TextareaState } = await import("gpui-base");
const { command, feed, markTabs, owner } = await import("./button.js");
const { API } = await import("./tools.js");
const flush = async () => { for (let i = 0; i < 5; i++) await new Promise(resolve => setImmediate(resolve)); };
const id = "c1", tab = chatTab({ space: "s", folder: "/w/app", agent: "claude", conversation: id });
const project = { id: "P", slug: "p-1", name: "app", project: "/w/app", permissions: "ask", mainConversation: "hidden",
  agent: { agent: "claude" }, items: [], workers: [], waiting: [], tidy: {}, chats: [{ id, title: "", agent: "claude", state: "idle" }] };
const status = (...bots) => parseStatus(JSON.stringify({ daemon: { tickAt: new Date(), sources: { telegram: {}, herdr: {} } }, inbox: { items: [], unread: 0 }, bots }), Date.now());

function mount(handler = () => ({ bot: "P", name: "app", project: "/w/app", conversation: id })) {
  const calls = [], timers = [];
  Object.assign(fake, { props: tab.props, ran: [], shared: {}, window: { visible: true, platform: "macos" }, layout: { id: "main-stack", active: "main", children: [] },
    panes: [{ pane: "term", tab: "t0" }, { pane: "p9", tab: "t9", mod: "herdr-bots", focused: true }], focused: { pane: "p9", space: "s", tab: "t9" },
    spaces: [{ id: "s", active: true, tabs: [{ id: "t0", name: "Terminal" }, { id: "t9", name: "Claude Code", active: true }] }] });
  fake.exec = async (_cmd, args) => {
    if (args.at(-1) === "version") return { code: 0, stdout: JSON.stringify({ version: "1", api: API }) };
    calls.push(args.slice(4));
    const answer = handler(args.slice(4));
    return answer.code ? answer : { code: 0, stdout: JSON.stringify(answer) };
  };
  feed.status = status(project);
  const cx = { notify() {}, spawn(fn) { fn(this); }, bind_keys() {}, focus_handle: () => ({ focus() { fake.asked = true; }, is_focused: () => true }),
    timer: { after(_ms, fn) { timers.push(fn); }, every() { return { cancel() {} }; } } };
  const view = new SpaceChat(cx);
  const draw = async () => { view.render({}, cx); for (const fn of timers.splice(0)) fn(cx); await flush(); };
  return { view, calls, draw, cx };
}

test("a new tab opens its own conversation and takes its pane", async () => {
  const { view, calls, draw } = mount();
  await draw();
  assert.deepEqual(calls[0], ["project", "open", "-json", "-dir", "/w/app", "-agent", "claude", "-conversation", id]);
  await draw();
  assert.equal(view.current.id, "P/" + id);
  assert.deepEqual(fake.shared["bots.projects"], { p9: { conversation: id, agent: "claude", status: null } });
  assert.equal(view.host.active(), "P/" + id);
  assert.equal(view.current.bot().project, "/w/app");
  // It reads nothing while another tab shows, and a hidden tab is not drawn.
  fake.spaces[0].tabs.forEach(t => { t.active = t.id === "t0"; });
  assert.equal(view.host.active(), undefined);
  view.close();
  assert.equal(feed.projects.size, 0);
});

test("a project tab sends a pasted image without text to its own conversation", async t => {
  let paste;
  t.mock.method(TextareaState.prototype, "on", (event, fn) => { if (event === "paste_other") paste = fn; });
  const { view, calls, draw, cx } = mount(args => args[0] === "send"
    ? { conversation: id, messageId: args[args.indexOf("-message-id") + 1] }
    : { bot: "P", name: "app", project: "/w/app", conversation: id });
  await draw();
  await draw();
  const c = view.current, exec = fake.exec, removed = [];
  fake.exec = async (cmd, args) => {
    if (args[2] === "paste-image") return { code: 0, stdout: "shot.png" };
    if (cmd === "rm") { removed.push(...args.slice(1)); return { code: 0 }; }
    return exec(cmd, args);
  };
  c.snapshot = { state: "idle", diagnosis: { trusted: true } };
  c.error = "";
  paste({}, cx);
  await flush();
  const [path] = c.files;
  assert.ok(path.endsWith("/shot.png"));
  c.send(cx);
  await flush();
  const send = calls.find(args => args[0] === "send");
  assert.deepEqual(send.slice(2, 6), ["-bot", "P", "-conversation", id]);
  assert.deepEqual(send.slice(-4), ["-text", "", "-file", path]);
  assert.deepEqual(removed, [path]);
  assert.deepEqual(c.files, []);
  await view.close();
});

test("the tab takes the chat's title once and never over the owner's name", async () => {
  const { view, draw } = mount();
  await draw();
  await draw();
  const title = "Why does the build fail on a clean machine after the last change?";
  feed.status = status({ ...project, chats: [{ ...project.chats[0], title }] });
  await draw();
  await draw();
  assert.deepEqual(fake.ran, [{ name: "pane.rename", args: { pane: "p9", name: "Chat" } }, { name: "tab.rename", args: { id: "t9", name: tabName(title) } }]);
  view.close();
  const named = mount();
  fake.spaces[0].tabs[1].name = "Mine";
  feed.status = status({ ...project, chats: [{ ...project.chats[0], title }] });
  await named.draw();
  await named.draw();
  await named.draw();
  assert.deepEqual(fake.ran.map(r => r.name), ["pane.rename"]);
  named.view.close();
});

test("an answer that came in a hidden tab is marked until the tab shows", async () => {
  const { view, draw } = mount();
  await draw();
  await draw();
  fake.shared["bots.projects"].p9.status = "done";
  fake.spaces[0].tabs.forEach(t => { t.active = t.id === "t0"; });
  markTabs();
  assert.equal(fake.shared["bots.projects"].p9.status, "done");
  fake.spaces[0].tabs.forEach(t => { t.active = t.id === "t9"; });
  await draw();
  assert.equal(fake.shared["bots.projects"].p9.status, null);
  view.close();
});

test("a missing folder is named and can be tried again", async () => {
  let gone = true;
  const { view, calls, draw } = mount(() => gone ? { code: 3, stdout: "", stderr: "" } : { bot: "P", name: "app", project: "/w/app" });
  await draw();
  assert.match(view.error, /\/w\/app/);
  await draw();
  assert.equal(calls.length, 1, "an error waits for Retry");
  gone = false;
  view.error = "";
  await draw();
  await draw();
  assert.ok(view.current);
  view.close();
});

test("a chat in a tab changes permissions and opens another one beside it", async () => {
  const { view, calls, draw } = mount();
  await draw();
  await draw();
  const c = view.current, cx = { notify() {}, spawn(fn) { fn(this); } };
  assert.equal(c.permissions(), "ask");
  c.permit(cx, "full");
  await flush();
  assert.deepEqual(calls.at(-1), ["project", "set", "-json", "-bot", "P", "-permissions", "full"]);
  c.create(cx);
  const { name, args } = fake.ran.at(-1);
  assert.equal(name, "tab.new");
  assert.deepEqual({ ...args.props, conversation: "" }, { view: "project", folder: "/w/app", agent: "claude", conversation: "", name: "Claude Code" });
  assert.notEqual(args.props.conversation, id);
  feed.status = status({ ...project, chats: [...project.chats, { id: "c2", title: "", agent: "codex" }, { id: "c3", title: "Old", agent: "codex" }] });
  assert.deepEqual(c.others().map(x => x.id), ["c3"], "unused chats stay out");
  view.close();
});

test("a question in a folder's chat leads to its tab, open or closed", () => {
  const { view } = mount();
  feed.status = status({ ...project, questionChats: [id] });
  const { fresh } = notices(feed.status, []);
  assert.deepEqual(fresh.map(n => [n.key, n.title]), [["chat_P_" + id, "app · Needs you"]]);
  assert.equal(feed.status.needs, 0, "the Bots button counts bots only");
  assert.deepEqual(feed.status.bots, []);
  assert.equal(owner("P").name, "app");
  fake.shared["bots.projects"] = { p9: { conversation: id, agent: "claude", status: null } };
  command("chat_P_" + id);
  assert.deepEqual(fake.ran.map(r => r.name), ["space.select", "tab.select", "pane.focus"]);
  fake.panes = [];
  fake.ran = [];
  command("chat_P_" + id);
  command("chat_P_" + id);
  assert.equal(fake.ran.length, 1, "two clicks before the pane is claimed open one tab");
  assert.equal(fake.ran[0].name, "tab.new");
  assert.equal(fake.ran[0].args.props.conversation, id);
  view.close();
});

test("a local project conversation cannot open in a remote space", () => {
  const { view } = mount();
  fake.spaces[0].machine = "vps";
  fake.notes = [];
  feed.status = status({ ...project, chats: [{ id: "remote", title: "Build", agent: "codex" }] });
  command("chat_P_remote");
  assert.deepEqual(fake.ran, []);
  assert.match(fake.notes[0].body, /local space/);
  view.close();
});

test("the strip shows a running turn, a question and an answer not seen yet", () => {
  const step = (entry, chat, seen = []) => tabStates({ p: { conversation: id, agent: "claude", status: entry } },
    [{ chats: [{ id, agent: "codex", state: chat }], questionChats: chat === "question" ? [id] : [] }], new Set(seen)).p;
  assert.deepEqual(step(null, "running"), { conversation: id, agent: "codex", status: "working" });
  assert.equal(step("working", "question").status, "blocked");
  assert.equal(step("working", "idle").status, "done");
  assert.equal(step("done", "idle").status, "done");
  assert.equal(step("done", "idle", [id]).status, null);
  assert.equal(step(null, "idle").status, null);
});
