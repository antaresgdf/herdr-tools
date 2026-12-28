// Agents settings: which agents the + menu offers, Herdr's skills for them,
// and the plan limits shown in the sidebar.
import { div } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import { appHome, closeOverlay, home, knownAgents, machines, props, readTextFile, run, setShared, shared, theme } from "herdr";
import { DEFAULT, DISABLED, machineChoices, setDefault, setEnabled, settingsRows } from "./catalog.js";
import { cli, fetchLimits, fetchMachineLimits, findProviders, reachable } from "./cli.js";
import { openActivity } from "./nav.js";
import clones from "./clones.js";
import { staleClones } from "./drift.js";
import { Actions, cliArgs, rows as skillRows } from "./skills.js";
import { FOUND, INTERVALS, LIMITS, MACHINE_LIMITS, SETTINGS, hasPlanLimits, listed, problem, signedInElsewhere, usageSettings, withChoice } from "./usage.js";
import { button, iconButton, note, spinner, tabs } from "./ui.js";
import { badge, limitWindows, programIcon, section, toggle } from "./widgets.js";

const TABS = [{ id: "agents", label: "Agents" }, { id: "skills", label: "Skills" }, { id: "usage", label: "Usage" }];

export class Settings {
  constructor(options, cx, live) {
    this.tab = TABS.some((x) => x.id === options?.tab) ? options.tab : "agents";
    // The machine the Agents and Skills tabs look at: null for this computer. The
    // switches and the star apply to every machine; installs and skills are each machine's own.
    this.machine = null;
    this.agents = null; // knownAgents() of this.machine
    this.agentsError = null;
    this.skills = null; // herdr-agents skills status
    this.skillsError = null; // reading the skill folders failed
    this.actions = new Actions();
    this.confirm = null; // {target, skill} before replacing the person's own skill
    this.stale = [];
    this.driftError = null;
    if (!live) return;
    this.loadAgents(cx);
    this.loadDrift(cx);
    if (this.tab === "usage") this.findProviders(cx);
  }

  // findProviders looks for agents with plan limits again: one may have
  // signed in since the sidebar last looked.
  findProviders(cx) {
    cx.spawn(async () => { await findProviders({ force: true }); });
    // Agents signed in only on another machine are listed too, to turn them on.
    cx.spawn(async () => { await fetchMachineLimits({ detect: true }); });
  }

  loadAgents(cx) {
    this.agentsError = null;
    const on = this.machine;
    cx.spawn(async (cx) => {
      try {
        const agents = await knownAgents({ on });
        if (on !== this.machine) return; // another machine was picked meanwhile
        this.agents = agents;
      } catch (e) {
        if (on !== this.machine) return;
        this.agentsError = `Could not check installed agents${on ? ` on ${on}` : ""}: ${e?.message ?? e}`;
      }
      cx.notify();
      if (this.tab === "skills") this.loadSkills(cx);
    });
  }

  // loadDrift finds clones whose shipped mod changed since they were made.
  loadDrift(cx) {
    cx.spawn(async (cx) => {
      try {
        const installed = JSON.parse((await readTextFile(`${appHome()}/installed.json`)) ?? "{}");
        const manifests = {};
        for (const to of Object.values(clones)) {
          const text = await readTextFile(`${appHome()}/mods/${to}/mod.json`);
          if (text) manifests[to] = JSON.parse(text);
        }
        this.stale = staleClones(clones, manifests, installed);
        this.driftError = null;
      } catch (e) {
        this.driftError = `Could not compare the Agents clones with Herdr's mods: ${e?.message ?? e}`;
      }
      cx.notify();
    });
  }

  loadSkills(cx) {
    if (!this.agents) return;
    this.skillsError = null;
    const keys = this.agents.filter((a) => a.installed).map((a) => a.key);
    const on = this.machine;
    cx.spawn(async (cx) => {
      try {
        const skills = await cli(["skills", "status", "-agents", keys.join(",")], { on });
        if (on !== this.machine) return;
        this.skills = skills;
      } catch (e) {
        if (on !== this.machine) return;
        this.skillsError = e.message;
      }
      cx.notify();
    });
  }

  // pick looks at another machine's agents and skills.
  pick(machine, cx) {
    if (machine === this.machine) return;
    this.machine = machine;
    this.agents = null;
    this.skills = null;
    this.confirm = null;
    this.loadAgents(cx);
  }

  // machinePicker offers this computer and the machines whose spaces Herdr can reach, when there are any.
  machinePicker(t) {
    const choices = machineChoices(machines(), this.machine);
    if (choices.length < 2) return null;
    const items = choices.map((m) => ({ id: m ?? "", label: m ?? "This computer" }));
    return tabs(t, "agents-settings-machines", items, this.machine ?? "", (id, cx) => this.pick(id || null, cx));
  }

  select(tab, cx) {
    this.tab = tab;
    if (tab === "skills" && !this.skills) this.loadSkills(cx);
    if (tab === "usage") this.findProviders(cx);
  }

  close() {
    closeOverlay(props().overlay);
  }

  render(t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme())) {
    const picker = this.tab === "usage" ? null : this.machinePicker(t);
    return v_flex().size_full().bg(t.popover).text_size(13).text_color(t.foreground)
      .child(h_flex().h(48).flex_none().px(16).gap(12).items_center().border_b(1).border_color(t.border)
        .child(div().text_size(14).font_semibold().child("Agents settings"))
        .child(tabs(t, "agents-settings-tabs", TABS, this.tab, (id, cx) => this.select(id, cx)))
        .child(div().flex_1())
        .child(iconButton(t, "agents-settings-close", "mods/workspace-chrome/x.svg", "Close", () => this.close())))
      .when(this.stale.length > 0, (el) => el.child(this.staleBanner(t)))
      .when(Boolean(this.driftError), (el) => el.child(div().flex_none().mx(16).mt(10).child(note(t, this.driftError, t.blocked))))
      .child(v_flex().id("agents-settings-body").flex_1().min_h(0).px(16).py(12).gap(10).overflow_y_scrollbar()
        .when(this.tab !== "usage" && Boolean(picker), (el) => el.child(picker))
        .child(this.tab === "agents" ? this.agentsTab(t) : this.tab === "skills" ? this.skillsTab(t) : this.usageTab(t)));
  }

  staleBanner(t) {
    const names = this.stale.map((s) => s.from).join(", ");
    return h_flex().flex_none().mx(16).mt(10).px(10).py(8).gap(8).items_start().rounded(7).bg(/** @type {import("gpui-kit").Color} */ (`${t.blocked}1f`)).text_size(12)
      .child(div().text_color(t.blocked).child("!"))
      .child(div().flex_1().text_color(t.foreground).line_height("17px").child(
        `Herdr changed ${names} since the Agents clones were made. The + menu and tab bar run the earlier copies ` +
        "until you run `make sync-upstream` in herdr-tools."));
  }

  // Agents ---------------------------------------------------------------

  agentsTab(t) {
    if (this.agentsError) return v_flex().gap(8).child(note(t, this.agentsError, t.blocked))
      .child(h_flex().child(button(t, "agents-retry", "Try again", (_e, cx) => this.loadAgents(cx))));
    if (!this.agents) return h_flex().gap(8).items_center().child(spinner(t)).child(note(t, "Checking installed agents…"));
    const disabled = shared(DISABLED) ?? [];
    const preferred = shared(DEFAULT) ?? null;
    const list = settingsRows(this.agents, disabled, preferred);
    const apply = ({ disabled: d, preferred: p }) => { setShared(DISABLED, d); setShared(DEFAULT, p); };
    const on = list.filter((a) => a.enabled && a.installed).length;
    return v_flex().gap(2)
      .child(section(t, `${on} of ${list.filter((a) => a.installed).length} installed agents in the + menu`,
        button(t, "agents-redetect", "Re-detect", (_e, cx) => { this.agents = null; this.loadAgents(cx); })))
      .child(note(t, "Turned-off agents leave the + menu on every machine. The star puts an agent first, on key 1."))
      .child(div().h(6))
      .children(list.map((a) => h_flex().id(`agent-${a.key}`).h(40).px(8).gap(10).items_center().rounded(7)
        .hover((s) => s.bg(t.hover))
        .child(programIcon(t, a, 18))
        .child(v_flex().flex_1().min_w(0)
          .child(div().truncate().text_color(a.enabled ? t.foreground : t.muted).child(a.name))
          .child(div().truncate().text_size(11).text_color(t.dim).child(a.run.join(" "))))
        .child(a.installed ? badge(t, "Installed", t.done) : badge(t, "Not installed", t.dim))
        .child(iconButton(t, `agent-default-${a.key}`, a.preferred ? "★" : "☆",
          a.preferred ? "Default agent: click to clear" : "Make default", () => apply(setDefault(disabled, preferred, a.key)),
          { color: a.preferred ? t.accent : t.dim }))
        .child(toggle(t, `agent-on-${a.key}`, a.enabled ? `Turn ${a.name} off` : `Turn ${a.name} on`, a.enabled,
          (value) => apply(setEnabled(disabled, preferred, a.key, value))))));
  }

  // Skills ---------------------------------------------------------------

  skillsTab(t) {
    const intro = note(t, "Herdr's skills teach agents to drive the window (herdr-app) and run terminals and helpers (herdr-core). " +
      "Each folder below holds its own copy, so installing for one leaves the others as they are. The skill loads the manual " +
      "of the installed herdr-app and hc, so it never goes stale.");
    if (this.skillsError) return v_flex().gap(8).child(intro).child(note(t, this.skillsError, t.blocked))
      .child(h_flex().child(button(t, "skills-retry", "Try again", (_e, cx) => this.loadSkills(cx))));
    if (!this.skills) return v_flex().gap(8).child(intro).child(h_flex().gap(8).items_center().child(spinner(t)).child(note(t, "Looking at skill folders…")));
    const names = Object.fromEntries((this.agents ?? []).map((a) => [a.key, a.name]));
    // Another machine's home is its own: its folders show in full.
    const targets = skillRows(this.skills, names, this.machine ? null : home());
    return v_flex().gap(10).child(intro)
      .children(targets.map((tg) => v_flex().p(10).gap(6).rounded(8).border_1().border_color(t.border)
        .child(h_flex().gap(8).items_center()
          .child(div().font_medium().child(tg.dir))
          .child(div().flex_1().min_w(0).truncate().text_size(12).text_color(t.dim)
            .child(tg.agents.join(", "))))
        .children(tg.cells.map((c) => this.skillCell(t, tg.id, c)))))
      .when(this.skills.unsupported.length > 0, (el) => el.child(note(t,
        `No known skill folder for ${this.skills.unsupported.map((k) => names[k] ?? k).join(", ")}.`)));
  }

  skillCell(t, target, cell) {
    // One machine's actions are not another's: the key names the machine.
    const key = `${this.machine ?? ""}|${target}/${cell.skill}`;
    const stateBadge = {
      installed: badge(t, "Installed", t.done),
      outdated: badge(t, "Outdated", t.ansi3),
      missing: badge(t, "Not installed", t.dim),
      modified: badge(t, "Not Herdr's", t.blocked),
    }[cell.state];
    const confirming = this.confirm === key;
    const busy = this.actions.busy;
    const failure = this.actions.failure(key);
    const row = h_flex().h(30).gap(10).items_center()
      .child(div().w(90).flex_none().child(cell.skill))
      .child(stateBadge)
      .child(div().flex_1())
      .when(busy === key, (el) => el.child(spinner(t)))
      .when(Boolean(cell.action) && busy !== key && !confirming, (el) => el.child(button(t, `skill-${key}`, cell.action.label,
        (_e, cx) => { if (cell.action.confirm) this.confirm = key; else this.runSkill(cx, key, cliArgs(cell.action, cell.skill, target)); },
        { disabled: Boolean(busy), kind: cell.action.verb === "install" && cell.state !== "modified" ? "primary" : undefined })));
    if (!confirming && !failure) return row;
    if (!confirming) return v_flex().gap(4).child(row).child(note(t, failure, t.blocked));
    // The question wraps on its own lines, the buttons below it: in one row the
    // unwrapped text would push them out of the card.
    return v_flex().gap(6).child(row).child(v_flex().id(`skill-${key}-confirm`).role("alert_dialog").gap(8).px(8).py(6).rounded(6).bg(t.hover)
      .child(div().min_w(0).text_size(12).child("Herdr did not write what is there. Replace it with Herdr's? A folder goes to the Trash, a link is removed."))
      .child(h_flex().gap(8).justify_end()
        .child(button(t, `skill-${key}-cancel`, "Cancel", () => { this.confirm = null; }))
        .child(button(t, `skill-${key}-replace`, "Replace", (_e, cx) => {
          this.confirm = null;
          this.runSkill(cx, key, cliArgs(cell.action, cell.skill, target));
        }, { kind: "danger" }))));
  }

  runSkill(cx, key, args) {
    const on = this.machine;
    const done = this.actions.run(key, () => cli(args, { on }));
    cx.spawn(async (cx) => {
      if (await done) this.skills = null;
      this.loadSkills(cx);
      cx.notify();
    });
  }

  // Usage ----------------------------------------------------------------

  usageTab(t) {
    const found = /** @type {any} */ (shared(FOUND));
    const raw = /** @type {any} */ (shared(SETTINGS));
    const settings = usageSettings(raw, found);
    const limits = /** @type {any} */ (shared(LIMITS));
    const now = Date.now();
    const save = (next, cx) => { setShared(SETTINGS, next); cx.spawn(async () => fetchLimits()); };
    const elsewhere = signedInElsewhere(/** @type {any} */ (shared(MACHINE_LIMITS)) ?? {}, reachable());
    const agents = listed(found, settings, elsewhere);
    return v_flex().gap(10)
      .child(note(t, "The sidebar shows how much of each plan limit is used, as the agents report it with " +
        "their own sign-in. When Claude access expires, Claude Code checks limits and renews access without starting a chat. " +
        "An agent is on when it is signed in here."))
      .child(section(t, "Limits", button(t, "limits-refresh", "Refresh now", (_e, cx) => cx.spawn(async () => fetchLimits({ force: true })))))
      .when(!found, (el) => el.child(h_flex().gap(8).items_center().child(spinner(t)).child(note(t, "Looking for agents…"))))
      .when(Boolean(found?.error), (el) => el.child(note(t, `Could not look for agents: ${found.error}`, t.blocked)))
      .when(Boolean(found) && agents.length === 0, (el) => el.child(note(t,
        `No agent with plan limits is installed. Herdr reads the limits of ${found.providers.map((p) => p.name).join(", ")}.`)))
      .children(agents.map((p) => {
        const report = limits?.reports?.find((r) => r.provider === p.key);
        const on = settings.providers[p.key];
        const issue = report ? problem(report) : null;
        return v_flex().p(10).gap(8).rounded(8).border_1().border_color(t.border)
          .child(h_flex().gap(10).items_center()
            .child(programIcon(t, p, 18))
            .child(div().font_medium().child(p.name))
            .when(Boolean(report?.plan), (el) => el.child(badge(t, report.plan, t.muted)))
            .when(!p.signed_in, (el) => el.child(badge(t, elsewhere.includes(p.key) ? "Signed in on another machine" : "Not signed in", t.dim)))
            .child(div().flex_1())
            .child(toggle(t, `limits-${p.key}`, on ? `Hide ${p.name} limits` : `Show ${p.name} limits`, on,
              (value, cx) => save(withChoice(raw, p.key, value, p.signed_in), cx))))
          .when(on && Boolean(issue), (el) => el.child(note(t, `${issue}${report.error ? ` — ${report.error}` : ""}` +
            (hasPlanLimits(report) ? "" : ". Not shown in the sidebar."), t.blocked)))
          .when(on && Boolean(report?.windows?.length), (el) => el.child(limitWindows(t, report, now)));
      }))
      .when(Boolean(limits?.error), (el) => el.child(note(t, limits.error, t.blocked)))
      .child(h_flex().gap(10).items_center()
        .child(div().text_size(12).text_color(t.muted).child("Ask every"))
        .child(tabs(t, "limits-interval", INTERVALS.map((m) => ({ id: String(m), label: `${m}m` })), String(settings.interval),
          (id, cx) => save({ ...raw, interval: Number(id) }, cx)))
        .child(div().flex_1())
        .child(note(t, limits?.at ? `checked ${new Date(limits.at).toLocaleTimeString()}` : "not checked yet")))
      .child(section(t, "Activity", button(t, "open-activity", "Open Activity", () => {
        this.close();
        openActivity();
      })))
      .child(note(t, "While the herdr-ws layout shows, status changes of every agent are kept for 14 days in data/herdr-agents/activity of the Herdr folder. " +
        "Tokens and their API-price estimate come from the transcripts Claude Code and Codex keep on this computer."));
  }
}
