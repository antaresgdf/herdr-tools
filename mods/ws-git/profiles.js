// The agents of a ws project (.ws.json agents): who starts in its new tasks and
// who writes its commit messages. The Repositories dialog and the last step of
// New space edit them; ✦ Generate asks whether anyone can write.
import { div } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { knownAgents, shared } from "herdr";
import { commitAgent, wsJSON } from "./ws.js";
import { note } from "./ui.js";
import { ModelCatalog, ModelEffort, chip, sameProfile, supports } from "./agents.js";
// catalog.js comes from herdr-agents on install: which agents people turned off, and the default one.
import { DEFAULT, DISABLED, visibleAgents } from "./catalog.js";

/** @typedef {import("./agents.js").Profile} Profile */
/** @typedef {import("./agents.js").Spec} Spec */
/** @typedef {{ task?: Profile, commit?: Profile }} Agents */

const PROFILES = [
  { key: "task", title: "New tasks", hint: "Starts in the space of a new task. Not chosen: the default agent of Agents settings." },
  { key: "commit", title: "Commit messages", hint: "Writes a message for staged changes (✦ in Changes). If unset, uses the task agent and model with the agent’s default effort." },
];

const CHOOSE = "Choose one in “ws: Repositories…” → Agents → Commit messages.";

// readAgents reads what commitProblem needs. run(args) runs ws in the project
// on machine and resolves with its JSON.
/** @param {(args: string[]) => Promise<any>} run @param {string | null} machine */
export async function readAgents(run, machine) {
  const [listing, specs, known] = await Promise.all([
    run(["repo", "ls", "-json"]),
    run(["agent", "ls", "-json"]),
    // The default agent counts on another machine only when it is installed there.
    machine ? knownAgents({ on: machine }) : null,
  ]);
  return { agents: listing.agents, specs, known };
}

// commitProblem says what to do before an agent can write commit messages, or
// "". It chooses the agent as ws message does (message.Choose).
/** @param {{ agents: Agents, specs: Spec[], known: any[] | null }} info @param {string | null} preferred */
export function commitProblem({ agents, specs, known }, preferred) {
  const agent = (agents.commit ?? agents.task)?.agent ?? commitAgent(known, preferred);
  if (!agent) return `No agent writes commit messages yet. ${CHOOSE}`;
  const spec = specs.find((s) => s.key === agent);
  return supports(spec, "commit") ? "" : `${spec?.name ?? agent} can’t write commit messages. ${CHOOSE}`;
}

// ProjectAgents edits both profiles of the project at root on machine.
export class ProjectAgents {
  constructor(cx, root, machine) {
    this.root = root;
    this.machine = machine;
    this.saved = /** @type {Agents} */ ({});
    this.specs = /** @type {Spec[]} */ ([]);
    this.installed = null; // agents installed on the machine, not turned off
    this.error = null;
    this.catalog = new ModelCatalog((args) => wsJSON(root, args, { on: machine }), machine);
    this.fields = Object.fromEntries(PROFILES.map(({ key }) => [key, new ModelEffort(cx, this.catalog, (cx) => this.loadModels(cx))]));
  }

  close() {
    this.catalog.close();
  }

  // load reads the agents ws knows and the ones installed on the machine, once.
  load(cx) {
    cx.spawn(async (cx) => {
      try {
        const [specs, known] = await Promise.all([
          wsJSON(this.root, ["agent", "ls", "-json"], { on: this.machine }),
          knownAgents({ on: this.machine }),
        ]);
        this.specs = specs;
        this.installed = visibleAgents(known, shared(DISABLED), shared(DEFAULT)).filter((a) => a.installed);
        this.loadModels(cx);
      } catch (e) {
        this.installed = [];
        this.error = `Could not list the agents: ${e?.message ?? e}`;
      }
      cx.notify();
    });
  }

  loadModels(cx) {
    const keys = PROFILES.map(({ key }) => {
      const agent = this.fields[key].agent;
      return supports(this.specs.find((s) => s.key === agent), key) ? agent : null;
    });
    this.catalog.select(cx, this.specs, ...keys);
  }

  // sync takes the profiles .ws.json has now; a choice not saved yet stays.
  /** @param {Agents} saved */
  sync(cx, saved) {
    const changed = this.changed();
    this.saved = saved;
    this.reset(cx, changed);
  }

  // reset goes back to the saved profiles, except those in keep.
  reset(cx, keep = /** @type {string[]} */ ([])) {
    for (const { key } of PROFILES) {
      if (!keep.includes(key)) this.fields[key].set(this.saved[key] ?? null);
    }
    this.loadModels(cx);
  }

  // changed are the keys of the profiles that differ from the saved ones.
  changed() {
    return PROFILES.map(({ key }) => key).filter((key) => !sameProfile(this.fields[key].profile, this.saved[key]));
  }

  // saveArgs is the ws command that saves the changed profiles.
  saveArgs() {
    return ["repo", "agents", ...this.changed().flatMap((key) => [`-${key}`, JSON.stringify(this.fields[key].profile)])];
  }

  render(t) {
    return v_flex().gap(6)
      .when(this.installed === null, (el) => el.child(note(t, "Checking installed agents…", t.dim)))
      .when(Boolean(this.error), (el) => el.child(note(t, this.error, t.blocked)))
      .children(PROFILES.map((p) => this.profile(t, p)));
  }

  profile(t, { key, title, hint }) {
    const a = this.fields[key];
    const saved = this.saved[key]?.agent;
    const installed = this.installed ?? [];
    const spec = (k) => this.specs.find((s) => s.key === k);
    const allowed = (k) => supports(spec(k), key);
    // Keep a saved profile visible even if it is unavailable here.
    const keys = [...installed.map((x) => x.key), ...(saved && !installed.some((x) => x.key === saved) ? [saved] : [])];
    const name = (k) => installed.find((x) => x.key === k)?.name ?? spec(k)?.name ?? k;
    const target = a.agent ?? this.fields.task.agent ?? shared(DEFAULT);
    const pick = (k) => (cx) => a.choose("agent", k, cx);
    return v_flex().id(`ws-agents-${key}`).gap(6).px(8).py(6).rounded(6).bg(t.raised)
      .child(div().text_size(12.5).font_medium().child(title))
      .child(note(t, hint, t.dim))
      .child(h_flex().role("radio_group").accessibility_label(`Agent of ${title}`).gap(4).flex_wrap()
        .child(chip(t, `ws-agents-${key}-none`, "Not chosen", !a.agent, pick(null)))
        .children(keys.filter(allowed).map((k) => chip(t, `ws-agents-${key}-${k}`, name(k), a.agent === k, pick(k)))))
      .when(this.installed !== null, (el) => {
        if (target && !allowed(target)) el.child(note(t, (a.agent ? "Saved · " : "") + name(target) + " · " +
          (spec(target)?.unavailable[key] ?? "Choose a registered Commit agent."), t.ansi3));
        if (a.agent && allowed(a.agent)) el.child(a.render(t, `ws-agents-${key}`, title, spec(a.agent)));
        return el;
      });
  }
}
