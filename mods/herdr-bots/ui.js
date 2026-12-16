// Generated from shared/ui.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Shared building blocks of the Repos panel: buttons, tabs, a checkbox,
// a spinner, dates and colors. Everything takes the theme, so the panel
// follows the person's theme.
import { div, svg } from "gpui-kit";
import { h_flex, Scrollbar, Checkbox, Input, Textarea } from "gpui-base";

const SPINNER = "mods/workspace-chrome/spinner.svg";

// The panel's grid, the same as Herdr's Files and Changes panels: text starts
// EDGE from the panel's edge; a list is padded LIST, so its rows' hover boxes
// sit LIST from the edge and their text, with ROW of their own, at EDGE; boxes
// such as fields and confirmations sit BOX from the edge, padded BOX inside.
export const EDGE = 14, LIST = 6, ROW = 8, BOX = 10;

// button is a text button. kind: "primary", "danger" or plain. A disabled
// button looks dimmed, says why in its tooltip and ignores clicks.
export function button(t, id, text, onClick, { kind, disabled, tooltip } = /** @type {{ kind?: string, disabled?: boolean, tooltip?: string }} */ ({})) {
  const bg = kind === "primary" ? t.solid : kind === "danger" ? t.ansi1 : t.raised;
  const fg = kind ? t.solid_foreground : t.foreground;
  return h_flex().id(id).h(26).px(10).flex_none().items_center().rounded(6).text_size(12)
    .border_1().border_color(kind ? bg : t.input).bg(bg).text_color(fg)
    .role("button").disabled(Boolean(disabled))
    .when(Boolean(tooltip), (el) => el.tooltip(tooltip))
    .when(Boolean(disabled), (el) => el.opacity(0.45))
    .when(!disabled, (el) => el.cursor_pointer().hover((s) => s.opacity(0.85)).on_click((e, cx) => { onClick(e, cx); cx.notify(); }))
    .child(text);
}

// iconButton is a square button with a glyph or an icon path; label is
// announced and shown as its tooltip.
export function iconButton(t, id, glyph, label, onClick, { disabled, color } = /** @type {{ disabled?: boolean, color?: import("gpui-kit").Color }} */ ({})) {
  const content = glyph.endsWith(".svg") ? svg(glyph).size(14) : glyph;
  return h_flex().id(id).size(26).flex_none().items_center().justify_center().rounded(6)
    .role("button").accessibility_label(label).tooltip(label).disabled(Boolean(disabled))
    .text_size(14).text_color(color ?? t.muted)
    .when(Boolean(disabled), (el) => el.opacity(0.4))
    .when(!disabled, (el) => el.cursor_pointer().hover((s) => s.bg(t.hover)).on_click((e, cx) => { onClick(e, cx); cx.notify(); }))
    .child(content);
}

// tabs draws a tab list; onSelect(id, cx) gets the chosen tab.
export function tabs(t, id, items, selected, onSelect) {
  return h_flex().id(id).role("tab_list").gap(2).children(items.map((item, i) => {
    const on = item.id === selected;
    return h_flex().id(`${id}-${item.id}`).h(24).px(9).items_center().rounded(6).text_size(12)
      .role("tab").aria_selected(on).set_position(i + 1, items.length)
      .when(on, (el) => el.bg(t.selected)).text_color(on ? t.foreground : t.muted)
      .cursor_pointer().hover((s) => s.bg(t.hover))
      .on_click((_e, cx) => { if (!on) onSelect(item.id, cx); cx.notify(); })
      .child(item.label);
  }));
}

// checkbox is a labelled checkbox that the keyboard and screen readers know.
export function checkbox(t, id, label, checked, onChange) {
  return Checkbox.new(id).checked(checked).on_change((value, cx) => { onChange(value, cx); cx.notify(); })
    .flex().flex_row().gap(8).items_center().cursor_pointer()
    .child(h_flex().size(16).flex_none().items_center().justify_center().rounded(4).border_1()
      .border_color(checked ? t.accent : t.input).bg(checked ? t.accent : t.background)
      .text_size(11).text_color(t.accent_foreground).child(checked ? "✓" : ""))
    .child(div().text_size(12).text_color(t.muted).child(label));
}

// spinner turns natively: no redraw timer.
export function spinner(t, size = 12) {
  return svg(SPINNER).size(size).flex_none().text_color(t.working).spin(900);
}

// note is a line of secondary text; color defaults to muted.
export function note(t, text, color) {
  return div().text_size(12).text_color(color ?? t.muted).child(text);
}

// fill gives a virtual list the rest of its column: a lazy list needs a
// definite height, which an absolute box in a flex child has.
export function fill(list, id) {
  return div().flex_1().min_h(0).relative()
    .child(div().absolute().inset_0().px(LIST).child(list.size_full()))
    .child(Scrollbar.vertical(id).absolute().inset_0());
}

const pad = (n) => String(n).padStart(2, "0");

export function fullDate(sec) {
  const d = new Date(sec * 1000);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// age is a short relative time; pair it with fullDate in a tooltip.
export function age(sec) {
  const s = Math.max(0, Date.now() / 1000 - sec);
  if (s < 60) return "now";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  if (s < 7 * 86400) return `${Math.floor(s / 86400)}d`;
  return fullDate(sec).slice(0, 10);
}

// plural writes n with noun, in the plural unless n is 1.
export const plural = (n, noun) => `${n} ${noun}${n === 1 ? "" : "s"}`;

// lanes are the graph's colors, by column.
export const laneColors = (t) => [t.ansi4, t.ansi5, t.ansi6, t.ansi2, t.ansi3, t.ansi1, t.ansi12, t.ansi13];

// repoColor is a stable color per repository name.
export function repoColor(name, t) {
  const colors = laneColors(t);
  let h = 0;
  for (const ch of name) h = (h * 31 + ch.codePointAt(0)) >>> 0;
  return colors[h % colors.length];
}

export const statusColor = (status, t) => status === "A" || status === "?" ? t.ansi2 : status === "D" ? t.ansi1 : status === "U" ? t.ansi1 : t.blocked;

export function split(path) {
  const i = path.lastIndexOf("/");
  return i < 0 ? ["", path] : [path.slice(0, i + 1), path.slice(i + 1)];
}

// field draws an InputState as a text field of the panel. A press on it must
// not reach the layout, which would take the keyboard back.
// textarea is field for a TextareaState: it grows with its text (set_auto_grow).
export function textarea(t, id, state, label) {
  return div().id(id).px(8).py(6).rounded(7).border_1().border_color(t.input).bg(t.background)
    .cursor_text().on_mouse_down("left", (_e, cx) => cx.stop_propagation())
    .accessibility_label(label)
    .child(Textarea.new(state).w_full().text_size(12).text_color(t.foreground));
}

export function field(t, id, state, label) {
  return div().id(id).h(30).px(8).flex().items_center().rounded(7).border_1().border_color(t.input).bg(t.background)
    .cursor_text().on_mouse_down("left", (_e, cx) => cx.stop_propagation())
    .accessibility_label(label)
    .child(Input.new(state).h_full().w_full().text_size(12).text_color(t.foreground));
}
