// How large sidecar-proof.wasm may get, packed as it is served. ur.io's page loads it when the person first sends a mail to
// an address outside URnetwork, and they wait for it (sidecar's smtpproof/cmd/smtpproofworker). The page program, which every
// page loads, links the part that talks to it and no proof system. The limit is what the program measured when it became one
// of its own (3,837,930 bytes) with nine percent to grow. The test builds its own with js/Makefile's flags, so it never reads
// a stale wasm/. GO names the go command, go by default.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const jsDirectory = fileURLToPath(new URL("..", import.meta.url));
const goCommand = process.env.GO ?? "go";

const measuredByteCount = 3_837_930;
const maxByteCount = 4_200_000;

// "" for a size within the limit, else what to say.
function sizeFinding(byteCount: number): string {
  if (byteCount <= maxByteCount) {
    return "";
  }
  return `sidecar-proof.wasm is ${byteCount} bytes packed, over its limit of ${maxByteCount}. Who mails somebody outside URnetwork on ` +
    `ur.io waits for it. What it links: GOOS=js GOARCH=wasm go list -deps -tags smtpproof_part github.com/urnetwork/sidecar/smtpproof/cmd/smtpproofworker`;
}

test("the size rule passes its limit and refuses one byte more, and the size it was made for", () => {
  assert.equal(sizeFinding(measuredByteCount), "");
  assert.equal(sizeFinding(maxByteCount), "");
  assert.match(sizeFinding(maxByteCount + 1), /over its limit/);
});

test("sidecar-proof.wasm stays under its size", { timeout: 900000 }, t => {
  // a release's program and flags, so what is measured here is what is served
  const recipe = readFileSync(join(jsDirectory, "Makefile"), "utf8");
  assert.ok(recipe.includes("build_sidecar_proof_wasm: PROGRAM_TAGS := smtpproof_part\n") &&
    recipe.includes('build_sidecar_proof_wasm: PROGRAM_MAIN := "github.com/urnetwork/sidecar/smtpproof/cmd/smtpproofworker"\n') &&
    recipe.includes('-- \\\n\t\t-tags $(PROGRAM_TAGS) -trimpath \\\n\t\t-ldflags "-s -w -X github.com/urnetwork/sidecar.Version=$${WARP_VERSION}" $(PROGRAM_MAIN)'),
    "build_sidecar_proof_wasm's flags changed: build with the same here, and measure again");

  const directory = mkdtempSync(join(tmpdir(), "sidecar-proof-wasm-size-"));
  try {
    const wasmPath = join(directory, "sidecar-proof.wasm");
    execFileSync(goCommand, ["run", "./cmd/packwasm", "build", "-o", wasmPath, "--", "-tags", "smtpproof_part", "-trimpath",
      "-ldflags", "-s -w -X github.com/urnetwork/sidecar.Version=0.0.0", "github.com/urnetwork/sidecar/smtpproof/cmd/smtpproofworker"], {
      cwd: jsDirectory, env: { ...process.env, CGO_ENABLED: "0" }, stdio: ["ignore", "inherit", "inherit"],
    });
    const byteCount = statSync(wasmPath).size;
    t.diagnostic(`sidecar-proof.wasm, packed: ${byteCount} bytes, limit ${maxByteCount}`);
    assert.equal(sizeFinding(byteCount), "");
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
});
