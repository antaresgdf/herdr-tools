import { div, svg } from "gpui-kit";
import { v_flex } from "gpui-base";
import { batch, groups, questions } from "./ask.js";
import { feed } from "./button.js";
import { desktop, root } from "./cli.js";
import { active } from "./forms.js";
import { dialog } from "./open.js";
import { agentNames, chatStates, chatTitle, count, duration, explain, label, liveChats, resetTime, runTitle, stamp, terminalTitle, timeout, waitDetail, waiting } from "./state.js";
import { button, iconButton, note } from "./ui.js";
import { avatar, badge, card, clip, dot, icon, pill, row } from "./widgets.js";

function heading(p, t, b, detail = false) {
  const title = row().flex_1().id("home-" + b.id).child(avatar(t, b))
    .child(clip(b.name).font_semibold().text_size(detail ? 14 : 12.5)).child(pill(t, b.state));
  if (!detail) {
    title.cursor_pointer().hover(s => s.text_color(t.working)).on_click(() => p.go({ page: "home", bot: b.id }));
    if (b.needsYou) title.child(badge(b.needsYou, t.blocked, true));
  }
  return row().gap(4).when(detail, el => el.child(p.back(t, { page: "list" }))).child(title)
    .child(iconButton(t, "menu-" + b.id, "⋯", "Bot menu", () => { p.menu = p.menu === b.id ? null : b.id; }));
}

function menu(p, t, b) {
  const choice = (name, select) => div().id("menu-" + name).px(9).py(5).rounded(5).cursor_pointer()
    .hover(s => s.bg(t.selected)).on_click((_e, cx) => { p.menu = null; select(cx); cx.notify(); }).child(name);
  return v_flex().flex_none().w(195).self_end().p(5).rounded(8).border_1().border_color(t.input).bg(t.popover)
    .child(choice("Open chat", cx => p.chat(b, cx)))
    .child(choice("Settings…", () => dialog("overview", b.id)))
    .child(div().h(1).m(4).bg(t.border))
    .child(b.tidy.unavailable ? v_flex().px(9).py(5).disabled(true).text_color(t.muted)
      .child("Tidy now").child(note(t, b.tidy.unavailable)) : choice("Tidy now", () => dialog("tidy", b.id)))
    .child(div().h(1).m(4).bg(t.border))
    .child(choice("Show in Finder", cx => p.action(cx, () => desktop(root() + "/bots/" + b.slug))))
    .child(choice("Run doctor", cx => p.doctor(b, cx)));
}

function options(p, t, b, body) {
  if (p.menu === b.id) body.child(menu(p, t, b));
}

function attention(p, t, b) {
  const place = id => {
    const c = b.chats.find(c => c.id === id);
    return c ? chatTitle(c) : "separate run";
  };
  const chats = (b.questionChats ?? []).map(id => row().child(note(t, "Needs you", t.blocked))
    .child(button(t, "question-" + id, "Answer in " + place(id), (_e, cx) => p.chat(b, cx, id))));
  return chats.concat(b.active.filter(a => a.status === "blocked" || a.status === "error").map(a => {
    const title = terminalTitle(a);
    return card(t, true)
      .child(row().child(dot(t.blocked)).child(clip(a.run?.automationName || a.name || title).font_semibold())
        .when(Boolean(a.run?.startedAt), el => el.child(note(t, stamp(a.run.startedAt), t.dim))))
      .child(row().flex_wrap().justify_between()
        .child(note(t, title + (a.status === "blocked" ? " waits for input" : " · Failed"), t.blocked))
        .child(button(t, "terminal-" + a.terminal, "Open terminal", () => p.terminal(a.terminal, b))));
  }));
}

function info(p, t, b, detail = false) {
  const text = b.ready || b.failed ? b.info : explain("not_ready");
  return row().pl(detail ? 0 : 32).text_size(11.5).text_color(t.dim).child(clip(text))
    .when(b.missing, el => el.child(button(t, "doctor-" + b.id, "Run doctor", (_e, cx) => p.doctor(b, cx))))
    .when(!detail, el => el.child(button(t, "chat-" + b.id, "Open chat", (_e, cx) => p.chat(b, cx))));
}

function waits(p, t, b) {
  const rows = b.waiting.slice(b.ready && b.state === b.waiting[0]?.status ? 1 : 0);
  return batch(p, t, "waits-" + b.id, rows, r => v_flex().flex_none().gap(3).id("wait-" + r.id).cursor_pointer()
    .hover(s => s.text_color(t.working)).on_click(() => p.go({ page: "journal", bot: b.id, run: r.id, back: p.path }))
    .child(row().child(clip([runTitle(r), r.automationName].filter(Boolean).join(" · "))))
    .child(row().flex_wrap().child(pill(t, r.status)).child(note(t, waitDetail(r), t.dim))));
}

export function list(p, body, t, bots, pick) {
  if (pick) body.child(row().child(p.back(t, { page: "list" })).child("Open chat…"));
  if (!bots.length) body.child(v_flex().flex_none().items_start().px(8).py(12).gap(14)
    .child(div().text_size(13).text_color(t.muted).child("A bot remembers your preferences and handles work on a schedule or when an agent finishes."))
    .child(button(t, "create", "New bot…", () => dialog("new"), { kind: "primary" })));
  for (const b of bots) {
    if (pick) body.child(row().child(avatar(t, b)).child(clip(b.name))
      .child(button(t, "choose-" + b.id, "Open chat", (_e, cx) => p.chat(b, cx))));
    else {
      const box = card(t).child(v_flex().gap(1).child(heading(p, t, b)).child(info(p, t, b)));
      options(p, t, b, box);
      body.child(box.children(questions(p, t, b, b.items.filter(i => i.ask))).children(attention(p, t, b)).children(waits(p, t, b)));
    }
  }
}

export function home(p, body, t, b) {
  body.child(heading(p, t, b, true));
  options(p, t, b, body);
  body.child(row().gap(6).child(button(t, "chat", "Open chat", (_e, cx) => p.chat(b, cx)))
    .child(button(t, "overview", "Settings…", () => dialog("overview", b.id))));
  if (b.missing || b.error || !b.ready || b.setup === "pending" || b.state === b.waiting[0]?.status) body.child(info(p, t, b, true));
  body.children(waits(p, t, b));
  groups(p, body, t, b, attention(p, t, b));
  const jump = (title, image, right, action) => row().id(title).border_t_1().border_color(t.border).px(2).py(9)
    .cursor_pointer().hover(s => s.bg(t.hover)).on_click(action).child(svg(image).size(15).text_color(t.muted))
    .child(clip(title)).child(note(t, right, t.dim)).child(svg(icon("chevron-right")).size(14).text_color(t.muted));
  body.child(v_flex().flex_none()
    .child(jump("Automations", icon("clock"), String(p.detail.value?.rules.length ?? ""), () => dialog("automations", b.id)))
    .child(jump("Chats", "mods/herdr-bots/chat.svg", b.chats.length > 1 ? count(b.chats.length) : b.mainConversation ? "Home Chat" : "", () => p.go({ page: "chats", bot: b.id })))
    .child(jump("Memory", "mods/herdr-bots/book.svg", count(b.memory.chars) + " characters" +
      (b.tidy.status ? " · " + label(b.tidy.status) : ""), () => dialog("memory", b.id))));
}

function trail(p, t, b, back, title) {
  return row().child(p.back(t, back)).child(avatar(t, b, true)).child(clip(b.name + "  /  " + title));
}

export function chats(p, body, t, b) {
  body.child(trail(p, t, b, { page: "home", bot: b.id }, "Chats"));
  const { value, error } = p.detail;
  if (error) body.child(note(t, error, t.blocked));
  if (!value) return;
  body.child(row().child(button(t, "new-chat", "New chat", (_e, cx) => p.newChat(b, cx))).child(note(t, b.info)));
  for (const c of liveChats(value.conversations, b)) {
    const state = c.state === "running" ? "Working" : chatStates[c.state];
    body.child(card(t).id("conversation-" + c.id).cursor_pointer().hover(s => s.bg(t.hover)).on_click((_e, cx) => p.chat(b, cx, c.id))
      .child(row().child(clip(chatTitle(c)).font_semibold())
        .when(feed.unread.has(b.id + "/" + c.id), el => el.child(dot(t.working)))
        .when(!!state, el => el.child(note(t, state, c.state === "running" ? t.working : t.ansi3).flex_none())))
      .child(row().child(clip(agentNames[c.agent] ?? c.agent).text_color(t.dim)).child(note(t, stamp(c.at), t.dim))));
  }
  const runs = value.runs.filter(r => !active(r) || !b.active.some(a => a.item ? a.terminal === r.terminal : a.run?.id === r.id));
  for (const a of b.active) {
    const wait = a.run && b.waiting.find(r => r.id === a.run.id);
    const actions = row().flex_wrap().child(button(t, "live-" + a.terminal, "Open terminal", () => p.terminal(a.terminal, b)));
    const separate = a.status === "waiting_limit" && runs.some(r => r.terminal === a.terminal && r.status === a.status);
    const box = card(t).child(row().child(clip(terminalTitle(a)).font_semibold())
      .when(!separate && a.status !== wait?.status, el => el.child(pill(t, a.status))));
    if (wait) {
      box.child(row().flex_wrap().child(pill(t, wait.status)).child(note(t, waitDetail(wait), t.dim)));
      actions.child(button(t, "open-" + wait.id, "Open run", () => p.go({ page: "journal", bot: b.id, run: wait.id })));
    }
    body.child(box.child(actions));
  }
  for (const run of runs.sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))) {
    const grouped = run.count > 1;
    const name = grouped ? `${explain(run.reason, run.limitNote, run.resumeAt)} · ${count(run.count)} total` : runTitle(run);
    const title = [name, run.automationName].filter(Boolean).join(" · ");
    const open = grouped ? "Open latest run" : "Open run";
    const detail = { page: "journal", bot: b.id, run: run.id };
    body.child(card(t).id("past-" + run.id).cursor_pointer().hover(s => s.bg(t.hover)).on_click(() => p.go(detail))
      .child(row().child(clip(title).font_semibold()).child(pill(t, run.status)))
      .child(row().child(clip(waiting(run) ? resetTime(run.resumeAt) : stamp(run.createdAt)).text_color(t.dim))
        .child(note(t, open, t.working))));
  }
}

export function journal(p, body, t, b) {
  const { value, error } = p.detail;
  const run = value?.run;
  body.child(trail(p, t, b, p.path.back ?? { page: "chats", bot: b.id }, "Chats  /  " + (p.path.run ? runTitle(run) : "Home Chat")));
  if (error) body.child(note(t, error, t.blocked));
  if (!value) return;
  if (run) {
    body.child(row().child(clip(run.automationName || runTitle(run)).text_size(14).font_semibold()).child(pill(t, run.status)));
    body.child(note(t, [stamp(run.startedAt ?? run.createdAt), run.endedAt && stamp(run.endedAt), duration(run)].filter(Boolean).join(" · "), t.dim));
    if (waiting(run)) {
      if (run.resumeAt !== run.interruption?.resetAt) body.child(note(t, explain("limit", run.resumeAt), t.ansi3));
    } else if (run.status === "timeout") body.child(note(t, timeout(), t.blocked));
    else if (run.reason || run.limitNote) body.child(note(t, explain(run.reason || run.limitNote, run.limitNote, run.resumeAt)));
    body.child(div().h(1).bg(t.border));
  }
  const turns = value.journal.filter(e => e.event === "prompt" || e.event === "answer" || e.event === "limit" ||
    e.event === "turn_failed" && !e.run);
  // Codex reports the interruption in the run record, outside the hook journal.
  if (run?.interruption && run.agent.agent === "codex") {
    const i = turns.map(e => e.turn).lastIndexOf(run.interruption.turn);
    turns.splice(i + 1, 0, { ...run.interruption, event: "limit" });
  }
  if (!turns.length && !run) body.child(note(t, "No results"));
  const authors = { owner: "You", agent: "Agent", job: "Job", event: "Event", schedule: "Schedule", worker: "Worker" };
  for (const [i, e] of turns.entries()) {
    if (e.event === "turn_failed") {
      body.child(note(t, stamp(e.at) + " · " + explain(e.reason), t.blocked));
      continue;
    }
    if (e.event === "limit") {
      const reset = e.resetAt && !e.resetAt.startsWith("0001-") ? " · Reset " + resetTime(e.resetAt) : "";
      body.child(note(t, stamp(e.at) + " · Limit reached" + reset, t.ansi3));
      continue;
    }
    const answer = e.event === "answer";
    const resumed = e.origin === "job" && e.text.startsWith("[herdr-bots job: continue ");
    // Only the latest Codex interruption carries a timestamp.
    if (resumed && run?.agent.agent === "codex" && turns[i - 1]?.event !== "limit")
      body.child(note(t, "Limit reached", t.ansi3));
    const author = answer ? b.name : resumed ? "Resumed after reset" : run?.automationName || authors[e.origin];
    body.child(v_flex().flex_none().gap(7).my(3).pl(12).border_l_2().border_color(answer ? t.working : t.input)
      .child(row().when(answer, el => el.child(avatar(t, b, true)))
        .child(clip(author).font_semibold()).child(note(t, stamp(e.at), t.dim)))
      .child(div().child(resumed ? e.text.slice(e.text.indexOf("\n") + 1) : e.text))
      .when(answer && e === turns.at(-1), el => el.children(p.files(t, run))));
  }
}
