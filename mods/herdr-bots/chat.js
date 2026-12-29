import { div, image, svg, View } from "gpui-kit";
import { h_flex, Popover, Scrollbar, ScrollHandle, TextareaState, TextView, v_flex } from "gpui-base";
import { exec, home, readTextFile, run, setShared, settings, shared, spaces, theme, window } from "herdr";
import { activeChat, feed, owner, selectedChat, snapshotFile } from "./button.js";
import { answer, botModels, cli, desktop, root, runDoctor, runFile } from "./cli.js";
import { pasteImage, previewImage } from "./clipboard.js";
import { attach, composer, queue } from "./composer.js";
import { MODS } from "./contracts.js";
import { onMain } from "./navigation.js";
import { botTabs, dialog, openChat, openProject } from "./open.js";
import { sameProfile } from "./agents.js";
import { Picker, pill } from "./picker.js";
import { chatTab, uuid } from "./project.js";
import * as question from "./question.js";
import { agentNames, chatStates, chatTitle, explain, failure, KEYS as PANEL, resetTime, stamp, tabId } from "./state.js";
import { attempt, liveTurn, questionKey, readPage, stepTitle, summary, transcript, turnTitle } from "./transcript.js";
import { button, iconButton, note, spinner, split } from "./ui.js";
import { avatar, card, clip, doctorReport, dot, icon, link, row, trust } from "./widgets.js";

const taken = "The agent has already taken this message.";
const column = () => v_flex().w_full().max_w(760).min_w(0).px(20).flex_none();
// Distances as in Orca: a few pixels of rounding still count as the end,
// and the jump to the latest shows only while more is below.
const END = 4, JUMP = 48, FOOT = 20;
const away = s => Math.max(0, s.content_size().height - s.viewport_size().height - s.offset().y);
const geometry = s => ({ y: s.offset().y, content: s.content_size().height, view: s.viewport_size().height });
const address = tab => ["-bot", tab.owner, "-conversation", tab.conversation];
const target = s => ["-run", s.run, "-attempt", String(s.attempt)];
// set needs empty values to drop an earlier model, send starts from the agent's defaults.
const profileFlags = ({ agent, model, effort }, all = false) => ["-agent", agent,
  ...all || model ? ["-model", model ?? ""] : [], ...all || effort ? ["-effort", effort ?? ""] : []];
// Where a conversation shows: the view of the bot area, which its tabs share.
// A chat in a space's tab has a host of its own.
const area = { id: selectedChat, active: activeChat, refresh: () => feed.chat?.refresh() };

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
  images = new Map();
  previews = new Map();
  pastes = [];
  closed = false;
  pick = null;
  editing = null;
  picker = null;
  scroll = ScrollHandle.new();
  views = new Map();
  heights = new Map();
  events = [];
  pending = new Map();
  expanded = new Set();
  pages = new Map();
  version = 0;
  follow = true;
  jump = false;
  seen = null;
  draft = false;
  truncated = false;

  get pasting() { return this.pastes.length > 0; }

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

  constructor(tab, host = area) {
    this.tab = tab;
    this.host = host;
    this.id = tabId(tab);
    this.input = TextareaState.new({ placeholder: `Message ${tab.project ? "the agent" : tab.title}…` });
    this.input.set_auto_grow(2, 12);
    this.input.on("focus", (_e, cx) => { this.typing = true; cx.notify(); });
    this.input.on("blur", (_e, cx) => { this.typing = false; cx.notify(); });
    this.input.on("paste_other", (_e, cx) => {
      if (this.editing || this.closed) return;
      // Read the clipboard immediately, attach in paste order.
      const paste = {};
      this.pastes.push(paste);
      this.actionError = "";
      cx.notify();
      cx.spawn(async cx => {
        try {
          const { path, preview } = await pasteImage();
          if (this.closed) return this.removeImages([path]);
          this.images.set(path, preview);
          paste.path = path;
        } catch (e) {
          paste.path = null;
          this.actionError = failure(e);
        }
        while (this.pastes[0]?.path !== undefined) {
          const { path } = this.pastes.shift();
          if (path) attach(this, [path]);
        }
        if (!this.closed) cx.notify();
      });
    });
    // Only the send button follows the text. Drawing the whole feed per key costs a long chat its frames.
    this.input.on("change", (_e, cx) => {
      this.version++;
      const draft = !!this.input.value().trim();
      if (draft !== this.draft) { this.draft = draft; cx.notify(); }
    });
  }

  page(view, through, after) {
    return readPage((end, next) => cli("chats show", ...address(this.tab), "-view", view,
      ...end ? ["-through", end] : [], ...next ? ["-after", next] : []), through, after);
  }

  rows() {
    if (this.history?.events !== this.events) this.history = transcript(this.events);
    return this.history.read(this.snapshot ?? {}, this.pending);
  }

  // Keep the current turn and the latest reply in the parent. Older rows redraw independently.
  retain(cx) {
    const rows = this.rows(), latest = lastOf(rows, r => r.event === "final");
    const end = rows.indexOf(lastOf(rows, r => r.event === "turn" && r.endedAt));
    this.parent = cx;
    for (let i = 0; i < end; i++) {
      const r = rows[i];
      if (r !== latest && !r.loading && !this.views.has(r)) this.views.set(r, cx.new(HistoryRow, { c: this, r }));
    }
  }

  async update(current) {
    const data = await readTextFile(root() + "/state/pub/" + snapshotFile(this.tab));
    if (!current()) return;
    const s = data && JSON.parse(data), old = this.snapshot;
    if (s && (s.bot !== this.tab.owner || s.conversation !== this.tab.conversation)) throw new Error("Wrong conversation");
    const restart = old && s && old.revision.split(":")[0] !== s.revision.split(":")[0];
    if (s && old && !restart && s.revision < old.revision) return;
    const changed = !this.through || !s || s.through !== this.through || restart;
    const live = liveTurn(old);
    if (changed) {
      // A restart can leave an open tool in the journal while the snapshot is missing or checking access.
      const resume = live || old?.status === "running" || this.through !== old?.through;
      const page = await this.page(resume ? "journal" : "feed", s?.through, this.through);
      if (!current()) return;
      if (live) this.keepBelow("turn/" + attempt(old));
      this.through = page.through;
      this.truncated ||= page.truncated;
      for (const e of page.events) {
        this.events.push(e);
        if (e.event === "message" || e.event === "message_added") this.pending.delete(e.messageId);
        if (e.event === "final" && !this.follow && live && attempt(old) === attempt(e))
          this.expanded.add(this.id + "/turn/" + attempt(e));
      }
    }
    if (!s) throw new Error("Waiting for the Bots daemon. Your conversation is saved.");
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
    if (live && !changed && old.revision !== s.revision) this.keepBelow("turn/" + attempt(old));
    this.snapshot = s;
    this.error = "";
    if (changed || old?.revision !== s.revision) this.received();
  }

  received() {
    unread(this.id, !this.follow || this.host.active() !== this.id);
  }

  // A resize can move the scrollbar without the reader scrolling.
  watch(cx) {
    const now = geometry(this.scroll), was = this.seen;
    this.seen = now;
    if (!was || !now.view) return;
    const left = now.content - now.view - now.y;
    if (!this.follow && now.content <= now.view && !this.rows().some(r => r.loading)) this.rejoin();
    else if (was.content === now.content && was.view === now.view) {
      if (this.follow && now.y < was.y && left > END) this.leave();
      else if (!this.follow && now.y > was.y && left <= END) this.rejoin();
    }
    const jump = !this.follow && left > JUMP;
    if (jump !== this.jump) { this.jump = jump; cx.notify(); }
  }

  leave() {
    this.follow = false;
  }

  rejoin() {
    this.follow = true;
    this.anchor = null;
    unread(this.id, false);
  }

  // Only changes above the first visible row need a scroll correction.
  keepBelow(changing) {
    if (this.follow) return;
    const rows = this.rows(), y = this.scroll.offset().y;
    let top = this.scroll.content_size().height - FOOT;
    for (let i = rows.length - 1; i >= 0; i--) {
      const key = rowKey(rows[i]), height = this.heights.get(key);
      if (key === changing || !height) return;
      top -= height;
      if (top <= y) {
        this.anchor = { key, offset: y - top };
        return;
      }
    }
  }

  loadDetails(r, cx) {
    if (r.loading || !r.from) return;
    r.loading = true;
    r.error = "";
    cx.spawn(async cx => {
      try {
        const page = await this.page("journal", r.final.pos, r.from);
        if (this.closed) return;
        if (page.truncated || page.events[0]?.pos !== r.from) throw new Error("This turn’s details are unavailable.");
        page.events.push(r.final);
        const turn = transcript(page.events).read({}, new Map()).find(row => row.key === r.key);
        // Cleanup warnings can follow the final event, outside this range.
        r.details = turn.details.concat(r.details);
        r.from = null;
      } catch (e) { r.error = failure(e); }
      if (this.closed) return;
      if (this.expanded.has(this.id + "/" + r.key)) {
        this.keepBelow(r.key);
        if (this.anchor && this.views.has(r)) this.parent.notify();
      }
      r.loading = false;
      cx.notify();
    });
    cx.notify();
  }

  clearQuestion() {
    for (const f of this.question?.fields ?? []) f.input.release();
    this.question = null;
  }

  async removeFiles(files) {
    this.files = this.files.filter(path => !files.includes(path));
    if (this.retry?.files.some(path => files.includes(path))) {
      this.retry = null;
      this.sendError = "";
    }
    await this.removeImages(files.filter(path => this.images.delete(path)));
  }

  async removeImages(paths) {
    if (!paths.length) return;
    try {
      const r = await exec("rm", ["-f", ...paths]);
      if (r.code) this.actionError = "Could not remove the temporary image.";
    } catch (e) { this.actionError = failure(e); }
  }

  loadPreview(path, r, cx) {
    if (this.closed || this.previews.has(path)) return;
    this.previews.set(path, null);
    cx.spawn(async cx => {
      const result = await previewImage(path).catch(() => null);
      if (!result) return;
      if (this.closed) return this.removeImages([result.path]);
      this.previews.set(path, result);
      cx.notify(this.views.get(r));
    });
  }

  send(cx, retry = false) {
    if (this.editing) return this.saveEdit(cx);
    if (!this.enabled() || this.sending || this.pasting) return;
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
    // The owner's own message brings the feed to its end at once, not when the CLI answers.
    this.rejoin();
    this.sending = request;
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
        if (!this.closed && this.version === request.version && this.input.value() === text) this.input.set_value("");
        if (!fresh) await this.removeFiles(files);
        if (sameProfile(this.pick, pick)) this.pick = null;
      } catch (e) {
        // A withdrawn message keeps its ID, so the same text needs a new one.
        this.retry = e.code === 4 ? null : request;
        this.sendError = e.code === 4 ? "This message was removed from the queue. Send it again as a new one." : failure(e);
      }
      this.sending = null;
      if (this.closed) return this.removeFiles([...this.images.keys()]);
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
    this.change(cx, "edit", ["-message-id", messageId, "-text", text], text);
    this.cancelEdit(cx);
  }

  withdraw(cx, q) { this.change(cx, "rm", ["-message-id", q.messageId]); }

  move(cx, q, before) { this.change(cx, "move", ["-message-id", q.messageId, "-before", before.messageId]); }

  // The running turn takes the message, unless it ends first.
  sendNow(cx, q) { this.change(cx, "now", ["-message-id", q.messageId, ...target(this.snapshot)]); }

  // Messages held after a stop or failure go on in their order.
  proceed(cx) { this.change(cx, "resume", []); }

  change(cx, action, args, text = "") {
    this.actionError = "";
    cx.spawn(async cx => {
      try { await cli("queue " + action, ...address(this.tab), ...args); }
      catch (e) {
        this.actionError = e.code === 4 ? taken : failure(e);
        // The refused text goes back to the owner, ahead of the draft.
        if (text && !this.editing) this.input.set_value([text, this.input.value()].filter(v => v.trim()).join("\n\n"));
      }
      this.reread();
      cx.notify();
    });
  }

  reread() { if (this.host.id() === this.id) this.host.refresh(); }

  stopped() { return feed.stopped; }

  halting() { return this.stopping === attempt(this.snapshot); }

  agentName(key) { return this.picker?.name(key) ?? agentNames[key] ?? key; }

  bot() { return owner(this.tab.owner); }

  main() { return this.bot()?.mainConversation === this.tab.conversation; }

  title() {
    return chatTitle(this.bot()?.chats.find(c => c.id === this.tab.conversation) ?? { main: this.main(), title: this.snapshot?.title });
  }

  create(cx) {
    const { project } = this.tab;
    if (project) return onMain(["tab.new", chatTab({ space: spaces().find(s => s.active)?.id, folder: project, agent: this.profile().agent })]);
    this.command(cx, async () => {
      const { conversation } = await cli("chats new", "-bot", this.tab.owner);
      openChat(this.bot() ?? { id: this.tab.owner, name: this.tab.title }, conversation);
    });
  }

  // The other chats of a folder. One without a title was never used.
  others() { return this.tab.project ? this.bot()?.chats.filter(c => c.title && c.id !== this.tab.conversation) ?? [] : []; }

  permissions() { return this.bot()?.permissions ?? this.snapshot?.diagnosis.permissions; }

  permit(cx, value) { this.command(cx, () => cli("project set", "-bot", this.tab.owner, "-permissions", value)); }

  promote(cx) { this.command(cx, () => cli("chats main", ...address(this.tab))); }

  command(cx, task) {
    this.actionError = "";
    cx.spawn(async cx => {
      try { await task(); } catch (e) { this.actionError = failure(e); }
      this.host.refresh();
      cx.notify();
    });
  }

  // Home Chat follows the bot's own agent. Any other chat keeps its own.
  profile() {
    const s = this.snapshot, queued = lastOf(s?.queue ?? [], q => q.choice)?.choice;
    return queued ?? (this.main() ? this.bot()?.agent : null) ?? s?.profile ?? this.bot()?.agent;
  }

  choose(cx, profile) {
    const current = this.profile();
    this.pick = sameProfile(profile, current) ? null : profile;
    // Without access to the current agent a message cannot carry the pick.
    if (!this.pick || !["waiting_login", "unsupported"].includes(this.state())) return cx.notify();
    this.command(cx, async () => {
      await (this.main() ? cli("set", "-bot", this.tab.owner, ...profileFlags(profile, true))
        : cli("chats set", ...address(this.tab), ...profileFlags(profile, true)));
      this.pick = null;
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
    if (this.host.id() !== this.id || this.busy === action) return;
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
      this.reread();
      cx.notify();
    });
  }
}

export class ChatView {
  conversations = new Map();
  host = area;

  constructor(cx) {
    this.asking = cx.focus_handle();
    cx.bind_keys([
      // Match the textarea's Input so its own Enter binding does not insert a newline.
      { context: "BotMessage > Input", keystroke: "enter", action: "BotSend" },
      { context: "BotMessage", keystroke: "shift-enter", action: "BotNewline" },
      { context: "BotMessage", keystroke: "escape", action: "BotStop" },
    ]);
  }

  refresh() {
    this.dirty = true;
  }

  close() {
    this.timer?.cancel();
    return this.closeConversations();
  }

  async closeConversations(owner = null) {
    const cleanup = [];
    for (const c of this.conversations.values()) {
      if (owner && c.tab.owner !== owner) continue;
      this.conversations.delete(c.id);
      if (this.current === c) this.current = null;
      c.closed = true;
      c.pastes.length = 0;
      c.clearQuestion();
      c.input.release();
      c.scroll.release();
      for (const view of c.views.values()) view.release();
      c.picker?.close();
      cleanup.push(c.removeFiles([...c.images.keys()].filter(path => !c.sending?.files.includes(path))));
      cleanup.push(c.removeImages([...c.previews.values()].filter(Boolean).map(p => p.path)));
    }
    await Promise.all(cleanup);
  }

  reload(cx) {
    const c = this.current;
    if (!c) return;
    // A window that is just opening counts as hidden. Read once it shows.
    if (c.reading || this.host.active() !== c.id) { this.dirty = true; return; }
    this.dirty = false;
    c.reading = true;
    cx.spawn(async cx => {
      const current = () => this.current === c && this.host.active() === c.id, asked = c.question, through = c.through;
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
      if (through !== c.through) c.retain(cx);
      cx.notify();
    });
  }

  tick(cx) {
    const c = this.current;
    if (!c || this.host.active() !== c.id) return;
    // The scrollbar and the keyboard move the feed without a wheel event.
    c.watch(cx);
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
  }

  focus() { this.current.input.focus(); }

  select(tab, cx) {
    const id = tabId(tab);
    if (!this.conversations.has(id)) this.conversations.set(id, new Conversation(tab, this.host));
    this.current = this.conversations.get(id);
    this.focus();
    if (!this.timer) this.timer = cx.timer.every(80, cx => {
      if (!this.host.id()) {
        this.timer.cancel();
        this.timer = this.current = null;
      } else if (!this.host.active()) this.dirty = true;
      else if (this.dirty) this.reload(cx);
      else this.tick(cx);
    });
    this.reload(cx);
    cx.notify();
  }
}

// The chats of bots, in the bot area.
export class Chat extends ChatView {
  constructor(cx) {
    super(cx);
    feed.chat = this;
  }

  close() {
    if (feed.chat === this) feed.chat = null;
    return super.close();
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
    return conversation(t, c, this.asking);
  }
}

class HistoryRow extends View {
  init({ c, r }) { this.c = c; this.r = r; }
  render() { return block(theme(), this.c, this.r, false); }
}

function block(t, c, r, latest, pin = null) {
  const key = rowKey(r);
  return column().id("row-" + c.id + "/" + key).pt(r.event === "message" ? 16 : r.event === "turn" ? 0 : 10)
    .on_size_change(({ height }, cx) => {
      c.heights.set(key, height / Number(settings().zoom));
      pin?.(cx);
    })
    .child(message(t, r, c, latest));
}

export function conversation(t, c, handle) {
  const { tab, id } = c, { active } = c.host;
  const b = c.bot() ?? { id: tab.owner, name: tab.title, project: tab.project };
  const s = c.snapshot ?? {}, state = c.state();
  const rows = c.rows();
  const info = diagnosis(t, c);
  const centered = !rows.length && (state === "trust" || state === "waiting_login");
  const asking = c.question && !c.question.closed && !feed.stopped && !c.error;
  let index = 0, end = 0;
  // The feed keeps to its end when the last reply grows or the composer, queue or window changes its height.
  const pin = cx => { if (c.follow && away(c.scroll) > END) { c.scroll.scroll_to_item(end); cx.notify(); } };
  // Long Markdown can measure zero for a frame if the chat or row changes identity.
  const scroll = v_flex().id("feed-" + id).size_full().items_center().overflow_y_scroll().track_scroll(c.scroll)
    .on_size_change((_size, cx) => pin(cx))
    // A press has no direction: it leaves the end only where the feed is already away from it.
    .on_mouse_down("left", () => { if (away(c.scroll) > END) c.leave(); })
    .on_scroll_wheel((e, cx) => {
      // Scrolling up leaves at once, so a growing reply does not pull the reader back down.
      if (e.delta.y > 0 && c.scroll.offset().y > 0) c.leave();
      if (e.delta.y < 0 && !c.follow && away(c.scroll) <= END) c.rejoin();
      if (c.watching) return;
      c.watching = true;
      cx.timer.after(40, cx => {
        c.watching = false;
        if (!c.closed && active() === id) c.watch(cx);
      });
    });
  if (c.truncated) { scroll.child(note(t, "Some earlier messages are unavailable.")); index++; }
  if (centered) {
    scroll.child(column().flex_1().justify_center().py(16).child(info));
    index++;
  } else if (!rows.length && !c.error && ["checking", "idle", "running"].includes(state)) {
    scroll.child(column().flex_1().justify_center().items_center().gap(10).pt(60).child(avatar(t, b).size(44).rounded(12).text_size(20))
      .child(div().text_size(16).font_semibold().child(b.name))
      .child(note(t, state === "idle" ? "Send a message to get started." : "Preparing your conversation…"))
      .children(c.others().length ? [v_flex().w_full().max_w(420).pt(14).gap(2).child(note(t, "Earlier chats in this folder", t.dim)).children(earlier(t, c, 5))] : []));
    index++;
  }
  const latest = lastOf(rows, r => r.event === "final");
  for (const r of rows) {
    const key = rowKey(r);
    if (c.anchor?.key === key && !c.follow) {
      // Revealing a viewport-sized child puts its top at the requested offset.
      const h = c.scroll.viewport_size().height, offset = c.anchor.offset;
      scroll.child(div().flex_none().h(h).mt(offset).mb(-h - offset));
      c.scroll.scroll_to_item(index++);
    }
    scroll.child(c.views.get(r) ?? block(t, c, r, r === latest, r === rows.at(-1) ? pin : null));
    index++;
  }
  end = index;
  scroll.child(div().flex_none().h(FOOT));
  c.anchor = null;
  // Consumed after layout, and a visible end stays put, so at the end this moves nothing.
  if (c.follow) c.scroll.scroll_to_item(end);
  c.jump = !c.follow && away(c.scroll) > JUMP;
  // Like Orca, the jump floats over the feed, so showing it does not change any height.
  const feedBox = div().id("feed-area-" + id).relative().flex_1().min_h(c.report || asking ? "40%" : 80).w_full().child(scroll)
    .child(Scrollbar.vertical("feed-" + id).absolute().inset_0())
    .when(c.jump, el => el.child(h_flex().absolute().bottom(12).left(0).right(0).justify_center()
      .child(h_flex().id("latest").size(32).rounded_full().justify_center().items_center().cursor_pointer().role("button")
        .accessibility_label("Jump to latest").tooltip("Jump to latest").border_1().border_color(t.border).bg(t.popover).text_color(t.foreground)
        .hover(h => h.bg(t.hover)).on_click((_e, cx) => { c.rejoin(); cx.notify(); })
        .child(svg("mods/herdr-bots/arrow-down.svg").size(16)))));
  const footer = column().flex_initial().min_h(0).gap(8).pb(14).pt(6);
  if (info && !centered) footer.child(info);
  if (s.warning) footer.child(note(t, explain(s.warning), t.ansi3));
  if (c.actionError) footer.child(note(t, c.actionError, t.blocked));
  if (c.sendError) footer.child(row().child(note(t, c.sendError, t.blocked).flex_1())
    .when(!!c.retry, el => el.child(button(t, "retry-send", "Retry send", (_e, cx) => c.deliver(cx, c.retry), { disabled: !c.enabled() || c.sending }))));
  footer.children([queue(t, c)].filter(Boolean));
  footer.child(asking ? question.render(t, c.question, { handle, submit: cx => c.control(cx, "answer", c.question), stop: cx => c.control(cx, "stop") })
    : composer(t, c, id, tab.project ? h_flex().min_w(0).gap(4).child(permissionPill(t, c)).child(agentPill(t, c, b)) : agentPill(t, c, b)));
  return v_flex().id("chat-" + id).size_full().bg(t.background).text_color(t.foreground).text_size(13)
    .on_drop((e, cx) => { attach(c, e.paths); cx.notify(); })
    .child(header(t, c, b, state))
    .when(!!c.doctorError, el => el.child(note(t, c.doctorError, t.blocked).px(18)))
    .when(!!c.report, el => el.child(v_flex().id("doctor-report").flex_initial().min_h(0).overflow_y_scrollbar().px(18).py(8)
      .child(doctorReport(t, c.report, cx => c.doctor(cx, true), !!c.checking, () => { c.report = null; }))))
    .child(feedBox)
    .child(v_flex().items_center().flex_initial().min_h(0).child(footer));
}

// Rows that open the folder's other chats, the latest first.
function earlier(t, c, limit) {
  return c.others().slice(0, limit).map(chat => h_flex().id("earlier-" + chat.id).px(8).py(5).gap(8).rounded(5).items_center().cursor_pointer()
    .role("menu_item").text_size(12).hover(h => h.bg(t.hover)).on_click((_e, cx) => { c.menu = false; openProject(c.bot(), chat.id); cx.notify(); })
    .child(div().flex_1().min_w(0).truncate().child(chatTitle(chat)))
    .child(note(t, [agentNames[chat.agent] ?? chat.agent, stamp(chat.at)].join(" · "), t.dim).flex_none()));
}

const access = {
  ask: ["Ask first", "The agent asks you before it acts, by its own settings. Rules you allow always are saved in them."],
  full: ["Full permissions", "Runs commands and edits files without a sandbox or approval prompts."],
};

function permissionPill(t, c) {
  const current = c.permissions() === "full" ? "full" : "ask", close = cx => { c.access = false; cx.notify(); };
  const menu = () => v_flex().w(300).p(6).gap(2).rounded(10).border_1().border_color(t.border).bg(t.popover).text_color(t.foreground).text_size(12)
    .role("radio_group").accessibility_label("Permissions")
    .children(Object.entries(access).map(([key, [title, text]]) => v_flex().id("access-" + key).px(8).py(6).gap(2).rounded(6).cursor_pointer()
      .role("radio_button").aria_selected(key === current).hover(h => h.bg(t.hover))
      .on_click((_e, cx) => { if (key !== current) c.permit(cx, key); close(cx); })
      .child(h_flex().child(div().flex_1().child(title)).when(key === current, el => el.child("✓"))).child(note(t, text))))
    .child(note(t, "For every chat in this folder, from the next message.", t.dim).px(8).py(4));
  return Popover.new("access-popup").anchor("bottom_right").open(!!c.access).on_open_change((open, cx) => { c.access = open; cx.notify(); })
    .trigger(h_flex().id("access").h(26).flex_none().px(8).gap(4).rounded(7).items_center().role("button").accessibility_label("Permissions, " + access[current][0])
      .text_size(12).text_color(current === "full" ? t.ansi3 : t.muted).cursor_pointer().hover(s => s.bg(t.hover))
      .child(access[current][0]).child(svg(icon("chevron-down")).size(12).flex_none()))
    .when(!!c.access, el => el.content(menu()));
}

function agentPill(t, c, b) {
  const s = c.snapshot ?? {}, profile = c.pick ?? c.profile() ?? {};
  const actual = [s.diagnosis?.actualProfile, s.actualProfile].find(p => p?.agent === profile.agent);
  const model = profile.model || actual?.model, effort = profile.effort || !profile.model && actual?.effort;
  const known = c.picker?.catalog.model({ agent: profile.agent, model })?.name;
  const title = known ?? (model && model === s.diagnosis?.actualProfile?.model && s.diagnosis.modelName || model);
  const label = [c.agentName(profile.agent), title, effort].filter(Boolean).join(" · ");
  return pill(t, { picker: c.picker, label, next: !!c.pick, bot: b, main: c.main(), disabled: !!s.dedicated,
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
      .child(note(t, [access[c.permissions() ?? "full"][0], login].filter(Boolean).join(" · ")))).child(div().h(1).my(4).bg(t.border)))
    .child(item("new-chat", "New chat", cx => c.create(cx)))
    .when(c.others().length > 0, el => el.child(div().h(1).my(4).bg(t.border)).child(note(t, "Earlier chats", t.dim).px(8).py(3)).children(earlier(t, c, 8)))
    .when(!b.project && !c.main() && !!c.snapshot && !s.dedicated, el => el.child(item("promote", v_flex().gap(2).child("Use as Home Chat")
      .child(note(t, "New Telegram messages and automations come here. The bot’s agent answers.", t.dim)), cx => c.promote(cx))))
    .when(!b.project, el => el.child(div().h(1).my(4).bg(t.border))
      .child(item("doctor", c.checking ? "Checking…" : "Run doctor", cx => c.doctor(cx)))
      .child(item("settings", "Settings…", () => dialog("overview", b.id))))
    .when(!!b.slug && !b.project, el => el.child(item("reveal-home", window()?.platform === "macos" ? "Show in Finder" : "Open folder", cx =>
      cx.spawn(async () => { try { await desktop(root() + "/bots/" + b.slug); } catch (e) { c.actionError = failure(e); } }))));
  return row().h(42).px(14).gap(8).border_b_1().border_color(t.border).child(avatar(t, b, true).size(20))
    .child(div().min_w(0).truncate().font_semibold().child(b.name))
    .child(div().min_w(0).flex_1().truncate().text_color(t.muted).child(c.title()))
    .when(!!chatStates[state], el => el.child(busy ? spinner(t) : dot(t.ansi3))
      .child(note(t, state === "draining" && s.status === "done" ? "Finishing" : chatStates[state])))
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
  if (state === "trust") box.child(trust(t, d.home, !!c.tab.project));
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
  if (d?.saved && !c.tab.project) box.child(note(t, "Your bot folder is saved."));
  return box.child(row().child(button(t, "retry", state === "trust" ? "Allow and start" : "Retry",
    (_e, cx) => c.control(cx, state === "trust" ? "trust" : "retry"), { kind: "primary", disabled: !!c.busy })));
}

const toggle = (c, id, turn = null) => (_e, cx) => {
  if (!c.expanded.delete(id)) {
    c.expanded.add(id);
    c.leave();
    if (turn?.from && !turn.loading) return c.loadDetails(turn, cx);
  }
  cx.notify();
};

// disclosure is one faint line that opens what it stands for.
function disclosure(t, c, id, label, { glyph = null, failed = false, live = false, turn = null } = {}) {
  const open = c.expanded.has(id);
  return h_flex().id(id).min_h(22).gap(6).items_center().cursor_pointer().role("button")
    .text_color(failed ? t.blocked : live ? t.foreground : t.muted).hover(s => s.text_color(t.foreground)).on_click(toggle(c, id, turn))
    .when(!!glyph, el => el.child(svg(glyph).size(14).flex_none()))
    .child(div().min_w(0).truncate().child(label))
    .child(svg(icon(open ? "chevron-down" : "chevron-right")).size(13).flex_none());
}

const glyphs = { command: icon("terminal"), file: icon("square-pen"), web: icon("search"), search: icon("search"), read: icon("file-text"),
  skill: "mods/herdr-bots/book.svg", agent: "mods/herdr-bots/bot.svg", tool: "mods/herdr-bots/tool.svg" };

function steps(t, c, group, id) {
  const { steps } = group, one = steps.length === 1;
  if (!group.label) {
    const failed = steps.filter(s => s.failed).length;
    group.label = summary(steps) + (failed && !one ? ` · ${failed} failed` : "");
  }
  const box = v_flex().gap(4).child(disclosure(t, c, id, group.label, { glyph: glyphs[steps[0].type], failed: one && steps[0].failed, live: steps.at(-1).running }));
  if (!c.expanded.has(id)) return box;
  const inner = v_flex().pl(20).gap(4);
  for (const step of steps) {
    const own = one ? id : id + "/" + step.pos;
    if (!one) inner.child(disclosure(t, c, own, stepTitle(step), { glyph: glyphs[step.type], failed: step.failed }));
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
  if (!r.live && (r.from || r.details.length)) box.child(disclosure(t, c, id, title, { turn: r }));
  else box.child(h_flex().id(id).min_h(22).text_color(t.muted).child(title));
  if (!open) return box;
  if (r.loading) return box.child(row().child(spinner(t)).child(note(t, "Loading steps…")));
  if (r.error) return box.child(row().child(note(t, r.error, t.blocked))
    .child(button(t, id + "-retry", "Retry", (_e, cx) => c.loadDetails(r, cx))));
  for (const [i, e] of r.details.entries()) {
    const key = id + "/" + (e.pos ?? i);
    if (e.steps) box.child(steps(t, c, e, key));
    else if (e.event === "note") box.child(note(t, e.text, e.error ? t.ansi3 : t.muted));
    else if (e.text) messageText(t, { ...e, partial: r.live && e === r.details.at(-1) && e.partial }, c, key, box);
  }
  // The last line always says what the agent is doing now.
  const last = r.details.at(-1), writing = last && !last.steps && last.partial;
  if (r.live && !writing) box.child(h_flex().gap(6).items_center().min_h(22).child(spinner(t, 13))
    .child(c.halting() ? "Stopping…" : last?.steps?.at(-1).running ? stepTitle(last.steps.at(-1)).slice(0, 120) : c.snapshot.state === "question" ? "Waiting for your answer…" : "Thinking…"));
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
      if (c.views.has(r)) c.parent.notify();
      else cx.notify();
    });
    if (/\.(png|jpe?g|gif|webp)$/i.test(name) && !file.startsWith("/") && !file.split("/").includes("..")) {
      const src = c.previews.get(path)?.preview;
      // One size before, after and without the image: the text around it must not move while previews load.
      box.child(h_flex().id("preview-" + path).self_start().w(240).max_w("100%").h(160).flex_none().items_center().justify_center()
        .overflow_hidden().rounded(6).border_1().border_color(t.border)
        .role("button").accessibility_label("Open " + name).tooltip(name).cursor_pointer().on_click(open(false))
        .when(!c.previews.has(path), el => el.on_size_change((_size, cx) => c.loadPreview(path, r, cx)))
        .child(src ? image(src).max_w("100%").max_h(160) : note(t, name).min_w(0).px(8).truncate()));
      if (folder === "input") continue;
    }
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
    const bubble = v_flex().max_w("100%").min_w(0).gap(6).px(13).py(9).rounded(12).border_1().border_color(t.border).bg(t.raised);
    const fold = long(r.text) && !c.expanded.has(id), text = v_flex().min_w(0);
    if (r.text) {
      messageText(t, r, c, id, text);
      bubble.child(fold ? div().max_h(176).overflow_hidden().child(text) : text);
    }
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
