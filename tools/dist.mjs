// Builds herdr-tools releases into dist/.
//
//   node tools/dist.mjs          for this computer's platform and those of the machines
//                                of hc machine ls (make install: herdr-tools update -on
//                                sends them the release in use here)
//   node tools/dist.mjs --all    darwin and linux, arm64 and amd64 (make dist)
//
// dist/ gets, per platform, the release archive herdr-tools-<version>-<os>-<arch>.tar.gz
// (one folder: release.json, bin/, lspd/, and on macOS git/ with bin/git that
// runs it), the packages herdr-tools installs on demand (language servers, the
// diagram renderer), and SHA256SUMS.
// The mods, the layout and the keys are not in it: Herdr's gallery brings
// them from the repository, and the mods install the release (shared/bootstrap.js).
// Downloads and LSP packages are cached in dist/.cache by what they are built
// from. Archives are reproducible (ws/cmd/herdr-pack): the same inputs give the same bytes.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, copyFileSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

export const ROOT = join(dirname(fileURLToPath(import.meta.url)), "..");
const DIST = join(ROOT, "dist");
const CACHE = join(DIST, ".cache");
const LSP_CACHE = join(CACHE, "lsp-v2"); // v2: reproducible archives
const PACK = join(CACHE, "bin", "herdr-pack");

export const PLATFORMS = [
  { os: "darwin", arch: "arm64" },
  { os: "darwin", arch: "amd64" },
  { os: "linux", arch: "arm64" },
  { os: "linux", arch: "amd64" },
];

// npm and Node name amd64 x64.
export const npmArch = (arch) => (arch === "amd64" ? "x64" : arch);

export function currentPlatform() {
  const os = { darwin: "darwin", linux: "linux" }[process.platform];
  const arch = { arm64: "arm64", x64: "amd64" }[process.arch];
  if (!os || !arch) throw new Error(`herdr-tools is not built for ${process.platform}/${process.arch}`);
  return { os, arch };
}

// platformOf maps `uname -sm` to a platform of PLATFORMS, as herdr-tools install -on does.
export function platformOf(uname) {
  const [system, machine] = uname.trim().split(/\s+/);
  const os = { Darwin: "darwin", Linux: "linux" }[system];
  const arch = { arm64: "arm64", aarch64: "arm64", x86_64: "amd64", amd64: "amd64" }[machine];
  if (!os || !arch) throw new Error(`herdr-tools is not built for ${uname.trim()}`);
  return { os, arch };
}

// machinePlatforms: this computer's platform, then those of the machines
// (hc machine ls, uname(name) asks one), once each. A machine that is not
// connected cannot say its platform: the build stops and names it.
export function machinePlatforms(here, machines, uname) {
  const out = [here];
  for (const m of machines.filter((m) => !m.temporary)) {
    if (m.state !== "connected") {
      throw new Error(`${m.name} is ${String(m.state).replace(/_/g, " ")}: connect it, or build every platform with make dist and install that with node tools/bootstrap.mjs dist`);
    }
    const p = platformOf(uname(m.name));
    if (!out.some((o) => o.os === p.os && o.arch === p.arch)) out.push(p);
  }
  return out;
}

// installPlatforms: the platforms make install builds (machinePlatforms, through hc).
function installPlatforms() {
  let listed;
  try {
    listed = execFileSync("hc", ["machine", "ls", "--json"], { encoding: "utf8" });
  } catch (err) {
    if (err.code === "ENOENT") return [currentPlatform()]; // no hc here: no machines either
    throw err;
  }
  const uname = (name) => execFileSync("hc", ["exec", "--on", name, "--", "uname", "-sm"], { encoding: "utf8" });
  return machinePlatforms(currentPlatform(), JSON.parse(listed).machines ?? [], uname);
}

const json = (path) => JSON.parse(readFileSync(path, "utf8"));
const sha256 = (path) => createHash("sha256").update(readFileSync(path)).digest("hex");
const hashOf = (...parts) => createHash("sha256").update(parts.join("\0")).digest("hex").slice(0, 16);

function run(cmd, args, options = {}) {
  execFileSync(cmd, args, { stdio: ["ignore", "inherit", "inherit"], ...options });
}

// The Herdr version the clones of its shipped mods were made from: one for all.
export function herdrVersions(root = ROOT) {
  const { clones } = json(join(root, "tools", "clones.json"));
  const versions = new Set(clones.map((c) => json(join(root, "mods", c.to, "mod.json")).cloned_from?.version));
  if (versions.has(undefined) || versions.size !== 1) {
    throw new Error(`the clones come from different or unknown Herdr versions: ${[...versions].join(", ")}; run make sync-upstream`);
  }
  return [...versions];
}

// A reproducible tar.gz of entries (relative to dir), written by herdr-pack.
function tarGz(dir, out, entries = ["."]) {
  mkdirSync(dirname(out), { recursive: true });
  rmSync(out, { force: true });
  run(PACK, ["-C", dir, "-o", out, ...entries]);
}

// download fetches url into dest once and refuses a file whose SHA-256 is not want.
export async function download(url, dest, want) {
  if (existsSync(dest) && sha256(dest) === want) return dest;
  mkdirSync(dirname(dest), { recursive: true });
  const res = await fetch(url);
  if (!res.ok) throw new Error(`GET ${url}: ${res.status}`);
  writeFileSync(dest, Buffer.from(await res.arrayBuffer()));
  const got = sha256(dest);
  if (got !== want) {
    rmSync(dest);
    throw new Error(`${url}: SHA-256 ${got}, tools/deps.json says ${want}`);
  }
  return dest;
}

function freshDir(dir) {
  rmSync(dir, { recursive: true, force: true });
  mkdirSync(dir, { recursive: true });
  return dir;
}

export function buildGo(version, { os, arch }, binDir) {
  // bin/git runs the git in git/: macOS only (see gitFor).
  const cmds = [["ws", "ws"], ["herdr-agents", "herdr-agents"], ["herdr-bots", "herdr-bots"], ["herdr-tools", "herdr-tools"], ...(os === "darwin" ? [["herdr-git", "git"]] : [])];
  for (const [cmd, out] of cmds) {
    run("go", ["build", "-trimpath", "-ldflags", `-s -w -X herdr-tools/ws/internal/version.Version=${version}`, "-o", join(binDir, out), `./cmd/${cmd}`], {
      cwd: join(ROOT, "ws"),
      env: { ...process.env, CGO_ENABLED: "0", GOOS: os, GOARCH: arch },
    });
  }
}

// keptGit says whether an entry of dugite-native's libexec/git-core stays:
// git's own programs and mergetools, not Git Credential Manager (.NET:
// its git-credential-manager*, assemblies, runtime libraries and locales).
export const keptGit = (name) => (name.startsWith("git") && !name.startsWith("git-credential-manager")) || name === "mergetools" || name === "scalar";

// gitFor puts dugite-native's git, without Git Credential Manager, into dir.
async function gitFor(deps, { os, arch }, dir) {
  const { url, version, files } = deps.git;
  const { file, sha256: want } = files[`${os}-${arch}`];
  const archive = await download(url.replace("{file}", file), join(CACHE, "downloads", file), want);
  const tmp = freshDir(join(CACHE, "tmp", `git-${os}-${arch}`));
  run("tar", ["-xzf", archive, "-C", tmp]);
  mkdirSync(dir, { recursive: true });
  for (const part of ["bin", "share"]) cpSync(join(tmp, part), join(dir, part), { recursive: true, verbatimSymlinks: true });
  const core = join(tmp, "libexec", "git-core");
  mkdirSync(join(dir, "libexec", "git-core"), { recursive: true });
  for (const name of readdirSync(core).filter(keptGit)) {
    cpSync(join(core, name), join(dir, "libexec", "git-core", name), { recursive: true, verbatimSymlinks: true });
  }
  writeFileSync(join(dir, "README"), `git ${version} for macOS from dugite-native (GitHub Desktop's portable build), unchanged,
without Git Credential Manager. git is GPL-2.0: its source is at
https://github.com/git/git/tree/v${version} and https://mirrors.edge.kernel.org/pub/software/scm/git/git-${version}.tar.xz,
the build's at ${url.replace("{file}", "")}.
`);
}

async function ripgrep(deps, { os, arch }, binDir) {
  const { url, files } = deps.ripgrep;
  const { file, sha256: want } = files[`${os}-${arch}`];
  const archive = await download(url.replace("{file}", file), join(CACHE, "downloads", file), want);
  const tmp = freshDir(join(CACHE, "tmp", `rg-${os}-${arch}`));
  run("tar", ["-xzf", archive, "-C", tmp]);
  copyFileSync(join(tmp, file.replace(/\.tar\.gz$/, ""), "rg"), join(binDir, "rg"));
  chmodSync(join(binDir, "rg"), 0o755);
}

// arMember returns one member of an ar archive (a .deb is one) by name prefix.
export function arMember(buf, prefix) {
  if (buf.subarray(0, 8).toString("latin1") !== "!<arch>\n") throw new Error("not an ar archive");
  for (let at = 8; at + 60 <= buf.length;) {
    const name = buf.subarray(at, at + 16).toString("latin1").trim().replace(/\/$/, "");
    const size = Number(buf.subarray(at + 48, at + 58).toString("latin1").trim());
    const data = buf.subarray(at + 60, at + 60 + size);
    if (name.startsWith(prefix)) return { name, data };
    at += 60 + size + (size % 2);
  }
  throw new Error(`no ${prefix}* in the ar archive`);
}

// libatomic puts Debian's libatomic.so.1 into dir: Node's Linux build needs it.
async function libatomic(deps, plat, dir) {
  const { url, files } = deps.libatomic;
  const { file, sha256: want } = files[`${plat.os}-${plat.arch}`];
  const deb = await download(url.replace("{file}", file), join(CACHE, "downloads", file), want);
  const data = arMember(readFileSync(deb), "data.tar");
  const tmp = freshDir(join(CACHE, "tmp", `libatomic-${plat.arch}`));
  writeFileSync(join(tmp, data.name), data.data);
  run("tar", ["-xf", join(tmp, data.name), "-C", tmp]);
  const found = execFileSync("find", [tmp, "-name", "libatomic.so.1*", "-type", "f"], { encoding: "utf8" }).trim().split("\n")[0];
  if (!found) throw new Error(`${file} has no libatomic.so.1`);
  mkdirSync(dir, { recursive: true });
  copyFileSync(found, join(dir, "libatomic.so.1"));
}

// The daemon with its runtime dependencies (pure JavaScript: one build for every platform).
function lspd() {
  const src = join(ROOT, "lspd");
  const key = hashOf(...["package.json", "package-lock.json"].map((f) => readFileSync(join(src, f), "utf8")),
    ...readdirSync(join(src, "src")).sort().map((f) => readFileSync(join(src, "src", f), "utf8")));
  const out = join(CACHE, "lspd", key, "lspd");
  if (existsSync(join(out, "node_modules"))) return out;
  freshDir(out);
  cpSync(join(src, "src"), join(out, "src"), { recursive: true });
  for (const f of ["package.json", "package-lock.json"]) copyFileSync(join(src, f), join(out, f));
  run("npm", ["ci", "--omit=dev", "--ignore-scripts", "--no-audit", "--no-fund"], { cwd: out });
  return out;
}

// An LSP package archive, built once per input and kept in the cache.
async function lspPackage(name, spec, plat, deps) {
  const suffix = spec.platform ? `-${plat.os}-${plat.arch}` : "";
  if (name === "node") {
    const { version, url, files } = deps.node;
    const { file, sha256: want } = files[`${plat.os}-${plat.arch}`];
    const id = `node-${version}`;
    const out = join(LSP_CACHE, `herdr-tools-lsp-${id}${suffix}.tar.gz`);
    if (!existsSync(out)) {
      const archive = await download(url.replace("{file}", file), join(CACHE, "downloads", file), want);
      const tmp = freshDir(join(CACHE, "tmp", `node-${plat.os}-${plat.arch}`));
      run("tar", ["-xzf", archive, "-C", tmp]);
      const top = join(tmp, file.replace(/\.tar\.gz$/, ""));
      const pkg = freshDir(join(CACHE, "tmp", `node-pkg-${plat.os}-${plat.arch}`));
      mkdirSync(join(pkg, "bin"));
      copyFileSync(join(top, "bin", "node"), join(pkg, "bin", "node"));
      chmodSync(join(pkg, "bin", "node"), 0o755);
      copyFileSync(join(top, "LICENSE"), join(pkg, "LICENSE"));
      if (plat.os === "linux") await libatomic(deps, plat, join(pkg, "lib"));
      tarGz(pkg, out);
    }
    return { id, file: basename(out), path: out };
  }
  if (spec.download) {
    const { version, url, files } = deps[spec.download];
    const { file, sha256: want } = files[`${plat.os}-${plat.arch}`];
    const id = `${name}-${version}`;
    const out = join(LSP_CACHE, `herdr-tools-lsp-${id}${suffix}.tar.gz`);
    // The pinned archive is in the key: a new pin of the same version builds anew.
    const stamp = `${out}.key`, key = hashOf(file, want);
    if (!existsSync(out) || !existsSync(stamp) || readFileSync(stamp, "utf8") !== key) {
      const archive = await download(url.replace("{file}", file), join(CACHE, "downloads", file), want);
      const tmp = freshDir(join(CACHE, "tmp", `${id}-${plat.os}-${plat.arch}`));
      run("tar", ["-xJf", archive, "-C", tmp]);
      // The archive's top folder: the program, its licenses and notices.
      tarGz(join(tmp, file.replace(/\.tar\.xz$/, "")), out);
      writeFileSync(stamp, key);
    }
    return { id, file: basename(out), path: out };
  }
  if (spec.go) {
    const version = spec.go.split("@")[1];
    const id = `${name}-${version}`;
    const out = join(LSP_CACHE, `herdr-tools-lsp-${id}${suffix}.tar.gz`);
    if (!existsSync(out)) {
      const gopath = join(CACHE, "gopath");
      run("go", ["install", spec.go], { env: { ...process.env, GOPATH: gopath, GOBIN: "", CGO_ENABLED: "0", GOOS: plat.os, GOARCH: plat.arch, GOFLAGS: "-trimpath" } });
      const native = currentPlatform();
      const built = native.os === plat.os && native.arch === plat.arch ? join(gopath, "bin", name) : join(gopath, "bin", `${plat.os}_${plat.arch}`, name);
      const pkg = freshDir(join(CACHE, "tmp", `${id}-${plat.os}-${plat.arch}`));
      copyFileSync(built, join(pkg, name));
      chmodSync(join(pkg, name), 0o755);
      tarGz(pkg, out);
    }
    return { id, file: basename(out), path: out };
  }
  const dir = join(ROOT, "lspd", "packages", name);
  const manifest = json(join(dir, "package.json"));
  const version = manifest.dependencies[name] ?? Object.values(manifest.dependencies)[0];
  const id = `${name}-${version}`;
  const lock = readFileSync(join(dir, "package-lock.json"), "utf8");
  const key = hashOf(lock, JSON.stringify(spec), suffix);
  const out = join(LSP_CACHE, `herdr-tools-lsp-${id}${suffix}.tar.gz`);
  const stamp = `${out}.key`;
  if (!existsSync(out) || !existsSync(stamp) || readFileSync(stamp, "utf8") !== key) {
    const pkg = freshDir(join(CACHE, "tmp", `${id}${suffix}`));
    for (const f of ["package.json", "package-lock.json"]) copyFileSync(join(dir, f), join(pkg, f));
    const platformArgs = spec.platform ? ["--os", plat.os, "--cpu", npmArch(plat.arch)] : [];
    run("npm", ["ci", "--omit=dev", "--ignore-scripts", "--no-audit", "--no-fund", ...platformArgs], { cwd: pkg });
    for (const [file, target] of Object.entries(spec.files ?? {})) {
      const path = target.replace("{os}", plat.os).replace("{arch}", npmArch(plat.arch));
      if (!existsSync(join(pkg, path))) throw new Error(`${name}: ${path} is not in the package for ${plat.os}/${plat.arch}`);
      symlinkSync(path, join(pkg, file));
    }
    tarGz(pkg, out);
    writeFileSync(stamp, key);
  }
  return { id, file: basename(out), path: out };
}

// packageEntry is a package in release.json. The SHA-256 is in the id: a package
// rebuilt with the same version but a new lock file installs anew. A standalone
// package (the diagram renderer) installs without the Node runtime.
export const packageEntry = (id, file, sum, { standalone = false } = {}) =>
  ({ id: `${id}-${sum.slice(0, 12)}`, file, sha256: sum, ...(standalone ? { standalone } : {}) });

async function build(platforms) {
  const version = readFileSync(join(ROOT, "VERSION"), "utf8").trim();
  const deps = json(join(ROOT, "tools", "deps.json"));
  const { packages } = json(join(ROOT, "lspd", "packages.json"));
  const herdr = herdrVersions(); // refuses clones of different Herdr versions
  const api = Number(/const API = (\d+)/.exec(readFileSync(join(ROOT, "ws", "internal", "version", "version.go"), "utf8"))[1]);
  mkdirSync(DIST, { recursive: true });
  for (const name of readdirSync(DIST)) if (name !== ".cache") rmSync(join(DIST, name), { recursive: true, force: true });
  run("go", ["build", "-trimpath", "-o", PACK, "./cmd/herdr-pack"], { cwd: join(ROOT, "ws") });
  const daemon = lspd();

  for (const plat of platforms) {
    console.log(`== ${plat.os}/${plat.arch}`);
    const lsp = { node: "node", packages: {} };
    for (const [name, spec] of [["node", { platform: true }], ...Object.entries(packages)]) {
      const pkg = await lspPackage(name, spec, plat, deps);
      lsp.packages[name] = packageEntry(pkg.id, pkg.file, sha256(pkg.path), { standalone: Boolean(spec.standalone) });
      if (!existsSync(join(DIST, pkg.file))) copyFileSync(pkg.path, join(DIST, pkg.file));
    }
    const top = `herdr-tools-${version}-${plat.os}-${plat.arch}`;
    const stage = freshDir(join(CACHE, "stage", top));
    const bin = join(stage, "bin");
    mkdirSync(bin);
    buildGo(version, plat, bin);
    await ripgrep(deps, plat, bin);
    cpSync(daemon, join(stage, "lspd"), { recursive: true });
    if (plat.os === "darwin") await gitFor(deps, plat, join(stage, "git"));
    const release = { version, os: plat.os, arch: plat.arch, api, lsp };
    writeFileSync(join(stage, "release.json"), `${JSON.stringify(release, null, 2)}\n`);
    tarGz(dirname(stage), join(DIST, `${top}.tar.gz`), [top]);
  }

  const archives = readdirSync(DIST).filter((n) => n.endsWith(".tar.gz")).sort();
  writeFileSync(join(DIST, "SHA256SUMS"), archives.map((n) => `${sha256(join(DIST, n))}  ${n}\n`).join(""));
  console.log(`dist: ${archives.length} archives for herdr-tools ${version} (Herdr ${herdr.join(", ")})`);
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  const all = process.argv.includes("--all");
  Promise.resolve().then(() => build(all ? PLATFORMS : installPlatforms())).catch((err) => {
    console.error(`dist: ${err.message}`);
    process.exit(1);
  });
}
