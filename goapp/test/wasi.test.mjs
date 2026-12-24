import assert from "node:assert/strict";
import { test } from "node:test";

import { MemoryFiles, ProgramExit, WasiHost } from "../wasi.mjs";
import { buildGo } from "./build-go.mjs";

const decode = (bytes) => new TextDecoder().decode(bytes);

async function run(bytes, options) {
  const output = { 1: "", 2: "" };
  const host = new WasiHost({ ...options, output: (stream, part) => { output[stream] += decode(part); } });
  const instance = await WebAssembly.instantiate(await WebAssembly.compile(bytes), { wasi_snapshot_preview1: host.imports() });
  host.attach(instance.exports.memory);
  let code = null;
  try {
    instance.exports._start();
  } catch (error) {
    if (!(error instanceof ProgramExit)) {
      throw error;
    }
    code = error.code;
  }
  return { code, output, host };
}

test("Go's os package works on files in memory", async () => {
  const given = new TextEncoder().encode("given");
  const files = new MemoryFiles({ maxByteCount: 32 * 1024 * 1024 });
  files.write("/in/given.txt", given);
  files.makeDirectory("/work");
  files.makeDirectory("/tmp");
  files.makeDirectory("/out");
  const { code, output } = await run(buildGo("files"), { args: ["files", "two words"], files });
  assert.equal(output[2], "to stderr\n");
  assert.equal(output[1], "args files two words\n");
  assert.equal(code, 7);
  assert.equal(decode(files.read("/out/result")), "result");
  assert.equal(decode(files.read("/in/given.txt")), "CHANGED");
  assert.equal(decode(given), "given", "a file that the caller gave was changed in place");
  assert.equal(files.read("/out"), null);
});

test("a program that sorts, hashes and writes JSON gives the same output each time", async () => {
  const outputs = [];
  for (let count = 0; count < 2; count += 1) {
    const { code, output } = await run(buildGo("work"), { args: ["work"] });
    assert.equal(code, 0);
    outputs.push(output[1]);
  }
  assert.match(outputs[0], /^100000 records, \d+ bytes, [0-9a-f]{64}\n$/);
  assert.equal(outputs[0], outputs[1]);
});

// The host's functions called as a hostile file would, without a file.
function bareHost(options) {
  const host = new WasiHost(options);
  const memory = new WebAssembly.Memory({ initial: 1, maximum: 4 });
  host.attach(memory);
  return { calls: host.imports(), memory, data: new DataView(memory.buffer), bytes: new Uint8Array(memory.buffer), host };
}

const put = (bytes, at, value) => {
  const encoded = new TextEncoder().encode(value);
  bytes.set(encoded, at);
  return [at, encoded.byteLength];
};

const ALL_RIGHTS = (1n << 29n) - 1n;

test("a pointer outside of the memory is an error, and writes nothing", () => {
  const { calls } = bareHost({ args: ["a"] });
  const end = 65536;
  assert.equal(calls.random_get(end - 4, 8), 21);
  assert.equal(calls.random_get(-8, 4), 21);
  assert.equal(calls.clock_time_get(0, 0n, end - 4), 21);
  assert.equal(calls.clock_time_get(0, 0n, -1), 21);
  assert.equal(calls.args_get(end, 0), 21);
  assert.equal(calls.fd_write(1, end - 4, 1, 0), 21);
  assert.equal(calls.poll_oneoff(end - 8, 0, 1, 0), 21);
});

test("a path can't climb out of the directory it starts from", () => {
  const { calls, bytes, data, host } = bareHost();
  host.files.write("/secret", new Uint8Array(3));
  host.files.makeDirectory("/inside");
  assert.equal(calls.path_open(3, 0, ...put(bytes, 0, "inside"), 2, ALL_RIGHTS & ~(1n << 6n), ALL_RIGHTS, 0, 100), 0);
  const inside = data.getUint32(100, true);
  for (const path of ["../secret", "a/../../secret", "..", "/../secret"]) {
    assert.notEqual(calls.path_open(inside, 0, ...put(bytes, 0, path), 0, 2n, 0n, 0, 100), 0, path);
  }
  assert.equal(calls.path_open(3, 0, ...put(bytes, 0, "../secret"), 0, 2n, 0n, 0, 100), 76);
  assert.equal(calls.path_open(3, 0, ...put(bytes, 0, "inside/../secret"), 0, 2n, 0n, 0, 100), 0);
});

test("a removed file that is still open counts against the limit until it is closed", () => {
  const { calls, bytes, data, host } = bareHost({ files: new MemoryFiles({ maxByteCount: 1024 * 1024 }) });
  assert.equal(calls.path_open(3, 0, ...put(bytes, 0, "big"), 1, ALL_RIGHTS, 0n, 0, 100), 0);
  const big = data.getUint32(100, true);
  assert.equal(calls.fd_filestat_set_size(big, 1024n * 1024n), 0);
  assert.equal(calls.path_unlink_file(3, ...put(bytes, 0, "big")), 0);
  assert.equal(host.files.byteCount, 1024 * 1024);
  assert.equal(calls.path_open(3, 0, ...put(bytes, 0, "more"), 1, ALL_RIGHTS, 0n, 0, 100), 0);
  const more = data.getUint32(100, true);
  assert.equal(calls.fd_filestat_set_size(more, 1n), 51);
  assert.equal(calls.fd_close(big), 0);
  assert.equal(host.files.byteCount, 0);
  assert.equal(calls.fd_filestat_set_size(more, 1n), 0);
  assert.equal(calls.fd_filestat_set_size(more, 2n * 1024n * 1024n), 22);
});

test("open files and entries have a ceiling", () => {
  const { calls, bytes, host } = bareHost({ files: new MemoryFiles({ maxEntryCount: 2000 }) });
  let opened = 0;
  while (calls.path_open(3, 0, ...put(bytes, 0, `f${opened}`), 1, 2n, 0n, 0, 100) === 0) {
    opened += 1;
  }
  assert.equal(opened, 1020);
  let made = 0;
  while (calls.path_create_directory(3, ...put(bytes, 0, `d${made}`)) === 0) {
    made += 1;
  }
  assert.equal(host.files.entryCount, 2000);
});

test("a wait on a clock takes its time, and a ready file doesn't wait", () => {
  const { calls, data } = bareHost();
  data.setBigUint64(0, 77n, true);
  data.setUint32(16, 1, true);
  data.setBigUint64(24, 20_000_000n, true);
  let start = performance.now();
  assert.equal(calls.poll_oneoff(0, 1024, 1, 2048), 0);
  assert.ok(19 <= performance.now() - start);
  assert.equal(data.getUint32(2048, true), 1);
  assert.equal(data.getBigUint64(1024, true), 77n);
  // with standard output beside it
  data.setBigUint64(24, 60_000_000_000n, true);
  data.setUint8(48 + 8, 2);
  data.setUint32(48 + 16, 1, true);
  start = performance.now();
  assert.equal(calls.poll_oneoff(0, 1024, 2, 2048), 0);
  assert.ok(performance.now() - start < 1000);
  assert.equal(data.getUint32(2048, true), 1);
  assert.equal(data.getUint8(1024 + 10), 2);
});
