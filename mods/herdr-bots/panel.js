import { div } from "gpui-kit";
import { InputState, v_flex } from "gpui-base";
import { checking, run, setShared, shared, terminals } from "herdr";
import { itemPage } from "./ask.js";
import { feed } from "./button.js";
import { cli, desktop, runDoctor, runFile } from "./cli.js";
import { MODS } from "./contracts.js";
import { active } from "./forms.js";
import { chats, home, journal, list } from "./home.js";
import { inbox, readCard } from "./inbox.js";
import { closeTerminals, dialog, openBot, openChat } from "./open.js";
import { failure, gone, KEYS, live, summary, updated } from "./state.js";
import { button, iconButton, note, spinner, split, tabs } from "./ui.js";
import { badge, card, doctorReport, dot, icon, link, row } from "./widgets.js";

export class Panel {
  comment = InputState.new({ placeholder: "Add a comment…" });
  reason = InputState.new({ placeholder: "Reason for dropping this item" });
  answers = new Map();

  go(path) {
    setShared(KEYS.botsView, path);
  }

  back(t, path) {
    return iconButton(t, "back", "←", "Back", () => this.go(path));
  }

  terminal(terminal, b, title = b.name) {
    if (live(terminals(), terminal)) openBot({ terminal, title, owner: b.id });
    else this.error = gone;
  }

  action(cx, task, done, refused = null) {
    if (this.busy) return;
    this.error = this.message = "";
    this.busy = task;
    cx.spawn(async cx => {
      try {
        const result = await task();
        if (this.busy === task) {
          if (this.path?.page !== "item") this.detail = null;
          done?.(result);
        }
      } catch (e) {
        if (this.busy === task) {
          if (refused) refused(failure(e));
          else this.error = failure(e);
        }
      } finally {
        if (this.busy === task) this.busy = null;
        cx.notify();
      }
    });
    cx.notify();
  }

  chat(b, cx, conversation = null) {
    if (conversation) return openChat(b, conversation);
    this.action(cx, () => cli("chat", "-bot", b.id), r => openChat(b, r.conversation));
  }

  newChat(b, cx) {
    this.action(cx, () => cli("chats new", "-bot", b.id), r => openChat(b, r.conversation));
  }

  stopWorker(b, w, cx) {
    this.action(cx, async () => {
      await cli("work stop", "-bot", b.id, w.terminal);
      closeTerminals([w]);
      const bot = feed.status.bots.find(x => x.id === b.id);
      const index = bot?.workers.findIndex(x => x.terminal === w.terminal);
      if (index >= 0) {
        if (bot.workers[index].status === "blocked") bot.needsYou--;
        bot.workers.splice(index, 1);
        feed.status = summary(feed.status, Date.now());
        setShared(KEYS.botsTick, Date.now());
      }
    }, () => { this.detail = this.confirm = null; });
  }

  doctor(b, cx, fix = false) {
    this.action(cx, () => runDoctor(b?.id, fix), report => { this.report = { b, report }; });
  }

  publish(item) {
    feed.status = updated(feed.status, item);
    setShared(KEYS.botsTick, Date.now());
  }

  files(t, run) {
    return (run?.result?.files ?? []).map(file => {
      const name = split(file)[1], path = runFile(run.id, file);
      return link(t, path, name, (_e, cx) => this.action(cx, () => desktop(path), null));
    });
  }

  load(cx, b, tick) {
    const { page, run, session, id, n } = this.path;
    const current = this.detail;
    if (current) {
      if (current.loading || current.tick === tick) return;
      const r = current.value?.run;
      if (page !== "home" && page !== "item" && page !== "chats" && !(r && active(r))) return;
    }
    let request;
    if (page === "home") request = async () => {
      const [items, rules] = await Promise.all([
        cli("item list", "-bot", b.id, "-brief", "-all"), cli("automations list", "-bot", b.id),
      ]);
      return { items, rules };
    };
    if (page === "item") request = async () => {
      const [item, rules, chats] = await Promise.all([
        cli("item show", "-bot", b.id, String(n)), cli("automations list", "-bot", b.id), cli("chats", "-bot", b.id, "-all"),
      ]);
      return { item, rules, chats };
    };
    if (page === "chats") request = () => cli("chats", "-bot", b.id, "-all");
    if (page === "journal") request = () => cli("chats show", "-bot", b.id,
      ...(run ? ["-view", "journal", "-run", run] : ["-session", session]));
    if (page === "inbox" && id) request = () => readCard(b, id, this.path.retry, current?.value?.item);
    if (!request) return;
    const detail = this.detail = { tick, loading: true, value: current?.value, error: "" };
    cx.spawn(async cx => {
      try {
        detail.value = await request();
        if (page === "item" && this.detail === detail) this.publish(detail.value.item);
      }
      catch (e) { detail.error = failure(e); }
      detail.loading = false;
      cx.notify();
    });
  }

  render(t, cx) {
    shared(KEYS.botsTick);
    const s = feed.status;
    const path = /** @type {any} */ (shared(KEYS.botsView) ?? { page: "list" });
    const key = JSON.stringify(path);
    if (this.key !== key) {
      this.key = key;
      this.path = path;
      this.busy = this.detail = this.menu = this.confirm = null;
      this.message = this.error = "";
      this.report = null;
      this.offsets = {};
      this.comment.set_value("");
      this.reason.set_value("");
      for (const draft of this.answers.values()) draft.input?.release();
      this.answers.clear();
      this.ask?.release();
      this.ask = null;
    }
    const { page, bot } = path;
    const b = s?.bots.find(b => b.id === bot);
    const missing = page === "gone" || (bot && !b);
    if (s && !missing && !checking()) this.load(cx, b, s.daemon.tickAt);
    const header = row().h(42).px(10).gap(3).border_b_1().border_color(t.border)
      .child(tabs(t, "sections", [{ id: "list", label: "Bots" }, { id: "inbox", label: row().gap(6).child("Inbox")
        .when(Boolean(s?.inbox.unread), el => el.child(badge(s.inbox.unread, t.working, true))) }],
      page === "inbox" ? "inbox" : "list", page => this.go({ page })))
      .child(div().flex_1()).when(Boolean(this.busy || this.detail?.loading), el => el.child(spinner(t)))
      .child(iconButton(t, "settings", icon("settings"), "Bots settings", () => dialog("general")))
      .child(iconButton(t, "new", icon("plus"), "New bot…", () => dialog("new")));
    const scroll = page === "inbox" && path.back ? JSON.stringify(path.back) : key + JSON.stringify(this.offsets);
    const body = v_flex().id("body-" + scroll).flex_1().min_h(0).p(12).gap(10).overflow_y_scrollbar();
    if (feed.error) body.child(note(t, feed.error, t.blocked));
    if (feed.problem) body.child(note(t, feed.problem, t.blocked));
    if (feed.stopped) body.child(card(t, true).child(row().child(dot(t.blocked)).text_color(t.blocked)
      .font_semibold().child("Bots daemon stopped").child(div().flex_1())
      .child(button(t, "start", "Start", () => run(MODS.bots + ".start")))));
    else if ((!s || feed.starting) && !feed.error) body.child(row().child(spinner(t)).child(note(t, "Starting Bots…")));
    if (!s || feed.stopped) body.child(button(t, "doctor-all", "Run doctor", (_e, cx) => this.doctor(null, cx)).self_start());
    if (this.error || this.message) body.child(note(t, this.error || this.message, this.error ? t.blocked : t.muted));
    if (this.report) {
      const { b, report } = this.report;
      body.child(doctorReport(t, report, cx => this.doctor(b, cx, true), !!this.busy));
    }
    if (s) {
      const source = s.daemon.sources.herdr;
      if (source.status === "error") body.child(note(t, "Connection failed · " + source.message, t.blocked));
      if (missing) body.child(row().child(this.back(t, { page: "list" })).child(note(t, gone)));
      else if (page === "list" || page === "pick") list(this, body, t, s.bots, page === "pick");
      else if (page === "home") home(this, body, t, b);
      else if (page === "item") itemPage(this, body, t, b);
      else if (page === "chats") chats(this, body, t, b);
      else if (page === "journal") journal(this, body, t, b);
      else if (page === "inbox") inbox(this, body, t, s);
    }
    return v_flex().size_full().bg(t.chrome).text_size(12.5).text_color(t.foreground).child(header).child(body);
  }
}
