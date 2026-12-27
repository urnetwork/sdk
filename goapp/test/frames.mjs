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

// The frames in `bytes`, each with its bytes.
export function* bytesOfFrames(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  for (let at = 0; at < bytes.byteLength; ) {
    const start = at + 8;
    const end = start + view.getUint32(at + 4, true);
    yield { number: view.getUint32(at, true), bytes: bytes.subarray(start, end) };
    at = end;
  }
}

// The frames in `bytes`: [number, its text], and [0, kind, number, value] for a control frame.
export function framesIn(bytes) {
  return [...bytesOfFrames(bytes)].map(({ number, bytes: content }) => {
    if (number !== 0) {
      return [number, new TextDecoder().decode(content)];
    }
    const view = new DataView(content.buffer, content.byteOffset, content.byteLength);
    return [0, ...[0, 4, 8].map((offset) => view.getUint32(offset, true))];
  });
}
