// Chooses the agent, model and effort of the next message.
import { div, svg } from "gpui-kit";
import { h_flex, Popover, v_flex } from "gpui-base";
import { knownAgents, shared } from "herdr";
import { chip, ModelCatalog, ModelEffort, supports } from "./agents.js";
import { DEFAULT, DISABLED, visibleAgents } from "./catalog.js";
import { cli } from "./cli.js";
import { agentNames } from "./state.js";
import { button, field, note } from "./ui.js";
import { icon } from "./widgets.js";

export class Picker {
  /** @type {import("./agents.js").Profile} */
  current = { agent: "" };
  open = false;

  constructor(cx, read, apply) {
    this.apply = apply;
    this.catalog = new ModelCatalog(read);
    this.fields = new ModelEffort(cx, this.catalog, (cx, profile) => {
      this.load(cx);
      // Another agent waits for an explicit confirmation.
      if (profile.agent === this.current.agent) this.apply(cx, profile);
    });
  }

  show(cx, current, chosen) {
    Object.assign(this, { current, open: true, confirm: false });
    this.fields.set(chosen ?? current);
    this.fields.search.set_value("");
    this.load(cx);
    if (this.specs) return;
    cx.spawn(async cx => {
      try {
        const all = await cli("agent ls"), known = await knownAgents({ on: null });
        this.specs = known.flatMap(({ key, installed }) => {
          const spec = all.find(s => s.key === key);
          return spec && supports(spec, "bot") ? [{ ...spec, installed }] : [];
        });
        this.error = "";
        this.load(cx);
      } catch (e) { this.error = e.message; }
      cx.notify();
    });
  }

  load(cx) {
    if (this.specs) this.catalog.select(cx, this.specs, this.fields.agent);
  }

  // Coming back to the current agent keeps its model and effort.
  agent(cx, key) {
    if (key !== this.current.agent) return this.fields.choose("agent", key, cx);
    if (this.fields.agent === key) return;
    this.fields.set(this.current);
    this.load(cx);
    this.apply(cx, this.current);
  }

  name(key) {
    return this.specs?.find(s => s.key === key)?.name ?? agentNames[key] ?? key;
  }

  close() {
    this.catalog.close();
    this.fields.search.release();
  }

  menu(t, bot, main) {
    const box = v_flex().w(340).p(8).gap(8).rounded(10).border_1().border_color(t.border).bg(t.popover).text_color(t.foreground).text_size(12);
    if (this.confirm) return box.p(14).gap(10).child(consequences(t, this, bot, main));
    if (this.error) box.child(note(t, this.error, t.blocked));
    if (!this.specs) return box.child(note(t, this.error ? "" : "Checking installed agents…"));
    const p = this.fields.profile, off = shared(DISABLED);
    const hidden = Array.isArray(off) ? off.filter(key => key !== this.current.agent) : [];
    const agents = h_flex().flex_wrap().gap(4).role("radio_group").accessibility_label("Agent");
    for (const a of visibleAgents(this.specs, hidden, shared(DEFAULT)))
      agents.child(a.installed ? chip(t, "pick-" + a.key, a.name, p.agent === a.key, cx => this.agent(cx, a.key))
        : note(t, a.name + " · Not installed"));
    box.child(agents);
    const entry = this.catalog.entries.get(p.agent), failed = entry?.code || entry?.error;
    if (!entry || entry.loading) box.child(note(t, "Loading models…"));
    else if (failed) box.child(h_flex().gap(6).items_center().child(note(t, entry.code === "signed_out" ? "Sign in to " + this.name(p.agent) + " to see its models." : entry.error, t.ansi3).flex_1().min_w(0))
      .child(button(t, "models-retry", "Retry", (_e, cx) => this.catalog.refresh(cx, p.agent))));
    if (entry && !entry.loading) {
      const list = v_flex().id("pick-models").role("list_box").accessibility_label("Model").max_h(210).overflow_y_scrollbar();
      for (const m of this.fields.options("model")) {
        const on = m.id === (p.model ?? "");
        list.child(h_flex().id("model-" + (m.id || "default")).flex_none().gap(6).px(8).py(5).rounded(6).cursor_pointer().role("list_box_option").aria_selected(on)
          .when(!!m.description, el => el.tooltip(m.description)).hover(s => s.bg(t.hover))
          .on_click((_e, cx) => { this.fields.choose("model", m.id, cx); cx.notify(); })
          .child(div().flex_1().min_w(0).truncate().child(m.name)).when(on, el => el.child("✓")));
      }
      box.child(field(t, "pick-search", this.fields.search, "Search models")).child(list);
      const efforts = this.fields.options("effort");
      if (efforts.length > 1) {
        const row = h_flex().flex_wrap().gap(4).role("radio_group").accessibility_label("Effort");
        for (const e of efforts) row.child(chip(t, "effort-" + (e.id || "default"), e.id || "Default effort", e.id === (p.effort ?? ""), cx => this.fields.choose("effort", e.id, cx)));
        box.child(row);
      }
    }
    if (p.agent !== this.current.agent) box.child(button(t, "use-agent", "Use " + this.name(p.agent), () => { this.confirm = true; }, { kind: "primary" }).justify_center());
    else box.child(note(t, main ? "Applies to your next message and the bot’s automations." : "Applies to your next message in this chat only.", t.dim));
    return box;
  }
}

// What Orca says before its Home Chat changes agents holds for this chat too.
function consequences(t, p, bot, main) {
  const name = p.name(p.fields.agent), { model, effort } = p.fields.profile;
  const point = text => h_flex().gap(6).items_start().child("•").child(div().flex_1().min_w(0).child(text));
  return v_flex().gap(8)
    .child(div().text_size(13).font_semibold().child(`Switch ${main ? bot.name : "this chat"} to ${name}?`))
    .child(note(t, "Changes", t.dim))
    .child(point(`Your next message goes to ${[name, model, effort].filter(Boolean).join(" · ")}, with your account on this computer.`))
    .child(point(`It gets this conversation from the journal. Long histories are shortened.`))
    .when(main, el => el.child(point("It becomes the default for automations and nightly tidy-up.")))
    .child(note(t, "Stays the same", t.dim))
    .child(point(bot.project ? "This conversation, its folder and permissions." : "This conversation, memory, skills and items."))
    .when(!bot.project, el => el.child(point(main ? "Running workers and automations with their own agent." : "Home Chat, automations and the bot’s own agent.")))
    .child(h_flex().gap(8).justify_end()
      .child(button(t, "keep-agent", "Cancel", () => { p.confirm = false; }))
      .child(button(t, "switch-agent", "Switch to " + name, (_e, cx) => { p.open = false; p.apply(cx, p.fields.profile); }, { kind: "primary" })));
}

export function pill(t, { picker, label, next, bot, main, show, hide, disabled }) {
  const trigger = h_flex().id("agent").h(26).max_w(260).px(8).gap(4).rounded(7).items_center().role("button").accessibility_label("Agent and model, " + label)
    .text_size(12).text_color(next ? t.foreground : t.muted)
    .when(!disabled, el => el.cursor_pointer().hover(s => s.bg(t.hover)))
    .child(div().min_w(0).truncate().child(label)).when(next, el => el.child(note(t, "next message", t.accent).flex_none()))
    .when(!disabled, el => el.child(svg(icon("chevron-down")).size(12).flex_none()));
  if (disabled) return trigger.tooltip("This chat keeps the agent of its automation.");
  return Popover.new("agent-popup").anchor("bottom_right").open(!!picker?.open).trigger(trigger)
    .on_open_change((open, cx) => { if (open) show(cx); else hide(); cx.notify(); })
    .when(!!picker?.open, el => el.content(picker.menu(t, bot, main)));
}
