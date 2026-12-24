import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { test } from "node:test";
import { gunzipSync } from "node:zlib";

import { packToolchain } from "../pack.mjs";

test("a phone's app gets the compiler, the library and their list, and nothing of a desktop or of ur.io", (t) => {
  const root = mkdtempSync(join(tmpdir(), "goapp-pack-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const [from, to] = [join(root, "from"), join(root, "to")];
  const files = { "go-tool.wasm": "the compiler", "go-build.wasm": "ur.io's driver", "lib/net/http.a": "net/http", "native/linux-amd64/go-tool": "a desktop's", LICENSE: "Go's license" };
  const entry = (file) => ({ file, sha256: createHash("sha256").update(files[file]).digest("hex"), size: files[file].length });
  const manifest = JSON.stringify({ wasmTool: entry("go-tool.wasm"), buildTool: entry("go-build.wasm"), nativeTools: [entry("native/linux-amd64/go-tool")], packages: [entry("lib/net/http.a")] });
  for (const [name, content] of Object.entries({ ...files, "manifest.json": manifest })) {
    mkdirSync(dirname(join(from, name)), { recursive: true });
    writeFileSync(join(from, name), content);
  }
  mkdirSync(to);
  writeFileSync(join(to, "older.z"), "an older toolchain's");
  writeFileSync(join(to, ".gitignore"), "*\n");

  const { fileCount } = packToolchain(from, to);
  assert.equal(fileCount, 3);
  const read = (name) => gunzipSync(readFileSync(join(to, `${name}.z`))).toString();
  assert.deepEqual([read("manifest.json"), read("go-tool.wasm"), read("lib/net/http.a")], [manifest, "the compiler", "net/http"]);
  assert.equal(readFileSync(join(to, "LICENSE"), "utf8"), "Go's license");
  assert.deepEqual([".gitignore", "older.z", "go-build.wasm.z", "native"].filter((name) => existsSync(join(to, name))), [".gitignore"]);

  writeFileSync(join(from, "lib/net/http.a"), "NET/HTTP");
  assert.throws(() => packToolchain(from, to), /lib\/net\/http\.a/);
});
