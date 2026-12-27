// Builds a program of testdata with the machine's own Go, once for each test process.

import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const built = new Map();

export function buildGo(name, flags = []) {
  if (!built.has(name)) {
    const folder = mkdtempSync(join(tmpdir(), "goapp-"));
    const file = join(folder, "program.wasm");
    try {
      execFileSync("go", ["build", "-trimpath", ...flags, "-o", file, "main.go"], {
        cwd: fileURLToPath(new URL(`../testdata/${name}/`, import.meta.url)),
        env: { ...process.env, GOOS: "wasip1", GOARCH: "wasm", CGO_ENABLED: "0" },
        stdio: ["ignore", "inherit", "inherit"],
      });
      built.set(name, new Uint8Array(readFileSync(file)));
    } finally {
      rmSync(folder, { recursive: true });
    }
  }
  return built.get(name);
}
