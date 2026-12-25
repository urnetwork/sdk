// The page Worker's disk for a Community island (sidecar §18.8's Islands row, D-SDK-36): cmd/sidecarwasm's Go tests of
// store_opfs.go, run as wasm in Node on the fake private file system. The disk passes the suite this system's disk
// passes and carries evs's local backend, a store opens again as it was left, two people in one browser have a store
// each, a full quota, a cleared origin and a store another Worker has are errors and never an empty store, and a
// Worker that ends anywhere in a write leaves the old object or the new one.
// The store itself runs in a program of its own (leg_page_store_js.go): the streams between the two programs carry bytes
// whole, wait for their reader and end with the program.
import {test} from "node:test";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const names = [
  "TestOpfsConformsAsADisk",
  "TestOpfsHoldsTheLocalBackend",
  "TestOpfsStoreOpensAgain",
  "TestOpfsKeepsPeopleApart",
  "TestOpfsRemovesAStore",
  "TestOpfsListsWhatOtherPeopleLeft",
  "TestRemoveRefusesStorageThatMayNotGo",
  "TestRemoveTakesOwnStorageWithTheKeys",
  "TestRemoveSeesAStoreItCannotOpen",
  "TestRemoveWaitsForTheWorkerThatEnded",
  "TestRemoveIsFinishedByTheNextStart",
  "TestOpfsUnsupported",
  "TestOpfsDoesNotCallAFailureEmpty",
  "TestOpfsHeldByAnotherWorker",
  "TestOpfsQuotaSpent",
  "TestOpfsClearedWhileOpen",
  "TestOpfsClearsWhatAnEndedWorkerHadOpen",
  "TestOpfsWorkerEndsAnywhereInAWrite",
  "TestPageStorageExportParts",
  "TestPageStorageExportEnds",
  "TestPageStorageExportQuotaSpent",
  "TestPageStorageExportCall",
  "TestPageStorageImportReadsTheParts",
  "TestPageStorageImportReadsAPickedFolder",
  "TestPageStorageImportRefusesOtherFiles",
  "TestProgramStreamCarriesBothWays",
  "TestProgramStreamWaitsForItsReader",
  "TestProgramStreamEndsWithItsProgram",
  "TestPageProgramStartNamesWhyItFailed",
];

test("the island's disk passes its Go tests in Node", {timeout: 900000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests(names, [], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass:\n${output}`);
  }
  assert.equal(status, 0, output);
});
