// Agents in Herdr: which agents the + menu offers, Herdr's skills for them,
// plan limits and an activity dashboard. The herdr-agents CLI (herdr-tools/ws)
// reads limits, tokens and skill folders; this mod shows them.
//
// Views, chosen by props().view:
//   "settings" (default)  dialog: Agents, Skills and Usage tabs (settings.js)
//   "usage"               sidebar block under Agents: plan limits; it also
//                         fetches them on schedule and records agent activity (panel.js)
//   "activity"            a tab: limits, agents now, today's time, tokens (dashboard.js)
//                         and a page of the agents' sessions (sessions.js)
import { View } from "gpui-kit";
import { checking, props, theme } from "herdr";
import { Dashboard } from "./dashboard.js";
import { UsagePanel } from "./panel.js";
import { Settings } from "./settings.js";

export default class HerdrAgents extends View {
  init(_props, cx) {
    const options = props() ?? {};
    const live = !checking();
    this.view = options.view === "usage" ? new UsagePanel(options, cx, live)
      : options.view === "activity" ? new Dashboard(options, cx, live)
      : new Settings(options, cx, live);
  }

  render(cx) {
    const view = /** @type {{ render(t: Record<string, import("gpui-kit").Color>, cx: unknown): any }} */ (this.view);
    return view.render(/** @type {Record<string, import("gpui-kit").Color>} */ (theme()), cx);
  }

  // close is Herdr's last call to the copy: the view writes what it still holds
  // (the activity log). Views name that closeView: Settings.close dismisses its dialog.
  async close() {
    await /** @type {{ closeView?(): unknown }} */ (this.view).closeView?.();
  }
}
