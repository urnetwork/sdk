// Builds cmd/sidecarwasm's js/wasm Go tests and runs some of them in Node under sidecarwasm_harness.mjs, which
// installs the fake IndexedDB, returning their output and whether each named test passed. The build is the leg's,
// sidecar_http by default, the extension's Worker's, or sidecar_page, ur.io's page Worker's from M13a (sidecar
// §18.10); tags join it, as sidecar_testhooks does for the index vectors (sidecarwasm_budget.test.ts). GO names the go
// command.
import {execFileSync, spawnSync} from "node:child_process";
import {mkdtempSync, readFileSync, rmSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {fileURLToPath} from "node:url";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const goCommand = process.env.GO ?? "go";

export function runSidecarWasmGoTests(names: string[], tags: string[] = [], leg: "sidecar_http" | "sidecar_page" = "sidecar_http"): {status: number | null, output: string, passed: Map<string, boolean>} {
  return runWasmGoTests(jsDirectory, ["./cmd/sidecarwasm"], names, [leg, ...tags]);
}

// A build of the sdk's Go code: GOOS/GOARCH, and its tags with commas between them.
export type GoBuild = {target: string, tags: string};

// What a computer that runs go test builds.
export const hostBuilds: GoBuild[] = ["darwin/arm64", "linux/amd64", "windows/amd64"].map((target) => ({target, tags: ""}));

// The packages that patterns name in directory on one build, each with its product's files and its test files, in go's own
// judgement.
export function goPackagesOf(directory: string, build: GoBuild, patterns: string[]): Map<string, {product: string[], tests: string[]}> {
  const [goos, goarch] = build.target.split("/");
  const output = execFileSync(goCommand, [
    "list", "-e", "-find", "-tags", build.tags, "-f", '{{.Dir}}|{{join .GoFiles " "}}|{{join .TestGoFiles " "}} {{join .XTestGoFiles " "}}', ...patterns,
  ], {cwd: directory, env: {...process.env, GOOS: goos, GOARCH: goarch, CGO_ENABLED: "0"}, encoding: "utf8"});
  const words = (text: string) => text.split(" ").filter((word) => word !== "");
  return new Map(output.trim().split("\n").map((line) => line.split("|")).map(([path, product, tests]) => [path, {product: words(product), tests: words(tests)}]));
}

// The tests that a test file declares; a TestMain is none.
export function goTestNamesIn(path: string): string[] {
  return [...readFileSync(path, "utf8").matchAll(/^func (Test\w*)\(\w+ \*testing\.T\)/gm)].map((match) => match[1]);
}

// The same for the tests of what, a package or the files of one, as go test takes them in directory. The tests have
// minutes in all.
export function runWasmGoTests(directory: string, what: string[], names: string[], tags: string[], minutes = 10): {status: number | null, output: string, passed: Map<string, boolean>} {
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
      "-test.v", "-test.count=1", `-test.timeout=${minutes}m`, "-test.run", `^(${names.join("|")})$`,
    ], {cwd: jsDirectory, encoding: "utf8", timeout: (minutes + 1) * 60000, maxBuffer: 64 << 20});
    const output = `${run.stdout}${run.stderr}`;
    const passed = new Map(names.map((name) => [name, output.includes(`--- PASS: ${name} `)]));
    return {status: run.status, output, passed};
  } finally {
    rmSync(buildDirectory, {recursive: true, force: true});
  }
}
