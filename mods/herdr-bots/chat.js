import { div, svg } from "gpui-kit";
import { h_flex, Popover, ScrollHandle, TextareaState, TextView, v_flex } from "gpui-base";
import { home, readTextFile, run, setShared, shared, window } from "herdr";
import { activeChat as active, feed, selectedChat, snapshotFile } from "./button.js";
import { answer, botModels, cli, desktop, root, runDoctor, runFile } from "./cli.js";
import { attach, composer, queue } from "./composer.js";
import { MODS } from "./contracts.js";
import { botTabs, dialog } from "./open.js";
import { sameProfile } from "./agents.js";
import { Picker, pill } from "./picker.js";
import * as question from "./question.js";
import { explain, failure, KEYS as PANEL, resetTime, stamp, tabId } from "./state.js";
import { attempt, questionKey, readPage, summary, transcript, turnTitle } from "./transcript.js";
import { button, iconButton, note, spinner, split } from "./ui.js";
import { avatar, card, clip, doctorReport, dot, icon, link, row, trust } from "./widgets.js";

const states = {
  checking: "Checking setup", trust: "Needs permission", waiting_login: "Sign in required", unsupported: "Chat unavailable",
  queued: "Queued", question: "Needs you", stopping: "Stopping", draining: "Finishing",
  waiting_limit: "Usage limit reached", reconciling: "Checking progress", interrupted: "Interrupted",
  error: "Needs attention", stopped: "Daemon stopped",
};
const names = { codex: "Codex", claude: "Claude Code", pi: "Pi" };
const PREFETCH = 600;
const taken = "The bot has already taken this message.";
const column = () => v_flex().w_full().max_w(760).min_w(0).px(20).flex_none();
const bottom = s => s.offset().y + s.viewport_size().height >= s.content_size().height - 2;
const address = tab => ["-bot", tab.owner, "-conversation", tab.conversation];
const target = s => ["-run", s.run, "-attempt", String(s.attempt)];
// set needs empty values to drop an earlier model, send starts from the agent's defaults.
const profileFlags = ({ agent, model, effort }, all = false) => ["-agent", agent,
  ...all || model ? ["-model", model ?? ""] : [], ...all || effort ? ["-effort", effort ?? ""] : []];
const uuid = () => "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, c => {
  const n = Math.floor(Math.random() * 16);
  return (c === "x" ? n : n & 3 | 8).toString(16);
});

function unread(id, value) {
  if (feed.unread.has(id) === value) return;
  if (value) feed.unread.add(id);
  else feed.unread.delete(id);
  setShared(PANEL.botsTick, Date.now());
}

const lastOf = (rows, match) => rows.filter(match).at(-1);
const rowKey = r => r?.key ?? r?.pos;

export class Conversation {
  files = [];
  pick = null;
  editing = null;
  picker = null;
  scroll = ScrollHandle.new();
  events = [];
  pending = new Map();
  expanded = new Set();
  pages = new Map();
  version = 0;
  filled = 0;
  follow = true;
  truncated = false;

  doctor(cx, fix = false) {
    if (this.checking) return;
    this.checking = true;
    this.doctorError = "";
    cx.spawn(async cx => {
      try { this.report = await runDoctor(this.tab.owner, fix); }
      catch (e) { this.doctorError = failure(e); }
      this.checking = false;
      cx.notify();
    });
    cx.notify();
  }

  constructor(tab) {
    this.tab = tab;
    this.id = tabId(tab);
    this.input = TextareaState.new({ placeholder: `Message ${tab.title}…` });
    this.input.set_auto_grow(2, 12);
    this.input.on("focus", (_e, cx) => { this.typing = true; cx.notify(); });
    this.input.on("blur", (_e, cx) => { this.typing = false; cx.notify(); });
    this.input.on("change", (_e, cx) => { this.version++; cx.notify(); });
  }

  page(through, before, after) {
    return readPage((end, prev, next) => cli("chats show", ...address(this.tab), "-limit", "48",
      ...end ? ["-through", end] : [], ...prev ? ["-before", prev] : [], ...next ? ["-after", next] : []),
    through, before, after);
  }

  async update(current) {
    const data = await readTextFile(root() + "/state/pub/" + snapshotFile(this.tab));
    if (!current()) return;
    const s = data && JSON.parse(data), old = this.snapshot;
    if (s && (s.bot !== this.tab.owner || s.conversation !== this.tab.conversation)) throw new Error("Wrong conversation");
    const restart = old && s && old.revision.split(":")[0] !== s.revision.split(":")[0];
    if (s && old && !restart && s.revision < old.revision) return;
    const changed = !this.through || !s || s.through !== this.through || restart;
    if (changed) {
      const page = await this.page(s?.through, null, this.through);
      if (!current()) return;
      if (!this.events.length) {
        this.first = page.first;
        this.older = page.older;
      }
      this.through = page.through;
      this.truncated ||= page.truncated;
      this.events.push(...page.events);
      for (const e of page.events) if (e.event === "message") this.pending.delete(e.messageId);
    }
    if (!s) throw new Error("Waiting for the bot’s status. Your conversation is saved.");
    const q = s.questions?.[0];
    if (this.question && (!q || this.question.key !== questionKey({ ...s, ...q }))) this.clearQuestion();
    if (q && !this.question && this.stopping !== attempt(s)) {
      const key = questionKey({ ...s, ...q });
      const fields = q.fields ?? this.events.find(e => e.event === "question" && questionKey(e) === key)?.fields;
      if (!fields?.length) throw new Error("The question is incomplete. Reload the conversation.");
      this.question = question.open({ ...q, fields }, key, f => {
        const input = question.answerInput(f);
        input.on("change", (_e, cx) => {
          const field = this.question?.fields.find(x => x.input === input);
          if (field && input.value().trim()) field.picked = null;
          cx.notify();
        });
        input.on("submit", (_e, cx) => {
          const field = this.question?.fields[this.question.index];
          if (field?.input === input && question.answers(field).length && question.advance(this.question)) this.control(cx, "answer", this.question);
          cx.notify();
        });
        return input;
      });
    }
    // The bot can take a message while the owner edits it. The new text becomes a draft.
    if (this.editing && !s.queue?.some(q => q.messageId === this.editing.messageId)) {
      const { draft, text } = this.editing;
      if (this.input.value() === text) this.input.set_value(draft);
      this.editing = null;
      this.actionError = taken;
    }
    for (const [id, p] of this.pending) {
      const waits = s.queue?.some(q => q.messageId === id);
      // Once queued, a message either reaches the journal or was withdrawn.
      if (p.queued && !waits) this.pending.delete(id);
      p.queued ||= waits;
    }
    this.snapshot = s;
    this.error = "";
    if (changed || old?.revision !== s.revision) this.received();
  }

  received() {
    this.follow = bottom(this.scroll);
    unread(this.id, !this.follow || active() !== this.id);
  }

  earlier(cx) {
    if (this.loading || !this.older) return;
    this.loading = true;
    cx.spawn(async cx => {
      try {
        const page = await this.page(this.through, this.first);
        const visible = transcript(this.events, this.snapshot, this.pending);
        this.anchor = { key: rowKey(visible[0]), y: this.scroll.offset().y, height: this.scroll.viewport_size().height };
        this.events.unshift(...page.events);
        this.first = page.first;
        this.older = page.older;
        this.truncated ||= page.truncated;
        this.historyError = "";
      } catch (e) { this.historyError = failure(e); }
      this.loading = false;
      cx.notify();
    });
  }

  clearQuestion() {
    for (const f of this.question?.fields ?? []) f.input.release();
    this.question = null;
  }

  send(cx, retry = false) {
    if (this.editing) return this.saveEdit(cx);
    if (!this.enabled() || this.sending) return;
    const text = this.input.value(), files = [...this.files], { pick } = this;
    if (!retry && !text.trim() && !files.length) return;
    const same = this.retry && !this.retry.fresh && this.retry.text === text && this.retry.files.join("\0") === files.join("\0") && sameProfile(this.retry.pick, pick);
    this.deliver(cx, retry || same ? this.retry : { text, files, pick, version: this.version, messageId: uuid() });
  }

  // A lost agent session goes on in a new one, with the request that did not get through.
  resume(cx) {
    const failed = lastOf(this.events, e => e.event === "final"), ask = this.events.find(e => e.event === "message" && e.run === failed?.run);
    if (this.sending || !ask) return;
    this.deliver(cx, { text: ask.text, files: (ask.files ?? []).map(name => runFile(ask.run, name, "input")), pick: null, fresh: true, version: null, messageId: uuid() });
  }

  deliver(cx, request) {
    this.sending = true;
    this.sendError = this.actionError = "";
    cx.spawn(async cx => {
      const { text, files, pick, fresh, messageId } = request;
      try {
        const result = await cli("send", ...address(this.tab), "-message-id", messageId, "-via", "panel", "-text", text,
          ...files.flatMap(path => ["-file", path]), ...pick ? profileFlags(pick) : [], ...fresh ? ["-fresh"] : []);
        if (result.messageId !== messageId || result.conversation !== this.tab.conversation)
          throw new Error("Delivery unconfirmed");
        if (!this.events.some(e => e.messageId === messageId)) this.pending.set(messageId, { ...request, files: files.map(path => split(path)[1]), at: new Date().toISOString() });
        this.retry = null;
        if (this.version === request.version && this.input.value() === text) this.input.set_value("");
        if (!fresh) this.files = this.files.filter(path => !files.includes(path));
        if (sameProfile(this.pick, pick)) this.pick = null;
        this.follow = true;
        this.received();
      } catch (e) {
        // A withdrawn message keeps its ID, so the same text needs a new one.
        this.retry = e.code === 4 ? null : request;
        this.sendError = e.code === 4 ? "This message was removed from the queue. Send it again as a new one." : failure(e);
      }
      this.sending = false;
      cx.notify();
    });
  }

  edit(cx, q) {
    this.editing = { messageId: q.messageId, draft: this.editing?.draft ?? this.input.value(), text: q.text };
    this.actionError = "";
    this.input.set_value(q.text);
    this.input.focus();
    cx.notify();
  }

  cancelEdit(cx) {
    this.input.set_value(this.editing.draft);
    this.editing = null;
    cx.notify();
  }

  saveEdit(cx) {
    const { messageId } = this.editing, text = this.input.value();
    if (!text.trim()) return;
    this.change(cx, messageId, "edit", text);
    this.cancelEdit(cx);
  }

  withdraw(cx, q) { this.change(cx, q.messageId, "rm"); }

  change(cx, messageId, action, text = "") {
    this.actionError = "";
    cx.spawn(async cx => {
      try { await cli("queue " + action, ...address(this.tab), "-message-id", messageId, ...text ? ["-text", text] : []); }
      catch (e) {
        this.actionError = e.code === 4 ? taken : failure(e);
        // The refused text goes back to the owner, ahead of the draft.
        if (text && !this.editing) this.input.set_value([text, this.input.value()].filter(v => v.trim()).join("\n\n"));
      }
      if (selectedChat() === this.id) feed.chat?.refresh();
      cx.notify();
    });
  }

  stopped() { return feed.stopped; }

  halting() { return this.stopping === attempt(this.snapshot); }

  agentName(key) { return this.picker?.name(key) ?? names[key] ?? key; }

  bot() { return feed.status?.bots.find(b => b.id === this.tab.owner); }

  main() { return this.bot()?.mainConversation === this.tab.conversation; }

  // Home Chat follows the bot's own agent. A separate run keeps its own.
  profile() {
    const s = this.snapshot, queued = lastOf(s?.queue ?? [], q => q.choice)?.choice;
    return queued ?? (this.main() ? this.bot()?.agent : null) ?? s?.profile ?? this.bot()?.agent;
  }

  choose(cx, profile) {
    const current = this.profile();
    this.pick = sameProfile(profile, current) ? null : profile;
    // Without access to the current agent a message cannot carry the pick.
    if (!this.pick || !["waiting_login", "unsupported"].includes(this.state())) return cx.notify();
    this.actionError = "";
    cx.spawn(async cx => {
      try {
        await cli("set", "-bot", this.tab.owner, ...profileFlags(profile, true));
        this.pick = null;
      } catch (e) { this.actionError = failure(e); }
      feed.chat?.refresh();
      cx.notify();
    });
  }

  state() {
    if (feed.stopped) return "stopped";
    const d = this.snapshot?.diagnosis;
    if (d && !d.trusted) return "trust";
    if (d?.code === "interrupted") return "interrupted";
    if (d?.code === "unsupported") return "unsupported";
    return this.snapshot?.state ?? "checking";
  }

  enabled() {
    return this.snapshot && !this.error && !["trust", "waiting_login", "unsupported", "stopped", "reconciling"].includes(this.state());
  }

  control(cx, action, q = null) {
    const s = this.snapshot;
    if (selectedChat() !== this.id || this.busy === action) return;
    let task;
    if (action === "answer") {
      if (q !== this.question || q.sent || this.error || feed.stopped || this.stopping === attempt(s)) return;
      const values = q.fields.map(f => [f.id, question.answers(f)]);
      if (values.some(([, a]) => !a.length)) return;
      q.sent = true;
      task = () => answer([...address(this.tab), ...target(s), "-question", q.id], Object.fromEntries(values), q.fields.some(f => f.secret));
    } else if (action === "stop") {
      if (!s.canStop || this.stopping === attempt(s)) return;
      this.stopping = attempt(s);
      this.clearQuestion();
      task = () => cli("stop", ...address(this.tab), ...target(s));
    } else {
      task = () => cli("chat", "-bot", this.tab.owner, ...action === "trust" ? ["-trust"] : []);
    }
    this.busy = action;
    this.actionError = "";
    cx.spawn(async cx => {
      try {
        await task();
      } catch (e) {
        if (q === this.question && q) {
          // A delivered answer makes the next attempt stale, so trying again is safe.
          if (e.code === 4) q.closed = true;
          else q.sent = false;
        }
        if (action === "stop" && this.stopping === attempt(s)) this.stopping = null;
        this.actionError = e.code === 4 ? "This request has already closed." : failure(e);
      }
      if (this.busy === action) this.busy = "";
      if (selectedChat() === this.id) feed.chat?.refresh();
      cx.notify();
    });
  }
}

export class Chat {
  conversations = new Map();

  constructor(cx) {
    feed.chat = this;
    this.asking = cx.focus_handle();
    cx.bind_keys([
      { context: "BotMessage", keystroke: "enter", action: "BotSend" },
      { context: "BotMessage", keystroke: "shift-enter", action: "BotNewline" },
      { context: "BotMessage", keystroke: "escape", action: "BotStop" },
    ]);
  }

  refresh() {
    this.dirty = true;
  }

  close() {
    this.timer?.cancel();
    if (feed.chat === this) feed.chat = null;
    for (const c of this.conversations.values()) {
      c.clearQuestion();
      c.input.release();
      c.scroll.release();
      c.picker?.close();
    }
  }

  reload(cx) {
    const c = this.current;
    if (!c) return;
    // A window that is just opening counts as hidden. Read once it shows.
    if (c.reading || active() !== c.id) { this.dirty = true; return; }
    this.dirty = false;
    c.reading = true;
    cx.spawn(async cx => {
      const current = () => this.current === c && active() === c.id, asked = c.question;
      try {
        await c.update(current);
        // The question replaces the composer, so it takes over the keyboard and gives it back.
        if (c.question !== asked && current()) {
          if (c.question && c.typing) c.question.fields[0].options?.length ? this.asking.focus() : c.question.fields[0].input.focus();
          else if (asked && !c.question) c.input.focus();
        }
      } catch (e) {
        if (current()) c.error = failure(e, snapshotFile(c.tab));
      }
      c.reading = false;
      if (!current()) { this.dirty = true; return; }
      cx.notify();
    });
  }

  // Between snapshots only the turn's clock moves and older messages load ahead of the reader.
  tick(cx) {
    const c = this.current;
    if (!c || active() !== c.id) return;
    const draft = c.main() && !c.editing && feed.messages.get(c.tab.owner);
    if (draft) {
      feed.messages.delete(c.tab.owner);
      const text = [c.input.value().trimEnd(), draft].filter(Boolean).join("\n\n");
      c.input.set_value(text);
      c.input.focus();
      c.input.set_selected_range({ start: text.length, end: text.length });
    }
    const second = Math.floor(Date.now() / 1000);
    if (c.snapshot?.canStop && this.second !== second) { this.second = second; cx.notify(); }
    if (!c.older || c.loading || c.historyError || c.anchor) return;
    const { height } = c.scroll.viewport_size(), all = c.scroll.content_size().height;
    if (height && (all <= height ? c.filled < 4 : !c.follow && c.scroll.offset().y < PREFETCH)) {
      if (all <= height) c.filled++;
      c.earlier(cx);
    }
  }

  select(tab, cx) {
    const id = tabId(tab);
    if (!this.conversations.has(id)) this.conversations.set(id, new Conversation(tab));
    this.current = this.conversations.get(id);
    this.current.input.focus();
    if (!this.timer) this.timer = cx.timer.every(80, cx => {
      if (!selectedChat()) {
        this.timer.cancel();
        this.timer = this.current = null;
      } else if (!window()?.visible) this.dirty = true;
      else if (this.dirty) this.reload(cx);
      else this.tick(cx);
    });
    this.reload(cx);
    cx.notify();
  }

  render(t, cx) {
    shared(PANEL.botsTick);
    const id = selectedChat();
    const tab = id && botTabs().find(x => tabId(x) === id);
    const c = this.current;
    if (!tab || c?.id !== id) {
      if (tab) cx.timer.after(0, cx => { if (selectedChat() === id && this.current?.id !== id) this.select(tab, cx); });
      else this.current = null;
      return div().size_full().bg(t.background);
    }
    const b = c.bot() ?? { id: tab.owner, name: tab.title };
    const s = c.snapshot ?? {}, state = c.state();
    const rows = transcript(c.events, s, c.pending);
    const info = diagnosis(t, c);
    const centered = !rows.length && (state === "trust" || state === "waiting_login");
    const asking = c.question && !c.question.closed && !feed.stopped && !c.error;
    const scroll = v_flex().id("feed-" + id).flex_1().min_h(c.report || asking ? "40%" : 0).items_center().overflow_y_scrollbar().track_scroll(c.scroll)
      .on_mouse_down("left", () => { c.follow = false; })
      .on_scroll_wheel((_e, cx) => {
        c.follow = false;
        cx.timer.after(40, cx => {
          if (active() === id && bottom(c.scroll)) { c.follow = true; unread(id, false); cx.notify(); }
        });
      });
    let index = 0;
    if (c.older) {
      scroll.child(row().h(40).child(c.historyError ? button(t, "older", "Couldn’t load earlier messages. Retry", (_e, cx) => { c.historyError = ""; c.earlier(cx); })
        : c.loading ? spinner(t) : div()));
      index++;
    }
    if (c.truncated) { scroll.child(note(t, "Some earlier messages are unavailable.")); index++; }
    if (centered) {
      scroll.child(column().flex_1().justify_center().py(16).child(info));
      index++;
    } else if (!rows.length && !c.error && ["checking", "idle", "running"].includes(state)) {
      scroll.child(column().flex_1().justify_center().items_center().gap(10).pt(60).child(avatar(t, b).size(44).rounded(12).text_size(20))
        .child(div().text_size(16).font_semibold().child(b.name))
        .child(note(t, state === "idle" ? "Send a message to get started." : "Preparing your conversation…")));
      index++;
    }
    const latest = lastOf(rows, r => r.event === "final");
    for (const r of rows) {
      const key = rowKey(r);
      if (c.anchor?.key === key) {
        // Overlap a viewport-sized spacer with the previous first row.
        const { height, y } = c.anchor;
        const shift = y - 40;
        scroll.child(div().flex_none().h(height).mt(shift).mb(-height - shift));
        c.scroll.scroll_to_item(index++);
      }
      const block = column().pt(r.event === "message" ? 16 : r.event === "turn" ? 0 : 10).child(message(t, r, c, r === latest));
      if (r === rows.at(-1)) block.id("last-" + id).on_size_change((_size, cx) => {
        if (c.follow && !bottom(c.scroll)) { c.scroll.scroll_to_item(index); cx.notify(); }
      });
      scroll.child(block);
      index++;
    }
    scroll.child(div().flex_none().h(20));
    if (c.anchor) c.follow = false;
    if (c.follow) c.scroll.scroll_to_item(index);
    c.anchor = null;
    const footer = column().flex_initial().min_h(0).gap(8).pb(14).pt(6);
    if (feed.unread.has(id)) footer.child(button(t, "latest", "New messages ↓", () => {
      c.follow = true;
      unread(id, false);
    }).self_center());
    if (info && !centered) footer.child(info);
    if (s.warning) footer.child(note(t, explain(s.warning), t.ansi3));
    if (c.actionError) footer.child(note(t, c.actionError, t.blocked));
    if (c.sendError) footer.child(row().child(note(t, c.sendError, t.blocked).flex_1())
      .when(!!c.retry, el => el.child(button(t, "retry-send", "Retry send", (_e, cx) => c.deliver(cx, c.retry), { disabled: !c.enabled() || c.sending }))));
    footer.children([queue(t, c)].filter(Boolean));
    footer.child(asking ? question.render(t, c.question, { handle: this.asking, submit: cx => c.control(cx, "answer", c.question), stop: cx => c.control(cx, "stop") })
      : composer(t, c, id, agentPill(t, c, b)));
    return v_flex().size_full().bg(t.background).text_color(t.foreground).text_size(13)
      .on_drop((e, cx) => { attach(c, e.paths); cx.notify(); })
      .child(header(t, c, b, state))
      .when(!!c.doctorError, el => el.child(note(t, c.doctorError, t.blocked).px(18)))
      .when(!!c.report, el => el.child(v_flex().id("doctor-report").flex_initial().min_h(0).overflow_y_scrollbar().px(18).py(8)
        .child(doctorReport(t, c.report, cx => c.doctor(cx, true), !!c.checking, () => { c.report = null; }))))
      .child(scroll)
      .child(v_flex().items_center().flex_initial().min_h(0).child(footer));
  }
}

function agentPill(t, c, b) {
  const s = c.snapshot ?? {}, profile = c.pick ?? c.profile() ?? {};
  const actual = [s.diagnosis?.actualProfile, s.actualProfile].find(p => p?.agent === profile.agent);
  const model = profile.model || actual?.model, effort = profile.effort || !profile.model && actual?.effort;
  const known = c.picker?.catalog.model({ agent: profile.agent, model })?.name;
  const title = known ?? (model && model === s.diagnosis?.actualProfile?.model && s.diagnosis.modelName || model);
  const label = [c.agentName(profile.agent), title, effort].filter(Boolean).join(" · ");
  return pill(t, { picker: c.picker, label, next: !!c.pick, bot: b, disabled: !c.main(),
    show: cx => {
      c.picker ??= new Picker(cx, args => botModels(c.bot(), args), (cx, p) => c.choose(cx, p));
      c.picker.show(cx, c.profile(), c.pick);
    },
    hide: () => { c.picker.open = false; } });
}

function header(t, c, b, state) {
  const s = c.snapshot ?? {}, d = s.diagnosis;
  const busy = ["checking", "draining", "stopping", "reconciling"].includes(state);
  const login = { signed_in: "Signed in", signed_out: "Sign in required", not_required: "No sign-in required" }[d?.login];
  const item = (id, text, action) => div().id(id).px(8).py(5).rounded(5).cursor_pointer().role("menu_item").hover(h => h.bg(t.hover))
    .on_click((_e, cx) => { c.menu = false; action(cx); cx.notify(); }).child(text);
  const menu = () => v_flex().w(280).p(6).gap(1).rounded(9).border_1().border_color(t.border).bg(t.popover).text_color(t.foreground).text_size(12)
    .when(!!d?.home, el => el.child(v_flex().px(8).py(5).gap(2).child(clip(d.home.replace(home() + "/", "~/")).flex_none().w_full())
      .child(note(t, ["Full permissions", login].filter(Boolean).join(" · ")))).child(div().h(1).my(4).bg(t.border)))
    .child(item("doctor", c.checking ? "Checking…" : "Run doctor", cx => c.doctor(cx)))
    .child(item("settings", "Settings…", () => dialog("overview", b.id)))
    .when(!!b.slug, el => el.child(item("reveal-home", window()?.platform === "macos" ? "Show in Finder" : "Open folder", cx =>
      cx.spawn(async () => { try { await desktop(root() + "/bots/" + b.slug); } catch (e) { c.actionError = failure(e); } }))));
  return row().h(42).px(14).gap(8).border_b_1().border_color(t.border).child(avatar(t, b, true).size(20))
    .child(div().min_w(0).truncate().font_semibold().child(b.name))
    .child(div().min_w(0).flex_1().truncate().text_color(t.muted).child(s.title && s.title !== b.name ? s.title : "Home Chat"))
    .when(!!states[state], el => el.child(busy ? spinner(t) : dot(t.ansi3))
      .child(note(t, state === "draining" && s.status === "done" ? "Finishing" : states[state])))
    .child(Popover.new("chat-menu").anchor("top_right").open(!!c.menu).on_open_change((open, cx) => { c.menu = open; cx.notify(); })
      .trigger(h_flex().id("chat-menu-button").size(26).justify_center().items_center().rounded(6).role("button").accessibility_label("Chat menu")
        .tooltip("Chat menu").text_color(t.muted).cursor_pointer().hover(h => h.bg(t.hover)).child("⋯"))
      .when(!!c.menu, el => el.content(menu())));
}

function diagnosis(t, c) {
  const state = c.state(), s = c.snapshot, d = s?.diagnosis;
  const box = card(t);
  if (state === "stopped") return box.child(row().child(clip("Bots daemon stopped").font_semibold())
    .child(button(t, "start", "Start", () => run(MODS.bots + ".start")))).child(note(t, feed.problem || "Your conversation is saved."));
  if (state === "trust") box.child(trust(t, d.home));
  else if (c.error) box.child(note(t, c.error, t.blocked));
  else if (state === "waiting_limit") return box.child(note(t, "Usage limit reached" + (s.resetAt ? " · Resets " + resetTime(s.resetAt) : ""), t.ansi3));
  else if (state === "error" && s.reason === "session_lost") return box.child(note(t, explain(s.reason) + " A new session gets this conversation from the journal." + (s.queue?.length ? " Waiting messages follow." : "")))
    .child(row().child(button(t, "continue", "Continue from history", (_e, cx) => c.resume(cx), { kind: "primary", disabled: c.sending })));
  else if (state === "waiting_login") box.child(div().font_semibold().child("Sign in to continue")).child(note(t, (d.action || "Sign in to the agent in a terminal.") + " You can also choose another agent below."));
  else if (state === "unsupported") return box.child(note(t, "This agent doesn’t support bot chat. Choose another one below."));
  // The turn's own line in the feed already says what went wrong.
  else if (state === "error" && d?.code !== "turn_failed") {
    box.child(note(t, explain(d?.message || "The agent could not start."), t.blocked));
    if (d?.action) box.child(note(t, d.action));
  }
  else return;
  if (d?.saved) box.child(note(t, "Your bot folder is saved."));
  return box.child(row().child(button(t, "retry", state === "trust" ? "Allow and start" : "Retry",
    (_e, cx) => c.control(cx, state === "trust" ? "trust" : "retry"), { kind: "primary", disabled: !!c.busy })));
}

const toggle = (c, id) => (_e, cx) => { if (!c.expanded.delete(id)) c.expanded.add(id); cx.notify(); };

// disclosure is one faint line that opens what it stands for.
function disclosure(t, c, id, label, { glyph = null, failed = false, live = false } = {}) {
  const open = c.expanded.has(id);
  return h_flex().id(id).min_h(22).gap(6).items_center().cursor_pointer().role("button")
    .text_color(failed ? t.blocked : live ? t.foreground : t.muted).hover(s => s.text_color(t.foreground)).on_click(toggle(c, id))
    .when(!!glyph, el => el.child(svg(glyph).size(14).flex_none()))
    .child(div().min_w(0).truncate().child(label))
    .child(svg(icon(open ? "chevron-down" : "chevron-right")).size(13).flex_none());
}

const glyphs = { command: icon("terminal"), file: icon("square-pen"), web: icon("search"), search: icon("search"), read: icon("file-text"),
  skill: "mods/herdr-bots/book.svg", agent: "mods/herdr-bots/bot.svg", tool: "mods/herdr-bots/tool.svg" };

function steps(t, c, group, id) {
  const { steps } = group, one = steps.length === 1, failed = steps.filter(s => s.failed).length;
  const label = summary(steps) + (failed && !one ? ` · ${failed} failed` : "");
  const box = v_flex().gap(4).child(disclosure(t, c, id, label, { glyph: glyphs[steps[0].type], failed: one && failed > 0, live: steps.at(-1).running }));
  if (!c.expanded.has(id)) return box;
  const inner = v_flex().pl(20).gap(4);
  for (const step of steps) {
    const own = one ? id : id + "/" + step.pos;
    if (!one) inner.child(disclosure(t, c, own, step.title, { glyph: glyphs[step.type], failed: step.failed }));
    if (!c.expanded.has(own)) continue;
    const code = (text, color) => div().id(own + "/" + color).max_h(260).overflow_y_scrollbar().p(8).rounded(8).border_1().border_color(t.border).bg(t.surface)
      .font_family("monospace").text_size(12).text_color(color === "error" ? t.blocked : t.foreground).child(text);
    if (step.command && step.input) inner.child(code(step.input, "input"));
    if (step.output) inner.child(code(step.output, "output"));
    if (step.error) inner.child(code(step.error, "error"));
    if (!step.output && !step.error && !(step.command && step.input)) inner.child(note(t, "No output"));
  }
  return box.child(inner);
}

function turnRow(t, r, c, id) {
  const title = turnTitle(r), open = r.live || c.expanded.has(id);
  const box = v_flex().gap(8);
  if (!r.live && r.details.length) box.child(disclosure(t, c, id, title));
  else box.child(h_flex().id(id).min_h(22).text_color(t.muted).child(title));
  if (!open) return box;
  for (const [i, e] of r.details.entries()) {
    const key = id + "/" + (e.pos ?? i);
    if (e.steps) box.child(steps(t, c, e, key));
    else if (e.event === "note") box.child(note(t, e.text, e.error ? t.ansi3 : t.muted));
    else if (e.text) messageText(t, { ...e, partial: r.live && e === r.details.at(-1) && e.partial }, c, key, box);
  }
  // The last line always says what the agent is doing now.
  const last = r.details.at(-1), writing = last && !last.steps && last.partial;
  if (r.live && !writing) box.child(h_flex().gap(6).items_center().min_h(22).child(spinner(t, 13))
    .child(c.halting() ? "Stopping…" : last?.steps?.at(-1).running ? last.steps.at(-1).title.split("\n")[0].slice(0, 120) : c.snapshot.state === "question" ? "Waiting for your answer…" : "Thinking…"));
  return box;
}

// Long requests fold like in Orca, about nine lines high.
const long = text => text.length > 900 || text.split("\n").length > 10;
// Markdown joins lines that the owner kept apart.
const lines = text => text.split("```").map((part, i) => i % 2 ? part : part.replaceAll("\n", "  \n")).join("```");

function actions(t, r, c, id, text, shown) {
  const visible = shown || c.hovered === id;
  return h_flex().h(22).ml(-4).gap(4).items_center().when(!visible, el => el.invisible())
    .child(iconButton(t, "copy-" + id, c.copied === id ? icon("check") : "mods/herdr-bots/copy.svg", c.copied === id ? "Copied" : "Copy", (_e, cx) => {
      cx.write_to_clipboard(text);
      c.copied = id;
      cx.timer.after(1500, cx => { if (c.copied === id) { c.copied = ""; cx.notify(); } });
    }).size(22))
    .when(!!r.at, el => el.child(note(t, stamp(r.at), t.dim)));
}

const hover = (c, id) => (over, cx) => {
  if (over) c.hovered = id;
  else if (c.hovered === id) c.hovered = "";
  cx.notify();
};

function attachments(t, r, c, folder, box) {
  for (const file of r.files ?? []) {
    const name = split(file)[1];
    if (r.filesUnavailable) {
      box.child(note(t, name + " · File removed"));
      continue;
    }
    if (r.sending) { box.child(note(t, name)); continue; }
    const path = runFile(r.run, file, folder);
    const open = reveal => (_e, cx) => cx.spawn(async cx => {
      c.actionError = "";
      try { await desktop(path, reveal); } catch (e) { c.actionError = failure(e); }
      cx.notify();
    });
    box.child(row().child(link(t, path, name, open(false)).flex_1())
      .when(folder === "files", el => el.child(button(t, "reveal-" + path, window().platform === "macos" ? "Show in Finder" : "Open folder", open(true)))));
  }
}

function message(t, r, c, latest) {
  const id = c.id + "/" + rowKey(r);
  if (r.event === "turn") return turnRow(t, r, c, id);
  if (r.event === "note") return note(t, r.text, r.error ? t.ansi3 : t.muted);
  if (r.event === "switch") {
    const { handoff: h } = r, count = h && `${h.messages} earlier message${h.messages === 1 ? "" : "s"} passed on` + (h.omitted ? ", long history shortened" : "");
    return h_flex().gap(10).items_center().child(div().flex_1().h(1).bg(t.border))
      .child(note(t, [r.reason === "fresh" ? `New ${c.agentName(r.agent)} session` : "Switched to " + c.agentName(r.agent), count].filter(Boolean).join(" · ")))
      .child(div().flex_1().h(1).bg(t.border));
  }
  if (r.sourceTitle) {
    const box = v_flex().gap(6).child(disclosure(t, c, id, r.sourceTitle));
    if (c.expanded.has(id)) { messageText(t, r, c, id, box); attachments(t, r, c, "input", box); }
    return box;
  }
  if (r.event === "message") {
    const bubble = v_flex().min_w(0).gap(6).px(13).py(9).rounded(12).border_1().border_color(t.border).bg(t.raised);
    const fold = long(r.text) && !c.expanded.has(id), text = v_flex().min_w(0);
    if (r.text) messageText(t, r, c, id, text);
    bubble.child(fold ? div().max_h(176).overflow_hidden().child(text) : text);
    if (long(r.text)) bubble.child(button(t, "fold-" + id, fold ? "Show full message" : "Show less", toggle(c, id)).self_end());
    attachments(t, r, c, "input", bubble);
    return v_flex().id("own-" + id).max_w("82%").self_end().items_end().gap(2).on_hover(hover(c, id)).when(!!r.sending, el => el.opacity(0.6))
      .child(bubble).child(actions(t, r, c, id, r.text, false));
  }
  const box = v_flex().id("reply-" + id).gap(6).flex_none().on_hover(hover(c, id));
  if (r.text) messageText(t, r, c, id, box);
  if (r.event === "final") attachments(t, r, c, "files", box);
  if (r.partial) box.child(note(t, "Partial reply", t.muted));
  return r.text ? box.child(actions(t, r, c, id, r.text, latest)) : box;
}

function messageText(t, r, c, id, box) {
  const n = 12000, count = Math.ceil(r.text.length / n);
  const page = Math.min(c.pages.get(id) ?? (r.event === "text" ? count - 1 : 0), count - 1);
  const boundary = i => i + (r.text.charCodeAt(i) >= 0xdc00 && r.text.charCodeAt(i) <= 0xdfff ? 1 : 0);
  const text = r.text.slice(boundary(page * n), boundary((page + 1) * n));
  box.child(TextView.markdown(id + "/" + page, r.event === "message" ? lines(text) : text).raw_html(false).selectable(true).scrollable(false));
  if (count > 1) box.child(row().child(button(t, id + "-prev", "Previous", () => c.pages.set(id, page - 1), { disabled: !page }))
    .child(note(t, (page + 1) + " of " + count))
    .child(button(t, id + "-next", "Next", () => c.pages.set(id, page + 1), { disabled: page + 1 === count })));
}
