// Generated from shared/agents.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Agent profiles and roles from ws agent ls -json.
import { div } from "gpui-kit";
import * as base from "gpui-base";
import { button, field, note } from "./ui.js";

const { v_flex, h_flex, InputState, Popover, ScrollHandle, Scrollbar } = base;
const DEFAULT = { id: "", name: "Agent default" };

/** @typedef {{ key: string, name: string, roles: string[], unavailable: Record<string, string>, modelFlags: boolean }} Spec */
/** @typedef {{ agent: string, model?: string, effort?: string }} Profile */

// Herdr can launch an unregistered Task command as is.
export function supports(spec, role) {
  return spec ? spec.roles.includes(role) : role === "task";
}

// chip is a small toggle; picked marks the chosen one.
export function chip(t, id, text, picked, onClick) {
  return div().id(id).px(8).h(24).flex().items_center().rounded(6).text_size(11.5)
    .role("radio_button").aria_selected(picked).cursor_pointer()
    .border_1().border_color(picked ? t.accent : t.input).bg(picked ? t.selected : t.background)
    .text_color(picked ? t.foreground : t.muted).hover((s) => s.bg(t.hover))
    .on_click((_e, cx) => { onClick(cx); cx.notify(); })
    .child(text);
}

// One dialog, one machine and folder. Share a pending request as long as
// at least one of the visible profiles still needs it.
export class ModelCatalog {
  constructor(read, machine = null) {
    this.read = read;
    this.machine = machine ?? "this computer";
    this.entries = new Map();
  }

  select(cx, specs, ...agents) {
    if (this.closed) return;
    for (const [key, entry] of this.entries) {
      if (entry.loading && !agents.includes(key)) this.entries.delete(key);
    }
    for (const { key, modelFlags } of specs) {
      if (modelFlags && agents.includes(key) && !this.entries.has(key)) this.refresh(cx, key);
    }
  }

  refresh(cx, key) {
    const pending = { loading: true };
    this.entries.set(key, pending);
    cx.spawn(async cx => {
      let reply;
      try { reply = await this.read(["agent", "models", "-agent", key, "-json"]); }
      catch (e) { reply = { error: e.message }; }
      if (this.entries.get(key) !== pending) return;
      this.entries.set(key, reply);
      cx.notify();
    });
  }

  close() {
    this.closed = true;
    this.entries.clear();
  }

  models(key) {
    const result = this.entries.get(key);
    return result && !result.loading && !result.code && !result.error ? result.models : null;
  }

  /** @param {Profile} profile */
  model({ agent, model }) {
    return this.models(agent)?.find(m => m.id === model);
  }
}

function title(item) {
  return [...new Set([item.name, item.id, item.resolved].filter(Boolean))].join(" · ");
}

const kept = (field, id) => `${field} ‘${id}’ isn’t listed. Kept until you change it.`;

// The search text and the highlighted row never enter the profile until confirmed.
export class ModelEffort {
  constructor(cx, catalog, changed, suggest = () => null) {
    this.catalog = catalog;
    this.changed = changed;
    this.suggest = suggest;
    this.draft = null;
    this.open = null;
    this.trigger = { model: cx.focus_handle(), effort: cx.focus_handle() };
    this.content = cx.focus_handle();
    this.scroll = ScrollHandle.new();
    this.search = InputState.new({ placeholder: "Search by name or ID" });
    this.search.on("change", (_e, cx) => {
      this.highlight(this.search.value().trim() ? 1 : 0);
      cx.notify();
    });
    this.search.on("submit", (_e, cx) => this.confirm(cx));
  }

  /** @returns {Profile | null} */
  get profile() {
    return this.draft ?? this.suggest();
  }

  get agent() {
    return this.profile?.agent ?? null;
  }

  set(profile) {
    this.draft = profile;
    this.open = null;
  }

  choose(key, value, cx) {
    const p = this.profile;
    if ((p?.[key] ?? "") === (value ?? "")) return;
    if (key === "agent") this.set(value ? { agent: value } : null);
    else {
      const model = key === "model" ? value : p.model;
      this.set({ agent: p.agent, ...(model ? { model } : {}), ...(key === "effort" && value ? { effort: value } : {}) });
    }
    this.changed(cx, this.profile);
  }

  get agentDefault() {
    return this.catalog.entries.get(this.agent)?.agentDefault;
  }

  get defaultModel() {
    const current = this.agentDefault;
    if (!current) return;
    const models = this.catalog.models(this.agent);
    return models?.find(m => m.id === current.model) ?? models?.find(m => m.resolved === current.model)
      ?? (current.efforts && { name: current.model, efforts: current.efforts });
  }

  get displayModel() {
    return this.profile.model ? this.catalog.model(this.profile) : this.defaultModel;
  }

  defaultOption(key) {
    const current = this.agentDefault;
    const value = key === "model" ? current?.model : !this.profile.model && current?.effort;
    if (!value) return DEFAULT;
    const name = key === "model" ? this.defaultModel?.name : null;
    return { id: "", name: DEFAULT.name + " · " + (name || value) };
  }

  options(key) {
    const first = this.defaultOption(key);
    if (key === "effort") return [first, ...(this.displayModel?.efforts ?? [])];
    const text = this.search.value().trim(), query = text.toLowerCase();
    const models = this.catalog.models(this.agent) ?? [];
    const rows = models.filter(m => m.name.toLowerCase().includes(query) || m.id.toLowerCase().includes(query));
    if (text && !models.some(m => m.id === text)) rows.push({ id: text, name: `Use “${text}”`, manual: true });
    return [first, ...rows];
  }

  highlight(index, items = this.options(this.open)) {
    this.highlighted = items[index];
    this.index = index;
    this.scroll.scroll_to_item(index);
  }

  toggle(key, open, cx) {
    this.open = open ? key : null;
    if (open) {
      this.search.set_value("");
      const items = this.options(key);
      this.highlight(Math.max(0, items.findIndex(item => item.id === this.profile[key])), items);
    }
    cx.notify();
  }

  confirm(cx, item = this.highlighted) {
    const key = this.open;
    this.open = null;
    this.trigger[key].focus();
    this.choose(key, item.id, cx);
    cx.notify();
  }

  menu(t, id, label, key) {
    const model = key === "model", items = this.options(key), selected = this.profile[key] ?? "";
    const list = id + "-list";
    const index = items.findIndex(item => item.id === this.highlighted.id);
    if (index >= 0 && index !== this.index) this.highlight(index, items);
    return v_flex().id(id + "-menu").w(360).p(6).gap(5).rounded(8).border_1().border_color(t.border)
      .bg(t.popover).text_color(t.foreground).text_size(12).track_focus(this.content)
      .on_key_down((e, cx) => {
        if (e.key === "tab") return this.toggle(key, false, cx);
        if (e.keystroke === "up" || e.keystroke === "down") {
          this.highlight((this.index + (e.key === "up" ? -1 : 1) + items.length) % items.length, items);
        } else if (e.key === "escape") {
          this.open = null;
          this.trigger[key].focus();
        } else if (!model && e.key === "enter") this.confirm(cx);
        else return;
        cx.stop_propagation();
        cx.notify();
      })
      .when(model, el => el.child(field(t, id + "-search", this.search, label)
        .on_size_change(() => { if (this.open === "model") this.search.focus(); })))
      .child(v_flex().relative()
        .child(v_flex().id(list).role("list_box").accessibility_label(label)
          .max_h(230).pr(8).overflow_y_scroll().track_scroll(this.scroll)
          .children(items.map((item, i) => {
            const chosen = item.id === selected;
            const name = item.manual ? item.name : title(item);
            const tip = !model && item.description ? name + " · " + item.description : name;
            return v_flex().id(id + (item.manual ? "-use" : item.id ? "-option-" + item.id : "-default"))
              .flex_none().rounded(5).px(8).py(model ? 6 : 4).gap(2).cursor_pointer().role("list_box_option")
              .tooltip(tip).accessibility_label(tip).aria_selected(chosen).set_position(i + 1, items.length)
              .when(i === index, el => el.bg(t.selected).aria_active_descendant())
              .hover(s => s.bg(t.hover)).on_click((_e, cx) => this.confirm(cx, item))
              .child(h_flex().gap(6).child(div().flex_1().min_w(0).truncate().child(name))
                .when(chosen, el => el.child("✓")))
              .when(model && !!item.description, el => el.child(note(t, item.description)));
          })))
        .child(Scrollbar.vertical(list).mode("always").absolute().inset_0()));
  }

  picker(t, prefix, owner, key, text, reviewer, disabled = false) {
    const id = prefix + "-" + key, label = owner + " " + key;
    const open = this.open === key;
    const row = h_flex().gap(8).items_center()
      .child(note(t, reviewer ? label : key === "model" ? "Model" : "Effort", t.dim).w(reviewer ? 108 : 52).flex_none());
    if (disabled) return row.child(note(t, text, t.dim).h(28).flex().items_center());
    const trigger = h_flex().id(id).w_full().track_focus(this.trigger[key]).tab_stop(true)
      .role("button").accessibility_label(label + ", " + text).h(28).px(8).gap(6).rounded(6)
      .border_1().border_color(open || this.trigger[key].is_focused() ? t.accent : t.input)
      .bg(t.background).items_center().cursor_pointer().hover(s => s.bg(t.hover))
      .on_key_down((e, cx) => {
        if (!["enter", "space", "down"].includes(e.keystroke)) return;
        this.toggle(key, true, cx);
        cx.stop_propagation();
      })
      .child(div().flex_1().min_w(0).text_size(12).truncate().tooltip(text).child(text)).child("▾");
    return row.child(div().flex_1().min_w(0).child(Popover.new(id + "-popup").open(open)
        .when(key === "effort", el => el.track_focus(this.content))
        .trigger(trigger).on_open_change((show, cx) => this.toggle(key, show, cx))
        .when(open, el => el.content(this.menu(t, id, label, key)))));
  }

  /** @param {Spec | undefined} spec */
  render(t, id, owner, spec, help = null) {
    if (!spec?.modelFlags) return note(t, "This agent uses its own model. Effort is managed by this agent.", t.dim);
    const reviewer = help && owner === "Reviewer";
    const inset = reviewer ? 116 : 60;
    const p = this.profile, entry = this.catalog.entries.get(p.agent);
    const models = this.catalog.models(p.agent), model = this.displayModel;
    const effort = model?.efforts?.find(e => e.id === p.effort);
    const failed = entry?.code || entry?.error;
    const reason = entry?.code === "signed_out" ? "Signed out. " : entry?.code === "not_installed" ? "Not installed. " : "";
    const info = entry?.loading ? `Loading models from ${spec.name}…`
      : failed ? `Couldn’t load models on ${this.catalog.machine}. ${reason}${entry.error}`
      : models?.length ? "" : spec.key === "pi" ? "No models listed. Sign in with /login in Pi." : "No models listed.";
    const configured = !p.model && this.agentDefault?.effort;
    const mismatch = configured && model?.efforts?.length && !model.efforts.some(e => e.id === configured);
    const hint = !model ? "Choose a model to set effort."
      : !model.efforts?.length ? "This model has no effort setting." : effort?.description;
    return v_flex().flex_none().gap(5)
      .child(h_flex().gap(6).items_center()
        .child(this.picker(t, id, owner, "model", p.model ? (model ? title(model) : p.model) : this.defaultOption("model").name, reviewer).flex_1().min_w(0))
        .when(!entry?.loading, el => el.child(button(t, id + "-refresh", info ? "Retry" : "Refresh",
          (_e, cx) => this.catalog.refresh(cx, p.agent)))))
      .when(!!help, el => el.child(note(t, help.model)))
      .when(!!help?.modelError, el => el.child(note(t, help.modelError, t.blocked)))
      .when(!!info, el => el.child(div().id(id + "-status").max_h(72).overflow_y_scrollbar().pl(inset)
        .role(failed ? "alert" : "status").child(note(t, info, failed ? t.blocked : t.muted))))
      .when(!!models && !!p.model && !model, el => el.child(note(t, kept("Model", p.model), t.ansi3).pl(inset)))
      .child(this.picker(t, id, owner, "effort", p.effort || this.defaultOption("effort").name, reviewer,
        !p.effort && !model?.efforts?.length))
      .when(!!mismatch, el => el.child(note(t, `Configured effort ‘${configured}’ isn’t listed for this model.`, t.ansi3).pl(inset)))
      .when(!!help, el => el.child(note(t, help.effort)))
      .when(!!help?.effortError, el => el.child(note(t, help.effortError, t.blocked)))
      .when(!!hint, el => el.child(note(t, hint).pl(inset)))
      .when(!!model && !!p.effort && !effort, el => el.child(note(t, kept("Saved effort", p.effort)
        + (spec.key === "pi" ? " Pi may use a different level." : ""), t.ansi3).pl(inset)));
  }
}

// sameProfile compares two profiles, a missing one being null.
export function sameProfile(a, b) {
  return (a?.agent ?? null) === (b?.agent ?? null) && (a?.model ?? "") === (b?.model ?? "") && (a?.effort ?? "") === (b?.effort ?? "");
}
