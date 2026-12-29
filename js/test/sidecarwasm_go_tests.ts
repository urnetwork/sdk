// Builds cmd/sidecarwasm's js/wasm Go tests and runs some of them in Node under sidecarwasm_harness.mjs, which
// installs the fake IndexedDB, returning their output and whether each named test passed. The build is the leg's,
// sidecar_http by default, the extension's Worker's, or sidecar_page, ur.io's page Worker's from M13a (sidecar
// §18.10); tags join it, as sidecar_testhooks does for the index vectors (sidecarwasm_budget.test.ts). GO names the go
// command.
import {execFileSync, spawnSync} from "node:child_process";
import {mkdtempSync, rmSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {fileURLToPath} from "node:url";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const goCommand = process.env.GO ?? "go";

export function runSidecarWasmGoTests(names: string[], tags: string[] = [], leg: "sidecar_http" | "sidecar_page" = "sidecar_http"): {status: number | null, output: string, passed: Map<string, boolean>} {
  return runWasmGoTests(jsDirectory, ["./cmd/sidecarwasm"], names, [leg, ...tags]);
}

// The same for the tests of what, a package or the files of one, as go test takes them in directory.
export function runWasmGoTests(directory: string, what: string[], names: string[], tags: string[]): {status: number | null, output: string, passed: Map<string, boolean>} {
  const buildDirectory = mkdtempSync(join(tmpdir(), "sidecarwasm-go-tests-"));
  try {
    const wasmPath = join(buildDirectory, "sidecarwasm.test.wasm");
    execFileSync(goCommand, ["test", "-c", "-tags", tags.join(","), "-o", wasmPath, ...what], {
      cwd: directory,
      env: {...process.env, GOOS: "js", GOARCH: "wasm", CGO_ENABLED: "0"},
      stdio: ["ignore", "inherit", "inherit"],
    });
    const goroot = execFileSync(goCommand, ["env", "GOROOT"], {cwd: jsDirectory}).toString().trim();
    // Node 24's V8 runs out of memory and aborts the process while its optimizer compiles the page leg's largest
    // function, the sidecar package's init of about 1 MB, whatever the tests did (Chrome 147's compiles it). The tests
    // read what the program does and not how fast, so the baseline compiler alone runs them.
    const run = spawnSync(process.execPath, [
      "--liftoff-only", join(jsDirectory, "test", "sidecarwasm_harness.mjs"), wasmPath, join(goroot, "lib", "wasm", "wasm_exec.js"),
      "-test.v", "-test.count=1", "-test.run", `^(${names.join("|")})$`,
    ], {cwd: jsDirectory, encoding: "utf8", timeout: 600000});
    const output = `${run.stdout}${run.stderr}`;
    const passed = new Map(names.map((name) => [name, output.includes(`--- PASS: ${name} `)]));
    return {status: run.status, output, passed};
  } finally {
    rmSync(buildDirectory, {recursive: true, force: true});
  }
}
