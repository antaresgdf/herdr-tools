// Generated from shared/machineupdate.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Bringing another machine up to this computer (herdr-tools update): what
// update -check said of it, for the sidebar, which checks each connected
// machine and offers Update, and for ws-git's Update dialog, which updates.
// They get a copy of this file; node tests load it, so no "herdr" import.

// The sidebar checks a connected machine again after this long.
export const CHECK_EVERY = 3_600_000;
// update -check asks hc here and the machine a few things; a step may send a release.
export const CHECK_TIMEOUT = 180_000;
export const STEP_TIMEOUT = 600_000;

// Parts the dialog chooses at first: herdr-tools' own. An agent's update is the person's choice.
export const OURS = ["core", "tools", "mods"];

/**
 * A part of the machine (herdr-tools update -check).
 * @typedef {{ part: string, name: string, here?: string, there?: string, state: string, update: boolean, detail?: string }} Part
 * @typedef {{ machine: string, parts: Part[] }} Report
 * A machine's entry in shared KEYS.machineUpdates: when it was checked, what was found
 * (or why not), its hc then, and the signature the person was told of.
 * @typedef {{ at: number, report?: Report, error?: string, core?: string, told?: string }} Entry
 * A machine of hc machine ls.
 * @typedef {{ name: string, state: string, version?: string }} Machine
 */

/** The parts update -step can bring up to this computer. @param {Report | undefined} report */
export const behind = (report) => (report?.parts ?? []).filter((p) => p.update);

/**
 * Whether the sidebar checks machine m now: a connected one never checked,
 * checked an hour ago, or whose hc changed since (updated from elsewhere).
 * @param {Entry | undefined} entry @param {Machine} m @param {number} now
 */
export function checkDue(entry, m, now) {
  if (m.state !== "connected") return false;
  if (!entry) return true;
  return now - entry.at >= CHECK_EVERY || (entry.core !== undefined && entry.core !== m.version);
}

/** What a notice told of: one notice per signature. @param {Report | undefined} report */
export const signature = (report) => behind(report).map((p) => `${p.part}:${p.there ?? ""}>${p.here ?? ""}`).join(" ");

/** The sentence for a machine with parts behind; "" when none. @param {Report | undefined} report */
export function headline(report) {
  const parts = behind(report);
  if (!parts.length) return "";
  return parts.length === 1 ? `${parts[0].name} is behind this computer` : `${parts.length} parts are behind this computer`;
}

/** "0.1.22 → 0.1.23", or the one version known. @param {Part} p */
export function versions(p) {
  if (p.there && p.here && p.there !== p.here) return `${p.there} → ${p.here}`;
  return p.there || p.here || "";
}

/**
 * The entry a check gives, keeping what the person was told of.
 * @param {Entry | undefined} before @param {number} at
 * @param {{ report?: Report, error?: string, core?: string }} found
 * @returns {Entry}
 */
export function entryOf(before, at, found) {
  return { at, ...found, ...(before?.told !== undefined ? { told: before.told } : {}) };
}

// The notice's action: ws-git's command that opens machine's Update dialog.
// A command name stops at a dot, and machine names have dots: each code
// point goes as six hex digits.
const PREFIX = "update_";
/** @param {string} machine */
export const noticeCommand = (machine) => PREFIX + [...machine].map((c) => (c.codePointAt(0) ?? 0).toString(16).padStart(6, "0")).join("");
/** The machine of a noticeCommand; null for another command. @param {string} command */
export function machineOfCommand(command) {
  if (!command.startsWith(PREFIX)) return null;
  const hex = command.slice(PREFIX.length);
  if (!/^(?:[0-9a-f]{6})+$/.test(hex)) return null;
  return String.fromCodePoint(...(hex.match(/.{6}/g) ?? []).map((h) => parseInt(h, 16)));
}
