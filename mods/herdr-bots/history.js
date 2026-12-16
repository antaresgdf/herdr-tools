import { v_flex } from "gpui-base";
import { chip } from "./agents.js";
import { cli } from "./cli.js";
import { diffModel, diffView } from "./diff.js";
import { showPanel } from "./open.js";
import { failure, monthDay, quote } from "./state.js";
import { button, note, spinner } from "./ui.js";
import { row } from "./widgets.js";

const fileTitle = f => ({ A: "Added", M: "Modified", D: "Deleted", T: "Type changed" })[f.status] + " · " + f.path;

function select(state, index) {
  state.index = index;
  state.model = diffModel(state.files[index].lines);
}

function comparison(t, id, state) {
  const file = state.files[state.index];
  const paths = row().flex_wrap().gap(4).children(state.files.map((f, i) =>
    chip(t, `path-${id}-${i}`, fileTitle(f), i === state.index, () => select(state, i))
      .max_w("100%").truncate().tooltip(f.path)));
  const view = file.lines.length
    ? v_flex().flex_none().h(Math.min(200, 24 * file.lines.length + 12)).bg(t.background)
      .child(diffView(`change-${id}-${state.index}`, state.model, t))
    : note(t, file.binary ? "Binary file · no text diff" : "No text change");
  return [paths, view];
}

export class FileHistory {
  constructor(bot, dialog = null) {
    this.bot = bot;
    this.dialog = dialog;
    this.details = {};
  }

  async load() {
    const entries = await cli("history", "-bot", this.bot.id);
    this.runError = "";
    if (this.dialog && entries.some(e => e.run)) {
      try {
        const { runs } = await cli("chats", "-bot", this.bot.id, "-all");
        this.runs = new Set(runs.map(r => r.id));
      } catch (e) {
        this.runs = null;
        this.runError = failure(e);
      }
    }
    this.entries = entries;
  }

  controls(t, entry, buttons) {
    const { id, canUndo, undoneAt } = entry;
    const state = this.details[id] ??= {};
    const args = ["-bot", this.bot.id, id];
    const changes = async () => state.files ??= await cli("history diff", ...args);
    const action = task => (_e, cx) => {
      if (state.busy) return;
      state.busy = true;
      state.error = "";
      cx.spawn(async cx => {
        try { await task(); }
        catch (e) {
          if (e.code === 4) state.conflict = e.message;
          else state.error = failure(e);
        }
        state.busy = false;
        cx.notify();
      });
    };
    const toggle = action(async () => {
      if (state.open) { state.open = false; return; }
      await changes();
      select(state, state.index ?? 0);
      state.open = true;
    });
    const undo = action(async () => {
      state.conflict = "";
      await cli("undo", ...args);
      entry.canUndo = false;
      await this.load();
      await this.dialog?.readMemory();
    });
    const ask = action(async () => {
      const diff = (await changes()).map(f => [fileTitle(f), ...f.lines].join("\n")).join("\n");
      const text = quote("Please undo this change and preserve later edits.", diff);
      const reply = await cli("send", "-bot", this.bot.id, "-via", "panel", "-text", text);
      if (this.dialog) this.dialog.journal(reply.id);
      else showPanel({ page: "journal", bot: this.bot.id, run: reply.id });
    });

    const disabled = !!state.busy;
    if (disabled) buttons.child(spinner(t));
    if (undoneAt) buttons.child(note(t, "Undone " + monthDay(new Date(undoneAt)), t.dim));
    buttons.child(button(t, "diff-" + id, state.open ? "Hide diff" : "Diff", toggle, { disabled }));
    if (canUndo) buttons.child(button(t, "undo-" + id, "Undo", undo, { disabled }));
    const details = [];
    if (canUndo && state.conflict) details.push(note(t, state.conflict, t.blocked),
      row().child(button(t, "ask-" + id, "Ask the bot to undo", ask, { disabled })));
    if (state.error) details.push(note(t, state.error, t.blocked));
    if (state.open) details.push(...comparison(t, id, state));
    return details;
  }
}
