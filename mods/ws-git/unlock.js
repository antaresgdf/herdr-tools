// The dialog that asks for the passphrase of an SSH key of another machine:
// git there waited for that key (ws/internal/gitssh), whose agent asks on the
// machine's own screen. The passphrase goes to herdr-tools here through one
// connection on this computer (herdr-tools unlock), from there to ssh-add on
// the machine, and is kept nowhere: not in shared state, a file or a program's
// arguments.
//
// props: machine, key (a file there; "" for the keys ssh-add takes by itself),
// again: {dir, op} of the Repos panel's run to repeat once the key is unlocked, or null.
import { v_flex, h_flex, InputState } from "gpui-base";
import { div } from "gpui-kit";
import { connect } from "net";
import { props, openOverlay, closeOverlay, setShared, theme, checking } from "herdr";
import { tool } from "./env.js";
import { lastLine } from "./tools.js";
import { MODS } from "./contracts.js";
import { button, field, spinner, note } from "./ui.js";

// Shared: {machine, again, at}, a key was unlocked; a new `at` lets the panel repeat its run.
export const UNLOCKED = "ws-git.unlocked";

/** @param {{ machine: string, key: string, again?: { dir: string, op: string } | null }} of */
export function openUnlock({ machine, key, again = null }) {
  openOverlay({ mod: MODS.wsGit, kind: "dialog", width: 440, props: { view: "unlock", machine, key, again } });
}

// unlock gives the passphrase to herdr-tools here; rejects with why the key stays locked.
/** @param {string} machine @param {string} key @param {string} passphrase */
export const unlock = (machine, key, passphrase) => handOver(["unlock", "-on", machine, ...(key ? [key] : [])], passphrase);

// handOver runs a herdr-tools command that takes a secret through one connection here, gives it
// the secret and waits for the end; rejects with what failed.
/** @param {string[]} args @param {string} secret */
export async function handOver(args, secret) {
  const r = await tool("herdr-tools", args, { on: null, timeout: 20_000 });
  if (r.code !== 0) throw new Error(lastLine(r).replace(/^herdr-tools: /, ""));
  const { port, token } = JSON.parse(r.stdout);
  const socket = await connect("127.0.0.1", port);
  try {
    await socket.write(`${token}\n${secret}\n`);
    let answer = ""; // UTF-8 bytes as %XX: Herdr's JavaScript has no TextDecoder
    for (let bytes = await socket.read(); bytes; bytes = await socket.read()) {
      for (const b of bytes) answer += `%${b.toString(16).padStart(2, "0")}`;
    }
    if (!answer) throw new Error("herdr-tools ended without an answer");
    const { ok, error } = JSON.parse(decodeURIComponent(answer));
    if (!ok) throw new Error(error);
  } finally {
    socket.close();
  }
}

export class UnlockKey {
  constructor(handle) {
    const p = props() ?? {};
    this.handle = handle;
    this.machine = p.machine ?? "";
    this.key = p.key ?? "";
    this.again = p.again ?? null;
    this.busy = false;
    this.error = null;
    this.input = InputState.new({ value: "", placeholder: "Passphrase" });
    this.input.set_masked(true);
    this.input.on("change", (_e, cx) => cx.notify());
    this.input.on("submit", (_e, cx) => this.submit(cx));
    if (!checking()) this.input.focus();
  }

  close() {
    this.input.set_value("");
    closeOverlay(props().overlay);
  }

  submit(cx) {
    const passphrase = this.input.value();
    if (!passphrase || this.busy) return;
    this.busy = true;
    this.error = null;
    this.input.set_value(""); // it stays nowhere longer than the run needs it
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        await unlock(this.machine, this.key, passphrase);
        setShared(UNLOCKED, { machine: this.machine, again: this.again, at: Date.now() });
        this.close();
      } catch (e) {
        this.error = String(e?.message ?? e);
        this.input.focus();
      }
      this.busy = false;
      cx.notify();
    });
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    return v_flex().id("ws-unlock").track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key !== "escape") return;
        this.close();
        cx.stop_propagation();
      })
      .size_full().p(18).gap(8).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().text_size(15).font_semibold().child("Unlock the SSH key"))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .child(note(t, `git on ${this.machine} needs ${this.key || "its SSH key"}, which is locked. The passphrase goes to ssh-add there and is not stored.`))
      .child(field(t, "ws-unlock-passphrase", this.input, "Passphrase"))
      .when(Boolean(this.error), (el) => el.child(div().role("alert").child(note(t, this.error, t.blocked))))
      .child(div().flex_1())
      .child(h_flex().gap(8).items_center()
        .when(this.busy, (el) => el.child(spinner(t)).child(note(t, "Unlocking…", t.working)))
        .child(div().flex_1())
        .child(button(t, "ws-unlock-cancel", "Cancel", () => this.close()))
        .child(button(t, "ws-unlock-yes", this.again ? `Unlock and ${this.again.op}` : "Unlock", (_e, cx) => this.submit(cx),
          { kind: "primary", disabled: this.busy || !this.input.value() })));
  }
}
