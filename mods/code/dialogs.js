// Dialogs of the editor, each an overlay copy of this mod (props.view):
// "menu" (a context menu), "confirm" (buttons), "prompt" (a line of text),
// "compare" (a diff and buttons). The copy that asked waits for the reply
// in shared REPLY; closing a dialog without choosing replies null.
import { div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input, EditorState, Editor } from "gpui-base";
import { props, theme, settings, openOverlay, closeOverlay, shared, setShared } from "herdr";
import { button } from "./ui.js";
import { syntaxColors } from "./document.js";
import { MODS } from "./contracts.js";

export const REPLY = "code.reply";

const newId = () => `r${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;

// Replies waits for dialog answers in the copy that asked. poll() runs in
// that copy's render, which runs when shared state changes.
export class Replies {
  constructor() {
    this.waiting = new Map();
  }

  /**
   * @param {string} view
   * @param {object} spec
   * @param {{ width?: number, kind?: import("herdr").OverlaySpec["kind"], at?: import("herdr").OverlaySpec["at"] }} [options]
   */
  ask(view, spec, { width = 420, kind = "dialog", at } = {}) {
    const reply = newId();
    openOverlay({ mod: MODS.code, kind, width, at, modal: kind === "dialog", props: { ...spec, view, reply } });
    return new Promise((resolve) => this.waiting.set(reply, resolve));
  }

  poll() {
    const r = /** @type {any} */ (shared(REPLY));
    if (!r || !this.waiting.has(r.id)) return;
    const resolve = this.waiting.get(r.id);
    this.waiting.delete(r.id);
    resolve(r.choice);
  }
}

// Dialog is the view of every dialog kind.
export class Dialog {
  constructor(cx) {
    const p = props();
    this.p = p;
    this.answered = false;
    this.handle = cx.focus_handle();
    if (p.view === "prompt") {
      this.input = InputState.new({ value: p.value ?? "", placeholder: p.placeholder ?? "" });
      this.input.on("submit", (_e, cx) => this.answer(this.input.value(), cx));
      this.input.on("change", (_e, cx) => cx.notify());
      this.input.focus();
      if (p.select) this.input.set_selected_range(p.select);
    } else {
      this.handle.focus();
    }
    if (p.view === "compare") {
      const s = /** @type {any} */ (settings());
      this.diff = EditorState.new({ language: "diff", value: p.diff || "No differences.", readonly: true, font_family: s.font_family, font_size: s.font_size, syntax: syntaxColors(theme()) });
    }
  }

  answer(choice, cx) {
    if (this.answered) return;
    this.answered = true;
    setShared(REPLY, { id: this.p.reply, choice, at: Date.now() });
    closeOverlay(this.p.overlay);
    cx?.notify();
  }

  close() {
    if (!this.answered) {
      this.answered = true;
      setShared(REPLY, { id: this.p.reply, choice: null, at: Date.now() });
    }
    this.input?.release();
    this.diff?.release();
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme()), p = this.p;
    if (p.view === "menu") return this.renderMenu(t);
    const keys = (e, cx) => {
      if (e.keystroke === "escape") { this.answer(null, cx); return; }
      if (e.keystroke === "enter" && p.view !== "prompt") {
        const main = (p.buttons ?? []).find((b) => b.kind === "primary");
        if (main) this.answer(main.id, cx);
      }
    };
    const buttons = (p.buttons ?? [{ id: "ok", label: "OK", kind: "primary" }]).map((b) =>
      button(t, `b-${b.id}`, b.label, (_e, cx) => this.answer(p.view === "prompt" && b.id === "ok" ? this.input.value() : b.id, cx), { kind: b.kind }));
    return v_flex().id("dialog").size_full().p(16).gap(12).bg(t.popover).text_color(t.foreground).text_size(13)
      .track_focus(this.handle).on_key_down(keys)
      .child(div().font_semibold().text_size(14).child(p.title ?? ""))
      .when(Boolean(p.body), (el) => el.child(div().text_color(t.muted).child(p.body)))
      .when(p.view === "prompt", (el) => el.child(div().id("prompt-field").h(30).px(8).flex().items_center().rounded(6)
        .border_1().border_color(t.input).bg(t.background).on_mouse_down("left", (_e, cx) => cx.stop_propagation())
        .child(Input.new(this.input).w_full().text_size(13))))
      .when(Boolean(p.error), (el) => el.child(div().text_size(12).text_color(t.ansi1).child(p.error)))
      // A native Editor requests only two rows. Allow a line box per diff line and both borders.
      .when(p.view === "compare", (el) => el.child(div().flex_initial().min_h(0)
        .h(p.diff.split("\n").length * Math.ceil(Number(settings().font_size) * 1.6) + 2)
        .rounded(6).border_1().border_color(t.border).overflow_hidden()
        .child(Editor.new(this.diff).size_full())))
      .child(h_flex().gap(8).justify_end().children(buttons));
  }

  // A menu: items {id, label, keys?, danger?, disabled?} and separators;
  // arrows and Enter choose, as in VS Code's menus.
  renderMenu(t) {
    const p = this.p, items = p.items ?? [];
    const live = items.map((item, i) => i).filter((i) => !items[i].separator && !items[i].disabled);
    const move = (by) => {
      const at = live.indexOf(this.sel ?? -1);
      this.sel = live[(at + by + live.length) % live.length];
    };
    return v_flex().id("menu").size_full().overflow_y_scrollbar().py(4).bg(t.popover).text_color(t.foreground).text_size(12.5)
      .track_focus(this.handle).on_key_down((e, cx) => {
        if (e.keystroke === "escape") this.answer(null, cx);
        else if (e.keystroke === "down" || e.keystroke === "up") { move(e.keystroke === "down" ? 1 : -1); cx.notify(); }
        else if (e.keystroke === "enter" && this.sel !== undefined) this.answer(items[this.sel].id, cx);
      })
      .children(items.map((item, i) => item.separator
        ? div().id(`sep${i}`).h(1).flex_none().my(4).mx(8).bg(t.border)
        : h_flex().id(`m-${i}`).h(26).flex_none().mx(4).px(8).gap(12).items_center().rounded(5)
          .when(i === this.sel, (el) => el.bg(t.selected))
          .when(Boolean(item.danger), (el) => el.text_color(t.ansi1))
          .when(Boolean(item.disabled), (el) => el.text_color(t.dim).tooltip(item.disabled === true ? "Not available here" : item.disabled))
          .when(!item.disabled, (el) => el.cursor_pointer().hover((s) => s.bg(t.hover)).on_click((_e, cx) => this.answer(item.id, cx)))
          .child(div().flex_1().truncate().child(item.label))
          .when(Boolean(item.keys), (el) => el.child(div().text_size(11).text_color(t.dim).child(item.keys)))));
  }
}
