import assert from "node:assert/strict";
import { test } from "node:test";

import { Bridge, BridgeCode } from "../bridge.mjs";
import { ProgramExit } from "../wasi.mjs";
import { TYPE, op, wasm } from "./wasm.mjs";

const ECHO = 0;
const IDLE = 1;
const TAKE = 2;
const EXIT = 3;
const IMPORTS = [
  ["ur.echo", "echo", TYPE.call],
  ["ur.rt", "idle", TYPE.idle],
  ["ur.rt", "take", TYPE.take],
  ["wasi_snapshot_preview1", "proc_exit", TYPE.exit],
];

const call = (id, pointer = 0, byteCount = 5) => [...op.i32(id), ...op.i32(pointer), ...op.i32(byteCount), ...op.call(ECHO)];
const idle = (due) => [...op.i64(due), ...op.call(IDLE)];
const exit = (code) => [...op.i32(code), ...op.call(EXIT)];
const count = (global) => [...op.global(global), ...op.i32(1), ...op.add, ...op.setGlobal(global)];

// Starts a file whose three exports have these bodies. `next` waits for the next call it makes or for its end.
async function start({ onStart = [], onDone = [], onWake = [], ...options }) {
  const events = [];
  const waiting = [];
  const push = (event) => (0 < waiting.length ? waiting.shift()(event) : events.push(event));
  const bridge = new Bridge({
    areas: new Map([["ur.echo", new Set(["echo"])]]),
    send: (sent) => push({ call: sent }),
    ended: (end) => push({ end }),
    ...options,
  });
  const bytes = wasm({
    imports: IMPORTS,
    functions: [["ur_start", TYPE.none, ...onStart], ["ur_done", TYPE.call, ...onDone], ["ur_wake", TYPE.none, ...onWake]],
    globals: 2,
    data: "hello",
  });
  const instance = await WebAssembly.instantiate(await WebAssembly.compile(bytes), {
    ...bridge.imports(),
    wasi_snapshot_preview1: { proc_exit: (code) => { throw new ProgramExit(code); } },
  });
  bridge.attach(instance.exports);
  bridge.start();
  return {
    bridge,
    memory: instance.exports.memory,
    events,
    next: () => (0 < events.length ? Promise.resolve(events.shift()) : new Promise((resolve) => { waiting.push(resolve); })),
  };
}

const encode = (value) => new TextEncoder().encode(value);
const decode = (bytes) => new TextDecoder().decode(bytes);
const settle = () => new Promise((resolve) => { setTimeout(resolve, 20); });

test("a call goes out with its bytes and its answer comes back into the file's memory", async () => {
  // the answer's bytes go to address 100, and its code is the exit code
  const app = await start({
    onStart: [...call(7), ...idle(-1)],
    onDone: [...op.local(0), ...op.i32(100), ...op.local(2), ...op.call(TAKE), ...op.drop, ...op.local(1), ...op.call(EXIT)],
  });
  const { call: sent } = await app.next();
  assert.deepEqual({ ...sent, bytes: decode(sent.bytes) }, { area: "ur.echo", name: "echo", id: 7, bytes: "hello" });
  await settle();
  assert.equal(app.events.length, 0, "a file that waits for an answer ended");
  app.bridge.answer(8, 0, encode("another's"));
  assert.equal(app.events.length, 0, "an answer to no call reached the file");
  app.bridge.answer(7, 3, encode("answer"));
  assert.deepEqual(await app.next(), { end: { reason: "exited", code: 3 } });
  assert.equal(decode(new Uint8Array(app.memory.buffer, 100, 6)), "answer");
  // nothing reaches a file that has ended
  app.bridge.answer(7, 0, encode("late"));
  assert.equal(app.events.length, 0);
});

test("an answer is gone once its ur_done has returned", async () => {
  // the second answer's ur_done tries to take the first's
  const app = await start({
    onStart: [...call(1), ...call(2), ...idle(-1)],
    onDone: [
      ...op.local(0), ...op.i32(2), ...op.equal,
      ...op.if(op.i32(1), op.i32(100), op.i32(5), op.call(TAKE), op.call(EXIT)),
      ...idle(-1),
    ],
  });
  await app.next();
  await app.next();
  app.bridge.answer(1, 0, encode("first"));
  app.bridge.answer(2, 0, encode("second"));
  assert.deepEqual(await app.next(), { end: { reason: "exited", code: 0 } });
});

test("a timer wakes the file when it is due, and a later answer keeps the new one", async () => {
  // ur_wake ends the file; the answer asks for a wait that is longer than the first
  const begun = performance.now();
  const app = await start({
    onStart: [...call(1), ...idle(10_000_000)],
    onDone: idle(120_000_000),
    onWake: exit(9),
  });
  await app.next();
  app.bridge.answer(1, 0, encode(""));
  assert.deepEqual(await app.next(), { end: { reason: "exited", code: 9 } });
  assert.ok(119 <= performance.now() - begun);
});

test("a timer that is due wakes the file on a turn of its own", async () => {
  let turns = 0;
  const app = await start({ onStart: idle(0), onWake: exit(1), idled: () => { turns += 1; } });
  assert.equal(app.events.length, 0);
  assert.deepEqual(await app.next(), { end: { reason: "exited", code: 1 } });
  assert.equal(turns, 1);
});

test("a file that waits for nothing has a deadlock", async () => {
  const app = await start({ onStart: idle(-1) });
  assert.deepEqual(await app.next(), { end: { reason: "deadlock" } });
});

test("a trap ends the file, in main and in an answer", async () => {
  const inMain = await start({ onStart: op.trap });
  assert.equal((await inMain.next()).end.reason, "failed");
  const inAnswer = await start({ onStart: call(1), onDone: op.trap });
  await inAnswer.next();
  inAnswer.bridge.answer(1, 0, encode(""));
  assert.equal((await inAnswer.next()).end.reason, "failed");
});

test("a broken rule ends the file", async () => {
  for (const [rule, onStart] of [
    ["an id of zero", call(0)],
    ["an id that is still open", [...call(1), ...call(1)]],
    ["a request outside of the memory", call(1, 65536, 1)],
    ["a request that is too long", call(1, 65535, 2)],
    ["a request of a negative length", call(1, 0, -1)],
  ]) {
    const app = await start({ onStart });
    let event = await app.next();
    if (event.call) {
      event = await app.next();
    }
    assert.equal(event.end?.reason, "failed", rule);
  }
  const app = await start({
    onStart: call(1),
    onDone: [...op.local(0), ...op.i32(65530), ...op.i32(100), ...op.call(TAKE), ...op.drop],
  });
  await app.next();
  app.bridge.answer(1, 0, encode("answer"));
  assert.equal((await app.next()).end.reason, "failed");
});

test("calls over the limit are refused one by one, and the rest are answered", async () => {
  // three calls where two may be open; the file ends at the third answer, with the first refusal's code + 2
  const app = await start({
    maxOpenCallCount: 2,
    onStart: [...call(1), ...call(2), ...call(3), ...idle(-1)],
    onDone: [
      ...op.local(0), ...op.i32(3), ...op.equal, ...op.if(op.local(1), op.i32(2), op.add, op.setGlobal(1)),
      ...count(0), ...op.global(0), ...op.i32(3), ...op.equal, ...op.if(op.global(1), op.call(EXIT)),
      ...idle(-1),
    ],
  });
  assert.equal((await app.next()).call.id, 1);
  assert.equal((await app.next()).call.id, 2);
  app.bridge.answer(1, 0, encode(""));
  await settle();
  assert.equal(app.events.length, 0);
  app.bridge.answer(2, 0, encode(""));
  assert.deepEqual(await app.next(), { end: { reason: "exited", code: BridgeCode.overLimit + 2 } });

  // the same for the requests' bytes
  const large = await start({ maxOpenByteCount: 9, onStart: [...call(1), ...call(2), ...idle(-1)], onDone: [...op.local(0), ...op.call(EXIT)] });
  await large.next();
  assert.deepEqual(await large.next(), { end: { reason: "exited", code: 2 } });
});

test("a file that calls without ever waiting is ended, and what it asked for is bounded", async () => {
  const app = await start({
    maxOpenCallCount: 100,
    onStart: op.forever(count(0), op.global(0), op.i32(0), op.i32(5), op.call(ECHO)),
  });
  assert.equal(app.events.filter((event) => event.call).length, 100);
  assert.match(app.events.at(-1).end.message, /without ever waiting/);
});

test("nothing calls a file that was stopped", async () => {
  const app = await start({ onStart: [...call(1), ...idle(5_000_000)], onWake: exit(1), onDone: exit(2) });
  await app.next();
  app.bridge.stop();
  app.bridge.answer(1, 0, encode(""));
  await settle();
  assert.equal(app.events.length, 0);
});
