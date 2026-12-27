import assert from "node:assert/strict";
import { test } from "node:test";

import { ModuleError, checkImports, joinBytes, limitMemory, limitMemoryStream } from "../module.mjs";
import { TYPE, op, wasm } from "./wasm.mjs";

const PAGE = 65536;

// Grows the memory by one page and ends with what memory.grow answers through a trap or not: read from the outside instead.
const grower = (memory) => wasm({ functions: [["grow", TYPE.none, op.i32(1), op.growMemory, op.drop]], memory });

async function pagesAfterGrowing(bytes, times) {
  const { exports } = await WebAssembly.instantiate(await WebAssembly.compile(bytes), {});
  for (let count = 0; count < times; count += 1) {
    exports.grow();
  }
  return exports.memory.buffer.byteLength / PAGE;
}

test("a file's memory stops at the ceiling, whatever maximum it names", async () => {
  assert.equal(await pagesAfterGrowing(grower([1]), 9), 10, "the file as it is");
  assert.equal(await pagesAfterGrowing(limitMemory(grower([1]), 4 * PAGE), 9), 4);
  assert.equal(await pagesAfterGrowing(limitMemory(grower([1, 60000]), 4 * PAGE), 9), 4);
  assert.equal(await pagesAfterGrowing(limitMemory(grower([1, 3]), 4 * PAGE), 9), 3, "a lower maximum of its own");
  assert.equal(await pagesAfterGrowing(limitMemory(grower([1]), 300 * PAGE), 350), 300, "a maximum of two bytes");
});

test("a file that can't be held to the ceiling is refused", () => {
  const refused = (bytes, code) => assert.throws(() => limitMemory(bytes, 4 * PAGE), (error) => error instanceof ModuleError && error.code === code);
  refused(grower([5]), "over_memory");
  refused(new Uint8Array(0), "invalid_file");
  refused(new TextEncoder().encode("package main"), "invalid_file");
  const whole = grower([1]);
  refused(whole.subarray(0, 20), "invalid_file");
  // two memories, or a shared one
  const shared = grower([1, 2]);
  const at = shared.findIndex((byte, index) => byte === 5 && shared[index + 1] === 4 && shared[index + 2] === 1);
  assert.notEqual(at, -1);
  const changed = shared.slice();
  changed[at + 3] = 3;
  refused(changed, "unsupported_file");
  changed.set(shared);
  changed[at + 2] = 2;
  refused(changed, "unsupported_file");
});

test("a file that arrives in pieces becomes the same", async () => {
  const whole = grower([1, 60000]);
  const limited = limitMemory(whole, 4 * PAGE);
  for (const byteCount of [1, 7, 30, whole.byteLength]) {
    const parts = [];
    for (let at = 0; at < whole.byteLength; at += byteCount) {
      parts.push(whole.subarray(at, at + byteCount));
    }
    const output = [];
    await ReadableStream.from(parts).pipeThrough(limitMemoryStream(4 * PAGE)).pipeTo(new WritableStream({ write: (part) => { output.push(part.slice()); } }));
    assert.deepEqual(joinBytes(output), limited, `pieces of ${byteCount}`);
  }
  await assert.rejects(ReadableStream.from([whole.subarray(0, 20)]).pipeThrough(limitMemoryStream(PAGE)).pipeTo(new WritableStream()), ModuleError);
});

test("only offered imports are let in, and the areas are named", async () => {
  const given = new Map([["wasi_snapshot_preview1", new Set(["proc_exit"])], ["ur.rt", new Set(["idle"])], ["ur.echo", new Set(["echo"])]]);
  const module = (...imports) => new WebAssembly.Module(wasm({ imports }));
  assert.deepEqual(checkImports(module(["ur.echo", "echo", TYPE.call], ["ur.rt", "idle", TYPE.idle], ["wasi_snapshot_preview1", "proc_exit", TYPE.exit]), given), ["ur.echo"]);
  assert.deepEqual(checkImports(module(), given), []);
  for (const name of [["ur.mail", "send"], ["ur.echo", "shout"], ["wasi_snapshot_preview1", "proc_raise"], ["env", "fetch"], ["constructor", "x"]]) {
    assert.throws(() => checkImports(module([...name, TYPE.call]), given), { code: "unknown_import" }, name.join(" "));
  }
});
