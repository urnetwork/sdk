// The page of a web engine: it owns the Worker, passes messages between it and the app, and ends it (sidecar
// DESIGN-COMPUTE.md section 58). It runs nothing of a Go app itself, so its thread is always free: an app that never yields
// holds the Worker alone, and `stop` ends that within the engine's own time for it. WebKit answers for a program that it lets
// run on: the iPhone's and the Mac's app closes the web view after a stop, and on ur.io loops.mjs sees to it.
//
// The page speaks for itself in these messages:
//   ready   {version, toolsByteCount} to the app, once: the version of these messages, and on ur.io what is still to be
//           downloaded of the toolchain
//   load    {run} from the app: downloads all of that, for a page of ur.io's. The app hears loaded {run, doneByteCount,
//           byteCount} as it goes on, then ended. Everywhere else the toolchain is in the app, and it ends at once
//   stop    from the app: ends whatever runs, and the Worker with everything it holds. Answered by ended {run, reason:
//           "stopped"}, also when nothing ran. The next program gets a new Worker.
//
// On ur.io the page around the frame has the toolchain's files, and speaks over a port for them alone: `want` and `file`
// (worker.mjs), load {run}, loaded {run, doneByteCount, byteCount, last, failed}, and `stop`, which ends a download.

import { decodeMessage, encodeMessage } from "./message.mjs";

export const MESSAGE_VERSION = 2;

export class EnginePage {
  // `createWorker()` starts a Worker; `send(buffer)` passes one message to the app, and `sendFiles(buffer)` one to who has
  // the toolchain's files, where that isn't the app.
  constructor({ createWorker, send, sendFiles = null, toolsByteCount = 0 }) {
    this.createWorker = createWorker;
    this.send = send;
    this.sendFiles = sendFiles;
    this.toolsByteCount = toolsByteCount;
    this.worker = null;
    this.run = null;
  }

  start() {
    this.send(encodeMessage({ type: "ready", version: MESSAGE_VERSION, toolsByteCount: this.toolsByteCount }));
  }

  receive(buffer) {
    const { head } = decodeMessage(buffer);
    if (head.type === "stop") {
      this.sendFiles?.(buffer);
      this.end({ reason: "stopped" });
      return;
    }
    if (head.type === "load") {
      if (!this.sendFiles) {
        this.send(encodeMessage({ type: "ended", run: head.run, reason: "exited", code: 0 }));
      } else if (this.run !== null) {
        this.send(encodeMessage({ type: "ended", run: head.run, reason: "refused", code: "busy" }));
      } else {
        this.run = head.run;
        this.sendFiles(buffer);
      }
      return;
    }
    if (head.type === "loaded") {
      this.loaded(head);
      return;
    }
    if (head.type === "tool" || head.type === "start" || head.type === "read") {
      this.run ??= head.run;
      if (!this.worker) {
        this.open();
      }
    }
    if (!this.worker) {
      // for a program that was stopped meanwhile
      return;
    }
    this.worker.postMessage(buffer, [buffer]);
  }

  // A download may still say something after it was stopped.
  loaded({ run, doneByteCount, byteCount, last, failed }) {
    if (run !== this.run) {
      return;
    }
    this.send(encodeMessage({ type: "loaded", run, doneByteCount, byteCount }));
    if (last || failed) {
      this.run = null;
      this.send(encodeMessage({ type: "ended", run, ...(failed ? { reason: "refused", code: "no_file" } : { reason: "exited", code: 0 }) }));
    }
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
      (head.type === "want" && this.sendFiles ? this.sendFiles : this.send)(data);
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
//   ur.io    {type: "urEngine", toolsByteCount} from the page around this frame, once, with two MessagePorts: the first leads
//            to the page Worker, past the page itself, and the second to the page, for the toolchain's files alone. Only
//            where this frame belongs to no origin
export function connect(window, createWorker) {
  const open = (send, more) => new EnginePage({ createWorker, send, ...more });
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
      if (window.origin !== "null" || event.source !== window.parent || event.data?.type !== "urEngine" || event.ports.length !== 2) {
        return;
      }
      window.removeEventListener("message", join);
      const [port, files] = event.ports;
      // every browser on an iPhone is WebKit too, and says the same
      const endsLate = window.navigator?.vendor === "Apple Computer, Inc.";
      const page = open((buffer) => port.postMessage(buffer, [buffer]), {
        createWorker: () => createWorker(endsLate ? "endsLate" : ""),
        sendFiles: (buffer) => files.postMessage(buffer),
        toolsByteCount: event.data.toolsByteCount,
      });
      port.onmessage = ({ data }) => page.receive(data);
      files.onmessage = ({ data }) => page.receive(data);
      page.start();
    };
    window.addEventListener("message", join);
  }
}
