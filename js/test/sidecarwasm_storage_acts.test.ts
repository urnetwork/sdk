// The storage screen's acts in the page Worker (sidecar §18.8's Islands, D-SDK-36): cmd/sidecarwasm's Go tests, run as
// wasm in Node on the fake browser disk and a page at the other end of a MessagePort. An export fills the picked folder,
// or tar parts of a bound size staged one at a time; an import reads either back; an ended export leaves nothing; and
// each act is the admitted device's person's alone. The browser's store counts its record's journal, which its island's
// caps ask of it (sidecar DESIGN-COMPUTE §24.10). A browser that joined another device's store reads that store, and its
// approval gate follows.
import {test} from "node:test";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const names = [
  "TestStorageActsExportIntoAPickedFolder",
  "TestStorageActsReadThePickedFolder",
  "TestStorageActsExportAsPartsAndReadThem",
  "TestStorageActsImportAPickedFolder",
  "TestStorageActsEndedExportLeavesNothing",
  "TestStorageActsEndedAtOnceOpenNoStaging",
  "TestStorageActsExportNothingOnceClosed",
  "TestStorageActsLeaveAnotherExportItsParts",
  "TestPageStorageTellsASlowStoreFromACancel",
  "TestStorageActsAreThePersons",
  "TestStorageActsShowAJoinByItsNumber",
  "TestPageStoresAreAMemberDevicesAlone",
  "TestStorageMovesAreListedAndThePersons",
  "TestIndexedDbCountsTheJournal",
  "TestPageApprovalGateFollowsAJoin",
  "TestWaitingPageTellsOfItsStores",
  "TestPageLetsGoOfARetiredReplica",
];

test("a browser's island exports, imports and joins by its person's acts", {timeout: 900000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests(names, [], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass on the sidecar_page leg:\n${output}`);
  }
  assert.equal(status, 0, output);
});
