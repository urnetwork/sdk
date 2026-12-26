import { after, before, test } from "node:test";
import assert from "node:assert/strict";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// The release uploads build/URnetworkSdkJs.zip and npm publishes wasm/, so a
// build recipe that fails must stop there: nothing stale or partial may be left
// standing as this build's output. These run the real Makefile on a private
// copy, with a fake go/zip except for the explicit real-compiler regression below.
const jsDir = fileURLToPath(new URL("..", import.meta.url));
let root = "";

before(() => { root = mkdtempSync(join(tmpdir(), "urnetwork-js-build-recipes-")); });
after(() => { if (root) rmSync(root, { recursive: true, force: true }); });

function fixture(compile: "fails" | "succeeds", files: Record<string, string>) {
  const dir = mkdtempSync(join(root, "case-"));
  copyFileSync(join(jsDir, "Makefile"), join(dir, "Makefile"));
  mkdirSync(join(dir, "goroot/lib/wasm"), { recursive: true });
  writeFileSync(join(dir, "goroot/lib/wasm/wasm_exec.js"), "// toolchain glue\n");
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(dirname(join(dir, path)), { recursive: true });
    writeFileSync(join(dir, path), content);
  }
  const quote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'";
  const build = compile === "fails"
    ? `echo "compile failed" >&2; exit 1`
    : `while [ $# -gt 0 ]; do if [ "$1" = -o ]; then printf 'fresh wasm\\n' > "$2"; exit 0; fi; shift; done; exit 2`;
  // go run ./cmd/packwasm build -o <packed> -unpacked <unpacked> [-inits <kept>] -- <go build's arguments>
  const run = `[ "$2 $3 $4 $6" = "./cmd/packwasm build -o -unpacked" ] || exit 93; ` + (compile === "fails"
    ? `echo "compile failed" >&2; exit 1`
    : `printf 'packed wasm\\n' > "$5"; printf 'unpacked wasm\\n' > "$7"; shift 7; ` +
      `if [ "$1" = -inits ]; then printf '%s\\n' "$2" > run.inits; shift 2; fi; ` +
      `[ "$1" = -- ] || exit 93; shift; printf '%s\\n' "$*" > run.args`);
  mkdirSync(join(dir, "bin"));
  writeFileSync(join(dir, "bin/go"), `#!/bin/sh
case "$1" in
  build) printf '%s|%s|%s\\n' "$GOOS" "$GOARCH" "$CGO_ENABLED" > build.env; ${build} ;;
  run) ${run} ;;
  env) printf '%s\\n' "$CGO_ENABLED" > native.env; echo ${quote(join(dir, "goroot"))} ;;
  version) echo "go version go0.0-fixture js/wasm" ;;
  *) echo "unexpected-go $*" >&2; exit 91 ;;
esac
`, { mode: 0o700 });
  writeFileSync(join(dir, "bin/zip"), "#!/bin/sh\n: > \"$2\"\n", { mode: 0o700 });
  writeFileSync(join(dir, "bin/npm"), "#!/bin/sh\necho unexpected-npm >&2\nexit 92\n", { mode: 0o700 });
  return dir;
}

function make(dir: string, target: string, extraEnv: Record<string, string> = {}) {
  return spawnSync("make", [target], {
    cwd: dir, env: { ...process.env, ...extraEnv, PATH: join(dir, "bin") + ":" + process.env.PATH },
    encoding: "utf8", timeout: 10000,
  });
}

// The pair an earlier build left behind.
const earlierBuild = { "wasm/sdk.wasm": "stale wasm\n", "wasm/wasm_exec.js": "// toolchain glue\n" };
const bundleSources = { "index.js": "// loader\n", "index.html": "<!doctype html>\n" };

test("a failed wasm compile fails build_wasm and leaves no wasm to claim", () => {
  const dir = fixture("fails", earlierBuild);
  const result = make(dir, "build_wasm");
  assert.notEqual(result.status, 0, "build_wasm succeeded although its compile failed");
  assert.match(result.stderr, /compile failed/);
  assert.doesNotMatch(result.stdout, /wasm_exec\.js paired/, "check_wasm vouched for a failed build");
  assert.equal(existsSync(join(dir, "wasm/sdk.wasm")), false, "the earlier build's sdk.wasm is still standing");
  assert.equal(existsSync(join(dir, "wasm/wasm_exec.js")), false, "glue was left without a wasm built beside it");
});

test("build_bundle packages nothing when the wasm compile fails", () => {
  const dir = fixture("fails", { ...earlierBuild, ...bundleSources });
  const result = make(dir, "build_bundle");
  assert.notEqual(result.status, 0, "build_bundle succeeded although the wasm compile failed");
  assert.equal(existsSync(join(dir, "build/URnetworkSdkJs.zip")), false, "a stale wasm was bundled");
});

test("build_bundle zips nothing when a bundle file fails to copy", () => {
  const dir = fixture("succeeds", { "index.js": "// loader\n" });
  const result = make(dir, "build_bundle");
  assert.notEqual(result.status, 0, "build_bundle succeeded although a copy failed");
  assert.match(result.stderr, /index\.html/);
  assert.equal(existsSync(join(dir, "build/URnetworkSdkJs.zip")), false, "a partial bundle was zipped");
});

test("a successful build_bundle packages the freshly built wasm", () => {
  const dir = fixture("succeeds", { ...earlierBuild, ...bundleSources });
  const result = make(dir, "build_bundle");
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /wasm_exec\.js paired with go0\.0-fixture/);
  assert.equal(readFileSync(join(dir, "build/URnetworkSdkJs/sdk.wasm"), "utf8"), "fresh wasm\n");
  assert.ok(existsSync(join(dir, "build/URnetworkSdkJs.zip")));
});

// What a release sums and serves of the page Worker's program is the packed file. The one it comes from stays beside it,
// for the names and lines of its errors.
const wasmFiles = (dir: string) => readdirSync(join(dir, "wasm")).sort();

test("build_sidecar_page_wasm leaves the packed program and the one it comes from", () => {
  const dir = fixture("succeeds", { "wasm/sidecar_page.wasm": "stale wasm\n", "wasm/sidecar.wasm": "the other leg\n" });
  const result = make(dir, "build_sidecar_page_wasm", { WARP_VERSION: "2026.1.2-3" });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(readFileSync(join(dir, "wasm/sidecar_page.wasm"), "utf8"), "packed wasm\n");
  assert.equal(readFileSync(join(dir, "wasm/sidecar_page.unpacked.wasm"), "utf8"), "unpacked wasm\n");
  assert.deepEqual(wasmFiles(dir), ["sidecar.wasm", "sidecar_page.unpacked.wasm", "sidecar_page.wasm", "wasm_exec.js"]);
  assert.equal(readFileSync(join(dir, "run.args"), "utf8"),
    "-tags sidecar_page -trimpath -ldflags -s -w -X github.com/urnetwork/sidecar.Version=2026.1.2-3 ./cmd/sidecarwasm\n");
});

test("a build_sidecar_page_wasm that fails leaves no earlier program", () => {
  const dir = fixture("fails", { "wasm/sidecar_page.wasm": "stale wasm\n", "wasm/sidecar_page.unpacked.wasm": "stale wasm\n" });
  const result = make(dir, "build_sidecar_page_wasm");
  assert.notEqual(result.status, 0, "build_sidecar_page_wasm succeeded although its build failed");
  assert.match(result.stderr, /compile failed/);
  assert.deepEqual(wasmFiles(dir), []);
});

// The programs that ur.io loads beside the page's: the target, the file's name, what go builds, and the module of whose
// init functions only some stay.
const otherPrograms = [
  ["build_sidecar_store_wasm", "sidecar-store", "-tags sidecar_page", "./cmd/sidecarstorewasm", "github.com/urnetwork/sidecar="],
  ["build_sidecar_whole_wasm", "sidecar-whole", "-tags sidecar_page,sidecar_page_whole", "./cmd/sidecarwasm", ""],
  ["build_sidecar_proof_wasm", "sidecar-proof", "-tags smtpproof_part", "github.com/urnetwork/sidecar/smtpproof/cmd/smtpproofworker", ""],
  ["build_sidecar_tuning_wasm", "sidecar-tuning", "-tags sidecar_page", "./cmd/sidecartuningwasm", "github.com/urnetwork/sidecar="],
];

test("each program that ur.io loads beside the page's is packed into a file of its own", () => {
  for (const [target, name, tags, main, inits] of otherPrograms) {
    const dir = fixture("succeeds", { "wasm/sidecar_page.wasm": "the page's\n" });
    const result = make(dir, target, { WARP_VERSION: "2026.1.2-3" });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(wasmFiles(dir), [`${name}.unpacked.wasm`, `${name}.wasm`, "sidecar_page.wasm"]);
    assert.equal(readFileSync(join(dir, `wasm/${name}.wasm`), "utf8"), "packed wasm\n");
    // a release gives the path of a module its version
    assert.equal(readFileSync(join(dir, "run.args"), "utf8").replace(/\/v\d+\//, "/"),
      `${tags} -trimpath -ldflags -s -w -X github.com/urnetwork/sidecar.Version=2026.1.2-3 ${main}\n`);
    const kept = existsSync(join(dir, "run.inits")) ? readFileSync(join(dir, "run.inits"), "utf8") : "";
    assert.equal(kept.slice(0, kept.indexOf("=") + 1), inits);
    assert.notEqual(make(fixture("fails", {}), target).status, 0, `${target} succeeded although its build failed`);
  }
});

test("build_wasm owns cgo only for its wasm compile", () => {
  for (const inherited of ["1", "0", ""]) {
    const dir = fixture("succeeds", earlierBuild);
    const result = make(dir, "build_wasm", { CGO_ENABLED: inherited });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(readFileSync(join(dir, "build.env"), "utf8"), "js|wasm|0\n");
    assert.equal(readFileSync(join(dir, "native.env"), "utf8"), inherited + "\n",
      "the wasm override changed the native toolchain query environment");
  }
});

test("build_wasm compiles real os/user despite inherited native cgo", () => {
  const dir = mkdtempSync(join(root, "real-wasm-"));
  copyFileSync(join(jsDir, "Makefile"), join(dir, "Makefile"));
  writeFileSync(join(dir, "go.mod"), "module fixture.example/wasm\n\ngo 1.26\n");
  writeFileSync(join(dir, "main.go"),
    'package main\n\nimport "os/user"\n\nfunc main() { _, _ = user.Current() }\n');
  // Keep the native caller's cgo enabled. The actual recipe, not a mock go or
  // an osusergo tag, must select the standard library's wasm implementation.
  const result = spawnSync("make", ["build_wasm"], {
    cwd: dir,
    env: {
      ...process.env, CGO_ENABLED: "1", GOFLAGS: "", GOENV: "off",
      GOWORK: "off", GOTOOLCHAIN: "local", GOMAXPROCS: "2",
      GOPROXY: "off", GOSUMDB: "off",
    },
    encoding: "utf8", timeout: 180000,
  });
  assert.equal(result.status, 0, `${result.error || ""}${result.stderr}`);
  assert.deepEqual(readFileSync(join(dir, "wasm/sdk.wasm")).subarray(0, 8),
    Buffer.from([0, 97, 115, 109, 1, 0, 0, 0]), "the real compiler did not produce a wasm module");
  assert.match(result.stdout, /wasm_exec\.js paired with go/);
});
