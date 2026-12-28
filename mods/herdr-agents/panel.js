// The sidebar's Limits block under Agents shows every window of each enabled
// provider. The narrow rail summarizes the session and week. The block asks
// for limits on schedule and keeps the activity log because it is always in the layout.
import { div } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import * as fs from "fs/promises";
import { appHome, layout, nextCommand, openOverlay, run, shared, window } from "herdr";
import { ActivityLog, expired, serial } from "./activity.js";
import { settingsDialog } from "./catalog.js";
import { fetchLimits, fetchMachineLimits, reachable } from "./cli.js";
import { openActivity } from "./nav.js";
import { allAgents } from "./project-agents.js";
import { FOUND, LIMITS, MACHINE_LIMITS, SETTINGS, byGroup, enabledProviders, hasPlanLimits, machineExtras, machineProviders, MACHINE_STALE_INTERVALS, percent, shownHere, problem, railLevel, railText, resetAt, savedClaude, usageSettings } from "./usage.js";
import { levelColor, meter, programIcon, windowLine } from "./widgets.js";

export const LOG_DIR = () => `${appHome()}/data/herdr-agents/activity`;
const ROW = 22;
const PAD = 8;

function findNode(node, id) {
  if (!node || typeof node !== "object") return null;
  if (node.id === id) return node;
  for (const child of node.children ?? []) {
    const found = findNode(child, id);
    if (found) return found;
  }
  return null;
}

// Recorder writes the ActivityLog to a file per day, every 5 seconds while
// something changed, and once more when the block goes or Herdr quits.
export class Recorder {
  constructor(cx) {
    this.log = new ActivityLog(Date.now());
    // Flushes run one after another: a later snapshot never loses to an earlier one.
    this.flush = serial(() => this.write());
    cx.spawn(async (cx) => {
      await fs.mkdir(LOG_DIR(), { recursive: true });
      for (const name of expired(await fs.readdir(LOG_DIR()), this.log.day)) await fs.unlink(`${LOG_DIR()}/${name}`);
      const path = `${LOG_DIR()}/${this.log.day}.jsonl`;
      this.log.load((await fs.exists(path)) ? await fs.readFile(path, "utf8") : "");
      cx.notify();
    });
    cx.timer.every(5000, (cx) => { cx.spawn(async () => this.flush()); });
  }

  observe(list) {
    this.log.observe(list, Date.now());
  }

  async write() {
    for (const write of this.log.writes()) {
      try {
        await fs.writeFile(`${LOG_DIR()}/${write.day}.jsonl`, write.text);
      } catch (e) {
        this.log.failed(write);
        console.log(`herdr-agents: cannot write the activity log: ${e?.message ?? e}`);
      }
    }
  }

  async close() {
    this.log.stop(Date.now());
    await this.flush();
  }
}

export class UsagePanel {
  constructor(options, cx, live) {
    this.block = options?.block ?? "agent-usage";
    this.height = null;
    if (!live) return;
    this.recorder = new Recorder(cx);
    // Ask the providers whose time has come (every DEFAULT_INTERVAL minutes by
    // default, longer after a refusal, kept across restarts), and only while
    // the window shows. fetchLimits does nothing when none is due.
    const tick = (cx) => {
      if (window()?.visible) {
        cx.spawn(async () => fetchLimits());
        cx.spawn(async () => fetchMachineLimits());
      }
    };
    tick(cx);
    cx.timer.every(15_000, (cx) => tick(cx));
    // The palette's "Agent activity" and "Agent sessions" run herdr-agents.activity and .sessions: this block is always shown to take them.
    cx.spawn(async () => {
      for (;;) {
        const name = await nextCommand();
        if (name === "activity" || name === "sessions") openActivity(name);
      }
    });
  }

  // closeView writes what the view still holds when its block goes or Herdr quits.
  async closeView() {
    await this.recorder?.close();
  }

  // fit sizes the block to its rows once, when their number changes.
  fit(rows) {
    const height = Math.max(1, rows) * ROW + PAD * 2;
    if (height === this.height) return;
    this.height = height;
    if (findNode(layout(), this.block)) run("layout.resize", { id: this.block, px: height });
  }

  render(t) {
    this.recorder?.observe(allAgents());
    const found = /** @type {any} */ (shared(FOUND));
    const settings = usageSettings(shared(SETTINGS), found);
    const limits = /** @type {any} */ (shared(LIMITS));
    // Another machine's account shows once, named with its machine (machineExtras).
    const shownThere = found ? machineExtras(limits?.reports, /** @type {any} */ (shared(MACHINE_LIMITS)) ?? {}, reachable(), machineProviders(shared(SETTINGS), found),
      Date.now() - MACHINE_STALE_INTERVALS * settings.interval * 60_000) : [];
    const elsewhere = shownThere.map(({ report }) => report.provider);
    const local = enabledProviders(settings)
      .map((key) => ({ provider: found?.providers.find((p) => p.key === key), report: limits?.reports?.find((r) => r.provider === key) }))
      .filter(({ report }) => shownHere(report, elsewhere));
    const extras = shownThere
      .map(({ machine, report }) => {
        const p = found.providers.find((x) => x.key === report.provider) ?? { key: report.provider, name: report.provider };
        return { provider: { ...p, key: `${p.key}@${machine}`, name: `${p.name} · ${machine}` }, report };
      });
    const shown = [...local, ...extras];
    const narrow = (findNode(layout(), "sidebar")?.size?.px ?? 268) < 160;
    const now = Date.now();
    const rows = narrow ? this.railRows(t, shown) : !found ? [this.noteRow(t, "Looking for agents…")]
      : shown.length === 0 ? [this.offRow(t, found, enabledProviders(settings).length > 0)]
      : shown.flatMap(({ provider, report }) => this.providerRows(t, provider, report, limits, now));
    this.fit(rows.length);
    return v_flex().id("agent-usage").size_full().px(narrow ? 0 : 16).py(PAD).border_t(1).border_color(t.border)
      .text_size(11.5).text_color(t.muted).children(rows);
  }

  noteRow(t, text) {
    return h_flex().id("agent-usage-note").h(ROW).items_center().text_color(t.dim).child(text);
  }

  // offRow: no agent's limits are shown. The agents on have no plan with
  // limits, none is signed in, or the person turned them off.
  offRow(t, found, anyOn) {
    const off = !anyOn && found.providers.some((p) => p.signed_in);
    const text = found.error ? "Could not find agents" : off ? "Limits off" : "No agent with plan limits";
    return h_flex().id("agent-usage-off").h(ROW).items_center().cursor_pointer().hover((s) => s.text_color(t.foreground))
      .when(Boolean(found.error), (el) => el.text_color(t.blocked).tooltip(found.error))
      .on_click(() => openOverlay(settingsDialog("usage")))
      .child(text);
  }

  // row is a clickable line that opens the Activity tab.
  row(t, id, tip) {
    return h_flex().id(id).h(ROW).gap(8).items_center().rounded(5).cursor_pointer()
      .hover((s) => s.text_color(t.foreground)).tooltip(tip)
      .on_click(() => openActivity());
  }

  // Every window gets a row in tooltip order. The icon leads the first row.
  providerRows(t, provider, report, limits, now) {
    const icon = programIcon(t, provider, 13);
    const issue = report ? problem(report) : null;
    const windows = byGroup(report?.windows);
    const tip = windows.length ? [`${provider.name}${report.plan ? ` (${report.plan})` : ""}`, ...windows.map((w) => windowLine(w, now)), ...(issue ? [issue] : [])].join("\n")
      : `${provider.name}\n${issue ?? limits?.error ?? "Checking…"}`;
    const id = `agent-usage-${provider.key}`;
    if (!windows.length) {
      return [this.row(t, id, tip).child(icon)
        .child(div().flex_1().truncate().text_color(issue || limits?.error ? t.blocked : t.dim).child(issue ?? (limits?.error ? "Could not read limits" : "Checking…")))];
    }
    return windows.map((w, i) => this.windowRow(t, `${id}-${i}`, tip, w, now, i === 0 ? icon : div().w(13).flex_none(), i === 0 && savedClaude(report)));
  }

  // windowRow is one window: name, meter, percent and when it starts over.
  windowRow(t, id, tip, w, now, lead, saved) {
    return this.row(t, id, tip).gap(6)
      .child(lead)
      .child(div().w(52).flex_none().truncate().child(saved ? `* ${w.name}` : w.name))
      .child(div().flex_1().min_w(20).child(meter(t, w, 200, 4).w_full()))
      .child(div().w(30).flex_none().text_right().text_color(t.foreground).child(percent(w.used_percent)))
      .child(div().w(62).flex_none().text_right().truncate().text_color(t.dim).child(w.resets_at ? resetAt(w.resets_at, now) : ""));
  }

  // railRows show each provider on the narrow rail as "13·8", colored by its closest limit.
  railRows(t, shown) {
    return shown.map(({ provider, report }) => h_flex().id(`agent-usage-rail-${provider.key}`).h(ROW).gap(4).items_center().justify_center()
      .tooltip(report?.windows?.length ? [...report.windows.map((w) => `${w.name} ${percent(w.used_percent)}`), ...(savedClaude(report) ? [problem(report)] : [])].join("\n") : provider.name)
      .child(programIcon(t, provider, 11))
      .child(div().text_size(10).text_color(report?.windows?.length ? levelColor(t, railLevel(report)) : t.dim).child(railText(report))));
  }
}
