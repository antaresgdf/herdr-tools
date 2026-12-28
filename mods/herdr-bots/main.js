import { div, View } from "gpui-kit";
import { checking, props, theme } from "herdr";
import { Button, connectFeed } from "./button.js";
import { Chat, ChatView } from "./chat.js";
import { Dialog } from "./dialog.js";
import { botTabs, cancelConnect } from "./open.js";
import { Panel } from "./panel.js";
import { SpaceChat } from "./space.js";
import { Tabs } from "./tabs.js";

export default class Bots extends View {
  init(_props, cx) {
    if (!checking()) connectFeed();
    const view = props()?.view;
    if (view === "button") this.view = new Button(cx);
    if (view === "tabs") this.view = new Tabs();
    if (view === "chat" && !checking()) this.view = new Chat(cx);
    if (view === "project" && !checking()) this.view = new SpaceChat(cx);
    if (view === "panel") this.view = new Panel();
    if (view === "dialog" && !checking()) this.view = new Dialog(props(), cx);
  }

  close() {
    if (this.view instanceof ChatView) return this.view.close();
    if (this.view instanceof Dialog) this.view.dispose();
    if (!(this.view instanceof Button)) return;
    for (const tab of botTabs()) if (tab.connect) cancelConnect(tab);
  }

  render(cx) {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    return this.view ? this.view.render(t, cx) : div().size_full();
  }
}
