// WASM-2 as far as Node can show it: the real compiler, in the Worker that every app ships, builds programs by ur.io's
// driver, and what it built runs in that Worker. It needs the toolchain's folder (sidecar cmd/gotoolchain), which is made
// apart from this checkout:
//
//   GO_APPS_TOOLCHAIN=<folder> node --test goapp/test/toolchain.test.mjs

import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { gzipSync } from "node:zlib";

import { decodeMessage, encodeMessage } from "../message.mjs";
import { joinBytes } from "../module.mjs";
import { EngineWorker } from "../worker.mjs";

const folder = process.env.GO_APPS_TOOLCHAIN ?? "";
const skip = existsSync(join(folder, "manifest.json")) ? false : "no toolchain: GO_APPS_TOOLCHAIN names no folder with a manifest.json";
const encode = (value) => new TextEncoder().encode(value);
const decode = (bytes) => new TextDecoder().decode(bytes);

const packed = new Map();
function packedFile(name) {
  if (!packed.has(name)) {
    packed.set(name, new Uint8Array(gzipSync(readFileSync(join(folder, name)), { level: 1 })));
  }
  return packed.get(name);
}

// One engine: `run(head, bytes)` sends a message and answers its end, with what was printed. `call(head, request)` answers
// {head, bytes} for a call of the program's.
function openEngine(call = async () => { throw new Error("no call was offered"); }) {
  let runId = 0;
  let current = null;
  const worker = new EngineWorker((buffer) => {
    const { head, bytes } = decodeMessage(buffer);
    const content = bytes.slice();
    queueMicrotask(() => receive(head, content).catch((error) => current.reject(error)));
  });
  const send = (head, bytes) => worker.receive(encodeMessage(head, bytes));
  const receive = async (head, bytes) => {
    if (head.type === "want") {
      send({ type: "file", name: head.name, last: true }, packedFile(head.name));
    } else if (head.type === "output") {
      current.printed[head.stream] += decode(bytes);
    } else if (head.type === "ended") {
      current.resolve({ ...head, bytes, printed: current.printed });
    } else if (head.type === "call") {
      const answer = await call(head, bytes);
      send({ type: "answer", run: head.run, id: head.id, code: 0 }, answer);
    }
  };
  return {
    run: (head, bytes) => new Promise((resolve, reject) => {
      current = { resolve, reject, printed: { 1: "", 2: "" } };
      send({ ...head, run: (runId += 1) }, bytes);
    }),
  };
}

// Builds {path: text} as ur.io does: the driver in one engine, the compiler and the linker in another.
async function build(source, kept = new Map()) {
  const tools = openEngine();
  const asked = [];
  let end;
  const driver = openEngine(async ({ name }, bytes) => {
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
  return { ...end, file: end.contents?.[0], asked };
}

const goMod = "module app\n\ngo 1.27\n";

test("a program of net/http is built by the compiler in the engine, and runs there", { skip }, async () => {
  const main = readFileSync(new URL("../testdata/web/main.go", import.meta.url), "utf8");
  const kept = new Map();
  const built = await build({ "go.mod": goMod, "main.go": main }, kept);
  assert.deepEqual([built.message, built.faults], [undefined, undefined]);
  assert.deepEqual(built.asked, ["compile", "link"]);
  const ended = await openEngine().run({ type: "start", args: ["app"], areas: [] }, built.file);
  assert.deepEqual([ended.reason, ended.code, ended.printed[1]], ["exited", 0, "1000 requests, 7890 bytes\n"]);
  // nothing changed, so the second build only links, and gives the same file
  const again = await build({ "go.mod": goMod, "main.go": main }, kept);
  assert.deepEqual(again.asked, ["link"]);
  assert.deepEqual(again.file, built.file);
});

test("a program that asks its app by the bridge's package is built, and gets its answer", { skip }, async () => {
  const main = 'package main\n\nimport (\n\t"context"\n\t"fmt"\n\n\t"github.com/urnetwork/sidecar/ur"\n)\n\nfunc main() {\n\tinfo, err := ur.Info(context.Background())\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tfmt.Println(info.Name)\n}\n';
  const built = await build({ "go.mod": goMod, "main.go": main });
  assert.deepEqual([built.message, built.faults], [undefined, undefined]);
  assert.deepEqual(built.modules, ["ur.app"]);
  const calls = [];
  const engine = openEngine(async (head) => {
    calls.push(`${head.area}.${head.name}`);
    // the package reads an answer as a message: the length of its head, the head, the bytes
    return new Uint8Array(encodeMessage({ name: "Notes", bridgeVersion: 1 }));
  });
  const ended = await engine.run({ type: "start", args: ["app"], areas: [["ur.app", ["info", "cancel"]]] }, built.file);
  assert.deepEqual([ended.reason, ended.code, ended.printed[1], calls], ["exited", 0, "Notes\n", ["ur.app.info"]]);
});

test("a fault of the source comes with its file and line", { skip }, async () => {
  const built = await build({ "go.mod": goMod, "main.go": "package main\n\nfunc main() {\n\tprintln(unknown)\n}\n" });
  assert.deepEqual([built.faults.length, built.faults[0].file, built.faults[0].line], [1, "main.go", 4]);
  assert.match(built.faults[0].message, /undefined: unknown/);
});
