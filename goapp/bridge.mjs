// The bridge of a Go app in a web engine, in its event form (sidecar DESIGN-COMPUTE.md section 58, CO-196): whatever the
// file asks for goes out and returns at once, and what comes back comes by calling the file's own export. Between calls the
// file has the engine to itself for as long as it runs, so no engine needs shared memory, threads or a call that blocks.
//
// What every file exports: ur_start() and ur_wake(). What it imports: ur.rt idle(due), which the runtime calls as the last
// thing before one of the exports returns.
//
// A Go app reaches its own device and sidecar by the pipe (pipe.mjs). It imports ur.pipe write(pointer, byteCount), for
// whole frames, ur.pipe read(pointer, byteCount), which answers how much it copied, and an open(stream) for each area that
// it uses. It exports ur_data(byteCount), which is called with frames that wait, and reads all of them before it returns.
//
// The driver of ur.io's builds, a program of ours, makes calls instead. Its area's functions all have one form, (id,
// pointer, byteCount), the request's bytes, and an answer comes by its export ur_done(id, code, byteCount), which copies it
// with ur.rt take(id, pointer, byteCount). An answer waits for that only until its ur_done returns: every goroutine has run
// by then, the one that asked too, and a host that kept more could be filled.
//
// One bridge serves one instance and is used from one thread. It never calls the file from inside one of the file's calls.

import { Pipe } from "./pipe.mjs";
import { ProgramExit } from "./wasi.mjs";

// setTimeout's own limit; a later timer is looked at again then.
const MAX_TIMER_MILLIS = 2 ** 31 - 1;
const NANOS_PER_MILLI = 1000000n;

// How an answer says that the host itself refused, where the app never saw the call. The app's own codes are positive.
export const BridgeCode = {
  success: 0,
  overLimit: -1,
};

export class Bridge {
  // `areas` is a map of an import module's name to a set of its functions' names, for calls, and `send(call)` hands a call
  // on, with a copy of its bytes. `pipeAreas` are the import modules that open a stream; `opened(area, stream)` and
  // `sendFrames(frames)` hand on what the file does with the pipe. `idled()` is called each time the file has come to wait,
  // and `ended(result)` once, when it has ended by itself.
  constructor({
    areas = new Map(),
    send = () => {},
    pipeAreas = [],
    opened = () => {},
    sendFrames = () => {},
    ended,
    idled = () => {},
    maxOpenCallCount = 4096,
    maxOpenByteCount = 32 * 1024 * 1024,
  }) {
    this.areas = areas;
    this.send = send;
    this.pipeAreas = pipeAreas;
    this.pipe = new Pipe({ opened, send: sendFrames });
    // the frames that wait for the file
    this.arrived = new Uint8Array(0);
    this.ended = ended;
    this.idled = idled;
    this.maxOpenCallCount = maxOpenCallCount;
    this.maxOpenByteCount = maxOpenByteCount;
    this.openCalls = new Map();
    this.openByteCount = 0;
    this.taking = null;
    this.refused = [];
    this.refusing = null;
    this.due = -1n;
    this.timer = null;
    this.running = false;
    this.done = false;
    this.exports = null;
  }

  attach(exports) {
    this.exports = exports;
  }

  // The import modules, by name.
  imports() {
    const modules = {
      "ur.rt": {
        idle: (due) => {
          this.due = due;
        },
        take: (id, pointer, byteCount) => this.take(id >>> 0, pointer >>> 0, byteCount >>> 0),
      },
    };
    for (const [area, names] of this.areas) {
      modules[area] = {};
      for (const name of names) {
        modules[area][name] = (id, pointer, byteCount) => this.call(area, name, id >>> 0, pointer >>> 0, byteCount >>> 0);
      }
    }
    if (0 < this.pipeAreas.length) {
      modules["ur.pipe"] = {
        write: (pointer, byteCount) => this.pipe.write(this.memoryAt(pointer >>> 0, byteCount >>> 0)),
        read: (pointer, byteCount) => this.read(pointer >>> 0, byteCount >>> 0),
      };
      for (const area of this.pipeAreas) {
        modules[area] = { open: (stream) => this.pipe.open(area, stream >>> 0) };
      }
    }
    return modules;
  }

  // A part of the file's memory, good until the file runs on.
  memoryAt(pointer, byteCount) {
    const { buffer } = this.exports.memory;
    if (buffer.byteLength < pointer + byteCount) {
      throw new BridgeError("a place lies outside of the file's memory");
    }
    return new Uint8Array(buffer, pointer, byteCount);
  }

  // Copies the next of what waits in the pipe into the file's memory.
  read(pointer, byteCount) {
    const part = this.arrived.subarray(0, byteCount);
    this.memoryAt(pointer, part.byteLength).set(part);
    this.arrived = this.arrived.subarray(part.byteLength);
    return part.byteLength;
  }

  // A file that breaks these rules is broken or hostile, and an errno it could overlook would hide that: it ends.
  call(area, name, id, pointer, byteCount) {
    if (id === 0 || this.openCalls.has(id)) {
      throw new BridgeError(`call ${id} is not a new one`);
    }
    if (this.exports.memory.buffer.byteLength < pointer + byteCount) {
      throw new BridgeError("a request lies outside of the file's memory");
    }
    if (this.maxOpenCallCount <= this.openCalls.size || this.maxOpenByteCount < this.openByteCount + byteCount) {
      if (this.maxOpenCallCount <= this.refused.length) {
        throw new BridgeError("the file went on calling without ever waiting for an answer");
      }
      this.openCalls.set(id, 0);
      this.refused.push(id);
      return;
    }
    this.openCalls.set(id, byteCount);
    this.openByteCount += byteCount;
    this.send({ area, name, id, bytes: new Uint8Array(this.exports.memory.buffer, pointer, byteCount).slice() });
  }

  take(id, pointer, byteCount) {
    if (this.taking?.id !== id) {
      return 0;
    }
    const { bytes } = this.taking;
    this.taking = null;
    const memory = new Uint8Array(this.exports.memory.buffer);
    if (memory.byteLength < pointer + byteCount) {
      throw new BridgeError("an answer's place lies outside of the file's memory");
    }
    const part = bytes.subarray(0, byteCount);
    memory.set(part, pointer);
    return part.byteLength;
  }

  // Starts the file's main.
  start() {
    this.enter(() => {
      this.exports._initialize?.();
      this.exports.ur_start();
    });
  }

  // Hands the file the answer to one of its calls. An answer to a call that isn't open is dropped: the app may answer
  // a call twice, or after a refusal.
  answer(id, code, bytes) {
    if (this.done || !this.openCalls.has(id)) {
      return;
    }
    this.openByteCount -= this.openCalls.get(id);
    this.openCalls.delete(id);
    this.taking = { id, bytes };
    this.enter(() => this.exports.ur_done(id, code, bytes.byteLength));
    this.taking = null;
  }

  // Hands the file frames from the app.
  receive(frames) {
    if (this.done) {
      return;
    }
    this.pipe.receive(frames);
    this.arrived = frames;
    this.enter(() => {
      this.exports.ur_data(frames.byteLength);
      if (0 < this.arrived.byteLength) {
        throw new BridgeError("the file left bytes in the pipe");
      }
    });
  }

  // Lets the file run until all of its goroutines wait, then sees what it waits for.
  enter(run) {
    if (this.done) {
      return;
    }
    if (this.running) {
      throw new Error("the file is running");
    }
    clearTimeout(this.timer);
    this.timer = null;
    this.due = -1n;
    this.running = true;
    try {
      run();
    } catch (error) {
      this.finish(error instanceof ProgramExit ? { reason: "exited", code: error.code } : failure(error));
      return;
    } finally {
      this.running = false;
    }
    this.idled();
    this.pipe.idle();
    if (0 < this.refused.length && this.refusing === null) {
      this.refuse();
    }
    if (0n <= this.due) {
      const millis = Number((this.due + NANOS_PER_MILLI - 1n) / NANOS_PER_MILLI);
      this.timer = setTimeout(() => this.enter(() => this.exports.ur_wake()), Math.min(millis, MAX_TIMER_MILLIS));
    } else if (this.openCalls.size === 0 && this.pipe.streamCount === 0) {
      this.finish({ reason: "deadlock" });
    }
  }

  // On a turn of its own, one refusal at a time, so that answers get in between.
  refuse() {
    this.refusing = setTimeout(() => {
      this.refusing = null;
      this.answer(this.refused.shift(), BridgeCode.overLimit, new Uint8Array(0));
    }, 0);
  }

  // What the file wrote before its end still goes out.
  finish(result) {
    this.stop();
    this.pipe.flush();
    this.ended(result);
  }

  // No call into the file after this one.
  stop() {
    this.done = true;
    clearTimeout(this.timer);
    clearTimeout(this.refusing);
  }
}

export class BridgeError extends Error {
  constructor(message) {
    super(message);
    this.name = "BridgeError";
  }
}

// How a program ended that didn't say so itself: a trap, memory it couldn't have, or a broken rule of the bridge.
export function failure(error) {
  return { reason: "failed", message: String(error?.message ?? error) };
}
