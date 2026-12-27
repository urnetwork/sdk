// sidecar.wasm, the page Worker's main (sidecar §18.10, D-SDK-19), boots in Node and publishes the
// version the build gave sidecar.Version, on each leg it builds for: sidecar_http, which ur.io's page
// Worker serves until M13a and the extension's Worker keeps, and sidecar_page, ur.io's page Worker's
// from M13a with the compute families and the full connect client (owner decision 794), whose Go tests
// of the shell and of its compute part run here too, and the sidecar_http leg's of its taking no part.
// The test builds its own binary with a known version, the way make build_sidecar_wasm and
// build_sidecar_page_wasm do, the page leg's packed with cmd/packwasm, so it never reads a stale wasm/
// and the version it checks is the one it set. GO names the go command, go by default.
//
// Go runs here as the page Worker runs it, with the one environment variable its loader gives
// sidecar.wasm, GODEBUG=gcstoptheworld=1 (mmm's sidecar.ur.io/v1/worker.js, QD-909). A planted
// program, test/testdata/gcloop, shows what that does: a 4 MiB heap of pointers, then 256 MiB
// allocated in 64 KiB blocks by a loop that never blocks, which stays under a bound on linear memory
// with the setting and goes past it without, and stays under it in sidecarwasm_harness.mjs, which
// runs sdk's js/wasm Go tests.
import {test} from "node:test";
import assert from "node:assert/strict";
import {execFileSync, spawnSync} from "node:child_process";
import {mkdtempSync, readFileSync, rmSync, writeFileSync} from "node:fs";
import {createRequire} from "node:module";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {fileURLToPath} from "node:url";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const goCommand = process.env.GO ?? "go";

// What the page Worker's loader sets as go.env before it runs sidecar.wasm.
const workerGoEnv = {GODEBUG: "gcstoptheworld=1"};

// The bound gcloop's linear memory is held to: under the Worker's environment it needs about 12 MB,
// its heap of pointers and a little garbage, and with none over 200 MB, nearly all the garbage it made.
const gcLoopMaxMemoryByteCount = 64 * 1024 * 1024;

// Boots one sidecar.wasm as the page Worker's loader does and prints what its main published, then ends the process:
// main never returns, and the sidecar_page leg's runtime keeps a timer of its own, which would hold a test's event
// loop open after its last test. node boot.mjs <sidecar.wasm> <wasm_exec.js> <go env JSON>.
const bootScript = `import {readFileSync} from "node:fs";
import {createRequire} from "node:module";
const [wasmPath, wasmExecPath, goEnvJson] = process.argv.slice(2);
createRequire(import.meta.url)(wasmExecPath);
const runtime = new globalThis.Go();
runtime.env = JSON.parse(goEnvJson);
const {instance} = await WebAssembly.instantiate(readFileSync(wasmPath), runtime.importObject);
// run returns once main first blocks, which is after it set its global; main never returns
runtime.run(instance);
const published = globalThis.urnetworkSidecar;
console.log(JSON.stringify({published: typeof published, version: published?.version, exited: runtime.exited}));
process.exit(0);
`;

// Builds the main for leg with version, boots it in a Node of its own as the page Worker's loader does, and checks what
// it published.
const bootsAndPublishes = (leg: string, version: string, linkerFlags: string[]) => {
  const directory = mkdtempSync(join(tmpdir(), `sidecarwasm-boot-${leg}-`));
  try {
    const wasmPath = join(directory, "sidecar.wasm");
    const buildArguments = [
      "-tags", leg, "-trimpath",
      "-ldflags", [...linkerFlags, `-X github.com/urnetwork/sidecar.Version=${version}`].join(" "), "./cmd/sidecarwasm",
    ];
    // packwasm chooses the program's platform itself
    if (leg === "sidecar_page") {
      execFileSync(goCommand, ["run", "./cmd/packwasm", "build", "-o", wasmPath, "--", ...buildArguments], {cwd: jsDirectory, stdio: ["ignore", "inherit", "inherit"]});
    } else {
      execFileSync(goCommand, ["build", "-o", wasmPath, ...buildArguments],
        {cwd: jsDirectory, env: {...process.env, GOOS: "js", GOARCH: "wasm", CGO_ENABLED: "0"}, stdio: ["ignore", "inherit", "inherit"]});
    }

    const goroot = execFileSync(goCommand, ["env", "GOROOT"], {cwd: jsDirectory}).toString().trim();
    const scriptPath = join(directory, "boot.mjs");
    writeFileSync(scriptPath, bootScript);
    // Node 24's V8 aborts while its optimizer compiles the page leg's largest function (sidecarwasm_go_tests.ts), and
    // what main publishes does not depend on it, so the baseline compiler alone runs the boot
    const run = spawnSync(process.execPath, ["--liftoff-only", scriptPath, wasmPath, join(goroot, "lib", "wasm", "wasm_exec.js"), JSON.stringify(workerGoEnv)], {
      cwd: jsDirectory,
      encoding: "utf8",
      timeout: 120000,
    });
    assert.equal(run.status, 0, `${run.stdout}${run.stderr}`);
    const booted = JSON.parse(run.stdout.trim().split("\n").at(-1) ?? "{}");
    assert.equal(booted.published, "object");
    assert.equal(booted.version, version);
    assert.equal(booted.exited, false);
  } finally {
    rmSync(directory, {recursive: true, force: true});
  }
};

test("sidecar.wasm boots in Node and publishes sidecar.Version", {timeout: 600000}, () => {
  bootsAndPublishes("sidecar_http", "2026.11.8-boot", []);
});

// The page leg's main, stripped and packed as make build_sidecar_page_wasm and sidecar's make size build it.
test("on the sidecar_page leg sidecar.wasm boots in Node and publishes sidecar.Version", {timeout: 600000}, () => {
  bootsAndPublishes("sidecar_page", "2026.11.30-page-boot", ["-s", "-w"]);
});

// The page leg's shell, enrollment and pass cost as on the sidecar_http leg, and its compute part: registered, started
// with the network, holding the Sidecar's Harness, closed before the Sidecar, and failing closed where a part does not
// start; its connect part: the browser's WebSocket under the network's connections, the network's own token sent first,
// and an overlay link one device's alone; its network's label, read by a member's own device alone; and the sidecar_http
// leg taking no part.
test("the page Worker's Go tests pass on the sidecar_page leg, and the sidecar_http leg takes no part", {timeout: 900000}, () => {
  const pageNames = [
    "TestPageHeapStaysWithinItsBudget",
    "TestPageFetchHoldsAPieceOfALargeBody",
    "TestPageFetchEndsEarly",
    "TestPageFetchKeepsToItsAddress",
    "TestPageWorkerBeforeOpen",
    "TestPageWorkerOpensUnenrolled",
    "TestBrowserBindsMarkedClientAndWaitsForAdmission",
    "TestPageWorkerSettingsCarryTheWasmPassCost",
    "TestPageLegRegistersItsComputePart",
    "TestPageLegWorkerOpensWithItsCompute",
    "TestPagePartsFailClosed",
    "TestPagePartsOutliveAPanic",
    "TestPagePartsOutliveAPanicInTheirWork",
    "TestPageLegRegistersItsConnectPart",
    "TestPageLegWorkerOpensWithItsConnect",
    "TestPageConnectOpensTheBrowsersSocket",
    "TestPageOverlayLinkIsOneDevices",
    "TestPageConnectOutlivesAnOpeningThatPanicked",
    "TestPageTrustsPublicAuthorities",
    "TestPageApprovalGateWaitsForAdmission",
    "TestPageNetworkLabelIsReadByTheMembersDevice",
    "TestPageNamesReposByTheNetworksLabel",
  ];
  const page = runSidecarWasmGoTests(pageNames, [], "sidecar_page");
  for (const [name, ok] of page.passed) {
    assert.ok(ok, `${name} did not pass on the sidecar_page leg:\n${page.output}`);
  }
  assert.equal(page.status, 0, page.output);
  const http = runSidecarWasmGoTests(["TestHttpLegTakesNoParts"]);
  assert.ok(http.passed.get("TestHttpLegTakesNoParts"), http.output);
  assert.equal(http.status, 0, http.output);
});

test("under the page Worker's environment each GC cycle ends before a planted allocation loop goes on", {timeout: 600000}, async () => {
  const directory = mkdtempSync(join(tmpdir(), "sidecarwasm-gcloop-"));
  try {
    const wasmPath = join(directory, "gcloop.wasm");
    execFileSync(goCommand, ["build", "-trimpath", "-o", wasmPath, "./test/testdata/gcloop"], {
      cwd: jsDirectory,
      env: {...process.env, GOOS: "js", GOARCH: "wasm", CGO_ENABLED: "0"},
      stdio: ["ignore", "inherit", "inherit"],
    });
    const goroot = execFileSync(goCommand, ["env", "GOROOT"], {cwd: jsDirectory}).toString().trim();
    const wasmExecPath = join(goroot, "lib", "wasm", "wasm_exec.js");
    createRequire(import.meta.url)(wasmExecPath);
    const wasm = readFileSync(wasmPath);

    // Runs gcloop to its end with env as its environment, answering what its linear memory grew to,
    // which a program never gives back.
    const memoryByteCount = async (env: Record<string, string>): Promise<number> => {
      const runtime = new (globalThis as any).Go();
      runtime.env = env;
      let exitCode: number | null = null;
      runtime.exit = (code: number) => {
        exitCode = code;
      };
      const {instance} = await WebAssembly.instantiate(wasm, runtime.importObject);
      await runtime.run(instance);
      assert.equal(exitCode, 0, `gcloop under ${JSON.stringify(env)} exited ${exitCode}`);
      return (instance.exports.mem as WebAssembly.Memory).buffer.byteLength;
    };

    const workerByteCount = await memoryByteCount({...workerGoEnv});
    assert.ok(workerByteCount < gcLoopMaxMemoryByteCount, `under the Worker's environment gcloop grew wasm memory to ${workerByteCount} bytes: a cycle let it run on with its garbage`);
    // with no environment the loop runs ahead of every cycle, and each block a cycle saw allocated is marked live
    const emptyByteCount = await memoryByteCount({});
    assert.ok(gcLoopMaxMemoryByteCount < emptyByteCount, `with no environment gcloop grew wasm memory to only ${emptyByteCount} bytes, so this no longer shows what the setting does`);

    // the harness sdk's js/wasm Go tests run in gives them the Worker's environment too
    const run = spawnSync(process.execPath, [join(jsDirectory, "test", "sidecarwasm_harness.mjs"), wasmPath, wasmExecPath], {
      cwd: jsDirectory,
      encoding: "utf8",
      timeout: 600000,
    });
    const output = `${run.stdout}${run.stderr}`;
    assert.equal(run.status, 0, output);
    const reported = /sidecarwasm harness: wasm memory ([0-9]+) bytes/.exec(output);
    assert.notEqual(reported, null, `no memory report in\n${output}`);
    const harnessByteCount = Number(reported![1]);
    assert.ok(harnessByteCount < gcLoopMaxMemoryByteCount, `under sidecarwasm_harness.mjs gcloop grew wasm memory to ${harnessByteCount} bytes: the harness no longer runs Go as the Worker does`);
  } finally {
    rmSync(directory, {recursive: true, force: true});
  }
});
