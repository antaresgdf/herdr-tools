import { svg } from "gpui-kit";
import { h_flex } from "gpui-base";
import { checking, closeOverlay, focused, home, layout, nextCommand, notify, readTextFile, run, settings, setShared, shared, terminals, watchFolder, window } from "herdr";
import { botView, findNode } from "./area.js";
import { cli, connectTelegram, core, root, version } from "./cli.js";
import { BLOCKS, KEYS as AREA, MODS } from "./contracts.js";
import { decision } from "./daemon.js";
import { onMain, spaceFocus } from "./navigation.js";
import { botTabs, closeBot, dialog, openBot, openChat, openProject, showPanel } from "./open.js";
import { allAgents, chatPins, focusProject } from "./project-agents.js";
import { failure, keyAction, KEYS, live, liveChats, matches, notices, owners, parseStatus, projectActivity, questionTarget, summary, tabId, tabStates, waiting } from "./state.js";
import { badge, dot } from "./widgets.js";

// Message previews stay in this mod's memory.
export let feed = {
  status: null, error: "", problem: "", starting: false, stopped: false, terminal: "",
  chat: null, projects: new Set(), // the chat view of the bot area, and those in the tabs of spaces
  unread: new Set(), acknowledged: new Set(), tidyOverlay: null,
  drafts: new Map(), messages: new Map(), // unsaved automations and texts for Home Chat, by bot
};

export function connectFeed() {
  // Herdr can reload just some copies. Bump the version when the feed shape changes.
  const key = Symbol.for("herdr-bots.feed.v3");
  feed = globalThis[key] ??= feed;
}

// Who owns a chat: a bot, or the folder of a project.
export const owner = id => feed.status && owners(feed.status).find(b => b.id === id);

export const snapshotFile = tab => `chat-${tab.owner}-${tab.conversation}.json`;

// Acknowledgement can reach the panel before the daemon publishes its next snapshot.
export function markRead(ids = []) {
  const { acknowledged } = feed;
  for (const id of ids) acknowledged.add(id);
  for (const i of feed.status.inbox.items) {
    if (!acknowledged.has(i.id)) continue;
    if (i.read && !ids.length) acknowledged.delete(i.id);
    if (!i.read) { i.read = true; feed.status.inbox.unread--; }
  }
}

const questionNotices = new Map();

export function selectedChat(root = layout()) {
  if (botView(root) === BLOCKS.botChat) return shared(AREA.botsTab);
}

export function activeChat(root = layout()) {
  if (window()?.visible) return selectedChat(root);
}

function dismissQuestions(root, keys) {
  const visible = [activeChat(root), ...[...feed.projects].map(p => p.host.active())].filter(Boolean).map(id => "chat_" + String(id).replace("/", "_"));
  for (const [id, overlay] of questionNotices) {
    if (visible.includes(id) || keys && !keys.includes(id)) {
      closeOverlay(overlay);
      questionNotices.delete(id);
    }
  }
  return visible;
}

function openConversation(id, conversation) {
  const b = owner(id);
  if (!b) return showPanel({ page: "gone" });
  return b.project ? openProject(b, conversation) : openChat(b, conversation);
}

export function command(name) {
  if (name === "panel") return showPanel();
  if (name === "new") return dialog("new");
  if (name === "chat") return showPanel({ page: "pick" });
  if (name === "inbox") return showPanel({ page: "inbox" });
  if (name.startsWith("pin_")) {
    const id = name.slice(4), pins = chatPins();
    if (!pins.delete(id)) pins.add(id);
    setShared(AREA.botsPins, [...pins]);
    return publishActivity(pins);
  }
  const chat = /^chat_([^_]+)_(.+)$/.exec(name);
  if (chat) return openConversation(chat[1], chat[2]);
  const item = questionTarget(name);
  if (item) return showPanel(item);
  const target = /^(blocked|inbox)_([^_]+)_(.+)$/.exec(name);
  if (target) {
    const [, kind, bot, id] = target;
    if (kind === "inbox") return showPanel({ page: "inbox", bot, id });
    const b = feed.status?.bots.find(b => b.id === bot);
    if (!b?.active.some(a => a.terminal === id) || !live(terminals(), id)) return showPanel({ page: "gone" });
    return openBot({ terminal: id, title: b.name, owner: b.id });
  }
  if (name === "close" || name === "paneClose")
    return botView(layout()) ? closeBot(shared(AREA.botsTab)) : run(name === "close" ? "tab.close" : "pane.close");
  const pane = /^pane(Zoom|Split|Go|Swap)(Left|Right|Up|Down)?$/.exec(name);
  if (pane) {
    if (!botView(layout())) run("pane." + pane[1].toLowerCase(), pane[2] ? { direction: pane[2].toLowerCase() } : undefined);
    return;
  }
  if (name.startsWith("terminal_")) {
    const terminal = name.slice(9);
    const tab = botTabs().find(tab => tab.terminal === terminal);
    if (tab) return openBot(tab);
    const title = terminals().find((t) => t.address === terminal)?.name ?? terminal;
    return openBot({ terminal, title });
  }
  if (name.startsWith("file_")) {
    const path = decodeURIComponent(name.slice(5));
    return openBot({ path, title: path.slice(path.lastIndexOf("/") + 1) });
  }
  if (name === "agentNext" || name === "agentPrev") {
    const target = adjacentAgent(name === "agentNext" ? 1 : -1);
    if (target?.chat) {
      const { conversation, owner } = target.chat;
      return target.pane ? focusProject(conversation) : openConversation(owner, conversation);
    }
    if (target) return onMain(["agent.focus", { terminal: target.address }]);
  }
  const action = keyAction(name);
  if (action) onMain(action);
}

// Herdr's native order accepts terminals only. Match its treatment of unlisted agents.
function adjacentAgent(step) {
  const agents = allAgents({ includeClosedPins: true });
  if (!agents.some(a => a.chat)) return;
  const order = /** @type {string[]} */ (shared(AREA.agentOrder) ?? []);
  const rank = new Map(order.map((address, i) => [address, i]));
  agents.sort((a, b) => (rank.get(a.address) ?? order.length) - (rank.get(b.address) ?? order.length));
  const here = spaceFocus();
  const index = agents.findIndex(a => (a.pane && a.pane === here?.pane) || (!a.chat && a.address === here?.terminal));
  if (index < 0) return step > 0 ? agents[0] : agents.at(-1);
  return agents[(index + step + agents.length) % agents.length];
}

function publishActivity(pins = chatPins()) {
  const previous = shared(AREA.botsActivity) ?? {};
  const active = projectActivity(feed.status, previous, Date.now(), pins);
  if (JSON.stringify(active) !== JSON.stringify(previous)) setShared(AREA.botsActivity, active);
}

// The tab strip draws what a chat in a tab does now.
export function markTabs() {
  const entries = shared(AREA.botsProjects);
  if (!entries || !feed.status) return;
  const seen = new Set([...feed.projects].filter(p => p.host.active()).map(p => p.tab.conversation));
  const next = tabStates(entries, feed.status.projects, seen);
  if (JSON.stringify(next) !== JSON.stringify(entries)) setShared(AREA.botsProjects, next);
}

export class Button {
  constructor(cx) {
    if (checking()) return;
    const panels = /** @type {string[]} */ (shared(AREA.panels) ?? []);
    if (!panels.includes(BLOCKS.botsPanel)) setShared(AREA.panels, [...panels, BLOCKS.botsPanel]);
    this.dir = root() + "/state/pub";
    this.watch(cx);
    this.last = Date.now();
    this.refresh(cx, "launch");
    cx.timer.every(30000, cx => {
      const now = Date.now();
      if (now - this.last > 60000) this.wake = now + 30000;
      this.last = now;
      this.watch(cx);
      this.refresh(cx, "timer");
      feed.chat?.refresh();
      for (const p of feed.projects) p.refresh();
    });
    cx.spawn(async cx => {
      for (;;) {
        const name = await nextCommand();
        if (name === "start" || name === "refresh") this.refresh(cx, name);
        else if (name.startsWith("connect_")) await this.connect(cx, name.slice(8));
        else command(name);
      }
    });
  }

  async connect(cx, id) {
    const b = feed.status.bots.find(b => b.id === id);
    if (!b || b.telegram) return;
    const tab = botTabs().find(tab => tab.connect === id);
    if (tab) return openBot(tab);
    try {
      const pending = this.opening?.get(id);
      if (pending && await core("get", pending.terminal)) return;
      const { address } = await connectTelegram(b);
      // hc can return the address before Herdr can focus it.
      if (!this.opening) this.opening = new Map();
      this.opening.set(id, { terminal: address, title: b.name + " · Telegram", owner: id, connect: id });
      cx.notify();
    } catch (e) {
      notify({ title: b.name + " · Connection failed", body: failure(e), level: "error" });
    }
  }

  watch(cx) {
    if (this.watching) return;
    this.watching = true;
    cx.spawn(async cx => {
      try {
        for (;;) {
          const paths = await watchFolder(this.dir);
          if (!paths.length) break;
          const all = paths.includes(this.dir);
          if (all || paths.includes(this.dir + "/status.json")) this.refresh(cx);
          for (const p of feed.projects) if (all || p.tab && paths.includes(this.dir + "/" + snapshotFile(p.tab))) p.refresh();
          for (const tab of botTabs()) {
            if (!tab.conversation) continue;
            const changed = paths.includes(this.dir + "/" + snapshotFile(tab));
            if (!changed && !all) continue;
            const id = tabId(tab);
            const selected = selectedChat() === id;
            if (selected) feed.chat?.refresh();
            if (changed && (!selected || !window()?.visible) && !feed.unread.has(id)) {
              feed.unread.add(id);
              setShared(KEYS.botsTick, Date.now());
            }
          }
        }
      } catch {
        // The directory may not exist yet. The next timer retries.
      }
      this.watching = false;
    });
  }

  refresh(cx, event = "") {
    if (this.reading) {
      if (this.nextRefresh !== "start") this.nextRefresh = event;
      return;
    }
    this.reading = true;
    cx.spawn(async cx => {
      try {
        const text = await readTextFile(this.dir + "/status.json");
        let s = text === null ? null : parseStatus(text, Date.now());
        await this.check(cx, event, s);
        if (text === null && feed.status) throw new Error("Cannot find status.json");
        if (s?.more) {
          if (!s.daemon.inboxError) s.inbox.items = await cli("inbox", "-recent");
          await Promise.all(s.bots.map(async b => {
            const [items, workers, chats] = await Promise.all([
              cli("item list", "-bot", b.id, "-brief"), cli("work list", "-bot", b.id), cli("chats", "-bot", b.id),
            ]);
            Object.assign(b, { items, workers, chats: liveChats(chats.conversations, b), waiting: chats.runs.filter(waiting) });
          }));
          for (const p of s.projects) p.chats = liveChats((await cli("chats", "-bot", p.id)).conversations, p);
          s = summary(s, Date.now());
        }
        feed.status = s;
        feed.error = s?.daemon.inboxError ?? "";
        publishActivity();
        if (s) {
          markTabs();
          const seen = shared(KEYS.botsSeen) ?? [];
          const { keys, fresh } = notices(s, seen);
          const visible = dismissQuestions(layout(), keys);
          if (JSON.stringify(seen) !== JSON.stringify(keys)) setShared(KEYS.botsSeen, keys);
          markRead();
          for (const { key, ...notice } of fresh) {
            if (visible.includes(key)) continue;
            const overlay = notify({ ...notice, action: { name: MODS.bots + "." + key } });
            if (key.startsWith("chat_")) questionNotices.set(key, overlay);
          }
        }
      } catch (e) {
        feed.error = failure(e);
      }
      setShared(KEYS.botsTick, Date.now());
      this.reading = false;
      if (this.nextRefresh !== undefined) {
        const next = this.nextRefresh;
        this.nextRefresh = undefined;
        this.refresh(cx, next);
      }
    });
  }

  async check(cx, event, status) {
    const d = status?.daemon;
    if (this.checking || (!event && !feed.starting && feed.stopped === status?.stopped && this.release === d?.version)) return;
    this.checking = true;
    try {
      let v = await version("probe");
      let terminal = await core("get", MODS.bots);
      const decide = () => decision({ version: v, terminal, status, pending: this.pending, now: Date.now(),
        launch: event === "launch" || this.release !== v?.version, manual: event === "start", grace: Date.now() < this.wake });
      let action = decide();
      if (action === "install") {
        v = await version("install");
        terminal = await core("get", MODS.bots);
        action = decide();
      }
      feed.terminal = "";
      if (action === "conflict") throw new Error("Another terminal is using the name " + MODS.bots);
      this.release = v.version;
      feed.terminal = terminal?.address;
      feed.problem = "";
      if (action === "restart") {
        const ended = await core("kill", terminal.address);
        if (ended.state !== "finished") throw new Error("Could not stop the Bots daemon");
      }
      if (action === "start" || action === "restart") {
        const started = await core("run", "--bg", "--no-parent", "--no-notify", "--name", MODS.bots,
          "--label", "herdr.bots=daemon", home() + "/.local/bin/" + MODS.bots, "serve");
        feed.terminal = started.address;
        this.pending = { tick: d?.tickAt, until: Date.now() + 30000 };
        action = "wait";
        cx.timer.after(1000, cx => { this.watch(cx); this.refresh(cx, "started"); });
      } else if (action === "wait" && !d && !this.pending) {
        this.pending = { tick: null, until: Date.now() + 30000 };
      } else if (action === "ready") this.pending = null;
      feed.stopped = action === "stopped";
      feed.starting = action === "wait";
    } catch (e) {
      feed.problem = failure(e);
      feed.starting = false;
      feed.stopped = true;
    } finally {
      this.checking = false;
    }
  }

  fitBlock(width) {
    const px = Math.ceil(width / Number(settings().zoom)) + 12;
    if (px === this.blockPx || checking()) return;
    this.blockPx = px;
    run("layout.resize", { id: BLOCKS.botsButton, px });
  }

  render(t, cx) {
    const root = layout();
    const on = !findNode(root, BLOCKS.panel)?.hidden && findNode(root, BLOCKS.panelBody)?.active === BLOCKS.botsPanel;
    if (!checking()) {
      if (questionNotices.size) dismissQuestions(root);
      markTabs();
      if (on && this.shown === false) this.refresh(cx);
      this.shown = on;
      if (feed.chat && botView(root) !== BLOCKS.botChat) feed.chat.current = null;
      const tabs = botTabs();
      for (const tab of tabs) if (tab.connect && !matches(terminals(), tab)) closeBot(tab.terminal);
      const hidden = tabs.length === 0;
      if (Boolean(findNode(root, BLOCKS.botsTabs)?.hidden) !== hidden)
        run(hidden ? "layout.hide" : "layout.show", { id: BLOCKS.botsTabs });
      if (botView(root) === BLOCKS.botTerm) {
        const tab = tabs.find(t => t.terminal === shared(AREA.botsTab));
        if (!matches(terminals(), tab, focused()?.agent)) onMain();
      }
      for (const [id, tab] of this.opening ?? []) {
        if (!live(terminals(), tab.terminal)) continue;
        openBot(tab);
        this.opening.delete(id);
      }
    }
    const count = feed.status?.needs, failed = Boolean(feed.error || feed.stopped || feed.status?.failed);
    return h_flex().size_full().items_end()
      .child(h_flex().h(35).items_center()
        .child(h_flex().id("panel-bots").h(28).px(9).gap(6).flex_none().items_center().rounded(7).text_size(12.5)
          .on_size_change(({ width }) => this.fitBlock(width))
          .accessibility_label("Bots").when(on, (el) => el.bg(t.selected)).text_color(on ? t.foreground : t.muted)
          .hover((s) => s.bg(t.hover)).cursor_pointer().on_mouse_down("left", (_e, cx) => cx.stop_propagation())
          .on_click(() => on ? run("layout.hide", { id: BLOCKS.panel }) : showPanel())
          .child(svg("mods/herdr-bots/bot.svg").size(14)).child("Bots")
          .when(Boolean(count), el => el.child(badge(count, t.blocked, true)))
          .when(failed, el => el.child(dot(t.blocked)))));
  }
}
