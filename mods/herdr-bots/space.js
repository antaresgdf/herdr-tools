// A chat with Claude Code or Codex in a space's folder. It is a tab of the space,
// beside its terminals, and belongs to no bot.
import { div } from "gpui-kit";
import { v_flex } from "gpui-base";
import { focused, layout, panes, props, run, setShared, shared, spaces, window } from "herdr";
import { botView } from "./area.js";
import { feed, markTabs } from "./button.js";
import { ChatView, conversation } from "./chat.js";
import { cli } from "./cli.js";
import { KEYS, MODS } from "./contracts.js";
import { openingProjects } from "./open.js";
import { tabName } from "./project.js";
import { failure, KEYS as PANEL } from "./state.js";
import { button, note, spinner } from "./ui.js";

export class SpaceChat extends ChatView {
  constructor(cx) {
    super(cx);
    this.props = props();
    this.host = {
      id: () => this.current?.id,
      active: () => this.shown() && window()?.visible ? this.current?.id : undefined,
      refresh: () => this.refresh(),
    };
    feed.projects.add(this);
  }

  close() {
    feed.projects.delete(this);
    return super.close();
  }

  // The same conversation always opens the same chat, also after a restart.
  open(cx) {
    this.opening = true;
    this.error = "";
    cx.spawn(async cx => {
      const { folder, agent, conversation } = this.props;
      try {
        const b = await cli("project open", "-dir", folder, "-agent", agent, "-conversation", conversation);
        this.tab = { owner: b.bot, title: b.name, conversation, project: b.project };
      } catch (e) { this.error = e.code === 3 ? `Cannot find the folder ${folder}.` : failure(e); }
      this.opening = false;
      cx.notify();
    });
  }

  // Herdr does not tell a view its pane. A new one is the pane no chat has taken.
  claim() {
    const entries = /** @type {Record<string, any>} */ (shared(KEYS.botsProjects) ?? {});
    const own = panes().filter(p => p.mod === MODS.bots), { conversation, agent } = this.props;
    if (own.some(p => p.pane === this.pane)) return;
    const free = own.filter(p => !entries[p.pane]);
    const pane = own.find(p => entries[p.pane]?.conversation === conversation) ?? free.find(p => p.focused) ?? (free.length === 1 ? free[0] : null);
    this.pane = pane?.pane;
    if (pane) openingProjects.delete(conversation);
    if (!pane || entries[pane.pane]) return;
    const live = Object.entries(entries).filter(([id]) => own.some(p => p.pane === id));
    setShared(KEYS.botsProjects, { ...Object.fromEntries(live), [pane.pane]: { conversation, agent, status: null } });
    if (!pane.name) run("pane.rename", { pane: pane.pane, name: "Chat" });
  }

  tabId() { return panes().find(p => p.pane === this.pane)?.tab; }

  // A hidden tab is not drawn, so this is asked each time and never kept.
  // Without its pane the view cannot tell, and reads as if it showed.
  shown() {
    const id = this.tabId();
    return !botView(layout()) && (!id || spaces().some(s => s.active && s.tabs.some(t => t.id === id && t.active)));
  }

  // sync runs at the start of each render: where the tab is, and how it is named.
  sync(cx) {
    this.claim();
    const id = this.tabId(), tab = spaces().flatMap(s => s.tabs).find(t => t.id === id);
    const here = !!id && this.shown() && focused()?.pane === this.pane;
    if (here && !this.here && this.current) cx.timer.after(0, () => this.focus());
    this.here = here;
    const title = this.current?.bot()?.chats.find(c => c.id === this.props.conversation)?.title;
    // A name the owner gave stays.
    if (title && !this.named && tab) {
      this.named = true;
      if (tab.name === this.props.name && tab.name !== tabName(title)) run("tab.rename", { id, name: tabName(title) });
    }
  }

  focus() {
    if (focused()?.pane !== this.pane) return;
    if (this.current.question) this.asking.focus();
    else super.focus();
  }

  render(t, cx) {
    shared(PANEL.botsTick);
    this.sync(cx);
    // The answer is seen now.
    if (this.host.active() && shared(KEYS.botsProjects)?.[this.pane]?.status === "done") cx.timer.after(0, markTabs);
    if (this.current) return conversation(t, this.current, this.asking);
    if (this.tab) cx.timer.after(0, cx => { if (!this.current) this.select(this.tab, cx); });
    else if (this.shown() && !this.opening && !this.error) cx.timer.after(0, cx => { if (!this.opening && !this.tab) this.open(cx); });
    const box = v_flex().size_full().bg(t.background).text_color(t.foreground).items_center().justify_center().gap(10).p(20);
    if (!this.error) return box.child(spinner(t));
    return box.child(div().max_w(520).child(note(t, this.error, t.blocked))).child(button(t, "reopen", "Retry", (_e, cx) => { this.open(cx); cx.notify(); }));
  }
}
