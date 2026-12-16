// The screens the Repos panel opens over its repository list, without a
// terminal: ws reads and changes git; this module only draws and asks.
//
// Screens stack up; the arrow goes back one, and from the first it closes:
//   log     commits of every repository by commit time
//   repo    one repository: Changes, History (with its graph), Branches, Tags
//   commit  a commit with its files
// A file's diff opens in a tab of the space (difftab.js), not here.
import { div } from "gpui-kit";
import { v_flex, h_flex, v_virtual_list } from "gpui-base";
import { theme, shared } from "herdr";
import { openDiff, markChanged } from "./difftab.js";
import { readAgents } from "./profiles.js";
import { KEYS } from "./contracts.js";
import { graphCell, graphWidth } from "./graph.js";
import { renderChanges, renderBranches, renderTags, tagForm } from "./repo.js";
import { button, iconButton, tabs, checkbox, spinner, note, fill, age, fullDate, plural, repoColor, statusColor, split, EDGE, ROW } from "./ui.js";

// A tab or icon button has 9 or 6 px before its text or glyph: padding the
// row by TAB_INSET or ICON_INSET puts that text on the EDGE.
const TAB_INSET = EDGE - 9, ICON_INSET = EDGE - 6;

const PAGE = 100; // commits per load; "Load more" asks for PAGE more
const COMMIT_ROW = 44;
const FILE_ROW = 26;

const RANGES = [
  { id: "task", label: "Task", hint: "No commits beyond the base yet." },
  { id: "all", label: "All", hint: "No commits yet: the first commit starts the history." },
  { id: "incoming", label: "Incoming", hint: "Nothing incoming. Fetch to check the remote." },
];

const REPO_TABS = [
  { id: "changes", label: "Changes" },
  { id: "history", label: "History" },
  { id: "branches", label: "Branches" },
  { id: "tags", label: "Tags" },
];

// The JSON each kind of data must have; anything else means an old ws.
const SHAPES = {
  log: (d) => Array.isArray(d?.commits),
  changes: (d) => Array.isArray(d?.files),
  branches: (d) => Array.isArray(d?.branches) && typeof d?.origin === "string",
  tags: Array.isArray,
  commit: (d) => Array.isArray(d?.files),
};

export class Nav {
  // dir: task or project root, on machine (null: this computer). inTask: dir is a task root.
  // ws(args, timeout?): runs ws in dir; resolves with its JSON, rejects with a message.
  // call(args, timeout): runs ws in dir; resolves with {ok, error}.
  // drafts: the fields' texts per repository (drafts.js): commit (a textarea), tagName, tagMessage, origin.
  // close(cx): leaves the screens. first: the first screen.
  constructor({ dir, machine, inTask, ws, call, drafts, close }, first, cx) {
    this.dir = dir;
    this.machine = machine;
    this.inTask = inTask;
    this.ws = ws;
    this.call = call;
    this.drafts = drafts;
    this.inputs = drafts.inputs; // of the repository on top
    this.close = close;
    /** @type {((cx: any) => void) | null} the Changes tab's commit, for ⌘↵ in the message */
    this.commitNow = null;
    /** @type {{ at: number | null, info: Awaited<ReturnType<typeof readAgents>> | null, error: string | null } | null} who can write commit messages */
    this.agents = null;
    this.ranges = RANGES.filter((r) => inTask || r.id !== "task");
    this.stack = [];
    this.push(first, cx);
  }

  // log is a first screen with the commits of every repository.
  static log(inTask) {
    return { kind: "log", repo: null, range: inTask ? "task" : "all", limit: PAGE, graph: false, allRefs: false };
  }

  // repo is a first screen of one repository, on tab.
  static repo(repo, inTask, tab = "changes") {
    const history = { kind: "log", repo, range: inTask ? "task" : "all", limit: PAGE, graph: true, allRefs: false };
    return { kind: "repo", repo, tab, parts: { changes: { kind: "changes", repo }, history, branches: { kind: "branches", repo }, tags: { kind: "tags", repo } } };
  }

  top() {
    return this.stack.at(-1);
  }

  // part is what a screen shows and loads: a repo screen shows its tab.
  part(s) {
    return s.kind === "repo" ? s.parts[s.tab] : s;
  }

  // draft is the texts typed for repo: {value(name), set(name, text)}. Only its
  // own: the same repository of another project or machine has others.
  draft(repo) {
    const key = JSON.stringify([this.machine, this.dir, repo]);
    return { show: () => this.drafts.show(key), value: (name) => this.drafts.value(key, name), set: (name, text) => this.drafts.set(key, name, text) };
  }

  // Only a first screen without a repository (Nav.log) is pushed during render, where fields cannot be set.
  push(screen, cx) {
    this.stack.push(screen);
    if (screen.repo) this.draft(screen.repo).show();
    this.load(this.part(screen), cx);
    // The header names the branch, which the changes say.
    if (screen.kind === "repo" && screen.tab !== "changes") this.load(screen.parts.changes, cx);
  }

  back(cx) {
    if (this.stack.length === 1) this.close(cx);
    else {
      this.stack.pop();
      if (this.top().repo) this.draft(this.top().repo).show();
      this.freshen(cx);
    }
  }

  // shownParts are the parts of the screen on top that can be seen: a
  // repository's header names the branch, which the changes say.
  shownParts() {
    const s = this.top();
    return [...new Set([this.part(s), ...(s.kind === "repo" ? [s.parts.changes] : [])])];
  }

  // diskChanged reads again what is shown after a change on disk, and resolves
  // when it has; the other loaded parts are read when they show (freshen). What
  // is shown stays until then. A commit does not change, and a part a command
  // runs for is read when that ends (act).
  async diskChanged(cx) {
    for (const s of this.stack) for (const p of s.kind === "repo" ? Object.values(s.parts) : [s]) p.stale = p.kind !== "commit";
    await Promise.all(this.shownParts().filter((p) => p.stale && !p.busy).map((p) => this.read(p, cx)));
  }

  // freshen reads the shown parts that went stale while they were not shown.
  freshen(cx) {
    for (const p of this.shownParts()) if (p.stale && !p.busy) this.load(p, cx);
  }

  args(p) {
    const repo = p.repo ? ["-r", p.repo] : [];
    switch (p.kind) {
      case "log":
        return ["log", "--json", "-range", p.range, "-n", String(p.limit), ...repo, ...(p.graph ? ["-graph"] : []), ...(p.allRefs ? ["-branches"] : [])];
      case "changes": return ["changes", "--json", ...repo];
      case "branches": return ["branches", "--json", ...repo];
      case "tags": return ["tags", "--json", ...repo];
      case "commit": return ["show", "--json", ...repo, p.hash];
    }
    throw new Error(`unknown screen ${p.kind}`);
  }

  // load reads a part's data and shows that it does. It runs during render
  // too, where cx.notify() is not allowed (cx.spawn starts the task at once),
  // so the event handlers that call it redraw.
  load(p, cx) {
    p.loading = true;
    p.error = null;
    cx.spawn(async (cx) => this.read(p, cx));
  }

  // read reads a part's data; only its newest read lands.
  async read(p, cx) {
    const seq = (p.seq = (p.seq ?? 0) + 1);
    p.stale = false;
    try {
      const data = await this.ws(this.args(p));
      if (seq !== p.seq) return;
      if (!SHAPES[p.kind](data)) throw new Error(`ws printed an unknown ${p.kind} format: install the herdr-tools release these mods came with`);
      p.data = data;
      p.error = null;
    } catch (e) {
      if (seq !== p.seq) return;
      p.error = e.message;
    }
    p.loading = false;
    cx.notify();
  }

  // loadAgents reads who can write commit messages: when Changes first shows,
  // and again after a dialog changed a project or ↻ forgot the last answer.
  loadAgents(cx) {
    const at = /** @type {number | null} */ (shared(KEYS.composeChanged)) ?? null;
    if (this.agents?.at === at) return;
    const read = this.agents = { at, info: this.agents?.info ?? null, error: null };
    cx.spawn(async (cx) => {
      try {
        read.info = await readAgents((args) => this.ws(args), this.machine);
      } catch (e) {
        read.info = null;
        read.error = e.message;
      }
      cx.notify();
    });
  }

  // act runs a ws command that changes the repository for part p, shows
  // that it runs, then reloads p and the loaded parts in also. done runs
  // after a success.
  act(p, label, args, cx, { timeout, also = [], done } = /** @type {{ timeout?: number, also?: any[], done?: () => void }} */ ({})) {
    if (p.busy) return;
    p.busy = label;
    p.error = null;
    cx.spawn(async (cx) => {
      const r = await this.call(args, timeout);
      p.busy = null;
      if (r.ok) {
        done?.();
        markChanged(this.machine, this.dir);
      }
      for (const q of [p, ...also.filter((q) => q !== p && q.data !== undefined)]) this.load(q, cx);
      if (!r.ok) p.actError = r.error;
      else p.actError = null;
      cx.notify();
    });
  }

  render(cx) {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const s = this.top();
    const p = this.part(s);
    if (p.kind === "changes") this.loadAgents(cx);
    let body;
    switch (s.kind) {
      case "log": body = this.renderLog(s, t, false); break;
      case "repo": body = this.renderRepo(s, t); break;
      default: body = this.renderCommit(s, t);
    }
    const error = p.actError || p.error;
    return v_flex().id("ws-history").size_full().min_h(0).overflow_hidden().bg(t.surface).text_color(t.foreground).text_size(12.5)
      .child(this.header(s, p, t))
      .when(Boolean(error), (el) => el.child(div().px(EDGE).pb(6).role("alert").child(note(t, error, t.blocked))))
      .child(body);
  }

  header(s, p, t) {
    let title, subtitle;
    switch (s.kind) {
      case "log":
        title = "All repos";
        subtitle = "history by commit time";
        break;
      case "repo": {
        const changes = s.parts.changes.data;
        title = s.repo;
        subtitle = changes ? (changes.branch ? `on ${changes.branch}` : "detached HEAD") : "";
        break;
      }
      default:
        title = s.data?.subject ?? s.hash.slice(0, 10);
        subtitle = `${s.repo} · ${s.hash.slice(0, 10)}`;
    }
    const busy = p.loading || Boolean(p.busy);
    return h_flex().flex_none().px(ICON_INSET).py(6).gap(6).items_center()
      .child(iconButton(t, "ws-back", "←", this.stack.length === 1 ? "Back to the repositories" : "Back", (_e, cx) => this.back(cx)))
      .child(v_flex().flex_1().min_w(0)
        .child(div().text_size(13).font_semibold().truncate().child(title))
        .child(div().text_size(11).text_color(t.dim).truncate().child(subtitle)))
      .when(busy, (el) => el.child(h_flex().gap(6).items_center().role("status").child(spinner(t))
        .when(Boolean(p.busy), (el) => el.child(note(t, p.busy, t.working)))))
      .child(iconButton(t, "ws-reload", "↻", "Refresh", (_e, cx) => {
        if (p.kind === "changes") this.agents = null;
        this.load(p, cx);
      }, { disabled: busy }));
  }

  renderRepo(s, t) {
    const content = s.tab === "changes" ? renderChanges(this, s, t)
      : s.tab === "history" ? this.renderLog(s.parts.history, t, true)
      : s.tab === "branches" ? renderBranches(this, s, t)
      : renderTags(this, s, t);
    return v_flex().flex_1().min_h(0)
      .child(div().flex_none().px(TAB_INSET).pb(8).child(tabs(t, "ws-repo-tabs", REPO_TABS, s.tab, (id, cx) => {
        s.tab = id;
        const p = s.parts[id];
        if (p.data === undefined && !p.loading) this.load(p, cx);
        else this.freshen(cx);
      })))
      .child(content);
  }

  renderLog(s, t, inRepo) {
    const page = s.data;
    const commits = page?.commits ?? [];
    const more = Boolean(page?.more);
    const combined = !s.repo;
    const graphW = s.graph ? graphWidth(commits.map((c) => c.graph)) : 0;
    const pill = (r) => div().flex_none().px(5).rounded(4).text_size(10.5)
      .bg(r.kind === "tag" ? t.ansi3 + "33" : r.head ? t.accent + "44" : t.raised)
      .text_color(r.kind === "remote" ? t.dim : t.foreground)
      .child(r.kind === "tag" ? `tag ${r.name}` : r.name);
    // Rows of a virtual list take no handlers: the list's on_item_click gets the row's key.
    const row = (c) => h_flex().h(COMMIT_ROW).flex_none().pr(8).gap(6).items_center().rounded(6)
      .cursor_pointer().hover((st) => st.bg(t.hover))
      .when(s.graph && Boolean(c.graph), (el) => el.child(graphCell(c.graph, c.parents.length > 1, graphW, COMMIT_ROW, t)))
      .when(!s.graph, (el) => el.pl(ROW))
      .child(v_flex().flex_1().min_w(0).gap(2)
        .child(h_flex().gap(4).min_w(0)
          .when(c.unpushed, (el) => el.child(div().flex_none().text_color(t.working).child("↑")))
          .children((c.refs ?? []).map(pill))
          .child(div().min_w(0).truncate().text_color(c.parents.length > 1 ? t.dim : t.foreground).child(c.subject || "(no subject)")))
        .child(h_flex().gap(6).text_size(11).text_color(t.dim)
          .when(combined, (el) => el.child(div().flex_none().text_color(repoColor(c.repo, t)).child(c.repo)))
          .child(div().flex_none().child(c.hash.slice(0, 8)))
          .child(div().min_w(0).truncate().child(c.author_name))
          .child(div().flex_1())
          .child(div().flex_none().child(age(c.commit_time)))));
    const loadMore = () => h_flex().h(COMMIT_ROW).flex_none().items_center().justify_center().cursor_pointer()
      .child(h_flex().h(26).px(12).items_center().rounded(6).border_1().border_color(t.input).bg(t.raised)
        .text_size(12).hover((st) => st.bg(t.hover)).child(s.loading ? "Loading…" : "Load more"));
    const MORE = "\x00more"; // no repository key starts with NUL
    const click = (k, cx) => {
      if (k === MORE) {
        if (s.loading) return;
        s.limit += PAGE;
        this.load(s, cx);
      } else {
        const [repo, hash] = k.split("\x00");
        this.push({ kind: "commit", repo, hash }, cx);
      }
      cx.notify();
    };
    const id = `ws-log-${inRepo ? "repo" : "all"}`;
    const hint = RANGES.find((r) => r.id === s.range).hint;
    return v_flex().flex_1().min_h(0)
      .child(h_flex().flex_none().px(TAB_INSET).pb(8).gap(10).items_center()
        .child(tabs(t, `${id}-range`, this.ranges, s.range, (range, cx) => {
          s.range = range;
          s.limit = PAGE;
          s.allRefs = s.allRefs && range === "all";
          s.data = undefined;
          this.load(s, cx);
        }))
        .when(inRepo && s.range === "all", (el) => el.child(checkbox(t, "ws-all-branches", "All branches", s.allRefs, (value, cx) => {
          s.allRefs = value;
          s.limit = PAGE;
          this.load(s, cx);
        }))))
      .when(Boolean(page?.errors?.length), (el) => el.child(v_flex().flex_none().px(EDGE).pb(6).children(page.errors.map((e) =>
        div().text_size(11.5).text_color(t.blocked).truncate().child(`${e.repo}: ${e.error}`)))))
      .when(Boolean(page) && commits.length === 0, (el) => el.child(div().px(EDGE).child(note(t, hint, t.dim))))
      .child(fill(v_virtual_list(id, commits.length + (more ? 1 : 0), COMMIT_ROW,
        (i) => i < commits.length ? `${commits[i].repo}\x00${commits[i].hash}` : MORE,
        (range) => {
          const out = [];
          for (let i = range.start; i < range.end; i++) out.push(i < commits.length ? row(commits[i]) : loadMore());
          return out;
        }).on_item_click(click), id));
  }

  renderCommit(s, t) {
    const d = s.data;
    if (!d) return div().flex_1();
    const [, ...body] = d.message.split("\n");
    const text = body.join("\n").trim();
    const added = d.files.reduce((n, f) => n + f.added, 0), deleted = d.files.reduce((n, f) => n + f.deleted, 0);
    const row = (f) => {
      const [folder, name] = split(f.path);
      return h_flex().h(FILE_ROW).flex_none().px(ROW).gap(8).items_center().rounded(6)
        .cursor_pointer().hover((st) => st.bg(t.hover))
        .child(div().w(12).flex_none().text_size(11).text_color(statusColor(f.status, t)).child(f.status))
        .child(h_flex().flex_1().min_w(0)
          .child(div().min_w(0).truncate().text_color(t.dim).child(f.old_path ? `${f.old_path} → ` : folder))
          .child(div().flex_none().max_w(260).truncate().child(name)))
        .when(f.binary, (el) => el.child(div().text_size(11).text_color(t.dim).child("bin")))
        .when(f.added > 0, (el) => el.child(div().text_size(11).text_color(t.ansi2).child(`+${f.added}`)))
        .when(f.deleted > 0, (el) => el.child(div().text_size(11).text_color(t.ansi1).child(`−${f.deleted}`)));
    };
    const tagNames = (d.refs ?? []).filter((r) => r.kind === "tag").map((r) => r.name);
    return v_flex().flex_1().min_h(0)
      .child(v_flex().flex_none().px(EDGE).pb(8).gap(6)
        .child(h_flex().gap(4).text_size(11.5).text_color(t.dim)
          .child(div().child(`${d.author_name} <${d.author_email}> ·`))
          .child(div().id("ws-commit-date").tooltip(fullDate(d.author_time)).child(age(d.author_time))))
        .when(tagNames.length > 0, (el) => el.child(note(t, `Tags: ${tagNames.join(", ")}`, t.dim)))
        .when(d.parents.length > 1, (el) => el.child(note(t, `Merge: files compared with the first parent ${d.parent.slice(0, 8)}`, t.dim)))
        .when(Boolean(text), (el) => el.child(div().id("ws-commit-message").max_h(140).overflow_y_scroll()
          .text_size(12).text_color(t.muted).children(text.split("\n").map((line) => div().min_h(16).child(line)))))
        .child(s.tagging ? tagForm(this, s, t, d.hash, () => { s.tagging = false; })
          : h_flex().child(button(t, "ws-tag-commit", "Tag this commit…", () => { s.tagging = true; }))))
      .child(h_flex().flex_none().px(EDGE).py(6).gap(8).items_center().border_t(1).border_color(t.border)
        .child(div().text_size(12).font_semibold().child(plural(d.files.length, "file")))
        .child(div().flex_1())
        .child(div().text_size(11).text_color(t.ansi2).child(`+${added}`))
        .child(div().text_size(11).text_color(t.ansi1).child(`−${deleted}`)))
      .child(fill(v_virtual_list("ws-files", d.files.length, FILE_ROW, (i) => d.files[i].path,
        (range) => d.files.slice(range.start, range.end).map(row))
        .on_item_click((path) => openDiff({ machine: this.machine, dir: this.dir, repo: s.repo, path, hash: d.hash })), "ws-files"));
  }
}
