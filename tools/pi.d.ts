// The extensions only use this subset of Pi 1.10 and Node.
declare const process: {
  env: { HERDR_BOT_HOOK: string };
  argv: string[];
  once(event: "exit", fn: () => void): void;
  off(event: "exit", fn: () => void): void;
  exitCode: number | undefined;
  exit(code: number): never;
};
declare module "node:fs" {
  export function writeSync(fd: number, text: string): number;
}
declare module "node:child_process" {
  export function execFile(file: string, args: string[], options: { timeout: number, killSignal: string },
    done: (error: Error | null, stdout: string, stderr: string) => void): {
      stdin: { on(event: "error", handler: (error: Error) => void): void, end(input: string): void }
    };
}

type PiBlock = { type: "text", text: string } | { type: "thinking" | "toolCall" | "image" };
interface PiTurn {
  message: { role: string, stopReason: string, content: PiBlock[] };
  outcome: "completed" | "error" | "aborted";
  toolResults: unknown[];
}
interface PiContext {
  model?: { provider: string, id: string };
  ui: { notify(message: string, type: "warning"): void };
  isProjectTrusted(): boolean;
  sessionManager: {
    getSessionId(): string;
    getBranch(): { id: string, message?: { role: string, content: string | PiBlock[] } }[];
  };
}
type PiMessages = [{ sections: Record<string, string> }, ...unknown[]];
interface PiEvents {
  session_start: { reason: string };
  session_shutdown: { reason: string };
  session_compact: {};
  message_end: { message: { role: string } };
  context: {};
  context_with_system: { messages: PiMessages };
  turn_end: PiTurn;
  agent_settled: { aborted: boolean };
}
interface PiAPI {
  on<K extends keyof PiEvents>(name: K, handler: (event: PiEvents[K], ctx: PiContext) =>
    K extends "context_with_system" ? { messages: PiMessages } | undefined : void | Promise<void>): void;
}
