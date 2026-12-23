import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { homedir } from "node:os";

export async function loadToken(): Promise<string> {
  if (process.env.COLLECTIVE_TOKEN) return process.env.COLLECTIVE_TOKEN;
  const dir =
    process.env.COLLECTIVE_CONFIG_DIR ?? join(homedir(), ".collective");
  try {
    return (await readFile(join(dir, "token"), "utf8")).trim();
  } catch {
    return "";
  }
}
