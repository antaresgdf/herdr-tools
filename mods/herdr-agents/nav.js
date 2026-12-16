// Opening the Activity tab: the one the shown space already has, else a new one.
import { panes, spaces } from "herdr";
import { onMain } from "./navigation.js";
import { activityTab } from "./catalog.js";
import { MODS } from "./contracts.js";

export function openActivity() {
  const space = spaces().find((s) => s.active);
  const tab = activityTab(space, panes());
  if (tab) onMain(["tab.select", { id: tab }]);
  else onMain(["tab.new", { name: "Activity", mod: MODS.agents, props: { view: "activity" } }]);
}
