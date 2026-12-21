// Opening the Activity tab at a page: the tab the shown space already has, else a new one.
import { panes, setShared, spaces } from "herdr";
import { onMain } from "./navigation.js";
import { activityTab } from "./catalog.js";
import { MODS } from "./contracts.js";

export const VIEW = "agents.activity.page"; // shared: "activity" or "sessions"

export function openActivity(page = "activity") {
  setShared(VIEW, page);
  const space = spaces().find((s) => s.active);
  const tab = activityTab(space, panes());
  if (tab) onMain(["tab.select", { id: tab }]);
  else onMain(["tab.new", { name: "Activity", mod: MODS.agents, props: { view: "activity" } }]);
}
