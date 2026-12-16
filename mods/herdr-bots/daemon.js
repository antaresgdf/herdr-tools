import { API } from "./tools.js";

export function decision({ version, terminal, status, launch, manual, grace, pending, now }) {
  if (terminal && terminal.labels?.["herdr.bots"] !== "daemon") return "conflict";
  if (!version || version.api !== API) return "install";
  const d = status?.daemon;
  const current = d?.version === version.version && d.api === version.api;
  // hc run can succeed while the previous daemon's snapshot is still fresh.
  if (pending && (!terminal || !current || status.stopped || pending.tick === d.tickAt)) {
    if (manual) return terminal ? "restart" : "start";
    return now < pending.until ? "wait" : "stopped";
  }
  if (!terminal) return launch || manual ? "start" : "stopped";
  if (!status) return manual ? "restart" : "wait";
  if (!current) return "restart";
  if (!status.stopped) return "ready";
  if (grace) return "wait";
  return manual ? "restart" : "stopped";
}
