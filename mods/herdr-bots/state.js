import { tabName } from "./project.js";

export const tabId = (tab) => tab.conversation ? tab.owner + "/" + tab.conversation : tab.path ?? tab.terminal;

export function choose(tabs, target) {
  const selected = tabId(target);
  const i = tabs.findIndex((tab) => tabId(tab) === selected);
  const next = tabs.slice();
  next[i < 0 ? tabs.length : i] = target;
  return { tabs: next, selected };
}

export function remove(tabs, selected, id) {
  const i = tabs.findIndex((tab) => tabId(tab) === id);
  const next = tabs.filter((tab) => tabId(tab) !== id);
  if (selected === id) selected = next.length ? tabId(next[i] ?? next[i - 1]) : null;
  return { tabs: next, selected };
}

export function live(terminals, address) {
  return terminals.some((t) => t.address === address && t.state === "live");
}

export function terminalOwner(t) {
  return t.labels["herdr.bot"] ?? t.labels["herdr.bot.worker"] ?? t.labels["herdr.bots"];
}

export function matches(terminals, tab, agent = undefined) {
  // Without a space focused() is null, even after agent.focus.
  return Boolean(tab?.owner && (agent === undefined || tab.terminal === agent) && terminals.some(t =>
    t.address === tab.terminal && t.state === "live" && t.created_ms === tab.created && terminalOwner(t) === tab.owner));
}

export function keyAction(command) {
  const match = /^(tab|space)([1-9])$/.exec(command);
  if (match) return [match[1] + ".select", { index: Number(match[2]) }];
  const move = /^(tab|space|agent)(Next|Prev|New)$/.exec(command);
  if (move) return [move[1] + "." + move[2].toLowerCase()];
}

const states = {
  blocked: ["Needs you", "blocked"], error: ["Failed", "blocked"], timeout: ["Timed out", "blocked"],
  delivery_failed: ["Not delivered", "blocked"],
  needs_you: ["Needs you", "blocked"], waiting: ["Waiting", "dim"], planned: ["Planned", "dim"],
  canceled: ["Dropped", "dim"], finished: ["Finished", "dim"],
  not_ready: ["Not ready", "ansi3"], pending: ["Getting started", "ansi3"], ready: ["Ready", "done"],
  working: ["Working", "working"], running: ["Working", "working"], done: ["Done", "done"],
  deferred_limit: ["Starts after reset", "ansi3"], waiting_limit: ["Resumes after reset", "ansi3"],
  applied: ["Updated", "done"], unchanged: ["No changes", "done"],
  failed: ["Failed", "blocked"], conflict: ["Conflicting edits", "blocked"],
  paused: ["Paused", "dim"], idle: ["Idle", "idle"], next: ["Idle", "idle"],
  skipped: ["Skipped", "dim"], queued: ["Queued", "dim"], null: ["Unknown", "dim"],
};
export const label = (code) => states[code][0];
export const color = (t, code) => t[states[code][1]];
export const verdict = review => "Reviewer · " + ({ keep: "Approved", fixed: "Corrected", reverted: "Reverted" })[review.verdict];
export const count = n => String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
export const gone = "No longer available";
export function failure(e, file = "status.json") {
  if (/took longer than .* and was stopped/.test(e.message)) return "Command timed out";
  return e.message.replace(/^`herdr\.(?:read|write)TextFile`: (.*) \(os error \d+\)$/, file + " · $1");
}

const reasons = {
  timeout: "No answer before the deadline.", error: "Agent failed", ambiguous: "Could not match the answer to a single turn",
  paused: "Automations paused", not_ready: "Check setup in Home Chat", missed: "Missed slot", item_closed: "Item closed",
  precheck: "No work", precheck_error: "Precheck failed", descendant: "Own agent", removed: "Automation removed",
  nothing_new: "Nothing new", hook_missing: "Missing answer", exited: "Agent exited", delivery_unknown: "Delivery unconfirmed",
  empty_answer: "Empty answer", stale: "Automation disabled or changed", agent_error: "Agent failed", canceled: "Canceled",
  session_lost: "The agent can’t open its saved session.", withdrawn: "Removed from the queue", added: "Joined the running turn",
  superseded: "A newer message or successful scheduled run took priority",
  "unknown reset": "Unknown limit reset time", expired: "Sign-in expired", signed_out: "Not signed in",
  unauthorized: "Sign-in refused", http: "Plan limits unavailable", format: "Unexpected plan limits response",
  unsupported: "Plan limits unavailable", network: "Could not fetch plan limits", rate_limited: "Too many requests for plan limits",
};
export function explain(reason, note = "", resumeAt = undefined) {
  if (reason === "missed" && resumeAt) return "More than 24 hours since the limit reset";
  if (reason === "rate") return note === "60s" ? "Less than 60 seconds since last run" : "20 runs in one hour";
  if (reason === "limit") return isNaN(Date.parse(note)) ? "Limit reached" : "Limit reached · " + resetTime(note);
  if (Object.hasOwn(reasons, reason)) return reasons[reason];
  return /^[a-z]+(_[a-z]+)+$/.test(reason) ? reason[0].toUpperCase() + reason.slice(1).replaceAll("_", " ") : reason;
}

const pad = n => String(n).padStart(2, "0");
export function monthDay(d) {
  const month = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split(" ")[d.getMonth()];
  return `${month} ${d.getDate()}`;
}
export function stamp(at, now = Date.now()) {
  const d = new Date(at);
  const day = now !== null && d.toDateString() === new Date(now).toDateString() ? "" : monthDay(d) + ", ";
  return `${day}${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
export const resetTime = at => stamp(at, null);
export const waiting = r => r.status === "deferred_limit" || r.status === "waiting_limit";
export const waitDetail = r => r.status === "not_ready" ? r.agentName + " · " + explain(r.status) : resetTime(r.resumeAt);
const waitAt = r => r.resumeAt ? Date.parse(r.resumeAt) : 0;

export function duration({ startedAt, endedAt }) {
  if (!startedAt || !endedAt) return "";
  const s = Math.floor((Date.parse(endedAt) - Date.parse(startedAt)) / 1000);
  return s < 60 ? s + "s" : `${Math.floor(s / 60)}m ${pad(s % 60)}s`;
}

export const available = (at, days, now = Date.now()) => !at || now - Date.parse(at) < days * 86400000;
export const timeout = () => "The background task reached its 30-minute limit.";
export const runTitle = (run) => run?.number ? `Run ${run.number}` : "Run";
export const terminalTitle = (a) => a.item ? `#${a.item} worker` : a.chat ? "Home Chat" : runTitle(a.run);
export const agentNames = { codex: "Codex", claude: "Claude Code", pi: "Pi" };
export const chatStates = {
  checking: "Checking setup", trust: "Needs permission", waiting_login: "Sign in required", unsupported: "Chat unavailable",
  queued: "Queued", paused: "Queue paused", question: "Needs you", stopping: "Stopping", draining: "Finishing",
  waiting_limit: "Usage limit reached", reconciling: "Checking progress", interrupted: "Interrupted",
  error: "Needs attention", stopped: "Daemon stopped",
};
export const chatTitle = c => c.main ? "Home Chat" : c.title || "New chat";
// The saved list knows every chat. What each one does now is only in the daemon's status.
export const liveChats = (all, b) => all.map(c => ({ ...c, state: b.chats.find(x => x.id === c.id)?.state }));
const priority = ["blocked", "error", "not_ready", "pending", "working", "paused", "waiting_limit", "deferred_limit", "next", "idle"];

function summarize(b, now, source) {
  const agents = new Map();
  if (b.chat?.terminal) agents.set(b.chat.terminal, { ...b.chat, chat: true });
  for (const a of b.running ?? []) if (a.terminal) agents.set(a.terminal, { ...agents.get(a.terminal), ...a });
  const active = [...agents.values(), ...b.workers];
  const blocked = active.filter(a => a.status === "blocked"), working = active.find(a => a.status === "working");
  const missing = b.hooks?.missing.length > 0;
  const channel = b.telegram && source.status !== "ok" && (source.status === "conflict" ? "Telegram conflict" : "Telegram connection failed");
  const failed = Boolean(missing || b.error || channel || active.some(a => a.status === "error"));
  // A daemon of an earlier version runs until this mod replaces it.
  const chats = b.chats ?? [], busy = chats.find(c => c.state === "running"), held = chats.find(c => c.state === "paused");
  const job = b.items.find(i => i.status === "working");
  const byId = new Map(b.unready?.map(r => [r.id, r]));
  for (const r of b.waiting) byId.set(r.id, r);
  const waits = [...byId.values()].sort((a, b) => waitAt(a) - waitAt(b));
  const first = waits[0];
  const night = b.tidy.nextAt;
  const next = night && (!b.next || Date.parse(night) < Date.parse(b.next.at)) ? { name: "Tidy-up", at: night } : b.next;
  const state = b.needsYou ? "blocked" : failed ? "error" : !b.ready ? "not_ready" : b.setup === "pending" ? "pending"
    : working || job || busy ? "working" : b.paused || held ? "paused" : first ? first.status : next ? "next" : "idle";
  let info;
  switch (state) {
    case "blocked": {
      const n = b.needsYou - blocked.length;
      const agents = blocked.length > 1 ? `${blocked.length} agents wait for input`
        : blocked.length && (n && !blocked[0].chat && !blocked[0].item ? "1 run" : terminalTitle(blocked[0])) + " waits for input";
      info = [n && `${n} question${n === 1 ? "" : "s"}`, agents].filter(Boolean).join(" · ");
      break;
    }
    case "error": info = missing ? "Missing hook data" : explain(b.error) || channel || "Agent failed"; break;
    case "pending": info = "Finish the introduction in Home Chat"; break;
    case "working": {
      if (!working) { info = job?.title ?? "Working in " + chatTitle(busy); break; }
      const start = working.run?.startedAt ?? working.startedAt;
      info = (working.run?.automationName || working.name || terminalTitle(working)) + (start ? ` · ${Math.floor((now - Date.parse(start)) / 60000)}m` : "");
      break;
    }
    case "not_ready":
    case "deferred_limit":
    case "waiting_limit": info = first?.status === state ? (first.automationName || runTitle(first)) + " · " + waitDetail(first) : explain(state); break;
    case "next": info = `Next · ${next.name} at ${stamp(next.at, now)}`; break;
    case "idle": info = label("ready"); break;
    case "paused": info = held ? "Messages wait in " + chatTitle(held) : explain(state); break;
    default: info = explain(state);
  }
  return { ...b, chats, waiting: waits, active, blocked, missing, failed, state, info };
}

// A folder's chats in spaces are no bot: they have their own list and no panel.
export const owners = s => [...s.bots, ...s.projects ?? []];

export function parseStatus(text, now) {
  let s;
  try { s = JSON.parse(text); } catch (e) { throw new Error(`status.json · ${e.message}`); }
  // The chats command only supplies limit waits.
  if (s.more) for (const b of s.bots) b.unready = b.waiting.filter(r => r.status === "not_ready");
  return summary(s, now);
}

export function summary(s, now) {
  const projects = owners(s).filter(b => b.project);
  const bots = owners(s).filter(b => !b.project).map(b => summarize(b, now, s.daemon.sources.telegram[b.id]))
    .sort((a, b) => priority.indexOf(a.state) - priority.indexOf(b.state));
  const ids = new Set(bots.map(b => b.id));
  const items = s.inbox.items.filter(i => ids.has(i.bot));
  const inbox = items.length === s.inbox.items.length ? s.inbox : { items, unread: s.more ? s.inbox.unread : items.filter(i => !i.read).length };
  const needs = bots.reduce((n, b) => n + b.needsYou, 0);
  const stopped = now - Date.parse(s.daemon.tickAt) > 90000;
  return { ...s, bots, projects, inbox, needs, stopped, failed: stopped || s.daemon.sources.herdr.status === "error" || bots.some(b => b.failed) };
}

// The CLI can finish before the next daemon snapshot.
export function updated(s, item) {
  const bots = s.bots.map(b => {
    if (b.id !== item.bot) return b;
    const items = b.items.map(i => i.n === item.n ? item : i);
    if (!item.closedAt && !items.includes(item)) items.unshift(item);
    return { ...b, items, needsYou: b.blocked.length + (b.questions ?? 0) + items.filter(i => i.ask).length };
  });
  return summary({ ...s, bots }, Date.now());
}

export function notices(s, seen) {
  const old = new Set(seen), keys = [], fresh = [];
  function add(key, title, body, level) {
    keys.push(key);
    if (!old.has(key)) fresh.push({ key, title, body, level });
  }
  const names = new Map(s.bots.map(b => [b.id, b.name]));
  for (const b of owners(s)) for (const id of b.questionChats ?? [])
    add(`chat_${b.id}_${id}`, b.name + " · Needs you", "Open chat to answer", "error");
  for (const b of s.bots) for (const a of b.blocked)
    add(`blocked_${b.id}_${a.terminal}`, b.name + " · Needs you", terminalTitle(a) + " waits for input", "error");
  for (const b of s.bots) for (const { n, ask } of b.items) if (ask)
    add(`item_${b.id}_${n}_${ask.askedAt.replace(/\D/g, "")}`, b.name + " · Needs you", `#${n} · ${ask.question}`, "error");
  let unread = 0;
  for (const i of s.inbox.items) {
    const key = `inbox_${i.bot}_${i.id}`;
    const error = i.kind === "error" || i.kind === "delivery_failed";
    if (!i.read) {
      unread++;
      if (i.kind === "result" || error)
        add(key, names.get(i.bot) + " · " + i.title, error ? explain(i.preview) : i.preview, error ? "error" : "success");
    }
    old.delete(key);
  }
  // Unread cards can return after a read failure or when a newer card is read.
  if (s.daemon?.inboxError || unread < s.inbox.unread) for (const key of old)
    if (key.startsWith("inbox_") && names.has(key.split("_")[1])) keys.push(key);
  return { keys, fresh };
}

const chatStatus = (asking, chat) => asking ? "blocked" : chat?.state === "running" ? "working" : null;

// Keep only the metadata needed to show and reopen active or pinned chats.
export function projectActivity(snapshot, previous, now, pins = new Set()) {
  const active = {};
  for (const p of snapshot?.projects ?? []) {
    const asking = new Set(p.questionChats);
    for (const c of p.chats) {
      const status = snapshot.stopped ? null : chatStatus(asking.has(c.id), c);
      if (!status && !pins.has(c.id)) continue;
      const old = previous[c.id];
      active[c.id] = { owner: p.id, folder: p.project, agent: c.agent, title: tabName(c.title), status,
        since: !status ? null : old?.status === status ? old.since : now };
    }
  }
  return active;
}

/**
 * What the tabs of chats show about them. A turn that ended unseen stays "done"
 * until its tab shows.
 * @param {Record<string, any>} entries KEYS.botsProjects
 * @param {Set<string>} seen conversations in sight
 */
export function tabStates(entries, projects, seen) {
  const asking = new Set(projects.flatMap(p => p.questionChats ?? []));
  const chats = new Map(projects.flatMap(p => p.chats).map(c => [c.id, c]));
  return Object.fromEntries(Object.entries(entries).map(([pane, e]) => {
    const c = chats.get(e.conversation), was = e.status ?? null;
    const status = chatStatus(asking.has(e.conversation), c) ?? (was && c && !seen.has(e.conversation) ? "done" : null);
    return [pane, { ...e, agent: c?.agent || e.agent, status }];
  }));
}

export function questionTarget(name) {
  const key = /^item_([^_]+)_(\d+)_/.exec(name);
  if (key) return { page: "item", bot: key[1], n: Number(key[2]) };
}

export function sections(items) {
  const groups = { needs_you: [], working: [], waiting: [], planned: [], finished: [] };
  for (const i of items) groups[i.status === "done" || i.status === "canceled" ? "finished" : i.status].push(i);
  return groups;
}

export function portion(all, index = 0, size = 20) {
  const pages = Math.ceil(all.length / size);
  index = Math.min(index, Math.max(0, pages - 1));
  return { items: all.slice(index * size, (index + 1) * size), index, pages };
}

export function page(rows, { filter, unread, index }) {
  const all = rows.filter(i => (!filter || i.bot === filter) && (!unread || !i.read)).sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  const visible = portion(all, index);
  return { ...visible, unread: visible.items.filter(i => !i.read).map(i => i.id) };
}

export function quote(text, body) {
  const excerpt = Array.from(body.replaceAll("<<<", "＜＜＜").replaceAll(">>>", "＞＞＞")).slice(0, 4087).join("");
  return `${text}\n<<<\n${excerpt}\n>>>`;
}

export const KEYS = { botsView: "bots.view", botsSeen: "bots.seen", botsTick: "bots.tick" };
