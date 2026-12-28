// Local project chats and terminal sessions on every machine Herdr reaches.
import { div } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import { home, readTextFile, run, spaces } from "herdr";
import { cli, reachable } from "./cli.js";
import { MODS } from "./contracts.js";
import { tool } from "./env.js";
import { canChat, CHAT_AGENTS } from "./project.js";
import { projectPanes, showProject, spaceForFolder } from "./project-agents.js";
import { age, button, fullDate, note, spinner } from "./ui.js";
import { badge, programIcon, section, toggle } from "./widgets.js";

const PAGE = 50;
const COMMANDS = {
  claude: { resume: (id) => ["claude", "--resume", id], copy: (id) => ["claude", "--resume", id, "--fork-session"] },
  codex: { resume: (id) => ["codex", "resume", id], copy: (id) => ["codex", "fork", id] },
};
const seconds = (s) => Date.parse(s.updated_at) / 1000;
const list = (on, limit) => cli(["sessions", "list", "-limit", String(limit)], { on });

async function projectSessions(limit) {
  const rows = [], problems = [];
  const text = await readTextFile(home() + "/.local/share/herdr-bots/state/pub/status.json");
  if (text === null) return { rows, problems };
  const { bots, more } = JSON.parse(text);
  for (const p of bots) {
    if (!p.project) continue;
    let chats = p.chats;
    if (more) {
      try {
        const r = await tool(MODS.bots, ["chats", "-json", "-bot", p.id], { on: null, timeout: 30_000 });
        if (r.code) throw new Error();
        chats = JSON.parse(r.stdout).conversations;
      } catch {
        problems.push(`Cannot read chats in ${p.project}`);
        continue;
      }
    }
    for (const c of chats) {
      if (!c.title || !canChat(c.agent)) continue;
      rows.push({ id: c.id, agent: c.agent, folder: p.project, title: c.title, updated_at: c.at,
        machine: null, chat: { owner: p.id, conversation: c.id } });
    }
  }
  // One extra row keeps Show more available even when all the rows are chats.
  rows.sort((a, b) => seconds(b) - seconds(a));
  return { rows: rows.slice(0, limit + 1), problems };
}

// opening says what a click does: show the terminal, continue the session, or
// continue a copy when a terminal may have it open already.
export function opening(s) {
  if (s.state === "open") return { label: "Show", command: ["agent.focus", { terminal: s.machine ? `${s.machine}/${s.terminal}` : s.terminal }] };
  if (s.missing) return { label: "Folder is gone", command: null };
  const copy = s.state === "maybe", argv = COMMANDS[s.agent][copy ? "copy" : "resume"](s.id);
  const space = spaceForFolder(spaces(), s.folder, s.machine);
  return {
    label: copy ? "Open a copy" : "Continue",
    command: space ? ["tab.new", { space: space.id, folder: s.folder, argv }] : ["space.new", { folder: s.folder, machine: s.machine ?? "", argv }],
  };
}

export class Sessions {
  limit = PAGE;
  places = null; // [{machine, sessions, hooks, more, problems} | {machine, error}]
  projects = { rows: [], problems: [] };
  error = "";

  load(cx) {
    if (this.loading) return;
    this.loading = true;
    this.error = "";
    cx.spawn(async (cx) => {
      const projects = projectSessions(this.limit).catch(() => ({ rows: [], problems: ["Cannot read project chats."] }));
      const places = await Promise.all([null, ...reachable()].map(async (machine) => {
        try {
          return { machine, ...await list(machine, this.limit) };
        } catch (e) {
          return { machine, error: e.message };
        }
      }));
      this.projects = await projects;
      this.places = places;
      this.loading = false;
      cx.notify();
    });
  }

  // The list can be old by the click: the session may be open by now.
  open(cx, s) {
    if (this.busy) return;
    if (s.chat) return showProject(s.chat);
    this.busy = s.id;
    this.error = "";
    cx.spawn(async (cx) => {
      try {
        const place = await list(s.machine, this.limit);
        this.places = this.places.map((p) => p.machine === s.machine ? { machine: s.machine, ...place } : p);
        const now = place.sessions.find((x) => x.id === s.id && x.agent === s.agent);
        const { command } = now ? opening({ ...now, machine: s.machine }) : { command: null };
        if (command && (now.state === s.state || now.state === "open")) run(.../** @type {[string, Record<string, unknown>]} */ (command));
        else this.error = `“${s.title}” changed meanwhile. Check it in the list and open it again.`;
      } catch (e) {
        this.error = e.message;
      }
      this.busy = null;
      cx.notify();
    });
  }

  hook(cx, machine, h, on) {
    if (this.busy) return;
    this.busy = `${machine}/${h.agent}`;
    this.error = "";
    cx.spawn(async (cx) => {
      try {
        await cli(["sessions", "hook", "-agent", h.agent, on ? "on" : "off"], { on: machine });
      } catch (e) {
        this.error = e.message;
      }
      this.busy = null;
      if (this.error) cx.notify();
      else this.load(cx);
    });
  }

  page() {
    const places = this.places ?? [];
    const all = places.flatMap((p) => (p.sessions ?? []).map((s) => ({ ...s, machine: p.machine })));
    const open = projectPanes();
    for (const s of this.projects.rows) all.push({ ...s, state: open.has(s.id) ? "open" : "closed" });
    const rows = all.sort((a, b) => seconds(b) - seconds(a)).slice(0, this.limit);
    return { rows, more: places.some((p) => p.more) || all.length > rows.length };
  }

  render(t, cx, program) {
    if (!this.places && !this.loading) cx.timer.after(0, (cx) => this.load(cx));
    const places = this.places ?? [];
    const { rows, more } = this.page();
    const failed = places.flatMap((p) => [...p.error ? [p.error] : [], ...p.problems ?? []].map((e) => p.machine ? `${p.machine}: ${e}` : e));
    const hooks = places.flatMap((p) => (p.hooks ?? []).map((h) => ({ ...h, machine: p.machine })));
    return v_flex().gap(18)
      .when(hooks.length > 0, (el) => el.child(this.hooks(t, hooks)))
      .child(v_flex().gap(6).child(section(t, "Sessions"))
        .children([this.error, ...this.projects.problems, ...failed].filter(Boolean).map((e) => note(t, e, t.blocked)))
        .when(!this.places, (el) => el.child(h_flex().gap(8).items_center().child(spinner(t)).child(note(t, "Reading sessions…"))))
        .when(Boolean(this.places) && !rows.length, (el) => el.child(note(t, "No conversations with Claude Code or Codex yet.")))
        .children(rows.map((s) => this.row(t, s, s.chat ? CHAT_AGENTS[s.agent] : program(s.agent))))
        .when(more, (el) => el.child(h_flex().child(button(t, "sessions-more", this.loading ? "Loading…" : "Show more",
          (_e, cx) => { this.limit += PAGE; this.load(cx); }, { disabled: this.loading })))));
  }

  hooks(t, hooks) {
    return v_flex().gap(6).child(section(t, "Open sessions"))
      .child(note(t, "An agent can name its session on its terminal. Then Herdr shows an open session instead of starting it twice. This adds a hook to the agent’s settings."))
      .children(hooks.map((h) => h_flex().h(28).gap(10).items_center()
        .child(toggle(t, `hook-${h.machine ?? ""}-${h.agent}`, `${h.name} names its session`, h.on, (on, cx) => this.hook(cx, h.machine, h, on), { disabled: Boolean(this.busy) }))
        .child(div().flex_none().child(h.machine ? `${h.name} · ${h.machine}` : h.name))
        .child(div().min_w(0).truncate().text_size(12).text_color(t.dim).child(h.machine ? h.file : h.file.replace(home() + "/", "~/")))));
  }

  row(t, s, program) {
    const terminal = s.chat ? null : opening(s);
    const label = terminal?.label ?? (s.state === "open" ? "Show" : "Continue");
    const id = s.chat ? "chat-" + s.id : `${s.machine ?? ""}-${s.agent}-${s.id}`;
    const folder = s.machine ? `${s.machine} · ${s.folder}` : s.folder.replace(home() + "/", "~/");
    return h_flex().id(`session-${id}`).h(44).px(8).gap(10).items_center().rounded(6).hover((x) => x.bg(t.hover))
      .child(programIcon(t, program, 16))
      .child(v_flex().flex_1().min_w(0)
        .child(div().truncate().child(s.title))
        .child(div().truncate().text_size(12).text_color(t.dim).child(folder)))
      .child(badge(t, s.chat ? "Chat" : "Terminal", t.muted))
      .when(s.state === "open", (el) => el.child(badge(t, "Open", t.working)))
      .child(div().id(`session-age-${id}`).w(70).flex_none().text_right().text_size(12).text_color(t.dim).tooltip(fullDate(seconds(s))).child(age(seconds(s))))
      .child(button(t, `open-${id}`, label, (_e, cx) => this.open(cx, s), {
        disabled: terminal?.command === null || Boolean(this.busy),
        tooltip: s.state === "maybe" ? "A terminal runs this agent and does not say which session. The copy has the whole conversation, and the original stays as it is." : undefined,
      }));
  }
}
