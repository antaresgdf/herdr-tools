import { explain, resetTime, stamp } from "./state.js";

const bytes = text => encodeURIComponent(text).replace(/%../g, ".").length;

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

function step(e) {
  const type = category(e), command = type === "command";
  const failed = Boolean(e.error) || ["failed", "error", "interrupted"].includes(e.status);
  const shell = command && /^(?:\/[^\s]+\/)?(?:ba|z)?sh -l?c '((?:[^']|'"'"'|'\\'')*)'$/.exec(e.input);
  const text = command ? shell?.[1].replace(/'"'"'|'\\''/g, "'") || e.input : e.input || e.files?.join(", ");
  const [past, live] = sentences[type], running = e.event === "tool_started";
  const verb = e.status === "interrupted" ? "Interrupted" : failed ? "Failed" : running ? live : past;
  const name = type === "tool" ? e.name : type === "skill" || type === "agent" ? type : "";
  return { ...e, type, command, failed, running, title: [verb, name, (text || (command ? "command" : "")).split("\n")[0]].filter(Boolean).join(" ") };
}

// One line stands for the whole run of calls, in the order the kinds first appeared.
export function summary(steps) {
  if (steps.length === 1) return steps[0].title;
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

// Journal rows have stable positions. A live item overlays only its own attempt.
// What the agent did goes into its turn, what it says to the owner stays in the feed.
export function transcript(events, snapshot, pending) {
  const rows = [], turns = new Map(), tools = new Map(), questions = new Map(), texts = new Map(), last = new Map();
  const messages = new Set(), finished = new Set(), introductions = new Set();
  let first = false, moved;
  function push(row) {
    rows.push(row);
    return row;
  }
  function turn(e) {
    const key = attempt(e);
    let row = turns.get(key);
    if (!row) {
      row = push({ event: "turn", key: "turn/" + key, pos: e.pos, run: e.run, attempt: e.attempt, at: e.at, details: [] });
      turns.set(key, row);
    }
    return row;
  }
  function detail(e, row) {
    turn(e).details.push(row);
    return row;
  }
  function add(e) {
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
        let text = texts.get(item);
        if (!text) {
          text = detail(e, { ...e, text: "", offset: e.offset ?? 0 });
          texts.set(item, text);
        }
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
        if (e.phase !== "commentary") last.set(key, text);
        break;
      }
      case "tool_started":
      case "tool_finished": {
        const previous = tools.get(item);
        if (previous) {
          if (previous.event !== "tool_finished") Object.assign(previous, step({ ...previous, ...e, pos: previous.pos }));
        } else tools.set(item, detail(e, step(e)));
        break;
      }
      case "compacted":
        detail(e, { ...e, event: "note", text: "Context compacted" });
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
        const text = e.itemId ? texts.get(item) : last.get(key), row = turns.get(key);
        if (row) Object.assign(row, { endedAt: e.at, status: e.status });
        if (text && (e.text || e.silent || e.partial)) row.details.splice(row.details.indexOf(text), 1);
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
        if (e.run) detail(e, note);
        else push(note);
      }
    }
  }
  for (const e of events) add(e);
  const { run, attempt: n, tail, tools: live } = snapshot, current = attempt(snapshot);
  if (run && !finished.has(current) && open.includes(snapshot.state)) {
    const row = turn({ run, attempt: n, pos: "live" });
    row.live = true;
    for (const e of live ?? []) add({ run, attempt: n, event: "tool_started", pos: e.itemId, ...e });
    if (tail?.text) add({ run, attempt: n, event: "text", pos: tail.itemId, partial: true, ...tail });
  }
  for (const e of pending.values()) {
    if (messages.has(e.messageId) || waitsBehind(snapshot, e.messageId)) continue;
    messages.add(e.messageId);
    rows.push({ ...e, event: "message", pos: e.messageId, author: "owner", sending: true });
  }
  for (const row of turns.values()) {
    const details = [];
    for (const e of row.details) {
      const group = details.at(-1);
      if (e.title === undefined) details.push(e);
      else if (group?.steps) group.steps.push(e);
      else details.push({ pos: e.pos, steps: [e] });
    }
    row.details = details;
  }
  // A turn without a clock or work of its own adds nothing.
  return rows.filter(r => r.event !== "turn" || r.live || r.details.length ||
    r.endedAt && !isNaN(Date.parse(r.at)) && !introductions.has(attempt(r)));
}
