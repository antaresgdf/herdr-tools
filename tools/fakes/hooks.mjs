// Loads mods in node tests: "herdr", "websocket", "net" (for mods), "fs/promises", "gpui-base" and "gpui-kit" resolve to the fakes here.
import { registerHooks } from "node:module";

const FAKES = {
  herdr: new URL("./herdr.mjs", import.meta.url).href,
  websocket: new URL("./websocket.mjs", import.meta.url).href,
  net: new URL("./net.mjs", import.meta.url).href,
  "fs/promises": new URL("./fs.mjs", import.meta.url).href,
  "gpui-base": new URL("./gpui-base.mjs", import.meta.url).href,
  "gpui-kit": new URL("./gpui-kit.mjs", import.meta.url).href,
};

registerHooks({
  resolve(specifier, context, next) {
    if (FAKES[specifier] && !(specifier === "net" && !context.parentURL?.includes("/mods/"))) return { url: FAKES[specifier], shortCircuit: true };
    return next(specifier, context);
  },
});
