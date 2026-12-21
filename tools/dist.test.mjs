import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { arMember, buildGo, currentPlatform, herdrVersions, keptGit, machinePlatforms, npmArch, packageEntry, platformOf, PLATFORMS } from "./dist.mjs";
import { API } from "../shared/tools.js";

test("the release builds herdr-bots with the mods' API and the release version", (t) => {
  const bin = mkdtempSync(join(tmpdir(), "herdr-bin-"));
  t.after(() => rmSync(bin, { recursive: true, force: true }));
  buildGo("9.8.7", currentPlatform(), bin);
  const info = execFileSync(join(bin, "herdr-bots"), ["version"], { encoding: "utf8", env: { HOME: bin } });
  assert.deepEqual(JSON.parse(info), { version: "9.8.7", api: API });
  assert.equal(API, 17);
});

test("the macOS git keeps git's programs and drops Git Credential Manager", () => {
  for (const name of ["git", "git-remote-https", "git-lfs", "git-credential-store", "mergetools", "scalar"]) assert.ok(keptGit(name), name);
  for (const name of ["git-credential-manager", "git-credential-manager.dll", "Avalonia.Base.dll", "libcoreclr.dylib", "createdump", "de", "NOTICE", "uninstall.sh"]) {
    assert.ok(!keptGit(name), name);
  }
});

test("releases are built for darwin and linux, arm64 and amd64, with npm's names", () => {
  assert.deepEqual(PLATFORMS.map((p) => `${p.os}/${p.arch}`), ["darwin/arm64", "darwin/amd64", "linux/arm64", "linux/amd64"]);
  assert.equal(npmArch("amd64"), "x64");
  assert.equal(npmArch("arm64"), "arm64");
});

function repo(versions) {
  const root = mkdtempSync(join(tmpdir(), "herdr-dist-"));
  mkdirSync(join(root, "tools"));
  const clones = versions.map((v, i) => ({ from: `m${i}`, to: `m${i}-ws` }));
  writeFileSync(join(root, "tools", "clones.json"), JSON.stringify({ clones }));
  versions.forEach((v, i) => {
    mkdirSync(join(root, "mods", `m${i}-ws`), { recursive: true });
    writeFileSync(join(root, "mods", `m${i}-ws`, "mod.json"), JSON.stringify(v ? { cloned_from: { version: v } } : {}));
  });
  return root;
}

test("a release is made for the one Herdr version its clones come from", () => {
  assert.deepEqual(herdrVersions(repo(["0.1.21", "0.1.21"])), ["0.1.21"]);
  assert.throws(() => herdrVersions(repo(["0.1.21", "0.1.22"])), /different or unknown/);
  assert.throws(() => herdrVersions(repo(["0.1.21", null])), /different or unknown/);
});

test("the clones in this repo come from one Herdr version", () => {
  assert.equal(herdrVersions().length, 1);
});

test("download refuses a file whose SHA-256 is not the pinned one, and keeps none of it", async () => {
  const { createServer } = await import("node:http");
  const { createHash } = await import("node:crypto");
  const { existsSync, readFileSync } = await import("node:fs");
  const { download } = await import("./dist.mjs");
  const server = createServer((_req, res) => res.end("payload"));
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const url = `http://127.0.0.1:${server.address().port}/f`;
    const dest = join(mkdtempSync(join(tmpdir(), "herdr-dl-")), "f");
    await assert.rejects(download(url, dest, "0".repeat(64)), /SHA-256/);
    assert.ok(!existsSync(dest));
    const good = createHash("sha256").update("payload").digest("hex");
    await download(url, dest, good);
    assert.equal(readFileSync(dest, "utf8"), "payload");
  } finally {
    server.close();
  }
});

test("an LSP package's id carries its SHA-256, so a rebuild of the same version installs anew", () => {
  const a = packageEntry("typescript-7.0.2", "f.tar.gz", "a".repeat(64));
  const b = packageEntry("typescript-7.0.2", "f.tar.gz", "b".repeat(64));
  assert.equal(a.id, `typescript-7.0.2-${"a".repeat(12)}`);
  assert.notEqual(a.id, b.id);
  assert.equal(a.sha256, "a".repeat(64));
});

test("a standalone package says so in release.json; others carry no flag", () => {
  assert.equal(packageEntry("merman-0.12.3", "f.tar.gz", "a".repeat(64), { standalone: true }).standalone, true);
  assert.ok(!("standalone" in packageEntry("gopls-v0.24.0", "f.tar.gz", "a".repeat(64))));
});

test("a downloaded package is pinned in deps.json for every platform it is built for", () => {
  const { packages } = JSON.parse(readFileSync(new URL("../lspd/packages.json", import.meta.url), "utf8"));
  const deps = JSON.parse(readFileSync(new URL("./deps.json", import.meta.url), "utf8"));
  const downloads = Object.values(packages).filter((spec) => spec.download);
  assert.ok(downloads.length > 0);
  for (const spec of downloads) {
    const dep = deps[spec.download];
    assert.ok(dep?.version && dep.url.includes("{file}"), `${spec.download}: version and url`);
    for (const { os, arch } of PLATFORMS) {
      const pin = dep.files[`${os}-${arch}`];
      assert.ok(pin?.file.endsWith(".tar.xz") && /^[0-9a-f]{64}$/.test(pin.sha256), `${spec.download} ${os}-${arch}`);
    }
  }
});

test("the code mod's diagram cache names the merman version deps.json pins", async () => {
  const { RENDERER } = await import("../mods/code/lib/diagrams.js");
  const deps = JSON.parse(readFileSync(new URL("./deps.json", import.meta.url), "utf8"));
  assert.ok(RENDERER.startsWith(`merman-${deps.merman.version}+`), RENDERER);
});

test("arMember finds a member of an ar archive, as a .deb is", () => {
  const member = (name, data) => {
    const head = Buffer.alloc(60, " ");
    head.write(name.padEnd(16), 0, "latin1");
    head.write(String(data.length).padEnd(10), 48, "latin1");
    head.write("`\n", 58, "latin1");
    return Buffer.concat([head, Buffer.from(data), Buffer.from(data.length % 2 ? "\n" : "")]);
  };
  const ar = Buffer.concat([Buffer.from("!<arch>\n"), member("debian-binary", "2.0\n"), member("control.tar.xz", "abc"), member("data.tar.xz", "payload")]);
  const found = arMember(ar, "data.tar");
  assert.equal(found.name, "data.tar.xz");
  assert.equal(found.data.toString(), "payload");
  assert.throws(() => arMember(ar, "nope"), /no nope/);
  assert.throws(() => arMember(Buffer.from("not ar"), "x"), /not an ar archive/);
});

test("make install builds this computer's platform and those of the machines of hc machine ls", () => {
  const here = { os: "darwin", arch: "arm64" };
  const unames = { box: "Linux x86_64\n", pi: "Linux aarch64\n", twin: "Linux x86_64\n", mac: "Darwin arm64\n" };
  const asked = [];
  const uname = (name) => { asked.push(name); return unames[name]; };
  const machines = ["box", "pi", "twin", "mac"].map((name) => ({ name, state: "connected" }));
  assert.deepEqual(machinePlatforms(here, [...machines, { name: "tmp", state: "asleep", temporary: true }], uname),
    [here, { os: "linux", arch: "amd64" }, { os: "linux", arch: "arm64" }]);
  assert.deepEqual(asked, ["box", "pi", "twin", "mac"], "a temporary machine is not asked");
  assert.throws(() => machinePlatforms(here, [{ name: "box", state: "needs_login" }], uname),
    /box is needs login: connect it, or build every platform with make dist/);
  assert.throws(() => platformOf("FreeBSD amd64"), /not built for FreeBSD amd64/);
});
