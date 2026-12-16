import { div, svg } from "gpui-kit";
import { InputState, v_flex } from "gpui-base";
import { cli, desktop } from "./cli.js";
import { condition } from "./forms.js";
import { dialog } from "./open.js";
import { explain, gone, label, portion, runTitle, sections, stamp, terminalTitle, waitDetail } from "./state.js";
import { age, button, field, note, spinner, split } from "./ui.js";
import { avatar, badge, card, clip, pill, row } from "./widgets.js";

const changed = "Question changed";
const prompt = "Your answer…";

export function answer(p, cx, b, i, draft, option) {
  const text = option ?? draft.input.value();
  if (!text.trim() || p.busy) return;
  draft.error = "";
  p.action(cx, async () => {
    try {
      await cli("item answer", "-bot", b.id, "-via", "panel", "-asked-at", i.ask.askedAt,
        option ? "-option" : "-text", text, String(i.n));
    } catch (e) {
      if (!e.message.startsWith(changed)) throw e;
      draft.error = changed;
    }
    if (p.path.page !== "item") return cli("item show", "-bot", b.id, "-brief", String(i.n));
  }, item => {
    if (!item) { p.detail = null; return; }
    if (draft.error && !item.ask) p.error = changed;
    p.publish(item);
  }, error => { draft.error = error; });
}

function title(p, t, b, i) {
  const workers = b.workers.filter(w => w.item === i.n);
  const name = row().id(`item-${b.id}-${i.n}`)
    .when(p.path.page !== "item", el => el.cursor_pointer().hover(s => s.text_color(t.working))
      .on_click(() => p.go({ page: "item", bot: b.id, n: i.n, back: p.path })))
    .child(note(t, "#" + i.n, t.dim)).when(workers.some(w => w.status === "working"), el => el.child(spinner(t)))
    .child(clip(i.title).when(!!i.ask || i.status === "working", el => el.font_semibold()));
  if (p.path.page !== "home" || !workers[0]?.prs.length) return name;
  const line = row().child(name.flex_1());
  const prs = workers[0].prs.map((ref, k) => target(p, t, b, `pr-${i.n}-${k}`, "pr", ref));
  if (prs.length > 1) return v_flex().gap(4).child(line).children(prs);
  return line.child(prs[0].max_w(100));
}

function taskName(path) {
  const [project, task] = path.split("/").slice(-2);
  return project.replace(/\.tasks$/, "") + " / " + task;
}

const workerName = w => w.name ? `“${w.name}” (${w.terminal})` : w.terminal;

function workerRows(p, t, b, i) {
  return b.workers.filter(w => w.item === i.n).map(w => {
    const id = w.terminal, name = w.name || "Worker " + id;
    const where = w.task ? taskName(w.task) : w.cwd;
    const box = v_flex().flex_none().min_w(0).pl(24).gap(6);
    box.child(row().flex_wrap().justify_between().gap(6).text_size(11.5).text_color(t.dim)
      .child(clip(name + " · " + where).flex_initial().max_w_full().tooltip(name + " · " + w.cwd))
      .child(row().gap(6).child(note(t, age(Date.parse(w.startedAt) / 1000), t.dim).tooltip(stamp(w.startedAt)))
        .child(pill(t, w.status))));
    const actions = row().flex_wrap().gap(6);
    if (p.confirm?.terminal === id) {
      return box.child(card(t, true).role("alert_dialog").child(div().font_semibold().child(`Stop worker ${workerName(w)}?`))
        .child(note(t, "This stops the terminal and leaves the work folder in place."))
        .child(actions.child(button(t, "cancel-stop-" + id, "Cancel", () => { p.confirm = null; }))
          .child(button(t, "confirm-stop-" + id, "Stop worker", (_e, cx) => p.stopWorker(b, w, cx), { kind: "danger", disabled: !!p.busy }))));
    }
    return box.child(actions.child(button(t, "worker-" + id, "Open terminal", () => p.terminal(id, b, terminalTitle(w))).px(8))
      .child(button(t, "stop-" + id, "Stop worker…", () => { p.confirm = { terminal: id }; },
        { disabled: !!p.busy }).px(8).text_color(t.blocked)));
  });
}

function question(p, t, b, i) {
  const key = b.id + "-" + i.n;
  const { ask } = i;
  let draft = p.answers.get(key);
  if (draft?.at !== ask.askedAt) {
    draft?.input?.release();
    draft = { at: ask.askedAt, error: draft ? changed : "" };
    p.answers.set(key, draft);
  }
  const box = card(t, true).child(title(p, t, b, i));
  if (draft.error) box.child(note(t, draft.error, t.blocked));
  box.child(div().child(ask.question));
  const choices = row().gap(6).flex_wrap();
  ask.options.forEach((text, index) => {
    const rec = ask.recommended === text;
    const choice = row().gap(6).min_w(0).child(div().min_w(0).truncate().child(text))
      .when(rec, el => el.font_semibold().child(div().text_size(10.5).child("rec.")));
    choices.child(button(t, key + "-" + index, choice, (_e, cx) => answer(p, cx, b, i, draft, text),
      { kind: rec ? "primary" : undefined, disabled: !!p.busy, tooltip: text }).max_w_full());
  });
  box.child(choices);
  // Allocate a native input only when the owner starts a draft.
  return box.child(draft.input ? field(t, key, draft.input, prompt) : row().id(key).h(30).px(8)
    .rounded(7).border_1().border_color(t.input).bg(t.background).cursor_text().accessibility_label(prompt)
    .on_mouse_down("left", (_e, cx) => {
      cx.stop_propagation();
      draft.input = InputState.new({ placeholder: prompt });
      draft.input.on("submit", (_e, cx) => answer(p, cx, b, i, draft));
      draft.input.focus();
      cx.notify();
    }).child(note(t, prompt, t.dim)));
}

export function batch(p, t, key, items, render) {
  const page = portion(items, p.offsets[key], 10);
  const rows = page.items.map(render);
  if (page.pages > 1) {
    const turn = index => { p.offsets[key] = index; };
    rows.unshift(row().justify_between()
      .child(button(t, "prev-" + key, "Previous", () => turn(page.index - 1), { disabled: !page.index }))
      .child(note(t, `${page.index + 1} / ${page.pages}`))
      .child(button(t, "next-" + key, "Next", () => turn(page.index + 1), { disabled: page.index + 1 === page.pages })));
  }
  return rows;
}

export function questions(p, t, b, items) {
  return batch(p, t, b.id, items, i => question(p, t, b, i).when(p.path.page === "home", el => el.children(workerRows(p, t, b, i))));
}

const limitNote = text => text.replace(/^Usage limit resets at (.+)$/, (_, at) => explain("limit", at));
const route = rule => rule.resultsTo === "telegram" ? " → Telegram" : "";

function wait(t, b, i, rules) {
  if (i.waiting.wake.startsWith("r_")) {
    const run = b.waiting.find(r => r.id === i.waiting.wake);
    if (run?.status === "not_ready") return note(t, waitDetail(run), t.ansi3);
    return note(t, run ? label(run.status) + " · " + explain("limit", run.resumeAt) : limitNote(i.waiting.note), t.ansi3);
  }
  const rule = rules.find(r => r.id === i.waiting.wake);
  const text = i.waiting.note + " · " + (rule ? condition(rule.trigger) + route(rule) : gone);
  return note(t, text, t.dim).tooltip(text);
}

export function groups(p, body, t, b, attention) {
  const { value, error } = p.detail;
  if (error) body.child(note(t, error, t.blocked));
  const groups = sections(value?.items ?? b.items);
  for (const [key, items] of Object.entries(groups)) {
    const needs = key === "needs_you";
    const n = needs ? items.length + b.blocked.length : items.length;
    body.child(row().font_semibold().child(label(key)).child(needs ? badge(n, t.blocked, true) : note(t, String(n), t.dim)));
    if (needs) body.children(questions(p, t, b, items)).children(attention);
    else body.children(batch(p, t, key, items, i => {
      const line = title(p, t, b, i);
      if (key === "finished") line.child(pill(t, i.status));
      const rows = workerRows(p, t, b, i);
      const box = key === "working" || rows.length ? card(t) : v_flex().flex_none().gap(3);
      box.child(line);
      if (i.waiting && value) box.child(wait(t, b, i, value.rules));
      return box.children(rows);
    }));
  }
}

export function change(p, cx, b, i, action, confirmed = false) {
  const drop = action === "cancel", comment = action === "comment";
  const text = drop ? p.reason.value() : p.comment.value();
  if ((comment || drop && confirmed) && !text.trim()) {
    p.error = comment ? "Enter a comment." : "Enter a reason.";
    return;
  }
  p.action(cx, async () => {
    if (drop || action === "done") {
      const [item, rules, live] = await Promise.all([
        cli("item show", "-bot", b.id, "-brief", String(i.n)), cli("automations list", "-bot", b.id), cli("work list", "-bot", b.id),
      ]);
      if (item.closedAt || confirmed && p.confirm?.action !== action) return;
      const once = rules.filter(r => r.item === item.n && r.enabled && r.trigger.once).map(({ id, name }) => ({ id, name }));
      const workers = live.filter(w => w.item === item.n).map(workerName);
      const prompt = { action, once, workers };
      if (confirmed ? JSON.stringify(prompt) !== JSON.stringify(p.confirm) : drop || once.length || workers.length) return prompt;
    }
    const args = action === "set" ? ["-status", "working"] : ["-via", "panel"];
    if (drop || comment) args.push(drop ? "-reason" : "-text", text);
    await cli("item " + action, "-bot", i.bot, ...args, String(i.n));
  }, confirm => {
    p.confirm = confirm;
    if (confirm) return;
    if (comment && p.comment.value() === text) p.comment.set_value("");
    if (drop && p.reason.value() === text) p.reason.set_value("");
    p.detail = null;
  });
}

function target(p, t, b, id, kind, ref, availableFile = true) {
  const journal = key => p.go({ page: "journal", bot: b.id, ...key, back: p.path });
  let text = ref, open;
  if (kind === "worker") {
    const w = b.workers.find(w => w.item === p.path.n && w.terminal === ref);
    text = "Worker · " + (w?.name || ref);
    if (w) open = () => p.terminal(ref, b, terminalTitle(w));
  } else if (kind === "run") {
    const run = p.detail.value.chats.runs.find(r => r.id === ref);
    text = runTitle(run);
    if (run) {
      const active = run.status === "running" && b.active.find(a => a.run?.id === ref);
      open = () => active ? p.terminal(active.terminal, b) : journal({ run: ref });
    }
  } else if (kind === "automation") {
    const rule = p.detail.value.rules.find(r => r.id === ref);
    text = rule ? rule.name + route(rule) : "Automation";
    if (rule) open = () => dialog("automations", b.id, ref);
  } else if (kind === "conversation") {
    text = "Open chat";
    if (ref) open = (_e, cx) => p.chat(b, cx, ref);
  } else {
    let path = ref;
    if (kind === "pr") {
      const pr = /^([^/]+\/[^#]+)#(\d+)$/.exec(ref);
      if (pr) path = `https://github.com/${pr[1]}/pull/${pr[2]}`;
      text = "PR " + (pr && p.path.page === "home" ? "#" + pr[2] : ref);
    }
    if (kind === "task") text = taskName(ref);
    if (kind === "file") text = split(ref)[1];
    if (availableFile) open = (_e, cx) => p.action(cx, () => desktop(path));
  }
  return row().id(id).text_size(12).text_color(open ? t.working : t.dim)
    .when(!!open, el => el.cursor_pointer().hover(s => s.text_color(t.foreground)).on_click(open))
    .child(clip(open ? text : text + " · " + gone).tooltip(ref));
}

const authors = { bot: "Bot", owner: "You", herdr: "Herdr", worker: "Worker" };
const events = { add: "Created item", comment: "", answer: "Answered", cancel: "Dropped" };

function activity(p, t, b, e, index) {
  const line = row().items_start().gap(7).text_size(12)
    .child(note(t, stamp(e.at), t.dim).flex_none().tooltip(e.at))
    .child(div().w(43).flex_none().font_semibold().child(authors[e.by]));
  const body = v_flex().flex_1().min_w(0).gap(2);
  const link = (kind, ref, k = "", valid = true) => body.child(target(p, t, b, `event-${index}-${kind}${k}`, kind, ref, valid));
  if (e.kind === "link") {
    const pos = e.text.indexOf(" ");
    link(e.text.slice(0, pos), e.text.slice(pos + 1));
  } else {
    const action = events[e.kind] ?? label(e.kind);
    const text = e.kind === "add" ? "" : e.by === "herdr" && e.kind === "working" && e.text ? "Stopped waiting for the automation"
      : e.by === "herdr" && e.kind === "waiting" ? limitNote(e.text)
      : e.by === "herdr" && e.kind === "comment" ? explain(e.text) : e.text;
    body.child(div().when(e.kind === "needs_you", el => el.text_color(t.blocked)).child([action, text].filter(Boolean).join(" · ")));
  }
  if (e.run) link("run", e.run);
  if (e.files) {
    const valid = !e.run || e.by === "owner" || p.detail.value.chats.runs.some(r => r.id === e.run);
    e.files.forEach((file, k) => link("file", file, k, valid));
  }
  return line.child(body);
}

export function itemPage(p, body, t, b) {
  const { value, error } = p.detail;
  const i = value?.item;
  body.child(row().child(p.back(t, p.path.back ?? { page: "home", bot: b.id })).child(avatar(t, b, true))
    .child(clip(b.name + "  /  #" + p.path.n)).when(!!i, el => el.child(pill(t, i.status))));
  if (error) body.child(note(t, error, t.blocked));
  if (!i) return;
  const heading = text => note(t, text).font_semibold();
  body.child(div().text_size(14).font_semibold().child(i.title));
  if (i.description) body.child(div().text_color(t.muted).child(i.description));
  body.child(heading("Done means")).child(div().child(i.doneMeans));
  if (i.closedAt) body.child(note(t, [stamp(i.closedAt), i.closeNote].filter(Boolean).join(" · ")));
  if (i.waiting) body.child(wait(t, b, i, value.rules));
  if (i.links) body.child(heading("Links")).children(i.links.map(({ kind, ref }, k) => target(p, t, b, "link-" + k, kind, ref)));
  body.children(workerRows(p, t, b, i));
  if (i.ask) body.child(question(p, t, b, i));
  else if (p.answers.get(b.id + "-" + i.n)?.error === changed) body.child(note(t, changed, t.blocked));
  body.child(heading("Activity")).children(i.events.map((e, k) => activity(p, t, b, e, k)));
  body.child(field(t, "comment", p.comment, "Add a comment"));
  const act = (action, text) => button(t, action, text, (_e, cx) => change(p, cx, b, i, action), { disabled: !!p.busy });
  const actions = row().flex_wrap().gap(6).child(act("comment", row().gap(6).child(svg("mods/herdr-bots/chat.svg").size(14)).child("Comment")));
  if (i.closedAt) actions.child(act("set", "Reopen"));
  else actions.child(act("done", "Mark done")).child(act("cancel", "Drop item…").text_color(t.blocked));
  if (!p.confirm?.action) body.child(actions);
  else {
    const { action, once, workers } = p.confirm, drop = action === "cancel";
    const confirm = card(t, true).role("alert_dialog").child(heading(drop ? "Drop this item?" : "Mark this item done?"));
    if (once.length) confirm.child(note(t, "This also cancels " + once.map(r => "“" + r.name + "”").join(", ") + ".", t.blocked));
    if (workers.length) confirm.child(note(t, (workers.length === 1 ? "Worker " : "Workers ") + workers.join(", ") + " will stay open.", t.blocked));
    if (drop) confirm.child(field(t, "reason", p.reason, "Reason"));
    body.child(confirm.child(row().child(button(t, "dismiss", "Cancel", () => {
      p.confirm = null;
      p.reason.set_value("");
      p.error = "";
    })).child(button(t, "confirm", drop ? "Drop item" : "Mark done", (_e, cx) => change(p, cx, b, i, action, true),
      { kind: drop ? "danger" : "primary", disabled: !!p.busy }))));
  }
  body.child(row().gap(4)
    .child(clip("Created " + stamp(i.createdAt) + " · Updated " + stamp(i.updatedAt)).text_size(11.5).text_color(t.dim))
    .child(target(p, t, b, "source", "conversation", i.chat.conversation).max_w(96).flex_1()));
}
