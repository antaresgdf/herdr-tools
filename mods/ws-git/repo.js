// The tabs of one repository's screen: Changes (stage and commit),
// Branches (switch, origin) and Tags (make, push, delete). Every change runs a ws
// command through nav.act, which shows that it runs and reloads what it
// changed. Anything that loses work asks first, naming what it loses.
import { div } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { shared } from "herdr";
import { button, iconButton, checkbox, field, textarea, spinner, note, age, fullDate, plural, statusColor, split, LIST, ROW, BOX } from "./ui.js";
// catalog.js comes from herdr-agents on install: the default agent writes messages when the project chooses none.
import { DEFAULT } from "./catalog.js";
import { commitAgent } from "./ws.js";
import { commitProblem } from "./profiles.js";
import { openDiff } from "./difftab.js";

const NET_TIMEOUT = 300_000; // push and delete on origin, set origin (ls-remote and fetch)
const MAX_ROWS = 300; // longer lists are cut; the CLI shows them whole
const MAX_NAMED = 8; // files named in a confirmation
const GENERATE_TIMEOUT = 150_000; // ws message gives the agent two minutes

// The same rules as ws's change.File.
const conflict = (f) => f.index === "U" || f.worktree === "U" || (f.index === "A" && f.worktree === "A") || (f.index === "D" && f.worktree === "D");
const staged = (f) => f.index !== "" && f.index !== "?" && !conflict(f);
const unstaged = (f) => f.worktree !== "" && !conflict(f);

// named lists up to MAX_NAMED names and counts the rest.
function named(list) {
  const shown = list.slice(0, MAX_NAMED).join(", ");
  return list.length > MAX_NAMED ? `${shown} and ${list.length - MAX_NAMED} more` : shown;
}

// section is a list heading. Its actions sit where fileRow puts a row's
// actions, outside the padded label, so the two columns line up.
function section(t, title, actions = []) {
  return h_flex().h(28).gap(2).items_center()
    .child(div().flex_1().min_w(0).px(ROW).truncate().text_size(11.5).font_semibold().text_color(t.muted).child(title))
    .children(actions);
}

// confirmBox asks before something that cannot be undone.
function confirmBox(t, id, title, lines, yes, onYes, onNo, extra) {
  return v_flex().id(id).role("alert_dialog").mx(BOX).my(6).p(BOX).gap(6).rounded(8).border_1().border_color(t.ansi1).bg(t.popover)
    .child(div().text_size(12.5).font_semibold().child(title))
    .children(lines.map((line) => note(t, line)))
    .when(Boolean(extra), (el) => el.child(extra))
    .child(h_flex().pt(4).gap(8).justify_end()
      .child(button(t, `${id}-no`, "Cancel", onNo))
      .child(button(t, `${id}-yes`, yes, onYes, { kind: "danger" })));
}

function fileRow(t, id, f, status, onOpen, actions) {
  const [folder, name] = split(f.path);
  return h_flex().gap(2).items_center()
    .child(h_flex().id(id).flex_1().min_w(0).h(26).px(ROW).gap(8).items_center().rounded(6)
      .cursor_pointer().hover((s) => s.bg(t.hover)).on_click((_e, cx) => { onOpen(cx); cx.notify(); })
      .child(div().w(12).flex_none().text_size(11).text_color(statusColor(status, t)).child(status))
      .child(h_flex().flex_1().min_w(0)
        .child(div().min_w(0).truncate().text_color(t.dim).child(f.old_path ? `${f.old_path} → ` : folder))
        .child(div().flex_none().max_w(240).truncate().child(name))))
    .children(actions);
}

export function renderChanges(nav, s, t) {
  const p = s.parts.changes;
  const files = p.data?.files;
  if (!files) return div().flex_1();
  const repo = s.repo;
  // run puts -r REPO after the command name: ws stage -r REPO -- PATH.
  const run = (label, args, cx, opts = {}) => nav.act(p, label, [args[0], "-r", repo, ...args.slice(1)], cx, opts);
  const conflicts = files.filter(conflict), inIndex = files.filter(staged), inWorktree = files.filter(unstaged);
  const open = (f, isStaged) => () => openDiff({ machine: nav.machine, dir: nav.dir, repo, path: f.path, staged: isStaged });
  const askDiscard = (list) => { p.confirm = { paths: list.map((f) => f.path), untracked: list.filter((f) => f.worktree === "?").map((f) => f.path) }; };
  const draft = nav.draft(repo);
  const message = draft.value("commit").trim();
  const why = inIndex.length === 0 ? "Stage the files to commit first" : !message ? "Write a commit message" : conflicts.length ? "Resolve the conflicts first" : "";
  const commit = (cx) => {
    if (why || p.busy) return;
    const text = draft.value("commit");
    run("Committing…", ["commit", "-m", text.replace(/\s+$/, "")], cx, {
      also: [s.parts.history], done: () => {
        if (draft.value("commit") === text) draft.set("commit", ""); // not one typed meanwhile
        if (p.generate) Object.assign(p.generate, { previous: null, by: null, error: null });
      },
    });
  };
  nav.commitNow = commit; // ⌘↵ in the message
  const rows = [];
  if (conflicts.length) {
    rows.push(section(t, `Conflicts (${conflicts.length})`));
    for (const f of conflicts.slice(0, MAX_ROWS)) rows.push(fileRow(t, `ws-cf-${f.path}`, f, "U", open(f, false), []));
  }
  rows.push(section(t, `Staged (${inIndex.length})`, inIndex.length ? [
    iconButton(t, "ws-unstage-all", "−", "Unstage all", (_e, cx) => run("Unstaging…", ["unstage", "-all"], cx)),
  ] : []));
  for (const f of inIndex.slice(0, MAX_ROWS)) {
    rows.push(fileRow(t, `ws-st-${f.path}`, f, f.index, open(f, true), [
      iconButton(t, `ws-unstage-${f.path}`, "−", `Unstage ${f.path}`, (_e, cx) => run("Unstaging…", ["unstage", "--", f.path], cx)),
    ]));
  }
  rows.push(section(t, `Changes (${inWorktree.length})`, inWorktree.length ? [
    iconButton(t, "ws-discard-all", "↺", "Discard all changes…", () => askDiscard(inWorktree)),
    iconButton(t, "ws-stage-all", "+", "Stage all", (_e, cx) => run("Staging…", ["stage", "-all"], cx)),
  ] : []));
  for (const f of inWorktree.slice(0, MAX_ROWS)) {
    rows.push(fileRow(t, `ws-wt-${f.path}`, f, f.worktree, open(f, false), [
      iconButton(t, `ws-discard-${f.path}`, "↺", `Discard changes to ${f.path}…`, () => askDiscard([f])),
      iconButton(t, `ws-stage-${f.path}`, "+", `Stage ${f.path}`, (_e, cx) => run("Staging…", ["stage", "--", f.path], cx)),
    ]));
  }
  if (files.length > MAX_ROWS) rows.push(div().px(ROW).child(note(t, `Showing the first ${MAX_ROWS} files of each list: run ws changes -r ${repo} for all.`, t.dim)));
  if (files.length === 0) rows.push(div().px(ROW).child(note(t, "No changes.", t.dim)));

  const c = p.confirm;
  return v_flex().flex_1().min_h(0)
    .child(v_flex().id("ws-changes").flex_1().min_h(0).px(LIST).overflow_y_scroll().children(rows))
    .when(Boolean(c), (el) => el.child(confirmBox(t, "ws-discard", `Discard the changes to ${plural(c.paths.length, "file")}?`, [
      "Tracked files go back to their staged or committed content. Staged changes stay.",
      ...(c.untracked.length ? [`Untracked files are deleted: ${named(c.untracked)}.`] : []),
      ...(c.paths.length > c.untracked.length ? [`Changed: ${named(c.paths.filter((x) => !c.untracked.includes(x)))}.`] : []),
      "This cannot be undone.",
    ], `Discard ${plural(c.paths.length, "file")}`,
    (_e, cx) => { p.confirm = null; run("Discarding…", ["discard", "--", ...c.paths], cx); },
    () => { p.confirm = null; })))
    .child(commitBox(nav, s, t, { staged: inIndex.length, why, commit }));
}

// The message as git takes it: the first line, a blank line, the body.
function shape(text) {
  const lines = text.replace(/\s+$/, "").split("\n");
  return { subject: lines[0].trim().length, blank: lines.length < 2 || lines[1].trim() === "" };
}

// commitBox is the commit message, the agent that can write it, and Commit.
function commitBox(nav, s, t, { staged, why, commit }) {
  const p = s.parts.changes;
  const g = p.generate ?? (p.generate = { busy: false, run: 0, error: null, previous: null });
  const draft = nav.draft(s.repo);
  const { subject, blank } = shape(draft.value("commit"));
  const preferred = /** @type {string | null} */ (shared(DEFAULT));
  const who = nav.agents;
  const noAgent = who?.info ? commitProblem(who.info, preferred)
    : who?.error ? `Couldn’t check the commit agent: ${who.error}. Press ↻ to try again.`
    : "Checking who writes commit messages…";
  const generate = (cx) => {
    const run = ++g.run;
    g.busy = true;
    g.error = null;
    cx.notify();
    const hint = draft.value("commit").trim();
    const fallback = commitAgent(who.info.known, preferred);
    cx.spawn(async (cx) => {
      try {
        const res = await nav.ws(["message", "-json", "-r", s.repo, ...(hint ? ["-hint", hint] : []),
          ...(fallback ? ["-default-agent", fallback] : [])], GENERATE_TIMEOUT);
        if (run !== g.run) return; // cancelled, or asked again
        g.previous = draft.value("commit");
        draft.set("commit", res.message);
        g.by = [res.profile.agent, res.profile.model, res.profile.effort].filter(Boolean).join(" · ");
      } catch (e) {
        if (run === g.run) g.error = e.message;
      }
      if (run === g.run) g.busy = false;
      cx.notify();
    });
  };
  const noGenerate = noAgent || (staged === 0 ? "Stage the files to describe first" : "");
  return v_flex().flex_none().p(BOX).gap(6).border_t(1).border_color(t.border)
    .child(textarea(t, "ws-commit-message-field", nav.inputs.commit, "Commit message"))
    .child(h_flex().gap(8).items_center().text_size(11)
      .child(div().id("ws-commit-subject").text_color(t.dim)
        .tooltip("Characters in the summary line: git has no limit").child(`Summary ${subject}`))
      .when(!blank, (el) => el.child(div().text_color(t.blocked).child("Leave line 2 blank")))
      .when(Boolean(g.by) && !g.busy, (el) => el.child(div().min_w(0).truncate().text_color(t.dim).child(`by ${g.by}`)))
      .child(div().flex_1()))
    .when(Boolean(g.error), (el) => el.child(div().role("alert").child(note(t, g.error, t.blocked))))
    .child(h_flex().gap(8).items_center()
      .when(!g.busy, (el) => el.child(button(t, "ws-commit-generate", "✦ Generate", (_e, cx) => generate(cx), {
        disabled: Boolean(noGenerate) || Boolean(p.busy),
        tooltip: noGenerate || "The project's commit agent writes a message of the staged changes; your text so far is its hint. The staged diff goes to the agent's provider.",
      })))
      .when(g.busy, (el) => el
        .child(spinner(t))
        .child(div().text_size(11.5).text_color(t.working).child("Writing…"))
        .child(button(t, "ws-commit-generate-cancel", "Cancel", () => { g.run++; g.busy = false; })))
      .when(g.previous !== null && !g.busy, (el) => el.child(button(t, "ws-commit-generate-undo", "Undo", () => {
        draft.set("commit", g.previous ?? "");
        g.previous = null;
        g.by = null;
      }, { tooltip: "Put back the text from before ✦ Generate" })))
      .child(div().flex_1())
      .child(button(t, "ws-commit", staged ? `Commit ${plural(staged, "file")}` : "Commit", (_e, cx) => commit(cx),
        { kind: "primary", disabled: Boolean(why) || Boolean(p.busy), tooltip: why || "⌘↵" })));
}

// originBox shows where fetch and push go, and changes it with ws repo
// origin: git checks the URL first, .ws.json records it, and every task of
// the project uses it at once.
function originBox(nav, s, t) {
  const p = s.parts.branches;
  const origin = p.data.origin;
  const input = nav.inputs.origin;
  const url = input.value().trim();
  if (!p.originEdit) {
    return v_flex().id("ws-origin").flex_none().px(LIST).pb(6)
      .child(section(t, "Origin", [button(t, "ws-origin-edit", origin ? "Change…" : "Add origin…", () => {
        input.set_value(origin);
        input.focus();
        p.originEdit = true;
      }, { disabled: Boolean(p.busy), tooltip: origin ? "Point origin at another URL" : "Give this repository an origin to fetch from and push to" })]))
      .child(div().id("ws-origin-url").px(ROW).min_w(0).truncate().text_size(12).text_color(origin ? t.foreground : t.dim)
        .tooltip(origin || "ws fetch, pull and push skip a repository without origin")
        .child(origin || "None: ws fetch, pull and push skip this repository"));
  }
  const unchanged = url === origin;
  return v_flex().id("ws-origin").flex_none().mx(BOX).mb(6).p(BOX).gap(6).rounded(8).border_1().border_color(t.border)
    .child(div().text_size(12).font_semibold().child(origin ? "Change origin" : "Add origin"))
    .child(field(t, "ws-origin-url-input", input, "URL of origin, such as git@host:group/repo.git"))
    .child(note(t, "Git checks the URL first. The project records it in .ws.json for new clones, and every task uses it at once.", t.dim))
    .child(h_flex().gap(8).justify_end()
      .child(button(t, "ws-origin-cancel", "Cancel", () => { p.originEdit = false; }))
      .child(button(t, "ws-origin-save", "Save", (_e, cx) => {
        nav.act(p, `Checking ${url}…`, ["repo", "origin", "--", s.repo, url], cx, {
          timeout: NET_TIMEOUT,
          also: [s.parts.changes, s.parts.history],
          done: () => { p.originEdit = false; },
        });
      }, { kind: "primary", disabled: !url || unchanged || Boolean(p.busy), tooltip: !url ? "Give a URL" : unchanged ? "This is origin already" : undefined })));
}

export function renderBranches(nav, s, t) {
  const p = s.parts.branches;
  if (!p.data) return div().flex_1();
  const list = p.data.branches;
  const locals = new Set(list.filter((b) => !b.remote).map((b) => b.name));
  const row = (b) => {
    const localName = b.remote ? b.name.slice(b.name.indexOf("/") + 1) : b.name;
    const reason = b.current ? "Checked out here"
      : b.worktree ? `Checked out in ${b.worktree}`
      : b.remote && locals.has(localName) ? `The local branch ${localName} exists: switch to it`
      : p.busy ? "Busy" : "";
    const track = b.unborn ? "no commits yet" : b.gone ? "upstream gone"
      : [b.upstream, b.ahead ? `↑${b.ahead}` : "", b.behind ? `↓${b.behind}` : ""].filter(Boolean).join(" ");
    return h_flex().px(ROW).py(4).gap(8).items_center().rounded(6).hover((st) => st.bg(t.hover))
      .child(div().w(12).flex_none().text_color(t.accent).child(b.current ? "✓" : ""))
      .child(v_flex().flex_1().min_w(0)
        .child(div().truncate().when(b.current, (el) => el.font_semibold()).child(b.name))
        .child(h_flex().gap(6).text_size(11).text_color(t.dim)
          .when(Boolean(track), (el) => el.child(div().min_w(0).truncate().child(track)))
          .when(Boolean(b.worktree), (el) => el.child(div().min_w(0).truncate().child(`in ${b.worktree.split("/").slice(-2).join("/")}`)))
          .child(div().flex_1())
          .when(!b.unborn, (el) => el.child(div().id(`ws-branch-date-${b.name}`).flex_none().tooltip(fullDate(b.time)).child(age(b.time))))))
      // In a task no branch can be switched to; the note above says why.
      .when(!b.current && !nav.inTask, (el) => el.child(button(t, `ws-switch-${b.name}`, "Switch", (_e, cx) => {
        nav.act(p, `Switching to ${b.name}…`, ["switch", "-r", s.repo, "--", b.name], cx, { also: [s.parts.changes, s.parts.history] });
      }, { disabled: Boolean(reason), tooltip: reason || `Check out ${b.remote ? `a local ${localName} that tracks ${b.name}` : b.name}` })));
  };
  const local = list.filter((b) => !b.remote), remote = list.filter((b) => b.remote);
  return v_flex().flex_1().min_h(0)
    .child(originBox(nav, s, t))
    .child(v_flex().id("ws-branches").flex_1().min_h(0).px(LIST).overflow_y_scroll()
    .when(nav.inTask, (el) => el.child(div().px(ROW).pb(6).child(note(t, "This task keeps its branch in every repository. Switch branches in the project's main checkouts.", t.dim))))
    .child(div().px(ROW).pb(6).child(note(t, "Switching refuses a checkout with changes to tracked files: commit or discard them first.", t.dim)))
    .child(section(t, `Local (${local.length})`))
    .children(local.slice(0, MAX_ROWS).map(row))
    .child(section(t, `Remote (${remote.length})`))
    .children(remote.slice(0, MAX_ROWS).map(row)));
}

// tagForm asks for a tag name and message and tags rev. It acts on the
// shown part, so its progress and errors show there.
export function tagForm(nav, s, t, rev, onDone) {
  const p = nav.part(nav.top());
  const draft = nav.draft(s.repo);
  const name = draft.value("tagName").trim();
  const repoScreen = nav.stack.find((x) => x.kind === "repo" && x.repo === s.repo);
  const also = repoScreen ? [repoScreen.parts.tags, repoScreen.parts.history] : [];
  return v_flex().gap(6).p(BOX).rounded(8).border_1().border_color(t.border)
    .child(div().text_size(12).font_semibold().child(rev === "HEAD" ? "New tag at HEAD" : `New tag at ${rev.slice(0, 8)}`))
    .child(field(t, "ws-tag-name", nav.inputs.tagName, "Tag name, such as v1.2.0"))
    .child(field(t, "ws-tag-message", nav.inputs.tagMessage, "Message (default: the tag name)"))
    .child(note(t, "An annotated tag: it keeps who tagged and when. Push it from the Tags tab.", t.dim))
    .child(h_flex().gap(8).justify_end()
      .child(button(t, "ws-tag-cancel", "Cancel", () => onDone()))
      .child(button(t, "ws-tag-create", "Create tag", (_e, cx) => {
        const message = draft.value("tagMessage").trim() || name;
        nav.act(p, `Tagging ${name}…`, ["tag", "-r", s.repo, "-m", message, "--", name, rev], cx, {
          also,
          done: () => { draft.set("tagName", ""); draft.set("tagMessage", ""); onDone(); },
        });
      }, { kind: "primary", disabled: !name || Boolean(p.busy), tooltip: name ? undefined : "Name the tag" })));
}

export function renderTags(nav, s, t) {
  const p = s.parts.tags;
  const list = p.data;
  if (!list) return div().flex_1();
  const c = p.confirm;
  const row = (tg) => h_flex().px(ROW).py(4).gap(6).items_center().rounded(6).hover((st) => st.bg(t.hover))
    .child(v_flex().flex_1().min_w(0)
      .child(h_flex().gap(6).min_w(0)
        .child(div().flex_none().font_semibold().child(tg.name))
        .child(div().min_w(0).truncate().text_color(t.muted).child(tg.subject)))
      .child(h_flex().gap(6).text_size(11).text_color(t.dim)
        .child(div().flex_none().child(tg.commit.slice(0, 8)))
        .child(div().flex_none().child(tg.annotated ? "annotated" : "lightweight"))
        .child(div().flex_1())
        .child(div().id(`ws-tag-date-${tg.name}`).flex_none().tooltip(fullDate(tg.time)).child(age(tg.time)))))
    .child(iconButton(t, `ws-tag-push-${tg.name}`, "↑", `Push ${tg.name} to origin`, (_e, cx) => {
      nav.act(p, `Pushing ${tg.name}…`, ["tag", "-r", s.repo, "-push", "--", tg.name], cx, { timeout: NET_TIMEOUT });
    }, { disabled: Boolean(p.busy) }))
    .child(iconButton(t, `ws-tag-del-${tg.name}`, "×", `Delete ${tg.name}…`, () => { p.confirm = { name: tg.name, remote: false }; },
      { disabled: Boolean(p.busy) }));
  return v_flex().flex_1().min_h(0)
    .child(v_flex().flex_none().px(BOX).pb(6)
      .child(p.creating ? tagForm(nav, s, t, "HEAD", () => { p.creating = false; })
        : h_flex().child(button(t, "ws-tag-new", "New tag at HEAD…", () => { p.creating = true; }))))
    .when(Boolean(c), (el) => el.child(confirmBox(t, "ws-tag-delete", `Delete the tag ${c.name}?`, [
      c.remote ? "The tag goes from this repository and from origin, for everyone." : "The tag goes from this repository only; origin keeps it if it has it.",
    ], `Delete ${c.name}`,
    (_e, cx) => {
      p.confirm = null;
      nav.act(p, `Deleting ${c.name}…`, ["tag", "-r", s.repo, "-d", ...(c.remote ? ["-remote"] : []), "--", c.name], cx, { timeout: NET_TIMEOUT, also: [s.parts.history] });
    },
    () => { p.confirm = null; },
    checkbox(t, "ws-tag-delete-remote", "Also delete it on origin", c.remote, (value) => { c.remote = value; }))))
    .child(v_flex().id("ws-tags").flex_1().min_h(0).px(LIST).overflow_y_scroll()
      .when(list.length === 0, (el) => el.child(div().px(ROW).child(note(t, "No tags.", t.dim))))
      .children(list.slice(0, MAX_ROWS).map(row))
      .when(list.length > MAX_ROWS, (el) => el.child(div().px(ROW).child(note(t, `Showing the newest ${MAX_ROWS} tags: run ws tags -r ${s.repo} for all.`, t.dim)))));
}
