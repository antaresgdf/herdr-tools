// The dialog that brings a machine up to this computer, opened from the
// sidebar's Update or its notice. It asks herdr-tools update -check what is
// behind there, one row per part: Herdr core, herdr-tools, the mods there and
// each agent. herdr-tools' own parts are chosen at first; an agent's update is
// the person's choice. Update stops at the first failure, checks again after
// every attempt and runs doctor after success.
//
// props: machine, a name of `hc machine ls`.
import { v_flex, h_flex } from "gpui-base";
import { div } from "gpui-kit";
import { props, closeOverlay, setShared, shared, theme, checking } from "herdr";
import { tool } from "./env.js";
import { lastLine } from "./tools.js";
import { KEYS } from "./contracts.js";
import { behind, CHECK_TIMEOUT, entryOf, OURS, STEP_TIMEOUT, versions } from "./machineupdate.js";
import { button, checkbox, spinner, note } from "./ui.js";

/** @typedef {import("./machineupdate.js").Part} Part @typedef {import("./machineupdate.js").Report} Report */

/** The parts chosen at first: herdr-tools' own ones that are behind. @param {Report} report */
export const firstChoice = (report) => new Set(behind(report).filter((p) => OURS.includes(p.part)).map((p) => p.part));

/** The steps Update runs: the chosen parts that can update, in the report's order. @param {Report} report @param {Set<string>} chosen */
export const stepsOf = (report, chosen) => behind(report).filter((p) => chosen.has(p.part)).map((p) => p.part);

/** What doctor there found wrong, from its -json. @param {string} stdout */
export function doctorFailures(stdout) {
  /** @type {{ name: string, ok: boolean, detail: string }[]} */
  const checks = JSON.parse(stdout);
  return checks.filter((c) => !c.ok).map((c) => `${c.name}: ${c.detail}`);
}

const STATE_WORDS = { current: "up to date", newer: "newer there", absent: "not there", blocked: "", behind: "", differs: "" };

/** herdr-tools here (it reaches the machine itself). @param {string[]} args @param {number} timeout */
const herdrTools = (args, timeout) => tool("herdr-tools", args, { on: null, timeout });

export class UpdateMachine {
  constructor(handle, cx) {
    this.handle = handle;
    this.machine = props()?.machine ?? "";
    /** @type {Report | undefined} */
    this.report = shared(KEYS.machineUpdates)?.[this.machine]?.report;
    this.chosen = this.report ? firstChoice(this.report) : new Set();
    this.busy = ""; // what runs now, in words
    this.error = null;
    /** @type {Record<string, { state: "running" | "done" | "failed", text?: string }>} */
    this.steps = {};
    /** @type {string[] | null} */
    this.doctor = null; // after an update: what doctor there found wrong
    if (!checking()) this.check(cx);
  }

  close() {
    closeOverlay(props().overlay);
  }

  // check asks again what is behind; it records the answer for the sidebar.
  check(cx, then) {
    this.busy = `Comparing ${this.machine} with this computer…`;
    this.error = null;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const r = await herdrTools(["update", "-check", "-on", this.machine], CHECK_TIMEOUT);
        if (r.code !== 0) throw new Error(lastLine(r).replace(/^herdr-tools: /, ""));
        const first = !this.report;
        /** @type {Report} */
        const report = JSON.parse(r.stdout);
        this.report = report;
        if (first) this.chosen = firstChoice(report);
        else for (const part of this.chosen) if (!behind(report).some((p) => p.part === part)) this.chosen.delete(part);
        const all = /** @type {Record<string, import("./machineupdate.js").Entry>} */ (shared(KEYS.machineUpdates) ?? {});
        const core = report.parts.find((p) => p.part === "core")?.there;
        setShared(KEYS.machineUpdates, { ...all, [this.machine]: entryOf(all[this.machine], Date.now(), { report, core }) });
      } catch (e) {
        this.error = String(e?.message ?? e);
      }
      this.busy = "";
      cx.notify();
      await then?.(cx);
    });
  }

  update(cx) {
    if (this.busy || !this.report) return;
    const steps = stepsOf(this.report, this.chosen);
    if (!steps.length) return;
    this.steps = {};
    this.doctor = null;
    this.error = null;
    this.busy = "Updating…";
    cx.notify();
    cx.spawn(async (cx) => {
      for (const part of steps) {
        const name = this.report?.parts.find((p) => p.part === part)?.name ?? part;
        this.busy = `Updating ${name}…`;
        this.steps[part] = { state: "running" };
        cx.notify();
        const r = await herdrTools(["update", "-on", this.machine, "-step", part], STEP_TIMEOUT)
          .catch((e) => ({ code: 1, stdout: "", stderr: String(e?.message ?? e) }));
        if (r.code !== 0) {
          this.steps[part] = { state: "failed", text: lastLine(r).replace(/^herdr-tools: /, "") };
          this.check(cx);
          return;
        }
        this.chosen.delete(part);
        this.steps[part] = { state: "done", text: r.stdout.trim().split("\n").filter(Boolean).at(-1) };
      }
      this.check(cx, async (cx) => {
        this.busy = `Running doctor on ${this.machine}…`;
        cx.notify();
        try {
          const r = await herdrTools(["doctor", "-on", this.machine, "-json"], CHECK_TIMEOUT);
          this.doctor = r.stdout.trim() ? doctorFailures(r.stdout) : [lastLine(r).replace(/^herdr-tools: /, "")];
        } catch (e) {
          this.doctor = [String(e?.message ?? e)];
        }
        this.busy = "";
        cx.notify();
      });
    });
  }

  /** @param {Record<string, import("gpui-kit").Color>} t @param {Part} p */
  row(t, p) {
    const step = this.steps[p.part];
    const on = this.chosen.has(p.part);
    const label = [p.name, versions(p)].filter(Boolean).join("  ");
    const said = step?.state === "failed" ? step.text
      : step?.state === "done" ? step.text
      : p.update ? p.detail ?? ""
      : [STATE_WORDS[p.state] ?? p.state, p.detail].filter(Boolean).join(": ");
    const mark = step?.state === "running" ? spinner(t)
      : step?.state === "done" ? div().text_color(t.ansi2).child("✓")
      : step?.state === "failed" ? div().text_color(t.blocked).child("✕")
      : null;
    const box = p.update && !this.busy
      ? checkbox(t, `update-part-${p.part}`, label, on, (v) => { v ? this.chosen.add(p.part) : this.chosen.delete(p.part); })
      : h_flex().gap(8).items_center()
        .child(h_flex().size(16).flex_none().items_center().justify_center().text_size(11).text_color(t.dim).child(p.update ? (on ? "✓" : "") : "–"))
        .child(div().text_size(12).text_color(p.update ? t.muted : t.dim).child(label));
    return v_flex().id(`update-row-${p.part}`).px(8).py(6).gap(2).rounded(6).flex_none()
      .child(h_flex().gap(8).items_center().child(div().flex_1().min_w(0).child(box)).when(Boolean(mark), (el) => el.child(mark)))
      .when(Boolean(said), (el) => el.child(div().pl(24).text_size(11).text_color(step?.state === "failed" || p.state === "blocked" ? t.blocked : t.dim).child(said)));
  }

  render() {
    const t = /** @type {Record<string, import("gpui-kit").Color>} */ (theme());
    const parts = this.report?.parts ?? [];
    const steps = this.report ? stepsOf(this.report, this.chosen) : [];
    const failed = Object.values(this.steps).some((s) => s.state === "failed");
    const behindNow = behind(this.report).length;
    return v_flex().id("ws-update").track_focus(this.handle)
      .on_key_down((e, cx) => {
        if (e.key !== "escape") return;
        this.close();
        cx.stop_propagation();
      })
      .size_full().p(18).gap(10).bg(t.popover).text_color(t.foreground)
      .child(h_flex().items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(15).font_semibold().child(`Update ${this.machine}`))
        .child(div().text_size(11).text_color(t.dim).child("Esc")))
      .child(note(t, "Brings the machine up to this computer: its Herdr core, herdr-tools and mods, and the agents you choose.", t.dim))
      .when(parts.length > 0, (el) => el.child(v_flex().id("update-parts").max_h(300).overflow_y_scroll().gap(2)
        .children(parts.map((p) => this.row(t, p)))))
      .when(Boolean(this.report) && !behindNow && !this.busy && !failed, (el) => el.child(note(t, `${this.machine} is up to date with this computer.`, t.ansi2)))
      .when(this.doctor !== null, (el) => el.child(this.doctor?.length
        ? v_flex().gap(2).child(note(t, `doctor on ${this.machine}:`, t.blocked)).children((this.doctor ?? []).map((d) => note(t, d, t.blocked)))
        : note(t, `doctor on ${this.machine}: all checks pass.`, t.ansi2)))
      .when(Boolean(this.error), (el) => el.child(div().role("alert").child(note(t, this.error, t.blocked))))
      .child(div().flex_1())
      .child(h_flex().gap(8).items_center()
        .when(Boolean(this.busy), (el) => el.child(spinner(t)).child(note(t, this.busy, t.working)))
        .child(div().flex_1())
        .child(button(t, "update-cancel", behindNow && !this.doctor ? "Cancel" : "Close", () => this.close()))
        .when(!this.busy && Boolean(this.error), (el) => el.child(button(t, "update-again", "Check again", (_e, cx) => this.check(cx))))
        .when(behindNow > 0, (el) => el.child(button(t, "update-yes", steps.length > 1 ? `Update ${steps.length} parts` : "Update",
          (_e, cx) => this.update(cx), { kind: "primary", disabled: Boolean(this.busy) || !steps.length }))));
  }
}
