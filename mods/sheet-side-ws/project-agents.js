// Generated from shared/project-agents.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
import { agents, panes, run, shared, spaces } from "herdr";
import { KEYS, MODS } from "./contracts.js";
import { onMain } from "./navigation.js";
import { canChat, CHAT_AGENTS } from "./project.js";

// The saved pane map can outlive a tab. Only a live chat pane can be focused.
export function projectPanes(all = spaces()) {
  const entries = shared(KEYS.botsProjects);
  const open = new Map();
  if (!entries) return open;
  const tabs = new Map();
  for (const space of all) {
    if (space.machine) continue;
    for (const tab of space.tabs) tabs.set(tab.id, { space, tab });
  }
  for (const pane of panes()) {
    const entry = entries[pane.pane], location = tabs.get(pane.tab);
    if (pane.mod !== MODS.bots || !entry || !location) continue;
    if (!open.has(entry.conversation) || pane.focused) open.set(entry.conversation, { ...location, pane, entry });
  }
  return open;
}

export function spaceForFolder(all, folder, machine = null) {
  const same = all.filter(s => (s.machine ?? null) === machine && s.folder === folder);
  return same.find(s => s.active) ?? same[0];
}

export function focusProject(conversation) {
  const here = projectPanes().get(conversation);
  if (!here) return false;
  onMain(["space.select", { id: here.space.id }], ["tab.select", { id: here.tab.id }], ["pane.focus", { pane: here.pane.pane }]);
  return true;
}

export function showProject({ conversation, owner }) {
  if (!focusProject(conversation) && owner) run(`${MODS.bots}.chat_${owner}_${conversation}`);
}

export const chatPins = () => new Set(/** @type {string[]} */ (shared(KEYS.botsPins) ?? []));

// A closed pin belongs in the sidebar, but has no time to record while idle.
export function allAgents({ includeClosedPins = false } = {}) {
  const terminals = agents(), all = spaces(), open = projectPanes(all);
  const active = shared(KEYS.botsActivity) ?? {}, pins = chatPins();
  const chats = [];
  for (const conversation of new Set([...open.keys(), ...Object.keys(active)])) {
    const here = open.get(conversation), live = active[conversation];
    const pinned = pins.has(conversation);
    if (!here && !live.status && !(includeClosedPins && pinned)) continue;
    const agent = live?.agent ?? here.entry.agent;
    if (!canChat(agent)) continue;
    const space = here?.space ?? spaceForFolder(all, live.folder);
    const title = here?.tab.name || live?.title || CHAT_AGENTS[agent].name;
    chats.push({
      address: "chat:" + conversation, chat: { conversation, owner: live?.owner },
      space: space?.id ?? "project:" + live.owner, space_name: space?.name ?? live.folder.split("/").at(-1),
      tab: here?.tab.id, tab_name: title, pane: here?.pane.pane, focused: !!here?.pane.focused,
      program: { key: agent, ...CHAT_AGENTS[agent] }, title, pinned, seq: 0,
      status: live?.status ?? here?.entry.status ?? "idle", since: live?.since ?? null,
    });
  }
  if (!chats.length) return [...terminals];
  const order = new Map(all.map((s, i) => [s.id, i]));
  for (const a of chats) if (!order.has(a.space)) order.set(a.space, order.size);
  return [...terminals, ...chats].sort((a, b) => order.get(a.space) - order.get(b.space));
}
