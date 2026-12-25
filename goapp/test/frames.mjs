// Frames of the pipe (pipe.mjs), as an app writes and reads them.

import { joinBytes } from "../module.mjs";

function numbers(...values) {
  const bytes = new Uint8Array(4 * values.length);
  const view = new DataView(bytes.buffer);
  values.forEach((value, at) => view.setUint32(4 * at, value, true));
  return bytes;
}

// `content` is text or bytes; none ends the side that writes.
export function frame(number, content = "") {
  const bytes = typeof content === "string" ? new TextEncoder().encode(content) : content;
  return joinBytes([numbers(number, bytes.byteLength), bytes]);
}

export const control = (kind, number, value) => frame(0, numbers(kind, number, value));

// The frames in `bytes`: [number, its text], and [0, kind, number, value] for a control frame.
export function framesIn(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const frames = [];
  for (let at = 0; at < bytes.byteLength; ) {
    const number = view.getUint32(at, true);
    const byteCount = view.getUint32(at + 4, true);
    at += 8;
    frames.push(number === 0
      ? [0, ...[0, 4, 8].map((offset) => view.getUint32(at + offset, true))]
      : [number, new TextDecoder().decode(bytes.subarray(at, at + byteCount))]);
    at += byteCount;
  }
  return frames;
}
