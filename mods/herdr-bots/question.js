// The agent's question takes the composer's place until it is answered.
import { div, svg } from "gpui-kit";
import { h_flex, InputState, Scrollbar, v_flex } from "gpui-base";
import { settings } from "herdr";
import { button, field, iconButton, note } from "./ui.js";
import { icon } from "./widgets.js";

export function open(q, key, input) {
  return { key, id: q.questionId, index: 0, fields: q.fields.map(f => ({ ...f, input: input(f), picked: null, selected: f.multiSelect ? new Set() : null })) };
}

// Typing replaces a single choice. Several choices may keep the typed one beside them.
export function answers(f) {
  const typed = f.input.value();
  if (f.selected) return [...f.selected, ...typed.trim() ? [typed] : []];
  return f.picked !== null ? [f.picked] : typed.trim() ? [typed] : [];
}

export const answered = q => q.fields.every(f => answers(f).length);

export function answerInput(f) {
  const input = InputState.new({ placeholder: f.secret ? "Private answer" : "Type your answer" });
  input.set_masked(!!f.secret);
  return input;
}

export function pick(q, label) {
  const f = q.fields[q.index];
  if (f.selected) {
    if (!f.selected.delete(label)) f.selected.add(label);
    return false;
  }
  f.picked = f.picked === label ? null : label;
  return f.picked !== null;
}

// The last step sends the whole answer, so an earlier gap is shown first.
export function advance(q) {
  if (q.index < q.fields.length - 1) { q.index++; return false; }
  const gap = q.fields.findIndex(f => !answers(f).length);
  if (gap >= 0) q.index = gap;
  return gap < 0;
}

export function render(t, q, { handle, submit, stop }) {
  const f = q.fields[q.index], total = q.fields.length, options = f.options ?? [];
  const next = cx => { if (!q.sent && answers(f).length && advance(q)) submit(cx); cx.notify(); };
  const choose = (label, cx) => {
    if (q.sent) return;
    const { index } = q;
    // Show the choice for a moment before moving on.
    if (pick(q, label)) cx.timer.after(180, cx => { if (q.index === index && f.picked === label) next(cx); });
    cx.notify();
  };
  const list = v_flex().id("options-" + q.key + "-" + q.index).min_h(0).gap(6).pr(8).overflow_y_scroll();
  for (const [i, o] of options.entries()) {
    const on = f.selected ? f.selected.has(o.label) : f.picked === o.label;
    list.child(h_flex().id("option-" + i).flex_none().gap(10).px(10).py(7).items_start().rounded(8).border_1()
      .border_color(on ? t.accent : t.border).bg(on ? t.selected : t.background)
      .role(f.selected ? "check_box" : "radio_button").aria_selected(on).accessibility_label(o.label)
      .when(!q.sent, el => el.cursor_pointer().hover(s => s.border_color(t.muted)).on_click((_e, cx) => choose(o.label, cx)))
      .child(h_flex().size(18).mt(1).flex_none().justify_center().items_center().rounded(5).bg(on ? t.solid : t.raised)
        .text_color(on ? t.solid_foreground : t.muted).text_size(11).child(on && f.selected ? "✓" : String(i + 1)))
      .child(v_flex().flex_1().min_w(0).gap(1).child(div().text_size(13).child(o.label))
        .when(!!o.description && o.description !== o.label, el => el.child(note(t, o.description)))));
  }
  const last = q.index === total - 1;
  const step = (n, glyph, label) => iconButton(t, "step" + n, icon(glyph), label, () => { q.index += n; }, { disabled: q.index + n < 0 || q.index + n >= total });
  return v_flex().id("question-" + q.key).w_full().min_h(0).gap(10).p(12).rounded(12).border_1().border_color(t.accent).bg(t.surface)
    .track_focus(handle).on_key_down((e, cx) => {
      const o = options[Number(e.key) - 1];
      if (!handle.is_focused()) return;
      if (o && e.keystroke === e.key) choose(o.label, cx);
      else if (e.keystroke === "enter") next(cx);
      else return;
      cx.stop_propagation();
    })
    .child(h_flex().flex_none().gap(8).items_start()
      .child(v_flex().flex_1().min_w(0).gap(2)
        .when(!!f.header && f.header !== f.question, el => el.child(note(t, f.header, t.dim)))
        .child(div().text_size(13).font_semibold().child(f.question || f.header || "Question")))
      .when(total > 1, el => el.child(h_flex().flex_none().items_center().child(step(-1, "chevron-left", "Previous question"))
        .child(note(t, (q.index + 1) + " of " + total)).child(step(1, "chevron-right", "Next question"))))
      .child(iconButton(t, "question-stop", "mods/herdr-bots/stop.svg", "Stop the turn", (_e, cx) => stop(cx))))
    // A permission shows the command or the change it is for.
    .when(!!f.detail, el => el.child(div().id("detail-" + q.key + "-" + q.index).min_h(44).max_h(180).overflow_y_scroll().p(8).rounded(8)
      .border_1().border_color(t.border).bg(t.background).font_family(/** @type {string} */ (settings().font_family) ?? "JetBrains Mono").text_size(12).child(f.detail)))
    .when(options.length > 0, el => el.child(v_flex().relative().min_h(0).when(!!f.detail, el => el.flex_none()).child(list)
      .child(Scrollbar.vertical("options-" + q.key + "-" + q.index).absolute().inset_0())))
    .child(h_flex().flex_none().gap(8).items_center()
      .child(f.free || !options.length ? field(t, "answer-" + f.id, f.input, f.question || f.header).flex_1().min_w(0) : div().flex_1())
      .child(button(t, "answer", q.sent ? "Sending…" : last ? "Submit" : "Next", (_e, cx) => next(cx),
        { kind: "primary", disabled: q.sent || !answers(f).length })));
}
