// Generated from shared/watch.js by tools/sync-shared.mjs: edit that file, then run make sync-shared.
// Changes on this computer's disk, as the views need them: DiskWatch follows
// the folders a view shows and tells it once per burst of changes. Another
// machine's folders cannot be followed: their views poll.
//
// follow may be called anywhere; start only from render. What a task spawned by
// another, ended task does never redraws its view, so the watches start from
// render, and changed awaits its reads instead of spawning them.
//
// Herdr names a changed path by its real folder, whatever link it was followed
// by. A worktree's index and HEAD are in its repository's .git, outside the
// worktree: places gives both, and gitMatters says which changes there count.
import { exec, watchFolder } from "herdr";

const SETTLE = 250; // a burst of writes (a checkout, a build) is told once
const REST = 500; // between two looks; a slow look rests BACKOFF times as long as it took
const BACKOFF = 3;
// A folder that cannot be followed (gone, or over Linux's limit of watched
// folders) is looked at again this often, as if all of it had changed.
const RETRY = 10_000;

/** Whether path is folder or inside it. @param {string} folder @param {string} path */
export const within = (folder, path) => path === folder || path.startsWith(folder.endsWith("/") ? folder : `${folder}/`);

export class DiskWatch {
  /** @param {(paths: string[], cx: any) => Promise<void> | void} changed paths: what changed; a followed folder itself means all of it. */
  constructor(changed) {
    this.changed = changed;
    this.folders = new Map(); // folder -> {live, started, pending}
    this.heard = new Set(); // changed paths not told yet
    this.telling = false;
  }

  // follow names the folders to follow, exactly these: one followed already goes
  // on, the others are let go. New ones start at the next render (start).
  /** @param {string[]} folders */
  follow(folders) {
    for (const [folder, f] of this.folders) {
      if (folders.includes(folder)) continue;
      f.live = false;
      f.pending?.cancel();
      this.folders.delete(folder);
    }
    if (!folders.length) this.heard.clear();
    for (const folder of folders) if (!this.folders.has(folder)) this.folders.set(folder, { live: true, started: false, pending: null });
  }

  // start starts the watches of new folders. The view's render calls it.
  start(cx) {
    for (const [folder, f] of this.folders) {
      if (f.started) continue;
      f.started = true;
      cx.spawn(async (cx) => this.listen(folder, f, cx));
    }
  }

  stop() {
    this.follow([]);
  }

  async listen(folder, f, cx) {
    while (f.live) {
      let paths;
      try {
        f.pending = watchFolder(folder);
        paths = await f.pending;
      } catch {
        await cx.sleep(RETRY);
        paths = [folder];
      }
      if (!f.live) return;
      for (const path of paths) this.heard.add(path);
      if (this.heard.size && !this.telling) {
        this.telling = true;
        cx.spawn(async (cx) => this.tell(cx));
      }
      await cx.sleep(SETTLE);
    }
  }

  async tell(cx) {
    try {
      while (this.heard.size) {
        await cx.sleep(SETTLE);
        const paths = [...this.heard], at = Date.now();
        this.heard.clear();
        if (!paths.length) return; // let go meanwhile
        try { await this.changed(paths, cx); } catch { /* the view shows its own failures; the next change looks again */ }
        await cx.sleep(Math.max(REST, BACKOFF * (Date.now() - at)));
      }
    } finally {
      this.telling = false;
    }
  }
}

/**
 * Where a folder really is. For a checkout, also where Git keeps its index and
 * HEAD (git) and its branches and tags (common): one folder, except for a
 * worktree. null: no such folder, or no checkout.
 * @typedef {{ real: string | null, git: string | null, common: string | null }} Place
 */

const PLACES = 'PATH="$HOME/.local/bin:$PATH"; for d in "$@"; do r=$(cd "$d" 2>/dev/null && pwd -P); g=; c=; '
  + 'if [ -n "$r" ] && [ -e "$r/.git" ]; then '
  + 'g=$(cd "$r" && p=$(git rev-parse --git-dir 2>/dev/null) && cd "$p" && pwd -P); '
  + 'c=$(cd "$r" && p=$(git rev-parse --git-common-dir 2>/dev/null) && cd "$p" && pwd -P); fi; '
  + 'printf "%s\\0%s\\0%s\\0" "$r" "$g" "$c"; done';

/** The places of folders of this computer, in their order. @param {string[]} folders @returns {Promise<Place[]>} */
export async function places(folders) {
  if (!folders.length) return [];
  const r = await exec("sh", ["-c", PLACES, "herdr-tools", ...folders]);
  const fields = r.stdout.split("\0");
  return folders.map((_, i) => {
    const [real, git, common] = fields.slice(i * 3, i * 3 + 3);
    return { real: real || null, git: git || null, common: common || null };
  });
}

/**
 * Whether a changed path can change what Git says of the checkouts in places:
 * not Git's objects, locks and file-monitor cookies, nor the index and HEAD of
 * the repository's other worktrees. A path outside their .git folders can.
 * @param {string} path @param {Place[]} places
 */
export function gitMatters(path, places) {
  const common = places.find((p) => p.common && within(p.common, path))?.common;
  if (!common) return true;
  const rest = path.slice(common.length + 1);
  if (rest.endsWith(".lock") || /^(objects|hooks|fsmonitor--daemon)(\/|$)/.test(rest)) return false;
  return !rest.startsWith("worktrees/") || places.some((p) => p.git && p.git !== p.common && within(p.git, path));
}
