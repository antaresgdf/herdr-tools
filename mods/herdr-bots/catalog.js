// Generated from shared/catalog.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Which agents people can start: Herdr's knownAgents() less the ones turned
// off in Agents settings, the default first. One list for every machine.
// No "herdr" import here: the clones' shim and node tests load this file.
import { MODS } from "./contracts.js";

export const DISABLED = "agents.disabled"; // shared: agent keys turned off
export const DEFAULT = "agents.default"; // shared: the agent key started first, or null

// visibleAgents filters and orders a knownAgents() list.
export function visibleAgents(list, disabled, preferred) {
  const off = new Set(Array.isArray(disabled) ? disabled : []);
  const out = (list ?? []).filter((a) => !off.has(a.key));
  const i = preferred ? out.findIndex((a) => a.key === preferred) : -1;
  if (i > 0) out.unshift(...out.splice(i, 1));
  return out;
}

// setEnabled turns an agent on or off. It returns the new shared values:
// turning the default agent off leaves no default.
export function setEnabled(disabled, preferred, key, on) {
  const off = new Set(Array.isArray(disabled) ? disabled : []);
  if (on) off.delete(key);
  else off.add(key);
  return { disabled: [...off].sort(), preferred: !on && preferred === key ? null : preferred ?? null };
}

// setDefault makes an agent the default, or clears it when it already is.
// An agent that is off can't be the default: it is turned on.
export function setDefault(disabled, preferred, key) {
  if (preferred === key) return { disabled: [...(disabled ?? [])], preferred: null };
  return { disabled: (disabled ?? []).filter((k) => k !== key), preferred: key };
}

// settingsRows orders agents for Agents settings: installed first, then by name.
export function settingsRows(list, disabled, preferred) {
  const off = new Set(Array.isArray(disabled) ? disabled : []);
  return [...(list ?? [])]
    .sort((a, b) => Number(b.installed) - Number(a.installed) || a.name.localeCompare(b.name))
    .map((a) => ({ ...a, enabled: !off.has(a.key), preferred: a.key === preferred }));
}

// visibleCache filters a cached knownAgents() list per machine ({machine: list}),
// so an agent turned off a moment ago is not shown before the menu asks again.
export function visibleCache(value, disabled, preferred) {
  if (!value || typeof value !== "object") return value;
  return Object.fromEntries(Object.entries(value).map(([machine, list]) =>
    [machine, Array.isArray(list) ? visibleAgents(list, disabled, preferred) : list]));
}

// activityTab is the tab of the space that shows this mod as a pane (the
// Activity tab is its only pane view), or null.
export function activityTab(space, panes) {
  if (!space) return null;
  const tabs = new Set(space.tabs.map((t) => t.id));
  return panes.find((p) => p.mod === MODS.agents && tabs.has(p.tab))?.tab ?? null;
}

// taskAgents are the agents a new task can start in its space: installed, not
// turned off, the default first. selected is the default agent when it is
// among them, else null: a plain terminal; missing then names that default.
export function taskAgents(list, disabled, preferred) {
  const agents = visibleAgents(list, disabled, preferred).filter((a) => a.installed);
  const selected = preferred && agents.some((a) => a.key === preferred) ? preferred : null;
  return { agents, selected, missing: preferred && !selected ? preferred : null };
}

// settingsDialog is the Agents settings dialog, at tab ("agents", "skills", "usage").
/** @returns {import("herdr").OverlaySpec} */
export function settingsDialog(tab) {
  return { mod: MODS.agents, kind: "dialog", width: 640, props: { view: "settings", ...(tab ? { tab } : {}) } };
}

// machineChoices are the machines a picker offers: this computer (null), the
// machines whose layout Herdr has (machines()), and the one picked even when
// it went away, so the picker still shows what it looks at.
/** @param {{ name: string | null, layout: string }[]} list @param {string | null} picked */
export function machineChoices(list, picked) {
  const names = list.filter((m) => m.name && (m.layout !== "unavailable" || m.name === picked)).map((m) => /** @type {string} */ (m.name));
  if (picked && !names.includes(picked)) names.push(picked);
  return [null, ...names];
}
