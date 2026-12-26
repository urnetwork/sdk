// WASM-2 as far as Node can show it: the real compiler, in the Worker that every app ships, builds programs by ur.io's
// driver, and what it built runs in that Worker. It needs the toolchain's folder (sidecar cmd/gotoolchain), which is made
// apart from this checkout:
//
//   GO_APPS_TOOLCHAIN=<folder> node --test goapp/test/toolchain.test.mjs

import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";

import { build, openEngine } from "./build.mjs";

const folder = process.env.GO_APPS_TOOLCHAIN ?? "";
const skip = existsSync(join(folder, "manifest.json")) ? false : "no toolchain: GO_APPS_TOOLCHAIN names no folder with a manifest.json";

const goMod = "module app\n\ngo 1.27\n";

test("a program of net/http is built by the compiler in the engine, and runs there", { skip }, async () => {
  const main = readFileSync(new URL("../testdata/web/main.go", import.meta.url), "utf8");
  const kept = new Map();
  const built = await build(folder, { "go.mod": goMod, "main.go": main }, { kept });
  assert.deepEqual([built.message, built.faults], [undefined, undefined]);
  assert.deepEqual(built.asked, ["compile", "link"]);
  // Go's own net dials through its app, so such a program names the device's area. This one stays within itself
  assert.deepEqual(built.modules, ["ur.device"]);
  const calls = [];
  const engine = openEngine(folder, undefined, async ({ area, call }) => {
    calls.push(`${area}.${call}`);
    return { result: {} };
  });
  const ended = await engine.run({ type: "start", args: ["app"], areas: [], pipeAreas: ["ur.device"] }, built.file);
  assert.deepEqual([ended.reason, ended.code, ended.printed[1], calls], ["exited", 0, "1000 requests, 7890 bytes\n", []]);
  // nothing changed, so the second build only links, and gives the same file
  const again = await build(folder, { "go.mod": goMod, "main.go": main }, { kept });
  assert.deepEqual(again.asked, ["link"]);
  assert.deepEqual(again.file, built.file);
});

test("a program that asks its app by the bridge's package is built, and gets its answer", { skip }, async () => {
  const main = 'package main\n\nimport (\n\t"context"\n\t"fmt"\n\n\t"github.com/urnetwork/sidecar/ur"\n)\n\nfunc main() {\n\tinfo, err := ur.Info(context.Background())\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tfmt.Println(info.Name)\n}\n';
  const built = await build(folder, { "go.mod": goMod, "main.go": main });
  assert.deepEqual([built.message, built.faults], [undefined, undefined]);
  assert.deepEqual(built.modules, ["ur.device"]);
  const calls = [];
  const engine = openEngine(folder, undefined, async ({ area, call }) => {
    calls.push(`${area}.${call}`);
    return { result: { name: "Notes" } };
  });
  const ended = await engine.run({ type: "start", args: ["app"], areas: [], pipeAreas: ["ur.device"] }, built.file);
  assert.deepEqual([ended.reason, ended.code, ended.printed[1], calls], ["exited", 0, "Notes\n", ["ur.device.info"]]);
});

test("a fault of the source comes with its file and line", { skip }, async () => {
  const built = await build(folder, { "go.mod": goMod, "main.go": "package main\n\nfunc main() {\n\tprintln(unknown)\n}\n" });
  assert.deepEqual([built.faults.length, built.faults[0].file, built.faults[0].line], [1, "main.go", 4]);
  assert.match(built.faults[0].message, /undefined: unknown/);
});
