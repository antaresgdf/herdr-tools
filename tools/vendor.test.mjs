import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { addedNames, cloneManifest, clonesModule, gitMergeFile, merge3, rewrite, skipped } from "./vendor.mjs";
import { menuHeight, placeItems } from "../mods/new-menu-ws/wsmenu.js";
import { drift, staleClones } from "../mods/herdr-agents/drift.js";
import { redirectSpec, renameKey } from "../shared/clone/clonekit.js";
import { ROOT } from "./sync-shared.mjs";

const files = (o) => new Map(Object.entries(o).map(([k, v]) => [k, Buffer.from(v)]));
const text = (m, k) => m.get(k).toString("utf8");

test("rewrite points the one herdr import at the shim and moves own assets", () => {
  const { files: out, errors } = rewrite(files({
    "main.js": `import { run } from "herdr";\nconst icon = "mods/sheet-tabs/foot-left.svg", other = "mods/pane/close.svg";`,
    "sidebar.js": `import { layout } from 'herdr';`,
    "lib/deep.js": `import { theme } from "herdr";`,
    "foot-left.svg": "<svg/>",
  }), { from: "sheet-tabs", to: "sheet-tabs-ws" }, []);
  assert.deepEqual(errors, []);
  assert.equal(text(out, "main.js"), `import { run } from "./herdr.js";\nconst icon = "mods/sheet-tabs-ws/foot-left.svg", other = "mods/pane/close.svg";`);
  assert.equal(text(out, "sidebar.js"), `import { layout } from "./herdr.js";`);
  assert.equal(text(out, "lib/deep.js"), `import { theme } from "../herdr.js";`);
  assert.equal(text(out, "foot-left.svg"), "<svg/>");
});

test("rewrite refuses what the shim can't cover", () => {
  const { errors } = rewrite(files({
    "main.js": `import { a } from "herdr";\nimport { b } from "herdr";`,
    "lazy.js": `const h = await import("herdr");`,
    "catalog.js": "",
  }), { from: "x", to: "x-ws" }, ["herdr.js", "catalog.js"]);
  assert.equal(errors.length, 3);
  assert.match(errors.join("\n"), /imports "herdr" 2 times/);
  assert.match(errors.join("\n"), /lazy\.js loads "herdr"/);
  assert.match(errors.join("\n"), /catalog\.js has the name of a clone file/);
  assert.match(rewrite(files({ "a.js": "" }), { from: "y", to: "z" }, []).errors[0], /no main\.js/);
});

test("skipped leaves out editor files and hidden ones", () => {
  assert.ok(skipped("jsconfig.json") && skipped("gpui-kit.d.ts") && skipped(".DS_Store") && skipped("a/.x"));
  assert.ok(!skipped("main.js") && !skipped("mod.json"));
});

test("cloneManifest keeps the shipped manifest and records its origin", () => {
  const m = cloneManifest(Buffer.from(`{"place":"none"}`), { from: "new-menu", version: "0.1.21", installed: { "main.js": "abc" } });
  assert.deepEqual(m, { place: "none", cloned_from: { name: "new-menu", version: "0.1.21", files: { "main.js": "abc" } } });
});

test("drift names added, changed and removed files", () => {
  assert.deepEqual(drift({ "main.js": "a", "old.js": "b" }, { "main.js": "c", "new.js": "d" }), ["main.js", "new.js", "old.js"]);
  assert.deepEqual(drift({ "main.js": "a" }, { "main.js": "a" }), []);
});

test("staleClones lists clones whose shipped mod changed or that were never made", () => {
  const clones = { "new-menu": "new-menu-ws", "sheet-tabs": "sheet-tabs-ws" };
  const manifests = { "new-menu-ws": { cloned_from: { version: "0.1.21", files: { "main.js": "a" } } } };
  const stale = staleClones(clones, manifests, { "new-menu": { "main.js": "b" }, "sheet-tabs": {} });
  assert.deepEqual(stale, [
    { from: "new-menu", to: "new-menu-ws", version: "0.1.21", files: ["main.js"] },
    { from: "sheet-tabs", to: "sheet-tabs-ws", version: null, files: [] },
  ]);
  assert.deepEqual(staleClones(clones, { ...manifests, "sheet-tabs-ws": { cloned_from: { files: {} } } }, { "new-menu": { "main.js": "a" }, "sheet-tabs": {} }), []);
});

test("clonesModule maps shipped names to clones", () => {
  const src = clonesModule([{ from: "new-menu", to: "new-menu-ws" }]);
  assert.match(src, /export default \{"new-menu":"new-menu-ws"\};/);
});

test("redirectSpec opens clones of cloned mods only", () => {
  const clones = { "new-menu": "new-menu-ws", "sheet-tabs": "sheet-tabs-ws" };
  assert.deepEqual(redirectSpec({ mod: "new-menu", kind: "popup" }, clones), { mod: "new-menu-ws", kind: "popup" });
  assert.deepEqual(redirectSpec({ mod: "worktree" }, clones), { mod: "worktree" });
  const layoutSpec = { layout: {} };
  assert.equal(redirectSpec(layoutSpec, clones), layoutSpec);
});

test("renameKey moves a cloned mod's own keys only", () => {
  const clones = { "new-menu": "new-menu-ws" };
  assert.equal(renameKey("new-menu.agents", clones), "new-menu-ws.agents");
  assert.equal(renameKey("workspace.panels", clones), "workspace.panels");
  assert.equal(renameKey("new-menu-other", clones), "new-menu-other");
});

// The contract with the snapshots in mods/: each clone imports the shim once per
// file that used "herdr", and opens or keeps nothing of the shipped mod by name
// that the shim does not redirect. The shim itself (from shared/) imports herdr.
test("snapshots import the shim, never herdr", () => {
  const here = dirname(fileURLToPath(import.meta.url));
  const { clones } = JSON.parse(readFileSync(join(here, "clones.json"), "utf8"));
  for (const clone of clones) {
    const { to } = clone;
    const dir = join(ROOT, "mods", to);
    const added = addedNames(clone);
    assert.ok(existsSync(join(dir, "main.js")), `${to}: run make sync-upstream`);
    for (const name of readdirSync(dir).filter((n) => n.endsWith(".js") && !added.includes(n))) {
      const src = readFileSync(join(dir, name), "utf8");
      assert.doesNotMatch(src, /from\s*["']herdr["']/, `${to}/${name} imports herdr`);
    }
    assert.ok(JSON.parse(readFileSync(join(dir, "mod.json"), "utf8")).cloned_from?.version, `${to}: no cloned_from`);
  }
});

test("rewrite refuses a shipped file named like a file the clone gets from shared/", () => {
  const clone = { from: "new-menu", to: "new-menu-ws" };
  assert.deepEqual(addedNames(clone), ["herdr.js", "clonekit.js", "clones.js", "catalog.js", "dialogs.js", "project.js", "contracts.js", "area.js", "navigation.js"]);
  const { errors } = rewrite(files({ "main.js": "", "dialogs.js": "" }), clone, addedNames(clone));
  assert.match(errors.join("\n"), /dialogs\.js has the name of a clone file/);
});

// A fork's merge: snapshot (base), fork (ours), Herdr's new version (theirs).
const tree = (o) => files(o);
const names = (m) => Object.fromEntries([...m].map(([k, v]) => [k, v.toString("utf8")]));

test("merge3 takes Herdr's changes to files the fork left alone and keeps the fork's own", () => {
  const base = tree({ "main.js": "a\n", "old.js": "x", "same.js": "s" });
  const ours = tree({ "main.js": "a\n", "old.js": "x", "same.js": "s", "wsmenu.js": "mine" });
  const theirs = tree({ "main.js": "A\n", "same.js": "s", "new.svg": "<svg/>" });
  const { files: out, conflicts } = merge3(base, ours, theirs, () => assert.fail("no file changed on both sides"));
  assert.deepEqual(conflicts, []);
  assert.deepEqual(names(out), { "main.js": "A\n", "new.svg": "<svg/>", "same.js": "s", "wsmenu.js": "mine" });
});

test("merge3 merges a file both sides changed in different places", () => {
  const base = tree({ "main.js": "1\n2\n3\n4\n5\n" });
  const ours = tree({ "main.js": "1\nfork\n3\n4\n5\n" });
  const theirs = tree({ "main.js": "1\n2\n3\n4\nherdr\n" });
  const { files: out, conflicts } = merge3(base, ours, theirs, gitMergeFile);
  assert.deepEqual(conflicts, []);
  assert.equal(out.get("main.js").toString(), "1\nfork\n3\n4\nherdr\n");
});

test("merge3 marks a conflict in the file and names it", () => {
  const base = tree({ "main.js": "1\n2\n3\n" });
  const ours = tree({ "main.js": "1\nfork\n3\n" });
  const theirs = tree({ "main.js": "1\nherdr\n3\n" });
  const { files: out, conflicts } = merge3(base, ours, theirs, gitMergeFile);
  assert.deepEqual(conflicts, ["main.js: 1 conflicting change, marked in the file"]);
  assert.match(out.get("main.js").toString(), /<<<<<<< fork\nfork\n\|\|\|\|\|\|\| snapshot|<<<<<<< fork\nfork\n=======\nherdr\n>>>>>>> upstream/);
});

test("merge3 keeps the fork's file when one side removed it and the other changed it", () => {
  const base = tree({ "a.js": "1", "b.js": "1" });
  const ours = tree({ "a.js": "fork" });
  const theirs = tree({ "b.js": "herdr" });
  const { files: out, conflicts } = merge3(base, ours, theirs, () => assert.fail("not a text merge"));
  assert.deepEqual(conflicts, ["a.js: removed upstream, changed here; kept the fork's", "b.js: changed upstream, removed here; kept the fork's"]);
  assert.deepEqual(names(out), { "a.js": "fork" });
});

test("the + menu offers tasks in a ws project and no worktrees anywhere", () => {
  const ids = (items) => items.map((i) => i.id);
  const ws = { project: "P", task: null, root: "/w/P", machine: null };
  assert.deepEqual(ids(placeItems({ ws })), ["space", "task-new", "task-open", "repos"]);
  assert.deepEqual(ids(placeItems({ ws: null })), ["space"]);
  assert.ok(placeItems({ ws }).every((i) => i.label.endsWith("…")));
});

test("menuHeight grows with its rows up to the cap", () => {
  assert.equal(menuHeight(3, 3), 74 + 6 * 31);
  assert.equal(menuHeight(0, 3), menuHeight(1, 3));
  assert.equal(menuHeight(40, 4), 491);
});
