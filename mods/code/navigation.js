// Generated from shared/navigation.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
import { focused, layout, run, setShared, shared, spaces } from "herdr";
import { botView, mainRoute, spaceContext } from "./area.js";
import { KEYS, MODS } from "./contracts.js";

export function spaceFocus() {
  return spaceContext(focused(), spaces(), botView(layout()) ? shared(KEYS.botsSpace) : null);
}

// A popup can close before the file answers. Only the editor resumes the steps.
export function navigate({ wait = false, steps }) {
  if (wait) {
    setShared(KEYS.botsNext, steps);
    run(`${MODS.code}.leave`);
    return;
  }
  for (const step of steps) {
    if (step.key) setShared(step.key, step.value);
    else run(step[0], step[1]);
  }
}

export function onMain(...actions) {
  navigate(mainRoute(botView(layout()), actions));
}
