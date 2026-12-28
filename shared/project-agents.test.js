import { beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import "../tools/fakes/hooks.mjs";
import { fake } from "../tools/fakes/herdr.mjs";
import { diffAgents, durations } from "../mods/herdr-agents/activity.js";
import { projectActivity, tabStates } from "../mods/herdr-bots/state.js";

const { allAgents, showProject } = await import("./project-agents.js");
const { Button, command, feed } = await import("../mods/herdr-bots/button.js");
const { UsagePanel } = await import("../mods/herdr-agents/panel.js");
const { AgentList } = await import("../mods/sheet-side-ws/agents.js");
const project = { id: "P", project: "/w/app", chats: [
  { id: "a", agent: "claude", title: "Build", state: "running" },
  { id: "b", agent: "codex", title: "Tests", state: "idle" },
] };

beforeEach(() => {
  Object.assign(fake, {
    shared: { "bots.projects": {
      live: { conversation: "a", agent: "claude", status: "working" },
      stale: { conversation: "b", agent: "codex", status: "done" },
      other: { conversation: "c", agent: "codex", status: "blocked" },
    }, "bots.activity": projectActivity({ projects: [project] }, {}, 10) },
    spaces: [
      { id: "s", name: "App", folder: "/w/app", tabs: [{ id: "t", name: "My build" }, { id: "u", name: "Test" }] },
      { id: "r", name: "VPS", folder: "/w/app", machine: "remote", active: true, tabs: [{ id: "v", name: "Shell" }] },
    ],
    panes: [{ pane: "live", tab: "t", mod: "herdr-bots", focused: true }, { pane: "other", tab: "u", mod: "code" }],
    agents: [], ran: [], layout: null, focused: null,
  });
  feed.status = { bots: [], projects: [project] };
});

test("the feed publishes running chats without a pane and the recorder observes them once", async () => {
  const button = Object.create(Button.prototype);
  button.check = async () => {};
  const cx = { spawn(fn) { this.last = fn(this); } };
  fake.shared = {};
  fake.panes = [];
  const snapshot = { bots: [project], daemon: { tickAt: new Date(), sources: { telegram: {}, herdr: {} } }, inbox: { items: [], unread: 0 } };
  fake.readTextFile = async () => JSON.stringify(snapshot);
  button.refresh(cx);
  await cx.last;
  const active = fake.shared["bots.activity"];
  assert.deepEqual(Object.keys(active), ["a"]);
  assert.equal(active.a.status, "working");
  button.refresh(cx);
  await cx.last;
  assert.equal(fake.shared["bots.activity"], active, "an unchanged snapshot does not rewrite shared state");
  const panel = new UsagePanel({}, null, false);
  let seen;
  panel.recorder = { observe(list) { seen = list; } };
  panel.render({});
  assert.deepEqual(seen.map(a => a.address), ["chat:a"]);
  snapshot.daemon.tickAt = new Date(0);
  button.refresh(cx);
  await cx.last;
  assert.deepEqual(allAgents(), [], "a stopped daemon leaves no phantom background agent");
});

test("one row per live conversation, even with stale, duplicate and reassigned panes", () => {
  fake.shared["bots.projects"].copy = { conversation: "a", agent: "claude" };
  fake.panes.unshift({ pane: "copy", tab: "u", mod: "herdr-bots" });
  const list = allAgents();
  assert.equal(list.length, 1);
  const [a] = list;
  assert.deepEqual([a.address, a.space, a.tab_name, a.program.name, a.status, a.since, a.focused],
    ["chat:a", "s", "My build", "Claude Code", "working", 10, true]);
  showProject(a.chat);
  assert.deepEqual(fake.ran, [
    { name: "space.select", args: { id: "s" } }, { name: "tab.select", args: { id: "t" } },
    { name: "pane.focus", args: { pane: "live" } },
  ]);
});

test("closing and reopening a running chat keeps its activity clock and targets its local folder", () => {
  const start = diffAgents(new Map(), allAgents(), 10);
  fake.panes = [];
  const [background] = allAgents();
  assert.deepEqual([background.space, background.tab_name, background.status], ["s", "Build", "working"]);
  const hidden = diffAgents(start.next, allAgents(), 20);
  assert.deepEqual(hidden.events, []);
  showProject(background.chat);
  assert.equal(fake.ran[0].name, "herdr-bots.chat_P_a");
  command("chat_P_a");
  const opened = fake.ran.at(-1);
  assert.equal(opened.name, "tab.new");
  assert.equal(opened.args.space, "s");
  assert.deepEqual(opened.args.props, { view: "project", folder: "/w/app", agent: "claude", conversation: "a", name: "Build" });
  fake.panes = [{ pane: "live", tab: "t", mod: "herdr-bots" }];
  showProject(background.chat);
  assert.equal(fake.ran.at(-1).name, "pane.focus");
  assert.equal(fake.ran.filter(r => r.name === "tab.new").length, 1);
  fake.panes = [];
  fake.shared["bots.activity"] = {};
  const end = diffAgents(hidden.next, allAgents(), 40);
  assert.equal(end.events[0].to, null);
  const totals = durations([...start.events, ...hidden.events, ...end.events], 0, 100);
  assert.equal(totals.length, 1);
  assert.equal(totals[0].ms.working, 30);
});

test("questions take priority, and an unseen answer stays done only in an open tab", () => {
  const active = fake.shared["bots.activity"];
  assert.deepEqual(projectActivity({ projects: [project] }, active, 20), active);
  const asking = { ...project, questionChats: ["a", "b"] };
  const waiting = projectActivity({ projects: [asking] }, active, 30);
  fake.shared["bots.activity"] = waiting;
  assert.deepEqual(allAgents().map(a => [a.program.key, a.status, a.since]), [["claude", "blocked", 30], ["codex", "blocked", 30]]);
  const idle = [{ ...project, chats: project.chats.map(c => ({ ...c, state: "idle" })) }];
  fake.shared["bots.activity"] = projectActivity({ projects: idle }, waiting, 40);
  fake.shared["bots.projects"] = tabStates(fake.shared["bots.projects"], idle, new Set());
  assert.deepEqual(allAgents().map(a => a.status), ["done"]);
  fake.shared["bots.projects"] = tabStates(fake.shared["bots.projects"], idle, new Set(["a"]));
  assert.deepEqual(allAgents().map(a => a.status), ["idle"]);
});

test("the sidebar groups chats with their space and only orders terminals in Herdr", () => {
  fake.agents = [
    { address: "t1", space: "s", space_name: "App", tab: "u", status: "idle" },
    { address: "remote/t2", space: "r", space_name: "VPS", tab: "v", status: "blocked" },
  ];
  const sidebar = new AgentList({}, false);
  const list = allAgents();
  assert.deepEqual(list.map(a => a.address), ["t1", "chat:a", "remote/t2"]);
  assert.equal(sidebar.rows({}, false, list).length, 5, "three headings, Idle folded");
  assert.deepEqual(fake.agentOrder, ["remote/t2", "t1"]);
  fake.shared["agents.sort"] = "grouped";
  assert.equal(sidebar.rows({}, false, list).length, 5, "two headings, three rows");
  assert.equal(sidebar.rows({}, true, list).length, 3);
  assert.deepEqual(fake.agentOrder, ["t1", "remote/t2"]);
});

test("background chats from a folder with no space stay together, even with a remote namesake", () => {
  fake.panes = [];
  fake.spaces.shift();
  const elsewhere = { ...fake.shared["bots.activity"].a, owner: "Q", folder: "/other" };
  fake.shared["bots.activity"].x = elsewhere;
  fake.shared["bots.activity"].y = { ...fake.shared["bots.activity"].a, title: "Tests" };
  assert.deepEqual(allAgents().map(a => [a.space_name, a.tab_name]), [["app", "Build"], ["app", "Tests"], ["other", "Build"]]);
});

const sidebarAgents = () => allAgents({ includeClosedPins: true });
const sidebar = () => new AgentList({ timer: { every() {} } }, true);

function togglePin(list, agent) {
  list.togglePin(agent, {});
  const action = fake.ran.pop();
  assert.equal(action.name, "herdr-bots.pin_" + agent.chat.conversation);
  command(action.name.slice("herdr-bots.".length));
}

test("a pin survives a new sidebar and a closed tab, without adding idle time or a second agent", () => {
  fake.panes.push({ pane: "stale", tab: "u", mod: "herdr-bots" });
  const list = sidebar();
  togglePin(list, sidebarAgents()[1]);
  assert.deepEqual(fake.shared["bots.pins"], ["b"]);
  assert.equal(sidebarAgents()[1].status, "done");
  fake.panes.pop();
  fake.shared = JSON.parse(JSON.stringify(fake.shared));
  const restored = sidebar();
  const agents = sidebarAgents();
  restored.rows({}, false, agents);
  assert.deepEqual(fake.shared["agents.order"], ["chat:b", "chat:a"]);
  assert.deepEqual(fake.agentOrder, []);
  assert.deepEqual(allAgents().map(a => a.address), ["chat:a"]);
  assert.deepEqual(agents.map(a => [a.tab_name, a.status, a.pinned]), [["My build", "working", false], ["Tests", "idle", true]]);
  fake.focused = { space: "s", tab: "t", pane: "live", terminal: null };
  command("agentNext");
  assert.equal(fake.ran.at(-1).name, "tab.new");
  assert.equal(fake.ran.at(-1).args.props.conversation, "b");
  fake.shared["bots.projects"].reopened = { conversation: "b", agent: "codex" };
  fake.panes.push({ pane: "reopened", tab: "u", mod: "herdr-bots" });
  assert.deepEqual(allAgents().map(a => [a.address, a.pinned]), [["chat:a", false], ["chat:b", true]]);
  fake.panes.pop();
  togglePin(restored, agents[1]);
  assert.deepEqual(fake.shared["bots.pins"], []);
  assert.equal(fake.shared["bots.activity"].b, undefined);
  assert.deepEqual(sidebarAgents().map(a => a.address), ["chat:a"]);
});

test("pinning or unpinning a background turn leaves its status and timer intact", () => {
  fake.panes = [];
  const list = sidebar();
  for (const pinned of [true, false]) {
    togglePin(list, sidebarAgents()[0]);
    const [a] = allAgents();
    assert.deepEqual([a.status, a.since, a.pinned], ["working", 10, pinned]);
  }
});

test("a stored pin restores from a fresh snapshot without counting downtime as work", async () => {
  const button = Object.create(Button.prototype);
  button.check = async () => {};
  const cx = { spawn(fn) { this.last = fn(this); } };
  fake.panes = [];
  fake.shared = { "bots.pins": ["a"] };
  const snapshot = { bots: [project], daemon: { tickAt: new Date(0), sources: { telegram: {}, herdr: {} } }, inbox: { items: [], unread: 0 } };
  fake.readTextFile = async () => JSON.stringify(snapshot);
  button.refresh(cx);
  await cx.last;
  assert.deepEqual(sidebarAgents().map(a => [a.status, a.pinned, a.since]), [["idle", true, null]]);
  assert.deepEqual(allAgents(), []);
  snapshot.daemon.tickAt = new Date();
  button.refresh(cx);
  await cx.last;
  assert.deepEqual(allAgents().map(a => [a.status, a.pinned]), [["working", true]]);
});

test("agent keys follow the sidebar order, wrap, and use the current panes in either width", () => {
  const list = sidebar();
  fake.agents = [
    { address: "t1", pane: "p1", space: "s", space_name: "App", tab: "u", status: "idle" },
    { address: "remote/t2", pane: "remote/p2", space: "r", space_name: "VPS", tab: "v", status: "blocked" },
  ];
  fake.shared["agents.sort"] = "grouped";
  list.rows({}, false, sidebarAgents());
  const order = fake.shared["agents.order"];
  assert.deepEqual(order, ["t1", "chat:a", "remote/t2"]);
  list.rows({}, false, sidebarAgents());
  assert.equal(fake.shared["agents.order"], order, "an unchanged render must not re-render all mods");
  fake.focused = { space: "s", tab: "u", pane: "p1", terminal: "t1" };
  command("agentNext");
  assert.deepEqual(fake.ran.at(-1), { name: "pane.focus", args: { pane: "live" } });
  command("agentPrev");
  assert.deepEqual(fake.ran.at(-1), { name: "agent.focus", args: { terminal: "remote/t2" } });
  fake.focused = { space: "s", tab: "t", pane: "live", terminal: null };
  command("agentNext");
  assert.equal(fake.ran.at(-1).args.terminal, "remote/t2");
  fake.shared["agents.sort"] = "priority";
  list.rows({}, true, sidebarAgents());
  assert.deepEqual(fake.shared["agents.order"], ["remote/t2", "chat:a", "t1"]);
  command("agentNext");
  assert.equal(fake.ran.at(-1).args.terminal, "t1");
  command("agentPrev");
  assert.equal(fake.ran.at(-1).args.terminal, "remote/t2");
  fake.agents.pop();
  command("agentPrev");
  assert.equal(fake.ran.at(-1).args.terminal, "t1", "a vanished agent is skipped");
  fake.focused = null;
  command("agentNext");
  assert.equal(fake.ran.at(-1).args.pane, "live");
  command("agentPrev");
  assert.equal(fake.ran.at(-1).args.terminal, "t1");
});

test("agent keys respect the editor's leave guard and retain native navigation with terminals alone", () => {
  fake.agents = [{ address: "t1", pane: "p1", space: "s" }];
  fake.shared["agents.order"] = ["chat:a", "t1"];
  fake.focused = { space: "s", terminal: "bot" };
  fake.shared["bots.space"] = { space: "s", pane: "live" };
  fake.layout = { id: "main-stack", active: "bot-area", children: [{ id: "bot-area", active: "bot-code" }] };
  command("agentNext");
  assert.deepEqual(fake.ran.map(a => a.name), ["code.leave"]);
  assert.deepEqual(fake.shared["bots.next"], [
    ["layout.select", { stack: "main-stack", child: "main" }], ["agent.focus", { terminal: "t1" }],
  ]);
  fake.layout = null;
  fake.panes = [];
  fake.shared["bots.activity"] = {};
  command("agentNext");
  command("agentPrev");
  assert.deepEqual(fake.ran.slice(-2).map(a => a.name), ["agent.next", "agent.prev"]);
});
