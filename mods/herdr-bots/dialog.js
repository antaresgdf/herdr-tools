import { div } from "gpui-kit";
import { InputState, v_flex } from "gpui-base";
import { closeOverlay, knownAgents, run, shared, setShared, terminals } from "herdr";
import { ModelCatalog, ModelEffort, supports } from "./agents.js";
import { feed } from "./button.js";
import { DEFAULT, DISABLED, visibleAgents } from "./catalog.js";
import { botModels, cli } from "./cli.js";
import { MODS } from "./contracts.js";
import { automations, draftKey, Editor, keep } from "./automations.js";
import { active, nameError, profileArgs, rulesFor, slugError } from "./forms.js";
import { FileHistory } from "./history.js";
import { closeTerminals, openBot, openChat, showPanel } from "./open.js";
import { channels, general, memory, newBot, overview } from "./settings.js";
import { failure, gone, KEYS, live, runTitle } from "./state.js";
import { button, iconButton, note, spinner, tabs } from "./ui.js";
import { avatar, clip, icon, row } from "./widgets.js";

const sections = [{ id: "overview", label: "Overview" }, { id: "automations", label: "Automations" },
  { id: "memory", label: "Memory" }, { id: "channels", label: "Channels" }];

export class Dialog {
  constructor({ section, bot, overlay, rule }, cx) {
    this.section = section === "tidy" ? "memory" : section;
    this.overlay = overlay;
    this.handle = cx.focus_handle();
    this.handle.focus();
    this.busy = new Set();
    this.errors = {};
    if (section === "general") return;
    this.pending = {};
    this.name = InputState.new();
    this.catalog = new ModelCatalog(args => botModels(this.bot, args));
    const changed = key => (cx, profile) => {
      if (!this.bot) this.errors[key] = "";
      this.loadModels(cx);
      if (this.bot) this.save(cx, key, profile);
    };
    this.fields = new ModelEffort(cx, this.catalog, changed("agent"));
    this.reviewer = new ModelEffort(cx, this.catalog, changed("review"), () => this.newReviewer());
    this.loadAgents(cx);
    if (section === "new") {
      this.step = 1;
      this.signIns = new Map();
      this.template = { id: "", name: "From scratch", description: "No automations. Tell the bot what to do in your first chat." };
      this.templates = [this.template];
      this.loadTemplates(cx);
      this.slug = InputState.new({ placeholder: "e.g. scout" });
      this.purpose = InputState.new();
      this.slug.on("change", (_e, cx) => {
        this.editedSlug = true;
        this.errors.slug = slugError(this.slug.value());
        cx.notify();
      });
      this.name.on("change", (_e, cx) => {
        const name = this.name.value();
        this.errors.name = nameError(name);
        if (!this.editedSlug) {
          this.slug.set_value(name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-/, "").slice(0, 20).replace(/-$/, ""));
          this.errors.slug = name.trim() ? slugError(this.slug.value()) : "";
        }
        cx.notify();
      });
      return;
    }
    this.rule = rule ?? null; // the open automation
    this.editor = null;
    this.menu = null;
    this.query = InputState.new({ placeholder: "Search automations" });
    this.query.on("change", (_e, cx) => cx.notify());
    this.details = {};
    this.trials = {};
    this.name.on("submit", (_e, cx) => this.rename(cx));
    this.name.on("blur", (_e, cx) => this.rename(cx));
    const load = async cx => {
      const b = this.snapshot = feed.status.bots.find(x => x.id === bot);
      if (!b) throw new Error(gone);
      const data = await cli("show", "-bot", b.id);
      this.bot = data;
      this.name.set_value(data.name);
      this.fields.set(data.agent);
      this.reviewer.set(data.tidy.review);
      this.loadModels(cx);
      this.history = new FileHistory(data, this);
      if (section === "tidy" && !data.tidy.unavailable && feed.tidyOverlay !== overlay) {
        feed.tidyOverlay = overlay;
        this.tidy(cx);
      } else if (this.section !== "memory") await this.load();
      this.resume(cx);
    };
    if (feed.status) this.action(cx, "load", load);
    else this.waiting = load;
  }

  action(cx, key, task) {
    if (this.busy.has(key)) return;
    this.busy.add(key);
    this.errors[key] = "";
    cx.spawn(async cx => {
      try { await task(cx); }
      catch (e) { this.errors[key] = failure(e, key); }
      this.busy.delete(key);
      cx.notify();
    });
    cx.notify();
  }

  // Herdr calls it for any way out, a click beside the window included.
  dispose() {
    if (this.disposed) return;
    this.disposed = true;
    keep(this);
    this.catalog?.close();
  }

  close() {
    this.dispose();
    closeOverlay(this.overlay);
  }

  leave() {
    this.close();
    showPanel({ page: "list" });
    run(MODS.bots + ".refresh");
  }

  escape() {
    if (this.confirm) this.confirm = null;
    else if (this.menu) this.menu = null;
    else if (this.section === "automations" && this.editor) {
      if (this.editor.dirty()) this.confirm = { title: "Discard your changes?", text: "The automation stays as it was saved.", discard: true };
      else this.compose(null);
    } else if (this.section === "automations" && this.rule) this.back();
    else if (this.section === "overview" && this.bot && this.name.value() !== this.bot.name) {
      this.name.set_value(this.bot.name);
      this.errors.name = "";
      this.handle.focus();
    } else this.close();
  }

  terminal(terminal, title, owner = "daemon") {
    if (!live(terminals(), terminal)) throw new Error(gone);
    this.close();
    openBot({ terminal, title, owner });
  }

  async chat(b) {
    const result = await cli("chat", "-bot", b.id);
    this.close();
    openChat(b, result.conversation);
  }

  loadAgents(cx) {
    this.action(cx, "specs", async cx => {
      this.allSpecs = await cli("agent ls");
      const known = await knownAgents({ on: null });
      this.specs = known.flatMap(({ key, installed }) => {
        const spec = this.allSpecs.find(s => s.key === key);
        return spec ? [{ ...spec, installed }] : [];
      });
      if (this.section === "new") {
        this.botNames = this.allSpecs.filter(s => supports(s, "bot")).map(s => s.name);
        const first = this.agentChoices().find(a => a.installed && supports(a, "bot"));
        if (first) this.fields.set({ agent: first.key });
      }
      this.loadModels(cx);
    });
  }

  agentChoices(saved = null) {
    const disabled = shared(DISABLED);
    const off = Array.isArray(disabled) ? disabled.filter(key => key !== saved) : [];
    return visibleAgents(this.specs, off, shared(DEFAULT));
  }

  loadTemplates(cx) {
    this.action(cx, "templates", async () => {
      this.templates = [this.templates[0], ...await cli("templates")];
      this.template = this.templates.find(t => t.id === this.template.id);
    });
  }

  checkSignIn(cx, agent) {
    const pending = { status: "checking" };
    this.signIns.set(agent, pending);
    cx.spawn(async cx => {
      const result = await cli("doctor", "-agent", agent).catch(e => ({ status: "error", error: failure(e) }));
      if (this.catalog.closed || this.signIns.get(agent) !== pending) return;
      this.signIns.set(agent, result);
      cx.notify();
    });
  }

  create(cx) {
    if (this.created) return this.action(cx, "chat", () => this.chat(this.created));
    const name = this.name.value(), slug = this.slug.value(), purpose = this.purpose.value();
    this.errors.name = nameError(name);
    this.errors.slug = slugError(slug);
    if (this.errors.name || this.errors.slug) return;
    this.action(cx, "chat", async () => {
      this.errors.agent = this.errors.review = "";
      const args = profileArgs(this.fields.profile);
      const review = this.reviewer.agent ? profileArgs(this.reviewer.profile, "-review-") : [];
      try {
        const template = this.template.id ? ["-template", this.template.id] : [];
        this.created = await cli("new", "-trust", "-name", name, ...args, ...(purpose ? ["-purpose", purpose] : []), "-tidy=" + !this.tidyReason(), ...review, ...template, slug);
      } catch (e) {
        const message = failure(e);
        if (/file exists/i.test(message)) this.errors.slug = "This folder name is already in use.";
        else if (/^review/i.test(message)) this.errors.review = message;
        else if (/^(model|effort|agent) /.test(message)) this.errors.agent = message;
        else throw e;
        return;
      }
      await this.chat(this.created);
    });
  }

  loadModels(cx) {
    if (!this.specs) return;
    if (this.section === "new") {
      const agents = this.step === 2 && this.fields.agent ? [this.fields.agent] : [];
      if (agents.length && !this.tidyReason()) agents.push(this.reviewer.agent);
      for (const key of this.signIns.keys()) if (!agents.includes(key)) this.signIns.delete(key);
      for (const key of agents) if (!this.signIns.has(key)) this.checkSignIn(cx, key);
      this.catalog.select(cx, this.specs, ...agents);
    } else if (this.bot && this.section === "overview") this.catalog.select(cx, this.specs, this.fields.agent);
    else if (this.bot && this.section === "memory" && supports(this.spec(this.reviewer.agent), "reviewer"))
      this.catalog.select(cx, this.specs, this.reviewer.agent);
    else if (this.section === "automations" && this.editor?.own) this.catalog.select(cx, this.specs, this.editor.agent.agent);
    else this.catalog.select(cx, this.specs);
  }

  spec(key) {
    return this.specs?.find(s => s.key === key);
  }

  tidyReason() {
    const writer = this.spec(this.bot ? this.bot.agent.agent : this.fields.agent);
    const review = this.spec(this.bot ? this.bot.tidy.review.agent : this.reviewer.agent);
    return writer?.unavailable.writer || (review ? review.unavailable.reviewer
      : this.bot?.tidy.unavailable || writer?.unavailable.reviewer);
  }

  // Until the first reviewer edit, follow the bot's agent and model, never its effort.
  newReviewer() {
    if (this.bot || !this.fields.profile || !supports(this.spec(this.fields.agent), "reviewer")) return null;
    const { agent, model } = this.fields.profile;
    const high = this.catalog.model(this.fields.profile)?.efforts?.some(e => e.id === "high");
    return { agent, ...(model ? { model } : {}), ...(high ? { effort: "high" } : {}) };
  }

  rename(cx) {
    const value = this.name.value();
    this.errors.name = nameError(value);
    if (value === (this.savingName ?? this.bot.name)) delete this.pending.name;
    else if (!this.errors.name) this.save(cx, "name", value);
    cx.notify();
  }

  // Serialize edits to each field while allowing the other fields to save independently.
  save(cx, key, value) {
    this.pending[key] = value;
    this.action(cx, key, async () => {
      while (key in this.pending) {
        const next = this.pending[key];
        delete this.pending[key];
        if (key === "name") this.savingName = next;
        const args = key === "name" ? ["-name", next] : key === "paused" || key === "tidy" ? [`-${key}=${next}`]
          : profileArgs(next, key === "review" ? "-review-" : "-");
        try {
          const b = await cli("set", "-bot", this.bot.id, ...args);
          if (key === "tidy") await this.readMemory();
          else if (key === "review") this.bot.tidy.review = b.tidy.review;
          else if (key === "agent") {
            this.bot.agent = b.agent;
            this.bot.tidy.on = b.tidy.on;
            if (b.notice) this.notice = b.notice;
          } else this.bot[key] = b[key];
        } catch (e) {
          if (!(key in this.pending)) throw e;
        } finally {
          if (key === "name") this.savingName = null;
        }
      }
    });
  }

  telegram(cx, binding, tidy = null) {
    const target = ["-bot", this.bot.id, "-binding", binding];
    this.action(cx, "channels", async () => {
      try {
        if (tidy === null) await cli("disconnect telegram", ...target);
        else await cli("set", ...target, "-telegram-tidy=" + tidy);
      } catch (e) {
        if (e.message === gone) return this.leave();
        if (e.code === 4) {
          this.confirm = null;
          const { telegram } = await cli("show", "-bot", this.bot.id);
          const b = this.snapshot;
          if (b?.telegram?.binding === binding) b.telegram = telegram && { ...telegram, storage: b.telegram.storage };
        }
        throw e;
      }
      if (tidy === null) this.confirm = null;
      const b = this.snapshot;
      if (b?.telegram?.binding !== binding) return;
      if (tidy === null) delete b.telegram;
      else b.telegram.tidy = tidy;
    });
  }

  remove(cx) {
    const { args, bot, disconnect, discard } = this.confirm;
    if (discard) {
      this.confirm = null;
      return this.compose(null);
    }
    if (disconnect) return this.telegram(cx, disconnect);
    const snapshot = this.snapshot;
    this.action(cx, "remove", async cx => {
      if (bot && /** @type {any} */ (shared("code.panel"))?.bot) setShared("code.panel", null);
      try { await cli(...args); }
      catch (e) {
        if (!bot || (e.message !== gone && !/UUID does not match/.test(e.message))) throw e;
      }
      if (bot) {
        closeTerminals(snapshot?.id === bot ? snapshot.active : [], bot);
        await feed.chat?.closeConversations(bot);
        return this.leave();
      }
      this.confirm = this.rule = null;
      this.action(cx, "load", () => this.load());
    });
  }

  async load() {
    if (this.section === "channels") return;
    if (this.section === "memory") return this.readMemory();
    const id = this.bot.id;
    const all = this.section === "automations";
    const [chats, list] = await Promise.all([cli("chats", "-bot", id, ...(all ? ["-all"] : [])), all && cli("automations list", "-bot", id)]);
    this.chats = chats;
    if (!all) return;
    this.rules = rulesFor(list, chats.runs);
    for (const rule of this.rules) if (rule.removed) {
      delete this.errors[rule.id];
      delete this.errors["run-" + rule.id];
    }
    const open = this.rules.find(r => r.id === this.rule);
    if (open) await this.detail(open);
  }

  async readMemory() {
    const data = await cli("show", "-bot", this.bot.id);
    this.bot.memory = data.memory;
    this.bot.tidy = data.tidy;
    if (data.tidy.on) this.notice = "";
  }

  toggleHistory(cx) {
    this.historyOpen = !this.historyOpen;
    if (this.historyOpen) this.action(cx, "history", () => this.history.load());
  }

  tidy(cx) {
    this.action(cx, "tidy-now", async cx => {
      const { id } = await cli("tidy", "-bot", this.bot.id);
      this.tidyRun = { id, status: "queued" };
      this.pollTidy(cx);
    });
  }

  pollTidy(cx) {
    this.action(cx, "poll-tidy", async () => {
      const { run } = await cli("chats show", "-bot", this.bot.id, "-view", "summary", "-run", this.tidyRun.id).catch(e => {
        if (e.message === gone) this.tidyRun = null;
        throw e;
      });
      this.tidyRun = run;
      if (!active(run)) await Promise.all([this.readMemory(), this.historyOpen && this.history.load()]);
    });
  }

  async detail(rule) {
    const args = ["-bot", this.bot.id, rule.id];
    const [current, runs] = await Promise.all([
      !rule.removed && cli("automations show", ...args), cli("automations runs", ...args),
    ]);
    if (current) Object.assign(rule, current);
    this.details[rule.id] = runs;
  }

  open(cx, id) {
    this.rule = id;
    this.menu = null;
    this.promptOpen = false;
    this.action(cx, "detail-" + id, () => this.detail(this.rules.find(r => r.id === id)));
  }

  back() {
    this.rule = this.menu = null;
  }

  running(rule) {
    return this.busy.has("run-" + rule.id) || !!this.trials[rule.id] && active(this.trials[rule.id]);
  }

  // compose opens the editor with its unfinished text, if any. Without cx it closes and forgets it.
  compose(cx, rule = null, template = null) {
    if (this.editor) {
      if (!cx) feed.drafts.delete(draftKey(this.bot.id, this.editor.rule?.id));
      this.editor.close();
    }
    this.editor = this.menu = null;
    this.restored = false;
    this.errors["save-rule"] = "";
    if (!cx) return;
    this.editor = new Editor(this, cx, rule);
    const draft = feed.drafts.get(draftKey(this.bot.id, rule?.id));
    if (template) this.editor.template(template, cx);
    else if (draft) {
      this.editor.restore(draft);
      this.editor.check(cx);
      this.restored = this.editor.dirty();
    }
    this.editor.name.focus();
    this.loadModels(cx);
  }

  // Automations reopens on what was left unfinished.
  resume(cx) {
    if (this.section !== "automations" || this.editor || this.rule || !this.rules) return;
    const prefix = draftKey(this.bot.id);
    for (const key of [...feed.drafts.keys()].filter(k => k.startsWith(prefix)).reverse()) {
      const id = key.slice(prefix.length), rule = this.rules.find(r => r.id === id && !r.removed);
      if (id && !rule) { feed.drafts.delete(key); continue; }
      this.rule = id || null;
      return this.compose(cx, rule);
    }
  }

  saveRule(cx) {
    const e = this.editor, id = e.rule?.id, args = e.args(), base = e.values();
    e.saving = true;
    this.action(cx, "save-rule", async cx => {
      let r;
      try { r = await cli("automations " + (id ? "edit" : "add"), "-bot", this.bot.id, ...args, ...id ? [id] : []); }
      catch (error) {
        e.saving = false;
        if (this.disposed) keep(this);
        throw error;
      }
      const typed = { base, values: e.values() }, more = e.changes(base).length > 0;
      if (this.disposed) {
        if (more) feed.drafts.set(draftKey(this.bot.id, r.id), typed);
        return;
      }
      this.rule = r.id;
      if (this.editor === e) this.compose(null);
      // Text typed meanwhile continues as an edit of the saved rule.
      if (more) {
        feed.drafts.set(draftKey(this.bot.id, r.id), typed);
        this.compose(cx, r);
      }
      this.action(cx, "load", () => this.load());
    });
  }

  // The text waits in Home Chat's field. The owner finishes and sends it.
  ask(cx, text) {
    this.menu = null;
    this.action(cx, "ask", async () => {
      const { conversation } = await cli("chat", "-bot", this.bot.id);
      feed.messages.set(this.bot.id, text);
      this.close();
      openChat(this.bot, conversation);
    });
  }

  edit(cx, rule, enabled) {
    this.action(cx, rule.id, async () => {
      await cli("automations edit", "-bot", this.bot.id, "-enabled=" + enabled, rule.id);
      await this.load();
    });
  }

  trial(cx, rule) {
    this.action(cx, "run-" + rule.id, async cx => {
      const { id } = await cli("automations run", "-bot", this.bot.id, rule.id);
      this.trials[rule.id] = { id, status: "queued" };
      this.poll(cx, rule);
    });
  }

  poll(cx, rule) {
    this.action(cx, "poll-" + rule.id, async () => {
      const { run } = await cli("chats show", "-bot", this.bot.id, "-view", "summary", "-run", this.trials[rule.id].id);
      this.trials[rule.id] = run;
      await this.load();
    });
  }

  journal(id, session = null) {
    this.close();
    showPanel({ page: "journal", bot: this.bot.id, ...(id ? { run: id } : { session }) });
  }

  openRun(cx, r) {
    const a = this.snapshot.active.find(a => a.run?.id === r.id);
    if (!a || r.status !== "running") return this.journal(r.id);
    this.action(cx, "detail-" + r.automation, () => this.terminal(a.terminal, this.bot.name + " · " + runTitle(r), this.bot.id));
  }

  render(t, cx) {
    shared(KEYS.botsTick);
    if (this.waiting && feed.status) {
      const load = this.waiting;
      this.waiting = null;
      this.action(cx, "load", load);
    }
    const b = this.bot;
    if (b) {
      this.snapshot = feed.status.bots.find(x => x.id === b.id);
      if (!this.snapshot && !this.confirm) { this.leave(); return div(); }
      const tick = feed.status.daemon.tickAt;
      if (this.tick !== tick) {
        if (this.tidyRun && active(this.tidyRun)) this.pollTidy(cx);
        const trials = this.rules?.filter(r => this.trials[r.id] && active(this.trials[r.id])) ?? [];
        for (const rule of trials) this.poll(cx, rule);
        if (this.tick && this.section === "automations" && this.rules && !this.confirm && !trials.length)
          this.action(cx, "poll-rules", () => this.load());
        this.tick = tick;
      }
    }
    const title = b?.name ?? (this.section === "new" ? "New bot" : "Bots settings");
    const header = row().h(48).px(16).border_b_1().border_color(t.border)
      .when(!!b, el => el.child(avatar(t, b)))
      .child(clip(title).max_w(220).text_size(14).font_semibold().flex_initial())
      .when(this.section === "new", el => el.child(note(t, this.step === 1 ? "1 of 2 · Choose a starting point" : "2 of 2 · " + this.template.name)))
      .when(!!b && !this.confirm, el => el.child(tabs(t, "bot-settings", sections, this.section, (id, cx) => {
        this.section = id;
        this.menu = null;
        this.loadModels(cx);
        this.action(cx, id, async cx => {
          await this.load();
          this.resume(cx);
        });
      }))).child(div().flex_1())
      .when([...this.busy].some(k => !k.startsWith("poll-")), el => el.child(spinner(t)))
      .child(iconButton(t, "close", icon("x"), "Close", () => this.close()));
    const body = v_flex().id("body-" + this.section + (this.step ?? "")).flex_1().min_h(0).p(16).gap(14).overflow_y_scrollbar();
    const error = this.errors.load || this.errors[this.section] || (this.section === "automations" && this.errors["poll-rules"]);
    if (this.waiting) body.child(note(t, "Loading…"));
    if (error) body.child(note(t, error, t.blocked));
    let footer;
    if (this.confirm) {
      const label = this.confirm.disconnect ? "Disconnect" : this.confirm.discard ? "Discard" : this.confirm.rule ? "Delete automation" : "Delete bot";
      body.role("alert_dialog").child(div().text_size(15).font_semibold().child(this.confirm.title))
        .child(div().child(this.confirm.text))
        .when(!!this.errors.remove, el => el.child(note(t, this.errors.remove, t.blocked)))
        .child(row().justify_end().child(button(t, "cancel", this.confirm.discard ? "Keep editing" : "Cancel", () => { this.confirm = null; }))
          .child(button(t, "remove", label, (_e, cx) => this.remove(cx), { kind: "danger" })));
    } else if (this.section === "general") general(this, body, t);
    else if (this.section === "new") footer = newBot(this, body, t);
    else if (b && this.section === "overview") overview(this, body, t);
    else if (b && this.section === "memory") memory(this, body, t);
    else if (b && this.section === "channels") channels(this, body, t);
    else if (this.rules) footer = automations(this, body, t);
    return v_flex().size_full().bg(t.popover).text_size(13).text_color(t.foreground)
      .id("settings").track_focus(this.handle).on_mouse_down("left", () => this.handle.focus())
      .on_key_down((e, cx) => { if (e.key === "escape") { this.escape(); cx.stop_propagation(); cx.notify(); } })
      .child(header).child(body).when(!!footer, el => el.child(footer));
  }
}
