import { div, svg } from "gpui-kit";
import { Switch, v_flex } from "gpui-base";
import { readTextFile, writeTextFile } from "herdr";
import { chip, supports } from "./agents.js";
import { feed } from "./button.js";
import { cli, desktop, root, runDoctor } from "./cli.js";
import { MODS } from "./contracts.js";
import { active, removal } from "./forms.js";
import { onMain } from "./navigation.js";
import { openFile } from "./open.js";
import { available, count, duration, explain, gone, resetTime, runTitle, stamp, verdict, waiting } from "./state.js";
import { button, field, iconButton, note, plural } from "./ui.js";
import { badge, clip, doctorReport, dot, icon, pill, row, trust } from "./widgets.js";

const heading = (t, text) => note(t, text, t.dim).font_semibold();
const line = t => div().h(1).flex_none().bg(t.border);
const stack = () => v_flex().flex_none().min_w(0).gap(6);
const errors = (d, t, key, inset = false) => d.errors[key]
  ? [note(t, d.errors[key], t.blocked).when(inset, el => el.px(12).pb(8))] : [];
const box = t => stack().gap(0).rounded(8).border_1().border_color(t.border);
const danger = (d, t, id, label, rule = null) => button(t, id, label, () => {
  d.errors.remove = "";
  d.confirm = removal(d.bot, rule);
}).text_color(t.blocked);

function toggle(t, id, label, on, change, disabled = false) {
  return Switch.new(id).checked(on).accessibility_label(label).flex_none().disabled(disabled)
    .when(!disabled, el => el.cursor_pointer().on_change((value, cx) => { change(value, cx); cx.notify(); }))
    .child(row().w(30).h(18).px(2).rounded_full().bg(on ? t.working : t.input)
      .when(on, el => el.justify_end()).child(div().size(14).rounded_full().bg(t.background)));
}

function input(d, t, key, title, hint = "") {
  return stack().gap(4).child(note(t, title, t.dim)).when(!!hint, el => el.child(note(t, hint)))
    .child(field(t, key, d[key], title)).children(errors(d, t, key));
}

function signIn(d, t, agent, review) {
  const { status, login, action, error } = d.signIns.get(agent);
  const message = {
    checking: "Checking sign-in…", signed_in: "Signed in", not_required: "No sign-in required", signed_out: action || `Sign in with ${login}.`,
    not_installed: "Not installed", error: "Couldn’t check sign-in.",
    unavailable: "Sign-in status unavailable." + (login ? ` Sign in with ${login} in ${d.spec(agent).name}.` : ""),
  }[status];
  const ready = status === "signed_in" || status === "not_required";
  return row().child(note(t, message, ready ? t.done : status === "checking" ? t.muted : t.ansi3)
    .role("status").when(!!error, el => el.tooltip(error)))
    .when(status !== "checking" && !ready, el =>
      el.child(button(t, review ? "retry-review-sign-in" : "retry-sign-in", "Retry", (_e, cx) => d.checkSignIn(cx, agent))));
}

function profile(d, t, review = false) {
  const block = stack().children(errors(d, t, "specs"));
  const creating = d.section === "new";
  if (!d.busy.has("specs") && (d.errors.specs || creating && !d.fields.agent))
    block.child(row().child(button(t, "retry-agents", "Retry", (_e, cx) => d.loadAgents(cx))));
  if (!d.specs) return block;
  const p = review ? d.reviewer : d.fields;
  const spec = d.spec(p.agent), role = review ? "reviewer" : "bot";
  const id = review ? "review" : "profile", owner = review ? "Reviewer" : "Bot";
  const key = review ? "review" : "agent";
  const options = d.agentChoices(creating ? null : (review ? d.bot.tidy.review : d.bot.agent).agent);
  const title = review ? creating ? "Reviewer agent" : "Reviewer" : "Agent";
  const choices = row().gap(4).flex_wrap().role("radio_group").accessibility_label(title);
  for (const a of options) {
    if (!supports(a, role)) continue;
    choices.child(!a.installed ? note(t, a.name + " · Not installed")
      : chip(t, review ? "review-" + a.key : a.key, a.name, p.agent === a.key, cx => p.choose("agent", a.key, cx)));
  }
  const agents = row().flex_wrap().child(note(t, title, t.dim).w(review && creating ? 108 : 52)).child(choices);
  if (creating && p.agent && (!review || p.agent !== d.fields.agent)) agents.child(signIn(d, t, p.agent, review));
  block.child(agents);
  if (!review) {
    for (const a of options) {
      if (!supports(a, role)) block.child(note(t, a.name + " · " + a.unavailable.bot));
      else if (!creating && d.bot.tidy.on && a.unavailable.writer)
        block.child(note(t, a.name + " · Selecting this agent turns off nightly tidy-up. " + a.unavailable.writer, t.ansi3));
    }
  }
  if (spec && !spec.hasLimits) block.child(note(t, spec.autoContinue
    ? "Usage limits are unavailable for this agent." : "No usage checks or automatic resume.", t.ansi3));
  else if (!review && spec && !spec.autoContinue) block.child(note(t, "Interrupted requests won’t resume automatically.", t.ansi3));
  if (!creating) {
    if (spec?.installed && supports(spec, role)) block.child(p.render(t, id, owner, spec));
    else if (p.agent) block.child(note(t, "Saved profile · " + [p.agent, p.profile.model, p.profile.effort].filter(Boolean).join(" · ")));
    return block.children(errors(d, t, key));
  }
  block.child(note(t, review ? "Checks memory edits. Follows the bot’s agent and model until you change it."
    : "Runs Home Chat and automations on this computer."));
  if (!spec) return block;
  const error = d.errors[key];
  const modelError = /^(review )?model /.test(error) && error;
  const effortError = /^(review )?effort /.test(error) && error;
  if (error && !modelError && !effortError) block.child(note(t, error, t.blocked));
  return block.child(p.render(t, id, owner, spec, {
    model: review ? "Used only for the memory review." : "Choose a model or use the agent’s settings.",
    effort: review ? "How much effort to spend checking memory edits." : "Higher levels can take longer and use more of your plan.",
    modelError, effortError,
  }));
}

function startingPoint(d, body, t) {
  const choices = row().flex_wrap().gap(12).items_stretch().role("radio_group").accessibility_label("Starting point");
  for (const item of d.templates) {
    const picked = d.template === item;
    const id = item.id ? "template-" + item.id : "from-scratch";
    choices.child(stack().w("49%").flex_grow_1().min_h(122).p(14).rounded(9).bg(picked ? t.selected : t.background)
      .border_1().border_color(picked ? t.accent : t.border).hover(s => s.border_color(t.accent))
      .id(id).role("radio_button").aria_selected(picked).cursor_pointer()
      .on_click((_e, cx) => { d.template = item; cx.notify(); })
      .child(row().font_semibold().child(clip(item.name)).when(picked, el => el.child(note(t, "✓", t.accent))))
      .child(div().text_color(t.muted).child(item.description)));
  }
  body.child(note(t, "Start from scratch or choose a template. The bot tests the automation with you before turning it on."))
    .child(choices).children(errors(d, t, "templates"));
  const retry = () => button(t, "retry-templates", "Retry", (_e, cx) => d.loadTemplates(cx), { disabled: d.busy.has("templates") });
  if (d.template.id) {
    const checks = box(t);
    for (const [i, r] of d.template.requirements.entries()) {
      if (i) checks.child(line(t));
      checks.child(row().px(12).py(9).tooltip(r.hint)
        .child(note(t, r.ok ? "✓" : "!", r.ok ? t.done : t.ansi3).w(12)).child(r.name)
        .child(div().flex_1()).when(!r.ok, el => el.child(note(t, r.hint, t.ansi3)))
        .child(note(t, r.ok ? "Ready" : "Needs setup")));
    }
    body.child(row().justify_between().child(heading(t, "Requirements for " + d.template.name)).child(retry()))
      .child(checks).child(note(t, "You can finish setup in Home Chat before the trial."));
  } else if (d.errors.templates) body.child(row().child(retry()));
}

export function newBot(d, body, t) {
  const footer = stack().border_t_1().border_color(t.border).px(16).py(12);
  if (d.step === 1) {
    startingPoint(d, body, t);
    return footer.child(row().justify_end()
      .child(button(t, "cancel", "Cancel", () => d.close()))
      .child(button(t, "next", "Next", (_e, cx) => { d.step = 2; d.loadModels(cx); d.name.focus(); }, { kind: "primary" })));
  }
  if (d.created) body.child(note(t, "Bot created. Open Home Chat to finish setup."));
  else {
    body.gap(10).child(row().gap(14).items_start()
      .child(input(d, t, "name", "Name", "Shown in Bots and chat. You can rename it later.").w(244))
      .child(input(d, t, "slug", "Folder name", "Permanent folder and CLI name. Use 1–20 characters (a–z, 0–9, -). Start with a letter or digit.")
        .flex_1().child(note(t, "~/.local/share/herdr-bots/bots/" + (d.slug.value() || "<slug>")))))
      .child(input(d, t, "purpose", "Purpose · optional", "What should this bot do? You can edit this in SOUL.md later."))
      .child(profile(d, t));
    if (d.fields.agent) {
      const reason = d.tidyReason();
      const night = stack().child(heading(t, "Nightly tidy-up"));
      if (reason) night.child(note(t, "Off · " + reason, t.ansi3));
      if (supports(d.spec(d.fields.agent), "writer")) {
        night.child(note(t, "At 3 AM local time, the bot can update memory. A second run checks and fixes the changes. Both use your plan."));
        if (d.changeReview || !d.reviewer.agent) night.child(profile(d, t, true));
        else {
          const { agent, model, effort } = d.reviewer.profile;
          const name = d.spec(agent).name;
          night.child(row().child(clip([name, model || "Agent default", effort || "Agent default"].join(" · ")))
            .child(button(t, "change-review", "Change", () => { d.changeReview = true; })));
        }
      }
      body.child(line(t)).child(night);
    }
    footer.child(trust(t, root() + "/bots/" + (d.slug.value() || "<slug>")));
    if (!d.fields.agent && !d.errors.specs) footer.child(note(t, d.specs
      ? "Install " + d.botNames.join(" or ") + " and enable it in Agents." : "Checking installed agents…", t.ansi3));
  }
  footer.children(errors(d, t, "chat"));
  const { login, action } = d.signIns.get(d.fields.agent) ?? {};
  return footer.child(row().when(!d.created, el => el.child(button(t, "back", "Back", (_e, cx) => {
    d.step = 1; d.loadModels(cx); d.handle.focus();
  }, { disabled: d.busy.has("chat") }))).child(div().flex_1())
    .when(!d.created && !!(action || login), el => el.child(note(t, action || `Sign in with ${login}.`, t.ansi3)))
    .child(button(t, "cancel", "Cancel", () => d.close()))
    .child(button(t, "create", d.created ? "Open chat" : "Create and open chat", (_e, cx) => d.create(cx),
      { kind: "primary", disabled: !d.fields.agent || d.busy.has("chat") })));
}

function doctor(d, t) {
  const busy = d.busy.has("doctor");
  const check = (cx, fix = false) => d.action(cx, "doctor", async () => {
    d.report = await runDoctor(d.bot?.id, fix);
  });
  return stack().child(button(t, "doctor", "Run doctor", (_e, cx) => check(cx), { disabled: busy }).self_start())
    .when(!!d.report, el => el.child(doctorReport(t, d.report, cx => check(cx, true), busy)))
    .children(errors(d, t, "doctor"));
}

function sourceStatus(t, { status }) {
  return status === "ok" ? badge("Connected", t.done)
    : badge(status === "conflict" ? "Telegram conflict" : "Connection failed", t.blocked);
}

function sourceMessage(body, t, source) {
  if (source.message) body.child(note(t, source.message, t.blocked));
  if (source.retryAt) body.child(note(t, "Retry at " + stamp(source.retryAt)));
}

export function general(d, body, t) {
  const daemon = feed.status?.daemon;
  body.child(row().justify_between().child(heading(t, "Daemon"))
    .child(button(t, "terminal", "Open terminal", (_e, cx) =>
      d.action(cx, "terminal", () => d.terminal(feed.terminal, MODS.bots)), { disabled: !feed.terminal })))
    .children(errors(d, t, "terminal"));
  if (feed.error || feed.problem) body.child(note(t, feed.error || feed.problem, t.blocked));
  if (feed.stopped || feed.starting || !daemon)
    body.child(note(t, feed.stopped ? "Bots daemon stopped" : "Starting Bots…", feed.stopped ? t.blocked : t.muted));
  if (daemon) {
    const age = Math.max(0, Math.floor((Date.now() - Date.parse(daemon.tickAt)) / 1000));
    body.child(row().flex_wrap().child(dot(feed.stopped ? t.blocked : t.done)).child(MODS.bots)
      .child(note(t, `${daemon.version} · PID ${daemon.pid} · last tick ${age}s ago`)))
      .child(line(t)).child(heading(t, "Sources"));
    const show = (title, source) => {
      body.child(row().child(clip(title)).child(sourceStatus(t, source)));
      sourceMessage(body, t, source);
    };
    show("Herdr", daemon.sources.herdr);
    for (const b of feed.status.bots) if (b.telegram) show("Telegram · " + b.name, daemon.sources.telegram[b.id]);
  }
  body.child(line(t)).child(heading(t, "Data folder")).child(div().child("~/.local/share/herdr-bots/")).child(doctor(d, t));
}

export function channels(d, body, t) {
  const b = d.snapshot, tg = b.telegram, request = tg?.request;
  const source = feed.status.daemon.sources.telegram[b.id];
  const head = row().child(div().font_semibold().child("Telegram"));
  if (tg && (tg.owner || source.status !== "ok")) head.child(sourceStatus(t, source));
  head.child(div().flex_1());
  if (!tg) head.child(button(t, "connect", "Connect…", () => {
    d.close();
    // Let the editor finish or cancel the switch before starting the terminal.
    onMain([MODS.bots + ".connect_" + b.id]);
  }));
  else head.child(button(t, "disconnect", "Disconnect…", () => {
    d.errors.remove = d.errors.channels = "";
    d.confirm = { title: "Disconnect @" + tg.name + "?", text: "Stop Telegram delivery and delete the stored token.",
      disconnect: tg.binding };
  }).text_color(t.blocked));
  body.py(20).gap(18).child(head);
  if (tg) sourceMessage(body, t, source);
  const group = box(t);
  if (tg?.owner) {
    const field = (label, value) => row().px(12).h(40).justify_between().child(label).child(value);
    const title = "Night tidy-up summary";
    group.child(field("Bot", note(t, "@" + tg.name))).child(line(t))
      .child(field("Owner", note(t, tg.ownerName + " · ID " + tg.owner))).child(line(t))
      .child(field("Token", note(t, tg.storage === "keychain" ? "macOS Keychain" : "Private file (0600)"))).child(line(t))
      .child(field(title, toggle(t, "telegram-tidy", title, tg.tidy, (on, cx) => d.telegram(cx, tg.binding, on))));
  } else {
    const step = (done, title, hint) => row().px(12).py(10).gap(12)
      .child(done ? note(t, "✓", t.done).w(16) : row().w(16).justify_center().child(dot(t.ansi3)))
      .child(stack().flex_1().child(title).child(note(t, hint)));
    group.child(step(tg, "Enter the token from @BotFather", "Paste it in the bot’s terminal. Your input stays hidden."))
      .child(line(t)).child(step(request, tg ? "Send /start to @" + tg.name : "Send /start to your bot",
        request ? "Message received at " + stamp(request.at) + "." : "Use a private chat in Telegram."));
    if (request) group.child(line(t)).child(step(false, "Confirm your Telegram account", request.name + " · ID " + request.user)
      .child(button(t, "owner", "This is me", (_e, cx) => d.action(cx, "owner", async () => {
        await cli("connect telegram", "-bot", b.id, "-owner", String(request.user));
        Object.assign(tg, { owner: request.user, ownerName: request.name, chat: request.chat });
        delete tg.request;
      }), { kind: "primary", disabled: d.busy.has("owner") }))).children(errors(d, t, "owner", true));
  }
  body.child(group);
}

export function overview(d, body, t) {
  const b = d.bot, path = root() + "/bots/" + b.slug;
  body.child(row().items_start().gap(14).child(input(d, t, "name", "Name").w(224))
    .child(stack().gap(4).flex_1().child(note(t, "Folder", t.dim))
      .child(row().child(clip("~/.local/share/herdr-bots/bots/" + b.slug).h(30).px(8).py(6).text_size(12).text_color(t.muted)
        .rounded(7).border_1().border_color(t.input).bg(t.background))
        .child(button(t, "finder", "Show in Finder", (_e, cx) => d.action(cx, "folder", () => desktop(path)))))
      .children(errors(d, t, "folder"))))
    .child(stack().gap(9).child(heading(t, "Session defaults"))
      .child(note(t, "Applies to new chats and separate runs.")).child(profile(d, t))
      .when(!!d.notice, el => el.child(note(t, d.notice, t.ansi3).role("status"))))
    .child(box(t).child(row().px(12).h(40).justify_between().child("Automations on")
      .child(toggle(t, "paused", "Automations on", !b.paused, (on, cx) => d.save(cx, "paused", !on))))
      .children(errors(d, t, "paused", true)).child(line(t))
      .child(row().px(12).h(46).child("Home Chat")
        .child(div().flex_1()).child(button(t, "chat", "Open chat", (_e, cx) => d.action(cx, "chat", () => d.chat(b)))))
      .children(errors(d, t, "chat", true)))
    .child(stack().gap(9).child(heading(t, "Files")).child(row().gap(6).flex_wrap()
      .children(["SOUL.md", "MEMORY.md", "AGENTS.md"].map(title => button(t, title, "Open " + title, () => {
        d.close();
        openFile(b, title);
      })))
      .child(button(t, ".mcp.json", "Open .mcp.json", (_e, cx) => d.action(cx, ".mcp.json", async () => {
        await cli("show", "-bot", b.id);
        const file = path + "/.mcp.json";
        if (await readTextFile(file) === null) await writeTextFile(file, '{\n  "mcpServers": {}\n}\n', null);
        openFile(b, ".mcp.json");
        d.close();
      }))).child(note(t, "Claude Code", t.dim))).children(errors(d, t, ".mcp.json")))
    .child(stack().gap(9).child(heading(t, "Diagnostics")).child(doctor(d, t)))
    .child(row().child(danger(d, t, "delete", "Delete bot…")));
}

function tidyResult(t, title, r) {
  const elapsed = duration({ startedAt: r.startedAt, endedAt: r.at });
  const when = elapsed ? stamp(r.startedAt) + " – " + stamp(r.at, r.startedAt) + " · " + elapsed : r.at && stamp(r.at);
  const limits = r.limitNote && !/^\d{4}-/.test(r.limitNote) ? r.limitNote.match(/unknown reset|\S+/g) : [];
  const info = [r.reason ? explain(r.reason, r.limitNote) : r.review && verdict(r.review),
    ...limits.map(reason => explain(reason))].filter(Boolean).join(" · ");
  return row().px(12).py(10).child(note(t, when ? title + " · " + when : title)).child(pill(t, r.status))
    .when(!!info, el => el.child(note(t, info).flex_1()));
}

function fileHistory(d, body, t) {
  body.child(row().id("history").cursor_pointer().on_click((_e, cx) => { d.toggleHistory(cx); cx.notify(); })
    .child(heading(t, "History")).child(svg(icon(d.historyOpen ? "chevron-down" : "chevron-right")).size(13).text_color(t.dim)));
  if (!d.historyOpen) return;
  body.children(errors(d, t, "history"));
  if (d.errors.history || d.busy.has("history")) return;
  const entries = d.history.entries;
  if (!entries) return;
  if (!entries.length) return body.child(note(t, "No results"));
  if (d.history.runError) body.child(note(t, d.history.runError, t.blocked));
  const authors = { bot: "Bot", owner: "You", undo: "Undo", "tidy-up": "Tidy-up" };
  const list = box(t);
  for (const r of entries) {
    if (r !== entries[0]) list.child(line(t));
    const main = row().gap(6).child(note(t, stamp(r.time), t.dim).w(88))
      .child(div().w(64).font_semibold().child(authors[r.author])).child(clip(r.paths.join(", ")).text_size(12));
    if (r.run || r.session) {
      const valid = r.run ? d.history.runs?.has(r.run) : available(r.time, 90);
      main.child(note(t, r.run ? runTitle(r) : "Home Chat", valid ? t.working : t.dim).id("source-" + r.id)
        .when(valid, el => el.cursor_pointer().on_click(() => d.journal(r.run, r.session)))
        .when(!valid, el => el.tooltip(r.run && d.history.runError || gone)));
    }
    const details = d.history.controls(t, r, main);
    list.child(stack().px(12).py(7).child(main).children(details));
  }
  body.child(list);
}

export function memory(d, body, t) {
  const b = d.bot, { chars, lines } = b.memory, { on, nextAt, last } = b.tidy;
  const trial = d.tidyRun, reason = d.tidyReason();
  const disabled = !d.specs || !!reason || d.busy.has("review") || d.busy.has("agent");
  const size = `${count(chars)} / 6,000 characters · ${plural(lines, "line")}`;
  body.child(stack().gap(8).child(row().child(div().font_semibold().child("MEMORY.md"))
    .child(note(t, size)).child(div().flex_1()).child(button(t, "MEMORY.md", "Open MEMORY.md", () => {
      d.close();
      openFile(b, "MEMORY.md");
    })))
    .child(div().h(5).rounded_full().bg(t.selected)
      .child(div().h_full().w(`${Math.min(chars / 60, 100)}%`).rounded_full().bg(chars > 6000 ? t.ansi3 : t.working))));
  const group = box(t).child(row().px(12).h(46)
    .child(toggle(t, "tidy", "Nightly tidy-up", on, (value, cx) => d.save(cx, "tidy", value), disabled))
    .child(div().font_semibold().child("Nightly tidy-up"))
    .when(on && !!nextAt, el => el.child(note(t, "Next · " + stamp(nextAt))))
    .child(div().flex_1()).child(button(t, "tidy-now", "Tidy now", (_e, cx) => d.tidy(cx),
      { disabled: disabled || !!d.errors.review || d.busy.has("tidy-now") || !!trial && active(trial), tooltip: reason })))
    .when(!!reason, el => el.child(note(t, reason, t.ansi3).px(12).pb(8)))
    .children(errors(d, t, "tidy", true)).children(errors(d, t, "tidy-now", true)).children(errors(d, t, "poll-tidy", true));
  if (trial && trial.id !== last?.run) group.child(line(t)).child(tidyResult(t, "Tidy now", active(trial) ? trial : trial.tidy));
  if (last) group.child(line(t)).child(tidyResult(t, "Last", last));
  body.child(group.child(line(t)).child(profile(d, t, true).px(12).py(10)));
  fileHistory(d, body, t);
}
