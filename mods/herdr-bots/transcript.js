import { Buffer } from "buffer";
import { explain, resetTime, stamp } from "./state.js";

const bytes = text => Buffer.from(text).length;

export function decode(entries) {
  const events = [];
  let parts = [], offset = 0, pos;
  for (const e of entries) {
    if (e.event && !parts.length) {
      events.push({ ...e.event, pos: e.pos, filesUnavailable: e.filesUnavailable });
      continue;
    }
    if (e.part !== parts.length + 1 || (e.offset ?? 0) !== offset) throw new Error("Missing part of a message");
    if (!parts.length) pos = e.pos;
    parts.push(e.fragment);
    offset += bytes(e.fragment);
    if (e.last) {
      events.push({ ...JSON.parse(parts.join("")), pos, filesUnavailable: e.filesUnavailable });
      parts = [];
      offset = 0;
    }
  }
  if (parts.length) throw new Error("Incomplete message");
  return events;
}

// Finish a split event even when a backwards page starts in the middle of it.
export async function readPage(load, through, before, after) {
  let page = await load(through, before, after);
  const entries = [...page.events];
  through = page.through;
  let truncated = page.historyTruncated;
  if (after) {
    while (page.hasMore) {
      page = await load(through, null, page.next);
      entries.push(...page.events);
      truncated ||= page.historyTruncated;
    }
  } else {
    while (page.hasOlder && entries[0]?.part > 1) {
      page = await load(through, page.first);
      entries.unshift(...page.events);
      truncated ||= page.historyTruncated;
    }
  }
  return { events: decode(entries), through, first: entries[0]?.pos ?? through, older: page.hasOlder, truncated };
}

export const attempt = e => e.run + "/" + e.attempt;
export const questionKey = e => attempt(e) + "/" + e.questionId;

function sourceTitle(e) {
  const item = e.item ? " · #" + e.item : "";
  if (e.author === "owner") {
    if (e.via === "telegram") return "Telegram" + item;
    return item && "Item" + item;
  }
  if (e.author === "worker") return "Worker report" + item;
  if (e.author === "job" && !e.automationName) return "Bot task" + item;
  const kind = e.author === "schedule" ? "Scheduled" : e.author === "event" ? "Event" : "Run now";
  return [kind, e.automationName, e.at && stamp(e.at)].filter(Boolean).join(" · ");
}

// Adapters name calls alike: commandExecution, fileChange and webSearch, the rest as the agent does.
const categories = { commandExecution: "command", fileChange: "file", webSearch: "web", Read: "read", imageView: "read",
  Grep: "search", Glob: "search", LS: "search", Skill: "skill", Agent: "agent", Task: "agent", collabAgentToolCall: "agent" };
const category = e => e.kind === "command" ? "command" : categories[e.name] ?? "tool";
const sentences = {
  command: ["Ran", "Running", "command"], file: ["Edited", "Editing", "file"], web: ["Searched the web", "Searching the web", "time"],
  read: ["Read", "Reading", "file"], search: ["Searched", "Searching", "time"], skill: ["Used", "Using", "skill"],
  agent: ["Ran", "Running", "agent"], tool: ["Used", "Using", "tool"],
};

function step(e, previous) {
  const s = previous ? { ...previous, ...e, pos: previous.pos } : { ...e };
  s.type = category(s);
  s.command = s.type === "command";
  s.failed = Boolean(s.error) || ["failed", "error", "interrupted"].includes(s.status);
  s.running = s.event === "tool_started";
  s.title = undefined;
  return s;
}

// Collapsed groups need counts only. Parse the command when its title is shown.
export function stepTitle(e) {
  if (e.title !== undefined) return e.title;
  const [past, live] = sentences[e.type];
  const verb = e.status === "interrupted" ? "Interrupted" : e.failed ? "Failed" : e.running ? live : past;
  const name = e.type === "tool" ? e.name : e.type === "skill" || e.type === "agent" ? e.type : "";
  const text = e.input || (e.command ? "command" : e.files?.join(", ") || "");
  const shell = e.command && /^(?:\/[^\s]+\/)?(?:ba|z)?sh -l?c '([^']*(?:(?:'"'"'|'\\'')[^']*)*)'$/.exec(text);
  const line = (shell?.[1] || text).split("\n", 1)[0];
  e.title = [verb, name, shell ? line.replace(/'"'"'|'\\''/g, "'") : line].filter(Boolean).join(" ");
  return e.title;
}

// One line stands for the whole run of calls, in the order the kinds first appeared.
export function summary(steps) {
  if (steps.length === 1) return stepTitle(steps[0]);
  const live = steps.at(-1).running, counts = new Map();
  for (const s of steps) {
    const seen = counts.get(s.type) ?? new Set();
    for (const key of s.type === "file" && s.files?.length ? s.files : [s]) seen.add(key);
    counts.set(s.type, seen);
  }
  const parts = [...counts].map(([type, seen], i) => {
    const [past, present, noun] = sentences[type], n = seen.size;
    const verb = live ? present : past;
    return (i ? verb[0].toLowerCase() + verb.slice(1) : verb) + ` ${n} ${noun}${n === 1 ? "" : "s"}`;
  });
  return parts.length < 3 ? parts.join(" and ") : parts.slice(0, -1).join(", ") + ", and " + parts.at(-1);
}

export function elapsed(ms) {
  const s = Math.max(0, Math.floor(ms / 1000)), m = Math.floor(s / 60);
  return s < 60 ? s + "s" : m < 60 ? `${m}m ${s % 60}s` : `${Math.floor(m / 60)}h ${m % 60}m`;
}

// The turn's line: a running clock, then how long it took and how it ended.
export function turnTitle(turn, now = Date.now()) {
  const from = Date.parse(turn.at), time = isNaN(from) ? "" : elapsed((turn.live ? now : Date.parse(turn.endedAt)) - from);
  if (turn.live) return time ? "Working for " + time : "Working…";
  const verb = { done: "Worked", canceled: "Interrupted", error: "Failed", timeout: "Failed", waiting_limit: "Interrupted" }[turn.status] ?? "Worked";
  return !time || !turn.endedAt ? verb : verb + (verb === "Worked" ? " for " : " after ") + time;
}

function outcome(e) {
  if (e.reason === "session_lost") return explain(e.reason);
  if (e.reconcile || e.reason === "interrupted" || e.reason === "delivery_unknown" || e.status === "interrupted")
    return "Turn interrupted. Check completed actions before continuing.";
  if (e.status === "waiting_limit") return "Usage limit reached" + (e.resetAt ? " · Resets " + resetTime(e.resetAt) : "");
  if (e.status === "canceled") return "Stopped";
  if (e.status === "timeout") return "The turn timed out.";
  if (e.status === "error") return explain(e.reason || "Agent failed");
}

const open = ["running", "question", "stopping", "reconciling"];

// An idle chat passes a new message through its queue for a moment. The owner's own
// stays in the feed then, so it does not leave for the queue and come back.
export const waitsBehind = (snapshot, id) => snapshot.state !== "queued" && !!snapshot.queue?.some(q => q.messageId === id);

function newTurn(e) {
  return { event: "turn", key: "turn/" + attempt(e), pos: e.pos, run: e.run, attempt: e.attempt, at: e.at, details: [] };
}

function groupSteps(items) {
  const details = [];
  for (const e of items) {
    const group = details.at(-1);
    if (e.event !== "tool_started" && e.event !== "tool_finished") details.push(e);
    else if (group?.steps) group.steps.push(e);
    else details.push({ pos: e.pos, steps: [e] });
  }
  return details;
}

// Each conversation owns an append-only journal. Loading an earlier page starts a new one.
export function transcript(events) {
  const rows = [], turns = new Map(), tools = new Map(), questions = new Map(), texts = new Map(), last = new Map();
  const messages = new Set(), finished = new Set(), introductions = new Set();
  let first = false, moved, count = 0, previousSnapshot, visible;
  function push(row) {
    rows.push(row);
    return row;
  }
  function turn(e) {
    const key = attempt(e);
    let row = turns.get(key);
    if (!row) {
      row = push(newTurn(e));
      turns.set(key, row);
    }
    return row;
  }
  function add(e, overlay = null) {
    const key = attempt(e), item = key + "/" + e.itemId;
    switch (e.event) {
      case "conversation_created": first = true; break;
      case "segment_started":
        if (!first) moved = push({ ...e, event: "switch" });
        first = false;
        break;
      case "message":
        messages.add(e.messageId);
        if (e.kind === "start") introductions.add(key);
        else push({ ...e, sourceTitle: sourceTitle(e) });
        break;
      case "message_added":
        messages.add(e.messageId);
        push({ ...e, event: "message", run: e.added });
        break;
      case "accepted":
        turn(e).at = e.at;
        if (e.handoff && moved) moved.handoff = e.handoff;
        moved = null;
        break;
      case "text": {
        const details = (overlay ?? turn(e)).details;
        const index = texts.get(item) ?? details.length;
        const text = details[index] ? { ...details[index] } : { ...e, text: "", offset: e.offset ?? 0 };
        const start = e.offset ?? 0;
        if (start < text.offset) {
          // A snapshot can repeat a suffix already committed to the journal.
          let end = text.text.length;
          for (let remaining = text.offset - start; remaining > 0 && end; ) {
            const code = text.text.charCodeAt(--end);
            if (code >= 0xdc00 && code <= 0xdfff) { end--; remaining -= 4; }
            else remaining -= code < 128 ? 1 : code < 2048 ? 2 : 3;
          }
          text.text = text.text.slice(0, end);
        }
        if (start > text.offset) text.text += " … ";
        text.text += e.text;
        text.offset = start + bytes(e.text);
        text.partial = !!e.partial;
        details[index] = text;
        if (!overlay) {
          texts.set(item, index);
          if (e.phase !== "commentary") last.set(key, index);
        }
        break;
      }
      case "tool_started":
      case "tool_finished": {
        const details = (overlay ?? turn(e)).details;
        const index = tools.get(item) ?? details.length, previous = details[index];
        if (previous?.event !== "tool_finished") details[index] = step(e, previous);
        if (!overlay) tools.set(item, index);
        break;
      }
      case "compacted":
        turn(e).details.push({ ...e, event: "note", text: "Context compacted" });
        break;
      case "question":
        turn(e);
        questions.set(questionKey(e), e);
        break;
      case "question_answered":
      case "question_closed": {
        const q = questions.get(questionKey(e));
        if (q?.event === "question_answered") break;
        // The closing event has no fields of its own.
        const closed = e.event === "question_closed", fields = e.fields ?? q?.fields ?? [{}];
        push({ ...e, event: "note", text: fields.map((f, i) => {
          const asked = q?.fields?.[i] ?? f;
          return (asked.question || asked.header || "Question") + " · " + (closed ? "Closed" : f.secret ? "••••" : f.answers?.join(", ") || "Answered");
        }).join("\n") });
        questions.set(questionKey(e), e);
        break;
      }
      case "final": {
        finished.add(key);
        const row = turns.get(key), index = e.itemId ? texts.get(item) : last.get(key);
        const text = row?.details[index];
        if (text && (e.text || e.silent || e.partial)) row.details.splice(index, 1);
        if (row) Object.assign(row, { endedAt: e.at, status: e.status, details: groupSteps(row.details) });
        // An interrupted reply stays readable without opening the turn.
        if (text && e.partial && !e.text) push({ ...text, partial: true });
        if ((e.text || e.files?.length) && !e.silent) push(e);
        const label = outcome(e);
        if (label) push({ ...e, event: "note", pos: e.pos + "/end", text: label, error: e.status !== "canceled" || e.reason === "interrupted" });
        else if (e.silent) push({ ...e, event: "note", text: "Nothing to report" });
        break;
      }
      case "warning": {
        const note = { ...e, event: "note", text: explain(e.reason || e.text), error: true };
        if (e.run) turn(e).details.push(note);
        else push(note);
      }
    }
  }
  function project(snapshot) {
    const { run, attempt: n, tail, tools: live } = snapshot, current = attempt(snapshot);
    const result = rows.slice();
    // Live tools and text can change or disappear before they reach the journal.
    if (run && !finished.has(current) && open.includes(snapshot.state)) {
      const base = turns.get(current);
      const row = base ? { ...base, details: base.details.slice() } : newTurn({ run, attempt: n, pos: "live" });
      row.live = true;
      for (const e of live ?? []) add({ run, attempt: n, event: "tool_started", pos: e.itemId, ...e }, row);
      if (tail?.text) add({ run, attempt: n, event: "text", pos: tail.itemId, partial: true, ...tail }, row);
      result[base ? result.indexOf(base) : result.length] = row;
    }
    // A turn without a clock or work of its own adds nothing.
    return result.filter(r => r.event !== "turn" || r.live || r.details.length ||
      r.endedAt && !isNaN(Date.parse(r.at)) && !introductions.has(attempt(r)))
      .map(r => r.event === "turn" && !finished.has(attempt(r)) ? { ...r, details: groupSteps(r.details) } : r);
  }

  function read(snapshot, pending) {
    if (count < events.length || snapshot !== previousSnapshot) {
      while (count < events.length) {
        add(events[count]);
        count++;
      }
      visible = project(snapshot);
      previousSnapshot = snapshot;
    }
    if (!pending.size) return visible;
    const result = visible.slice();
    for (const e of pending.values()) {
      if (messages.has(e.messageId) || waitsBehind(snapshot, e.messageId)) continue;
      result.push({ ...e, event: "message", pos: e.messageId, author: "owner", sending: true });
    }
    return result;
  }
  return { events, read };
}
