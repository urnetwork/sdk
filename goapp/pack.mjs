// Puts the Go toolchain into a form that a phone's app carries (sidecar DESIGN-COMPUTE.md section 58, CO-193): the compiler,
// the library and their list, each file compressed as the web engine asks for it. The app has them as goapp/<name>.z, Android
// among its assets and iOS among its resources.
//
//   node goapp/pack.mjs <toolchain folder> <the app's goapp folder>
//
// That folder is app/app/goapp/goapp in the android repository and app/goapp in the apple one. Git ignores what is put there.
//
// The toolchain is what sidecar's cmd/gotoolchain wrote. ur.io serves the same files by its own script
// (mmm, ur.io/react/scripts/stage-go-toolchain.mjs).

import { createHash } from "node:crypto";
import { cpSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

// Replaces what is in the folder `to`, but for its .gitignore. Answers how many files it has now, and their bytes.
export function packToolchain(from, to) {
  const manifestBytes = readFileSync(join(from, "manifest.json"));
  const manifest = JSON.parse(manifestBytes);
  mkdirSync(to, { recursive: true });
  for (const name of readdirSync(to)) {
    if (name !== ".gitignore") {
      rmSync(join(to, name), { recursive: true });
    }
  }
  let byteCount = 0;
  const pack = (name, bytes) => {
    // without a time in it, the same file is always the same bytes
    const packed = gzipSync(bytes, { level: 9 });
    mkdirSync(dirname(join(to, name)), { recursive: true });
    writeFileSync(join(to, `${name}.z`), packed);
    byteCount += packed.byteLength;
  };
  pack("manifest.json", manifestBytes);
  // the driver is part of a phone's app, and a desktop's tools are of no use there
  const entries = [manifest.wasmTool, ...manifest.packages];
  for (const { file, sha256, size } of entries) {
    const bytes = readFileSync(join(from, file));
    if (bytes.byteLength !== size || createHash("sha256").update(bytes).digest("hex") !== sha256) {
      throw new Error(`${file} isn't the file that the toolchain's list names`);
    }
    pack(file, bytes);
  }
  // it goes along with every copy
  cpSync(join(from, "LICENSE"), join(to, "LICENSE"));
  return { fileCount: entries.length + 1, byteCount };
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [from, to] = process.argv.slice(2);
  if (!from || !to) {
    console.error("usage: node goapp/pack.mjs <toolchain folder> <the app's goapp folder>");
    process.exit(2);
  }
  const { fileCount, byteCount } = packToolchain(resolve(from), resolve(to));
  console.log(`${fileCount} files, ${(byteCount / 1e6).toFixed(1)} MB: ${resolve(to)}`);
}
