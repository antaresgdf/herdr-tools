// Settings → Automations, after Orca: a table, a page per automation and an editor.
import { div, svg } from "gpui-kit";
import { h_flex, Input, InputState, Popover, Textarea, TextareaState, v_flex } from "gpui-base";
import { chip, ModelEffort, supports } from "./agents.js";
import { feed } from "./button.js";
import { cli } from "./cli.js";
import { condition, dayName, history, parseSchedule, precheck, profileArgs, removal, scheduleSpec } from "./forms.js";
import { count, duration, explain, label, resetTime, runTitle, stamp, waiting } from "./state.js";
import { age, button, field, iconButton, note, textarea } from "./ui.js";
import { badge, card, clip, dot, icon, pill, row } from "./widgets.js";

const PRESETS = [["hourly", "Hourly"], ["daily", "Daily"], ["weekdays", "Weekdays"], ["weekly", "Weekly"], ["custom", "Custom cron"]];
const TARGETS = { herdr: "Inbox", telegram: "Telegram", none: "Nowhere" };
const PLACES = { new: "A new conversation each time", chat: "Home Chat" };

export const templates = [
  { name: "Weekday repo audit", schedule: "weekdays@09:00", about: "Dependencies, failing tests and risky open changes each weekday.",
    prompt: "Review the health of the projects linked to my open items. Check dependency updates, failing tests, lint and type checks, and risky open changes. Summarize the findings and suggest the next action. Change nothing." },
  { name: "Release readiness", schedule: "weekly@4@14:00", about: "A weekly summary of release risks.",
    prompt: "Prepare a release readiness summary for the projects linked to my open items. Look for blockers, unmerged risky changes, missing checks and gaps in documentation. End with a short recommendation: release or wait." },
  { name: "Daily change review", schedule: "daily@16:30", about: "Correctness, interface and test risks in recent work.",
    prompt: "Review today’s changes in the projects linked to my open items. Focus on correctness risks, broken behavior, missing tests and follow-up tasks. Keep the report short." },
  { name: "Hourly queue check", schedule: "15 * * * *", about: "Stuck work and failed checks that need you.",
    prompt: "Check my open items and workers for stuck work, failed checks and anything that needs my attention. Report only what I can act on. If there is nothing, answer NO_REPLY." },
];

const until = at => {
  const s = (Date.parse(at) - Date.now()) / 1000;
  return s < 60 ? "now" : s < 3600 ? `in ${Math.floor(s / 60)}m` : s < 86400 ? `in ${Math.floor(s / 3600)}h` : `in ${Math.floor(s / 86400)}d`;
};
const ago = at => { const text = age(Date.parse(at) / 1000); return text === "now" ? "just now" : /\d[mhd]$/.test(text) ? text + " ago" : stamp(at); };

export function nextRun(rule, paused) {
  if (paused && rule.enabled) return { label: "All paused" };
  if (!rule.enabled) return { label: "Paused" };
  if (rule.nextAt) return { label: until(rule.nextAt), at: rule.nextAt };
  return { label: rule.trigger.pr ? "Watches the PR" : rule.trigger.on ? "Runs on events" : "Not scheduled" };
}

const outcome = (d, run) => run.status === "running" && d.snapshot.blocked.some(a => a.run?.id === run.id) ? "blocked" : run.status;
const when = r => waiting(r) ? resetTime(r.resumeAt) : ago(r.endedAt ?? r.createdAt);
const heading = (t, text) => note(t, text.toUpperCase(), t.dim).text_size(10.5).font_semibold();
const problems = (d, t, ...keys) => keys.filter(k => d.errors[k]).map(k => note(t, d.errors[k], t.blocked));
const panel = t => v_flex().flex_none().min_w(0).rounded(8).border_1().border_color(t.border);

// dropdown is a closed list of choices. One is open at a time.
function dropdown(t, d, id, title, options, value, choose, trigger = null) {
  const anchor = trigger ? "top_right" : "top_left";
  const open = d.menu === id, chosen = options.find(o => o.id === value);
  const list = () => v_flex().min_w(200).p(5).gap(1).rounded(8).border_1().border_color(t.border).bg(t.popover).text_color(t.foreground).text_size(12)
    .role("list_box").accessibility_label(title).children(options.map(o => o.line ? div().h(1).my(4).bg(t.border)
      : h_flex().id(id + "-" + o.id).px(8).py(5).gap(8).rounded(5).role("list_box_option").aria_selected(o.id === value).disabled(!!o.off)
        .text_color(o.off ? t.dim : o.danger ? t.blocked : t.foreground)
        .when(!o.off, el => el.cursor_pointer().hover(s => s.bg(t.hover)).on_click((_e, cx) => { d.menu = null; choose(o.id, cx); cx.notify(); }))
        .child(div().flex_1().child(o.name)).when(o.id === value, el => el.child("✓"))));
  trigger ??= h_flex().id(id).w_full().h(30).px(9).gap(6).items_center().rounded(7).border_1().border_color(open ? t.accent : t.input).bg(t.background)
    .text_size(12).cursor_pointer().hover(s => s.bg(t.hover)).child(div().flex_1().min_w(0).truncate().child(chosen?.name ?? ""))
    .child(svg(icon("chevron-down")).size(12).text_color(t.muted));
  return Popover.new(id + "-popup").anchor(anchor).open(open).trigger(trigger.role("button").accessibility_label(title + (chosen ? ", " + chosen.name : "")))
    .on_open_change((show, cx) => { d.menu = show ? id : null; cx.notify(); }).when(open, el => el.content(list()));
}

// Editor holds one unsaved automation.
export class Editor {
  runsIn = "new";
  resultsTo = "herdr";
  own = false;
  spec = "";
  next = null;
  problem = "";
  saving = false;

  constructor(d, cx, rule = null) {
    this.d = d;
    this.rule = rule;
    const { trigger = {}, agent, runsIn = "new", resultsTo = "herdr" } = rule ?? {};
    // Events, PR checks and one-time waits are set up in the chat, so the schedule stays untouched.
    this.events = !!rule && !trigger.schedule;
    this.plan = parseSchedule(trigger.schedule);
    Object.assign(this, { runsIn, resultsTo, own: !!agent });
    this.name = InputState.new({ placeholder: "Automation name" });
    this.prompt = TextareaState.new({ placeholder: "Check the open pull requests and summarize what needs my review." });
    this.prompt.set_auto_grow(9, 22);
    this.time = InputState.new({ placeholder: "09:00" });
    this.minute = InputState.new({ placeholder: "00" });
    this.cron = InputState.new({ placeholder: "0 9 * * 1-5" });
    this.precheck = TextareaState.new({ placeholder: "gh pr list --json number -q '.[0].number'" });
    this.precheck.set_auto_grow(1, 4);
    this.agent = new ModelEffort(cx, d.catalog, cx => d.loadModels(cx));
    this.agent.set(agent ?? null);
    this.fill({ name: rule?.name ?? "", prompt: rule?.prompt ?? "", precheck: rule?.precheck ?? "", ...this.plan });
    this.base = this.values();
    for (const key of ["name", "prompt", "precheck"]) this[key].on("change", (_e, cx) => cx.notify());
    for (const key of ["time", "minute", "cron"]) this[key].on("change", (_e, cx) => {
      this.plan[key] = this[key].value();
      this.check(cx);
    });
    this.check(cx);
  }

  fill(values) {
    for (const key of ["name", "prompt", "precheck", "time", "minute", "cron"]) if (key in values) this[key].set_value(values[key]);
  }

  values() {
    const { runsIn, resultsTo, own, plan } = this;
    return { name: this.name.value(), prompt: this.prompt.value(), precheck: this.precheck.value(), plan: { ...plan }, runsIn, resultsTo,
      agent: own && runsIn === "new" ? this.agent.draft : null };
  }

  // Fields the owner touched since base. The rest follows the saved rule.
  changes(base = this.base, values = this.values()) {
    return Object.keys(values).filter(key => key === "plan" ? !this.events && scheduleSpec(values.plan) !== scheduleSpec(base.plan)
      : JSON.stringify(values[key]) !== JSON.stringify(base[key]));
  }

  dirty() { return this.changes().length > 0; }

  // The rule may have changed since the draft was left, so only the owner's own edits return.
  restore({ base, values }) {
    const next = this.values();
    for (const key of this.changes(base, values)) next[key] = values[key];
    const { plan, agent, runsIn, resultsTo, ...text } = next;
    Object.assign(this, { plan: { ...plan }, runsIn, resultsTo, own: !!agent });
    this.agent.set(agent);
    this.fill({ ...text, ...plan });
  }

  template(t, cx) {
    this.plan = parseSchedule(t.schedule);
    this.fill({ name: t.name, prompt: t.prompt, ...this.plan });
    this.check(cx);
  }

  preset(id, cx) {
    // Custom starts from the schedule chosen before it.
    if (id === "custom" && !this.plan.cron) {
      const { preset, time, minute, day } = this.plan, [h, m] = time.split(":").map(Number);
      this.plan.cron = preset === "hourly" ? `${Number(minute)} * * * *` : `${m || 0} ${h || 0} * * ${{ daily: "*", weekdays: "1-5" }[preset] ?? day}`;
    }
    this.plan.preset = id;
    this.cron.set_value(this.plan.cron);
    this.check(cx);
  }

  // The CLI owns the schedule rules, the clock changes included.
  check(cx) {
    const spec = this.spec = this.events ? "" : scheduleSpec(this.plan);
    Object.assign(this, { next: null, problem: "" });
    if (spec) cx.timer.after(250, cx => {
      if (this.spec !== spec) return;
      cx.spawn(async cx => {
        let next = null, problem = "";
        try { ({ next } = await cli("automations next", "-bot", this.d.bot.id, "-trigger", spec)); }
        catch (e) { problem = e.code === 2 ? "Enter a valid schedule. " + e.message.replace(/ Run herdr-bots.*$/, "") : e.message; }
        if (this.spec === spec) Object.assign(this, { next, problem });
        cx.notify();
      });
    });
    cx.notify();
  }

  ready() {
    return this.name.value().trim() && this.prompt.value().trim() && (this.events || this.spec && !this.problem) && (this.runsIn === "chat" || !this.own || this.agent.agent);
  }

  // Only changed fields go to the CLI: a repeated trigger flag would replace events.
  args() {
    const v = this.values(), changed = new Set(this.changes()), out = [];
    const put = (key, ...args) => { if (!this.rule || changed.has(key)) out.push(...args); };
    put("name", "-name", v.name.trim());
    put("prompt", "-prompt", v.prompt);
    if (!this.events) {
      put("plan", "-trigger", scheduleSpec(v.plan));
      if (changed.has("precheck")) out.push("-precheck", v.precheck);
    }
    put("runsIn", "-runs-in", v.runsIn);
    put("resultsTo", "-results-to", v.resultsTo);
    if (v.runsIn === "new" && changed.has("agent")) out.push(...v.agent ? profileArgs(v.agent) : ["-agent", ""]);
    return out;
  }

  close() {
    for (const key of ["name", "prompt", "time", "minute", "cron", "precheck"]) this[key].release?.();
    this.agent.search.release?.();
  }
}

// ---- the table

const columns = { next: 112, last: 132, menu: 26 };

function actions(t, d, rule) {
  const id = "menu-" + rule.id;
  const trigger = h_flex().id(id).size(26).flex_none().justify_center().items_center().rounded(6).text_color(t.muted).cursor_pointer()
    .hover(s => s.bg(t.hover)).child("⋯");
  return dropdown(t, d, id, "Automation actions", [
    { id: "run", name: "Run now", off: d.running(rule) }, { id: "edit", name: "Edit" },
    { id: "toggle", name: rule.enabled ? "Pause" : "Resume" }, { line: true }, { id: "delete", name: "Delete", danger: true },
  ], null, (action, cx) => {
    if (action === "run") d.trial(cx, rule);
    if (action === "edit") d.compose(cx, rule);
    if (action === "toggle") d.edit(cx, rule, !rule.enabled);
    if (action === "delete") { d.errors.remove = ""; d.confirm = removal(d.bot, rule); }
  }, trigger);
}

function lastRun(t, d, latest) {
  if (!latest) return note(t, "Never", t.dim);
  const state = outcome(d, latest);
  return h_flex().gap(6).items_center().min_w(0).child(pill(t, state)).child(clip(when(latest)).text_size(11.5).text_color(t.muted));
}

function line(t, d, rule) {
  const { id, removed } = rule, next = removed ? null : nextRun(rule, d.bot.paused);
  const cadence = removed ? "Automation removed" : condition(rule.trigger, d.allSpecs) + (rule.resultsTo === "herdr" ? "" : " → " + TARGETS[rule.resultsTo]);
  return v_flex().flex_none()
    .child(h_flex().px(12).h(50).gap(10).items_center().id("row-" + id).role("button").accessibility_label(rule.name + ", " + cadence)
      .cursor_pointer().hover(s => s.bg(t.hover)).on_click((_e, cx) => { d.open(cx, rule.id); cx.notify(); })
      .child(dot(removed || !rule.enabled || d.bot.paused ? t.dim : t.done))
      .child(v_flex().flex_1().min_w(0).gap(1).child(clip(rule.name).flex_none().w_full().font_semibold()).child(clip(cadence).flex_none().w_full().text_size(11.5).text_color(t.muted)))
      .child(div().w(columns.next).flex_none().when(!!next?.at, el => el.tooltip(stamp(next?.at))).child(next ? note(t, next.label, next.at ? t.foreground : t.dim) : ""))
      .child(div().w(columns.last).flex_none().child(lastRun(t, d, rule.latest)))
      .child(removed ? div().w(columns.menu) : div().id("stop-" + id).on_click((_e, cx) => cx.stop_propagation()).child(actions(t, d, rule))))
    .children(problems(d, t, id, "run-" + id, "poll-" + id).map(el => el.px(12).pb(8)));
}

function table(t, d, rules, title = "") {
  const box = panel(t).child(h_flex().px(12).h(28).gap(10).items_center().border_b_1().border_color(t.border).child(div().size(7).flex_none())
    .child(heading(t, title || "Name").flex_1()).child(heading(t, "Next run").w(columns.next)).child(heading(t, "Last run").w(columns.last)).child(div().w(columns.menu)));
  for (const [i, rule] of rules.entries()) box.child(line(t, d, rule).when(i > 0, el => el.border_t_1().border_color(t.border)));
  return box;
}

function templateCards(t, pick) {
  return h_flex().flex_wrap().items_stretch().gap(8).children(templates.map((item, i) => card(t).id("template-" + i).w("48%").flex_grow_1().gap(3).cursor_pointer()
    .role("button").hover(s => s.border_color(t.accent)).on_click((_e, cx) => { pick(item, cx); cx.notify(); })
    .child(div().font_semibold().child(item.name)).child(note(t, item.about)).child(note(t, condition({ schedule: item.schedule }), t.dim))));
}

function list(d, body, t) {
  const query = d.query.value().trim().toLowerCase();
  const own = d.rules.filter(r => !r.removed), matches = r => [r.name, r.prompt ?? ""].some(text => text.toLowerCase().includes(query));
  body.child(row().gap(8).child(own.length ? field(t, "rule-search", d.query, "Search automations").w(220) : div()).child(div().flex_1())
    .child(button(t, "ask", "Ask the bot", (_e, cx) => d.ask(cx, "Set up an automation that "), { tooltip: "Describe it in Home Chat. Use it for events, pull requests and one-time reminders." }))
    .child(button(t, "create-rule", "Create automation", (_e, cx) => d.compose(cx), { kind: "primary" }))).children(problems(d, t, "ask", "specs"));
  if (d.bot.paused && own.length) body.child(card(t, true).child(row().child(note(t, "All automations of this bot are paused.", t.foreground).flex_1())
    .child(button(t, "resume-all", "Resume", (_e, cx) => d.save(cx, "paused", false))))).children(problems(d, t, "paused"));
  const shown = own.filter(matches), past = d.rules.filter(r => r.removed && matches(r));
  if (shown.length) body.child(table(t, d, shown));
  else if (own.length) body.child(note(t, `No automations match “${d.query.value().trim()}”.`));
  else body.child(v_flex().gap(4).py(8).child(div().text_size(14).font_semibold().child("No automations yet"))
    .child(note(t, "The bot can work on a schedule without being asked. Start from a template or describe your own.")))
    .child(templateCards(t, (item, cx) => d.compose(cx, null, item)));
  if (past.length) body.child(table(t, d, past, "Removed · past runs"));
}

// ---- one automation

function cell(t, title, value, detail) {
  return v_flex().flex_1().min_w(0).px(14).py(10).gap(2).child(note(t, title, t.dim))
    .child(clip(value).flex_none().w_full().text_size(14).font_semibold()).child(note(t, detail || " ").truncate());
}

function properties(t, title, rows) {
  return panel(t).flex_1().min_w(240).child(heading(t, title).px(12).py(8).border_b_1().border_color(t.border))
    .child(v_flex().px(12).py(9).gap(7).children(rows.filter(Boolean).map(([name, value]) => h_flex().gap(10).items_start()
      .child(note(t, name).w(84).flex_none()).child(div().flex_1().min_w(0).text_size(12).child(value)))));
}

function runs(t, d, rule) {
  const rows = history(d.details[rule.id] ?? [], d.chats.runs, rule.id), done = rows.filter(r => r.status === "done").length;
  const box = panel(t).child(h_flex().px(12).h(32).items_center().border_b_1().border_color(t.border).child(heading(t, "Runs").flex_1())
    .child(note(t, rows.length ? `${rows.length} in 7 days · ${done} done` : "Last 7 days and unfinished", t.dim)));
  if (!d.details[rule.id]) return box.child(note(t, "Loading…").p(12));
  if (!rows.length) return box.child(note(t, "No runs yet").p(12));
  const trial = d.trials[rule.id];
  for (const [i, r] of rows.entries()) {
    const state = outcome(d, r), blocked = state === "blocked";
    const reason = r.reason || (/^\d{4}-/.test(r.limitNote) ? "limit" : r.limitNote);
    const info = blocked ? runTitle(r) + " waits for input" : waiting(r) ? resetTime(r.resumeAt) : [
      duration(r), r.source === "job" && "Run now", reason && explain(reason, r.limitNote, r.resumeAt), r.count && `${count(r.count)} total`, r.result?.files?.[0],
    ].filter(Boolean).join(" · ");
    const check = r.precheck && r.id !== trial?.id && precheck(r);
    box.child(v_flex().px(12).py(7).gap(3).when(i > 0, el => el.border_t_1().border_color(t.border))
      .when(!!r.id, el => el.id("open-" + r.id).role("button").cursor_pointer().hover(s => s.bg(t.hover)).on_click((_e, cx) => d.openRun(cx, r)))
      .child(h_flex().gap(10).items_center().child(note(t, stamp(r.at), t.muted).w(92).flex_none()).child(pill(t, state)).child(clip(info).text_size(12))
        .when(!!r.id, el => el.child(svg(icon("chevron-right")).size(13).text_color(t.dim).flex_none())))
      .when(!!check, el => el.child(note(t, check))));
  }
  return box;
}

function details(d, body, t, rule) {
  const { id, removed, latest } = rule;
  const back = iconButton(t, "back", icon("chevron-left"), "All automations", () => d.back());
  const title = row().gap(8).child(back).child(clip(rule.name).flex_initial().text_size(16).font_semibold())
    .child(badge(removed ? "Removed" : rule.enabled ? "Active" : "Paused", removed || !rule.enabled ? t.muted : t.done)).child(div().flex_1());
  if (!removed) title.child(button(t, "run-" + id, "Run now", (_e, cx) => d.trial(cx, rule), { disabled: d.running(rule) }))
    .child(button(t, "edit-" + id, "Edit", (_e, cx) => d.compose(cx, rule))).child(actions(t, d, rule));
  body.child(title).children(problems(d, t, id, "run-" + id, "detail-" + id, "poll-" + id));
  if (!removed && d.bot.paused) body.child(note(t, "All automations of this bot are paused. Run now is off too.", t.ansi3));
  const trial = d.trials[id];
  if (!trial && !removed && latest?.reason === "not_ready") body.child(note(t, "Skipped: this agent has not answered here yet. Use Run now once.", t.ansi3));
  if (trial) body.child(card(t).child(row().items_start().child(div().font_semibold().child("Run now")).child(note(t, precheck(trial)).flex_1())));
  else if (latest && ["error", "timeout"].includes(latest.status)) body.child(card(t, true).child(row().child(note(t, "Last run failed. " + explain(latest.reason || latest.status), t.foreground).flex_1())
    .when(!!latest.id, el => el.child(button(t, "failed-run", "Open run", (_e, cx) => d.openRun(cx, latest))))));
  if (!removed) {
    const next = nextRun(rule, d.bot.paused), state = latest && outcome(d, latest);
    const recent = history(d.details[id] ?? [], d.chats.runs, id);
    const split = () => div().w(1).bg(t.border);
    body.child(panel(t).flex_row().items_stretch()
      .child(cell(t, "Last run", latest ? ago(latest.endedAt ?? latest.createdAt) : "Not run yet", latest && (latest.reason ? explain(latest.reason, latest.limitNote, latest.resumeAt) : label(state))))
      .child(split()).child(cell(t, "Next run", next.label, next.at && stamp(next.at))).child(split())
      .child(cell(t, "This week", String(recent.length), recent.length ? recent.filter(r => r.status === "done").length + " done" : "No runs")));
    const own = rule.agent, spec = d.allSpecs?.find(s => s.key === (own ?? d.bot.agent).agent);
    const open = d.promptOpen || rule.prompt.length < 700 && rule.prompt.split("\n").length < 9;
    body.child(panel(t).child(h_flex().pl(12).pr(4).h(32).items_center().border_b_1().border_color(t.border).child(heading(t, "What it does").flex_1())
      .child(iconButton(t, "copy-prompt", d.copied ? icon("check") : "mods/herdr-bots/copy.svg", d.copied ? "Copied" : "Copy", (_e, cx) => {
        cx.write_to_clipboard(rule.prompt);
        d.copied = true;
        cx.timer.after(1500, cx => { d.copied = false; cx.notify(); });
      })))
      .child(div().px(12).py(10).text_size(12.5).when(!open, el => el.max_h(150).overflow_hidden()).child(rule.prompt))
      .when(!open, el => el.child(button(t, "more-prompt", "Show more", () => { d.promptOpen = true; }).m(8).self_start())));
    body.child(h_flex().flex_wrap().items_start().gap(12)
      .child(properties(t, "Schedule", [["Repeats", condition(rule.trigger, d.allSpecs)], ["Precheck", rule.precheck || "None"], rule.item && ["Item", "#" + rule.item]]))
      .child(properties(t, "Execution", [["Agent", own ? [spec?.name ?? own.agent, own.model, own.effort].filter(Boolean).join(" · ") : `The bot’s own · ${spec?.name ?? d.bot.agent.agent}`],
        ["Runs in", PLACES[rule.runsIn]], ["Results", TARGETS[rule.resultsTo]]])));
  }
  body.child(runs(t, d, rule));
}

// ---- the editor

function cadence(t, d, e) {
  const { plan } = e, box = v_flex().gap(8);
  if (e.events) return box.child(note(t, condition(e.rule.trigger, d.allSpecs), t.foreground))
    .child(button(t, "edit-chat", "Edit in chat", (_e, cx) => d.ask(cx, `Change the automation “${e.rule.name}”: `)).self_start());
  box.child(dropdown(t, d, "cadence", "When", [...PRESETS.map(([id, name]) => ({ id, name })), { line: true }, { id: "events", name: "When something happens…" }], plan.preset,
    (id, cx) => id === "events" ? d.ask(cx, e.rule ? `Change the automation “${e.rule.name}” so it runs when ` : "Set up an automation that runs when ") : e.preset(id, cx)));
  const labeled = (title, el) => h_flex().gap(8).items_center().child(note(t, title).w(52).flex_none()).child(el.flex_1().min_w(0));
  if (plan.preset === "weekly") box.child(labeled("Day", div().child(dropdown(t, d, "day", "Day", [1, 2, 3, 4, 5, 6, 0].map(n => ({ id: String(n), name: dayName(n) })), plan.day,
    (day, cx) => { plan.day = day; e.check(cx); }))));
  if (plan.preset === "hourly") box.child(labeled("Minute", field(t, "minute", e.minute, "Minute")));
  else if (plan.preset !== "custom") box.child(labeled("Time", field(t, "time", e.time, "Time")));
  else {
    const parts = plan.cron.trim().split(/\s+/);
    box.child(field(t, "cron", e.cron, "Cron expression"))
      .child(h_flex().gap(4).children(["Minute", "Hour", "Day", "Month", "Weekday"].map((name, i) => v_flex().flex_1().min_w(0).py(3).items_center().rounded(5).bg(t.raised)
        .child(note(t, name, t.dim).text_size(9.5)).child(div().text_size(11).truncate().child(parts[i] || "…")))));
  }
  return box.child(e.problem ? note(t, e.problem, t.blocked).role("alert")
    : note(t, !e.spec ? "Enter five fields." : e.next ? "Next: " + e.next.slice(0, 2).map(at => stamp(at)).join(", then ") : " "));
}

function editor(d, body, t) {
  const e = d.editor, { rule } = e, telegram = d.snapshot?.telegram?.owner;
  const section = (title, ...rows) => v_flex().flex_none().gap(7).child(heading(t, title)).children(rows);
  body.child(row().gap(8).child(iconButton(t, "back", icon("chevron-left"), "Back", (_e, cx) => { d.escape(); cx.notify(); }))
    .child(div().font_semibold().child(rule ? "Edit automation" : "Create automation")).child(div().flex_1())
    .when(!rule, el => el.child(div().child(dropdown(t, d, "templates", "Use template", templates.map((item, i) => ({ id: String(i), name: item.name })), null,
      (i, cx) => e.template(templates[i], cx), h_flex().id("templates").h(26).px(10).gap(5).items_center().rounded(6).text_size(12).border_1().border_color(t.input).bg(t.raised)
        .cursor_pointer().child("Use template").child(svg(icon("chevron-down")).size(12)))))));
  if (d.restored) body.child(note(t, "Your unsaved automation is back.", t.ansi3));
  const agents = h_flex().flex_wrap().gap(4).role("radio_group").accessibility_label("Agent")
    .child(chip(t, "own-bot", "The bot’s own", !e.own, cx => { e.own = false; cx.notify(); }));
  const choices = d.specs ? d.agentChoices(e.agent.agent).filter(a => a.installed && supports(a, "bot")) : [];
  for (const a of choices) agents.child(chip(t, "own-" + a.key, a.name, e.own && e.agent.agent === a.key, cx => {
    e.own = true;
    if (e.agent.agent !== a.key) e.agent.set({ agent: a.key });
    d.loadModels(cx);
  }));
  const spec = e.own && d.spec(e.agent.agent);
  body.child(h_flex().items_stretch().gap(16)
    .child(v_flex().flex_1().min_w(0).gap(12)
      .child(div().id("rule-name").cursor_text().on_mouse_down("left", (_e, cx) => cx.stop_propagation()).accessibility_label("Automation name")
        .child(Input.new(e.name).w_full().h(34).text_size(20).font_semibold().text_color(t.foreground)))
      .child(heading(t, "What should it do?")).child(textarea(t, "rule-prompt", e.prompt, "What should it do?").p(10))
      .child(note(t, "The bot has its memory and skills in every run. An answer of exactly NO_REPLY stays silent.", t.dim)))
    .child(v_flex().w(264).flex_none().pl(16).gap(16).border_l_1().border_color(t.border)
      .child(section("When", cadence(t, d, e)))
      .child(section("Runs in", dropdown(t, d, "place", "Runs in", Object.entries(PLACES).map(([id, name]) => ({ id, name })), e.runsIn, id => { e.runsIn = id; })))
      .child(e.runsIn === "chat" ? section("Agent", note(t, "Home Chat’s current agent.")) : section("Agent", agents, ...spec ? [e.agent.render(t, "rule", "Automation", spec)] : [],
        ...spec && spec.key !== d.bot.agent.agent ? [note(t, `Use Run now once. Scheduled runs start after ${spec.name}’s first successful answer here.`, t.ansi3)] : []))
      .child(section("Send results to", dropdown(t, d, "target", "Send results to", [{ id: "herdr", name: TARGETS.herdr },
        { id: "telegram", name: telegram || e.resultsTo === "telegram" ? TARGETS.telegram : "Telegram (connect it first)", off: !telegram && e.resultsTo !== "telegram" }, { id: "none", name: TARGETS.none }],
        e.resultsTo, id => { e.resultsTo = id; })))
      .when(!e.events, el => el.child(section("Precheck · optional", textarea(t, "precheck", e.precheck, "Precheck command"),
        note(t, "A shell command before each run. No output skips the run, an error stops it.", t.dim))))));
  return v_flex().flex_none().px(16).py(10).gap(6).border_t_1().border_color(t.border).children(problems(d, t, "save-rule"))
    .child(row().child(note(t, rule ? "Changes apply to the next run." : "Once saved, it runs by itself until you pause it.").flex_1())
      .child(button(t, "cancel-rule", "Cancel", (_e, cx) => { d.escape(); cx.notify(); }))
      .child(button(t, "save-rule", d.busy.has("save-rule") ? "Saving…" : rule ? "Save" : "Create", (_e, cx) => d.saveRule(cx),
        { kind: "primary", disabled: !e.ready() || d.busy.has("save-rule") || !!rule && !e.dirty() })));
}

export function automations(d, body, t) {
  if (d.editor) return editor(d, body, t);
  const rule = d.rules.find(r => r.id === d.rule);
  if (rule) details(d, body, t, rule);
  else list(d, body, t);
}

export const draftKey = (bot, rule) => bot + "/" + (rule ?? "");

// An unfinished automation survives a click beside the window. One being saved is not unfinished.
export function keep(d) {
  const e = d.editor;
  if (!e || e.saving) return;
  const key = draftKey(d.bot.id, e.rule?.id);
  if (e.dirty()) feed.drafts.set(key, { base: e.base, values: e.values() });
  else feed.drafts.delete(key);
}
