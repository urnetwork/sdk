import assert from "node:assert/strict";
import { test } from "node:test";

import { Bridge } from "../bridge.mjs";
import { joinBytes } from "../module.mjs";
import { Pipe, STREAM_BYTE_COUNT } from "../pipe.mjs";
import { ProgramExit } from "../wasi.mjs";
import { control, frame, framesIn } from "./frames.mjs";
import { TYPE, op, wasm } from "./wasm.mjs";

// A pipe with what it passed on: ["ur.evs", 1] for a stream that the file opened, else frames as framesIn reads them.
function openPipe(options) {
  const passed = [];
  const pipe = new Pipe({
    opened: (area, number) => passed.push([area, number]),
    send: (frames) => passed.push(...framesIn(frames)),
    ...options,
  });
  return { pipe, taken: () => passed.splice(0) };
}

test("frames go out in the file's order, gathered until it waits", () => {
  const { pipe, taken } = openPipe();
  pipe.open("ur.evs", 1);
  pipe.write(frame(1, "read notes"));
  pipe.write(joinBytes([frame(1, "more"), frame(1)]));
  assert.deepEqual(taken(), [["ur.evs", 1]]);
  pipe.open("ur.mail", 3);
  assert.deepEqual(taken(), [[1, "read notes"], [1, "more"], [1, ""], ["ur.mail", 3]]);
  pipe.open("ur.mail", 5);
  taken();
  pipe.write(frame(3, "x".repeat(40_000)));
  assert.deepEqual(taken(), []);
  pipe.write(frame(5, "y".repeat(40_000)));
  assert.equal(taken().length, 2, "80 KB waited for more");
  pipe.idle();
  assert.deepEqual(taken(), []);
});

test("a stream is written to only as far as its reader lets it, and no other one waits for it", () => {
  const { pipe } = openPipe();
  const part = "x".repeat(STREAM_BYTE_COUNT / 2);
  pipe.open("ur.evs", 1);
  pipe.open("ur.evs", 3);
  pipe.write(frame(1, part));
  pipe.write(frame(1, part));
  assert.throws(() => pipe.write(frame(1, "x")), /more on stream 1 than it may/);
  pipe.write(frame(3, part));
  pipe.receive(control(1, 1, 5));
  pipe.write(frame(1, "12345"));
  assert.throws(() => pipe.write(frame(1, "6")), /than it may/);
});

test("the file gives back what it was sent, and no more", () => {
  const { pipe, taken } = openPipe();
  pipe.open("ur.evs", 1);
  pipe.receive(frame(1, "answer"));
  pipe.write(control(1, 1, 4));
  pipe.write(control(1, 1, 2));
  assert.throws(() => pipe.write(control(1, 1, 1)), /gave back more/);
  assert.throws(() => pipe.write(control(1, 1, 0)), /not a control frame/);
  pipe.idle();
  assert.deepEqual(taken(), [["ur.evs", 1], [0, 1, 1, 4], [0, 1, 1, 2]]);
});

test("a visitor's stream begins with the app's frame, and ends with both sides or at once", () => {
  const { pipe, taken } = openPipe();
  pipe.open("ur.tls", 1);
  assert.throws(() => pipe.write(frame(2, "too early")), /stream 2 was never open/);
  pipe.receive(joinBytes([control(3, 2, 1), frame(2, "GET /"), frame(2)]));
  pipe.write(joinBytes([frame(2, "200"), frame(2)]));
  assert.equal(pipe.streamCount, 1);
  pipe.receive(joinBytes([control(3, 4, 1), frame(4, "GET /"), control(2, 4, 0)]));
  assert.equal(pipe.streamCount, 1);
  pipe.idle();
  assert.deepEqual(taken(), [["ur.tls", 1], [2, "200"], [2, ""]]);
  // the file didn't know yet: what it says of a stream that is over goes nowhere, and what lies around it goes on
  pipe.write(joinBytes([frame(1, "a"), frame(4, "200"), control(1, 4, 5), frame(1, "b"), control(2, 4, 0), frame(2, "late")]));
  pipe.idle();
  assert.deepEqual(taken(), [[1, "a"], [1, "b"]]);
  // the app doesn't know yet that the file ended one
  pipe.write(control(2, 1, 0));
  pipe.receive(joinBytes([frame(1, "late"), control(1, 1, 7), control(2, 1, 0)]));
  assert.equal(pipe.streamCount, 0);
});

test("a file that breaks a rule is told apart from one that was late", () => {
  for (const [rule, act] of [
    ["an even stream", (pipe) => pipe.open("ur.evs", 2)],
    ["a stream twice", (pipe) => pipe.open("ur.evs", 1)],
    ["bytes on a stream that was never open", (pipe) => pipe.write(frame(3, "x"))],
    ["bytes after its own end", (pipe) => pipe.write(joinBytes([frame(1), frame(1, "x")]))],
    ["a visitor of its own", (pipe) => pipe.write(control(3, 2, 1))],
    ["an end of a stream that was never open", (pipe) => pipe.write(control(2, 6, 0))],
    ["a control frame of another length", (pipe) => pipe.write(frame(0, "x"))],
    ["a frame that is cut off", (pipe) => pipe.write(frame(1, "hello").subarray(0, 10))],
    ["a head that is cut off", (pipe) => pipe.write(frame(1).subarray(0, 7))],
    ["a frame that is too long", (pipe) => pipe.write(frame(1, "x".repeat(64 * 1024 + 1)))],
  ]) {
    const { pipe } = openPipe();
    pipe.open("ur.evs", 1);
    assert.throws(() => act(pipe), { name: "PipeError" }, rule);
  }
});

test("a file that opens streams without end is ended, also where it ends each at once", () => {
  const all = openPipe({ maxStreamCount: 10 });
  assert.throws(() => {
    for (let number = 1; ; number += 2) {
      all.pipe.open("ur.evs", number);
      all.pipe.idle();
    }
  }, /too many streams/);
  assert.equal(all.pipe.streamCount, 10);

  const each = openPipe({ maxStreamCount: 10 });
  let number = 1;
  const openAndEnd = () => {
    each.pipe.open("ur.evs", number);
    each.pipe.write(control(2, number, 0));
    number += 2;
  };
  for (let i = 0; i < 100; i += 1) {
    openAndEnd();
    each.pipe.idle();
  }
  assert.throws(() => {
    for (;;) {
      openAndEnd();
    }
  }, /too many streams/);
  assert.equal(number, 1 + 2 * 110);
});

// A file with these bodies, joined to a bridge. Address 0 has a frame of stream 1 with "hello", 13 bytes; 100 on is free.
const OPEN = 0;
const WRITE = 1;
const READ = 2;
const IDLE = 3;
const EXIT = 4;

async function start({ onStart = [], onData = [] }) {
  const events = [];
  const bridge = new Bridge({
    pipeAreas: ["ur.evs"],
    opened: (area, number) => events.push([area, number]),
    sendFrames: (frames) => events.push(...framesIn(frames)),
    ended: (end) => events.push(end),
  });
  const file = wasm({
    imports: [
      ["ur.evs", "open", TYPE.open],
      ["ur.pipe", "write", TYPE.pipeWrite],
      ["ur.pipe", "read", TYPE.pipeRead],
      ["ur.rt", "idle", TYPE.idle],
      ["wasi_snapshot_preview1", "proc_exit", TYPE.exit],
    ],
    functions: [["ur_start", TYPE.none, ...onStart], ["ur_data", TYPE.data, ...onData], ["ur_wake", TYPE.none]],
    data: "\x01\0\0\0\x05\0\0\0hello",
  });
  const instance = await WebAssembly.instantiate(await WebAssembly.compile(file), {
    ...bridge.imports(),
    wasi_snapshot_preview1: { proc_exit: (code) => { throw new ProgramExit(code); } },
  });
  bridge.attach(instance.exports);
  bridge.start();
  return { bridge, memory: instance.exports.memory, taken: () => events.splice(0) };
}

const open = (number) => [...op.i32(number), ...op.call(OPEN)];
const write = (pointer, byteCount) => [...op.i32(pointer), ...op.i32(byteCount), ...op.call(WRITE)];
const read = (pointer, byteCount) => [...op.i32(pointer), ...byteCount, ...op.call(READ)];
const idle = [...op.i64(-1), ...op.call(IDLE)];

test("a file writes, waits with a stream open, and reads what comes", async () => {
  // it reads in two parts and ends with the length of the second
  const app = await start({
    onStart: [...open(1), ...write(0, 13), ...idle],
    onData: [...read(100, op.i32(8)), ...op.drop, ...read(200, op.i32(1000)), ...op.call(EXIT)],
  });
  assert.deepEqual(app.taken(), [["ur.evs", 1], [1, "hello"]], "a file that waits for a stream ended, or wrote nothing");
  app.bridge.receive(frame(1, "answer"));
  assert.deepEqual(app.taken(), [{ reason: "exited", code: 6 }]);
  assert.equal(new TextDecoder().decode(new Uint8Array(app.memory.buffer, 200, 6)), "answer");
  // nothing reaches a file that has ended
  app.bridge.receive(frame(1, "late"));
  assert.deepEqual(app.taken(), []);
});

test("what a file wrote before its end still goes out", async () => {
  const app = await start({ onStart: [...open(1), ...write(0, 13), ...op.i32(3), ...op.call(EXIT)] });
  assert.deepEqual(app.taken(), [["ur.evs", 1], [1, "hello"], { reason: "exited", code: 3 }]);
});

test("a file that has ended its streams and waits for nothing else has a deadlock", async () => {
  const app = await start({ onStart: [...open(1), ...write(0, 13), ...idle], onData: [...read(100, op.local(0)), ...op.drop, ...idle] });
  app.taken();
  app.bridge.receive(control(2, 1, 0));
  assert.deepEqual(app.taken(), [{ reason: "deadlock" }]);
});

test("a file that leaves bytes, or reads and writes beside its memory, is ended", async () => {
  for (const [rule, bodies] of [
    ["bytes are left", { onStart: [...open(1), ...idle], onData: [...read(100, op.i32(8)), ...op.drop] }],
    ["a read outside of the memory", { onStart: [...open(1), ...idle], onData: [...read(65530, op.local(0)), ...op.drop] }],
    ["a write outside of the memory", { onStart: [...open(1), ...write(65530, 13)] }],
    ["a write in an endless loop", { onStart: [...open(1), ...op.forever(write(0, 13))] }],
  ]) {
    const app = await start(bodies);
    app.bridge.receive(frame(1, "answer"));
    assert.equal(app.taken().at(-1).reason, "failed", rule);
  }
});
