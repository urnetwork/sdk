// Whole programs of Go's, in the Worker that every app ships.

import assert from "node:assert/strict";
import { test } from "node:test";

import { decodeMessage, encodeMessage } from "../message.mjs";
import { joinBytes } from "../module.mjs";
import { EngineWorker } from "../worker.mjs";
import { buildGo } from "./build-go.mjs";
import { control, frame, framesIn } from "./frames.mjs";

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

test("a reader that takes nothing holds up its own stream alone, and a visitor is answered", async () => {
  for (const endsLate of [false, true]) {
    let printed = "";
    let heldByteCount = 0;
    let mostHeldByteCount = 0;
    let slowIsRead = false;
    let said = "";
    const opened = [];
    const ended = await new Promise((resolve) => {
      const send = (frames) => setImmediate(() => worker.receive(encodeMessage({ type: "pipe", run: 1 }, frames)));
      // stream 1 is the slow reader's, 3 echoes, 5 is a listener with one visitor, on 2
      const take = ([number, ...fields]) => {
        if (number === 3) {
          send(joinBytes([control(1, 3, fields[0].length), frame(3, fields[0])]));
        } else if (number === 1) {
          heldByteCount += fields[0].length;
          mostHeldByteCount = Math.max(mostHeldByteCount, heldByteCount);
        } else if (number === 2) {
          said += fields[0];
        } else if (number === 0 && fields[0] === 2 && fields[1] === 3) {
          slowIsRead = true;
        }
        if (slowIsRead && 0 < heldByteCount) {
          send(control(1, 1, heldByteCount));
          heldByteCount = 0;
        }
      };
      const worker = new EngineWorker((buffer) => {
        const { head, bytes } = decodeMessage(buffer);
        if (head.type === "started") {
          opened.push(...head.areas);
        } else if (head.type === "output") {
          printed += decode(bytes);
        } else if (head.type === "open") {
          opened.push(head.stream);
          if (head.stream === 5) {
            send(joinBytes([control(3, 2, 5), frame(2, "hello")]));
          }
        } else if (head.type === "pipe") {
          framesIn(bytes).forEach(take);
        } else if (head.type === "ended") {
          resolve(head);
        }
      }, { endsLate });
      const file = buildGo("pipe", ["-buildmode=c-shared"]);
      worker.receive(encodeMessage({ type: "start", run: 1, args: ["app"], pipeAreas: ["ur.echo", "ur.evs"] }, file));
    });
    assert.equal(printed, '200 answers while a slow reader took nothing\nthe slow reader took 1 MB\na visitor said "hello"\n');
    assert.deepEqual([ended.reason, ended.code, said], ["exited", 0, "welcome"]);
    assert.deepEqual(opened, ["ur.echo", 1, 3, 5]);
    assert.equal(mostHeldByteCount, 64 * 1024);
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
