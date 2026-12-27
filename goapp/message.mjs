// One message between an app and its web engine: a JSON head and bytes, in one buffer, the same on every app (sidecar
// DESIGN-COMPUTE.md section 58; the messages are listed in worker.mjs).
//
//   4 bytes  the head's length, little endian
//   head     JSON, UTF-8; `type` names the message
//   bytes    the rest

const textEncoder = new TextEncoder();
const textDecoder = new TextDecoder();

export function encodeMessage(head, bytes = new Uint8Array(0)) {
  const headBytes = textEncoder.encode(JSON.stringify(head));
  const message = new Uint8Array(4 + headBytes.byteLength + bytes.byteLength);
  new DataView(message.buffer).setUint32(0, headBytes.byteLength, true);
  message.set(headBytes, 4);
  message.set(bytes, 4 + headBytes.byteLength);
  return message.buffer;
}

export function decodeMessage(buffer) {
  const headByteCount = new DataView(buffer).getUint32(0, true);
  const head = JSON.parse(textDecoder.decode(new Uint8Array(buffer, 4, headByteCount)));
  return { head, bytes: new Uint8Array(buffer, 4 + headByteCount) };
}
