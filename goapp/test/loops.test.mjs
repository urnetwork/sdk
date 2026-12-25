import assert from "node:assert/strict";
import { test } from "node:test";

import { yieldInLoops } from "../loops.mjs";
import { MemoryFiles, WasiHost } from "../wasi.mjs";
import { buildGo } from "./build-go.mjs";
import { TYPE, op, wasm } from "./wasm.mjs";

const YIELD = ["wasi_snapshot_preview1", "sched_yield", TYPE.yield];
const LOOPS_PER_CALL = 65536;

const RETURN = [0x0f];
// goes round until global 0 is `count`
const rounds = (count) => op.forever(op.global(0), op.i32(1), op.add, op.setGlobal(0), op.global(0), op.i32(count), op.equal, op.if(RETURN));

// Runs `turn` of a file, and answers how often it looked up. Its loop is ended the `most`th time.
async function lookUps(file, most = Infinity) {
  let count = 0;
  const sched_yield = () => {
    count += 1;
    if (count === most) {
      throw new Error("ended");
    }
    return 0;
  };
  const { instance } = await WebAssembly.instantiate(file, { wasi_snapshot_preview1: { sched_yield } });
  if (most === Infinity) {
    instance.exports.turn();
  } else {
    assert.throws(() => instance.exports.turn(), /^Error: ended$/);
  }
  return count;
}

test("a loop looks up once in so many rounds, and still does what it did", async () => {
  const file = wasm({ imports: [YIELD], functions: [["turn", TYPE.none, rounds(3 * LOOPS_PER_CALL + 1)]], globals: 1 });
  assert.equal(await lookUps(file), 0);
  assert.equal(await lookUps(yieldInLoops(file)), 3);
});

test("a loop without an end is ended as it looks up, also one inside of another", async () => {
  const outer = op.forever(op.i32(0), op.if(op.call(0), op.drop), op.forever());
  const file = wasm({ imports: [YIELD], functions: [["other", TYPE.none, op.i64(-1), op.drop], ["turn", TYPE.none, outer]], globals: 1 });
  assert.equal(await lookUps(yieldInLoops(file), 2), 2);
});

test("a file that can't look up, or holds an instruction this doesn't know, stays as it is", () => {
  const without = wasm({ functions: [["turn", TYPE.none, op.forever()]], globals: 1 });
  assert.equal(yieldInLoops(without), without);
  const atomic = [0xfe, 0x03, 0x00];
  const unknown = wasm({ imports: [YIELD], functions: [["turn", TYPE.none, op.forever(), atomic]], globals: 1 });
  assert.equal(yieldInLoops(unknown), unknown);
});

test("Go's own files stay valid, and an endless one is ended", async () => {
  for (const name of ["web", "work", "hostile"]) {
    const file = buildGo(name);
    const changed = yieldInLoops(file);
    assert.ok(file.byteLength < changed.byteLength, name);
    await WebAssembly.compile(changed);
  }
  let left = 3;
  const host = new WasiHost({ args: ["endless"], files: new MemoryFiles({ maxByteCount: 1 }), output: () => {} });
  const imports = host.imports();
  const instance = await WebAssembly.instantiate(await WebAssembly.compile(yieldInLoops(buildGo("endless"))), {
    wasi_snapshot_preview1: { ...imports, sched_yield: () => {
      left -= 1;
      if (left === 0) {
        throw new Error("ended");
      }
      return 0;
    } },
  });
  host.attach(instance.exports.memory);
  assert.throws(() => instance.exports._start(), /^Error: ended$/);
});
