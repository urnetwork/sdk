// The Worker of a web engine: it runs the toolchain's programs and Go apps for the app, by messages (message.mjs), and does
// nothing by itself (sidecar DESIGN-COMPUTE.md section 58, CO-193 and CO-194). The page that owns it only passes messages on
// and ends it (page.mjs), so whatever runs here can always be stopped.
//
// From the app:
//   tool    {run, module, args, environment, files, outputs, maxMemoryByteCount, maxFileByteCount} + bytes
//           Runs a program of the toolchain once, in an instance of its own. `module` is a file of the toolchain. Each of
//           `files` is {path, name}, a file of the toolchain, or {path, byteCount}, the next of the message's bytes.
//   read    {run, name}: answers a file of the toolchain, unpacked, as the bytes of `ended`. For its manifest, which the
//           driver in the core reads
//   file    {name, last} + bytes: the next part of the toolchain's file that was asked for; or {name, missing: true}
//   start   {run, args, pipeAreas, maxMemoryByteCount, maxFileByteCount} + bytes: runs a Go app's file. `pipeAreas` are the
//           import modules that it may open a stream to. With {module, areas} and no bytes it runs a file of the toolchain in
//           the same way: on ur.io the builds' driver is one, since nothing that builds may be in the page Worker. It makes
//           calls, and `areas` is a list of [import module, its functions' names]
//   pipe    {run} + frames (pipe.mjs), once the file has opened a stream
//   answer  {run, id, code} + bytes: the answer to a call. What comes after its run is dropped, as it is of the pipe
// To the app:
//   want    {name, plain}: the toolchain's file is needed, as it lies in the app, compressed with gzip, or unpacked where
//           `plain` is true, since this engine can't (iOS before 16.4). An engine opened for a Go app is never given one.
//   started {run, areas}: the areas that the file's own import list names, before its first instruction
//   output  {run, stream, droppedByteCount} + bytes
//   open    {run, area, stream}: the file opened a stream; in one order with `pipe`
//   pipe    {run} + frames
//   call    {run, area, name, id} + bytes
//   ended   {run, reason, code, message, outputs, stats} + bytes: `reason` is exited, failed, refused or deadlock; the page
//           adds stopped (page.mjs). Each of `outputs` is {path, byteCount}, in the order of the bytes, or {path, missing: true}
//
// One program runs at a time. A tool leaves its compiled module and the files it was given here, for the next one.

import { Bridge, failure } from "./bridge.mjs";
import { yieldInLoops } from "./loops.mjs";
import { decodeMessage, encodeMessage } from "./message.mjs";
import { ModuleError, checkImports, joinBytes, limitMemory, limitMemoryStream } from "./module.mjs";
import { MemoryFiles, ProgramExit, WASI_FUNCTION_NAMES, WasiHost } from "./wasi.mjs";

const WASI_MODULE = "wasi_snapshot_preview1";
const DEFAULT_MEMORY_BYTE_COUNT = 512 * 1024 * 1024;
const DEFAULT_FILE_BYTE_COUNT = 256 * 1024 * 1024;

const OUTPUT_PART_BYTE_COUNT = 64 * 1024;
const OUTPUT_WAIT_MILLIS = 100;
const OUTPUT_BURST_BYTE_COUNT = 4 * 1024 * 1024;
const OUTPUT_BYTES_PER_MILLI = 1024;

// What a program prints, gathered into larger messages, and held to a rate: a program that prints without end would fill the
// app's memory, since nothing the app says reaches it before it waits.
class Output {
  constructor(send) {
    this.send = send;
    this.parts = [];
    this.byteCount = 0;
    this.stream = 0;
    this.droppedByteCount = 0;
    this.sentTime = performance.now();
    this.allowance = OUTPUT_BURST_BYTE_COUNT;
    this.allowanceTime = this.sentTime;
  }

  write(stream, bytes) {
    const now = performance.now();
    this.allowance = Math.min(OUTPUT_BURST_BYTE_COUNT, this.allowance + (now - this.allowanceTime) * OUTPUT_BYTES_PER_MILLI);
    this.allowanceTime = now;
    if (stream !== this.stream) {
      this.flush();
      this.stream = stream;
    }
    if (this.allowance < bytes.byteLength) {
      this.droppedByteCount += bytes.byteLength;
    } else {
      this.allowance -= bytes.byteLength;
      this.parts.push(bytes);
      this.byteCount += bytes.byteLength;
    }
    if (OUTPUT_PART_BYTE_COUNT <= this.byteCount || OUTPUT_WAIT_MILLIS <= now - this.sentTime) {
      this.flush();
    }
  }

  flush() {
    this.sentTime = performance.now();
    if (this.byteCount === 0 && this.droppedByteCount === 0) {
      return;
    }
    const bytes = joinBytes(this.parts);
    const { droppedByteCount } = this;
    this.parts = [];
    this.byteCount = 0;
    this.droppedByteCount = 0;
    this.send(this.stream, bytes, droppedByteCount);
  }
}

export class EngineWorker {
  // `send(buffer)` passes one encoded message to the app and may take the buffer over. `endsLate` is set where the web
  // engine ends a Worker only when its program calls JavaScript (loops.mjs).
  constructor(send, { endsLate = false } = {}) {
    this.sendBuffer = send;
    this.endsLate = endsLate;
    this.arriving = new Map();
    // why a file that was asked for didn't come, by name
    this.missing = new Map();
    this.files = new Map();
    this.modules = new Map();
    this.bridge = null;
    this.runId = null;
  }

  send(head, bytes) {
    this.sendBuffer(encodeMessage(head, bytes));
  }

  receive(buffer) {
    const { head, bytes } = decodeMessage(buffer);
    switch (head.type) {
      case "tool":
        return this.run(head, () => this.runTool(head, bytes));
      case "start":
        return this.run(head, () => this.runApp(head, bytes));
      case "read":
        return this.run(head, async () => ({ head: { reason: "exited", code: 0 }, bytes: await this.file(head.name) }));
      case "file":
        return this.receiveFile(head, bytes);
      case "pipe":
        return head.run === this.runId ? this.bridge?.receive(bytes) : undefined;
      case "answer":
        return head.run === this.runId ? this.bridge?.answer(head.id, head.code, bytes) : undefined;
      default:
        throw new Error(`no message ${head.type}`);
    }
  }

  // One run at a time; `start` answers its end, or rejects with why it never ran.
  async run(head, start) {
    if (this.runId !== null) {
      this.send({ type: "ended", run: head.run, reason: "refused", code: "busy" });
      return;
    }
    this.runId = head.run;
    let end;
    try {
      end = await start();
    } catch (error) {
      end = { head: error instanceof ModuleError ? { reason: "refused", code: error.code, message: error.message } : failure(error) };
    }
    this.runId = null;
    this.bridge = null;
    this.send({ type: "ended", run: head.run, ...end.head }, end.bytes);
  }

  // A toolchain's file as a stream of its own bytes, unpacked here where the engine can.
  want(name) {
    this.missing.delete(name);
    const plain = typeof DecompressionStream === "undefined";
    const stream = new ReadableStream({
      start: (controller) => {
        this.arriving.set(name, controller);
        this.send({ type: "want", name, plain });
      },
      // it wasn't gzip, or not wasm: what still comes of it is dropped
      cancel: () => {
        this.arriving.delete(name);
      },
    });
    return plain ? stream : stream.pipeThrough(new DecompressionStream("gzip"));
  }

  receiveFile({ name, last, missing }, bytes) {
    const controller = this.arriving.get(name);
    if (!controller) {
      return;
    }
    if (missing) {
      this.arriving.delete(name);
      this.missing.set(name, new ModuleError("no_file", `the toolchain has no ${name}`));
      controller.error(this.missing.get(name));
      return;
    }
    controller.enqueue(bytes);
    if (last) {
      this.arriving.delete(name);
      controller.close();
    }
  }

  // A toolchain's file, unpacked. The bytes are shared by every program that is given it.
  file(name) {
    return this.kept(this.files, name, async () => new Uint8Array(await new Response(this.want(name)).arrayBuffer()));
  }

  // A toolchain's program, compiled while it arrives.
  module(name, maxMemoryByteCount) {
    return this.kept(this.modules, `${name} ${maxMemoryByteCount}`, () => {
      const stream = this.want(name).pipeThrough(limitMemoryStream(maxMemoryByteCount));
      return WebAssembly.compileStreaming(new Response(stream, { headers: { "Content-Type": "application/wasm" } })).catch((error) => {
        // Chromium's own error says nothing of the stream's
        throw this.missing.get(name) ?? error;
      });
    });
  }

  // One load for each name; a load that failed is tried again the next time.
  kept(loads, name, load) {
    let promise = loads.get(name);
    if (!promise) {
      promise = load();
      loads.set(name, promise);
      promise.catch(() => loads.delete(name));
    }
    return promise;
  }

  async runTool(head, bytes) {
    const startTime = performance.now();
    const maxMemoryByteCount = head.maxMemoryByteCount ?? DEFAULT_MEMORY_BYTE_COUNT;
    const files = new MemoryFiles({ maxByteCount: head.maxFileByteCount ?? DEFAULT_FILE_BYTE_COUNT });
    files.makeDirectory("/tmp");
    let at = 0;
    const given = (head.files ?? []).map(async ({ path, name, byteCount }) => {
      if (name !== undefined) {
        return [path, await this.file(name)];
      }
      const part = bytes.slice(at, at + byteCount);
      at += byteCount;
      return [path, part];
    });
    const [module, ...paths] = await Promise.all([this.module(head.module, maxMemoryByteCount), ...given]);
    for (const [path, part] of paths) {
      files.write(path, part);
    }
    for (const path of head.outputs ?? []) {
      files.makeDirectory(path.slice(0, path.lastIndexOf("/")));
    }
    checkImports(module, new Map([[WASI_MODULE, new Set(WASI_FUNCTION_NAMES)]]));
    const loadedTime = performance.now();

    const output = this.output(head.run);
    const host = new WasiHost({
      args: head.args,
      environment: head.environment ?? [],
      files,
      output: (stream, part) => output.write(stream, part),
    });
    const instance = await WebAssembly.instantiate(module, { [WASI_MODULE]: host.imports() });
    host.attach(instance.exports.memory);
    let end = { reason: "exited", code: 0 };
    try {
      instance.exports._start();
    } catch (error) {
      end = error instanceof ProgramExit ? { reason: "exited", code: error.code } : failure(error);
    }
    output.flush();
    const outputs = (head.outputs ?? []).map((path) => [path, files.read(path)]);
    return {
      head: {
        ...end,
        outputs: outputs.map(([path, part]) => (part ? { path, byteCount: part.byteLength } : { path, missing: true })),
        stats: {
          loadMillis: Math.round(loadedTime - startTime),
          runMillis: Math.round(performance.now() - loadedTime),
          memoryByteCount: instance.exports.memory.buffer.byteLength,
          fileByteCount: files.byteCount,
        },
      },
      bytes: joinBytes(outputs.flatMap(([, part]) => (part ? [part] : []))),
    };
  }

  // Ends when the app does. A file without ur_start is an ordinary wasip1 program and runs to its end at once.
  async runApp(head, bytes) {
    const startTime = performance.now();
    const maxMemoryByteCount = head.maxMemoryByteCount ?? DEFAULT_MEMORY_BYTE_COUNT;
    const compile = () => {
      const file = limitMemory(bytes, maxMemoryByteCount);
      return WebAssembly.compile(this.endsLate ? yieldInLoops(file) : file);
    };
    const module = await (head.module ? this.module(head.module, maxMemoryByteCount) : compile());
    const areas = new Map((head.areas ?? []).map(([area, names]) => [area, new Set(names)]));
    const pipeAreas = head.pipeAreas ?? [];
    const used = checkImports(
      module,
      new Map([
        [WASI_MODULE, new Set(WASI_FUNCTION_NAMES)],
        ["ur.rt", new Set(["idle", "take"])],
        ...(0 < pipeAreas.length ? [["ur.pipe", new Set(["read", "write"])]] : []),
        ...pipeAreas.map((area) => [area, new Set(["open"])]),
        ...areas,
      ]),
    );
    const output = this.output(head.run);
    const files = new MemoryFiles({ maxByteCount: head.maxFileByteCount ?? DEFAULT_FILE_BYTE_COUNT });
    files.makeDirectory("/tmp");
    const host = new WasiHost({ args: head.args, files, output: (stream, part) => output.write(stream, part) });

    let finish;
    const finished = new Promise((resolve) => {
      finish = resolve;
    });
    // what was printed before is seen before what the file does now
    const say = (message, content) => {
      output.flush();
      this.send({ run: head.run, ...message }, content);
    };
    const bridge = new Bridge({
      areas,
      send: ({ area, name, id, bytes: request }) => say({ type: "call", area, name, id }, request),
      pipeAreas,
      opened: (area, stream) => say({ type: "open", area, stream }),
      sendFrames: (frames) => say({ type: "pipe" }, frames),
      ended: finish,
      idled: () => output.flush(),
    });
    const instance = await WebAssembly.instantiate(module, { [WASI_MODULE]: host.imports(), ...bridge.imports() });
    host.attach(instance.exports.memory);
    bridge.attach(instance.exports);
    const loadMillis = Math.round(performance.now() - startTime);
    this.send({ type: "started", run: head.run, areas: used });
    if (instance.exports.ur_start) {
      this.bridge = bridge;
      bridge.start();
    } else {
      bridge.enter(() => {
        instance.exports._start();
        throw new ProgramExit(0);
      });
    }
    const end = await finished;
    output.flush();
    return {
      head: {
        ...end,
        stats: {
          loadMillis,
          runMillis: Math.round(performance.now() - startTime) - loadMillis,
          memoryByteCount: instance.exports.memory.buffer.byteLength,
          fileByteCount: files.byteCount,
        },
      },
    };
  }

  output(run) {
    return new Output((stream, bytes, droppedByteCount) => this.send({ type: "output", run, stream, droppedByteCount }, bytes));
  }
}
