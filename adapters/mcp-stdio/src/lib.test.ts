import { describe, it, expect, afterEach } from "vitest";
import { writeFile, mkdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { loadToken } from "./lib.js";

afterEach(() => {
  delete process.env.COLLECTIVE_TOKEN;
  delete process.env.COLLECTIVE_CONFIG_DIR;
});

describe("loadToken", () => {
  it("returns COLLECTIVE_TOKEN env var when set", async () => {
    process.env.COLLECTIVE_TOKEN = "env-token-123";
    expect(await loadToken()).toBe("env-token-123");
  });

  it("reads and trims token from COLLECTIVE_CONFIG_DIR/token", async () => {
    const dir = join(tmpdir(), `collective-test-${process.pid}-a`);
    await mkdir(dir, { recursive: true });
    await writeFile(join(dir, "token"), "  file-token-abc  \n");
    process.env.COLLECTIVE_CONFIG_DIR = dir;
    try {
      expect(await loadToken()).toBe("file-token-abc");
    } finally {
      await rm(dir, { recursive: true });
    }
  });

  it("returns empty string when the token file does not exist", async () => {
    process.env.COLLECTIVE_CONFIG_DIR = join(
      tmpdir(),
      "collective-nonexistent-dir-xyz",
    );
    expect(await loadToken()).toBe("");
  });

  it("COLLECTIVE_TOKEN takes precedence over the file", async () => {
    process.env.COLLECTIVE_TOKEN = "env-wins";
    const dir = join(tmpdir(), `collective-test-${process.pid}-b`);
    await mkdir(dir, { recursive: true });
    await writeFile(join(dir, "token"), "file-token");
    process.env.COLLECTIVE_CONFIG_DIR = dir;
    try {
      expect(await loadToken()).toBe("env-wins");
    } finally {
      await rm(dir, { recursive: true });
    }
  });
});
