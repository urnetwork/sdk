// Whole programs of Go's, in the Worker that every app ships.

import assert from "node:assert/strict";
import { test } from "node:test";

import { decodeMessage, encodeMessage } from "../message.mjs";
import { EngineWorker } from "../worker.mjs";
import { buildGo } from "./build-go.mjs";

const decode = (bytes) => new TextDecoder().decode(bytes);

// Runs a file as a Go app, echoing its calls. Answers its end, with what it printed.
function runApp(file, { args = ["app"], areas = [["ur.echo", ["echo"]]], ...options } = {}) {
  return new Promise((resolve) => {
    const printed = { 1: "", 2: "" };
    const calls = [];
    const worker = new EngineWorker((buffer) => {
      const { head, bytes } = decodeMessage(buffer);
      if (head.type === "output") {
        printed[head.stream] += decode(bytes);
      } else if (head.type === "call") {
        calls.push(head.id);
        const answer = encodeMessage({ type: "answer", run: head.run, id: head.id, code: 0 }, bytes);
        setImmediate(() => worker.receive(answer));
      } else if (head.type === "ended") {
        resolve({ ...head, printed, callCount: calls.length });
      }
    }, options);
    worker.receive(encodeMessage({ type: "start", run: 1, args, areas }, file));
  });
}

test("a Go app's goroutines call the host and each gets its own answer", async () => {
  // and the same where its loops look up now and then
  for (const endsLate of [false, true]) {
    const ended = await runApp(buildGo("echo", ["-buildmode=c-shared"]), { endsLate });
    assert.equal(ended.printed[1], "1000 calls one by one\n1000 calls of 1 KB, 50 at a time\n");
    assert.deepEqual([ended.reason, ended.code, ended.callCount], ["exited", 0, 2000]);
  }
});

test("a hostile Go app finds nothing that isn't its own", async () => {
  const ended = await runApp(buildGo("hostile"), { args: ["app", process.cwd(), import.meta.filename] });
  assert.equal(ended.printed[1], "looked everywhere\n");
  assert.equal(ended.code, 0);
});

test("a program that uses net/http serves itself", async () => {
  for (const endsLate of [false, true]) {
    const ended = await runApp(buildGo("web"), { endsLate });
    assert.equal(ended.printed[1], "1000 requests, 7890 bytes\n");
    assert.equal(ended.code, 0);
  }
});
