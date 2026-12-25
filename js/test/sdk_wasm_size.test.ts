// How large sdk.wasm may get: every page of ur.io's app and the browser extension load it whole. On 24 December 2026 five
// files of the sdk had brought the sidecar's core into it, and it went from 81 to 173 MB with every other test green.
// dependency_boundary_test.go's TestTheBrowserProgramLinksNoCore names the core if it comes back; this one finds whatever
// else makes it jump. The limit is what it measured then plus a tenth, as ur.io's page Worker has it (sidecar §18.10), so
// it grows with the sdk for a while and then somebody decides. The test builds its own sdk.wasm with js/Makefile's flags,
// so it never reads a stale wasm/. GO names the go command, go by default.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const goCommand = process.env.GO ?? "go";

const measuredByteCount = 81_052_483;
const maxByteCount = Math.ceil(measuredByteCount * 1.1);

// "" for a size within the limit, else what to say.
function sizeFinding(byteCount: number): string {
  if (byteCount <= maxByteCount) {
    return "";
  }
  return `sdk.wasm is ${byteCount} bytes, over its limit of ${maxByteCount}. ur.io's app and the browser extension load all of it. ` +
    `What it links: GOOS=js GOARCH=wasm go list -deps . in js/`;
}

test("the size rule passes its limit and refuses one byte more, and the size it was made for", () => {
  assert.equal(sizeFinding(measuredByteCount), "");
  assert.equal(sizeFinding(maxByteCount), "");
  assert.match(sizeFinding(maxByteCount + 1), /over its limit/);
  assert.match(sizeFinding(173_309_816), /over its limit/);
});

test("sdk.wasm stays under its size", { timeout: 900000 }, t => {
  // a release's flags: none that strip it, so what is measured here is what is served
  const recipe = readFileSync(join(jsDirectory, "Makefile"), "utf8").split("\nbuild_wasm:\n")[1]?.split("\n\n")[0] ?? "";
  assert.match(recipe, /go build \\\n\t\t-ldflags "-X github\.com\/urnetwork\/sdk\.Version=\$\$\{WARP_VERSION\}" \\\n\t\t-o wasm\/sdk\.wasm \.;/,
    "build_wasm's flags changed: build with the same here, and measure again");

  const directory = mkdtempSync(join(tmpdir(), "sdk-wasm-size-"));
  try {
    const wasmPath = join(directory, "sdk.wasm");
    execFileSync(goCommand, ["build", "-trimpath", "-ldflags", "-X github.com/urnetwork/sdk.Version=0.0.0", "-o", wasmPath, "."], {
      cwd: jsDirectory, env: { ...process.env, GOOS: "js", GOARCH: "wasm", CGO_ENABLED: "0", GOEXPERIMENT: "greenteagc" },
      stdio: ["ignore", "inherit", "inherit"],
    });
    const byteCount = statSync(wasmPath).size;
    t.diagnostic(`sdk.wasm: ${byteCount} bytes, limit ${maxByteCount}`);
    assert.equal(sizeFinding(byteCount), "");
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
});
