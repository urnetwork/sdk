// Makes the two measuring apps ready to build (sidecar DESIGN-COMPUTE.md section 58): how long a phone's web engine takes to
// load the Go compiler, to build and to run, and how much memory. They are apps of their own, never shipped, around the very
// files of the URnetwork apps that hold the web view.
//
//   node goapp/measure/prepare.mjs [--apple <checkout>] [--toolchain <folder>] [--plans <folder>]
//
// It needs Go and Node. It writes the programs, the engine's page and, where a toolchain is given, that and the plans, each
// call of the compiler and the linker for one build (<name>.json in the folder of plans, or in the toolchain's own plans/).
// It copies the iOS app's own file into the iOS measuring app. Then:
//   Android  <android checkout>/app/gradlew -p goapp/measure/android installDebug     (-PandroidDir=<checkout> where that
//            isn't beside the sdk)
//   iOS      open goapp/measure/ios/GoAppMeasure.swiftpm in Xcode, choose a team, run it on the phone in Release

import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { gzipSync } from "node:zlib";

const here = dirname(fileURLToPath(import.meta.url));
const { values } = parseArgs({
  options: { apple: { type: "string", default: join(here, "../../../apple") }, toolchain: { type: "string" }, plans: { type: "string" }, out: { type: "string", default: join(here, "assets") } },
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
  const copy = (folder) => {
    for (const entry of readdirSync(folder, { withFileTypes: true })) {
      const path = join(folder, entry.name);
      if (entry.isDirectory()) {
        copy(path);
      } else if (/\.(wasm|a)$/.test(entry.name)) {
        const file = join(out, "goapp", `${relative(values.toolchain, path)}.z`);
        mkdirSync(dirname(file), { recursive: true });
        writeFileSync(file, gzipSync(readFileSync(path), { level: 9 }));
      }
    }
  };
  copy(values.toolchain);
  const plans = values.plans ?? join(values.toolchain, "plans");
  if (existsSync(plans)) {
    cpSync(plans, join(out, "plans"), { recursive: true });
  }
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
