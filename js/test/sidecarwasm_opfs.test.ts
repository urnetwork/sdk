// A browser's Community island on its disk (sidecar §18.8's Islands, D-SDK-36): cmd/sidecarwasm's Go tests of the
// storage service's file system over the origin private file system, run as wasm in Node on the fake one. It keeps
// StorageFs's contract, the suite sidecar runs on a disk; a file read while it is replaced or removed goes on for its
// readers; a failed rename leaves both files; a full origin is a full disk; a cleared one never reads as a missing
// name; the storage backend writes, replaces, lists and reopens on it; and a job's scratch file keeps to the disk.
import {test} from "node:test";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const names = [
  "TestOpfsKeepsTheStorageFsContract",
  "TestOpfsOpenFilesOutliveTheirNames",
  "TestOpfsFailedRenameLeavesBothFiles",
  "TestOpfsFullOriginIsAFullDisk",
  "TestOpfsClearedOriginIsNotAMissingName",
  "TestOpfsNeedsTheBrowsersCalls",
  "TestOpfsTellsABrowserThatKeepsNoStore",
  "TestOpfsCarriesTheStorageBackend",
  "TestOpfsCarriesAJobsScratchFile",
];

test("a browser's island keeps its files in the origin private file system", {timeout: 900000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests(names, [], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass on the sidecar_page leg:\n${output}`);
  }
  assert.equal(status, 0, output);
});
