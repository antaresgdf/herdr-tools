// Generated from shared/clone/herdr.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// The Herdr API for clones and forks of shipped mods.
//   - knownAgents() leaves out agents turned off in Agents settings and puts
//     the default agent first (catalog.js);
//   - overlays of cloned mods open their clones (clones.js, written by vendor.mjs);
//   - space and tab navigation first leaves the bot area;
//   - the shipped mod's own shared keys move to the clone's (clonekit.js), and
//     cached agent lists leave out agents turned off since they were cached.
// Everything else is Herdr's own.
import * as herdr from "herdr";
// @ts-ignore: catalog.js is shared/catalog.js, beside this file only in the mods it is copied into.
import { DEFAULT, DISABLED, visibleAgents, visibleCache } from "./catalog.js";
import { redirectSpec, renameKey } from "./clonekit.js";
import clones from "./clones.js";
// @ts-ignore: navigation.js is beside this file in each clone.
import { onMain } from "./navigation.js";

export * from "herdr";

export function run(name, args = {}) {
  if (["tab.select", "tab.prev", "tab.next", "tab.new", "space.select", "space.new", "pane.focus"].includes(name)) {
    return onMain([name, args]);
  }
  return herdr.run(name, args);
}

export async function knownAgents(options) {
  return visibleAgents(await herdr.knownAgents(options), herdr.shared(DISABLED), herdr.shared(DEFAULT));
}

export function openOverlay(spec) {
  return herdr.openOverlay(redirectSpec(spec, clones));
}

// Shared keys where shipped mods cache knownAgents() per machine.
const AGENT_CACHES = new Set(["new-menu.agents"]);

export function shared(key) {
  const value = herdr.shared(renameKey(key, clones));
  return AGENT_CACHES.has(key) ? visibleCache(value, herdr.shared(DISABLED), herdr.shared(DEFAULT)) : value;
}

export function setShared(key, value) {
  return herdr.setShared(renameKey(key, clones), value);
}
