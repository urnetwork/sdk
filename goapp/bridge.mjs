// The bridge of a Go app in a web engine, in its event form (sidecar DESIGN-COMPUTE.md section 58, CO-196): a call goes
// out with an id and returns at once, and its answer comes back by calling the file's own export. Between calls the file
// has the engine to itself for as long as it runs, so no engine needs shared memory, threads or a call that blocks.
//
// What the file exports: ur_start(), ur_done(id, code, byteCount), ur_wake(). What it imports beside its areas:
// ur.rt idle(due), which the runtime calls as the last thing before one of those three returns, and ur.rt take(id, pointer,
// byteCount), which copies an answer into the file's memory. An answer waits for that only until its ur_done returns: every
// goroutine has run by then, the one that asked too, and a host that kept more could be filled. The areas' own functions
// all have one form, (id, pointer, byteCount), the request's bytes.
//
// One bridge serves one instance and is used from one thread. It never calls the file from inside one of the file's calls.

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
  // `areas` is a map of an import module's name to a set of its functions' names. `send(call)` hands a call on, with a copy
  // of its bytes. `idled()` is called each time the file has come to wait, and `ended(result)` once, when it has ended by
  // itself.
  constructor({ areas, send, ended, idled = () => {}, maxOpenCallCount = 4096, maxOpenByteCount = 32 * 1024 * 1024 }) {
    this.areas = areas;
    this.send = send;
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
    return modules;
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
    if (0 < this.refused.length && this.refusing === null) {
      this.refuse();
    }
    if (0n <= this.due) {
      const millis = Number((this.due + NANOS_PER_MILLI - 1n) / NANOS_PER_MILLI);
      this.timer = setTimeout(() => this.enter(() => this.exports.ur_wake()), Math.min(millis, MAX_TIMER_MILLIS));
    } else if (this.openCalls.size === 0) {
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

  finish(result) {
    this.stop();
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
