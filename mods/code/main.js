// Code: view and edit the files of a space, as in VS Code. Views, chosen by
// props().view:
//   "panel"    the side panel: Files, Search, Problems, References (panel.js)
//   "button"   the Files button in the tab row, beside Repos
//   "editor"   a space tab or the bot area's file (editor.js)
//   "picker"   Quick Open: files, lines, symbols (picker.js)
//   "menu", "confirm", "prompt", "compare"   dialogs (dialogs.js)
// Language features come from the language-server daemon (lspd), on this computer.
import { View } from "gpui-kit";
import { h_flex } from "gpui-base";
import { props, theme, settings, checking, run, nextCommand, focused, panes, openOverlay, shared, setShared, layout, notify } from "herdr";
import { Panel, panelShown } from "./panel.js";
import { FileView } from "./editor.js";
import { Picker } from "./picker.js";
import { DiagramViewer } from "./viewer.js";
import { Dialog } from "./dialogs.js";
import { showPanel, PANEL_BLOCK, spaceOf, workspaceOf } from "./context.js";
import { icon } from "./widgets.js";
import { BLOCKS, KEYS, MODS } from "./contracts.js";
import { botView, findNode } from "./area.js";

const BUTTON_BLOCK = BLOCKS.codeButton;

class Button {
  constructor(cx) {
    this.blockPx = null;
    if (checking()) return;
    // The tab row restores, per space, only the panels listed in shared
    // KEYS.panels (the Repos button keeps its own there too).
    const body = findNode(layout(), BLOCKS.panelBody);
    const present = (body?.children ?? []).map((c) => c.id);
    const panels = /** @type {string[]} */ (shared(KEYS.panels) ?? []);
    if (present.includes(PANEL_BLOCK) && !panels.includes(PANEL_BLOCK)) {
      setShared(KEYS.panels, [PANEL_BLOCK, ...panels.filter((p) => present.includes(p))]);
    }
    // Global commands (keys, palette) reach every shown copy. The button is
    // always shown, so it answers them; a focused file answers its own
    // (search with its selection, Quick Open with its file).
    cx.spawn(async (cx) => {
      for (;;) {
        const command = await nextCommand();
        try { await this.command(command); } catch { /* a command without a workspace does nothing */ }
        cx.notify();
      }
    });
  }

  async command(command) {
    const view = botView(layout());
    if (view && command === "close") return run(`${MODS.bots}.close`);
    const pane = panes().find((p) => p.pane === focused()?.pane);
    const editor = view ? view === BLOCKS.botCode : pane?.mod === MODS.code;
    if (editor && command !== "explorer" && command !== "problems") return;
    if (command === "explorer") {
      if (panelShown()) run("layout.hide", { id: BLOCKS.panel });
      else showPanel("files");
    } else if (command === "searchFiles") showPanel("search");
    else if (command === "problems") showPanel("problems");
    else if (command === "quickOpen" || command === "symbols") {
      const space = spaceOf(focused()?.space);
      let ws;
      try {
        ws = space && await workspaceOf(space);
      } catch (e) {
        // A machine away or busy: say so instead of opening nothing.
        notify({ title: command === "symbols" ? "Symbols" : "Quick Open", body: String(e?.message ?? e), level: "warning" });
        return;
      }
      if (!ws) return;
      openOverlay({ mod: MODS.code, kind: "dialog", width: 640,
        props: { view: "picker", prefix: command === "symbols" ? "#" : "", space: space.id, machine: ws.machine, root: ws.root, path: null, lsp: false } });
    }
  }

  fitBlock(width) {
    const px = Math.ceil(width / /** @type {number} */ (settings().zoom)) + 4;
    if (px === this.blockPx || checking()) return;
    this.blockPx = px;
    run("layout.resize", { id: BUTTON_BLOCK, px });
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const on = panelShown();
    return h_flex().id("code-button-row").size_full().items_end().justify_end()
      .child(h_flex().h(35).items_center()
        .child(h_flex().id("panel-code").h(28).px(9).gap(6).flex_none().items_center().rounded(7)
          .on_size_change(({ width }) => this.fitBlock(width))
          .accessibility_label("Files").tooltip("Files (⇧⌘E)").text_size(12.5)
          .when(on, (el) => el.bg(t.selected)).text_color(on ? t.foreground : t.muted)
          .hover((s) => s.bg(t.hover)).cursor_pointer()
          .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
          .on_click(() => { if (on) run("layout.hide", { id: BLOCKS.panel }); else { run("layout.select", { stack: BLOCKS.panelBody, child: PANEL_BLOCK }); run("layout.show", { id: BLOCKS.panel }); } })
          .child(icon("files", 14)).child("Files")));
  }
}

// NoFile is an editor tab opened without a file (props.path), such as a
// tab of the editor's earlier version: it says so instead of failing.
class NoFile {
  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    return h_flex().size_full().items_center().justify_center().text_color(t.muted).text_size(13)
      .child("No file: this tab was opened without props.path. Close it and open the file again.");
  }
}

export default class Code extends View {
  init(_props, cx) {
    const view = props()?.view ?? "panel";
    if (view === "panel") this.impl = new Panel(cx);
    else if (view === "button") this.impl = new Button(cx);
    else if (view === "editor") this.impl = props().bot || typeof props().path === "string" ? new FileView(cx) : new NoFile();
    else if (view === "picker") this.impl = new Picker(cx);
    else if (view === "diagram") this.impl = new DiagramViewer(cx);
    else this.impl = new Dialog(cx);
  }

  render(cx) {
    return this.impl.render(cx);
  }

  async close() {
    const impl = /** @type {{ closeView?(): Promise<void>, close?(): void }} */ (this.impl);
    if (impl.closeView) await impl.closeView();
    else impl.close?.();
  }
}
