// How large sidecar-tuning.wasm may get, packed as it is served. ur.io's page loads it when the person opens the tuning of a
// model, and they wait for it (cmd/sidecartuningwasm). The page program, which every page loads, links the part that talks to
// it and none of the search. The limit is what the program measured when it was new (19,992,994 bytes) with nine percent to
// grow. The test builds its own with js/Makefile's flags, so it never reads a stale wasm/. GO names the go command, go by
// default.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const goCommand = process.env.GO ?? "go";

const measuredByteCount = 19_992_994;
const maxByteCount = 21_800_000;
// what the core's root registers as it starts is left out: this program needs none of it
const inits = "github.com/urnetwork/sidecar=!*";

// "" for a size within the limit, else what to say.
function sizeFinding(byteCount: number): string {
  if (byteCount <= maxByteCount) {
    return "";
  }
  return `sidecar-tuning.wasm is ${byteCount} bytes packed, over its limit of ${maxByteCount}. Who opens the tuning of a model on ` +
    `ur.io waits for it. What it links: GOOS=js GOARCH=wasm go list -deps -tags sidecar_page ./cmd/sidecartuningwasm`;
}

test("the size rule passes its limit and refuses one byte more, and the size it was made for", () => {
  assert.equal(sizeFinding(measuredByteCount), "");
  assert.equal(sizeFinding(maxByteCount), "");
  assert.match(sizeFinding(maxByteCount + 1), /over its limit/);
});

test("sidecar-tuning.wasm stays under its size", { timeout: 900000 }, t => {
  // a release's program and flags, so what is measured here is what is served
  const recipe = readFileSync(join(jsDirectory, "Makefile"), "utf8");
  assert.ok(recipe.includes("build_sidecar_tuning_wasm: PROGRAM_TAGS := sidecar_page\n") &&
    recipe.includes(`build_sidecar_tuning_wasm: PROGRAM_FLAGS := -inits '${inits}'\n`) &&
    recipe.includes("build_sidecar_tuning_wasm: PROGRAM_MAIN := ./cmd/sidecartuningwasm\n") &&
    recipe.includes('$(PROGRAM_FLAGS) -- \\\n\t\t-tags $(PROGRAM_TAGS) -trimpath \\\n\t\t-ldflags "-s -w -X github.com/urnetwork/sidecar.Version=$${WARP_VERSION}" $(PROGRAM_MAIN)'),
    "build_sidecar_tuning_wasm's flags changed: build with the same here, and measure again");

  const directory = mkdtempSync(join(tmpdir(), "sidecar-tuning-wasm-size-"));
  try {
    const wasmPath = join(directory, "sidecar-tuning.wasm");
    execFileSync(goCommand, ["run", "./cmd/packwasm", "build", "-o", wasmPath, "-inits", inits, "--", "-tags", "sidecar_page", "-trimpath",
      "-ldflags", "-s -w -X github.com/urnetwork/sidecar.Version=0.0.0", "./cmd/sidecartuningwasm"], {
      cwd: jsDirectory, env: { ...process.env, CGO_ENABLED: "0" }, stdio: ["ignore", "inherit", "inherit"],
    });
    const byteCount = statSync(wasmPath).size;
    t.diagnostic(`sidecar-tuning.wasm, packed: ${byteCount} bytes, limit ${maxByteCount}`);
    assert.equal(sizeFinding(byteCount), "");
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
});
