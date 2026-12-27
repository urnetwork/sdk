// Small wasm files written by hand, for what a Go file can't be made to do: break the bridge's rules, or never end.

const I32 = 0x7f;
const I64 = 0x7e;

// The types that the files below use, by their place in the list.
const TYPES = [
  [[], []], // 0
  [[I32, I32, I32], []], // 1: a call of an area, ur_done
  [[I64], []], // 2: ur.rt idle
  [[I32, I32, I32], [I32]], // 3: ur.rt take
  [[I32], []], // 4: proc_exit
  [[I32, I32, I32, I32], [I32]], // 5: fd_write
  [[], [I32]], // 6: sched_yield
  [[I32, I32], []], // 7: ur.pipe write
  [[I32, I32], [I32]], // 8: ur.pipe read
];

// An area's open and ur_data take one number, as proc_exit does.
export const TYPE = { none: 0, call: 1, idle: 2, take: 3, exit: 4, write: 5, yield: 6, open: 4, data: 4, pipeWrite: 7, pipeRead: 8 };

export const op = {
  end: [0x0b],
  drop: [0x1a],
  i32: (value) => [0x41, ...signed(value)],
  i64: (value) => [0x42, ...signed(value)],
  local: (index) => [0x20, index],
  global: (index) => [0x23, index],
  setGlobal: (index) => [0x24, index],
  add: [0x6a],
  equal: [0x46],
  call: (index) => [0x10, index],
  growMemory: [0x40, 0],
  if: (...body) => [0x04, 0x40, ...body.flat(), 0x0b],
  forever: (...body) => [0x03, 0x40, ...body.flat(), 0x0c, 0, 0x0b],
  trap: [0x00],
};

function unsigned(value) {
  const bytes = [];
  let rest = value;
  do {
    bytes.push((rest & 0x7f) | (rest > 0x7f ? 0x80 : 0));
    rest >>>= 7;
  } while (rest !== 0);
  return bytes;
}

function signed(value) {
  const bytes = [];
  let rest = BigInt(value);
  for (;;) {
    const byte = Number(rest & 0x7fn);
    rest >>= 7n;
    if ((rest === 0n && (byte & 0x40) === 0) || (rest === -1n && (byte & 0x40) !== 0)) {
      bytes.push(byte);
      return bytes;
    }
    bytes.push(byte | 0x80);
  }
}

const text = (value) => {
  const bytes = [...new TextEncoder().encode(value)];
  return [...unsigned(bytes.length), ...bytes];
};
const list = (items) => [...unsigned(items.length), ...items.flat()];
const section = (id, body) => [id, ...unsigned(body.length), ...body];

// `imports` is [module, name, type], `functions` [export name, type, body]. A function's index counts the imports first.
// `globals` is how many mutable i32, all zero at the start. `memory` is [minimum] or [minimum, maximum] in pages.
export function wasm({ imports = [], functions = [], memory = [1], globals = 0, data = "" }) {
  return Uint8Array.from([
    0, 0x61, 0x73, 0x6d, 1, 0, 0, 0,
    ...section(1, list(TYPES.map(([takes, gives]) => [0x60, ...list(takes.map((t) => [t])), ...list(gives.map((t) => [t]))]))),
    ...section(2, list(imports.map(([module, name, type]) => [...text(module), ...text(name), 0, type]))),
    ...section(3, list(functions.map(([, type]) => [type]))),
    ...section(5, list([[memory.length - 1, ...memory.flatMap(unsigned)]])),
    ...(globals === 0 ? [] : section(6, list(Array.from({ length: globals }, () => [I32, 1, 0x41, 0, 0x0b])))),
    ...section(7, list([[...text("memory"), 2, 0], ...functions.map(([name], index) => [...text(name), 0, ...unsigned(imports.length + index)])])),
    ...section(10, list(functions.map(([, , ...body]) => {
      const code = [0, ...body.flat(), 0x0b];
      return [...unsigned(code.length), ...code];
    }))),
    ...(data === "" ? [] : section(11, list([[0, 0x41, 0, 0x0b, ...text(data)]]))),
  ]);
}
