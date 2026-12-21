import { div, svg } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import { button, note } from "./ui.js";
import { color, label } from "./state.js";

export const icon = name => "mods/workspace-chrome/" + name + ".svg";
export const row = () => h_flex().gap(8).items_center().min_w(0).flex_none();
export const clip = text => div().min_w(0).flex_1().truncate().tooltip(text).child(text);
export const dot = color => div().flex_none().size(7).rounded_full().bg(color);
const tint = (color, alpha) => /** @type {import("gpui-kit").Color} */ (color + alpha);

export function badge(text, color, count = false) {
  return h_flex().h(count ? 16 : 19).px(count ? 5 : 7).flex_none().items_center().rounded(count ? 8 : 5)
    .font_semibold().text_size(count ? 10.5 : 11).text_color(color).bg(tint(color, "20")).child(String(text));
}

export const pill = (t, state) => badge(label(state), color(t, state));

export function avatar(t, b, tiny = false) {
  const c = [t.working, t.muted, t.done][b.name.codePointAt(0) % 3];
  return h_flex().size(tiny ? 17 : 24).rounded(tiny ? 5 : 7).justify_center().items_center().flex_none()
    .bg(c).text_color(t.background).font_semibold().text_size(tiny ? 10 : 12).child(Array.from(b.name)[0].toUpperCase());
}

export function card(t, attention = false) {
  return v_flex().flex_none().min_w(0).p(11).gap(7).rounded(9).border_1()
    .bg(attention ? tint(t.blocked, "0b") : t.surface).border_color(attention ? tint(t.blocked, "60") : t.border);
}

export function trust(t, home, project = false) {
  return v_flex().gap(4).text_size(12).text_color(t.muted)
    .child(row().child(div().font_semibold().text_color(t.foreground).child("Trust")).child(clip(home)))
    .child(project ? "The agent works in this folder as in a terminal. Its hooks, MCP servers and settings from this folder may run. Codex may mark the folder as trusted in its settings." : "The bot, workers and reviewer have your full permissions to run commands and edit files without a sandbox or approval prompts. Project hooks and MCP servers may run. Codex may mark this folder as trusted in its settings.");
}

export function link(t, id, text, action) {
  return row().id(id).gap(6).text_size(12).text_color(t.working).cursor_pointer().hover(s => s.text_color(t.foreground))
    .on_click(action).child(svg(icon("file-text")).size(14)).child(clip(text));
}

export function doctorReport(t, report, fix, busy, close = null) {
  const title = report.repairs || !report.findings.length ? report.message : "Doctor · " + report.findings.length + " found";
  const box = card(t).child(div().font_semibold().child(title));
  for (const r of report.repairs ?? []) {
    const text = [r.slug, r.message, r.outcome !== "fixed" && r.reason].filter(Boolean).join(" · ");
    box.child(note(t, text, r.outcome === "fixed" ? t.done : t.ansi3));
  }
  for (const f of report.findings) {
    const text = [f.slug, f.message].filter(Boolean).join(" · ");
    box.child(v_flex().gap(2).min_w(0).flex_none()
      .child(note(t, text, f.severity === "error" ? t.blocked : t.ansi3)).child(note(t, f.action)));
  }
  const canFix = report.findings.some(f => f.fixable);
  if (canFix || close) box.child(row()
    .when(canFix, el => el.child(button(t, "doctor-fix", "Fix", (_e, cx) => fix(cx), { kind: "primary", disabled: busy })))
    .when(!!close, el => el.child(button(t, "doctor-close", "Close", close, { disabled: busy }))));
  return box;
}
