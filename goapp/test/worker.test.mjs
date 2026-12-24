import assert from "node:assert/strict";
import { test } from "node:test";
import { gzipSync } from "node:zlib";

import { decodeMessage, encodeMessage } from "../message.mjs";
import { EngineWorker } from "../worker.mjs";
import { buildGo } from "./build-go.mjs";
import { TYPE, op, wasm } from "./wasm.mjs";

const encode = (value) => new TextEncoder().encode(value);
const decode = (bytes) => new TextDecoder().decode(bytes);

// An engine's Worker without a Worker, and an app that gives it the toolchain's files in pieces.
class Engine {
  constructor(toolchain = {}) {
    this.toolchain = toolchain;
    this.messages = [];
    this.wanted = [];
    this.waiting = null;
    this.worker = new EngineWorker((buffer) => {
      const { head, bytes } = decodeMessage(buffer);
      if (head.type === "want") {
        this.wanted.push(head.name);
        queueMicrotask(() => this.give(head));
        return;
      }
      this.messages.push({ ...head, bytes: bytes.slice() });
      this.waiting?.();
    });
  }

  send(head, bytes) {
    this.worker.receive(encodeMessage(head, bytes));
  }

  give({ name, plain }) {
    const file = this.toolchain[name];
    if (!file) {
      this.send({ type: "file", name, missing: true });
      return;
    }
    const bytes = plain ? file : new Uint8Array(file.packed ?? gzipSync(file, { level: 1 }));
    const half = Math.floor(bytes.byteLength / 2);
    this.send({ type: "file", name, last: false }, bytes.subarray(0, half));
    this.send({ type: "file", name, last: true }, bytes.subarray(half));
  }

  async next(...types) {
    for (;;) {
      const at = this.messages.findIndex((message) => types.includes(message.type));
      if (0 <= at) {
        return this.messages.splice(at, 1)[0];
      }
      await new Promise((resolve) => { this.waiting = resolve; });
    }
  }
}

test("a tool gets files of the toolchain and of the message, and its outputs come back", async () => {
  const engine = new Engine({ "files.wasm": buildGo("files"), "given.txt": encode("given") });
  const tool = {
    type: "tool",
    module: "files.wasm",
    args: ["files"],
    files: [{ path: "/work/first", byteCount: 5 }, { path: "/in/given.txt", name: "given.txt" }, { path: "/work/second", byteCount: 6 }],
    outputs: ["/out/result", "/out/none", "/work/second"],
    maxFileByteCount: 32 * 1024 * 1024,
  };
  for (const run of [1, 2]) {
    engine.send({ ...tool, run }, encode("firstsecond"));
    const ended = await engine.next("ended");
    assert.equal(decode((await engine.next("output")).bytes), "args files\n");
    const errors = await engine.next("output");
    assert.deepEqual([errors.run, errors.stream, decode(errors.bytes)], [run, 2, "to stderr\n"]);
    assert.deepEqual([ended.run, ended.reason, ended.code], [run, "exited", 7]);
    assert.deepEqual(ended.outputs, [{ path: "/out/result", byteCount: 6 }, { path: "/out/none", missing: true }, { path: "/work/second", byteCount: 6 }]);
    assert.equal(decode(ended.bytes), "resultsecond");
    assert.ok(0 < ended.stats.memoryByteCount);
  }
  // the first run changed the file it was given, and the second still found it as it lies in the toolchain
  assert.deepEqual(engine.wanted.toSorted(), ["files.wasm", "given.txt"], "a file was asked for twice");
});

test("a tool without its files is refused, and the next one runs", async () => {
  const damaged = Object.assign(encode("x"), { packed: encode("not gzip") });
  const engine = new Engine({ "work.wasm": buildGo("work"), damaged });
  engine.send({ type: "tool", run: 1, module: "none.wasm", args: [] });
  assert.deepEqual([(await engine.next("ended")).code, engine.wanted.length], ["no_file", 1]);
  engine.send({ type: "tool", run: 2, module: "work.wasm", args: [], files: [{ path: "/a", name: "none" }] });
  assert.equal((await engine.next("ended")).code, "no_file");
  engine.send({ type: "tool", run: 3, module: "work.wasm", args: [], files: [{ path: "/a", name: "damaged" }] });
  assert.equal((await engine.next("ended")).reason, "failed");
  engine.send({ type: "tool", run: 4, module: "work.wasm", args: [] });
  engine.send({ type: "tool", run: 5, module: "work.wasm", args: [] });
  assert.deepEqual([(await engine.next("ended")).code], ["busy"]);
  const ended = await engine.next("ended");
  assert.deepEqual([ended.run, ended.reason, ended.code], [4, "exited", 0]);
});

const AREAS = [["ur.echo", ["echo"]]];
const IMPORTS = [["ur.echo", "echo", TYPE.call], ["ur.rt", "idle", TYPE.idle], ["wasi_snapshot_preview1", "proc_exit", TYPE.exit], ["wasi_snapshot_preview1", "fd_write", TYPE.write]];

test("a Go app's areas are named, its call is answered, and it ends by itself", async () => {
  const file = wasm({
    imports: IMPORTS,
    functions: [
      ["ur_start", TYPE.none, op.i32(4), op.i32(0), op.i32(5), op.call(0), op.i64(-1), op.call(1)],
      ["ur_done", TYPE.call, op.local(2), op.call(2)],
      ["ur_wake", TYPE.none],
    ],
    data: "hello",
  });
  const engine = new Engine();
  engine.send({ type: "start", run: 1, args: ["app"], areas: AREAS }, file);
  assert.deepEqual((await engine.next("started")).areas, ["ur.echo"]);
  const call = await engine.next("call");
  assert.deepEqual([call.run, call.area, call.name, call.id, decode(call.bytes)], [1, "ur.echo", "echo", 4, "hello"]);
  engine.send({ type: "answer", run: 7, id: 4, code: 0 }, encode("another run's"));
  engine.send({ type: "answer", run: 1, id: 4, code: 0 }, call.bytes);
  const ended = await engine.next("ended");
  assert.deepEqual([ended.reason, ended.code, ended.stats.memoryByteCount], ["exited", 5, 65536]);
  // the same file where the app doesn't offer the area
  engine.send({ type: "start", run: 2, args: ["app"], areas: [] }, file);
  const refused = await engine.next("ended");
  assert.deepEqual([refused.reason, refused.code], ["refused", "unknown_import"]);
});

test("an ordinary wasip1 program runs as an app, with no environment and no file but its own", async () => {
  const engine = new Engine();
  engine.send({ type: "start", run: 1, args: ["work"], areas: AREAS }, buildGo("work"));
  const ended = await engine.next("ended");
  assert.deepEqual([ended.reason, ended.code], ["exited", 0]);
  assert.match(decode((await engine.next("output")).bytes), /^100000 records/);
  engine.send({ type: "start", run: 2, args: ["files"], areas: AREAS }, buildGo("files"));
  // it panics at its first line, which reads a file that only a tool's caller could have given
  assert.deepEqual([(await engine.next("ended")).code, engine.wanted.length], [2, 0]);
});

test("a program that prints without end sends a bounded part of it, and says what it left out", async () => {
  // 1 KB at a time, 32 MB in all
  const file = wasm({
    imports: IMPORTS,
    functions: [
      ["_start", TYPE.none, op.i32(0), op.setGlobal(0), op.forever(
        op.i32(1), op.i32(0), op.i32(1), op.i32(2000), op.call(3), op.drop,
        op.global(0), op.i32(1), op.add, op.setGlobal(0),
        op.global(0), op.i32(32 * 1024), op.equal, op.if(op.i32(0), op.call(2)),
      )],
    ],
    globals: 1,
    // one buffer: address 8, 1024 bytes
    data: "\x08\0\0\0\0\x04\0\0",
  });
  const engine = new Engine();
  engine.send({ type: "start", run: 1, args: [], areas: AREAS }, file);
  await engine.next("ended");
  const outputs = engine.messages.filter((message) => message.type === "output");
  const sent = outputs.reduce((sum, message) => sum + message.bytes.byteLength, 0);
  const dropped = outputs.reduce((sum, message) => sum + message.droppedByteCount, 0);
  assert.equal(sent + dropped, 32 * 1024 * 1024);
  assert.ok(4 * 1024 * 1024 - 1024 <= sent && sent < 24 * 1024 * 1024, `${sent} bytes were sent`);
  assert.ok(outputs.length < 1000, `${outputs.length} messages`);
});

test("a file of the toolchain is read as it is, and one it doesn't have is refused", async () => {
  const engine = new Engine({ "manifest.json": encode("{}") });
  engine.send({ type: "read", run: 1, name: "manifest.json" });
  const { bytes, ...ended } = await engine.next("ended");
  assert.deepEqual([ended.run, ended.reason, decode(bytes)], [1, "exited", "{}"]);
  engine.send({ type: "read", run: 2, name: "manifest" });
  assert.equal((await engine.next("ended")).code, "no_file");
});

test("a file of the toolchain runs as an app does, with calls", async () => {
  const engine = new Engine({ "driver.wasm": buildGo("echo", ["-buildmode=c-shared"]) });
  const start = { type: "start", args: ["driver"], areas: [["ur.echo", ["echo"]]] };
  engine.send({ ...start, run: 1, module: "driver.wasm" });
  let message = await engine.next("call", "ended");
  while (message.type === "call") {
    engine.send({ type: "answer", run: 1, id: message.id, code: 0 }, message.bytes);
    message = await engine.next("call", "ended");
  }
  assert.deepEqual([message.reason, message.code], ["exited", 0]);
  engine.send({ ...start, run: 2, module: "other.wasm" });
  assert.equal((await engine.next("ended")).code, "no_file");
});
