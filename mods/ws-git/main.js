// ws tasks in Herdr. The ws CLI (herdr-tools/ws) does the work; this mod shows it.
//
// Views, chosen by props().view:
//   "up" (default)  dialog: pick or type a task, run `ws up`, then show its space;
//                   or remove a task with `ws rm` after showing what it would lose
//   "task"          dialog: New task; `ws up` and an agent in its space (task.js)
//   "button"        the Repos button beside Files and Changes in the tab row
//   "panel"         the Repos panel in the layout's panel stack: `ws status` of
//                   the task or project of the focused terminal, with fetch,
//                   pull and push for every repository; a repository's
//                   changes, history, branches and tags (history.js, repo.js)
//   "space"         dialog: New space; a git checkout becomes a monorepo project, a
//                   folder of clones a multi-repo one, an empty folder a new project (space.js)
//   "repos"         dialog: a project's repositories, ws check and its fixes (compose.js)
//   "unlock"        dialog: the passphrase of an SSH key another machine's git waits for (unlock.js)
//   "login"         dialog: a machine that needs a login, with a key or a password (login.js)
//   "update"        dialog: bring a machine up to this computer (update.js)
//   "diff"          a tab of the space: one file's change, staged, unstaged or
//                   of a commit, opened from the panel (difftab.js)
import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, InputState, Input, TextareaState } from "gpui-base";
import {
  run, props, closeOverlay, openOverlay, theme, spaces, checking, window,
  layout, shared, setShared, nextCommand, settings, notify,
} from "herdr";
import { Nav } from "./history.js";
import { ws, wsCall, wsJSON, json, failure, failureOn, upOutcome, explain, UP_TIMEOUT } from "./ws.js";
import { NewSpace, showSpace, openNewSpace } from "./space.js";
import { NewTask } from "./task.js";
import { newTaskDialog, openTaskDialog, reposDialog, updateDialog } from "./dialogs.js";
import { Drafts } from "./drafts.js";
import { Composition } from "./compose.js";
import { UnlockKey, UNLOCKED } from "./unlock.js";
import { LogIn } from "./login.js";
import { UpdateMachine } from "./update.js";
import { machineOfCommand } from "./machineupdate.js";
import { DiffTab } from "./difftab.js";
import { button, iconButton, checkbox, spinner, note, plural, EDGE, LIST, ROW, BOX } from "./ui.js";
import { BLOCKS, KEYS } from "./contracts.js";
import { findNode } from "./area.js";
import { onMain, spaceFocus } from "./navigation.js";
import { DiskWatch, places, gitMatters, within } from "./watch.js";

const PANEL = BLOCKS.reposPanel; // the panel's block id in the BLOCKS.panelBody stack
const NET_TIMEOUT = 300_000; // fetch, pull and push
const REFRESH_MS = 10_000;
const ICON = "mods/workspace-chrome/layers.svg";
const BUTTON_BLOCK = BLOCKS.reposButton; // the button's block id in the layout
const BUTTON_GAP = 4;
// Shared request from the button to the panel: {repo, at}; a new `at` opens the history.
const OPEN_HISTORY = "ws-git.history";

// panelShown reports whether the layout shows the Repos panel now.
function panelShown() {
  const root = layout();
  const panel = findNode(root, BLOCKS.panel), body = findNode(root, BLOCKS.panelBody);
  return Boolean(panel && !panel.hidden && body?.active === PANEL);
}

function showPanel() {
  run("layout.select", { stack: BLOCKS.panelBody, child: PANEL });
  run("layout.show", { id: BLOCKS.panel });
}

function togglePanel() {
  if (panelShown()) run("layout.hide", { id: BLOCKS.panel });
  else showPanel();
}

// contextDir is where the focused terminal is, else its space's folder.
function contextDir() {
  const f = spaceFocus();
  return f?.cwd || spaces().find((s) => s.id === f?.space)?.folder || null;
}

function focusedMachine() {
  return spaceFocus()?.machine ?? null;
}

// openRepos opens the Repositories dialog of the project dir is in; outside
// a project, the dialog that makes dir one.
async function openRepos(dir, machine) {
  if (!dir) return;
  try {
    const where = await wsJSON(dir, ["where", "--json"], { on: machine });
    if (where) openOverlay(reposDialog({ root: where.root, machine }));
    else openNewSpace({ dir, machine, create: false });
  } catch (e) {
    notify({ title: "Repositories", body: e.message, level: "error" });
  }
}


export default class WsTasks extends View {
  init(_props, cx) {
    this.view = props()?.view ?? "up";
    this.handle = cx.focus_handle();
    if (this.view === "button") this.initButton(cx);
    else if (this.view === "panel") this.initPanel(cx);
    else if (this.view === "space") this.screen = new NewSpace(this.handle);
    else if (this.view === "repos") this.screen = new Composition(this.handle, cx);
    else if (this.view === "task") this.screen = new NewTask(this.handle, cx);
    else if (this.view === "unlock") this.screen = new UnlockKey(this.handle);
    else if (this.view === "login") this.screen = new LogIn(this.handle, cx);
    else if (this.view === "update") this.screen = new UpdateMachine(this.handle, cx);
    else if (this.view === "diff") this.screen = new DiffTab(cx);
    else this.initUp(cx);
  }

  render(cx) {
    if (this.view === "button") return this.renderButton();
    if (this.view === "panel") return this.renderPanel(cx);
    if (this.screen) return this.screen.render(cx);
    return this.renderUp();
  }

  // Herdr closes the view: a diff tab leaves the list of open diff tabs.
  close() {
    this.disk?.stop();
    if (this.screen instanceof DiffTab) this.screen.closeView();
    if (this.screen instanceof Composition || this.screen instanceof NewSpace) this.screen.agents?.close();
    if (this.screen instanceof NewTask) this.screen.catalog.close();
  }

  // --- button ---

  initButton(cx) {
    if (checking()) return;
    // The tab row shows a button for, and restores per space, every panel
    // listed here: list the panels this layout has, ours included, so a
    // panel the layout dropped (such as Changes) loses its button too.
    const present = (findNode(layout(), BLOCKS.panelBody)?.children ?? []).map((c) => c.id);
    const panels = /** @type {string[]} */ (shared(KEYS.panels) ?? ["files", "changes"]);
    const next = [...panels.filter((p) => present.includes(p) && p !== PANEL), PANEL];
    if (next.join() !== panels.join()) setShared(KEYS.panels, next);
    // Palette entries reach the shown button: ws-git.toggle, .history, .space, .task and .repos;
    // the sidebar's Update notice, ws-git.update_<machine in hex>.
    cx.spawn(async (cx) => {
      for (;;) {
        const command = await nextCommand();
        if (command === "toggle") togglePanel();
        if (command === "history") {
          showPanel();
          setShared(OPEN_HISTORY, { repo: null, at: Date.now() });
        }
        if (command === "space") openNewSpace({ dir: contextDir(), machine: focusedMachine() });
        if (command === "repos") await openRepos(contextDir(), focusedMachine());
        if (command === "task") openOverlay(newTaskDialog({ dir: contextDir(), machine: focusedMachine() }));
        const machine = machineOfCommand(command);
        if (machine) openOverlay(updateDialog({ machine }));
        cx.notify();
      }
    });
  }

  renderButton() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const on = panelShown();
    // The tab row's button strip is 35px high.
    return h_flex().id("ws-button-row").size_full().items_end().justify_start()
      .child(h_flex().h(35).items_center()
        .child(h_flex().id("panel-ws-git").h(28).px(9).gap(6).flex_none().items_center().rounded(7)
          .on_size_change(({ width }) => this.fitBlock(width))
          .accessibility_label("Repos").text_size(12.5)
          .when(on, (el) => el.bg(t.selected)).text_color(on ? t.foreground : t.muted)
          .hover((s) => s.bg(t.hover)).cursor_pointer()
          .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
          .on_click(() => togglePanel())
          .child(svg(ICON).size(14)).child("Repos")));
  }

  // Leave the same gap before Bots as Files leaves before Repos.
  fitBlock(width) {
    const px = Math.ceil(width / /** @type {number} */ (settings().zoom)) + BUTTON_GAP;
    if (px === this.blockPx || checking()) return;
    this.blockPx = px;
    run("layout.resize", { id: BUTTON_BLOCK, px });
  }

  // --- panel ---

  initPanel(cx) {
    this.dir = null;
    this.machine = null; // the machine dir is on, null for this computer
    this.report = null; // the last `ws status --json` of dir on machine; null until it came for a new place
    this.error = null;
    this.outside = false; // the folder is in no ws project
    this.candidate = null; // outside: {dir, machine, report} of `ws init -dry-run`, what the folder could become
    this.busy = null;
    this.output = []; // {text, error} lines of the last fetch, pull or push
    this.unlockedAt = /** @type {any} */ (shared(UNLOCKED))?.at ?? 0; // keys unlocked before this copy started are old
    this.nav = null; // the open screens, drawn instead of the repositories
    this.historyAt = /** @type {any} */ (shared(OPEN_HISTORY))?.at ?? 0; // requests before this copy started are old
    // Text fields of the screens; a state can only be made here, not in render.
    const commit = TextareaState.new({ placeholder: "Summary line, a blank line, then why. ⌘↵ commits" });
    commit.set_auto_grow(3, 10);
    // ⌘↵ commits; ↵ alone starts a new line.
    commit.on("submit", (e, cx) => { if (e.secondary) this.nav?.commitNow?.(cx); });
    const inputs = {
      commit,
      tagName: InputState.new({ placeholder: "Tag name, such as v1.2.0" }),
      tagMessage: InputState.new({ placeholder: "Message (default: the tag name)" }),
      origin: InputState.new({ placeholder: "URL of origin, such as git@host:group/repo.git" }),
    };
    for (const input of Object.values(inputs)) input.on("change", (_e, cx) => cx.notify());
    this.drafts = new Drafts(inputs);
    this.disk = new DiskWatch((paths, cx) => this.diskChanged(paths, cx));
    this.repos = null; // the repositories' folders the places are of
    /** @type {import("./watch.js").Place[]} */
    this.places = []; // where they keep their index, HEAD and branches (watch.js)
    this.stale = false; // the disk changed while nobody looked
    if (checking()) return;
    // What no watch tells: another machine's disk, and what was missed while the panel was hidden.
    cx.timer.every(REFRESH_MS, (cx) => {
      if (!this.looking() || this.busy || this.loading) return;
      if (!this.nav) this.refresh(cx);
      else if (this.machine || this.stale) this.showDisk(cx);
    });
  }

  // looking says whether someone can see the panel.
  looking() {
    return Boolean(window()?.visible && panelShown());
  }

  // follow keeps the shown project's folder followed, and the .git folders its
  // worktrees have outside it, where commits, branches and fetches show.
  follow(cx) {
    const r = this.machine ? null : this.report;
    if (!r) {
      this.repos = null;
      this.places = [];
      this.disk.stop();
      return;
    }
    const outside = this.places.filter((p) => p.common && !within(r.dir, p.common)).map((p) => /** @type {string} */ (p.common));
    this.disk.follow([...new Set([r.dir, ...outside])]);
    this.disk.start(cx);
    const paths = r.repos.map((s) => s.path), repos = paths.join("\0");
    if (repos === this.repos) return;
    this.repos = repos;
    if (!paths.length) { this.places = []; return; }
    cx.spawn(async (cx) => {
      const found = await places(paths).catch(() => []);
      if (repos !== this.repos) return;
      this.places = found;
      cx.notify();
    });
  }

  diskChanged(paths, cx) {
    if (!paths.some((path) => gitMatters(path, this.places))) return;
    if (this.looking() && !this.busy) return this.showDisk(cx);
    this.stale = true; // read when the panel shows, or the command that runs ends
  }

  // showDisk reads quietly what the panel shows.
  async showDisk(cx) {
    this.stale = false;
    await (this.nav ? this.nav.diskChanged(cx) : this.read(cx));
  }

  // openNav shows a first screen (Nav.log or Nav.repo) over the repositories.
  // It runs during render too: the screen redraws once its first load starts.
  openNav(first, cx) {
    const dir = this.report.dir, on = this.machine;
    this.nav = new Nav({
      dir, machine: on, inTask: Boolean(this.report.task), drafts: this.drafts,
      ws: (args, timeout) => wsJSON(dir, args, { on, timeout }),
      call: (args, timeout) => wsCall(dir, args, { on, timeout }),
      close: (cx) => { this.nav = null; this.refresh(cx); },
    }, first, cx);
  }

  refresh(cx) {
    this.loading = Boolean(this.dir);
    if (this.dir) cx.spawn(async (cx) => this.read(cx));
  }

  // read reads the status of the panel's folder; only the newest read lands.
  async read(cx) {
    const dir = this.dir, on = this.machine, seq = (this.seq = (this.seq ?? 0) + 1);
    if (!dir) return;
    this.stale = false;
    const here = () => seq === this.seq && dir === this.dir && on === this.machine; // the focus did not move on meanwhile
    try {
      const r = await ws(dir, ["status", "--json"], { on });
      if (!here()) return;
      const out = json(r);
      const report = out !== null && Array.isArray(out.repos) ? out : null;
      this.report = report;
      this.outside = report === null && /not inside a ws project/.test(r.stderr);
      if (report || this.outside) this.error = null;
      else this.error = out === null ? failureOn(r, on) : "ws printed an unknown status format: install the herdr-tools release these mods came with";
      // Scan a folder outside a project once: what it could become does not change every refresh.
      if (this.outside && (this.candidate?.dir !== dir || this.candidate?.machine !== on)) {
        const scan = await ws(dir, ["init", "-dry-run", "-json"], { on });
        if (!here()) return;
        this.candidate = { dir, machine: on, report: scan.code === 0 ? json(scan) : null };
      }
    } catch (e) {
      if (!here()) return;
      this.error = e.message;
    }
    this.loading = false;
    cx.notify();
  }

  // renderOutside says what the folder outside a project could become and offers it.
  renderOutside(t) {
    const c = this.candidate;
    const r = c?.dir === this.dir && c?.machine === this.machine ? c.report : null;
    const offer = r?.kind === "repo" && r.mono ? ["This git checkout is not a ws project yet. As a monorepo project, each task gets its own worktree of it.", r.dir]
      : r?.kind === "repos" ? ["This folder holds git clones and is not a ws project yet. As a multi-repo project, each task gets a worktree of every clone.", r.dir]
      : r?.kind === "folder" ? ["This folder is not a ws project. A new project can start here: a monorepo or a multi-repo one.", r.dir]
      : null;
    const text = offer ? offer[0]
      : r?.kind === "repo" ? `This folder is not in a ws project and cannot become one: ${r.note}.`
      : "This folder is not in a ws project. Focus a terminal in a project or a task root.";
    return v_flex().px(EDGE).gap(8)
      .child(note(t, text, t.dim))
      .when(Boolean(offer), (el) => el.child(h_flex().child(button(t, "ws-make-project", "Make it a ws project…",
        () => openNewSpace({ dir: offer[1], machine: c.machine, create: false }), { kind: "primary" }))));
  }

  op(name, cx) {
    if (this.busy || !this.report) return;
    this.busy = `ws ${name}…`;
    this.output = [];
    const on = this.machine, dir = this.report.dir, from = this.dir;
    cx.spawn(async (cx) => {
      let output;
      try {
        const r = await ws(dir, [name], { on, timeout: NET_TIMEOUT, again: { dir, op: name } });
        // ws prints "<repo>: error: …" for a repository that failed.
        output = r.stdout.trim().split("\n").filter(Boolean).map((text) => ({ text, error: /^[^:]+: error: /.test(text) }));
        if (r.code !== 0) output.push({ text: failureOn(r, on), error: true });
        else if (output.some((l) => l.error)) {
          // Some repositories failed: one line says where, and how git there signs in when that failed.
          output.push({ text: explain("some repositories failed.", on, `${r.stdout}\n${r.stderr}`), error: true });
        }
      } catch (e) {
        output = [{ text: explain(e.message, on), error: true }];
      }
      // The panel shows another place now: the lines are not that place's. A failure is still said.
      if (from === this.dir && on === this.machine) this.output = output;
      else if (output.some((l) => l.error)) {
        notify({ title: `ws ${name} in ${[on, dir].filter(Boolean).join(":")}`, body: output.filter((l) => l.error).map((l) => l.text).join("\n"), level: "error" });
      }
      this.busy = null;
      await this.showDisk(cx);
    });
  }

  renderPanel(cx) {
    // A tab without a terminal (a diff, a file) has no folder: the panel
    // keeps what it shows while one of its space has the keyboard.
    const f = spaceFocus();
    const keep = Boolean(f?.pane && !f.terminal && f.space === this.space && this.dir);
    this.space = f?.space ?? null;
    const dir = keep ? this.dir : contextDir();
    const machine = keep ? this.machine : focusedMachine();
    if ((dir !== this.dir || machine !== this.machine) && !checking()) {
      this.dir = dir;
      this.machine = machine;
      // The last place's report goes at once: its buttons would act on one place under the other's name.
      this.report = null;
      this.outside = false;
      this.error = null;
      this.output = [];
      this.nav = null;
      this.refresh(cx);
    }
    if (!checking()) {
      this.follow(cx);
      if (this.stale && !this.busy && this.looking()) cx.spawn(async (cx) => this.showDisk(cx));
    }
    const request = /** @type {any} */ (shared(OPEN_HISTORY));
    if (request && request.at !== this.historyAt && this.report) {
      this.historyAt = request.at;
      this.openNav(Nav.log(Boolean(this.report.task)), cx);
    }
    // The key this panel's run waited for is unlocked: the run again, where it is still shown.
    const unlocked = /** @type {any} */ (shared(UNLOCKED));
    if (unlocked && unlocked.at !== this.unlockedAt && !this.busy) {
      this.unlockedAt = unlocked.at;
      const again = unlocked.again;
      if (again && unlocked.machine === this.machine && again.dir === this.report?.dir) this.op(again.op, cx);
    }
    if (this.nav) return this.nav.render(cx);
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const r = this.report;
    const busy = Boolean(this.busy);
    const badge = (text, color, tip) => div().id(`ws-badge-${text}`).text_size(11.5).text_color(color).tooltip(tip).child(text);
    const opButton = (name, label, tip) => button(t, `ws-${name}`, label, (_e, cx) => this.op(name, cx),
      { disabled: busy, tooltip: busy ? `Wait: ${this.busy}` : tip });
    // The header is the one of Herdr's Files and Changes panels: 32px, the
    // name on the left, where it is on the right; then our icon buttons, whose
    // glyphs end EDGE from the panel's edge.
    const what = r ? (r.task ? `task ${r.task}` : "main checkouts") : dir?.split("/").pop() ?? "";
    const where = [this.machine, what].filter(Boolean).join(" · ");
    return v_flex().id("ws-panel").size_full().bg(t.surface).text_color(t.foreground)
      .child(h_flex().h(32).flex_none().pl(EDGE).pr(EDGE - 6).gap(8).items_center().text_size(12.5)
        .child(div().flex_none().font_medium().child(r ? r.project : "Repos"))
        .child(div().flex_1().min_w(0).truncate().text_right().text_color(t.dim).child(where))
        .when(this.loading || busy, (el) => el.child(spinner(t)))
        .when(Boolean(r), (el) => el
          .child(iconButton(t, "ws-refresh", "↻", "Refresh", (_e, cx) => this.refresh(cx), { disabled: this.loading }))
          .child(iconButton(t, "ws-open", "mods/workspace-chrome/plus.svg", "Open or create a task…", () => openOverlay(openTaskDialog({ dir: r.dir, machine: this.machine }))))
          .when(Boolean(r.task), (el) => el.child(iconButton(t, "ws-remove", "mods/workspace-chrome/x.svg", `Remove task ${r.task}…`, () => openOverlay(openTaskDialog({ dir: r.dir, machine: this.machine, remove: r.task })))))))
      .when(!r && !this.outside && !this.error, (el) => el.child(div().px(EDGE).child(note(t, dir ? "Reading the repositories…" : "Focus a terminal in a ws project or a task root.", t.dim))))
      .when(Boolean(r), (el) => el.child(h_flex().flex_none().px(BOX).pt(2).pb(6).gap(6)
        .child(button(t, "ws-history", "History", (_e, cx) => this.openNav(Nav.log(Boolean(r.task)), cx), { tooltip: "Commits of every repository by time" }))
        .child(div().flex_1())
        .child(opButton("fetch", "Fetch", "Fetch origin in every repository"))
        .child(opButton("pull", "Pull", "Fast-forward every repository that has an upstream"))
        .child(opButton("push", "Push", "Push every repository with new commits"))))
      .when(Boolean(r), (el) => el.child(v_flex().id("ws-rows").px(LIST).gap(1).overflow_y_scroll().flex_1().children(r.repos.map((s) => {
        const changes = s.changed + s.untracked;
        // The row opens the repository's screen; its terminal button opens a shell there.
        return h_flex().gap(2).items_center()
          .child(h_flex().id(`ws-row-${s.repo}`).flex_1().min_w(0).px(ROW).py(4).gap(6).items_center().rounded(6)
            .role("button").accessibility_label(`Open ${s.repo}`).cursor_pointer().hover((st) => st.bg(t.hover))
            .on_click((_e, cx) => { this.openNav(Nav.repo(s.repo, Boolean(r.task)), cx); cx.notify(); })
            .child(v_flex().flex_1().min_w(0)
              .child(h_flex().gap(8).items_center()
                .child(div().flex_1().min_w(0).truncate().text_size(12.5).child(s.repo))
                .when(Boolean(s.error), (el) => el.child(badge("error", t.blocked, s.error)))
                .when(!s.error && s.behind > 0, (el) => el.child(badge(`↓${s.behind}`, t.blocked, `${s.upstream} has ${plural(s.behind, "commit")} this branch lacks`)))
                .when(!s.error && s.base !== s.upstream && s.base_behind > 0, (el) => el.child(badge(`base ↓${s.base_behind}`, t.blocked, `${s.base} has ${plural(s.base_behind, "commit")} this branch lacks`)))
                .when(!s.error && s.unpushed > 0, (el) => el.child(badge(`↑${s.unpushed}`, t.working, `${s.unpushed} commits for ws push`)))
                .when(!s.error && changes > 0, (el) => el.child(badge(`●${changes}`, t.working, `${s.changed} changed, ${s.untracked} untracked files`)))
                .when(!s.error && Boolean(s.unborn), (el) => el.child(badge("no commits", t.dim, "No commits yet. Tasks branch from the first commit: commit here, or make an empty one in Repositories…")))
                .when(!s.error && !s.unborn && Boolean(s.local), (el) => el.child(badge("local", t.dim, "No origin: ws fetch, pull and push skip this repository. Add one on its Branches tab")))
                .when(!s.error && Boolean(s.base_error), (el) => el.child(badge("no base", t.blocked, s.base_error))))
              .child(div().text_size(11).truncate().text_color(s.error ? t.blocked : t.dim)
                .child(s.error || (s.detached ? "(detached)" : s.branch))))
            .child(div().flex_none().text_color(t.dim).child("›")))
          .child(iconButton(t, `ws-term-${s.repo}`, "mods/workspace-chrome/terminal.svg", `Terminal in ${s.repo}`,
            () => onMain(["terminal.open", { folder: s.path, place: "down" }])));
      }))))
      .when(this.outside, (el) => el.child(this.renderOutside(t)))
      .when(busy, (el) => el.child(h_flex().px(EDGE).pt(6).gap(6).items_center().role("status").child(spinner(t)).child(note(t, this.busy, t.working))))
      .when(this.output.length > 0, (el) => el.child(v_flex().px(EDGE).pt(6).gap(1).children(this.output.map((line, i) =>
        div().id(`ws-out-${i}`).text_size(11.5).text_color(line.error ? t.blocked : t.dim).child(line.text)))))
      .when(Boolean(this.error), (el) => el.child(div().px(EDGE).pt(6).role("alert").child(note(t, this.error, t.blocked))))
      .child(div().h(BOX).flex_none());
  }

  // --- up dialog ---

  initUp(cx) {
    // Opened from a dialog spec: its dir and machine; from the palette: the focused terminal's.
    const p = props() ?? {};
    this.dir = p.dir ?? contextDir();
    this.machine = "machine" in p ? p.machine : focusedMachine();
    this.error = this.dir ? null : "Focus a terminal inside a ws project or task first.";
    this.busy = null;
    this.text = "";
    this.tasks = [];
    this.notice = [];
    this.removing = null; // {name, check, deleteBranches, busy, error}: the removal being confirmed
    this.input = InputState.new({ value: "" });
    this.input.on("change", (_e, cx) => { this.text = this.input.value(); cx.notify(); });
    this.input.on("submit", (_e, cx) => this.open(this.text.trim(), cx));
    this.input.focus();
    if (checking()) return;
    const remove = props()?.remove;
    if (remove && this.dir) this.startRemove(remove, cx);
    else cx.timer.after(300, () => this.input.focus());
    if (this.dir) this.loadTasks(cx);
  }

  loadTasks(cx) {
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.dir, ["ls", "--json"], { on: this.machine });
        const list = json(r);
        if (list === null) this.error = failureOn(r, this.machine);
        else this.tasks = list;
      } catch (e) {
        this.error = e.message;
      }
      cx.notify();
    });
  }

  open(name, cx) {
    if (!name || this.busy || !this.dir) return;
    this.busy = `ws up ${name}…`;
    this.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.dir, ["up", "--json", name], { timeout: UP_TIMEOUT, on: this.machine });
        const { res, error } = upOutcome(r);
        this.error = error && explain(error, this.machine, `${error}\n${r.stderr}\n${r.stdout}`);
        if (res) {
          // A failed setup keeps the worktrees: show the space and say what failed.
          showSpace(res.task, res.dir, this.machine);
          if (!error) closeOverlay(props().overlay);
        }
      } catch (e) {
        this.error = e.message;
      }
      this.busy = null;
      cx.notify();
    });
  }

  // startRemove asks ws what removing the task would do and shows it for
  // confirmation. It runs from init too, so the click that calls it redraws.
  startRemove(name, cx) {
    if (this.busy || !this.dir) return;
    const removing = { name, check: null, deleteBranches: false, busy: "Checking…", error: null };
    this.removing = removing;
    this.notice = [];
    this.handle.focus(); // Esc goes back to the task list
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.dir, ["rm", "--dry-run", "--json", name], { on: this.machine });
        const check = json(r);
        if (check === null || !Array.isArray(check.problems)) removing.error = failureOn(r, this.machine);
        else removing.check = check;
      } catch (e) {
        removing.error = e.message;
      }
      removing.busy = null;
      cx.notify();
    });
  }

  // remove runs ws rm, with --force when the person chose to lose what the check found,
  // then closes the spaces in the task root: their folders are gone.
  remove(cx) {
    const removing = this.removing;
    const check = removing?.check;
    if (!check || removing.busy || blocked(check)) return;
    const force = check.problems.length > 0;
    const args = ["rm", "--json", ...(force ? ["--force"] : []), ...(removing.deleteBranches ? ["--delete-branches"] : []), check.task];
    removing.busy = `ws rm ${check.task}…`;
    removing.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        // The project root outlives the task root, which may hold this.dir.
        const r = await ws(check.root, args, { timeout: NET_TIMEOUT, on: this.machine });
        const res = json(r);
        if (res === null || !Array.isArray(res.problems)) {
          removing.error = failureOn(r, this.machine);
        } else if (!res.removed) {
          // Something changed since the check: show the new problems.
          removing.check = res;
          removing.error = res.error || "Nothing was removed.";
        } else {
          for (const space of taskSpaces(check.dir, this.machine)) run("space.close", { id: space.id, confirmed: true });
          if (this.dir === check.dir || this.dir.startsWith(check.dir + "/")) this.dir = check.root;
          this.removing = null;
          this.notice = [`Removed ${check.task}`, ...r.stderr.split("\n").filter((l) => /^(deleted|kept) branch/.test(l))];
          if (res.error) this.error = res.error;
          this.loadTasks(cx);
        }
      } catch (e) {
        removing.error = e.message;
      }
      removing.busy = null;
      cx.notify();
    });
  }

  renderUp() {
    if (this.removing) return this.renderRemove();
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const label = (text) => div().pt(14).pb(6).text_size(11.5).text_color(t.dim).child(text);
    return v_flex().id("ws-up").track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key === "escape") { closeOverlay(props().overlay); cx.stop_propagation(); }
      })
      .size_full().p(18).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().text_size(15).font_semibold().child("Open task"))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .when(Boolean(this.dir), (el) => el.child(div().pt(4).text_size(11.5).text_color(t.dim).child(this.machine ? `${this.dir} on ${this.machine}` : this.dir)))
      .child(label("New or existing task, such as ABC-123"))
      .child(Input.new(this.input).h(36).px(10).rounded(9).border_1().border_color(t.accent)
        .bg(t.background).text_size(12.8).text_color(t.foreground))
      .when(this.tasks.length > 0, (el) => el.child(label("Tasks")).child(
        v_flex().id("ws-tasks").gap(2).overflow_y_scroll().flex_1().children(this.tasks.map((task) =>
          h_flex().gap(2).items_center()
            .child(h_flex().id(`ws-task-${task.task}`).flex_1().min_w(0).px(8).py(5).gap(10).rounded(6).cursor_pointer()
              .hover((s) => s.bg(t.hover))
              .on_click((_e, cx) => this.open(task.task, cx))
              .child(div().flex_1().min_w(0).truncate().text_size(12.8).child(task.task))
              .child(div().text_size(11.5).text_color(task.changed + task.unpushed + task.errors > 0 ? t.blocked : t.dim)
                .child(summary(task))))
            .child(h_flex().id(`ws-rm-${task.task}`).size(26).flex_none().items_center().justify_center().rounded(6)
              .accessibility_label(`Remove ${task.task}`).text_size(14).text_color(t.dim)
              .cursor_pointer().hover((s) => s.bg(t.hover).text_color(t.blocked))
              .on_click((_e, cx) => { this.startRemove(task.task, cx); cx.notify(); })
              .child("×"))))))
      .when(Boolean(this.busy), (el) => el.child(div().pt(12).text_size(12).text_color(t.working).child(this.busy)))
      .when(this.notice.length > 0, (el) => el.child(v_flex().pt(12).children(this.notice.map((line) =>
        div().text_size(12).text_color(t.dim).child(line)))))
      .when(Boolean(this.error), (el) => el.child(div().pt(12).text_size(12).text_color(t.blocked).child(this.error)));
  }

  renderRemove() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const { name, check, busy, error, deleteBranches } = this.removing;
    const back = () => { this.removing = null; this.input.focus(); };
    const problems = check?.problems ?? [];
    const isBlocked = check ? blocked(check) : false;
    const loses = problems.filter((p) => p.forceable && p.kind !== "unpushed");
    const kept = problems.filter((p) => p.kind === "unpushed");
    const stops = problems.filter((p) => !p.forceable);
    const open = check ? taskSpaces(check.dir, this.machine) : [];
    const can = Boolean(check) && !busy && !isBlocked;
    const force = problems.length > 0;
    // The CLI's advice on flags means nothing here.
    const plain = (p) => `${p.repo ? p.repo + ": " : ""}${p.message.replace(/; (use --force|move it away or use --force).*$/, "")}`;
    const group = (title, list, color) => list.length === 0 ? [] : [
      div().pt(6).text_size(12).font_semibold().child(title),
      ...list.map((p) => v_flex().gap(1)
        .child(note(t, plain(p), color))
        .when(Boolean(p.files?.length), (el) => el.child(div().pl(12).text_size(11.5).text_color(t.dim)
          .child(p.files.join(", ") + (p.files.length >= 10 ? ", …" : ""))))),
    ];
    return v_flex().id("ws-rm").track_focus(this.handle).role("alert_dialog")
      .on_key_down((e, cx) => {
        if (e.key !== "escape") return;
        back();
        cx.stop_propagation();
        cx.notify();
      })
      .size_full().p(18).gap(10).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(15).font_semibold().child(`Remove task ${name}?`))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .child(v_flex().id("ws-rm-body").flex_1().min_h(0).gap(6).overflow_y_scroll()
        .when(Boolean(check), (el) => el
          .child(note(t, check.dir, t.dim))
          .child(note(t, `Removes the worktrees of ${check.worktrees.join(", ") || "no repository"} and the task root. Branches stay unless you delete them below.`))
          .children(open.map((sp) => note(t, `Closes the space “${sp.name}” and ends its terminals.`, t.working)))
          .children(group("Cannot remove:", stops, t.blocked))
          .children(group("Removing deletes:", loses, t.working))
          .children(group("Kept:", kept, t.muted)))
        .when(Boolean(busy), (el) => el.child(h_flex().gap(6).items_center().role("status").child(spinner(t)).child(note(t, busy, t.working))))
        .when(Boolean(error), (el) => el.child(div().role("alert").child(note(t, error, t.blocked)))))
      .child(checkbox(t, "ws-rm-branches", "Also delete the task branches already merged into their base", deleteBranches,
        (value) => { this.removing.deleteBranches = value; }))
      .child(h_flex().justify_end().gap(8)
        .child(button(t, "ws-rm-cancel", "Cancel", () => back()))
        .when(Boolean(check) && !isBlocked, (el) => el.child(button(t, "ws-rm-yes", force ? `Remove ${name} anyway` : `Remove ${name}`,
          (_e, cx) => this.remove(cx), { kind: "danger", disabled: !can }))));
  }
}

// blocked reports a problem of a ws rm check that --force does not override.
function blocked(check) {
  return check.problems.some((p) => !p.forceable);
}

// taskSpaces are the spaces on machine whose folder is the task root or inside it.
function taskSpaces(dir, machine) {
  return spaces().filter((s) => (s.machine ?? null) === (machine ?? null) && s.folder && (s.folder === dir || s.folder.startsWith(dir + "/")));
}

function summary(task) {
  const parts = [];
  if (task.changed) parts.push(`${task.changed} with changes`);
  if (task.unpushed) parts.push(`${task.unpushed} unpushed`);
  if (task.errors) parts.push(`${task.errors} errors`);
  return parts.length ? parts.join(", ") : "clean";
}
