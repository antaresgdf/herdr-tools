// Generated from shared/project.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// A chat with an agent in a space's folder, in a tab of its own: the new-tab
// menu opens it, and the chat itself opens others of the same folder.
// No "herdr" import here: node tests load this file.
import { MODS } from "./contracts.js";

// The agents that can chat, as Herdr names and draws them.
export const CHAT_AGENTS = Object.freeze({
  claude: { name: "Claude Code", icon: "icons/claude.svg" },
  codex: { name: "Codex", icon: "icons/codex.svg" },
});

export const canChat = (agent) => Object.hasOwn(CHAT_AGENTS, agent);

export const uuid = () => "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, c => {
  const n = Math.floor(Math.random() * 16);
  return (c === "x" ? n : n & 3 | 8).toString(16);
});

/** A tab's name: the chat's title, short enough for the strip. */
export const tabName = (title) => title.length > 40 ? title.slice(0, 39).trimEnd() + "…" : title;

/**
 * The tab.new arguments for a chat. The tab names its conversation, so after a
 * restart it shows the same one.
 * @param {{ space?: string, folder: string, agent: string, conversation?: string, title?: string }} chat
 */
export function chatTab({ space, folder, agent, conversation = uuid(), title = "" }) {
  const name = title ? tabName(title) : CHAT_AGENTS[agent]?.name ?? agent;
  return { space, name, mod: MODS.bots, props: { view: "project", folder, agent, conversation, name }, focus: true };
}
