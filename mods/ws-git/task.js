// The New task dialog: a task name, the ref its branches start from and what
// starts in its space (a terminal or an agent), then `ws up` makes the task:
// a worktree of every repository of the project on a branch named after it.
// Like Orca's and Conductor's new workspace, making the task starts the agent.
// The project's task agent (.ws.json agents.task) is chosen first, with its
// model and effort; they can be changed for this task.
//
// props: dir (the project root, or a folder in the project), machine (null: this computer).
import { div, svg, image } from "gpui-kit";
import { v_flex, h_flex, InputState } from "gpui-base";
import { props, closeOverlay, theme, checking, knownAgents, shared } from "herdr";
import { ws, wsJSON, json, failure, failureOn, upOutcome, explain, UP_TIMEOUT } from "./ws.js";
import { ModelCatalog, ModelEffort, supports } from "./agents.js";
import { showSpace } from "./space.js";
import { button, spinner, note, field } from "./ui.js";
// catalog.js comes from herdr-agents on install: which agents people turned off, and the default one.
import { DEFAULT, DISABLED, taskAgents } from "./catalog.js";

const TERMINAL = "mods/workspace-chrome/terminal.svg";

export class NewTask {
  constructor(handle, cx) {
    const p = props() ?? {};
    this.handle = handle;
    this.dir = p.dir ?? null;
    this.machine = p.machine ?? null;
    this.names = null; // the project's tasks (ws ls), null until known
    this.agents = null; // agents it can start, null until known
    this.specs = [];
    this.projectAgent = null; // the project's task profile, or null
    this.catalog = new ModelCatalog(args => wsJSON(this.root, args, { on: this.machine }), this.machine);
    this.fields = new ModelEffort(cx, this.catalog, cx => this.catalog.select(cx, this.specs, this.fields.agent));
    this.busy = null;
    this.error = this.dir ? null : "Focus a terminal inside a ws project first.";
    this.name = InputState.new({ value: "", placeholder: "ABC-123" });
    this.name.on("change", (_e, cx) => cx.notify());
    this.name.on("submit", (_e, cx) => this.create(cx));
    this.base = InputState.new({ value: "", placeholder: "origin's default branch" });
    this.base.on("submit", (_e, cx) => this.create(cx));
    this.name.focus();
    if (checking() || !this.dir) return;
    this.load(cx);
  }

  close() {
    this.catalog.close();
    closeOverlay(props().overlay);
  }

  load(cx) {
    cx.spawn(async (cx) => {
      try {
        const r = await ws(this.dir, ["ls", "--json"], { on: this.machine });
        const list = json(r);
        if (list === null) this.error = failureOn(r, this.machine);
        else this.names = new Set(list.map((task) => task.task));
      } catch (e) {
        this.error = explain(e.message, this.machine);
      }
      cx.notify();
    });
    cx.spawn(async (cx) => {
      try {
        const opts = { on: this.machine };
        const [known, listing, specs] = await Promise.all([
          knownAgents(opts), wsJSON(this.dir, ["repo", "ls", "-json"], opts), wsJSON(this.dir, ["agent", "ls", "-json"], opts),
        ]);
        this.specs = specs;
        this.root = listing.root;
        this.projectAgent = listing.agents?.task ?? null;
        // The project's agent comes first; else the default of Agents settings.
        const { agents, selected, missing } = taskAgents(known, shared(DISABLED), this.projectAgent?.agent ?? shared(DEFAULT));
        const spec = key => specs.find(s => s.key === key);
        this.agents = agents.filter(a => supports(spec(a.key), "task"));
        this.unavailable = agents.filter(a => !supports(spec(a.key), "task"))
          .map(a => a.name + " · " + spec(a.key).unavailable.task);
        this.choose(this.agents.some(a => a.key === selected) ? selected : null, cx);
        // The default agent is not there to start: say so instead of a terminal without a word.
        this.agentsNote = missing
          ? `${known.find((a) => a.key === missing)?.name ?? missing} is not installed${this.machine ? ` on ${this.machine}` : ""}, or is turned off in Agents settings: the task starts a terminal unless you pick an agent.`
          : null;
      } catch (e) {
        this.agents = [];
        this.agentsError = explain(`Could not check installed agents: ${e?.message ?? e}`, this.machine);
      }
      cx.notify();
    });
  }

  choose(key, cx) {
    if (key !== this.projectAgent?.agent) return this.fields.choose("agent", key, cx);
    this.fields.set(this.projectAgent);
    this.catalog.select(cx, this.specs, key);
  }

  // argv starts the chosen agent with its model and effort; null: a terminal.
  async argv() {
    const run = this.agents?.find((a) => a.key === this.fields.agent)?.run;
    if (!run) return null;
    const p = this.fields.profile;
    if (!p.model && !p.effort) return run;
    return wsJSON(this.dir, ["agent", "argv", "-agent", p.agent, ...(p.model ? ["-model", p.model] : []),
      ...(p.effort ? ["-effort", p.effort] : []), "--", ...run], { on: this.machine });
  }

  taskName() {
    return this.name.value().trim();
  }

  // Why the task can't be made now, or null.
  refusal() {
    const name = this.taskName();
    if (!name) return "Name the task.";
    if (this.names === null) return "Reading the project's tasks…";
    if (this.names.has(name)) return `${name} exists: open it with Open task.`;
    return null;
  }

  create(cx) {
    if (this.busy || this.refusal()) return;
    const name = this.taskName();
    const from = this.base.value().trim();
    this.busy = `ws up ${name}: making worktrees and running setup…`;
    this.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const argv = await this.argv();
        const r = await ws(this.dir, ["up", "--json", ...(from ? ["--base", from] : []), name], { timeout: UP_TIMEOUT, on: this.machine });
        const { res, error } = upOutcome(r);
        this.error = error && explain(error, this.machine, `${error}\n${r.stderr}\n${r.stdout}`);
        if (res) {
          showSpace(res.task, res.dir, this.machine, argv);
          if (!error) this.close();
        }
      } catch (e) {
        this.error = explain(e.message, this.machine);
      }
      this.busy = null;
      cx.notify();
    });
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const agent = this.fields.agent;
    const busy = Boolean(this.busy);
    const refusal = this.refusal();
    const label = (text) => div().pt(6).text_size(11.5).text_color(t.dim).child(text);
    const icon = (a) => !a ? svg(TERMINAL).size(14).flex_none().text_color(t.foreground)
      : a.tint ? svg(a.icon).size(14).flex_none().text_color(t.foreground) : image(a.icon).size(14).flex_none();
    const choice = (a) => {
      const key = a?.key ?? null;
      const on = agent === key;
      return h_flex().id(`ws-task-start-${key ?? "terminal"}`).h(30).px(8).gap(10).items_center().rounded(6)
        .role("radio_button").aria_selected(on)
        .when(on, (el) => el.bg(t.selected)).text_color(on ? t.foreground : t.muted)
        .cursor_pointer().hover((s) => s.bg(t.hover))
        .on_click((_e, cx) => { if (!on) this.choose(key, cx); cx.notify(); })
        .child(icon(a)).child(div().flex_1().min_w(0).truncate().text_size(12.8).child(a?.name ?? "Terminal"))
        .when(on, (el) => el.child(div().text_size(12).child("✓")));
    };
    return v_flex().id("ws-task").track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key !== "escape") return;
        this.close();
        cx.stop_propagation();
      })
      .size_full().p(18).gap(8).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().text_size(15).font_semibold().child("New task"))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .child(v_flex().id("ws-task-body").flex_1().min_h(0).gap(8).overflow_y_scrollbar()
        .when(Boolean(this.dir), (el) => el.child(note(t, `${this.machine ? `${this.machine}: ` : ""}${this.dir}`, t.dim)))
        .child(label("Task name: the branch in every repository of the project"))
        .child(field(t, "ws-task-name", this.name, "Task name"))
        .child(label("Branch from"))
        .child(field(t, "ws-task-base", this.base, "Branch from"))
        .child(label("Start in the task's space"))
        .child(v_flex().id("ws-task-start").role("radio_group").flex_none().gap(2)
          .child(choice(null))
          .children((this.agents ?? []).map(choice))
          .children((this.unavailable ?? []).map(reason => note(t, reason, t.ansi3)))
          .when(this.agents === null, (el) => el.child(note(t, "Checking installed agents…", t.dim)))
          .when(Boolean(this.agentsError), (el) => el.child(note(t, this.agentsError, t.blocked)))
          .when(Boolean(this.agentsNote), (el) => el.child(note(t, this.agentsNote, t.dim))))
        .when(Boolean(agent), (el) => el.child(v_flex().gap(6).pb(6)
          .child(label(`${this.agents.find(a => a.key === agent).name} in this task${agent === this.projectAgent?.agent ? " (the project's agent)" : ""}`))
          .child(this.fields.render(t, "ws-task-agent", "Task", this.specs.find(s => s.key === agent)))))
        .when(busy, (el) => el.child(h_flex().gap(6).items_center().role("status").child(spinner(t)).child(note(t, this.busy, t.working))))
        .when(Boolean(this.error), (el) => el.child(div().role("alert").child(note(t, this.error, t.blocked)))))
      .child(h_flex().gap(8).items_center()
        .child(div().flex_1())
        .child(button(t, "ws-task-cancel", "Cancel", () => this.close()))
        .child(button(t, "ws-task-create", "Create task", (_e, cx) => this.create(cx),
          { kind: "primary", disabled: busy || Boolean(refusal), tooltip: refusal ?? undefined })));
  }
}
