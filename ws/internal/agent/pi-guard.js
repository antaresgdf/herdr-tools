import { writeSync } from "node:fs";

/** @param {PiAPI} pi */
export default function guard(pi) {
  const index = process.argv.lastIndexOf("--model");
  if (index < 0) return;
  const expected = process.argv[index + 1];
  const report = (actual = "none") => writeSync(2, `\nPi expected ${expected}, got ${actual}. No request sent.\n`);
  // Pi can reject an unknown model before starting a session.
  const earlyExit = () => {
    if (process.exitCode === 1) {
      report();
      process.exitCode = 78;
    }
  };
  process.once("exit", earlyExit);
  pi.on("session_start", ({ reason }, { model }) => {
    process.off("exit", earlyExit);
    if (reason !== "startup") return;
    const actual = model ? model.provider + "/" + model.id : undefined;
    if (actual === expected) return;
    // Pi restores the terminal in its own exit handler first.
    process.once("exit", () => report(actual));
    process.exit(78);
  });
}
