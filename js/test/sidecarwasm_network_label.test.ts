// ur.io's page Worker knows the names its network's mail is spelled under (sidecar DESIGN.md §12.5): cmd/sidecarwasm's Go
// test, run as wasm in Node with a fake api that answers the label and a dns block that answers no page.
import {test} from "node:test";
import assert from "node:assert/strict";
import {runSidecarWasmGoTests} from "./sidecarwasm_go_tests.ts";

const names = ["TestPageKnowsItsNetworksMailDomain"];

test("on the sidecar_page leg an enrolled page knows its network's mail domain", {timeout: 900000}, () => {
  const {status, output, passed} = runSidecarWasmGoTests(names, [], "sidecar_page");
  for (const [name, ok] of passed) {
    assert.ok(ok, `${name} did not pass on the sidecar_page leg:\n${output}`);
  }
  assert.equal(status, 0, output);
});
