// Herdr's "fs/promises" in node tests: Node's, with the exists Herdr adds.
import { access } from "node:fs/promises";
export * from "node:fs/promises";
export const exists = (path) => access(path).then(() => true, () => false);
