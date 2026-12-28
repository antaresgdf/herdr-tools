import { layout, notify, openOverlay, run, setShared, shared, spaces, terminals } from "herdr";
import { botView } from "./area.js";
import { root } from "./cli.js";
import { BLOCKS, KEYS, MODS } from "./contracts.js";
import { navigate, onMain, spaceFocus } from "./navigation.js";
import { chatTab } from "./project.js";
import { focusProject, spaceForFolder } from "./project-agents.js";
import { choose, KEYS as PANEL, matches, remove, tabId, terminalOwner } from "./state.js";

export const botTabs = () => /** @type {any[]} */ (shared(KEYS.botsTabs) ?? []);

export function openBot(target) {
  if (target.terminal) {
    const t = terminals().find(t => t.address === target.terminal);
    if (!t) return;
    target = { owner: terminalOwner(t), created: t.created_ms, ...target };
  }
  const next = choose(botTabs(), target);
  show(next, true);
}

export function openChat(b, conversation) {
  openBot({ owner: b.id, title: b.name, conversation });
}

// tab.new returns before SpaceChat claims its pane. An unsuccessful request expires.
export const openingProjects = new Map();

/** @param {{ project: string, chats: { id: string, agent: string, title: string }[] }} b */
export function openProject(b, conversation) {
  if (focusProject(conversation)) return;
  const now = Date.now();
  for (const [id, until] of openingProjects) if (until <= now) openingProjects.delete(id);
  if (openingProjects.has(conversation)) return;
  const chat = b.chats.find(c => c.id === conversation);
  if (!chat) return;
  const local = spaces().filter(s => !s.machine);
  const space = spaceForFolder(local, b.project) ?? local.find(s => s.active) ?? local[0];
  if (!space) return notify({ title: "Project chat", body: "Open a local space to continue this chat.", level: "info" });
  openingProjects.set(conversation, now + 1000);
  onMain(["tab.new", chatTab({ space: space.id, folder: b.project, agent: chat.agent, conversation, title: chat.title })]);
}

export function openFile(bot, title) {
  openBot({ title, path: `${root()}/bots/${bot.slug}/${title}` });
}

export function closeBot(id) {
  const tabs = botTabs();
  const tab = tabs.find(t => t.terminal === id && t.connect);
  if (tab) cancelConnect(tab);
  const selected = shared(KEYS.botsTab);
  show(remove(tabs, selected, id), id === selected && Boolean(botView(layout())));
}

export function cancelConnect(tab) {
  const t = terminals().find(t => t.address === tab.terminal);
  if (t && matches([t], tab) && t.labels["herdr.bot.kind"] === "connect" && t.labels["herdr.bot"] === tab.connect)
    run("terminal.kill", { terminal: tab.terminal });
}

export function closeTerminals(active, bot = null) {
  let next = { tabs: botTabs(), selected: shared(KEYS.botsTab) };
  const addresses = new Set(active.map(a => a.terminal));
  for (const tab of next.tabs) {
    if (tab.terminal && addresses.has(tab.terminal) || bot && tab.owner === bot) next = remove(next.tabs, next.selected, tabId(tab));
  }
  show(next, next.selected !== shared(KEYS.botsTab) && Boolean(botView(layout())));
}

function show({ tabs, selected }, activate) {
  const steps = /** @type {{key: string, value: unknown}[]} */ ([
    { key: KEYS.botsTabs, value: tabs },
    { key: KEYS.botsTab, value: selected },
  ]);
  if (!activate) return navigate({ steps });
  const tab = tabs.find((t) => tabId(t) === selected);
  if (!tab || (tab.terminal && !matches(terminals(), tab))) return onMain(...steps);

  const view = botView(layout());
  if (!view) steps.push({ key: KEYS.botsSpace, value: spaceFocus() });
  const wait = view === BLOCKS.botCode && shared(KEYS.botsTab) !== selected;
  // Recheck the saved tab's owner after the file dialog returns.
  if (wait && tab.terminal) return onMain(...steps, [`${MODS.bots}.terminal_${tab.terminal}`]);
  // Both selections and agent.focus must reach Herdr in one handler.
  navigate({ wait, steps: [
    ...steps,
    ["layout.select", { stack: BLOCKS.botArea, child: tab.conversation ? BLOCKS.botChat : tab.path ? BLOCKS.botCode : BLOCKS.botTerm }],
    ["layout.select", { stack: BLOCKS.mainStack, child: BLOCKS.botArea }],
    ...tab.conversation ? [] : [tab.path ? [`${MODS.code}.focus`] : ["agent.focus", { terminal: tab.terminal }]],
  ] });
}

export function showPanel(path = null) {
  if (path) setShared(PANEL.botsView, path);
  run("layout.select", { stack: BLOCKS.panelBody, child: BLOCKS.botsPanel });
  run("layout.show", { id: BLOCKS.panel });
}

export function dialog(section, bot = null, rule = null) {
  const general = section === "general";
  openOverlay({ mod: MODS.bots, kind: "dialog", width: general ? 368 : 720,
    props: { view: "dialog", section, bot, rule } });
}
