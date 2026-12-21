// A stand-in for Herdr's "gpui-base" in node tests: editor and input states
// that hold text and a selection; elements are not drawn here.
const element = () => new Proxy({}, { get: (_t, key) => (key === "then" ? undefined : () => element()) });
export const h_flex = element;
export const v_flex = element;
export const v_virtual_list = element;
export const Scrollbar = { new: element, vertical: element };
export const Checkbox = { new: element };
export const Popover = { new: element };
export const Switch = { new: element };
export const Input = { new: element };
export const Textarea = { new: element };
export const Editor = { new: element };
export const TextView = { new: element, markdown: element };
export const ScrollHandle = { new: () => ({ offset: () => ({ y: 0 }), viewport_size: () => ({ height: 0 }), content_size: () => ({ height: 0 }), scroll_to_item() {}, release() {} }) };
export const VirtualListScrollHandle = { new: () => ({}) };

export class EditorState {
  constructor(text = "") { this.text = text; this.sel = { start: 0, end: 0 }; }
  static new(options = {}) { return new this(options.value ?? ""); }
  value() { return this.text; }
  set_value(text) { this.text = text; }
  selected_range() { return this.sel; }
  set_selected_range(sel) { this.sel = sel; }
  on() {}
}

export class InputState extends EditorState {
  focus() {}
  release() {}
  set_masked(masked) { this.masked = masked; }
  set_auto_grow() {}
}
export class TextareaState extends InputState {}
