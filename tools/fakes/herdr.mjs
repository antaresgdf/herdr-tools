// A stand-in for Herdr's "herdr" module in node tests: exec goes to the test.
export const fake = (globalThis.__herdrFake ??= { exec: async () => ({ code: 0, stdout: "", stderr: "" }) });
export const checking = () => Boolean(fake.checking);
export const exec = (command, args, options) => fake.exec(command, args, options);
// Notifications and shared state, kept for the test to read.
fake.notes ??= [];
fake.shared ??= {};
export const notify = (n) => { fake.notes.push(n); return String(fake.notes.length); };
export const shared = (key) => fake.shared[key];
export const setShared = (key, value) => { fake.shared[key] = value; return null; };
// Machines with their layout state ("ready", "loading", "unavailable"), set by the test.
fake.machines ??= [];
export const machines = () => fake.machines;
// What mods/code/io.js imports besides exec; a test that writes files here sets fake.writeTextFile.
export const writeTextFile = async (...args) => {
  if (!fake.writeTextFile) throw new Error("writeTextFile is not faked");
  return fake.writeTextFile(...args);
};
fake.appHome ??= "/nonexistent/herdr-app"; // a test that writes there sets a temporary folder
export const appHome = () => fake.appHome;
export const window = () => fake.window ?? null;
export const settings = () => ({ zoom: 1 });
export const theme = () => ({});
export const knownAgents = async () => [];
fake.props ??= {};
export const props = () => fake.props;
export const pickFolder = async () => null;
export const pickFiles = async () => null;
export const home = () => "/Users/me";
export const spaces = () => fake.spaces ?? [];
export const panes = () => fake.panes ?? [];
export const focused = () => fake.focused ?? null;
fake.ran ??= [];
export const run = (name, args) => { fake.ran.push({ name, args }); return null; };
fake.overlays ??= [];
export const openOverlay = (spec) => { fake.overlays.push(spec); return String(fake.overlays.length); };
fake.closed ??= [];
export const closeOverlay = (id) => { fake.closed.push(id); return null; };
// The rest of what the mods' view modules import: inert here.
export const agents = () => fake.agents ?? [];
export const setAgentOrder = (addresses) => { fake.agentOrder = addresses; };
export const layoutOptions = () => ({});
export const terminals = () => fake.terminals ?? [];
export const hc = async () => ({ code: 0, stdout: "", stderr: "" });
export const layout = () => fake.layout ?? null;
export const nextCommand = () => new Promise(() => {});
export const readTextFile = async (path) => fake.readTextFile ? fake.readTextFile(path) : null;
export const watchFolder = (dir) => fake.watchFolder?.(dir) ?? Object.assign(new Promise(() => {}), { cancel() {} });
// Herdr gives a mod a localStorage; here it lasts as long as the test's process.
const stored = new Map();
globalThis.localStorage = /** @type {any} */ ({
  getItem: (key) => stored.get(key) ?? null,
  setItem: (key, value) => { stored.set(key, String(value)); },
  removeItem: (key) => { stored.delete(key); },
});
