// The builds' driver on ur.io (sidecar cmd/goappbuild), run by the engine's Worker with this test for the page Worker, and
// a stand-in for the compiler and the linker. Skipped where no sidecar with that program lies beside this checkout.

import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

import { decodeMessage, encodeMessage } from "../message.mjs";
import { joinBytes } from "../module.mjs";
import { EngineWorker } from "../worker.mjs";
import { TYPE, wasm } from "./wasm.mjs";

const sidecar = fileURLToPath(new URL("../../../sidecar", import.meta.url));
const skip = existsSync(join(sidecar, "cmd/goappbuild")) ? false : "no cmd/goappbuild beside this checkout";
const encode = (value) => new TextEncoder().encode(value);
const decode = (bytes) => new TextDecoder().decode(bytes);

let driver;
function buildDriver() {
  if (!driver) {
    const folder = mkdtempSync(join(tmpdir(), "goappbuild-"));
    try {
      execFileSync("go", ["build", "-trimpath", "-tags", "ur_standin", "-buildmode=c-shared", "-o", join(folder, "program.wasm"), "./cmd/goappbuild"], {
        cwd: sidecar,
        env: { ...process.env, GOOS: "wasip1", GOARCH: "wasm", CGO_ENABLED: "0", GOWORK: "off" },
        stdio: ["ignore", "inherit", "inherit"],
      });
      driver = gzipSync(readFileSync(join(folder, "program.wasm")), { level: 1 });
    } finally {
      rmSync(folder, { recursive: true });
    }
  }
  return driver;
}

// The driver finds the packages that a program imports in this list, and gives their files to the tools by name.
const manifest = {
  formatVersion: 1,
  goVersion: "go1.27.5",
  id: "test",
  wasmTool: { file: "go-tool.wasm", sha256: "", size: 1 },
  packages: ["runtime", "fmt"].map((importPath) => ({ importPath, file: `lib/${importPath}.a`, sha256: "", size: 1, exportSize: 1, imports: importPath === "fmt" ? ["runtime"] : [] })),
};

// A message's files in order, and what lies after them.
function contentsOf({ files = [] }, bytes) {
  let at = 0;
  const contents = files.map(({ byteCount, name, missing }) => (name || missing ? null : bytes.slice(at, (at += byteCount))));
  return { contents, rest: bytes.slice(at) };
}

// Runs one build. `source` is {path: text}; `tool` and `fetch` answer {head, bytes}; `kept` is what builds leave each other.
async function runDriver({ source, addModules = false, tool, fetch, kept = new Map() }) {
  const packed = buildDriver();
  const said = { progress: [], calls: [], output: "" };
  return new Promise((resolve, reject) => {
    const worker = new EngineWorker((buffer) => {
      const { head, bytes } = decodeMessage(buffer);
      queueMicrotask(() => receive(head, bytes.slice()).catch(reject));
    });
    const send = (head, bytes) => worker.receive(encodeMessage(head, bytes));
    const receive = async (head, bytes) => {
      if (head.type === "want") {
        send({ type: "file", name: head.name, last: true }, new Uint8Array(packed));
      } else if (head.type === "output") {
        said.output += decode(bytes);
      } else if (head.type === "ended") {
        resolve({ ...said, ended: head });
      } else if (head.type === "call") {
        const request = decodeMessage(bytes.buffer);
        const { contents, rest } = contentsOf(request.head, request.bytes);
        const answer = (answerHead, content) => send({ type: "answer", run: 1, id: head.id, code: 0 }, new Uint8Array(encodeMessage(answerHead, content)));
        said.calls.push(head.name);
        switch (head.name) {
          case "begin": {
            const parts = [encode(JSON.stringify(manifest)), ...Object.values(source).map(encode)];
            const paths = ["", ...Object.keys(source)];
            answer({ addModules, files: parts.map((part, index) => ({ path: paths[index], byteCount: part.byteLength })) }, joinBytes(parts));
            break;
          }
          case "progress":
            said.progress.push(request.head);
            answer({});
            break;
          case "kept":
            answer({ missing: !kept.has(request.head.name) }, kept.get(request.head.name));
            break;
          case "keep":
            kept.set(request.head.name, rest);
            answer({});
            break;
          case "end":
            said.end = { ...request.head, contents, rest };
            answer({});
            break;
          default: {
            const given = await (head.name === "tool" ? tool : fetch)(request.head, contents);
            answer(given.head, given.bytes);
          }
        }
      }
    };
    send({ type: "start", run: 1, module: "go-build.wasm", args: ["go-build"], areas: [["ur.build", ["begin", "progress", "fetch", "tool", "kept", "keep", "end"]]] });
  });
}

// A stand-in for the compiler and the linker: what it was asked is kept, and it answers with a file for each output.
function standInTools(link) {
  const asked = [];
  const tool = async (head, contents) => {
    asked.push({ ...head, contents: contents.map((content) => content && decode(content)) });
    const files = head.outputs.map((path) => ({ path, bytes: head.arguments[0] === "link" ? link : encode(`compiled ${asked.length}`) }));
    const parts = [encode("to stdout"), new Uint8Array(0), ...files.map(({ bytes }) => bytes)];
    return { head: { exitCode: 0, files: [{ byteCount: 9 }, { byteCount: 0 }, ...files.map(({ path, bytes }) => ({ path, byteCount: bytes.byteLength }))] }, bytes: joinBytes(parts) };
  };
  return { asked, tool };
}

const goMod = "module app\n\ngo 1.27\n";

test("the driver builds a program of two packages through the page Worker", { skip }, async () => {
  const link = wasm({ functions: [["_start", TYPE.none]] });
  const { asked, tool } = standInTools(link);
  const { end, ended, progress, output } = await runDriver({
    source: { "go.mod": goMod, "main.go": 'package main\n\nimport "app/a"\n\nfunc main() { a.A() }\n', "a/a.go": 'package a\n\nimport "fmt"\n\nfunc A() { fmt.Println() }\n' },
    tool,
  });
  assert.deepEqual([ended.reason, ended.code, output], ["exited", 0, ""]);
  assert.equal(end.message, undefined);
  assert.deepEqual(asked.map((call) => call.arguments[0]), ["compile", "compile", "link"]);
  // the toolchain's files by name alone, and the first package's archive given to the second
  assert.ok(asked[0].files.some(({ name }) => name === "lib/fmt.a"));
  assert.ok(asked[1].contents.includes("compiled 1"));
  assert.ok(asked[2].contents.includes("compiled 2"));
  assert.equal(end.goVersion, "go1.27.5");
  assert.deepEqual(new Uint8Array(end.contents[0]), new Uint8Array(link));
  assert.ok(progress.some(({ phase }) => phase === "compile"));
});

test("a second build compiles only what is new, and downloads nothing again", { skip }, async () => {
  const link = wasm({ functions: [["_start", TYPE.none]] });
  const kept = new Map();
  const source = { "go.mod": goMod, "main.go": 'package main\n\nimport "app/a"\n\nfunc main() { a.A() }\n', "a/a.go": "package a\n\nfunc A() {}\n" };
  const first = standInTools(link);
  await runDriver({ source, tool: first.tool, kept });
  assert.equal(first.asked.length, 3);
  assert.deepEqual([...kept.keys()].map((name) => name.split("/")[0]), ["compiled", "compiled"]);
  const second = standInTools(link);
  const { end } = await runDriver({ source: { ...source, "main.go": `${source["main.go"]}\nvar more = 1\n` }, tool: second.tool, kept });
  assert.deepEqual(second.asked.map((call) => call.arguments[0]), ["compile", "link"]);
  assert.deepEqual(new Uint8Array(end.contents[0]), new Uint8Array(link));
});

test("a fault of the source, a module that can't be had and a tool that fails are told as such", { skip }, async () => {
  const faulty = await runDriver({
    source: { "go.mod": goMod, "main.go": 'package main\n\nimport "notes.example/none"\n\nfunc main() { none.None() }\n' },
    tool: standInTools(new Uint8Array(0)).tool,
  });
  assert.equal(faulty.end.faults[0].missingImport, "notes.example/none");

  const urls = [];
  const away = await runDriver({
    source: { "go.mod": `${goMod}\nrequire notes.example/none v1.0.0\n`, "main.go": 'package main\n\nimport "notes.example/none"\n\nfunc main() { none.None() }\n' },
    tool: standInTools(new Uint8Array(0)).tool,
    fetch: async ({ url }) => { urls.push(url); return { head: { message: "the network is away" } }; },
  });
  assert.deepEqual(away.end.missingModules, ["notes.example/none@v1.0.0"]);
  assert.match(away.end.message, /the network is away/);
  assert.ok(0 < urls.length && urls.every((url) => url.startsWith("https://proxy.golang.org/")), urls.join(" "));

  const broken = await runDriver({ source: { "go.mod": goMod, "main.go": "package main\n\nfunc main() {}\n" }, tool: async () => ({ head: { message: "the engine ended" } }) });
  assert.match(broken.end.message, /the engine ended/);
});
