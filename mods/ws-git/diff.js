// Generated from shared/diff.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// A read-only unified diff view: numbered, colored rows in a virtual list, so
// only the rows on screen are drawn. Its rules follow Herdr's Changes panel
// (mods/changes), which keeps them private to that mod.
import { div } from "gpui-kit";
import { h_flex, Scrollbar, v_virtual_list } from "gpui-base";
import { settings } from "herdr";

// Laid out for 11px text: 20px rows, 7px characters.
const rowHeight = (size) => Math.ceil(size * 1.8);
const charWidth = (size) => size * 0.64;

// Text draws a tab as nothing: pad each to the next 4-column stop.
const untab = (text) => text.replace(/[^\t]*\t/g, (s) => s.slice(0, -1).padEnd((s.length - 1) - (s.length - 1) % 4 + 4));

const wideGlyph = /[\p{Ideographic}\p{Emoji_Presentation}\p{Extended_Pictographic}ᄀ-ᅟ⺀-꓏가-힣︐-︙︰-﹯！-｠￠-￦]/gu;

// Columns text takes, giving wide glyphs two.
function displayColumns(text) {
  let columns = text.length;
  for (const glyph of text.match(wideGlyph) ?? []) {
    if (glyph.length === 1) columns++;
  }
  return columns;
}

// diffModel numbers the lines of a diff, from its first hunk header on, once.
export function diffModel(lines) {
  let old = 0, next = 0;
  const rows = lines.map((line) => {
    const match = /^@@ -(\d+)(?:,\d+)? \+(\d+)/.exec(line);
    if (match) { old = +match[1]; next = +match[2]; return { kind: "@", text: line }; }
    const kind = line[0];
    if (kind === "-") return { kind, number: old++, text: untab(line.slice(1)) || " " };
    if (kind === "+") return { kind, number: next++, text: untab(line.slice(1)) || " " };
    if (kind === " ") { old++; return { kind, number: next++, text: untab(line.slice(1)) || " " }; }
    return { kind: "", text: line }; // "\ No newline at end of file"
  });
  return {
    rows,
    longest: Math.max(0, ...rows.map((row) => displayColumns(row.text))),
    gutterChars: Math.max(4, String(Math.max(0, ...rows.map((row) => row.number ?? 0))).length),
  };
}

// diffView draws model in the space its parent gives it; the parent needs a definite height.
export function diffView(id, model, t) {
  const size = /** @type {number} */ (settings().font_size), height = rowHeight(size);
  const gutter = Math.ceil(model.gutterChars * charWidth(size)) + 2;
  const row = ({ kind, number, text }) => {
    if (kind === "@") return div().w_full().px(12).h(height).flex_none().truncate().bg(t.raised).text_color(t.dim).child(text);
    // The sign column tells added from removed lines without relying on color.
    const sign = kind === "+" ? "+" : kind === "-" ? "−" : "";
    return h_flex().w_full().h(height).flex_none().gap(6)
      .when(kind === "+", (e) => e.bg(/** @type {import("gpui-kit").Color} */ (t.ansi2 + "18"))).when(kind === "-", (e) => e.bg(/** @type {import("gpui-kit").Color} */ (t.ansi1 + "18")))
      .child(div().w(gutter).flex_none().text_right().text_color(t.dim).child(number === undefined ? "" : String(number)))
      .child(div().w(charWidth(size) + 2).flex_none().text_color(kind === "+" ? t.ansi2 : t.ansi1).child(sign))
      .child(div().flex_1().min_w(0).truncate().child(text));
  };
  return div().flex_1().min_h(0).relative().font_family(/** @type {string} */ (settings().font_family) ?? "JetBrains Mono").text_size(size)
    .child(div().id(`${id}-x`).size_full().overflow_x_scrollbar()
      .child(div().w_full().min_w(Math.max(300, model.longest * charWidth(size) + gutter + charWidth(size) + 30)).h_full()
        .child(v_virtual_list(id, model.rows.length, height, (i) => String(i),
          (range) => model.rows.slice(range.start, range.end).map(row)).size_full())))
    .child(Scrollbar.vertical(id).viewport_from_layout().absolute().inset_0());
}
