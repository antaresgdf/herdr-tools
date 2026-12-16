// The names herdr-tools' parts rely on each other for (shared/contracts.js),
// checked against the layout, the mods and the Go CLIs.
import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { BLOCKS, KEYS, MODS } from "../shared/contracts.js";
import { API } from "../shared/tools.js";
import { ROOT } from "./sync-shared.mjs";

const layout = JSON.parse(readFileSync(join(ROOT, "layouts", "herdr-ws.json"), "utf8"));

function nodes(node, out = []) {
  out.push(node);
  for (const child of node.children ?? []) nodes(child, out);
  return out;
}
const byId = Object.fromEntries(nodes(layout).map((n) => [n.id, n]));

test("the layout has every block the mods show, with that mod in it", () => {
  const want = {
    [BLOCKS.codePanel]: [MODS.code, "panel"],
    [BLOCKS.codeButton]: [MODS.code, "button"],
    [BLOCKS.reposPanel]: [MODS.wsGit, "panel"],
    [BLOCKS.reposButton]: [MODS.wsGit, "button"],
    [BLOCKS.botsButton]: [MODS.bots, "button"],
    [BLOCKS.botsPanel]: [MODS.bots, "panel"],
    [BLOCKS.botsTabs]: [MODS.bots, "tabs"],
    [BLOCKS.botChat]: [MODS.bots, "chat"],
    [BLOCKS.botCode]: [MODS.code, "editor"],
  };
  for (const [id, [mod, view]] of Object.entries(want)) {
    assert.ok(byId[id], `layout has no block ${id}`);
    assert.equal(byId[id].content?.mod, mod, `block ${id} shows ${byId[id].content?.mod}`);
    assert.equal(byId[id].content?.props?.view, view, `block ${id} view`);
  }
  for (const id of [BLOCKS.codePanel, BLOCKS.reposPanel, BLOCKS.botsPanel]) {
    assert.ok(byId["panel-body"].children.some((c) => c.id === id), `${id} is not in the panel-body stack`);
  }
});

test("bots have a static stack beside the space and their own tab group", () => {
  const ids = (id) => byId[id].children.map((c) => c.id);
  assert.deepEqual(ids(BLOCKS.tabsRow), ["tabs", "bots-tabs", "code-button", "ws-button", "bots-button"]);
  assert.equal(byId.tabs.content.mod, MODS.tabs);
  assert.deepEqual(ids(BLOCKS.mainStack), [BLOCKS.main, BLOCKS.botArea]);
  assert.equal(byId[BLOCKS.mainStack].active, BLOCKS.main);
  assert.deepEqual(ids(BLOCKS.botArea), [BLOCKS.botTerm, BLOCKS.botCode, BLOCKS.botChat]);
  assert.deepEqual(byId[BLOCKS.botTerm].content, { agent: "focused" });
  assert.equal(byId[BLOCKS.botCode].content.props.bot, true);
});

test("every mod the layout names is in mods/ or ships with Herdr", () => {
  const shipped = new Set(["sheet-pane"]);
  const named = new Set(nodes(layout).map((n) => n.content?.mod ?? n.content?.pane?.header?.content?.mod).filter(Boolean));
  for (const mod of named) {
    assert.ok(shipped.has(mod) || existsSync(join(ROOT, "mods", mod, "mod.json")), `layout names mod ${mod}`);
  }
  for (const mod of Object.values(MODS)) assert.ok(existsSync(join(ROOT, "mods", mod, "mod.json")), `MODS names ${mod}`);
});

test("the mods ask the CLIs for the API the Go code offers", () => {
  const go = readFileSync(join(ROOT, "ws", "internal", "version", "version.go"), "utf8");
  assert.equal(Number(/const API = (\d+)/.exec(go)[1]), API);
});

test("no mod spells a shared contract name itself", () => {
  // Every shared key and block id; mod names too, except where the same word means something else.
  const names = [...Object.values(KEYS), ...Object.values(BLOCKS).filter((b) => !["panel", "code", "ws-git", "main"].includes(b)), "herdr-agents", "sheet-side-ws", "sheet-tabs-ws", "herdr-bots"]
    .map((n) => `"${n}"`);
  // The CLIs of those names, not the mods.
  const allowed = new Set(['mods/herdr-agents/cli.js "herdr-agents"', 'mods/herdr-bots/cli.js "herdr-bots"']);
  const files = readdirSync(join(ROOT, "shared")).filter((f) => f.endsWith(".js") && !f.endsWith(".test.js") && f !== "contracts.js").map((f) => join("shared", f));
  for (const mod of readdirSync(join(ROOT, "mods"))) {
    if (mod === "new-menu-ws") continue; // Herdr's own code
    for (const f of readdirSync(join(ROOT, "mods", mod)).filter((f) => f.endsWith(".js") && !f.endsWith(".test.js"))) files.push(join("mods", mod, f)); // tests spell values on purpose
  }
  for (const file of files) {
    const src = readFileSync(join(ROOT, file), "utf8");
    if (src.startsWith("// Generated from")) continue; // its source in shared/ is checked
    for (const n of names) assert.ok(!src.includes(n) || allowed.has(`${file} ${n}`), `${file} spells ${n}: use shared/contracts.js`);
  }
});
