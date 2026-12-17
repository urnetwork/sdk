import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// The quiet time of the out of data notice replays
// test/insufficient_balance_notice_vectors.json, the vectors
// sdk/insufficient_balance_notice_test.go replays against the Go twin, so the
// two cannot drift apart.

registerTsResolve();
const { INSUFFICIENT_BALANCE_NOTICE_QUIET_TIME_MS, insufficientBalanceNoticeAlerts } = await import(
  "../src/client.ts"
);
const root = await import("../src/index.ts");

const vectors = JSON.parse(
  readFileSync(new URL("./insufficient_balance_notice_vectors.json", import.meta.url), "utf8"),
);

test("the quiet time is the Go sdk's", () => {
  assert.equal(INSUFFICIENT_BALANCE_NOTICE_QUIET_TIME_MS, 10 * 60 * 1000);
  assert.equal(INSUFFICIENT_BALANCE_NOTICE_QUIET_TIME_MS, vectors.quiet_time_ms);
});

test("insufficient balance notice quiet time vectors", () => {
  assert.ok(vectors.vectors.length > 0);
  for (const vector of vectors.vectors) {
    assert.equal(
      insufficientBalanceNoticeAlerts(vector.remove_time, vector.now),
      vector.alerts,
      vector.name,
    );
  }
});

// A non-positive quiet time turns it off.
test("insufficient balance notice quiet time off", () => {
  assert.equal(insufficientBalanceNoticeAlerts(1796385600000, 1796385600000, 0), true);
});

// A service worker imports it from the client entry; the package root has it too.
test("the package root exports the quiet time", () => {
  assert.equal(root.insufficientBalanceNoticeAlerts, insufficientBalanceNoticeAlerts);
});
