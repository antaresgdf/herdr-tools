// Generated from shared/dialogs.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// The ws-git mod's dialogs as overlay specs, for every mod that opens them:
// this mod, the sidebar (sheet-side-ws) and the "+" menu (new-menu-ws). They
// get a copy of this file (and of contracts.js, its only import); node tests load it.
// A machine of null is this computer.

import { KEYS, MODS } from "./contracts.js";

const MOD = MODS.wsGit;
/** @type {import("herdr").OverlaySpec} */
const LARGE = { mod: MOD, kind: "dialog", width: 560 };

// New space: a folder, then, for a folder of git clones, the ws project it becomes.
// create false makes the folder a project and keeps the space that is there.
/**
 * @param {{ dir: string, machine?: string | null, create?: boolean }} place
 * @returns {import("herdr").OverlaySpec}
 */
export function spaceDialog({ dir, machine, create = true }) {
  return { ...LARGE, props: { view: "space", dir, machine: machine ?? null, ...(create ? {} : { create: false }) } };
}

// The repositories of the project at root.
/**
 * @param {{ root: string, machine?: string | null }} place
 * @returns {import("herdr").OverlaySpec}
 */
export function reposDialog({ root, machine }) {
  return { ...LARGE, props: { view: "repos", root, machine: machine ?? null } };
}

// New task: a name, the ref to branch from and what starts in the task's space.
/**
 * @param {{ dir: string, machine?: string | null }} place
 * @returns {import("herdr").OverlaySpec}
 */
export function newTaskDialog({ dir, machine }) {
  return { mod: MOD, kind: "dialog", width: 480, props: { view: "task", dir, machine: machine ?? null } };
}

// The tasks of the project dir is in; with remove, it starts by asking to remove that task.
/**
 * @param {{ dir: string, machine?: string | null, remove?: string }} place
 * @returns {import("herdr").OverlaySpec}
 */
export function openTaskDialog({ dir, machine, remove }) {
  return { mod: MOD, kind: "dialog", width: 480, props: { view: "up", dir, machine: machine ?? null, ...(remove ? { remove } : {}) } };
}

// Logging in to a machine that needs it.
/**
 * @param {{ machine: string }} of
 * @returns {import("herdr").OverlaySpec}
 */
export function loginDialog({ machine }) {
  return { mod: MOD, kind: "dialog", width: 460, props: { view: "login", machine } };
}

/**
 * The dialog that brings machine `machine` up to this computer (ws-git's
 * view "update"): Herdr core, herdr-tools, the mods there, the agents.
 * @param {{ machine: string }} of
 * @returns {import("herdr").OverlaySpec}
 */
export function updateDialog({ machine }) {
  return { mod: MOD, kind: "dialog", width: 520, props: { view: "update", machine } };
}

// The shared key where the sidebar records each space's ws project:
// {spaceId: {project, task, group}}, group being JSON [machine, root].
export const WS_SPACES = KEYS.wsSpaces;

// wsPlace is the ws project of a space from shared KEYS.wsSpaces:
// {project, task, root, machine}, task null at the project root (the sidebar writes ""); null outside a project.
export function wsPlace(spaceId, wsSpaces) {
  const entry = spaceId ? wsSpaces?.[spaceId] : null;
  if (typeof entry?.group !== "string") return null;
  let key;
  try {
    key = JSON.parse(entry.group);
  } catch {
    return null;
  }
  if (!Array.isArray(key) || typeof key[1] !== "string") return null;
  return { project: entry.project, task: entry.task || null, root: key[1], machine: key[0] ?? null };
}
