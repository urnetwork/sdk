// Makes the two measuring apps ready to build (sidecar DESIGN-COMPUTE.md section 58): how long a phone's web engine takes to
// load the Go compiler, to build and to run, and how much memory. They are apps of their own, never shipped, around the very
// files of the URnetwork apps that hold the web view.
//
//   node goapp/measure/prepare.mjs [--apple <checkout>] [--toolchain <folder>]
//
// It needs Go and Node. It writes the programs, the engine's page and, where a toolchain is given, that and the plans: it
// builds two programs here and writes down each call of the compiler and the linker, which the phone then makes again.
// It copies the iOS app's own file into the iOS measuring app. Then:
//   Android  <android checkout>/app/gradlew -p goapp/measure/android installDebug     (-PandroidDir=<checkout> where that
//            isn't beside the sdk)
//   iOS      open goapp/measure/ios/GoAppMeasure.swiftpm in Xcode, choose a team, run it on the phone in Release

import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

import { packToolchain } from "../pack.mjs";
import { build } from "../test/build.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const { values } = parseArgs({
  options: { apple: { type: "string", default: join(here, "../../../apple") }, toolchain: { type: "string" }, out: { type: "string", default: join(here, "assets") } },
});

const out = values.out;
rmSync(out, { recursive: true, force: true });
mkdirSync(join(out, "files"), { recursive: true });
mkdirSync(join(out, "plans"));
cpSync(join(here, "../engine.html"), join(out, "engine.html"));

// the hostile page, under the engine's own policy and without one
const probe = `${readFileSync(join(here, "probe.mjs"), "utf8")}start();\n`;
const [, policy] = /http-equiv="Content-Security-Policy" content="([^"]+)"/.exec(readFileSync(join(here, "../engine.html"), "utf8"));
const probePolicy = policy.replace(/'sha256-[^']+'/, `'sha256-${createHash("sha256").update(probe).digest("base64")}'`);
const page = (head) => `<!doctype html><html><head><meta charset="utf-8">${head}</head><body><script>${probe}</script></body></html>\n`;
writeFileSync(join(out, "probe.html"), page(`<meta http-equiv="Content-Security-Policy" content="${probePolicy}">`));
writeFileSync(join(out, "probe-open.html"), page(""));

for (const [name, ...flags] of [["echo", "-buildmode=c-shared"], ["endless"], ["hostile"], ["web"], ["work"]]) {
  execFileSync("go", ["build", "-trimpath", "-ldflags=-w", ...flags, "-o", join(out, "files", `${name}.wasm`), "main.go"], {
    cwd: join(here, "../testdata", name),
    env: { ...process.env, GOOS: "wasip1", GOARCH: "wasm", GOWORK: "off" },
    stdio: "inherit",
  });
}

if (values.toolchain) {
  packToolchain(values.toolchain, join(out, "goapp"));
  const hello = 'package main\n\nimport "fmt"\n\nfunc main() {\n\tfmt.Println("hello")\n}\n';
  const programs = { hello, "web-build": readFileSync(join(here, "../testdata/web/main.go"), "utf8") };
  for (const [name, main] of Object.entries(programs)) {
    const built = await build(values.toolchain, { "go.mod": "module app\n\ngo 1.27\n", "main.go": main });
    if (!built.file) {
      throw new Error(`${name}: ${built.message ?? JSON.stringify(built.faults)}`);
    }
    writeFileSync(join(out, "plans", `${name}.json`), JSON.stringify(planOf(built), null, 1));
  }
}

// The calls of a build, for the phone to make again. A file is the toolchain's by name, one that an earlier call made
// (`<its number>:<its path>`), or text.
function planOf({ steps, file }) {
  const made = [];
  const madeName = (bytes) => made.find((other) => Buffer.compare(other.bytes, bytes) === 0)?.name;
  const calls = steps.map(({ args, files, contents, outputs, ended }, index) => {
    const call = {
      name: args[0], args: ["go-tool", ...args], outputs: outputs.map((path) => `/${path}`),
      files: files.map(({ path, name }, at) => {
        const from = name ? { name } : madeName(contents[at]) ? { made: madeName(contents[at]) } : { text: Buffer.from(contents[at]).toString("utf8") };
        return { path: `/${path}`, ...from };
      }),
    };
    let at = 0;
    for (const { path, byteCount } of ended.outputs) {
      if (byteCount !== undefined) {
        made.push({ name: `${index}:${path}`, bytes: Buffer.from(ended.bytes.subarray(at, (at += byteCount))) });
      }
    }
    return call;
  });
  return { module: "go-tool.wasm", environment: [], steps: calls, result: madeName(Buffer.from(file)) };
}

const ios = join(here, "ios/GoAppMeasure.swiftpm");
const engine = join(values.apple, "app/network/Shared/Sidecar/Core/SidecarGoAppEngines.swift");
if (existsSync(engine)) {
  cpSync(engine, join(ios, "App/SidecarGoAppEngines.swift"));
  rmSync(join(ios, "App/assets"), { recursive: true, force: true });
  cpSync(out, join(ios, "App/assets"), { recursive: true });
} else {
  console.log(`no apple checkout at ${values.apple}: only Android's app is ready`);
}
console.log(`ready: ${out}`);
