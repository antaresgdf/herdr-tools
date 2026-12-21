// The dialog that logs in to a machine: the way it offers, and where the secret goes.
import "../../tools/fakes/hooks.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:net";
import { fake as herdr } from "../../tools/fakes/herdr.mjs";
import { API } from "./tools.js";
const { LogIn, keyFacts, likelyKey, loginStep, ways } = await import("./login.js");

const space = (id, machine = null, active = false) => ({ id, machine, active });
const argv = ["hc", "machine", "login", "box"];
const name = "Log in: box";

test("the terminal login opens in the shown space when it is on this computer", () => {
  assert.deepEqual(loginStep("box", [space("a"), space("b", null, true)], "/h"),
    ["tab.new", { space: "b", name, folder: "/h", argv }]);
});

test("with a space of the machine shown, the terminal login opens in a space on this computer", () => {
  assert.deepEqual(loginStep("box", [space("box/r", "box", true), space("a"), space("b")], "/h"),
    ["tab.new", { space: "a", name, folder: "/h", argv }]);
});

test("without a space on this computer, the terminal login makes one here", () => {
  assert.deepEqual(loginStep("box", [space("box/r", "box", true)], "/h"),
    ["space.new", { machine: "", name, folder: "/h", argv }]);
});

const key = (path, more = {}) => ({ path, type: "ED25519", comment: "", locked: false, agent: false, ...more });
const login = (more = {}) => ({ state: "login", user: "me", host: "box", methods: ["publickey", "password"], keys: [], keychain: true, ...more });

test("only what the server takes is offered", () => {
  assert.deepEqual(ways(login()).map((w) => w.id), ["key", "password"]);
  assert.deepEqual(ways(login({ methods: ["publickey"] })).map((w) => w.id), ["key"]);
  assert.deepEqual(ways(login({ methods: ["keyboard-interactive"] })).map((w) => w.id), ["password"]);
  assert.deepEqual(ways(login({ methods: ["gssapi-with-mic"] })), []);
});

test("the dialog starts with the key the server accepts, and never with one it refused", () => {
  const refused = key("/a", { server: "refused" }), unknown = key("/b"), accepted = key("/c", { server: "accepted", locked: true });
  assert.equal(likelyKey([refused, unknown, accepted]), accepted);
  assert.equal(likelyKey([refused, unknown]), unknown);
  assert.equal(likelyKey([refused]), null);
  assert.equal(keyFacts(accepted), "ED25519 · has a passphrase · the server accepts it");
});

// open runs the dialog over a herdr-tools that answers the check and takes the secrets.
async function open(t, check, answers = []) {
  const got = [], ran = [], tasks = [];
  const server = createServer((socket) => {
    let text = "";
    socket.on("data", (d) => {
      text += d;
      if (text.split("\n").length < 3) return;
      got.push(text);
      socket.end(JSON.stringify(answers[got.length - 1]) + "\n");
    });
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", () => r()));
  t.after(() => server.close());
  Object.assign(herdr, { props: { machine: "box", overlay: "7" }, closed: [], notes: [], shared: {}, ran: [], spaces: [space("a", null, true)] });
  herdr.exec = async (_cmd, args, options) => {
    const [tool, ...rest] = args.slice(2);
    const reply = (o) => ({ code: 0, stdout: JSON.stringify(o), stderr: "" });
    if (rest[0] === "version") return reply({ version: "x", api: API });
    ran.push([options.on ?? null, tool, ...rest]);
    if (rest[1] !== "-check") return reply({ port: /** @type {any} */ (server.address()).port, token: "TOKEN" });
    return typeof check === "string" ? { code: 1, stdout: "", stderr: `herdr-tools: ${check}\n` } : reply(check);
  };
  const cx = { notify() {}, spawn: (fn) => { tasks.push(fn(cx)); } };
  const done = async () => { while (tasks.length) await tasks.shift(); };
  const dialog = new LogIn({}, cx);
  await done();
  return { dialog, cx, done, got, ran };
}

test("keys that are enough connect the machine, and nothing is asked", async (t) => {
  const { ran } = await open(t, { state: "connected", methods: [], keys: [], keychain: true });
  assert.deepEqual(ran, [[null, "herdr-tools", "login", "-check", "box"]]);
  assert.deepEqual(herdr.closed, ["7"]);
  assert.equal(herdr.notes[0].title, "box is connected");
  assert.ok(herdr.shared["ws.login.at"], "the sidebar reads the machines again");
});

test("a locked key asks for its passphrase again when it is wrong, and the secret is in no argument or message", async (t) => {
  const { dialog, cx, done, got, ran } = await open(t, login({ keys: [key("/k", { locked: true, server: "accepted" })] }),
    [{ ok: false, error: "the passphrase is wrong" }, { ok: true }]);
  assert.equal(dialog.way, "key");
  assert.equal(/** @type {any} */ (dialog.input).masked, true);
  dialog.submit(cx); // nothing typed
  assert.equal(dialog.busy, "");
  dialog.input.set_value("wrong пароль");
  dialog.submit(cx);
  assert.equal(dialog.input.value(), "", "the field is empty at once");
  await done();
  assert.equal(dialog.error, "the passphrase is wrong");
  assert.deepEqual(herdr.closed, []);
  dialog.keep = true;
  dialog.input.set_value("right пароль");
  dialog.submit(cx);
  await done();
  assert.deepEqual(got, ["TOKEN\nwrong пароль\n", "TOKEN\nright пароль\n"]);
  assert.deepEqual(ran.slice(1), [
    [null, "herdr-tools", "login", "-key", "/k", "box"],
    [null, "herdr-tools", "login", "-key", "/k", "-keychain", "box"],
  ]);
  assert.deepEqual(herdr.closed, ["7"]);
  assert.doesNotMatch(JSON.stringify([herdr.shared, herdr.notes, ran]), /пароль/);
});

test("a key without a passphrase needs none", async (t) => {
  const { dialog, cx, done, got } = await open(t, login({ keys: [key("/k")] }), [{ ok: true }]);
  assert.equal(dialog.asks(), false);
  dialog.submit(cx);
  await done();
  assert.deepEqual(got, ["TOKEN\n\n"]);
  assert.deepEqual(herdr.closed, ["7"]);
});

test("without a key to use the dialog starts with the password; what was typed does not move to the other form", async (t) => {
  const { dialog, cx, done, got, ran } = await open(t, login({ keys: [key("/k", { server: "refused", locked: true })] }), [{ ok: true }]);
  assert.equal(dialog.way, "password");
  dialog.input.set_value("secret");
  dialog.choose("key");
  assert.equal(dialog.input.value(), "");
  dialog.choose("password");
  dialog.input.set_value("secret");
  dialog.submit(cx);
  await done();
  assert.deepEqual(ran.at(-1), [null, "herdr-tools", "login", "box"]);
  assert.deepEqual(got, ["TOKEN\nsecret\n"]);
});

test("a server whose own key is not known is logged in to in a terminal only", async (t) => {
  const { dialog, cx, ran } = await open(t, login({ state: "host_key", methods: [], why: "this computer does not know the server's key" }));
  dialog.way = "password";
  dialog.input.set_value("secret");
  dialog.submit(cx);
  assert.equal(ran.length, 1);
  dialog.terminal();
  assert.deepEqual(herdr.ran, [{ name: "tab.new", args: { space: "a", name, folder: "/Users/me", argv } }]);
  assert.deepEqual(herdr.closed, ["7"]);
});

test("a check that fails says why, and can run again", async (t) => {
  const { dialog, cx, done, ran } = await open(t, "no machine named box");
  assert.equal(dialog.error, "no machine named box");
  dialog.look(cx);
  await done();
  assert.equal(ran.length, 2);
});
