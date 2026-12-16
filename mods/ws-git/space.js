// The New space dialog: pick a folder (the current one is filled in), then
// make it a ws project if it is none yet:
//   - a folder of git clones becomes a multi-repo project: choose its
//     repositories and their settings (`ws init`);
//   - a git checkout becomes a monorepo project: its setup and copies (`ws init`);
//   - a folder without git, or one that does not exist, gets a new project:
//     a monorepo (git init or a clone) or a multi-repo one (clones and new
//     repositories), with an empty first commit (`ws init -create`).
// Then the project's agents: who starts in its tasks and writes its commit
// messages (`ws repo agents`); Skip leaves them for the Repositories dialog.
// A project or a task opens at once when an agent can write its commit
// messages, else after that step; a checkout that cannot be a project opens at once.
//
// props: machine (null: this computer), dir (the folder to start from),
// create (false: only make the folder a project, for a space already there).
// A new space can go to another machine Herdr reaches; there Browse… lists
// that machine's folders (herdr-tools fs ls), as the system's picker cannot.
import { div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input } from "gpui-base";
import { props, closeOverlay, openOverlay, theme, pickFolder, home, spaces, shared, setShared, machines } from "herdr";
import { onMain } from "./navigation.js";
import { ws, wsJSON, json, failure, failureOn, base, words, unwords, explain } from "./ws.js";
import { tool } from "./env.js";
import { execOn } from "./machines.js";
import { button, checkbox, spinner, note, field, tabs } from "./ui.js";
import { spaceDialog } from "./dialogs.js";
import { ProjectAgents, commitProblem, readAgents } from "./profiles.js";
import { DEFAULT, machineChoices } from "./catalog.js";
import { KEYS } from "./contracts.js";

// Shared: a project's composition changed; the sidebar reads where spaces are again.
export const COMPOSE_CHANGED = KEYS.composeChanged;

const CLONE_TIMEOUT = 600_000; // a new project may clone several repositories

// openNewSpace opens this dialog: { dir, machine, create }.
export function openNewSpace(options) {
  openOverlay(spaceDialog(options));
}

// showSpace selects the space opened at dir on machine, or makes one. With
// argv (an agent's command), the agent starts in a new tab of that space.
export function showSpace(name, dir, machine, argv) {
  const space = spaces().find((s) => (s.machine ?? null) === (machine ?? null) && s.folder === dir);
  if (space) {
    const steps = [];
    steps.push(["space.select", { id: space.id }]);
    if (argv) steps.push(["tab.new", { space: space.id, argv }]);
    onMain(...steps);
  } else onMain(["space.new", { name, folder: dir, machine: machine ?? "", ...(argv ? { argv } : {}) }]);
}

export class NewSpace {
  constructor(handle) {
    const p = props() ?? {};
    this.handle = handle;
    this.machine = p.machine ?? null;
    this.create = p.create !== false;
    this.step = "folder";
    this.busy = null;
    this.error = null;
    this.unstarted = false; // ws could not start: offer to open the folder without it
    this.report = null; // `ws init -dry-run`
    this.repos = []; // {name, url, hint, on, setup: InputState, copy: Map}
    this.link = new Map();
    this.copy = new Map();
    this.agents = /** @type {ProjectAgents | null} */ (null); // the agents step
    // The new project of a folder without git.
    this.layout = "mono";
    this.firstCommit = true;
    this.clone = InputState.new({ placeholder: "Empty: git init; or a URL such as git@host:group/repo.git" });
    this.clones = InputState.new({ placeholder: "URLs to clone, separated by spaces" });
    this.news = InputState.new({ placeholder: "Names of new empty repositories, separated by spaces" });
    for (const input of [this.clone, this.clones, this.news]) input.on("change", (_e, cx) => cx.notify());
    this.folder = InputState.new({ value: p.dir ?? "", placeholder: "Folder, such as ~/Work/project" });
    this.folder.on("change", (_e, cx) => cx.notify());
    this.folder.on("submit", (_e, cx) => this.next(cx));
    this.folder.focus();
    this.listing = null; // another machine's folders under Browse…: herdr-tools fs ls
    this.listingSeq = 0;
    this.listingBusy = false;
  }

  // reachable are the machines a new space can go to: this computer, and those whose layout Herdr has.
  reachable() {
    return machineChoices(machines(), this.machine);
  }

  // pick moves the new space to another machine: its folders differ, so the folder starts at its home.
  pick(machine, cx) {
    if (machine === this.machine || this.busy) return;
    this.machine = machine;
    this.folder.set_value("~");
    this.listing = null;
    this.listingSeq++; // a listing of the machine left behind does not land
    this.listingBusy = false;
    this.error = null;
    this.unstarted = false;
    cx.notify();
  }

  // list shows dir's folders on this.machine.
  list(dir, cx) {
    const seq = ++this.listingSeq, on = this.machine, typed = this.folder.value();
    this.error = null;
    this.listingBusy = true;
    cx.spawn(async (cx) => {
      // Only the newest listing of the machine still picked lands.
      const current = () => seq === this.listingSeq && on === this.machine;
      try {
        const r = await tool("herdr-tools", ["fs", "ls", "--", dir || "~"], { on });
        if (!current()) return;
        if (r.code !== 0) throw new Error(failure(r).replace(/^herdr-tools: /, ""));
        this.listing = JSON.parse(r.stdout);
        // A path typed while the listing came (the first one may install herdr-tools there) stays.
        if (this.folder.value() === typed) this.folder.set_value(this.listing.dir);
      } catch (e) {
        if (!current()) return;
        this.error = explain(e.message, on);
      }
      this.listingBusy = false;
      cx.notify();
    });
  }

  close() {
    this.agents?.close();
    closeOverlay(props().overlay);
  }

  // The typed folder as ws takes it: ~ is the home of the machine it runs on.
  path() {
    const text = this.folder.value().trim();
    if (text !== "~" && !text.startsWith("~/")) return text;
    if (this.machine) return text === "~" ? "." : text.slice(2); // relative to the remote home
    return home() + text.slice(1);
  }

  async browse(cx) {
    if (this.machine) {
      this.list(this.folder.value().trim(), cx);
      return;
    }
    const dir = await pickFolder({ prompt: "Choose" });
    if (dir) this.folder.set_value(dir);
    cx.notify();
  }

  // openPlain opens the folder as a space without ws; another machine's folder
  // is made absolute there first, as a space's folder must be.
  openPlain(cx) {
    const dir = this.path();
    if (!this.machine) {
      this.open(dir);
      return;
    }
    const on = this.machine;
    this.busy = `Looking at ${dir} on ${on}…`;
    this.error = null;
    cx.spawn(async (cx) => {
      try {
        // CDPATH would make cd print the folder too.
        const r = await execOn("sh", ["-c", 'CDPATH= cd -- "$1" && pwd -P', "herdr-space", dir], { on });
        if (r.code !== 0) throw new Error(r.stderr.trim() || `${dir} is not a folder`);
        this.busy = null;
        this.open(r.stdout.trim());
      } catch (e) {
        this.busy = null;
        this.error = explain(e.message, on);
      }
      cx.notify();
    });
  }

  next(cx) {
    const dir = this.path();
    if (!dir || this.busy) return;
    this.busy = `Looking at ${dir}…`;
    this.error = null;
    this.unstarted = false;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await ws(dir, ["init", "-dry-run", "-json"], { on: this.machine });
        const out = r.code === 0 ? json(r) : null;
        if (out === null) this.error = failureOn(r, this.machine);
        else await this.scanned(out, cx);
      } catch (e) {
        this.error = explain(e.message, this.machine);
        this.unstarted = true;
      }
      this.busy = null;
      cx.notify();
    });
  }

  async scanned(report, cx) {
    const repoOf = (r) => ({
      name: r.name, url: r.url, hint: r.hint, on: true,
      setup: InputState.new({ value: unwords(r.setup), placeholder: "Setup of a new worktree, such as npm ci" }),
      copy: new Map((r.copy ?? []).map((n) => [n, true])),
    });
    this.report = report;
    if (report.kind === "repos") {
      this.repos = report.repos.map(repoOf);
      this.link = new Map(report.link.map((n) => [n, true]));
      this.copy = new Map(report.copy.map((n) => [n, true]));
      this.step = "repos";
    } else if (report.kind === "repo" && report.mono) {
      this.repos = [repoOf(report.mono)];
      this.step = "mono";
    } else if (report.kind === "folder" || report.kind === "missing") {
      this.step = "new";
      this.clone.focus();
      return;
    } else if (this.create) {
      // The step only offers a choice: a failed check does not keep the space from opening.
      const info = report.kind === "project"
        ? await readAgents((args) => wsJSON(report.root, args, { on: this.machine }), this.machine).catch(() => null) : null;
      if (info && commitProblem(info, /** @type {string | null} */ (shared(DEFAULT)))) this.chooseAgents(report.root, info.agents, cx);
      else this.open(report.dir);
      return;
    } else {
      this.error = report.kind === "project"
        ? `${report.dir} is in the ws project ${report.project} already.`
        : `${report.dir} cannot be a ws project: ${report.note}.`;
      return;
    }
    this.handle.focus(); // Esc goes back to the folder
  }

  // chooseAgents is the last step, with the project at root made.
  chooseAgents(root, agents, cx) {
    this.agents = new ProjectAgents(cx, root, this.machine);
    this.agents.sync(cx, agents);
    this.agents.load(cx);
    this.step = "agents";
    this.handle.focus();
  }

  saveAgents(cx) {
    if (this.busy) return;
    this.busy = "Saving the agents…";
    this.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.agents.root, this.agents.saveArgs(), { on: this.machine });
        if (r.code !== 0) this.error = failureOn(r, this.machine);
        else {
          setShared(COMPOSE_CHANGED, Date.now());
          this.finish();
        }
      } catch (e) {
        this.error = explain(e.message, this.machine);
      }
      this.busy = null;
      cx.notify();
    });
  }

  // finish leaves the agents step: the project is there, whatever was chosen.
  finish() {
    if (this.create) this.open(this.report.dir);
    else this.close();
  }

  open(dir) {
    showSpace(base(dir), dir, this.machine);
    this.close();
  }

  // repoConfig is the .ws.json entry of a repository row.
  repoConfig(r) {
    const setup = words(r.setup.value());
    const copy = [...r.copy].filter(([, on]) => on).map(([n]) => n);
    return { url: r.url, ...(setup.length ? { setup } : {}), ...(copy.length ? { copy } : {}) };
  }

  config() {
    if (this.step === "mono") return { root: this.repoConfig(this.repos[0]) };
    const chosen = (m) => [...m].filter(([, on]) => on).map(([n]) => n);
    const repos = {};
    for (const r of this.repos) if (r.on) repos[r.name] = this.repoConfig(r);
    return { link: chosen(this.link), copy: chosen(this.copy), repos };
  }

  // createArgs is `ws init -create` for the new project step.
  createArgs() {
    const args = ["init", "-json", "-create", this.layout];
    if (this.layout === "mono") {
      const url = this.clone.value().trim();
      if (url) args.push("-clone", url);
    } else {
      for (const url of words(this.clones.value())) args.push("-clone", url);
      for (const name of words(this.news.value())) args.push("-new", name);
    }
    if (this.firstCommit) args.push("-first-commit");
    return args;
  }

  make(cx) {
    const dir = this.report.dir;
    if (this.busy) return;
    const fresh = this.step === "new";
    this.busy = fresh ? `Creating a project in ${dir}…` : `ws init ${dir}…`;
    this.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const args = fresh ? this.createArgs() : ["init", "-json", "-config", JSON.stringify(this.config())];
        const r = await ws(dir, args, { on: this.machine, ...(fresh ? { timeout: CLONE_TIMEOUT } : {}) });
        if (r.code !== 0) {
          this.error = failureOn(r, this.machine);
        } else {
          setShared(COMPOSE_CHANGED, Date.now());
          const made = json(r);
          this.chooseAgents(made.root, made.agents, cx);
        }
      } catch (e) {
        this.error = explain(e.message, this.machine);
      }
      this.busy = null;
      cx.notify();
    });
  }

  back() {
    this.step = "folder";
    this.error = null;
    this.folder.focus();
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const title = this.step === "repos" ? `Make ${base(this.report.dir)} a multi-repo project`
      : this.step === "mono" ? `Make ${base(this.report.dir)} a monorepo project`
      : this.step === "new" ? `New project in ${base(this.report.dir)}`
      : this.step === "agents" ? `Agents of ${base(this.agents.root)}`
      : this.create ? "New space" : "Make a ws project";
    const body = this.step === "repos" ? this.reposStep(t) : this.step === "mono" ? this.monoStep(t)
      : this.step === "new" ? this.newStep(t) : this.step === "agents" ? this.agentsStep(t) : this.folderStep(t);
    return v_flex().id("ws-space").track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key !== "escape") return;
        if (this.step === "folder") this.close();
        else if (this.step === "agents") { if (!this.busy) this.finish(); }
        else this.back();
        cx.stop_propagation();
        cx.notify();
      })
      .size_full().p(18).gap(10).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(15).font_semibold().child(title))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .when(Boolean(this.machine), (el) => el.child(note(t, `On ${this.machine}`, t.dim)))
      .child(body)
      .when(Boolean(this.busy), (el) => el.child(h_flex().gap(6).items_center().role("status").child(spinner(t)).child(note(t, this.busy, t.working))))
      .when(Boolean(this.error), (el) => el.child(div().role("alert").child(note(t, this.error, t.blocked))))
      .child(this.step === "folder" ? this.folderButtons(t) : this.step === "agents" ? this.agentsButtons(t) : this.reposButtons(t));
  }

  folderStep(t) {
    const places = this.create ? this.reachable() : [];
    return v_flex().flex_1().min_h(0).gap(8)
      .when(places.length > 1, (el) => el.child(tabs(t, "ws-space-machine", places.map((m) => ({ id: m ?? "", label: m ?? "This computer" })),
        this.machine ?? "", (id, cx) => this.pick(id || null, cx))))
      .child(note(t, "Folder", t.dim))
      .child(Input.new(this.folder).h(36).px(10).rounded(9).border_1().border_color(t.accent)
        .bg(t.background).text_size(12.8).text_color(t.foreground))
      .child(note(t, "A folder that is no ws project yet gets one more step: a git checkout becomes a monorepo project, a folder of git clones a multi-repo one, any other folder a new project.", t.dim))
      .when(Boolean(this.machine && this.listing), (el) => el.child(this.listingView(t)));
  }

  // listingView is another machine's folder under Browse…: a click goes into a folder.
  listingView(t) {
    const l = this.listing;
    const row = (id, label, detail, dir) => h_flex().id(id).h(26).px(8).gap(8).items_center().rounded(6).cursor_pointer()
      .hover((s) => s.bg(t.hover)).on_click((_e, cx) => this.list(dir, cx))
      .child(div().flex_1().min_w(0).truncate().text_size(12.5).child(label))
      .when(Boolean(detail), (el) => el.child(div().text_size(11).text_color(t.dim).child(detail)));
    return v_flex().id("ws-space-listing").flex_1().min_h(0).overflow_y_scroll().gap(1)
      .when(Boolean(l.parent), (el) => el.child(row("ws-space-up", "..", null, l.parent)))
      .children(l.folders.map((f) => row(`ws-space-dir-${f.name}`, f.name, f.ws ? "ws project" : f.git ? "git" : null, `${l.dir.replace(/\/$/, "")}/${f.name}`)))
      .when(l.limited, (el) => el.child(note(t, "More folders than shown: type the path.", t.dim)));
  }

  folderButtons(t) {
    const busy = Boolean(this.busy);
    return h_flex().gap(8).items_center()
      .child(button(t, "ws-space-browse", "Browse…", (_e, cx) => { cx.spawn((cx) => this.browse(cx)); }, { disabled: busy || Boolean(this.listingBusy) }))
      .child(div().flex_1())
      .child(button(t, "ws-space-cancel", "Cancel", () => this.close()))
      .when(this.unstarted && this.create, (el) => el.child(button(t, "ws-space-plain", "Open without ws", (_e, cx) => this.openPlain(cx), { disabled: busy })))
      .child(button(t, "ws-space-next", this.create ? "Open" : "Next", (_e, cx) => this.next(cx), { kind: "primary", disabled: busy || !this.path() }));
  }

  reposStep(t) {
    const section = (text) => div().pt(6).text_size(11.5).text_color(t.dim).child(text);
    const toggles = (id, map) => [...map].map(([name, on]) =>
      checkbox(t, `${id}-${name}`, name, on, (value) => { map.set(name, value); }));
    return v_flex().id("ws-space-body").flex_1().min_h(0).gap(6).overflow_y_scroll()
      .child(note(t, this.report.dir, t.dim))
      .child(section("Repositories of the project"))
      .children(this.repos.map((r) => v_flex().gap(4).pb(4)
        .child(h_flex().gap(8).items_center()
          .child(checkbox(t, `ws-space-repo-${r.name}`, r.name, r.on, (value) => { r.on = value; }))
          .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(t.dim).child(r.url || "no origin")))
        .when(r.on, (el) => el.child(div().pl(24).child(this.repoSettings(t, r))))))
      .when(this.link.size > 0, (el) => el.child(section("Shared by every task (link)")).children(toggles("ws-space-link", this.link)))
      .when(this.copy.size > 0, (el) => el.child(section("Copied into every task (copy)")).children(toggles("ws-space-copy", this.copy)));
  }

  // repoSettings are the setup and the copies of a repository row.
  repoSettings(t, r) {
    return v_flex().gap(4)
      .child(field(t, `ws-space-setup-${r.name}`, r.setup, `Setup of ${r.name}`))
      .when(Boolean(r.hint), (el) => el.child(note(t, `Suggested from ${r.hint}`, t.dim)))
      .when(r.copy.size > 0, (el) => el
        .child(note(t, "Ignored files copied into every new worktree", t.dim))
        .children([...r.copy].map(([name, on]) =>
          checkbox(t, `ws-space-copy-${r.name}-${name}`, name, on, (value) => { r.copy.set(name, value); }))));
  }

  monoStep(t) {
    const r = this.repos[0];
    return v_flex().id("ws-space-body").flex_1().min_h(0).gap(6).overflow_y_scroll()
      .child(note(t, this.report.dir, t.dim))
      .child(note(t, `${r.url || "No origin"}. Each task gets its own worktree of this repository on a branch named after the task.`, t.dim))
      .child(this.repoSettings(t, r));
  }

  newStep(t) {
    const option = (value, label, detail) => h_flex().id(`ws-space-layout-${value}`).gap(8).px(8).py(6).rounded(6).items_start()
      .border_1().border_color(this.layout === value ? t.accent : t.input).bg(this.layout === value ? t.selected : t.background)
      .role("radio_button").aria_selected(this.layout === value).cursor_pointer().hover((st) => st.bg(t.hover))
      .on_click((_e, cx) => { this.layout = value; (value === "mono" ? this.clone : this.clones).focus(); cx.notify(); })
      .child(div().flex_none().pt(1).text_color(this.layout === value ? t.accent : t.dim).child(this.layout === value ? "●" : "○"))
      .child(v_flex().flex_1().min_w(0).child(div().text_size(12.5).child(label)).child(note(t, detail, t.dim)));
    const missing = this.report.kind === "missing";
    return v_flex().id("ws-space-body").flex_1().min_h(0).gap(8).overflow_y_scroll()
      .child(note(t, missing ? `${this.report.dir} does not exist yet: it will be made.` : this.report.dir, t.dim))
      .child(v_flex().id("ws-space-layout").role("radio_group").accessibility_label("Kind of project").gap(6)
        .child(option("mono", "Monorepo", "This folder is the only repository; each task is a worktree of it."))
        .child(option("multi", "Multi-repo", "A repository per sub-folder; each task holds a worktree of every one.")))
      .when(this.layout === "mono", (el) => el.child(field(t, "ws-space-clone", this.clone, "Repository")))
      .when(this.layout === "multi", (el) => el
        .child(field(t, "ws-space-clones", this.clones, "Clone"))
        .child(field(t, "ws-space-news", this.news, "New repositories")))
      .child(checkbox(t, "ws-space-first-commit", "Give new repositories an empty first commit", this.firstCommit,
        (value) => { this.firstCommit = value; }))
      .child(note(t, "Tasks branch from a commit: a repository without one cannot get tasks until its first commit.", t.dim));
  }

  agentsStep(t) {
    return v_flex().id("ws-space-body").flex_1().min_h(0).gap(6).overflow_y_scroll()
      .child(note(t, this.agents.root, t.dim))
      .child(note(t, "Choose who works in this project. ✦ Generate stays off until an agent can write commit messages.", t.dim))
      .child(this.agents.render(t));
  }

  agentsButtons(t) {
    const busy = Boolean(this.busy);
    const none = this.agents.changed().length === 0;
    return h_flex().gap(8).items_center()
      .child(div().flex_1())
      .child(button(t, "ws-space-agents-skip", "Skip", () => this.finish(),
        { disabled: busy, tooltip: "Choose later in “ws: Repositories…” → Agents" }))
      .child(button(t, "ws-space-agents-save", this.create ? "Save and open" : "Save", (_e, cx) => this.saveAgents(cx),
        { kind: "primary", disabled: busy || none, tooltip: none ? "Choose an agent above, or press Skip" : undefined }));
  }

  // whyNot says why the project cannot be made yet, or "".
  whyNot() {
    if (this.step === "repos" && !this.repos.some((r) => r.on)) return "Choose at least one repository";
    if (this.step === "new" && this.layout === "multi" && !words(this.clones.value()).length && !words(this.news.value()).length) {
      return "Give a URL to clone or a name for a new repository";
    }
    return "";
  }

  reposButtons(t) {
    const busy = Boolean(this.busy);
    const why = this.whyNot();
    return h_flex().gap(8).items_center()
      .child(button(t, "ws-space-back", "Back", () => this.back(), { disabled: busy }))
      .child(div().flex_1())
      .when(this.create && this.report.kind !== "missing", (el) => el.child(button(t, "ws-space-plain", "Open without a project", () => this.open(this.report.dir), { disabled: busy })))
      .child(button(t, "ws-space-make", "Create project", (_e, cx) => this.make(cx),
        { kind: "primary", disabled: busy || Boolean(why), tooltip: why || undefined }));
  }
}
