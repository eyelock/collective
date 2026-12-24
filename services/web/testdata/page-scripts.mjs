// Loads pages in headless Chrome and reports the script errors each one logs.
// Driven by page_scripts_test.go. No dependencies: Node's WebSocket speaks the
// DevTools protocol directly.
//
// stdin:  {chrome, noSandbox, base, cookie: {name, value},
//          pages: [{path, ready, search: [{input, rows, query}], run, shot}]}
// stdout: [{path, url, errors, ready, searches: [{input, visible}]}]
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { text } from "node:stream/consumers";

const spec = JSON.parse(await text(process.stdin));
const profile = mkdtempSync(join(tmpdir(), "page-scripts-"));
const chrome = spawn(
  spec.chrome,
  [
    "--headless=new",
    "--remote-debugging-port=0",
    `--user-data-dir=${profile}`,
    "--no-first-run",
    "--disable-gpu",
    "--disable-dev-shm-usage",
    "--window-size=1280,900",
    ...(spec.noSandbox ? ["--no-sandbox"] : []),
    "about:blank",
  ],
  { stdio: ["ignore", "ignore", "pipe"] },
);
const exited = new Promise((resolve) => chrome.once("exit", resolve));

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const endpoint = new Promise((resolve, reject) => {
  let log = "";
  chrome.stderr.on("data", (chunk) => {
    log += chunk;
    const m = log.match(/DevTools listening on (ws:\/\/\S+)/);
    if (m) resolve(m[1]);
  });
  chrome.once("error", reject);
  chrome.once("exit", () => reject(new Error(`chrome exited: ${log}`)));
});

async function connect() {
  const socket = new WebSocket(await endpoint);
  await new Promise((resolve, reject) => {
    socket.onopen = resolve;
    socket.onerror = () => reject(new Error("devtools socket failed"));
  });
  const waiting = new Map();
  const listeners = new Map();
  let nextID = 0;
  socket.onmessage = ({ data }) => {
    const msg = JSON.parse(data);
    if (msg.id) {
      const pending = waiting.get(msg.id);
      if (!pending) return;
      const { resolve, reject } = pending;
      waiting.delete(msg.id);
      if (msg.error) reject(new Error(msg.error.message));
      else resolve(msg.result);
    } else {
      // Events for a session nobody listens to are dropped.
      const listener = listeners.get(msg.sessionId);
      if (typeof listener === "function") listener(msg.method, msg.params);
    }
  };
  const send = (method, params = {}, sessionId) =>
    new Promise((resolve, reject) => {
      const id = ++nextID;
      waiting.set(id, { resolve, reject });
      socket.send(JSON.stringify({ id, method, params, sessionId }));
    });
  return { send, listeners };
}

async function visit({ send, listeners }, page) {
  const { targetId } = await send("Target.createTarget", {
    url: "about:blank",
  });
  const { sessionId } = await send("Target.attachToTarget", {
    targetId,
    flatten: true,
  });
  const tab = (method, params) => send(method, params, sessionId);
  const evaluate = async (expression) =>
    (await tab("Runtime.evaluate", { expression, returnByValue: true })).result
      .value;

  const errors = [];
  const inflight = new Set();
  let loaded = false;
  let lastActivity = Date.now();
  listeners.set(sessionId, (method, p) => {
    if (method === "Page.loadEventFired") loaded = true;
    // A live-update stream stays open for as long as the page does.
    if (method === "Network.requestWillBeSent" && p.type !== "EventSource")
      inflight.add(p.requestId);
    if (
      method === "Network.loadingFinished" ||
      method === "Network.loadingFailed"
    )
      inflight.delete(p.requestId);
    if (method.startsWith("Network.")) lastActivity = Date.now();
    if (method === "Runtime.exceptionThrown") {
      const d = p.exceptionDetails;
      errors.push(
        `${d.exception?.description ?? d.text} (${d.url ?? ""}:${d.lineNumber})`,
      );
    }
    if (method === "Runtime.consoleAPICalled" && p.type === "error") {
      errors.push(
        p.args.map((a) => a.description ?? String(a.value)).join(" "),
      );
    }
    // The browser reports what a content security policy blocks here only.
    if (method === "Log.entryAdded" && p.entry.source === "security") {
      errors.push(p.entry.text);
    }
  });
  await tab("Runtime.enable");
  await tab("Log.enable");
  await tab("Page.enable");
  await tab("Network.enable");
  await tab("Network.setCookie", { ...spec.cookie, url: spec.base });
  await tab("Page.navigate", { url: spec.base + page.path });

  // Loaded and quiet for half a second; a page that never goes quiet is
  // judged on what it has logged after 20s.
  const deadline = Date.now() + 20_000;
  while (Date.now() < deadline) {
    await sleep(100);
    if (loaded && inflight.size === 0 && Date.now() - lastActivity > 500) break;
  }

  if (page.run) {
    const { exceptionDetails: d } = await tab("Runtime.evaluate", {
      expression: page.run,
      awaitPromise: true,
    });
    if (d) errors.push(d.exception?.description ?? d.text);
  }

  const result = {
    path: page.path,
    url: await evaluate("location.pathname + location.hash"),
    ready: await evaluate(
      `!!document.querySelector(${JSON.stringify(page.ready)})`,
    ),
    searches: [],
    errors,
  };
  for (const { input, rows, query } of page.search ?? []) {
    const focused = await evaluate(
      `(() => {
        const el = document.querySelector(${JSON.stringify(input)});
        el?.focus();
        return !!el && document.activeElement === el;
      })()`,
    );
    if (!focused) errors.push(`${input} cannot be typed in: missing or hidden`);
    await tab("Input.insertText", { text: query });
    result.searches.push({
      input,
      visible: await evaluate(
        `[...document.querySelectorAll(${JSON.stringify(rows)})]
          .filter((el) => el.style.display !== "none")
          .map((el) => el.cells[0].textContent.trim())`,
      ),
    });
  }
  if (page.shot) {
    const { data } = await tab("Page.captureScreenshot");
    writeFileSync(page.shot, Buffer.from(data, "base64"));
  }
  await send("Target.closeTarget", { targetId });
  return result;
}

try {
  const browser = await connect();
  const results = [];
  for (const page of spec.pages) results.push(await visit(browser, page));
  process.stdout.write(JSON.stringify(results));
} finally {
  chrome.kill();
  await exited;
  rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
}
process.exit(0);
