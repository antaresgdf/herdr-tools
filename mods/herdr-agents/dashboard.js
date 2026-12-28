// The Activity tab: plan limits of the agents, the agents now, where today's
// agent time went, and the tokens Claude Code and Codex used.
import { div } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import * as fs from "fs/promises";
import { openOverlay, run, setShared, shared, window } from "herdr";
import { STATUSES, bySpace, dayKey, durations, parseLog, placeName, span } from "./activity.js";
import { settingsDialog } from "./catalog.js";
import { cli, fetchLimits, fetchMachineLimits, reachable } from "./cli.js";
import { VIEW } from "./nav.js";
import { LOG_DIR } from "./panel.js";
import { allAgents, showProject } from "./project-agents.js";
import { Sessions } from "./sessions.js";
import { compact, money, summarize, tokensOf, withMachines } from "./stats.js";
import { FOUND, LIMITS, MACHINE_LIMITS, MACHINE_STALE_INTERVALS, SETTINGS, hasPlanLimits, machineExtras, machineProviders, problem, seriesSlot, shownHere, usageSettings } from "./usage.js";
import { button, iconButton, note, spinner, tabs } from "./ui.js";
import { badge, limitWindows, programIcon, section, statusColor } from "./widgets.js";

const RANGES = [{ id: "7", label: "7 days" }, { id: "30", label: "30 days" }, { id: "90", label: "90 days" }];
const REFRESH_MS = 5 * 60_000;
const CHART_H = 120;
const rank = { blocked: 4, done: 3, working: 2, idle: 1 };

// Series colors follow the provider's place among the agents herdr-agents
// knows, never its rank; text stays in text colors.
const SERIES = ["ansi5", "ansi4", "ansi2", "ansi6", "ansi3", "ansi1"];
const foundProviders = () => /** @type {any} */ (shared(FOUND))?.providers ?? [];
const providerColor = (t, key) => t[SERIES[seriesSlot(foundProviders(), key) % SERIES.length]];
const provider = (key) => foundProviders().find((p) => p.key === key);
const providerName = (key) => provider(key)?.name ?? key;

export class Dashboard {
  constructor(_options, cx, live) {
    this.range = "30";
    this.groupBy = "status";
    this.tokens = null;
    this.tokensError = null;
    this.loading = false;
    this.events = [];
    this.at = null;
    this.sessions = new Sessions();
    if (!live) return;
    this.reload(cx);
    cx.timer.every(60_000, (cx) => {
      if (window()?.visible && Date.now() - (this.at ?? 0) >= REFRESH_MS) this.reload(cx);
    });
  }

  reload(cx) {
    this.loading = true;
    this.tokensError = null;
    const days = this.range;
    cx.spawn(async (cx) => {
      try {
        const path = `${LOG_DIR()}/${dayKey(Date.now())}.jsonl`;
        this.events = (await fs.exists(path)) ? parseLog(await fs.readFile(path, "utf8")) : [];
      } catch {
        this.events = [];
      }
      try {
        // This computer's transcripts, then those of every machine Herdr reaches, read there.
        const [local, ...others] = await Promise.all([
          cli(["tokens", "-days", days], { on: null, timeout: 120_000 }),
          ...reachable().map((machine) => cli(["tokens", "-days", days], { on: machine, timeout: 120_000 })
            .then((tokens) => ({ machine, tokens }), (e) => ({ machine, error: e.message }))),
        ]);
        this.tokens = withMachines(local, others);
      } catch (e) {
        this.tokensError = e.message;
      }
      this.loading = false;
      this.at = Date.now();
      cx.notify();
    });
  }

  render(t, cx) {
    const now = Date.now(), page = shared(VIEW) === "sessions" ? "sessions" : "activity";
    return v_flex().id("activity").size_full().bg(t.background).text_size(13).text_color(t.foreground).overflow_y_scrollbar()
      .child(v_flex().w_full().max_w(1200).mx_auto().px(24).py(18).gap(18)
        .child(h_flex().gap(12).items_center()
          .child(tabs(t, "activity-page", [{ id: "activity", label: "Activity" }, { id: "sessions", label: "Sessions" }], page, (id) => setShared(VIEW, id)))
          .child(div().flex_1())
          .when(page === "sessions" && this.sessions.loading, (el) => el.child(spinner(t)))
          .when(page === "activity" && this.loading, (el) => el.child(spinner(t)))
          .child(note(t, page === "activity" && this.at ? `updated ${new Date(this.at).toLocaleTimeString()}` : ""))
          .child(iconButton(t, "activity-refresh", "↻", "Refresh", (_e, cx) => { if (page === "sessions") return this.sessions.load(cx); this.reload(cx); cx.spawn(async () => fetchLimits({ force: true })); cx.spawn(async () => fetchMachineLimits({ force: true })); }))
          .child(iconButton(t, "activity-settings", "mods/workspace-chrome/settings.svg", "Agents settings",
            () => openOverlay(settingsDialog("usage")))))
        .children(page === "sessions" ? [this.sessions.render(t, cx, provider)]
          : [this.limits(t, now), this.agentsNow(t, now), this.today(t, now), this.tokenSection(t)]));
  }

  limits(t, now) {
    const all = (/** @type {any} */ (shared(LIMITS))?.reports ?? []).filter(hasPlanLimits);
    // Other machines' accounts, once each, named with their machine.
    const interval = usageSettings(shared(SETTINGS), shared(FOUND)).interval;
    const extras = machineExtras(all, /** @type {any} */ (shared(MACHINE_LIMITS)) ?? {}, reachable(), machineProviders(shared(SETTINGS), shared(FOUND)),
      Date.now() - MACHINE_STALE_INTERVALS * interval * 60_000);
    const elsewhere = extras.map(({ report }) => report.provider);
    const local = all.filter((r) => shownHere(r, elsewhere));
    const reports = [...local.map((r) => ({ ...r, machine: null })), ...extras.map(({ machine, report }) => ({ ...report, machine }))];
    return v_flex().gap(8).child(section(t, "Plan limits"))
      .when(reports.length === 0, (el) => el.child(note(t, "No limits yet. Turn them on in Agents settings → Usage.")))
      .child(h_flex().gap(12).flex_wrap().items_start().children(reports.map((r) => {
        const issue = problem(r);
        return v_flex().flex_1().min_w(340).p(12).gap(8).rounded(8).border_1().border_color(t.border)
          .child(h_flex().gap(8).items_center()
            .child(programIcon(t, provider(r.provider), 16))
            .child(div().font_medium().child(r.machine ? `${providerName(r.provider)} · ${r.machine}` : providerName(r.provider)))
            .when(Boolean(r.plan), (el) => el.child(badge(t, r.plan, t.muted))))
          .when(Boolean(issue), (el) => el.child(note(t, `${issue}${r.error ? ` — ${r.error}` : ""}`, t.blocked)))
          .when(r.windows.length > 0, (el) => el.child(limitWindows(t, r, now, 180)));
      })));
  }

  agentsNow(t, now) {
    const list = allAgents().sort((a, b) => (rank[b.status] ?? 0) - (rank[a.status] ?? 0) || (b.since ?? 0) - (a.since ?? 0));
    const counts = STATUSES.map((s) => /** @type {[string, number]} */ ([s, list.filter((a) => a.status === s).length])).filter(([, n]) => n > 0);
    const groups = /** @type {[string, typeof list][]} */ (this.groupBy === "status"
      ? STATUSES.map((s) => [s, list.filter((a) => a.status === s)])
      : bySpace(list));
    return v_flex().gap(8)
      .child(section(t, `Agents now · ${list.length}`,
        tabs(t, "activity-group", [{ id: "status", label: "By status" }, { id: "space", label: "By space" }], this.groupBy, (id) => { this.groupBy = id; })))
      .when(list.length === 0, (el) => el.child(note(t, "No agent reports its status right now.")))
      .when(counts.length > 0, (el) => el.child(h_flex().gap(6).children(counts.map(([s, n]) => badge(t, `${n} ${s === "blocked" ? "need you" : s}`, statusColor(t, s))))))
      .children(groups.filter(([, items]) => items.length).map(([name, items]) => v_flex().gap(2)
        .child(div().text_size(11.5).text_color(t.dim).pt(4).child(this.groupBy === "status" ? name[0].toUpperCase() + name.slice(1) : name))
        .children(items.map((a) => h_flex().id(`activity-agent-${a.address}`).h(30).px(8).gap(10).items_center().rounded(6)
          .cursor_pointer().hover((s) => s.bg(t.hover)).on_click(() => a.chat ? showProject(a.chat) : run("agent.focus", { terminal: a.address }))
          .child(div().size(8).flex_none().rounded_full().bg(statusColor(t, a.status)))
          .child(programIcon(t, a.program, 14))
          .child(div().flex_1().min_w(0).truncate().child(`${placeName(a.space_name, a.address)} › ${a.tab_name}`))
          .child(div().text_size(12).text_color(t.muted).child(a.status === "blocked" ? "needs you" : a.status))
          .child(div().w(60).flex_none().text_right().text_size(12).text_color(t.dim).child(a.since ? span(now - a.since) : ""))))));
  }

  today(t, now) {
    const start = new Date(now);
    start.setHours(0, 0, 0, 0);
    const rows = durations(this.events, start.getTime(), now).slice(0, 10);
    const longest = Math.max(1, ...rows.map((r) => r.total));
    return v_flex().gap(8)
      .child(section(t, "Today: time by status", ...STATUSES.map((s) => h_flex().gap(4).items_center().text_size(11.5).text_color(t.muted)
        .child(div().size(8).rounded(2).bg(statusColor(t, s))).child(s))))
      .when(rows.length === 0, (el) => el.child(note(t, "Nothing recorded today yet. The sidebar records status changes while Herdr runs.")))
      .children(rows.map((r) => h_flex().h(26).gap(10).items_center()
        .child(div().w("30%").min_w(60).max_w(240).flex_none().truncate().text_size(12).child(`${placeName(r.space, r.agent)} › ${r.tab ?? r.agent}`))
        .child(h_flex().flex_1().min_w(60).h(10).gap(2)
          .child(h_flex().h_full().w(`${(r.total / longest) * 100}%`).gap(2)
            .children(STATUSES.filter((s) => r.ms[s] > 0).map((s) => div().h_full().w(`${(r.ms[s] / r.total) * 100}%`).min_w(2)
              .rounded(3).bg(statusColor(t, s)).id(`today-${r.agent}-${s}`).tooltip(`${s}: ${span(r.ms[s])}`)))))
        .child(div().w(110).flex_none().text_right().text_size(12).text_color(t.muted).child(`${span(r.ms.working)} working`))));
  }

  tokenSection(t) {
    const header = section(t, "Tokens and estimated API cost",
      tabs(t, "activity-range", RANGES, this.range, (id, cx) => { this.range = id; this.reload(cx); }));
    if (this.tokensError) return v_flex().gap(8).child(header).child(note(t, this.tokensError, t.blocked));
    if (!this.tokens) return v_flex().gap(8).child(header).child(h_flex().gap(8).items_center().child(spinner(t)).child(note(t, "Reading transcripts…")));
    const today = dayKey(Date.now());
    const s = summarize(this.tokens.rows, this.tokens.since || this.tokens.rows[0]?.day || today, today);
    const providers = Object.keys(s.providers).sort();
    return v_flex().gap(12).child(header)
      .child(h_flex().gap(12).flex_wrap()
        .child(this.tile(t, "Total", s.total))
        .children(providers.map((p) => this.tile(t, providerName(p), s.providers[p], providerColor(t, p)))))
      .child(this.chart(t, s, providers))
      .when(Boolean(this.tokens.pricing_error), (el) => el.child(note(t, `No cost estimate: ${this.tokens.pricing_error}`, t.blocked)))
      .when(Boolean(this.tokens.machine_errors?.length), (el) => el.child(note(t, `Other machines: ${this.tokens.machine_errors.join("; ")}`, t.blocked)))
      .child(note(t, "Cost is what these tokens would cost at API list prices (LiteLLM's table); plans bill differently. Models without a price count tokens only."))
      .child(h_flex().gap(16).gap_y(18).flex_wrap().items_start()
        .child(this.table(t, "By model", s.models.map((m) => [m.model, providerName(m.provider), m]), "Model"))
        .child(this.table(t, "By project folder", s.projects.map((p) => [p.name, p.path, p]), "Folder")));
  }

  tile(t, label, sum, color) {
    return v_flex().flex_1().min_w(160).p(12).gap(4).rounded(8).border_1().border_color(t.border)
      .child(h_flex().gap(6).items_center()
        .when(Boolean(color), (el) => el.child(div().size(8).rounded(2).bg(color)))
        .child(div().text_size(12).text_color(t.muted).child(label)))
      .child(div().text_size(20).font_semibold().child(money(sum.cost)))
      .child(div().text_size(12).text_color(t.dim).child(`${compact(tokensOf(sum))} tokens · ${compact(sum.turns)} answers`));
  }

  // chart draws a stacked bar per day: cost when any is priced, else tokens.
  chart(t, s, providers) {
    const byCost = s.total.cost > 0;
    const value = (sum) => (sum ? (byCost ? sum.cost : tokensOf(sum)) : 0);
    const max = Math.max(...s.days.map((d) => providers.reduce((n, p) => n + value(d.by[p]), 0)), 0);
    const words = (v) => (byCost ? money(v) : compact(v));
    return v_flex().gap(6)
      .child(h_flex().gap(12).items_center().text_size(11.5).text_color(t.muted)
        .child(div().child(byCost ? "Estimated cost per day" : "Tokens per day"))
        .child(div().flex_1())
        .children(providers.map((p) => h_flex().gap(4).items_center().child(div().size(8).rounded(2).bg(providerColor(t, p))).child(providerName(p)))))
      .child(h_flex().h(CHART_H).gap(2).items_end().border_b(1).border_color(t.border)
        .children(s.days.map((d) => {
          const total = providers.reduce((n, p) => n + value(d.by[p]), 0);
          const tip = [d.day, ...providers.filter((p) => d.by[p]).map((p) => `${providerName(p)}: ${words(value(d.by[p]))}`)].join("\n");
          return v_flex().id(`day-${d.day}`).flex_1().min_w(2).h_full().justify_end().tooltip(total ? tip : `${d.day}: nothing`)
            .hover((st) => st.bg(t.hover))
            .child(v_flex().w_full().h(max ? `${(total / max) * 100}%` : "0%").gap(2)
              .children([...providers].reverse().filter((p) => value(d.by[p]) > 0).map((p, i) => div().w_full()
                .h(`${(value(d.by[p]) / total) * 100}%`).min_h(1).bg(providerColor(t, p)).when(i === 0, (el) => el.rounded_t(3)))));
        })))
      .child(h_flex().text_size(11).text_color(t.dim).justify_between()
        .child(s.days[0]?.day ?? "").child(max ? `max ${words(max)}` : "").child(s.days.at(-1)?.day ?? ""));
  }

  table(t, title, items, column) {
    return v_flex().flex_1().min_w(320).gap(4)
      .child(div().text_size(11.5).text_color(t.dim).child(title))
      .child(h_flex().h(24).gap(8).items_center().text_size(11.5).text_color(t.dim).border_b(1).border_color(t.border)
        .child(div().flex_1().child(column)).child(div().w(70).text_right().child("Tokens")).child(div().w(70).text_right().child("Cost")))
      .when(items.length === 0, (el) => el.child(note(t, "Nothing in this range.")))
      .children(items.map(([name, detail, sum], i) => h_flex().id(`${title}-${i}`).h(26).gap(8).items_center().text_size(12).tooltip(detail || name)
        .child(div().flex_1().min_w(0).truncate().child(name))
        .child(div().w(70).text_right().text_color(t.muted).child(compact(tokensOf(sum))))
        .child(div().w(70).text_right().child(sum.cost > 0 ? money(sum.cost) : "—"))));
  }
}
