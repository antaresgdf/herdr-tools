import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import "../../tools/fakes/hooks.mjs";
import { fake } from "../../tools/fakes/herdr.mjs";

const { pasteImage, previewImage } = await import("./clipboard.js");
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "base64");

function setup(t, platform) {
  const dir = mkdtempSync(join(tmpdir(), "image paste '"));
  t.after(() => rmSync(dir, { recursive: true }));
  fake.window = { platform };
  fake.appHome = dir;
  const env = { PATH: dir + ":/usr/bin:/bin", HOME: dir };
  fake.exec = (cmd, args, options) => {
    assert.ok(!options.on);
    const { status, stdout, stderr, error } = spawnSync(cmd, args, { env, encoding: "utf8", timeout: options.timeout });
    assert.ifError(error);
    return { code: status, stdout, stderr };
  };
  return { dir, env, shots: join(dir, "data/herdr-bots/clipboard") };
}

test("a chat preview is a private copy of a regular image file", async t => {
  const { dir } = setup(t, "macos");
  const source = join(dir, "a '$(date).png"), link = join(dir, "link.png");
  writeFileSync(source, png);
  symlinkSync(source, link);
  const { path, preview } = await previewImage(source);
  assert.equal(path, join(dir, preview));
  assert.match(preview, /^data\/herdr-bots\/previews\/image-\w+\.png$/);
  assert.equal(statSync(path).mode & 0o777, 0o600);
  assert.deepEqual(readFileSync(path), png);
  rmSync(path);
  assert.deepEqual(readFileSync(source), png);
  assert.equal(await previewImage(link), null);
  writeFileSync(source, "broken");
  assert.equal(await previewImage(source), null);
  assert.deepEqual(readdirSync(join(dir, "data/herdr-bots/previews")), []);
});

test("Wayland and X11 read the image target into private, distinct files", async t => {
  const { dir, env } = setup(t, "linux");
  writeFileSync(join(dir, "source"), png);
  for (const [tool, types, read] of [["wl-paste", "--list-types", "--no-newline --type image/png"],
    ["xclip", "-selection clipboard -o -t TARGETS", "-selection clipboard -o -t image/png"]]) {
    writeFileSync(join(dir, tool), `#!/bin/sh
case "$*" in
  "${types}") printf 'text/html\\nimage/png\\n' ;;
  "${read}") cat "$HOME/source" ;;
  *) exit 1 ;;
esac`, { mode: 0o700 });
  }
  env.WAYLAND_DISPLAY = "wayland-test";
  const a = await pasteImage();
  delete env.WAYLAND_DISPLAY;
  const b = await pasteImage();
  assert.notEqual(a.path, b.path);
  for (const { path, preview } of [a, b]) {
    assert.equal(join(dir, preview), path);
    assert.match(path, /\.png$/);
    assert.deepEqual(readFileSync(path), png);
    assert.equal(statSync(path).mode & 0o777, 0o600);
  }
});

test("JPEG, GIF and WebP keep their bytes and file extensions", async t => {
  const { dir } = setup(t, "linux");
  writeFileSync(join(dir, "xclip"), `#!/bin/sh
if [ "$5" = TARGETS ]; then cat "$HOME/types"; else cat "$HOME/source"; fi`, { mode: 0o700 });
  for (const [mime, ext, header] of [["jpeg", "jpg", "ffd8ffe0"], ["gif", "gif", "474946383961"], ["webp", "webp", "524946460c00000057454250"]]) {
    const bytes = Buffer.from(header, "hex");
    writeFileSync(join(dir, "types"), "image/" + mime);
    writeFileSync(join(dir, "source"), bytes);
    const { path } = await pasteImage();
    assert.ok(path.endsWith("." + ext));
    assert.deepEqual(readFileSync(path), bytes);
  }
});

test("an unsupported, broken or interrupted clipboard leaves no partial file", async t => {
  const { dir, env, shots } = setup(t, "linux");
  env.WAYLAND_DISPLAY = "wayland-test";
  writeFileSync(join(dir, "source"), png);
  for (const [type, body, message] of [
    ["text/uri-list", "exit 1", /No supported image/],
    ["image/png", "echo broken", /Invalid clipboard/],
    ["image/png", 'cat "$HOME/source"; echo interrupted >&2; exit 1', /interrupted/],
  ]) {
    writeFileSync(join(dir, "wl-paste"), `#!/bin/sh
if [ "$1" = --list-types ]; then echo ${type}; else ${body}; fi`, { mode: 0o700 });
    await assert.rejects(pasteImage(), message);
    assert.deepEqual(readdirSync(shots), []);
  }
});

test("a clipboard stream stops at 50 MiB plus one byte", async t => {
  const { dir, shots } = setup(t, "linux");
  writeFileSync(join(dir, "xclip"), `#!/bin/sh
if [ "$5" = TARGETS ]; then echo image/png; else head -c 67108864 /dev/zero; fi`, { mode: 0o700 });
  writeFileSync(join(dir, "wc"), `#!/bin/sh
/usr/bin/wc "$@" | tee "$HOME/size"`, { mode: 0o700 });
  await assert.rejects(pasteImage(), /50 MiB/);
  assert.equal(Number(readFileSync(join(dir, "size"), "utf8")), 50 * 1024 * 1024 + 1);
  assert.deepEqual(readdirSync(shots), []);
});

test("macOS preserves PNG bytes and converts TIFF on a private pasteboard item", { skip: process.platform !== "darwin" }, async t => {
  setup(t, "macos");
  const run = fake.exec;
  for (const type of ["png", "tiff"]) {
    fake.exec = (cmd, args, options) => {
      const script = args.at(-1);
      assert.match(script, /\$\.NSPasteboard\.generalPasteboard;/);
      args[args.length - 1] = script.replace("$.NSPasteboard.generalPasteboard;", `$.NSPasteboardItem.alloc.init;
        const png = $.NSData.alloc.initWithBase64EncodedStringOptions("${png.toString("base64")}", 0);
        board.setDataForType(${type === "png" ? "png" : "$.NSBitmapImageRep.imageRepWithData(png).TIFFRepresentation"}, "public.${type}");`);
      assert.doesNotMatch(args.at(-1), /generalPasteboard/);
      return run(cmd, args, options);
    };
    const { path } = await pasteImage();
    const bytes = readFileSync(path);
    assert.match(path, /\.png$/);
    assert.deepEqual(type === "png" ? bytes : bytes.subarray(0, 8), type === "png" ? png : png.subarray(0, 8));
  }
});
