import { available, explain, label, stamp, waiting } from "./state.js";

export const nameError = name => name.trim() ? "" : "Enter a name.";
export const slugError = slug => !slug ? "Enter a folder name in Latin letters, e.g. petrovich."
  : /^[a-z0-9][a-z0-9-]{0,19}$/.test(slug) ? ""
  : "Use 1–20 lowercase letters (a–z), digits or hyphens. Start with a letter or digit.";

export function profileArgs({ agent, model = "", effort = "" }, prefix = "-") {
  return [prefix + "agent", agent, prefix + "model", model, prefix + "effort", effort];
}

export function removal(b, rule = null) {
  if (rule) return { title: `Delete “${rule.name}”?`, text: "Past runs will stay in the history.",
    args: ["automations rm", "-bot", b.id, rule.id], rule: rule.id };
  return { title: `Delete ${b.name}?`, bot: b.id, args: ["rm", "-bot", b.id, "-yes"],
    text: `Stop this bot’s terminals, prechecks and tidy-up tasks. Move its home folder (${b.slug}) to the Trash. ` +
      "Permanently delete its private state, journal, file history, tidy and scratch folders, items, runs and attachments, " +
      "Inbox messages and read marks, cursors and token." };
}

const days = "Sundays Mondays Tuesdays Wednesdays Thursdays Fridays Saturdays".split(" ");
const events = { "herdr.agent_done": "finishes", "herdr.agent_blocked": "waits for input", "herdr.agent_error": "fails" };

const pad = n => String(n).padStart(2, "0");

// The editor offers the same presets as Orca. Anything else stays a cron expression.
export function parseSchedule(spec = "") {
  const text = spec.trim(), plan = { preset: "custom", time: "09:00", minute: "00", day: "1", cron: "" };
  if (!text) return { ...plan, preset: "weekdays" };
  if (text === "hourly") return { ...plan, preset: "hourly" };
  const cron = /^(\d{1,2})\s+(\*|\d{1,2})\s+\*\s+\*\s+(\*|1-5|[0-7])$/.exec(text);
  if (cron) {
    const [, m, h, day] = cron;
    if (h === "*") return day === "*" ? { ...plan, preset: "hourly", minute: pad(m) } : { ...plan, cron: text };
    return { ...plan, preset: day === "*" ? "daily" : day === "1-5" ? "weekdays" : "weekly", time: pad(h) + ":" + pad(m), day: /^\d$/.test(day) ? String(Number(day) % 7) : "1" };
  }
  const [name, value, time] = text.split("@");
  if (name === "daily" || name === "weekdays") return { ...plan, preset: name, time: value };
  if (name === "weekly") return { ...plan, preset: name, day: String(Number(value) % 7), time };
  return { ...plan, cron: text };
}

export function scheduleSpec({ preset, time, minute, day, cron }) {
  if (preset === "custom") return cron.trim().replace(/\s+/g, " ");
  if (preset === "hourly") return /^0{1,2}$/.test(minute.trim()) ? "hourly" : `${minute.trim().replace(/^0(\d)$/, "$1")} * * * *`;
  const at = time.trim().replace(/^(\d):/, "0$1:");
  return preset === "weekly" ? `weekly@${day}@${at}` : `${preset}@${at}`;
}

export const dayName = day => days[Number(day) % 7];

function scheduleText(spec) {
  const text = spec.trim();
  const minute = /^(\d{1,2})\s+\*\s+\*\s+\*\s+\*$/.exec(text);
  if (minute && Number(minute[1])) return "Hourly at :" + pad(minute[1]);
  if (text === "hourly" || /^0+\s+\*\s+\*\s+\*\s+\*$/.test(text)) return "Hourly";
  const cron = /^(\d+)\s+(\d+)\s+\*\s+\*\s+(\*|1-5|[0-7])$/.exec(text);
  if (cron) {
    const [, m, h, day] = cron;
    const name = day === "*" ? "daily" : day === "1-5" ? "weekdays" : "weekly@" + day;
    return scheduleText(`${name}@${h.padStart(2, "0")}:${m.padStart(2, "0")}`);
  }
  const [name, value, time] = text.split("@");
  if (name === "weekly") return days[Number(value) % 7] + " at " + time;
  if (name === "weekdays" || name === "daily") return (name === "daily" ? "Daily" : "Weekdays") + " at " + value;
  return spec;
}

/** @param {{ schedule?: string, on?: any[], once?: boolean, by?: string, pr?: string }} trigger */
export function condition({ schedule, on, once, by, pr }, specs = []) {
  if (schedule) return scheduleText(schedule);
  const filters = on?.map(({ event, app, project }) => {
    const agent = specs.find(s => s.app === app)?.name || app || "an agent";
    return agent + " " + events[event] + (project ? " in " + project : "");
  });
  const when = filters ? "When " + filters.join(" or ") : "";
  return [once && "Once", pr && "PR " + pr, when, by && "by " + stamp(by)].filter(Boolean).join(" · ");
}

export const active = run => run.status === "running" || run.status === "queued" || waiting(run);
// A run started before the history window can finish this week after a reset.
const recent = (r, at, now) => active(r) || available(r.resumeAt ? r.endedAt : at, 7, now);

export function history(rows, runs, id, now = Date.now()) {
  return rows.map(r => {
    if (!r.lastAt) return { ...r, at: r.createdAt };
    const last = runs.find(x => x.automation === id && x.source !== "job" && x.reason === r.reason && x.endedAt === r.lastAt);
    return { ...last, ...r, at: r.lastAt };
  })
    .filter(r => recent(r, r.at, now)).sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
}

export function rulesFor(rules, runs, now = Date.now()) {
  const byId = new Map(rules.map(r => [r.id, { ...r }]));
  for (const run of runs) {
    const id = run.automation;
    if (!id) continue;
    if (!byId.has(id)) {
      const at = run.status === "skipped" && run.source !== "job" ? run.endedAt : run.createdAt;
      if (!recent(run, at, now)) continue;
      byId.set(id, { id, name: run.automationName, removed: true });
    }
    const rule = byId.get(id);
    if (!rule.latest || Date.parse(rule.latest.createdAt) < Date.parse(run.createdAt)) rule.latest = run;
  }
  return [...byId.values()];
}

export function precheck(r) {
  const p = r.precheck;
  const check = p?.timedOut ? "Precheck timed out" : p?.code != null ? "Precheck exit " + p.code : "";
  const result = waiting(r) ? ""
    : r.reason ? explain(r.reason, r.limitNote, r.resumeAt) : r.status === "running" ? "Started run" : label(r.status);
  return [check, p?.output, result].filter(Boolean).join(" · ");
}
