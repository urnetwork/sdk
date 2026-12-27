// The person's spending limits over the tabs of ur.io (sidecar DESIGN-COMPUTE §16.4): cmd/sidecarwasm's Go tests of the budget
// ledger in the person's database, on the page's leg, as wasm in Node on the fake IndexedDB. That one tab alone opens the
// database is ur.io's worker.js, whose tests hold it (mmm/sidecar.ur.io/test/conditions.test.mjs).
import {test} from "node:test";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

test("a tab killed between a hold and its payment leaves the hold to the next one", {timeout: 600000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests([
    "TestKilledTabKeepsItsHold",
    "TestHoldThatDiedWithItsTabIsNotPaid",
  ], ["sidecar_testhooks"], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass:\n${output}`);
  }
  assert.equal(status, 0, output);
});
