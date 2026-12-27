// ur.io's page Worker reads the browser's TLS group (sidecar §18.8's tls row; owner decision 821's answer 4):
// cmd/sidecarwasm's Go tests of the sidecar_page leg's gate, run as wasm in Node with a fake api whose answers name a
// group or none. The Worker enrolls only once an answer named X25519MLKEM768, its probe carrying nothing of the
// Worker's; another group answers update_browser and a missing one unavailable, with no mint; a later answer naming
// another group stops the network; the client generation and C4's carrier wait for the gate; and behind it the Worker
// fetches the compute policy from its own origin.
import {test} from "node:test";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const names = [
  "TestPageWorkerEnrollsOnceAnAnswerNamedTheGroup",
  "TestPageWorkerAsksForAnUpdateOnAnOlderGroup",
  "TestPageWorkerWaitsWhereNoAnswerNamesTheGroup",
  "TestPageWorkerWaitsToOpenItsKeychain",
  "TestPageWorkerStopsAtALaterOlderGroup",
  "TestPageCarrierAndGenerationWaitForTheGroup",
  "TestPageSidecarIsBehindTheGate",
  "TestPageWithNoConfiguredPlatformIsBehindTheGate",
  "TestPageConnectStrategyChecksTheTlsGroup",
  "TestPageFetchesThePolicyFromItsOwnOrigin",
];

test("on the sidecar_page leg the page Worker signs, seals and opens nothing until an answer named X25519MLKEM768", {timeout: 900000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests(names, [], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass on the sidecar_page leg:\n${output}`);
  }
  assert.equal(status, 0, output);
});
