// Lets WebKit end a Go app that never looks up (sidecar DESIGN-COMPUTE.md section 58, WASM-11). WebKit answers a Worker's
// `terminate()` at once, but the program in it runs on until it next calls JavaScript, which an endless loop never does
// (seen in WebKitGTK 2.52.6; Chromium ends it at once). The iPhone's and the Mac's app closes the web view, whose process
// ends with it. On ur.io the engine shares the page's process, so there a file is changed before it is compiled: each of its
// loops counts down, and calls WASI's sched_yield, which is JavaScript, once in LOOPS_PER_CALL times.

import { Reader, encodeNumber, joinBytes } from "./module.mjs";

const SECTION = { type: 1, import: 2, function: 3, global: 6, code: 10 };
const LOOPS_PER_CALL = 65536;
const LOOP = 0x03;

// How many LEB128 numbers follow an instruction; the others are read by instructionEnd. Go's compiler writes no vectors and
// no atomics, so they have no place here.
const NUMBER_COUNTS = new Uint8Array(256).fill(255);
const counts = (count, first, last = first) => NUMBER_COUNTS.fill(count, first, last + 1);
counts(0, 0x00, 0x01); // unreachable, nop
counts(1, 0x02, 0x04); // block, loop, if: their type
counts(0, 0x05);
counts(0, 0x0b);
counts(1, 0x0c, 0x0d); // br, br_if
counts(0, 0x0f);
counts(1, 0x10); // call
counts(2, 0x11); // call_indirect
counts(0, 0x1a, 0x1b); // drop, select
counts(1, 0x20, 0x26); // locals, globals, tables
counts(2, 0x28, 0x3e); // loads and stores
counts(1, 0x3f, 0x42); // memory.size, memory.grow, i32.const, i64.const
counts(0, 0x45, 0xc4); // arithmetic
counts(1, 0xd0); // ref.null
counts(0, 0xd1);
counts(1, 0xd2); // ref.func
const PREFIXED_NUMBER_COUNTS = [0, 0, 0, 0, 0, 0, 0, 0, 2, 1, 2, 1, 2, 1, 2, 1, 1, 1];

class UnknownInstruction extends Error {}

function skipNumbers(reader, count) {
  for (let left = count; 0 < left; left -= 1) {
    while ((reader.byte() & 0x80) !== 0);
  }
}

// Goes past what follows `opcode`.
function skipImmediates(reader, opcode) {
  const count = NUMBER_COUNTS[opcode];
  if (count !== 255) {
    skipNumbers(reader, count);
  } else if (opcode === 0x0e) {
    skipNumbers(reader, reader.number() + 1); // br_table
  } else if (opcode === 0x1c) {
    skipNumbers(reader, reader.number()); // select with its types
  } else if (opcode === 0x43 || opcode === 0x44) {
    reader.at += opcode === 0x43 ? 4 : 8; // f32.const, f64.const
  } else if (opcode === 0xfc) {
    const prefixed = PREFIXED_NUMBER_COUNTS[reader.number()];
    if (prefixed === undefined) {
      throw new UnknownInstruction();
    }
    skipNumbers(reader, prefixed);
  } else {
    throw new UnknownInstruction();
  }
}

function readSections(bytes) {
  const sections = [];
  const reader = new Reader(bytes);
  reader.at = 8;
  while (reader.at < bytes.byteLength) {
    const start = reader.at;
    const id = reader.byte();
    const byteCount = reader.number();
    sections.push({ id, start, at: reader.at, end: reader.at + byteCount });
    reader.at += byteCount;
  }
  return sections;
}

const encodeSection = (id, parts) => [
  Uint8Array.from([id, ...encodeNumber(parts.reduce((sum, part) => sum + part.byteLength, 0))]),
  ...parts,
];

// The function index of WASI's sched_yield and how many functions are imported, or null where a file has no such import or
// imports anything else, which the engine refuses by itself.
function findYield(bytes, { at }) {
  const reader = new Reader(bytes);
  reader.at = at;
  const text = () => {
    const byteCount = reader.number();
    reader.at += byteCount;
    return new TextDecoder().decode(bytes.subarray(reader.at - byteCount, reader.at));
  };
  const importCount = reader.number();
  let index = null;
  for (let count = 0; count < importCount; count += 1) {
    const module = text();
    const name = text();
    if (reader.byte() !== 0) {
      return null;
    }
    reader.number();
    if (module === "wasi_snapshot_preview1" && name === "sched_yield") {
      index = count;
    }
  }
  return index === null ? null : { index, importCount };
}

// The file with every loop looking up now and then, or `bytes` as they are where they hold what this doesn't know.
export function yieldInLoops(bytes) {
  const sections = readSections(bytes);
  const place = (id) => sections.find((section) => section.id === id);
  if (Object.values(SECTION).some((id) => !place(id))) {
    return bytes;
  }
  const yields = findYield(bytes, place(SECTION.import));
  if (!yields) {
    return bytes;
  }
  // a type, a function and a global more, each behind its list's last, so that no index in the file changes
  const listCount = (id) => {
    const reader = new Reader(bytes);
    reader.at = place(id).at;
    return { count: reader.number(), at: reader.at };
  };
  const append = (id, item) => {
    const { count, at } = listCount(id);
    return encodeSection(id, [Uint8Array.from(encodeNumber(count + 1)), bytes.subarray(at, place(id).end), Uint8Array.from(item)]);
  };
  const type = encodeNumber(listCount(SECTION.type).count);
  const lookUp = encodeNumber(yields.importCount + listCount(SECTION.function).count);
  const left = encodeNumber(listCount(SECTION.global).count);
  const loopsPerCall = [0x41, ...encodeNumber(LOOPS_PER_CALL)]; // i32.const, and the number's sign bit is clear
  const check = Uint8Array.from([
    0x23, ...left, 0x41, 1, 0x6b, 0x24, ...left, // left -= 1
    0x23, ...left, 0x45, 0x04, 0x40, 0x10, ...lookUp, 0x0b, // if left == 0 { lookUp() }
  ]);
  const lookUpBody = [0, ...loopsPerCall, 0x24, ...left, 0x10, ...encodeNumber(yields.index), 0x1a, 0x0b];

  const code = () => {
    const parts = [];
    const reader = new Reader(bytes);
    reader.at = place(SECTION.code).at;
    const functionCount = reader.number();
    parts.push(Uint8Array.from(encodeNumber(functionCount + 1)));
    for (let count = 0; count < functionCount; count += 1) {
      const byteCount = reader.number();
      const end = reader.at + byteCount;
      let from = reader.at;
      const body = [];
      skipNumbers(reader, reader.number() * 2); // the kinds of locals, each with its count
      while (reader.at < end) {
        const opcode = reader.byte();
        skipImmediates(reader, opcode);
        if (opcode === LOOP) {
          body.push(bytes.subarray(from, reader.at), check);
          from = reader.at;
        }
      }
      body.push(bytes.subarray(from, end));
      parts.push(Uint8Array.from(encodeNumber(byteCount + (body.length >> 1) * check.byteLength)), ...body);
    }
    parts.push(Uint8Array.from([...encodeNumber(lookUpBody.length), ...lookUpBody]));
    return encodeSection(SECTION.code, parts);
  };
  const changes = new Map([
    [SECTION.type, () => append(SECTION.type, [0x60, 0, 0])],
    [SECTION.function, () => append(SECTION.function, type)],
    [SECTION.global, () => append(SECTION.global, [0x7f, 1, ...loopsPerCall, 0x0b])],
    [SECTION.code, code],
  ]);
  try {
    return joinBytes([bytes.subarray(0, 8), ...sections.flatMap(({ id, start, end }) => changes.get(id)?.() ?? [bytes.subarray(start, end)])]);
  } catch (error) {
    if (error instanceof UnknownInstruction) {
      return bytes;
    }
    throw error;
  }
}
