// The page of a web engine: it owns the Worker, passes messages between it and the app, and ends it (sidecar
// DESIGN-COMPUTE.md section 58). It runs nothing of a Go app itself, so its thread is always free: an app that never yields
// holds the Worker alone, and `stop` ends that within the engine's own time for it.
//
// The page answers two messages itself, both without a head's other fields:
//   ready   to the app, once, with the version of these messages
//   stop    from the app: ends whatever runs, and the Worker with everything it holds. Answered by ended {run, reason:
//           "stopped"}, also when nothing ran. The next message gets a new Worker.

import { decodeMessage, encodeMessage } from "./message.mjs";

export const MESSAGE_VERSION = 1;

export class EnginePage {
  // `createWorker()` starts a Worker; `send(buffer)` passes one message to the app.
  constructor({ createWorker, send }) {
    this.createWorker = createWorker;
    this.send = send;
    this.worker = null;
    this.run = null;
  }

  start() {
    this.send(encodeMessage({ type: "ready", version: MESSAGE_VERSION }));
  }

  receive(buffer) {
    const { head } = decodeMessage(buffer);
    if (head.type === "stop") {
      this.end({ reason: "stopped" });
      return;
    }
    if (head.type === "tool" || head.type === "start" || head.type === "read") {
      this.run ??= head.run;
    }
    if (!this.worker) {
      this.open();
    }
    this.worker.postMessage(buffer, [buffer]);
  }

  open() {
    const worker = this.createWorker();
    this.worker = worker;
    worker.onmessage = ({ data }) => {
      // a Worker that was ended may have left messages on their way
      if (worker !== this.worker) {
        return;
      }
      const { head } = decodeMessage(data);
      if (head.type === "ended" && head.run === this.run) {
        this.run = null;
      }
      this.send(data);
    };
    worker.onerror = (event) => {
      event.preventDefault?.();
      if (worker === this.worker) {
        this.end({ reason: "failed", message: event.message ?? "the engine failed" });
      }
    };
  }

  end(result) {
    this.worker?.terminate();
    this.worker = null;
    const { run } = this;
    this.run = null;
    this.send(encodeMessage({ type: "ended", run, ...result }));
  }
}

function encodeBase64(buffer) {
  const bytes = new Uint8Array(buffer);
  if (bytes.toBase64) {
    return bytes.toBase64();
  }
  const parts = [];
  for (let at = 0; at < bytes.byteLength; at += 0x6000) {
    parts.push(btoa(String.fromCharCode(...bytes.subarray(at, at + 0x6000))));
  }
  return parts.join("");
}

function decodeBase64(text) {
  if (Uint8Array.fromBase64) {
    return Uint8Array.fromBase64(text).buffer;
  }
  const binary = atob(text);
  const bytes = new Uint8Array(binary.length);
  for (let at = 0; at < binary.length; at += 1) {
    bytes[at] = binary.charCodeAt(at);
  }
  return bytes.buffer;
}

// Joins the page to the app that holds it. Each app has one way to speak with its web view, and the first message is always
// the page's `ready`:
//   Android  window.urEngine, a listener that the web view adds. Base64 until the app sends a buffer, which it does where
//            its web view knows them
//   iOS      window.webkit.messageHandlers.urEngine out, window.urEngineReceive(base64) in
//   ur.io    two MessagePorts that the page around this frame sends, once: the first leads to the page Worker, past the page
//            itself, and the second to the page, for the toolchain's files alone. Only where this frame belongs to no origin
export function connect(window, createWorker) {
  const open = (send) => new EnginePage({ createWorker, send });
  const android = window.urEngine;
  const apple = window.webkit?.messageHandlers?.urEngine;
  if (android) {
    let binary = false;
    const page = open((buffer) => android.postMessage(binary ? buffer : encodeBase64(buffer)));
    android.onmessage = ({ data }) => {
      binary = typeof data !== "string";
      page.receive(binary ? data : decodeBase64(data));
    };
    page.start();
  } else if (apple) {
    const page = open((buffer) => apple.postMessage(encodeBase64(buffer)));
    window.urEngineReceive = (text) => page.receive(decodeBase64(text));
    page.start();
  } else {
    const join = (event) => {
      if (window.origin !== "null" || event.source !== window.parent || event.data !== "urEngine" || !event.ports[0]) {
        return;
      }
      window.removeEventListener("message", join);
      const [port, files] = event.ports;
      const page = open((buffer) => {
        const isWant = decodeMessage(buffer).head.type === "want";
        (isWant && files ? files : port).postMessage(buffer, [buffer]);
      });
      port.onmessage = ({ data }) => page.receive(data);
      if (files) {
        files.onmessage = ({ data }) => page.receive(data);
      }
      page.start();
    };
    window.addEventListener("message", join);
  }
}
