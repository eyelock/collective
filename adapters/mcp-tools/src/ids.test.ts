import { describe, it, expect } from "vitest";
import { pathId } from "./ids.js";

describe("pathId", () => {
  it.each([
    "3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34",
    "00000000-0000-0000-0000-000000000001",
    "3F2B8C1A-9D4E-4F6A-8B2C-1E5D7A9C0B34",
  ])("accepts %s", (id) => {
    expect(pathId("agent_id", id)).toBe(id);
  });

  it.each([
    "",
    ".",
    "..",
    "%2e%2e",
    "ag-1",
    "3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34/answers",
    "3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34?q=1",
    "3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34\n",
    " 3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34",
    undefined,
    ["3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b34"],
  ])("refuses %j", (id) => {
    expect(() => pathId("agent_id", id)).toThrow("invalid agent_id");
  });
});
