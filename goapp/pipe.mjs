// A Go app's end of the pipe to the device and the sidecar that its app made for it (sidecar DESIGN-COMPUTE.md section 58):
// streams, in frames of [stream u32, byteCount u32, bytes], little endian. What the frames say is for the two ends, the
// package ur in the file and the core in the app, and both have the frames from sidecar's ur/wire. This holds the file to
// the pipe's own rules, before a message leaves the Worker: a file that writes in an endless loop would fill the app's
// memory before anybody outside had read a frame.
//
//   byteCount 0   ends the writer's side of its stream
//   the file's    streams are odd, and begin with its import `ur.<area> open(stream)`
//   the app's     are even, and begin with a control frame. Each side's numbers only go up
//   stream 0      is for control, 12 bytes a frame: [1, stream, n] gives the other side n more bytes to write; [2, stream,
//                 code] ends a stream at once; [3, stream, parent], from the app alone, begins one, a visitor under the
//                 listener's. What still comes for a stream that is over is dropped
//
// Each direction of a stream begins with STREAM_BYTE_COUNT. Who has used it up waits until the reader gives some back, which
// in the file is the goroutine that writes: `write` itself returns at once, so a slow reader holds up its own stream alone.

import { joinBytes } from "./module.mjs";

export const STREAM_BYTE_COUNT = 64 * 1024;

const HEAD_BYTE_COUNT = 8;
const MAX_FRAME_BYTE_COUNT = 64 * 1024;
const CONTROL_BYTE_COUNT = 12;
const CONTROL_GIVE = 1;
const CONTROL_END = 2;
const CONTROL_BEGIN = 3;

// Frames gather until the file waits, or there are this many bytes of them: a message costs far more than its bytes.
const SEND_BYTE_COUNT = 64 * 1024;

// The file broke a rule: it is broken or hostile, and it ends.
export class PipeError extends Error {
  constructor(message) {
    super(message);
    this.name = "PipeError";
  }
}

// The frames in `bytes`: each lies from start to end, and its bytes from at.
function* framesOf(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  let start = 0;
  while (start < bytes.byteLength) {
    const at = start + HEAD_BYTE_COUNT;
    const byteCount = at <= bytes.byteLength ? view.getUint32(start + 4, true) : 0;
    const end = at + byteCount;
    if (bytes.byteLength < end || MAX_FRAME_BYTE_COUNT < byteCount) {
      throw new PipeError("a frame is cut off, or too long");
    }
    const number = view.getUint32(start, true);
    if (number !== 0) {
      yield { number, byteCount, start, end };
    } else if (byteCount === CONTROL_BYTE_COUNT) {
      const [kind, about, value] = [0, 4, 8].map((offset) => view.getUint32(at + offset, true));
      yield { number, byteCount, start, end, kind, about, value };
    } else {
      throw new PipeError("a control frame of another length");
    }
    start = end;
  }
}

const isFiles = (number) => number % 2 === 1;

export class Pipe {
  // `opened(area, stream)` and `send(frames)` pass on what the file does, in its order. `send` may keep the bytes. The app
  // refuses a stream long before `maxStreamCount` is reached, but a file that never waits doesn't hear of it.
  constructor({ opened, send, maxStreamCount = 4096 }) {
    this.opened = opened;
    this.sendFrames = send;
    this.maxStreamCount = maxStreamCount;
    // by number: what the file may still write, what it was sent and hasn't given back, and which sides have ended
    this.streams = new Map();
    this.fileStreamCount = 0;
    this.lastFileNumber = 0;
    this.lastAppNumber = 0;
    // since the file last waited
    this.openCount = 0;
    this.parts = [];
    this.byteCount = 0;
  }

  // How many streams are open: what a file that waits may be waiting for.
  get streamCount() {
    return this.streams.size;
  }

  add(number) {
    this.streams.set(number, { allowance: STREAM_BYTE_COUNT, heldByteCount: 0, fileEnded: false, appEnded: false });
    this.fileStreamCount += isFiles(number) ? 1 : 0;
  }

  remove(number) {
    if (this.streams.delete(number)) {
      this.fileStreamCount -= isFiles(number) ? 1 : 0;
    }
  }

  removeEnded(number, { fileEnded, appEnded }) {
    if (fileEnded && appEnded) {
      this.remove(number);
    }
  }

  // The stream that the file names, or null for one that is over.
  streamOf(number) {
    const stream = this.streams.get(number);
    if (!stream && (isFiles(number) ? this.lastFileNumber : this.lastAppNumber) < number) {
      throw new PipeError(`stream ${number} was never open`);
    }
    return stream ?? null;
  }

  // The file opens a stream to an area.
  open(area, number) {
    if (!isFiles(number) || number <= this.lastFileNumber) {
      throw new PipeError(`stream ${number} isn't a new one of the file's`);
    }
    this.openCount += 1;
    if (this.maxStreamCount <= this.fileStreamCount || this.maxStreamCount < this.openCount) {
      throw new PipeError("the file opened too many streams");
    }
    this.lastFileNumber = number;
    this.add(number);
    this.flush();
    this.opened(area, number);
  }

  // Takes the frames that the file wrote. The bytes are the file's memory, so they are copied.
  write(bytes) {
    let from = 0;
    const keep = (to) => {
      if (from < to) {
        this.parts.push(bytes.slice(from, to));
        this.byteCount += to - from;
      }
    };
    for (const frame of framesOf(bytes)) {
      if (!this.passes(frame)) {
        keep(frame.start);
        from = frame.end;
      }
    }
    keep(bytes.byteLength);
    if (SEND_BYTE_COUNT <= this.byteCount) {
      this.flush();
    }
  }

  // Whether a frame of the file's goes on to the app. Each that does is paid for: by the stream's allowance, by bytes that
  // the file was sent, or by a stream that is over with it.
  passes({ number, byteCount, kind, about, value }) {
    if (number === 0) {
      const stream = this.streamOf(about);
      if (kind === CONTROL_END) {
        this.remove(about);
      } else if (kind !== CONTROL_GIVE || value === 0) {
        throw new PipeError("not a control frame of a file's");
      } else if (stream !== null) {
        if (stream.heldByteCount < value) {
          throw new PipeError(`the file gave back more of stream ${about} than it was sent`);
        }
        stream.heldByteCount -= value;
      }
      return stream !== null;
    }
    const stream = this.streamOf(number);
    if (stream === null) {
      return false;
    }
    if (stream.fileEnded || stream.allowance < byteCount) {
      throw new PipeError(`the file wrote more on stream ${number} than it may`);
    }
    stream.allowance -= byteCount;
    if (byteCount === 0) {
      stream.fileEnded = true;
      this.removeEnded(number, stream);
    }
    return true;
  }

  // Notes what the app sends, on its way to the file. What it says of a stream that the file ended meanwhile changes nothing.
  receive(bytes) {
    for (const { number, byteCount, kind, about, value } of framesOf(bytes)) {
      if (number === 0 && kind === CONTROL_BEGIN) {
        this.lastAppNumber = about;
        this.add(about);
      } else if (number === 0 && kind === CONTROL_END) {
        this.remove(about);
      } else if (number === 0) {
        const stream = this.streams.get(about);
        if (stream) {
          stream.allowance += value;
        }
      } else {
        const stream = this.streams.get(number);
        if (stream) {
          stream.heldByteCount += byteCount;
          stream.appEnded ||= byteCount === 0;
          this.removeEnded(number, stream);
        }
      }
    }
  }

  // Sends what has gathered.
  flush() {
    if (this.byteCount === 0) {
      return;
    }
    const frames = this.parts.length === 1 ? this.parts[0] : joinBytes(this.parts);
    this.parts = [];
    this.byteCount = 0;
    this.sendFrames(frames);
  }

  // The file has come to wait.
  idle() {
    this.openCount = 0;
    this.flush();
  }
}
