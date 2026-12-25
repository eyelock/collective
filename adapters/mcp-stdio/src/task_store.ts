import { InMemoryTaskStore } from "@modelcontextprotocol/sdk/experimental/tasks";

// The SDK's store sets a timer per task to drop it once its ttl (15 minutes)
// has passed, and that timer alone keeps Node running after stdin ends (#171).
// Unref the timers: they still fire while the server is up, and whatever is
// still in flight (a backend call, a result poll) keeps the process alive until
// its answer is written.
//
// cleanupTimers is private to the SDK, so an upgrade could rename it without a
// type error. tools/node-dist-smoke.sh fails if the server stops exiting.
export class StdioTaskStore extends InMemoryTaskStore {
  override async createTask(
    ...args: Parameters<InMemoryTaskStore["createTask"]>
  ) {
    const task = await super.createTask(...args);
    this.unrefTimers();
    return task;
  }

  override async storeTaskResult(
    ...args: Parameters<InMemoryTaskStore["storeTaskResult"]>
  ) {
    await super.storeTaskResult(...args);
    this.unrefTimers();
  }

  override async updateTaskStatus(
    ...args: Parameters<InMemoryTaskStore["updateTaskStatus"]>
  ) {
    await super.updateTaskStatus(...args);
    this.unrefTimers();
  }

  private unrefTimers() {
    const { cleanupTimers } = this as unknown as {
      cleanupTimers: Map<string, NodeJS.Timeout>;
    };
    for (const timer of cleanupTimers.values()) timer.unref();
  }
}
