// The message card: text, files, agent and one round button.
import { div, image, svg } from "gpui-kit";
import { h_flex, Textarea, v_flex } from "gpui-base";
import { pickFiles } from "herdr";
import { waitsBehind } from "./transcript.js";
import { button, iconButton, note, plural, split } from "./ui.js";
import { clip, icon } from "./widgets.js";

export function attach(c, paths) {
  c.files = [...new Set([...c.files, ...paths ?? []])];
}

function chips(t, c) {
  const row = h_flex().id("attachments").flex_wrap().items_center().gap(6).px(6).pt(4).max_h(158).overflow_y_scrollbar();
  for (const path of c.files) {
    const preview = c.images.get(path);
    const chip = h_flex().id("file-" + path).h(preview ? 70 : 30).max_w(220).px(6).gap(6).rounded(7).items_center().bg(t.raised).tooltip(path);
    if (preview) chip.child(image(preview).w(88).h(60).flex_none().rounded(4).accessibility_label(split(path)[1]));
    else chip.child(svg(icon("file-text")).size(14).flex_none().text_color(t.muted))
      .child(div().min_w(0).truncate().text_size(12).child(split(path)[1]));
    row.child(chip.child(iconButton(t, "drop-" + path, icon("x"), "Remove file", (_e, cx) => cx.spawn(async cx => {
      await c.removeFiles([path]);
      cx.notify();
    }), { disabled: !!c.sending?.files.includes(path) }).size(18)));
  }
  if (c.pasting) row.child(note(t, "Pasting image…"));
  return row;
}

export function queue(t, c) {
  const s = c.snapshot;
  // The owner's message on its way into an idle chat stays in the feed.
  const rows = (s?.queue ?? []).filter(q => !c.pending.has(q.messageId) || waitsBehind(s, q.messageId));
  const resume = s?.paused && s.reason !== "session_lost";
  if (!rows.length && !resume) return null;
  const box = v_flex().id("queue").rounded(10).border_1().border_color(t.border).bg(t.surface).px(10).py(6).gap(2).max_h(150).overflow_y_scrollbar();
  const count = rows.length || s.queued;
  const title = plural(count, rows.length ? "message" : "run") + (count === 1 ? " waits" : " wait") + (s.paused ? "" : " for this turn");
  box.child(h_flex().gap(8).items_center().flex_none().child(note(t, (s.paused ? "Paused · " : "") + title, s.paused ? t.ansi3 : t.dim).flex_1())
    .when(!!resume, el => el.child(button(t, "resume-queue", "Resume", (_e, cx) => c.proceed(cx)))));
  for (const [i, q] of rows.entries()) {
    const id = q.messageId, editing = c.editing?.messageId === id;
    const text = [q.text.trim().split("\n")[0], q.files?.length && `${q.files.length} file${q.files.length === 1 ? "" : "s"}`].filter(Boolean).join(" · ");
    box.child(h_flex().id("queued-" + id).h(26).flex_none().gap(6).items_center().text_size(12.5).text_color(editing ? t.accent : t.foreground)
      .child(clip(text)).when(!!q.choice, el => el.child(note(t, "→ " + c.agentName(q.choice.agent), t.dim).flex_none()))
      .when(!!q.adding, el => el.child(note(t, "The agent reads it at its next step", t.dim).flex_none()))
      .when(!!c.snapshot.canAdd && !!q.addable && !editing, el => el.child(button(t, "now-" + id, "Send now", (_e, cx) => c.sendNow(cx, q))))
      .when(q.editable && !editing, el => el
        .when(i > 0 && !rows[i - 1].adding, el => el.child(iconButton(t, "up-" + id, "mods/herdr-bots/arrow-up.svg", "Move up", (_e, cx) => c.move(cx, q, rows[i - 1]))))
        .child(iconButton(t, "edit-" + id, icon("square-pen"), "Edit message", (_e, cx) => c.edit(cx, q)))
        .child(iconButton(t, "remove-" + id, icon("x"), "Remove from the queue", (_e, cx) => c.withdraw(cx, q)))));
  }
  return box;
}

export function composer(t, c, id, agent) {
  const s = c.snapshot ?? {}, text = c.input.value().trim(), draft = text || c.files.length || c.pasting;
  const stops = s.canStop && !c.stopped() && !draft && !c.editing;
  const ready = stops ? !c.halting() : draft && c.enabled() && !c.sending && !c.pasting;
  const label = stops ? "Stop" : c.editing ? "Save message" : s.canStop ? "Queue message" : "Send";
  const round = h_flex().id("send").size(28).flex_none().rounded_full().justify_center().items_center().role("button").accessibility_label(label).tooltip(label)
    .bg(stops ? t.raised : t.solid).text_color(stops ? t.foreground : t.solid_foreground).disabled(!ready)
    .when(!ready, el => el.opacity(0.4))
    .when(!!ready, el => el.cursor_pointer().hover(h => h.opacity(0.85)).on_click((_e, cx) => { if (stops) c.control(cx, "stop"); else c.send(cx); cx.notify(); }))
    .child(svg("mods/herdr-bots/" + (stops ? "stop" : "arrow-up") + ".svg").size(16));
  return v_flex().w_full().rounded(12).border_1().border_color(c.typing ? t.muted : t.input).bg(t.surface).p(6).gap(4)
    .on_drop((e, cx) => { attach(c, e.paths); cx.notify(); })
    .when(!!c.editing, el => el.child(h_flex().px(8).pt(2).gap(8).items_center().child(note(t, "Editing a queued message", t.accent).flex_1())
      .child(button(t, "cancel-edit", "Cancel", (_e, cx) => c.cancelEdit(cx)))))
    .when(!!(c.files.length || c.pasting) && !c.editing, el => el.child(chips(t, c)))
    .child(div().id("message-" + id).px(8).py(4).cursor_text().on_mouse_down("left", (_e, cx) => cx.stop_propagation())
      .accessibility_label("Message").key_context("BotMessage")
      .on_action("BotNewline", (_e, cx) => { cx.stop_propagation(); c.input.replace("\n"); })
      .on_action("BotSend", (_e, cx) => { cx.stop_propagation(); c.send(cx); cx.notify(); })
      .on_action("BotStop", (_e, cx) => {
        cx.stop_propagation();
        if (c.editing) c.cancelEdit(cx);
        else if (s.canStop) c.control(cx, "stop");
        cx.notify();
      })
      .child(Textarea.new(c.input).w_full().text_size(13).text_color(t.foreground)))
    .child(h_flex().gap(4).items_center()
      .child(iconButton(t, "attach", icon("plus"), "Add files", (_e, cx) => cx.spawn(async cx => {
        attach(c, await pickFiles({ prompt: "Attach", multiple: true }));
        cx.notify();
      }), { disabled: !!c.editing }))
      .child(div().flex_1()).child(agent).child(round));
}
