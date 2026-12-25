import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { Worker } from "node:worker_threads";

import { buildEngine } from "../build.mjs";
import { decodeMessage, encodeMessage } from "../message.mjs";
import { connect } from "../page.mjs";
import { TYPE, op, wasm } from "./wasm.mjs";

const engineHtml = readFileSync(new URL("../engine.html", import.meta.url), "utf8");

// The Worker's source as it lies in engine.html, in a thread of Node.
function createWorker() {
  const source = /<script type="text\/plain" id="worker">([\s\S]*?)<\/script>/.exec(engineHtml)[1];
  const thread = new Worker(`
    const { parentPort } = require("node:worker_threads");
    globalThis.self = { postMessage: (value, transfer) => parentPort.postMessage(value, transfer) };
    parentPort.on("message", (data) => self.onmessage({ data }));
    ${source}`, { eval: true });
  const worker = {
    postMessage: (value, transfer) => thread.postMessage(value, transfer),
    terminate: () => { worker.terminated = thread.terminate(); },
  };
  thread.on("message", (data) => worker.onmessage({ data }));
  thread.on("error", (error) => worker.onerror({ message: error.message }));
  return worker;
}

// The page joined as in an app, with the app's side of it.
function openPage(kind) {
  const messages = [];
  let waiting = null;
  const workers = [];
  const workerNames = [];
  const arrived = (buffer) => {
    const { head, bytes } = decodeMessage(buffer);
    messages.push({ ...head, bytes });
    waiting?.();
  };
  const toBuffer = (value) => (typeof value === "string" ? Uint8Array.from(Buffer.from(value, "base64")).buffer : value);
  const forms = [];
  let send;
  const window = {};
  if (kind === "android") {
    window.urEngine = { postMessage: (value) => { forms.push(typeof value); arrived(toBuffer(value)); } };
    send = (buffer) => window.urEngine.onmessage({ data: buffer });
  } else if (kind === "apple") {
    window.webkit = { messageHandlers: { urEngine: { postMessage: (value) => { forms.push(typeof value); arrived(toBuffer(value)); } } } };
    send = (buffer) => window.urEngineReceive(Buffer.from(buffer).toString("base64"));
  } else {
    const { port1, port2 } = new MessageChannel();
    const listeners = new Set();
    window.parent = {};
    window.addEventListener = (type, listener) => listeners.add(listener);
    window.removeEventListener = (type, listener) => listeners.delete(listener);
    port1.onmessage = ({ data }) => arrived(data);
    send = (buffer) => port1.postMessage(buffer);
    window.offer = (event) => listeners.forEach((listener) => listener(event));
    window.port = port1;
    window.offered = port2;
  }
  connect(window, (name) => {
    workerNames.push(name);
    const worker = createWorker();
    workers.push(worker);
    return worker;
  });
  return {
    window,
    workers,
    workerNames,
    forms,
    send: (head, bytes) => send(encodeMessage(head, bytes)),
    next: async (type) => {
      for (;;) {
        const at = messages.findIndex((message) => message.type === type);
        if (0 <= at) {
          return messages.splice(at, 1)[0];
        }
        await new Promise((resolve) => { waiting = resolve; });
      }
    },
    close: async () => {
      window.port?.close();
      for (const worker of workers) {
        worker.terminate();
        await worker.terminated;
      }
    },
  };
}

const endless = wasm({ functions: [["_start", TYPE.none, op.forever()]] });
const ends = wasm({ functions: [["_start", TYPE.none]] });

test("engine.html is what its sources give", () => {
  assert.equal(engineHtml, buildEngine(), "run node goapp/build.mjs");
});

test("engine.html lets nothing connect and holds no address", () => {
  const policy = /http-equiv="Content-Security-Policy" content="([^"]+)"/.exec(engineHtml)[1];
  assert.match(policy, /default-src 'none'/);
  assert.match(policy, /connect-src 'none'/);
  assert.doesNotMatch(policy, /https?:|\*|'self'|'unsafe-inline'|'unsafe-eval'|data:/);
  assert.doesNotMatch(engineHtml, /https?:\/\/|\bfetch\(|XMLHttpRequest|WebSocket|importScripts/);
});

for (const kind of ["android", "apple"]) {
  test(`an endless loop is stopped within a second and the engine runs on (${kind})`, async () => {
    const page = openPage(kind);
    assert.equal((await page.next("ready")).version, 2);
    page.send({ type: "start", run: 1, args: [] }, endless);
    await page.next("started");
    await new Promise((resolve) => { setTimeout(resolve, 200); });
    const begun = performance.now();
    page.send({ type: "stop" });
    const ended = await page.next("ended");
    await page.workers[0].terminated;
    assert.deepEqual([ended.run, ended.reason], [1, "stopped"]);
    assert.ok(performance.now() - begun < 1000);
    page.send({ type: "start", run: 2, args: [] }, ends);
    assert.deepEqual([(await page.next("ended")).reason, page.workers.length], ["exited", 2]);
    page.send({ type: "stop" });
    assert.deepEqual([(await page.next("ended")).run], [null]);
    // what the app still sends to the stopped one opens nothing
    page.send({ type: "pipe", run: 2 }, new Uint8Array(8));
    assert.equal(page.workers.length, 2);
    await page.close();
  });
}

test("an app that sends buffers gets buffers, and one that sends base64 gets base64", async () => {
  const page = openPage("android");
  await page.next("ready");
  page.send({ type: "start", run: 1, args: [] }, ends);
  await page.next("ended");
  assert.deepEqual(page.forms, ["string", "object", "object"]);
  await page.close();
});

test("ur.io's frame takes one pair of ports, and only from the page around it", async () => {
  const page = openPage("port");
  const { window } = page;
  window.navigator = { vendor: "Apple Computer, Inc." };
  // a frame that shares the site's origin runs nothing
  window.origin = "https://ur.io";
  const data = { type: "urEngine", toolsByteCount: 5 };
  const port = new MessageChannel();
  window.offer({ source: window.parent, data, ports: [window.offered, port.port1] });
  window.origin = "null";
  window.offer({ source: {}, data, ports: [port.port1, port.port2] });
  window.offer({ source: window.parent, data: "another", ports: [port.port1, port.port2] });
  window.offer({ source: window.parent, data, ports: [] });
  window.offer({ source: window.parent, data, ports: [window.offered, port.port1] });
  assert.equal((await page.next("ready")).toolsByteCount, 5);
  window.offer({ source: window.parent, data, ports: [port.port2, port.port1] });
  page.send({ type: "start", run: 1, args: [] }, ends);
  assert.equal((await page.next("ended")).reason, "exited");
  // the Worker is told of an engine that ends it late
  assert.deepEqual(page.workerNames, ["endsLate"]);
  port.port1.close();
  await page.close();
});

test("ur.io's frame asks the page for files on the second port alone", async () => {
  const page = openPage("port");
  const { window } = page;
  window.origin = "null";
  const files = new MessageChannel();
  const asked = [];
  let woken = () => {};
  files.port1.onmessage = ({ data }) => {
    asked.push(decodeMessage(data).head);
    woken();
  };
  const nextAsked = async () => {
    while (asked.length === 0) {
      await new Promise((resolve) => { woken = resolve; });
    }
    return asked.shift();
  };
  const tell = (head) => files.port1.postMessage(encodeMessage(head));
  window.offer({ source: window.parent, data: { type: "urEngine", toolsByteCount: 0 }, ports: [window.offered, files.port2] });
  await page.next("ready");
  page.send({ type: "tool", run: 1, module: "go-tool.wasm", args: [], outputs: [] });
  assert.deepEqual(await nextAsked(), { type: "want", name: "go-tool.wasm", plain: false });
  tell({ type: "file", name: "go-tool.wasm", missing: true });
  assert.deepEqual([(await page.next("ended")).code], ["no_file"]);

  // a download, one that fails, and one that is stopped and says something more
  page.send({ type: "load", run: 2 });
  assert.deepEqual(await nextAsked(), { type: "load", run: 2 });
  tell({ type: "loaded", run: 2, doneByteCount: 3, byteCount: 5 });
  tell({ type: "loaded", run: 2, doneByteCount: 5, byteCount: 5, last: true });
  assert.deepEqual([(await page.next("loaded")).doneByteCount, (await page.next("loaded")).doneByteCount], [3, 5]);
  assert.deepEqual([(await page.next("ended")).reason], ["exited"]);
  page.send({ type: "load", run: 3 });
  await nextAsked();
  tell({ type: "loaded", run: 3, doneByteCount: 0, byteCount: 5, failed: true });
  assert.deepEqual([(await page.next("ended")).code], ["no_file"]);
  page.send({ type: "load", run: 4 });
  await nextAsked();
  page.send({ type: "stop" });
  assert.deepEqual(await nextAsked(), { type: "stop" });
  assert.deepEqual([(await page.next("ended")).reason], ["stopped"]);
  tell({ type: "loaded", run: 4, doneByteCount: 5, byteCount: 5, last: true });
  page.send({ type: "start", run: 5, args: [] }, ends);
  assert.deepEqual([(await page.next("ended")).run], [5]);
  files.port1.close();
  await page.close();
});

test("where the toolchain is in the app, there is nothing to download", async () => {
  const page = openPage("android");
  assert.equal((await page.next("ready")).toolsByteCount, 0);
  page.send({ type: "load", run: 1 });
  assert.deepEqual([(await page.next("ended")).reason], ["exited"]);
  await page.close();
});
