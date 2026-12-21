import { View, div, svg, image } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import { theme, spaces, panes, knownAgents, run, openOverlay, closeOverlay, props, window, keys, shared, setShared, home } from "./herdr.js";
// Fork of Herdr's new-menu (see docs/agents.md): the rows below the
// agents follow ws (wsmenu.js); agents not installed give way to Agents settings.
import { placeItems, menuHeight } from "./wsmenu.js";
import { newTaskDialog, openTaskDialog, reposDialog, spaceDialog, wsPlace, WS_SPACES } from "./dialogs.js";
import { settingsDialog } from "./catalog.js";
import { canChat, chatTab } from "./project.js";

// The last agents each machine reported, shown at once while knownAgents() checks again.
const KNOWN = "new-menu.agents";

function formatShortcut(keys, mac) {
  const labels = mac
    ? { control: "⌃", alt: "⌥", shift: "⇧", platform: "⌘", function: "Fn" }
    : { control: "Ctrl", alt: "Alt", shift: "⇧", platform: "Super", function: "Fn" };
  const modifier = new Map([
    ["ctrl", "control"], ["alt", "alt"], ["shift", "shift"], ["fn", "function"],
    ["cmd", "platform"], ["super", "platform"], ["win", "platform"],
    ["secondary", mac ? "platform" : "control"],
  ]);
  const keyLabels = new Map([...Object.entries(labels), ["escape", "Esc"], ["pageup", "Page Up"], ["pagedown", "Page Down"]]);
  const lowerAscii = text => text.replace(/[A-Z]/g, letter => letter.toLowerCase());

  return (keys ?? "").split(/\p{White_Space}+/u).filter(Boolean).map(stroke => {
    const parts = stroke.split("-");
    const held = new Set();
    let key;
    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      const lower = lowerAscii(part);
      const mod = modifier.get(lower);
      if (mod) {
        held.add(mod);
      } else if (i === parts.length - 1) {
        if (/^[A-Z]$/.test(part)) held.add("shift");
        key = lower;
      } else if (parts[i + 1] === "" && stroke.endsWith("-")) {
        key = "-";
        break;
      } else if (parts[i + 1].length > 1 && parts[i + 1].startsWith(">")) {
        key = part;
        i++;
      } else {
        return stroke;
      }
    }
    // A modifier-only stroke presses the first held key in GPUI's priority order.
    if (key === undefined) {
      key = ["shift", "control", "alt", "platform", "function"].find(mod => held.has(mod));
      if (key === undefined) return stroke;
      held.delete(key);
    }
    const first = [...key][0] ?? "";
    const label = keyLabels.get(key) ?? first.toUpperCase() + key.slice(first.length);
    return [...Object.keys(labels).filter(mod => held.has(mod)).map(mod => labels[mod]), label].join(mac ? "" : " ");
  }).join(", ");
}

function shortcut(name) {
  const k = keys().find(b => b.section === "global" && b.action === name);
  return formatShortcut(k?.keys, window()?.platform === "macos");
}

export default class NewMenu extends View {
  init(_props, cx) {
    const machine = spaces().find(s => s.active)?.machine;
    const where = machine ?? "";
    this.agents = shared(KNOWN)?.[where] ?? [];
    this.handle = cx.focus_handle();
    this.handle.focus();
    cx.spawn(async cx => {
      try {
        this.agents = await knownAgents({ on: machine });
        this.checked = true;
        setShared(KNOWN, { ...shared(KNOWN), [where]: this.agents });
      }
      catch { this.failed = true; }
      cx.notify();
    });
  }
  row(id, icon, name, action, hint = "", enabled = true, other = null) {
    const t = theme();
    return h_flex().id(id).h(31).px(9).gap(10).rounded(7).items_center().flex_none()
      .text_color(enabled ? t.foreground : t.dim).when(enabled, el => el.hover(s => s.bg(t.selected)))
      .on_click(() => { if (enabled) { closeOverlay(props().overlay); action(); } })
      .child(icon).child(div().flex_1().min_w(0).truncate().child(name))
      .when(Boolean(other), el => el.child(other)).child(div().min_w(8).text_size(11).text_color(t.dim).child(hint));
  }
  render() {
    const t = theme();
    const space = spaces().find(s => s.active);
    const startTerminal = agent => run("tab.new", { space: space?.id, argv: agent.run });
    const installed = this.agents.filter(a => a.installed);
    const status = this.failed ? "Could not check installed agents"
      : installed.length > 0 ? null : this.checked ? "No agents to start: turn one on in Agents settings" : "Checking installed agents…";
    const machine = space?.machine ?? null;
    const here = panes().find(p => p.focused)?.cwd;
    // The chat's agent runs on this computer, so a space elsewhere has only the terminal.
    const folder = here || space?.folder || home(), chats = agent => !machine && canChat(agent.key);
    const startAgent = agent => chats(agent) ? run("tab.new", chatTab({ space: space?.id, folder, agent: agent.key })) : startTerminal(agent);
    const way = (agent, label, start) => div().id(label.toLowerCase() + "-" + agent.key).px(7).py(2).rounded(6).flex_none().text_size(11).text_color(t.muted)
      .border_1().border_color(t.border).hover(s => s.bg(t.hover).text_color(t.foreground)).role("button").accessibility_label(`${agent.name}: ${label}`)
      .on_click((_e, cx) => { cx.stop_propagation(); closeOverlay(props().overlay); start(agent); }).child(label);
    const ways = agent => h_flex().gap(4).flex_none().child(way(agent, "Chat", startAgent)).child(way(agent, "Terminal", startTerminal));
    const ws = wsPlace(space?.id, shared(WS_SPACES));
    const dialogs = {
      "space": () => spaceDialog({ dir: here || space?.folder || "~", machine }),
      "task-new": () => newTaskDialog({ dir: ws.root, machine: ws.machine }),
      "task-open": () => openTaskDialog({ dir: ws.root, machine: ws.machine }),
      "repos": () => reposDialog({ root: ws.root, machine: ws.machine }),
    };
    // Elements are single-use: each row draws its own icon.
    const icons = { plus: () => div().w(14).child("+"), branch: () => svg("mods/workspace-chrome/branch.svg").size(14), layers: () => svg("mods/workspace-chrome/layers.svg").size(14) };
    const places = placeItems({ ws });
    return v_flex().min_h(0).w_full().h(menuHeight(installed.length + (status ? 1 : 0) + 1, places.length)).bg(t.popover).p(5).text_size(12.8)
      .id("new-menu").track_focus(this.handle)
      .on_key_down((e) => {
        if (e.modifiers.control || e.modifiers.platform || e.modifiers.alt) return;
        const agent = /^[1-9]$/.test(e.key) ? installed[Number(e.key) - 1] : null;
        if (!agent) return;
        closeOverlay(props().overlay);
        startAgent(agent);
      })
      .child(this.row("terminal", svg("icons/shell.svg").size(14), "Terminal", () => run("tab.new", { space: space?.id }), shortcut("tab.new")))
      .child(div().px(9).pt(8).pb(4).text_size(11).text_color(t.dim).child("Start an agent"))
      .child(v_flex().flex_1().min_h(0).overflow_y_scrollbar()
        .children(installed.map((a, i) => this.row(a.key, a.tint ? svg(a.icon).size(14).text_color(t.foreground) : image(a.icon).size(14), a.name,
          () => startAgent(a), i < 9 ? String(i + 1) : "", true, chats(a) ? ways(a) : null)))
        .when(Boolean(status), el => el.child(div().px(9).py(6).text_color(t.dim).child(status)))
        .child(this.row("agents-settings", svg("mods/workspace-chrome/settings.svg").size(14), "Agents settings…", () => openOverlay(settingsDialog("agents")))))
      .child(div().h(1).mx(4).my(5).bg(t.border))
      .children(places.map(p => this.row(p.id, icons[p.icon](), p.label, () => openOverlay(dialogs[p.open]()))));
  }
}
