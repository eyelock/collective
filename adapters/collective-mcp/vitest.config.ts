import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    // vitest 4+ no longer excludes dist/ by default; keep the compiled
    // *.test.js copies tsc emits there out of the run.
    include: ["src/**/*.test.ts"],
    passWithNoTests: true,
  },
});
