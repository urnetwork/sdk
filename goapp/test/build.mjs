// Builds Go programs in Node with the real toolchain (sidecar cmd/gotoolchain), in the Worker that every app ships and by
// ur.io's driver. For toolchain.test.mjs and measure/prepare.mjs.

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { gzipSync } from "node:zlib";

import { decodeMessage, encodeMessage } from "../message.mjs";
import { joinBytes } from "../module.mjs";
import { EngineWorker } from "../worker.mjs";
import { bytesOfFrames, frame } from "./frames.mjs";

const encode = (value) => new TextEncoder().encode(value);
const decode = (bytes) => new TextDecoder().decode(bytes);

const packed = new Map();
function packedFile(folder, name) {
  if (!packed.has(name)) {
    packed.set(name, new Uint8Array(gzipSync(readFileSync(join(folder, name)), { level: 1 })));
  }
  return packed.get(name);
}

const noCall = async () => { throw new Error("no call was offered"); };

// One engine: `run(head, bytes)` sends a message and answers its end, with what was printed. `call(head, request)` answers
// {head, bytes} for a call of the program's. `ask({area, call, args, bytes})` answers {result, bytes} for one that comes over
// the pipe, as a stream of its own: the length of a head, the head, the bytes, both ways (sidecar ur/wire).
export function openEngine(folder, call = noCall, ask = noCall) {
  let runId = 0;
  let current = null;
  const streams = new Map();
  const worker = new EngineWorker((buffer) => {
    const { head, bytes } = decodeMessage(buffer);
    const content = bytes.slice();
    queueMicrotask(() => receive(head, content).catch((error) => current.reject(error)));
  });
  const send = (head, bytes) => worker.receive(encodeMessage(head, bytes));
  const receive = async (head, bytes) => {
    if (head.type === "want") {
      send({ type: "file", name: head.name, last: true }, packedFile(folder, head.name));
    } else if (head.type === "output") {
      current.printed[head.stream] += decode(bytes);
    } else if (head.type === "ended") {
      current.resolve({ ...head, bytes, printed: current.printed });
    } else if (head.type === "call") {
      const answer = await call(head, bytes);
      send({ type: "answer", run: head.run, id: head.id, code: 0 }, answer);
    } else if (head.type === "open") {
      streams.set(head.stream, { area: head.area, parts: [] });
    } else if (head.type === "pipe") {
      for (const { number, bytes: part } of bytesOfFrames(bytes)) {
        const stream = streams.get(number);
        if (stream && part.byteLength !== 0) {
          stream.parts.push(part);
        } else if (stream) {
          streams.delete(number);
          await answer(head.run, number, stream);
        }
      }
    }
  };
  const answer = async (run, number, { area, parts }) => {
    const asked = decodeMessage(joinBytes(parts).buffer);
    const { result, bytes } = await ask({ area, ...asked.head, bytes: asked.bytes });
    const message = new Uint8Array(encodeMessage({ code: 0, result }, bytes));
    send({ type: "pipe", run }, joinBytes([frame(number, message), frame(number)]));
  };
  return {
    run: (head, bytes) => new Promise((resolve, reject) => {
      current = { resolve, reject, printed: { 1: "", 2: "" } };
      send({ ...head, run: (runId += 1) }, bytes);
    }),
  };
}

// Builds {path: text} as ur.io does: the driver in one engine, the compiler and the linker in another. `steps` has each call
// of theirs with what it was given, for the measuring apps (measure/prepare.mjs). `open(call)` opens an engine as openEngine
// does, where it isn't Node's: ur.io's browser test gives its own.
export async function build(folder, source, { kept = new Map(), open = (call) => openEngine(folder, call) } = {}) {
  const tools = await open();
  const steps = [];
  const asked = [];
  let end;
  const driver = await open(async ({ name }, bytes) => {
    const request = decodeMessage(bytes.buffer);
    let at = 0;
    const contents = (request.head.files ?? []).map(({ byteCount, name: file, missing }) => (file || missing ? null : request.bytes.slice(at, (at += byteCount))));
    const answer = (head, content) => new Uint8Array(encodeMessage(head, content));
    switch (name) {
      case "begin": {
        const parts = [new Uint8Array(readFileSync(join(folder, "manifest.json"))), ...Object.values(source).map(encode)];
        const paths = ["", ...Object.keys(source)];
        return answer({ files: parts.map((part, index) => ({ path: paths[index], byteCount: part.byteLength })) }, joinBytes(parts));
      }
      case "kept":
        return answer({ missing: !kept.has(request.head.name) }, kept.get(request.head.name));
      case "keep":
        kept.set(request.head.name, request.bytes.slice(at));
        return answer({});
      case "fetch":
        return answer({ message: "nothing is downloaded here" });
      case "tool": {
        const { arguments: args, files, outputs } = request.head;
        asked.push(args[0]);
        const ended = await tools.run({
          type: "tool", module: "go-tool.wasm", args: ["go-tool", ...args], outputs: outputs.map((path) => `/${path}`),
          files: files.map(({ path, name: file, byteCount }) => (file ? { path: `/${path}`, name: file } : { path: `/${path}`, byteCount })),
        }, joinBytes(contents.filter((content) => content)));
        if (ended.reason !== "exited") {
          return answer({ message: `${args[0]} ${ended.reason}: ${ended.message ?? ended.code}` });
        }
        steps.push({ args, files, contents, outputs, ended });
        const printed = [encode(ended.printed[1]), encode(ended.printed[2])];
        return answer({
          exitCode: ended.code,
          files: [...printed.map((part) => ({ byteCount: part.byteLength })), ...ended.outputs.map(({ path, ...rest }) => ({ ...rest, path: path.slice(1) }))],
        }, joinBytes([...printed, ended.bytes]));
      }
      case "end":
        end = { ...request.head, contents };
        return answer({});
      default:
        return answer({});
    }
  });
  const ended = await driver.run({ type: "start", module: "go-build.wasm", args: ["go-build"], areas: [["ur.build", ["begin", "progress", "fetch", "tool", "kept", "keep", "end"]]] });
  assert.deepEqual([ended.reason, ended.code, ended.printed], ["exited", 0, { 1: "", 2: "" }]);
  return { ...end, file: end.contents?.[0], asked, steps };
}
