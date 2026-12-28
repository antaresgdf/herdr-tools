// Generated from shared/contracts.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Names more than one part of herdr-tools relies on: the mods' names, the
// layout's block ids and the shared keys mods read from each other.
// tools/contracts.test.mjs checks them against layouts/ and mods/.
// No "herdr" import here: node tests load this file.

export const MODS = Object.freeze({
  code: "code",
  wsGit: "ws-git",
  agents: "herdr-agents",
  sidebar: "sheet-side-ws",
  bots: "herdr-bots",
  tabs: "sheet-tabs-ws",
});

// Block ids in layouts/herdr-ws.json that mods show, resize or select.
export const BLOCKS = Object.freeze({
  codePanel: "code", // in the "panel-body" stack
  codeButton: "code-button",
  reposPanel: "ws-git", // in the "panel-body" stack
  reposButton: "ws-button",
  panel: "panel", // the column the panels share; hidden when no panel shows
  panelBody: "panel-body", // the stack of panels inside it
  botsPanel: "bots",
  tabsRow: "tabs-row",
  botsTabs: "bots-tabs",
  botsButton: "bots-button",
  mainStack: "main-stack",
  main: "main",
  botArea: "bot-area",
  botTerm: "bot-term",
  botCode: "bot-code",
  botChat: "bot-chat",
});

export const KEYS = Object.freeze({
  // The panel buttons the tab strip shows, in order (Herdr's own key).
  panels: "workspace.panels",
  codeFiles: "code.files", // editor state by pane
  botsTabs: "bots.tabs", // [{terminal | path | owner + conversation, title}]
  botsTab: "bots.tab", // selected terminal address, local path or conversation key
  botsSpace: "bots.space", // space focus before entering the bot area
  // Chats in the tabs of spaces: {pane: {conversation, agent, status}}.
  botsProjects: "bots.projects",
  botsActivity: "bots.activity", // working, blocked or pinned project chats
  botsPins: "bots.pins", // pinned project conversation IDs
  agentOrder: "agents.order", // sidebar order, including project chats
  botsNext: "bots.next", // steps waiting for the editor's approval
  // The sidebar records each space's ws project: {spaceId: {project, task, group}}.
  wsSpaces: "ws.spaces",
  // When a project's repositories last changed (ws-git), so the sidebar checks again.
  composeChanged: "ws.compose.at",
  // When a machine was last logged in to (ws-git), so the sidebar reads the machines again.
  loggedIn: "ws.login.at",
  // herdr-tools installs a mod started (env.js), so the others stay quiet: {machine: ms}.
  installing: "herdr-tools.installing",
  // What herdr-tools update -check found of each machine: {machine: Entry of
  // machineupdate.js}. The sidebar checks and writes it; the Update dialog
  // writes it after an update.
  machineUpdates: "machines.updates",
});
