import { div, svg } from "gpui-kit";
import { Switch, TextareaState, v_flex } from "gpui-base";
import { markRead } from "./button.js";
import { cli } from "./cli.js";
import { active } from "./forms.js";
import { FileHistory } from "./history.js";
import { openFile } from "./open.js";
import { count, duration, explain, failure, gone, page, quote, stamp, timeout, verdict } from "./state.js";
import { button, note, textarea } from "./ui.js";
import { card, clip, dot, icon, pill, row } from "./widgets.js";

export async function readCard(b, id, retry = null, previous = null) {
  const job = retry && (await cli("chats show", "-bot", b.id, "-view", "summary", "-run", retry)).run;
  const item = previous && job && active(job) ? previous : await cli("inbox show", "-bot", b.id, id);
  if (item.kind === "delivery_failed") return { item, run: job, binding: b.telegram?.binding };
  if (item.kind === "tidy") {
    if (!item.tidy.history) return { item };
    const history = new FileHistory(b);
    try { await history.load(); }
    catch (e) { return { item, historyError: failure(e) }; }
    return { item, history };
  }
  if (!item.run) return { item };
  try {
    const { run } = await cli("chats show", "-bot", b.id, "-view", "summary", "-run", item.run);
    return { item, run };
  } catch (e) {
    if (e.message === gone) return { item };
    throw e;
  }
}

export function acknowledge(p, ids, cx) {
  p.action(cx, () => cli("inbox", "-recent", ...ids.flatMap(id => ["-ack", id])), () => markRead(ids));
}

function controls(p, t, body, bots, visible) {
  const { filter, unread } = p.path.back ?? p.path;
  const name = bots.find(b => b.id === filter)?.name ?? "All bots";
  const toggle = Switch.new("unread").checked(Boolean(unread)).accessibility_label("Unread")
    .on_change(value => p.go({ page: "inbox", filter, unread: value })).cursor_pointer().flex_none()
    .child(row().w(30).h(18).px(2).rounded_full().bg(unread ? t.working : t.input)
      .when(Boolean(unread), el => el.justify_end()).child(div().size(14).rounded_full().bg(t.background)));
  body.child(row().flex_wrap()
    .child(row().id("filter").h(27).max_w(130).px(8).border_1().border_color(t.input).rounded(7).bg(t.background)
      .cursor_pointer().on_click((_e, cx) => { p.menu = !p.menu; cx.notify(); })
      .child(clip(name)).child(svg(icon("chevron-down")).size(13)))
    .child(note(t, "Unread")).child(toggle).child(div().flex_1())
    .child(button(t, "ack-all", "Mark page read", (_e, cx) => acknowledge(p, visible.unread, cx), { disabled: !visible.unread.length || !!p.busy })));
  if (!p.menu) return;
  const choices = [{ name: "All bots", id: null }, ...bots];
  body.child(v_flex().flex_none().rounded(7).bg(t.popover).p(5).children(choices.map(b =>
    row().id("filter-" + b.id).h(26).px(7).rounded(5).cursor_pointer().hover(s => s.bg(t.hover))
      .on_click((_e, cx) => { p.menu = null; p.go({ page: "inbox", filter: b.id, unread }); cx.notify(); })
      .child(clip(b.name)))));
}

function ask(p, t, b, item) {
  const send = (_e, cx) => {
    const draft = p.ask, text = draft.value();
    if (!text.trim()) return;
    p.action(cx, () => cli("send", "-bot", b.id, "-via", "panel", "-text", quote(text, item.body)),
      r => {
        if (p.ask === draft && draft.value() === text) p.go({ page: "journal", bot: b.id, run: r.id, back: p.path });
        else p.message = "Question sent.";
      });
  };
  return v_flex().gap(6).child(textarea(t, "question", p.ask, "Ask the bot"))
    .child(row().child(button(t, "send", "Send", send, { kind: "primary", disabled: !!p.busy }))
      .child(button(t, "cancel", "Cancel", () => { p.ask.release(); p.ask = null; })));
}

function summary(p, t, b, tidy, box, actions) {
  const { before, after, review } = tidy;
  box.child(note(t, `${count(before.chars)} → ${count(after.chars)} characters · ${before.lines} → ${after.lines} lines`, t.dim));
  if (tidy.warning) {
    const loss = Math.round(100 * (before.chars - after.chars) / before.chars);
    box.child(note(t, `MEMORY.md shrank by ${loss}%.`, t.ansi3));
  }
  if (review.soul) {
    box.child(div().child("SOUL.md · " + review.soul));
    actions.child(button(t, "SOUL.md", "Open SOUL.md", () => openFile(b, "SOUL.md")));
  }
  if (!tidy.history) return [];
  const { history, historyError } = p.detail.value;
  const record = history?.entries.find(r => r.id === tidy.history);
  return record ? history.controls(t, record, actions) : [note(t, historyError || gone, t.blocked)];
}

function entry(p, t, b, item, expanded = false, run = null) {
  const error = item.kind === "error";
  const failed = item.kind === "delivery_failed";
  const tidy = expanded && item.kind === "tidy" && item.tidy;
  const text = expanded ? item.body : item.preview;
  const status = failed ? item.kind : !error ? "done" : text === "timeout" || run?.status === "timeout" ? "timeout" : "error";
  const list = p.path.back ?? p.path;
  const toggle = () => p.go(expanded ? list : { page: "inbox", id: item.id, bot: b.id, back: list });
  const box = card(t);
  const header = v_flex().id("entry-" + item.id).gap(7).flex_none()
    .child(row().when(!item.read, el => el.child(dot(t.working)))
      .child(clip(b.name + " · " + (failed ? "Telegram" : item.title)).font_semibold()).child(pill(t, tidy ? tidy.status : status))
      .child(note(t, stamp(item.at), t.dim).flex_none()));
  if (tidy) header.child(note(t, verdict(tidy.review))).child(div().child(tidy.review.summary));
  else if (failed) {
    if (expanded) {
      if (item.question) header.child(div().text_color(t.muted).child("«" + item.question + "»"));
      if (item.answer) header.child(div().child(item.answer));
      if (!item.question && !item.answer) header.child(note(t, gone, t.dim));
    }
    header.child(note(t, text, t.blocked));
  } else header.child(div().child(!error ? text : run?.status === "timeout" ? timeout() : explain(text)));
  if (!expanded || p.path.back) header.cursor_pointer().hover(s => s.text_color(t.working)).on_click(toggle);
  box.child(header);
  const actions = row().flex_wrap().gap(6);
  let details = [];
  if (tidy) details = summary(p, t, b, tidy, box, actions);
  else if (expanded && failed) {
    if (run) box.child(row().child(note(t, "Retry")).child(pill(t, run.status))
      .when(!!run.reason, el => el.child(note(t, explain(run.reason), t.blocked).flex_1())));
    if (item.retryable && b.telegram?.owner && b.telegram.binding === p.detail.value.binding && !(run && active(run)))
      actions.child(button(t, "retry", "Send again", (_e, cx) =>
        p.action(cx, () => cli("retry", "-bot", b.id, item.run), job => p.go({ ...p.path, retry: job.id }),
          message => { p.detail.error = message; }), { disabled: !!p.busy }));
  } else if (expanded) {
    if (run) {
      const files = p.files(t, run);
      if (files.length || duration(run)) box.child(row().child(v_flex().flex_1().min_w(0).gap(4).children(files))
        .child(note(t, duration(run), t.dim)));
    }
    actions.child(button(t, "chat", "Open chat", (_e, cx) => p.chat(b, cx, run?.runsIn === "chat" && run.conversation)));
    const terminal = error && run?.terminal && b.active.find(a => a.terminal === run?.terminal);
    if (terminal) actions.child(button(t, "terminal", "Open terminal", () => p.terminal(terminal.terminal, b)));
    else if (error && (text === "hook_missing" || !item.run))
      actions.child(button(t, "doctor", "Run doctor", (_e, cx) => p.doctor(b, cx)));
    else if (item.run) actions.child(button(t, "run", "Open run", () => p.go({
      page: "journal", bot: b.id, run: item.run, back: p.path,
    }), { disabled: !run, tooltip: run ? "" : gone }));
    if (!error && !p.ask) actions.child(button(t, "ask", "Ask the bot…", () => {
      p.ask = TextareaState.new({ placeholder: "Ask about this result…" });
      p.ask.set_auto_grow(2, 6);
      p.ask.focus();
    }));
  } else actions.child(note(t, "Show details", t.working).id("show-" + item.id).cursor_pointer().on_click(toggle));
  if (!item.read) actions.child(div().flex_1()).child(button(t, "ack-" + item.id, "Mark read",
    (_e, cx) => acknowledge(p, [item.id], cx), { disabled: !!p.busy }).bg(t.surface).border_color(t.surface).text_color(t.muted));
  box.child(actions).children(details);
  if (expanded && p.ask) box.child(ask(p, t, b, item));
  return box;
}

export function inbox(p, body, t, s) {
  const { id, bot, back } = p.path;
  const bots = new Map(s.bots.map(b => [b.id, b]));
  const { value, error } = p.detail ?? {};
  if (id && (!back || p.ask)) {
    body.child(row().child(p.back(t, back ?? { page: "inbox" })).child("Inbox"));
    if (error) body.child(note(t, error, t.blocked));
    if (value) body.child(entry(p, t, bots.get(bot), value.item, true, value.run));
    return;
  }
  const list = back ?? p.path;
  const visible = page(s.inbox.items, { ...list, filter: bots.get(list.filter)?.id });
  controls(p, t, body, s.bots, visible);
  const loaded = s.inbox.items.filter(i => !i.read).length;
  if (loaded < s.inbox.unread) body.child(note(t, `Loaded ${loaded} of ${s.inbox.unread} unread across all bots. Mark cards read to load older ones.`));
  if (!visible.items.length) body.child(note(t, "No results"));
  for (const i of visible.items) {
    const expanded = i.id === id && value;
    if (i.id === id && error) body.child(note(t, error, t.blocked));
    body.child(entry(p, t, bots.get(i.bot), expanded ? value.item : i, Boolean(expanded), expanded?.run));
  }
  const { index, pages } = visible;
  const turn = i => p.go({ ...list, index: i });
  if (pages > 1) body.child(row().justify_between()
    .child(button(t, "prev", "Previous", () => turn(index - 1), { disabled: index === 0 }))
    .child(note(t, `${index + 1} / ${pages}`))
    .child(button(t, "next", "Next", () => turn(index + 1), { disabled: index === pages - 1 })));
}
