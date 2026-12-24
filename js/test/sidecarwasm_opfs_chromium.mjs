// Runs the page Worker's disk (cmd/sidecarwasm/store_opfs.go) in Workers of a headless Chromium, on the browser's own
// private file system: the conformance tests, which keep the fake that the other runs use (fake_opfs.mjs) honest, and
// what only a browser does to a store, a reload, a closed tab, a second tab, a full quota, a cleared site and a private
// window. node test/sidecarwasm_opfs_chromium.mjs <test.wasm> <wasm_exec.js> <playwright's index.mjs> [part...], where
// the binary is cmd/sidecarwasm's test binary with -tags sidecar_page and the parts are PARTS's names, all by default.
// Exits with 1 when a part failed. The page is synthetic, served on loopback to throwaway profiles, and every other
// host is refused.
import {createReadStream, mkdtempSync, rmSync, statSync} from "node:fs";
import {createServer} from "node:http";
import {tmpdir} from "node:os";
import path from "node:path";
import {pathToFileURL} from "node:url";

// The tests that ask nothing of the fake.
const CONFORMANCE = "TestOpfsConformsAsADisk|TestOpfsHoldsTheLocalBackend|TestOpfsStoreOpensAgain|TestOpfsKeepsPeopleApart|TestOpfsRemovesAStore";

const [wasmPath, wasmExecPath, playwrightPath, ...wanted] = process.argv.slice(2);

// One run of the binary. The environment is the page Worker's loader's (sidecarwasm_harness.mjs), and the run's own.
const WORKER = `importScripts("/wasm_exec.js");
const log = console.log;
console.log = (...line) => { postMessage({line: line.join(" ")}); log(...line); };
onmessage = async ({data}) => {
  let code = 3;
  try {
    const go = new Go();
    go.argv = ["sidecarwasm.test", "-test.v", "-test.count=1", "-test.timeout=5m", "-test.run=^(" + data.tests + ")$"];
    go.env = {GODEBUG: "gcstoptheworld=1", ...data.env};
    go.exit = (given) => { code = given; };
    const {instance} = await WebAssembly.instantiateStreaming(fetch("/test.wasm"), go.importObject);
    await go.run(instance);
  } catch (error) {
    postMessage({line: String(error?.stack ?? error)});
  }
  postMessage({code});
};
`;

const files = new Map([["/test.wasm", ["application/wasm", wasmPath]], ["/wasm_exec.js", ["text/javascript", wasmExecPath]]]);
const server = createServer((request, response) => {
  const file = files.get(request.url);
  if (file) {
    response.writeHead(200, {"content-type": file[0], "content-length": statSync(file[1]).size});
    createReadStream(file[1]).pipe(response);
  } else if (request.url === "/worker.js") {
    response.writeHead(200, {"content-type": "text/javascript"}).end(WORKER);
  } else {
    response.writeHead(200, {"content-type": "text/html"}).end("<!doctype html><title>disk</title>");
  }
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const origin = `http://127.0.0.1:${server.address().port}`;
const {chromium} = await import(pathToFileURL(path.resolve(playwrightPath)).href);
// Hosts that disable unprivileged user namespaces cannot start the sandbox, and the page is this file's own
const launch = {headless: true, args: ["--no-sandbox", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"]};

// A tab of context, whose Workers' lines go to this tab's waiters too.
async function openTab(context) {
  const page = await context.newPage();
  const lines = [];
  const waiters = new Set();
  await page.exposeFunction("report", (line) => {
    lines.push(line);
    console.log(`    ${line}`);
    for (const waiter of waiters) waiter();
  });
  await page.goto(`${origin}/`);
  return {
    page,
    lines,
    // The tests in a Worker of the tab. It passes when they do and none was skipped.
    async run(tests, env = {}) {
      const from = lines.length;
      const code = await page.evaluate(({tests, env}) => new Promise((resolve) => {
        const worker = new Worker("/worker.js");
        const end = (code) => { worker.terminate(); resolve(code); };
        let last = Promise.resolve();
        worker.onmessage = ({data}) => {
          if (data.line !== undefined) last = last.then(() => window.report(data.line));
          if (data.code !== undefined) last.then(() => end(data.code));
        };
        worker.onerror = (event) => window.report(event.message).then(() => end(3));
        worker.postMessage({tests, env});
      }), {tests, env});
      const ran = lines.slice(from);
      const passed = ran.filter((line) => line.startsWith("--- PASS")).length;
      if (code !== 0 || passed !== tests.split("|").length) throw new Error(`${tests}: exit ${code}, ${passed} passed`);
    },
    // Until a line of the tab matches.
    line(pattern) {
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => { waiters.delete(look); reject(new Error(`no line ${pattern}`)); }, 120_000);
        const look = () => {
          const found = lines.find((line) => pattern.test(line));
          if (found === undefined) return;
          clearTimeout(timer);
          waiters.delete(look);
          resolve(found);
        };
        waiters.add(look);
        look();
      });
    },
  };
}

const store = (name) => ({OPFS_BROWSER_STORE: name});

// Each gets a browser of its own.
const PARTS = {
  async conformance(context) {
    await (await openTab(context)).run(CONFORMANCE);
  },
  async reload(context) {
    const tab = await openTab(context);
    await tab.run("TestOpfsBrowserWrite", store("reload"));
    await tab.page.reload();
    await tab.run("TestOpfsBrowserRead", store("reload"));
    await tab.page.close();
    await (await openTab(context)).run("TestOpfsBrowserRead", store("reload"));
  },
  // a tab closed at five points of a stream of writes
  async closed(context) {
    for (let i = 0; i < 5; i += 1) {
      const tab = await openTab(context);
      tab.run("TestOpfsBrowserWriteForever", store(`closed-${i}`)).catch(() => {});
      await tab.line(new RegExp(`^version ${3 + 2 * i}$`));
      await new Promise((resolve) => setTimeout(resolve, 7 * i));
      await tab.page.close();
      const taken = tab.lines.filter((line) => line.startsWith("version ")).at(-1).slice("version ".length);
      await (await openTab(context)).run("TestOpfsBrowserAfterTheEnd", {...store(`closed-${i}`), OPFS_BROWSER_VERSION: taken});
    }
  },
  async tabs(context) {
    const first = await openTab(context);
    await first.run("TestOpfsBrowserWrite", store("tabs"));
    first.run("TestOpfsBrowserHolds", store("tabs")).catch(() => {});
    await first.line(/^holds$/);
    const second = await openTab(context);
    await second.run("TestOpfsBrowserIsHeld", store("tabs"));
    await first.page.close();
    await second.run("TestOpfsBrowserRead", store("tabs"));
  },
  async quota(context) {
    const tab = await openTab(context);
    const cdp = await context.newCDPSession(tab.page);
    await cdp.send("Storage.overrideQuotaForOrigin", {origin, quotaSize: 32 * 1024 * 1024});
    await tab.run("TestOpfsBrowserFillsTheQuota", store("quota"));
  },
  async cleared(context) {
    const tab = await openTab(context);
    await tab.run("TestOpfsBrowserWrite", store("cleared"));
    const cleared = tab.run("TestOpfsBrowserIsCleared", store("cleared"));
    cleared.catch(() => {});
    await tab.line(/^open$/);
    const cdp = await context.newCDPSession(tab.page);
    await cdp.send("Storage.clearDataForOrigin", {origin, storageTypes: "all"});
    await cleared;
    await tab.run("TestOpfsBrowserEmpty", store("cleared"));
  },
  // a private window works as any other, and the next one finds nothing of it
  async private(context) {
    const browser = await chromium.launch(launch);
    try {
      const window = await browser.newContext();
      const tab = await openTab(window);
      const {quota} = await tab.page.evaluate(() => navigator.storage.estimate());
      const persists = await tab.page.evaluate(() => navigator.storage.persist());
      console.log(`    a private window: quota ${quota}, persist() ${persists}`);
      await tab.run("TestOpfsBrowserWrite", store("private"));
      await tab.page.reload();
      await tab.run("TestOpfsBrowserRead", store("private"));
      await window.close();
      await (await openTab(await browser.newContext())).run("TestOpfsBrowserEmpty", store("private"));
    } finally {
      await browser.close();
    }
  },
};

let failed = 0;
try {
  for (const name of wanted.length ? wanted : Object.keys(PARTS)) {
    const profile = mkdtempSync(path.join(tmpdir(), "opfs-chromium-"));
    const context = await chromium.launchPersistentContext(profile, launch);
    const began = Date.now();
    let outcome = "ok";
    try {
      await PARTS[name](context);
    } catch (error) {
      failed += 1;
      outcome = `FAILED: ${error.message}`;
    } finally {
      await context.close();
      rmSync(profile, {recursive: true, force: true});
    }
    console.log(`${name}: ${outcome} in ${Date.now() - began} ms`);
  }
} finally {
  server.close();
}
process.exit(failed ? 1 : 0);
