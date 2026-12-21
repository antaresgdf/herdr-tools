// The dialog that logs in to a machine again, opened from the sidebar. It first lets hc connect
// with the keys this computer has (herdr-tools login -check): when they are enough it is done and
// asks nothing. Otherwise it offers what the server takes, a key or a password. The passphrase or
// password goes to herdr-tools as in unlock.js and is kept nowhere, except in the macOS Keychain
// when the person says so. What a form cannot answer, such as the server's own new key or a code,
// goes to `hc machine login` in a terminal.
//
// props: machine, a name of `hc machine ls`.
import { v_flex, h_flex, InputState } from "gpui-base";
import { div } from "gpui-kit";
import { props, closeOverlay, setShared, theme, checking, home, spaces, run, notify, pickFiles } from "herdr";
import { tool } from "./env.js";
import { lastLine } from "./tools.js";
import { KEYS } from "./contracts.js";
import { handOver } from "./unlock.js";
import { button, checkbox, field, spinner, note, tabs } from "./ui.js";

/**
 * A key file here; `server` is what the server said of it, "accepted" or "refused".
 * @typedef {{ path: string, type?: string, comment?: string, locked: boolean, agent: boolean, server?: string, picked?: boolean }} Key
 * @typedef {{ state: string, why?: string, user?: string, host?: string, methods: string[], keys: Key[], keychain: boolean }} Check
 */

/**
 * The Herdr command that opens `hc machine login` in a terminal of this computer, as the machine's
 * own spaces are away: a tab of the shown space when it is here, else of the first one here, else a
 * new space. The folder is always given: by default Herdr takes the focused terminal's, which may
 * be on the machine that is away.
 * @param {string} machine
 * @param {{ id: string, machine: string | null, active: boolean }[]} spaces
 * @param {string} folder a folder on this computer
 * @returns {[string, Record<string, unknown>]}
 */
export function loginStep(machine, spaces, folder) {
  const here = spaces.filter((s) => !s.machine);
  const space = here.find((s) => s.active) ?? here[0];
  const argv = ["hc", "machine", "login", machine];
  const name = `Log in: ${machine}`;
  return space
    ? ["tab.new", { space: space.id, name, folder, argv }]
    : ["space.new", { machine: "", name, folder, argv }];
}

// The ways a form can log in with, of those the server takes.
/** @param {Check} check */
export function ways({ methods }) {
  return [
    ...(methods.includes("publickey") ? [{ id: "key", label: "SSH key" }] : []),
    ...(methods.includes("password") || methods.includes("keyboard-interactive") ? [{ id: "password", label: "Password" }] : []),
  ];
}

// The key to start with: one the server accepts, else the first it has not refused.
/** @param {Key[]} keys */
export const likelyKey = (keys) => keys.find((k) => k.server === "accepted") ?? keys.find((k) => k.server !== "refused") ?? null;

/** @param {Key} key */
export function keyFacts(key) {
  if (key.picked) return "";
  return [
    key.type,
    key.comment,
    key.locked ? "has a passphrase" : "",
    key.agent ? "in the SSH agent" : "",
    key.server === "accepted" ? "the server accepts it" : key.server === "refused" ? "the server refused it" : "",
  ].filter(Boolean).join(" · ");
}

export class LogIn {
  constructor(handle, cx) {
    this.handle = handle;
    this.machine = props()?.machine ?? "";
    /** @type {Check | null} */
    this.check = null;
    /** @type {Key[]} */
    this.keys = [];
    /** @type {Key | null} */
    this.key = null;
    this.way = "key";
    this.keep = false; // the passphrase in the Keychain
    this.busy = ""; // what runs now, in words
    this.error = null;
    this.closed = false;
    this.input = InputState.new({ value: "" });
    this.input.set_masked(true);
    this.input.on("change", (_e, cx) => cx.notify());
    this.input.on("submit", (_e, cx) => this.submit(cx));
    if (!checking()) this.look(cx);
  }

  // close by the person or after the login; a run that still goes must not act on it later.
  close() {
    this.closed = true;
    this.input.set_value("");
    closeOverlay(props().overlay);
  }

  connected() {
    setShared(KEYS.loggedIn, Date.now());
    notify({ title: `${this.machine} is connected`, level: "info" });
    if (!this.closed) this.close();
  }

  look(cx) {
    if (this.busy) return;
    this.busy = "Trying the keys of this computer…";
    this.error = null;
    this.check = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await tool("herdr-tools", ["login", "-check", this.machine], { on: null, timeout: 60_000 });
        if (r.code !== 0) throw new Error(lastLine(r).replace(/^herdr-tools: /, ""));
        this.found(JSON.parse(r.stdout));
      } catch (e) {
        this.error = String(e?.message ?? e);
      }
      this.busy = "";
      cx.notify();
    });
  }

  /** @param {Check} check */
  found(check) {
    if (check.state === "connected") return this.connected();
    this.check = check;
    this.keys = check.keys;
    this.key = likelyKey(check.keys);
    const offered = ways(check);
    this.way = (this.key ? offered[0] : offered.at(-1))?.id ?? "";
    if (this.asks() && !this.closed) this.input.focus();
  }

  // Whether the form shown needs a secret, and whether it can go without one.
  asks() {
    return this.way === "password" || (this.way === "key" && Boolean(this.key?.locked || this.key?.picked));
  }

  ready() {
    if (this.busy || this.check?.state !== "login") return false;
    if (this.way === "password") return Boolean(this.input.value());
    return this.way === "key" && Boolean(this.key) && (!this.key.locked || Boolean(this.input.value()));
  }

  choose(way) {
    this.way = way;
    this.reset();
  }

  /** @param {Key} key */
  take(key) {
    this.key = key;
    this.reset();
  }

  // What was typed belongs to the other key or form.
  reset() {
    this.error = null;
    this.input.set_value("");
    if (this.asks()) this.input.focus();
  }

  pick(cx) {
    cx.spawn(async (cx) => {
      try {
        const path = (await pickFiles({ prompt: "Use this key" }))?.[0];
        if (!path) return;
        let key = this.keys.find((k) => k.path === path);
        if (!key) {
          key = { path, locked: false, agent: false, picked: true };
          this.keys = [...this.keys, key];
        }
        this.take(key);
      } catch (e) {
        this.error = String(e?.message ?? e);
      }
      cx.notify();
    });
  }

  submit(cx) {
    if (!this.ready()) return;
    const secret = this.asks() ? this.input.value() : "";
    const args = this.way === "key"
      ? ["login", "-key", this.key.path, ...(this.keep && secret ? ["-keychain"] : []), this.machine]
      : ["login", this.machine];
    this.busy = "Logging in…";
    this.error = null;
    this.input.set_value(""); // it stays nowhere longer than the run needs it
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        await handOver(args, secret);
        this.connected();
      } catch (e) {
        this.error = String(e?.message ?? e);
        if (!this.closed && this.asks()) this.input.focus();
      }
      this.busy = "";
      cx.notify();
    });
  }

  terminal() {
    run(...loginStep(this.machine, spaces(), home()));
    this.close();
  }

  keyForm(t) {
    const tilde = (path) => path.startsWith(`${home()}/`) ? `~${path.slice(home().length)}` : path;
    const rows = this.keys.map((key, i) => {
      const on = key === this.key, facts = keyFacts(key);
      return h_flex().id(`login-key-${i}`).px(8).py(5).gap(8).items_center().rounded(6).flex_none()
        .role("radio_button").aria_selected(on).accessibility_label([tilde(key.path), facts].filter(Boolean).join(", "))
        .when(on, (el) => el.bg(t.selected))
        .cursor_pointer().hover((s) => s.bg(on ? t.selected : t.hover))
        .on_click((_e, cx) => { if (!on && !this.busy) this.take(key); cx.notify(); })
        .child(h_flex().size(14).flex_none().items_center().justify_center().rounded(7).border_1().border_color(on ? t.accent : t.input)
          .when(on, (el) => el.child(div().size(6).rounded(3).bg(t.accent))))
        .child(v_flex().flex_1().min_w(0)
          .child(div().truncate().text_size(12).text_color(t.foreground).child(tilde(key.path)))
          .when(Boolean(facts), (el) => el.child(div().truncate().text_size(11).text_color(key.server === "accepted" ? t.ansi2 : t.dim).child(facts))));
    });
    return v_flex().gap(8)
      .when(!rows.length, (el) => el.child(note(t, "No SSH key in ~/.ssh.")))
      .when(rows.length > 0, (el) => el.child(v_flex().id("login-keys").role("radio_group").accessibility_label("SSH key")
        .max_h(190).overflow_y_scroll().gap(2).children(rows)))
      .child(h_flex().child(button(t, "login-pick", "Choose a file…", (_e, cx) => this.pick(cx), { disabled: Boolean(this.busy) })))
      .when(this.asks(), (el) => el
        .child(this.labelled(t, this.key.picked ? "Passphrase, if the key has one" : "Passphrase of the key",
          field(t, "login-secret", this.input, "Passphrase of the key")))
        .when(this.check.keychain, (el) => el
          .child(div().id("login-keep-why").tooltip("ssh takes it from there after a restart when ~/.ssh/config has UseKeychain yes")
            .child(checkbox(t, "login-keep", "Keep the passphrase in the macOS Keychain", this.keep, (v) => { this.keep = v; })))))
      .child(note(t, "The key goes to this computer's SSH agent, so the machine reconnects by itself until you log out or restart.", t.dim));
  }

  passwordForm(t) {
    return v_flex().gap(8)
      .child(this.labelled(t, "User", div().id("login-user").h(30).px(8).flex().items_center().rounded(7).border_1().border_color(t.input)
        .text_size(12).text_color(t.muted)
        .tooltip("Part of the machine's address. For another user, add the machine again.").child(this.check.user ?? "")))
      .child(this.labelled(t, "Password", field(t, "login-secret", this.input, `Password of ${this.check.user} on ${this.machine}`)))
      .child(note(t, "It is not stored: when the connection ends, the machine asks again. A key logs in by itself.", t.dim));
  }

  labelled(t, text, control) {
    return v_flex().gap(4).child(div().text_size(11).text_color(t.muted).child(text)).child(control);
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const c = this.check, form = c?.state === "login";
    const offered = form ? ways(c) : [];
    const why = !c || (form && offered.length) ? null
      : form ? `The server takes only: ${c.methods.join(", ")}. A form cannot answer that.`
      : c.state === "host_key" ? `Not connected: ${c.why}. Check the key's fingerprint in a terminal before you accept it.`
      : c.state === "command" ? "This machine is reached with a command of its own, which asks in a terminal."
      : `${this.machine} cannot be reached${c.why ? `: ${c.why}` : "."}`;
    const again = !this.busy && (!c || c.state === "unreachable");
    return v_flex().id("ws-login").track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key !== "escape") return;
        this.close();
        cx.stop_propagation();
      })
      .size_full().p(18).gap(10).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(15).font_semibold().child(`Log in to ${this.machine}`))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .when(Boolean(form && c.host), (el) => el.child(note(t, `${c.user}@${c.host}`)))
      .when(offered.length > 1, (el) => el.child(tabs(t, "login-ways", offered, this.way, (id) => { if (!this.busy) this.choose(id); })))
      .when(offered.length > 0, (el) => el.child(this.way === "key" ? this.keyForm(t) : this.passwordForm(t)))
      .when(Boolean(why), (el) => el.child(note(t, why)))
      .when(Boolean(this.error), (el) => el.child(div().role("alert").child(note(t, this.error, t.blocked))))
      .child(div().flex_1())
      .child(h_flex().gap(8).items_center()
        .when(Boolean(this.busy), (el) => el.child(spinner(t)).child(note(t, this.busy, t.working)))
        .when(!this.busy, (el) => el.child(button(t, "login-terminal", "Use a terminal", () => this.terminal(),
          { kind: why && !again ? "primary" : undefined, tooltip: `Run hc machine login ${this.machine} in a new tab on this computer` })))
        .child(div().flex_1())
        .child(button(t, "login-cancel", "Cancel", () => this.close()))
        .when(again, (el) => el.child(button(t, "login-again", "Try again", (_e, cx) => this.look(cx), { kind: "primary" })))
        .when(offered.length > 0, (el) => el.child(button(t, "login-yes", "Log in", (_e, cx) => this.submit(cx), { kind: "primary", disabled: !this.ready() }))));
  }
}
