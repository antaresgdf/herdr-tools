import { div, svg } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import { closeOverlay, layout, openOverlay, props, settings, shared } from "herdr";
import { botView } from "./area.js";
import { KEYS, MODS } from "./contracts.js";
import { botTabs, closeBot, openBot } from "./open.js";
import { feed } from "./button.js";
import { chatTitle, color, KEYS as PANEL, tabId, terminalTitle } from "./state.js";
import { avatar, dot } from "./widgets.js";
import { spinner } from "./ui.js";

const stop = (_e, cx) => cx.stop_propagation();

export class Tabs {
  render(t) {
    shared(PANEL.botsTick);
    const tabs = botTabs(), selected = shared(KEYS.botsTab);
    const { overlay, hidden } = props();
    const active = botView(layout()) && selected;
    const finish = () => { if (overlay) closeOverlay(overlay); };
    const item = (tab) => {
      const id = tabId(tab), on = id === active;
      const b = tab.terminal && feed.status?.bots.find(b => b.active.some(a => a.terminal === id));
      const a = b?.active.find(a => a.terminal === id);
      const owner = tab.conversation && feed.status?.bots.find(b => b.id === tab.owner);
      const chat = tab.conversation && { name: owner?.name ?? tab.title };
      // The avatar names the bot, so its other chats show their own titles.
      const side = owner?.chats.find(c => c.id === tab.conversation && !c.main);
      const title = side ? chatTitle(side) : chat ? chat.name : tab.path ? (on && tab.dirty ? "● " : "") + tab.path.split("/").slice(-2).join("/")
        : a?.item ? terminalTitle(a) : b ? b.name + (a.chat ? "" : " · " + terminalTitle(a)) : tab.title;
      return h_flex().id(`bot-${id}`).min_w(0).h(28).px(7).gap(6).rounded(7).items_center().text_size(12.5)
        .when(overlay, (el) => el.w_full().flex_none()).when(!overlay, (el) => el.flex_initial().max_w(190))
        .on_hover((over, cx) => { if (over) this.hovered = id; else if (this.hovered === id) this.hovered = null; cx.notify(); })
        .when(on, (el) => el.bg(t.selected)).text_color(on ? t.foreground : t.muted)
        .hover((s) => s.bg(t.hover)).tooltip(`${side ? chat.name + " · " : ""}${title} · ${id}`).cursor_pointer().on_mouse_down("left", stop)
        .on_click(() => { finish(); openBot(tab); })
        .when(Boolean(chat), el => el.child(avatar(t, chat, true)))
        .when(feed.unread.has(id), el => el.child(dot(t.working)))
        .when(Boolean(a), el => el.child(a.chat ? avatar(t, b, true) : a.status === "working" ? spinner(t) : dot(color(t, a.status))))
        .child(div().min_w(0).when(overlay, (el) => el.flex_1()).truncate().child(title))
        .child(div().id(`close-${id}`).flex_none().text_color(t.dim).hover((s) => s.text_color(t.foreground))
          .when(!overlay && !on && this.hovered !== id, (el) => el.invisible())
          .accessibility_label("Close tab").tooltip("Close tab").on_mouse_down("left", stop)
          .on_click((_e, cx) => { cx.stop_propagation(); finish(); closeBot(id); })
          .child(svg("mods/pane/close.svg").size(12)));
    };
    if (hidden) return v_flex().id("bot-menu").size_full().overflow_y_scrollbar().p(5).bg(t.popover)
      .children(tabs.filter((tab) => hidden.includes(tabId(tab))).map(item));
    const compact = this.width < tabs.length * 119;
    const more = compact ? tabs.map(tabId).filter((id) => id !== selected) : [];
    return h_flex().size_full().items_end()
      .on_size_change(({ width }, cx) => { this.width = width / Number(settings().zoom); cx.notify(); })
      .child(h_flex().w_full().min_w(0).h(35).gap(4).items_center()
        .child(div().w(1).h(20).mr(4).flex_none().bg(t.border))
        .children(tabs.filter((tab) => !more.includes(tabId(tab))).map(item))
        .when(more.length > 0, (el) => el.child(div().id("more-bots").rounded(11).px(7).py(4).text_size(11.5)
          .flex_none().bg(t.raised).text_color(t.muted).cursor_pointer().hover((s) => s.bg(t.hover))
          .on_mouse_down("left", stop).on_click(() => openOverlay({ mod: MODS.bots, kind: "popup", width: 220,
            props: { view: "tabs", hidden: more } }))
          .child(`${more.length} ›`))));
  }
}
