// Generated from shared/area.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
import { BLOCKS } from "./contracts.js";

export function findNode(node, id) {
  if (node?.id === id) return node;
  for (const child of node?.children ?? []) {
    const found = findNode(child, id);
    if (found) return found;
  }
  return null;
}

export function botView(root) {
  const stack = findNode(root, BLOCKS.mainStack);
  return stack?.active === BLOCKS.botArea ? findNode(stack, BLOCKS.botArea).active : null;
}

// The bot group takes the rest, with a 4px gap per tab and a 5px divider.
export function tabStrip(room, fixed, used, bots) {
  const limit = Math.max(room / 2, room - (190 + 4) * bots - 5);
  const needed = Math.ceil(fixed + used) + 1;
  const single = limit - fixed < 190;
  const width = Math.min(needed, limit);
  return { single, fits: needed <= limit, weight: single ? 1 : Math.fround(width / (room - width)) };
}

export function spaceContext(focus, spaces, saved = null) {
  if (!focus) return null;
  if (saved?.space === focus.space) return saved;
  const { space, tab, pane, terminal, cwd } = focus;
  return { space, tab, pane, terminal, cwd, machine: spaces.find((s) => s.id === space)?.machine ?? null };
}

// Keep the whole operation together, including requests sent before selecting a pane.
export function mainRoute(view, actions) {
  const main = ["layout.select", { stack: BLOCKS.mainStack, child: BLOCKS.main }];
  return { wait: view === BLOCKS.botCode, steps: view ? [main, ...actions] : actions };
}
