// The Repositories dialog of a ws project (the pencil of a project in Spaces):
// what .ws.json lists, the clones it does not, and what `ws check` found, with
// add, clone, new, setup, remove and fixes. A monorepo shows its one
// repository, the root: only its setup changes. ws does every change; this shows it.
//
// props: root (the project root), machine (null: this computer).
import { div } from "gpui-kit";
import { v_flex, h_flex, InputState } from "gpui-base";
import { props, closeOverlay, theme, setShared, checking } from "herdr";
import { ws, wsJSON, json, failure, failureOn, explain, base, words, unwords } from "./ws.js";
import { button, iconButton, checkbox, spinner, note, field, plural } from "./ui.js";
import { COMPOSE_CHANGED } from "./space.js";
import { ProjectAgents } from "./profiles.js";

const NET_TIMEOUT = 300_000; // clone, set origin (ls-remote and fetch), remove with its tasks
const FIX_TIMEOUT = 600_000; // a fix may run ws up with setup commands

export class Composition {
  constructor(handle, cx) {
    const p = props() ?? {};
    this.handle = handle;
    this.root = p.root;
    this.machine = p.machine ?? null;
    this.listing = null; // `ws repo ls`
    this.report = null; // `ws check`
    this.loading = false;
    this.busy = null;
    this.error = null;
    this.notice = null;
    this.editing = null; // {name, setup: InputState, origin: InputState, was: {setup, origin}}
    this.removing = null; // {name, tasks: null | "keep" | "remove", trash, check, busy, error}
    this.url = InputState.new({ placeholder: "URL to clone, such as git@host:group/repo.git" });
    this.url.on("change", (_e, cx) => cx.notify());
    this.url.on("submit", (_e, cx) => this.clone(cx));
    this.agents = new ProjectAgents(cx, this.root, this.machine);
    this.newName = InputState.new({ placeholder: "Name of a new empty repository" });
    this.newName.on("change", (_e, cx) => cx.notify());
    this.newName.on("submit", (_e, cx) => this.create(cx));
    handle.focus();
    if (!checking()) {
      this.load(cx);
      this.agents.load(cx);
    }
  }

  close() {
    this.agents.close();
    closeOverlay(props().overlay);
  }

  opts(timeout) {
    return { on: this.machine, ...(timeout ? { timeout } : {}) };
  }

  load(cx) {
    this.loading = true;
    cx.spawn(async (cx) => {
      try {
        const [listing, r] = await Promise.all([
          wsJSON(this.root, ["repo", "ls", "-json"], this.opts()),
          ws(this.root, ["check", "-json"], this.opts()),
        ]);
        this.listing = listing;
        this.agents.sync(cx, listing.agents);
        this.report = r.code === 0 ? json(r) : null;
        if (!this.report) this.error = failureOn(r, this.machine);
      } catch (e) {
        this.error = e.message;
      }
      this.loading = false;
      cx.notify();
    });
  }

  // change runs ws commands that change the project, one after another until
  // one fails, then reloads. args is one command, or a list of them.
  change(label, args, cx, { timeout, done } = /** @type {{ timeout?: number, done?: (result: import("herdr").ExecResult) => void }} */ ({})) {
    if (this.busy) return;
    const steps = /** @type {string[][]} */ (Array.isArray(args[0]) ? args : [args]);
    this.busy = label;
    this.error = null;
    this.notice = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        let r = /** @type {import("herdr").ExecResult | null} */ (null);
        for (const step of steps) {
          r = await ws(this.root, step, this.opts(timeout));
          if (r.code !== 0) break;
          setShared(COMPOSE_CHANGED, Date.now());
        }
        if (r.code !== 0) {
          const res = json(r);
          this.error = res?.error ? explain(res.error, this.machine, `${res.error}\n${r.stderr}\n${r.stdout}`) : failureOn(r, this.machine);
        } else {
          done?.(r);
        }
      } catch (e) {
        this.error = e.message;
      }
      this.busy = null;
      this.load(cx);
    });
  }

  add(name, cx) {
    this.change(`Adding ${name}…`, ["repo", "add", name], cx, { done: () => { this.notice = `${name} is in the project.`; } });
  }

  clone(cx) {
    const url = this.url.value().trim();
    if (!url) return;
    this.change(`Cloning ${url}…`, ["repo", "clone", url], cx, {
      timeout: NET_TIMEOUT,
      done: () => { this.url.set_value(""); this.notice = "Cloned and added to the project."; },
    });
  }

  saveAgents(cx) {
    this.change("Saving the agents…", this.agents.saveArgs(), cx, {
      done: () => { this.notice = "The project's agents are saved in .ws.json."; },
    });
  }

  // create starts an empty repository with a first commit, so tasks can branch from it.
  create(cx) {
    const name = this.newName.value().trim();
    if (!name) return;
    this.change(`Creating ${name}…`, ["repo", "new", "-first-commit", name], cx, {
      done: () => { this.newName.set_value(""); this.notice = `${name} is a new repository of the project.`; },
    });
  }

  // firstCommit gives a repository without commits an empty first one, so tasks can branch from it.
  firstCommit(name, cx) {
    this.change(`Making the first commit of ${name}…`, ["repo", "first-commit", name], cx, {
      done: () => { this.notice = `${name} has its first commit: tasks can branch from it.`; },
    });
  }

  // edit opens the settings of a repository: its origin, when it has a
  // checkout, and its setup.
  edit(repo) {
    const was = { setup: unwords(repo.setup), origin: repo.origin };
    this.editing = {
      name: repo.name, missing: repo.missing, was,
      origin: InputState.new({ value: was.origin, placeholder: "URL of origin, such as git@host:group/repo.git" }),
      setup: InputState.new({ value: was.setup, placeholder: "Setup of a new worktree, such as npm ci; empty for none" }),
    };
    for (const input of [this.editing.origin, this.editing.setup]) input.on("change", (_e, cx) => cx.notify());
    (repo.missing ? this.editing.setup : this.editing.origin).focus();
  }

  // editSteps are the ws commands that save the edited settings: ws repo
  // origin checks the URL with git before it changes anything.
  editSteps() {
    const { name, origin, setup, was, missing } = this.editing;
    const url = origin.value().trim();
    return [
      ...(!missing && url && url !== was.origin ? [["repo", "origin", "--", name, url]] : []),
      ...(setup.value().trim() !== was.setup ? [["repo", "set", "-setup", JSON.stringify(words(setup.value())), name]] : []),
    ];
  }

  saveEdit(cx) {
    const steps = this.editSteps();
    if (!steps.length) return;
    const checking = steps[0][1] === "origin";
    this.change(checking ? `Checking ${steps[0][4]}…` : `Saving the setup of ${this.editing.name}…`, steps, cx, {
      timeout: checking ? NET_TIMEOUT : undefined,
      done: () => { this.editing = null; },
    });
  }

  fix(ids, cx) {
    const label = ids.length === 1 ? "Fixing…" : `Applying ${plural(ids.length, "fix")}…`;
    this.change(label, ["fix", "-json", ...ids], cx, { timeout: FIX_TIMEOUT });
  }

  // --- removal ---

  startRemove(name, cx) {
    this.removing = { name, tasks: null, trash: false, check: null, busy: null, error: null };
    this.inspectRemoval(cx);
  }

  rmArgs(dryRun) {
    const r = this.removing;
    return ["repo", "rm", "-json", ...(dryRun ? ["-dry-run"] : []),
      ...(r.tasks ? ["-tasks", r.tasks] : []), ...(r.trash ? ["-trash"] : []), r.name];
  }

  // inspectRemoval asks ws what the removal does with the current choices.
  inspectRemoval(cx) {
    const removing = this.removing;
    removing.busy = "Checking…";
    removing.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.root, this.rmArgs(true), this.opts());
        const check = json(r);
        if (check === null || !Array.isArray(check.problems)) removing.error = failureOn(r, this.machine);
        else {
          removing.check = check;
          if (check.error) removing.error = check.error;
        }
      } catch (e) {
        removing.error = e.message;
      }
      removing.busy = null;
      cx.notify();
    });
  }

  remove(cx) {
    const removing = this.removing;
    removing.busy = `Removing ${removing.name}…`;
    removing.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.root, this.rmArgs(false), this.opts(NET_TIMEOUT));
        const res = json(r);
        if (res?.removed) {
          setShared(COMPOSE_CHANGED, Date.now());
          const trash = this.machine ? `the Trash of ${this.machine}` : "the Trash";
          this.notice = removing.trash ? `${removing.name} is out of the project and in ${trash}.`
            : `${removing.name} is out of the project; its folder stays.`;
          this.removing = null;
          this.load(cx);
        } else if (res && Array.isArray(res.problems)) {
          // Something changed since the check: show the new state.
          removing.check = res;
          removing.error = res.error || "Nothing was changed.";
        } else {
          removing.error = failureOn(r, this.machine);
        }
      } catch (e) {
        removing.error = e.message;
      }
      removing.busy = null;
      cx.notify();
    });
  }

  // --- drawing ---

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const onEscape = (e, cx) => {
      if (e.key !== "escape") return;
      if (this.removing) this.removing = null;
      else if (this.editing) this.editing = null;
      else this.close();
      this.handle.focus();
      cx.stop_propagation();
      cx.notify();
    };
    const project = this.listing?.project ?? base(this.root ?? "");
    return v_flex().id("ws-compose").track_focus(this.handle).on_key_down(onEscape)
      .size_full().p(18).gap(10).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center().gap(8)
        .child(div().flex_1().min_w(0).truncate().text_size(15).font_semibold().child(this.removing ? `Remove ${this.removing.name} from ${project}?` : `Repositories of ${project}`))
        .when(this.loading, (el) => el.child(spinner(t)))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .child(note(t, this.machine ? `${this.root} on ${this.machine}` : this.root, t.dim))
      .child(this.removing ? this.removeBody(t) : this.body(t))
      .child(this.removing ? this.removeButtons(t) : this.footer(t));
  }

  section(t, text, extra) {
    return h_flex().pt(8).gap(8).items_center()
      .child(div().flex_1().min_w(0).truncate().text_size(11.5).font_medium().text_color(t.dim).child(text))
      .when(Boolean(extra), (el) => el.child(extra));
  }

  body(t) {
    const l = this.listing;
    const findings = this.report?.findings ?? [];
    const fixable = findings.filter((f) => f.fix).map((f) => f.id);
    const busy = Boolean(this.busy);
    return v_flex().id("ws-compose-body").flex_1().min_h(0).gap(4).overflow_y_scroll()
      .when(findings.length > 0, (el) => el
        .child(this.section(t, `Problems (${findings.length})`, fixable.length > 1
          ? button(t, "ws-fix-all", "Fix all", (_e, cx) => this.fix(fixable, cx), { disabled: busy, tooltip: "Apply every fix below, in order" }) : null))
        .children(findings.map((f) => this.finding(t, f, busy))))
      .when(Boolean(l), (el) => el.child(this.agentsSection(t, busy)))
      .when(Boolean(l?.mono), (el) => el
        .child(this.section(t, "Monorepo"))
        .child(note(t, "The project folder is its only repository. Each task is a worktree of it.", t.dim))
        .children(l.repos.map((r) => this.repoRow(t, r, busy))))
      .when(Boolean(l) && !l.mono, (el) => el
        .child(this.section(t, `In the project (${l.repos.length})`))
        .children(l.repos.map((r) => this.repoRow(t, r, busy)))
        .when(l.unlisted.length > 0, (el) => el
          .child(this.section(t, "Clones in the folder, not in the project"))
          .children(l.unlisted.map((u) => h_flex().id(`ws-unlisted-${u.name}`).gap(8).px(8).py(4).items_center().rounded(6)
            .child(v_flex().flex_1().min_w(0)
              .child(div().text_size(12.5).truncate().child(u.name))
              .child(div().text_size(11).truncate().text_color(t.dim).child(u.url || "no origin")))
            .child(button(t, `ws-add-${u.name}`, "Add", (_e, cx) => this.add(u.name, cx), { disabled: busy })))))
        .child(this.section(t, "Clone a repository into the project"))
        .child(h_flex().gap(8).items_center()
          .child(div().flex_1().child(field(t, "ws-clone-url", this.url, "URL to clone")))
          .child(button(t, "ws-clone", "Clone", (_e, cx) => this.clone(cx), { disabled: busy || !this.url.value().trim() })))
        .child(this.section(t, "Start a new repository"))
        .child(h_flex().gap(8).items_center()
          .child(div().flex_1().child(field(t, "ws-new-name", this.newName, "Folder name")))
          .child(button(t, "ws-new", "Create", (_e, cx) => this.create(cx),
            { disabled: busy || !this.newName.value().trim(), tooltip: "git init with an empty first commit" }))));
  }

  agentsSection(t, busy) {
    return v_flex().gap(6)
      .child(this.section(t, "Agents", this.agents.changed().length > 0 ? h_flex().gap(6)
        .child(button(t, "ws-agents-reset", "Reset", (_e, cx) => this.agents.reset(cx), { disabled: busy }))
        .child(button(t, "ws-agents-save", "Save agents", (_e, cx) => this.saveAgents(cx), { kind: "primary", disabled: busy })) : null))
      .child(this.agents.render(t));
  }

  finding(t, f, busy) {
    const where = [f.task && `task ${f.task}`, f.repo].filter(Boolean).join(" · ");
    return v_flex().id(`ws-finding-${f.id}`).gap(3).px(8).py(5).rounded(6).bg(t.raised)
      .child(h_flex().gap(6).items_center()
        .child(div().flex_none().text_color(f.fix ? t.working : t.blocked).child("⚠"))
        .child(div().flex_1().min_w(0).text_size(12).child(f.message)))
      .child(div().text_size(11).truncate().text_color(t.dim).tooltip(f.path).child(where || f.path))
      .when(Boolean(f.fix), (el) => el.child(h_flex().justify_end()
        .child(button(t, `ws-fix-${f.id}`, f.fix.label, (_e, cx) => this.fix([f.id], cx), { disabled: busy }))))
      .when(!f.fix, (el) => el.child(note(t, "Solve it by hand.", t.dim)));
  }

  repoRow(t, r, busy) {
    const editing = this.editing?.name === r.name;
    return v_flex().id(`ws-repo-${r.name}`).gap(4).px(8).py(4).rounded(6).hover((s) => s.bg(t.hover))
      .child(h_flex().gap(6).items_center()
        .child(v_flex().flex_1().min_w(0)
          .child(h_flex().gap(8).items_center()
            .child(div().text_size(12.5).truncate().child(r.name))
            .when(r.missing, (el) => el.child(div().text_size(11).text_color(t.blocked).child("missing")))
            .when(r.unborn, (el) => el.child(div().id(`ws-unborn-${r.name}`).text_size(11).text_color(t.dim)
              .tooltip("Tasks branch from a commit: they wait for the first one").child("no commits yet")))
            .when(r.tasks.length > 0, (el) => el.child(div().text_size(11).truncate().text_color(t.dim)
              .tooltip(`Tasks with a worktree of it: ${r.tasks.join(", ")}`).child(plural(r.tasks.length, "task")))))
          .child(div().id(`ws-url-${r.name}`).text_size(11).truncate().text_color(t.dim)
            .tooltip(r.missing ? "New clones come from this URL" : "Origin: fetch and push go here")
            .child(r.missing ? r.url || "no URL" : r.origin || "no origin"))
          .when(!editing, (el) => el.child(div().text_size(11).truncate().text_color(t.dim)
            .child(r.setup.length ? `setup: ${unwords(r.setup)}` : "no setup")))
          .when(r.copy.length > 0, (el) => el.child(div().text_size(11).truncate().text_color(t.dim)
            .tooltip(r.copy.join("\n")).child(`copy: ${r.copy.join(", ")}`))))
        .when(r.unborn, (el) => el.child(button(t, `ws-first-commit-${r.name}`, "Empty first commit", (_e, cx) => this.firstCommit(r.name, cx),
          { disabled: busy, tooltip: "Lets tasks start now; staged and other files stay as they are. Or commit your files in the Repos panel." })))
        .child(iconButton(t, `ws-edit-${r.name}`, "mods/workspace-chrome/square-pen.svg", r.missing ? `Edit the setup of ${r.name}` : `Edit the origin and setup of ${r.name}`,
          () => this.edit(r), { disabled: busy }))
        .when(!this.listing.mono, (el) => el.child(iconButton(t, `ws-rm-${r.name}`, "mods/workspace-chrome/x.svg", `Remove ${r.name} from the project…`,
          (_e, cx) => this.startRemove(r.name, cx), { disabled: busy || this.listing.repos.length < 2 }))))
      .when(editing, (el) => el.child(v_flex().gap(6)
        .when(!r.missing, (el) => el
          .child(field(t, `ws-origin-${r.name}`, this.editing.origin, `Origin of ${r.name}`))
          .child(note(t, "Git checks a new URL first. .ws.json records it for new clones, and every task uses it at once.", t.dim)))
        .child(field(t, `ws-setup-${r.name}`, this.editing.setup, `Setup of ${r.name}`))
        .child(h_flex().gap(8).justify_end()
          .child(button(t, "ws-setup-cancel", "Cancel", () => { this.editing = null; this.handle.focus(); }))
          .child(button(t, "ws-setup-save", "Save", (_e, cx) => this.saveEdit(cx), { kind: "primary", disabled: busy || !this.editSteps().length })))));
  }

  footer(t) {
    return v_flex().gap(6)
      .when(Boolean(this.busy), (el) => el.child(h_flex().gap(6).items_center().role("status").child(spinner(t)).child(note(t, this.busy, t.working))))
      .when(Boolean(this.notice), (el) => el.child(note(t, this.notice, t.dim)))
      .when(Boolean(this.error), (el) => el.child(div().role("alert").child(note(t, this.error, t.blocked))))
      .child(h_flex().justify_end().child(button(t, "ws-compose-close", "Close", () => this.close())));
  }

  removeBody(t) {
    const { check, tasks, trash, busy, error } = this.removing;
    const uses = check?.tasks ?? [];
    const problems = (check?.problems ?? []).filter((p) => p.kind !== "choice");
    const choice = (value, label, detail) => h_flex().id(`ws-rm-tasks-${value}`).gap(8).px(8).py(6).rounded(6).items_start()
      .border_1().border_color(tasks === value ? t.accent : t.input).bg(tasks === value ? t.selected : t.background)
      .role("radio_button").aria_selected(tasks === value).cursor_pointer().hover((s) => s.bg(t.hover))
      .on_click((_e, cx) => { this.removing.tasks = value; this.inspectRemoval(cx); })
      .child(div().flex_none().pt(1).text_color(tasks === value ? t.accent : t.dim).child(tasks === value ? "●" : "○"))
      .child(v_flex().flex_1().min_w(0).child(div().text_size(12.5).child(label)).child(note(t, detail, t.dim)));
    return v_flex().id("ws-rm-body").flex_1().min_h(0).gap(8).overflow_y_scroll()
      .child(note(t, `The project stops listing it. Its folder ${check?.path ?? ""} stays on disk unless you send it to the Trash below.`))
      .when(uses.length > 0, (el) => el
        .child(div().pt(4).text_size(12.5).font_medium().child(`${plural(uses.length, "task")} ${uses.length === 1 ? "has" : "have"} a worktree of it: ${uses.map((u) => u.task).join(", ")}. What should happen to ${uses.length === 1 ? "it" : "them"}?`))
        .child(v_flex().id("ws-rm-tasks").role("radio_group").accessibility_label("What happens to the task worktrees").gap(6)
          .child(choice("keep", "Keep the worktrees", "Each task keeps its worktree until the task is removed. ws check lists them."))
          .child(choice("remove", "Remove the worktrees now", "Refused while a worktree has uncommitted changes or unpushed commits. Task branches stay.")))
        .children(uses.flatMap((u) => u.problems.map((p) => note(t, `${u.task}: ${p.message}`, t.blocked)))))
      .child(div().pt(4).child(checkbox(t, "ws-rm-trash", "Also move the folder to the Trash", trash,
        (value, cx) => { this.removing.trash = value; this.inspectRemoval(cx); })))
      .children(problems.filter((p) => !uses.some((u) => u.problems.includes(p))).map((p) => note(t, p.message, t.blocked)))
      .when(Boolean(busy), (el) => el.child(h_flex().gap(6).items_center().role("status").child(spinner(t)).child(note(t, busy, t.working))))
      .when(Boolean(error), (el) => el.child(div().role("alert").child(note(t, error, t.blocked))));
  }

  removeButtons(t) {
    const { check, tasks, busy, name, trash } = this.removing;
    const waiting = !check || Boolean(busy);
    const needsChoice = Boolean(check?.tasks?.length) && !tasks;
    const stopped = (check?.problems ?? []).some((p) => p.kind !== "choice");
    const why = needsChoice ? "Choose what happens to the task worktrees" : stopped ? "Solve the problems above first" : undefined;
    return h_flex().justify_end().gap(8)
      .child(button(t, "ws-rm-cancel", "Cancel", () => { this.removing = null; this.handle.focus(); }))
      .child(button(t, "ws-rm-yes", trash ? `Remove ${name} and trash it` : `Remove ${name}`, (_e, cx) => this.remove(cx),
        { kind: "danger", disabled: waiting || needsChoice || stopped, tooltip: why }));
  }
}
