// Reads a Go app's file before the engine does (sidecar DESIGN-COMPUTE.md section 58): which areas its import list
// names, and a ceiling on its memory, which a file leaves open and only the memory section can hold down.

const SECTION_MEMORY = 5;
const PAGE_BYTE_COUNT = 65536;
const LIMIT_HAS_MAXIMUM = 1;

// A file that isn't what a host can run. `code` is for the app, which has the words.
export class ModuleError extends Error {
  constructor(code, message) {
    super(message);
    this.name = "ModuleError";
    this.code = code;
  }
}

export class Reader {
  constructor(bytes) {
    this.bytes = bytes;
    this.at = 0;
  }

  byte() {
    if (this.bytes.byteLength <= this.at) {
      throw new ModuleError("invalid_file", "the file ends early");
    }
    return this.bytes[this.at++];
  }

  // An unsigned LEB128 number of at most 32 bits.
  number() {
    let value = 0;
    for (let shift = 0; shift < 35; shift += 7) {
      const byte = this.byte();
      value += (byte & 0x7f) * 2 ** shift;
      if ((byte & 0x80) === 0) {
        return value;
      }
    }
    throw new ModuleError("invalid_file", "a number is too long");
  }
}

export function encodeNumber(value) {
  const bytes = [];
  let rest = value;
  do {
    const byte = rest % 128;
    rest = Math.floor(rest / 128);
    bytes.push(rest === 0 ? byte : byte | 0x80);
  } while (rest !== 0);
  return bytes;
}

// Where the memory section lies and what it becomes under the ceiling, or null when `bytes` ends before it does.
function limitedMemorySection(bytes, maxByteCount) {
  const maxPageCount = Math.floor(maxByteCount / PAGE_BYTE_COUNT);
  if (bytes.byteLength < 8) {
    return null;
  }
  if (bytes[0] !== 0 || bytes[1] !== 0x61 || bytes[2] !== 0x73 || bytes[3] !== 0x6d) {
    throw new ModuleError("invalid_file", "not a wasm file");
  }
  const reader = new Reader(bytes);
  reader.at = 8;
  // a section's head is at most six bytes
  while (reader.at + 6 <= bytes.byteLength) {
    const start = reader.at;
    const id = reader.byte();
    const byteCount = reader.number();
    const end = reader.at + byteCount;
    if (id !== SECTION_MEMORY) {
      reader.at = end;
      continue;
    }
    if (bytes.byteLength < end) {
      return null;
    }
    const count = reader.number();
    const flags = reader.byte();
    const minPageCount = reader.number();
    if (count !== 1 || (flags & ~LIMIT_HAS_MAXIMUM) !== 0) {
      throw new ModuleError("unsupported_file", "the file's memory is of a kind that isn't offered");
    }
    if (maxPageCount < minPageCount) {
      throw new ModuleError("over_memory", "the file asks for more memory at its start than it may have");
    }
    const ownMaximum = flags & LIMIT_HAS_MAXIMUM ? reader.number() : maxPageCount;
    const body = [1, LIMIT_HAS_MAXIMUM, ...encodeNumber(minPageCount), ...encodeNumber(Math.min(ownMaximum, maxPageCount))];
    return { start, end, section: Uint8Array.from([SECTION_MEMORY, ...encodeNumber(body.length), ...body]) };
  }
  return null;
}

// Joins parts into one array of bytes.
export function joinBytes(parts) {
  const joined = new Uint8Array(parts.reduce((sum, part) => sum + part.byteLength, 0));
  let at = 0;
  for (const part of parts) {
    joined.set(part, at);
    at += part.byteLength;
  }
  return joined;
}

// The file with its memory held to `maxByteCount`, whatever maximum it names itself. Only the memory section changes; the
// permissions and the record go by the hash of the file as it was. A file has one memory of its own and imports none.
export function limitMemory(bytes, maxByteCount) {
  const place = limitedMemorySection(bytes, maxByteCount);
  if (!place) {
    throw new ModuleError("invalid_file", "the file has no memory");
  }
  return joinBytes([bytes.subarray(0, place.start), place.section, bytes.subarray(place.end)]);
}

// The same for a file that is still arriving, so that the engine can compile it meanwhile.
export function limitMemoryStream(maxByteCount) {
  let head = new Uint8Array(0);
  return new TransformStream({
    transform(chunk, controller) {
      if (!head) {
        controller.enqueue(chunk);
        return;
      }
      head = joinBytes([head, chunk]);
      const place = limitedMemorySection(head, maxByteCount);
      if (place) {
        controller.enqueue(head.subarray(0, place.start));
        controller.enqueue(place.section);
        controller.enqueue(head.subarray(place.end));
        head = null;
      }
    },
    flush() {
      if (head) {
        throw new ModuleError("invalid_file", "the file has no memory");
      }
    },
  });
}

// Checks a compiled file's imports against what this host gives: WASI's names, the bridge's own, and the areas its caller
// offers, as a map of module name to a set of names. Answers the areas the file names, sorted.
export function checkImports(module, given) {
  const areas = new Set();
  for (const { module: moduleName, name, kind } of WebAssembly.Module.imports(module)) {
    if (kind !== "function") {
      throw new ModuleError("unsupported_file", `the file imports a ${kind}, ${moduleName} ${name}`);
    }
    if (!given.get(moduleName)?.has(name)) {
      throw new ModuleError("unknown_import", `this app has no ${moduleName} ${name}`);
    }
    if (moduleName.startsWith("ur.") && moduleName !== "ur.rt" && moduleName !== "ur.pipe") {
      areas.add(moduleName);
    }
  }
  return [...areas].sort();
}
