import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// The paywall impression and the purchase attempt replay
// test/paywall_purchase_vectors.json, the vectors
// sdk/purchase_attempt_test.go replays against the Go twin, so the two cannot
// drift apart. A vector marked skip_js is a Play purchase token's hash, which
// the web never makes (src/utils/purchase_attempt.ts).

registerTsResolve();
const {
  EVENT_PAYWALL_SHOWN,
  PAYWALL_ENTRY_POINTS,
  PAYWALL_FEATURES,
  PAYWALL_ENTRY_POINT_FEATURE_GATE,
  PAYWALL_FEATURE_CLIENT_LIMIT,
  newPaywallShownEvent,
} = await import("../src/utils/paywall_events.ts");
const {
  PURCHASE_ERROR_CLASS_ABANDONED,
  PurchaseAttempt,
  newPurchaseAttempt,
  newPurchaseId,
  purchaseIdFrom,
  purchaseReportStoreId,
  purchaseStoreRef,
  restorePurchaseAttempt,
} = await import("../src/utils/purchase_attempt.ts");
const utils = await import("../src/utils/index.ts");

const vectors = JSON.parse(readFileSync(new URL("./paywall_purchase_vectors.json", import.meta.url), "utf8"));

test("paywall sets are the vectors'", () => {
  assert.deepEqual([...PAYWALL_ENTRY_POINTS], vectors.entry_points);
  assert.deepEqual([...PAYWALL_FEATURES], vectors.features);
  assert.equal(EVENT_PAYWALL_SHOWN, "paywall.shown");
  assert.equal(PURCHASE_ERROR_CLASS_ABANDONED, "abandoned");
  // the package root exports the twins
  assert.equal(utils.newPaywallShownEvent, newPaywallShownEvent);
  assert.equal(utils.newPurchaseAttempt, newPurchaseAttempt);
  assert.equal(utils.restorePurchaseAttempt, restorePurchaseAttempt);
});

test("paywall.shown replays the vectors", () => {
  for (const vector of vectors.paywall_shown) {
    const event = newPaywallShownEvent(vector.entry_point, vector.feature, vector.offer);
    assert.equal(event.name, EVENT_PAYWALL_SHOWN, vector.name);
    assert.deepEqual(event.props, vector.props, vector.name);
  }
  assert.deepEqual(newPaywallShownEvent(PAYWALL_ENTRY_POINT_FEATURE_GATE, PAYWALL_FEATURE_CLIENT_LIMIT, true).props, {
    entry_point: "feature_gate",
    feature: "client_limit",
    offer: true,
  });
});

test("purchase ids replay the vectors", () => {
  for (const vector of vectors.purchase_ids) {
    const randomBytes = Uint8Array.from(vector.random_hex.match(/../g).map((pair: string) => parseInt(pair, 16)));
    assert.equal(purchaseIdFrom(randomBytes), vector.purchase_id);
  }
  assert.match(newPurchaseId(), /^p_[0-9a-f]{16}$/);
});

test("store references replay the vectors", () => {
  for (const vector of vectors.store_refs) {
    if (vector.skip_js) {
      // the web never hashes a Play token: always left out
      assert.equal(purchaseStoreRef(vector.store, vector.store_id), "", vector.name);
      continue;
    }
    assert.equal(purchaseStoreRef(vector.store, vector.store_id), vector.store_ref, vector.name);
  }
});

test("a card purchase's store id replays the vectors", () => {
  assert.ok(vectors.report_store_ids.length > 0);
  for (const vector of vectors.report_store_ids) {
    assert.equal(purchaseReportStoreId(vector.answer, vector.reported_id), vector.store_id, vector.name);
  }
});

test("purchase attempts replay the vectors", () => {
  for (const vector of vectors.attempts) {
    const attempt = new PurchaseAttempt(vector.purchase_id, vector.store, vector.product, vector.plan, vector.trial, vector.price, vector.currency);
    assert.equal(attempt.getPurchaseId(), vector.purchase_id, vector.name);
    vector.steps.forEach((step: any, i: number) => {
      let event = null;
      switch (step.op) {
        case "start": event = attempt.start(); break;
        case "complete": event = attempt.complete(step.store_id); break;
        case "cancel": event = attempt.cancel(); break;
        case "fail": event = attempt.fail(step.error_class, step.store_id); break;
        case "abandon": event = attempt.abandon(); break;
        case "set_terms": attempt.setTerms(step.trial, step.price, step.currency); break;
        default: assert.fail(`${vector.name} step ${i}: unknown op ${step.op}`);
      }
      const label = `${vector.name} step ${i} (${step.op})`;
      if (step.event === "") {
        assert.equal(event, null, label);
        return;
      }
      assert.ok(event, label);
      assert.equal(event.name, step.event, label);
      // a Play token is never hashed on the web
      const want = { ...step.props };
      if (vector.store === "play") delete want.store_ref;
      assert.deepEqual(event.props, want, label);
    });
  }
});

// The page saves an open card attempt before it leaves for Stripe; the page
// Stripe returns to restores it and ends it once.
test("a saved attempt ends once on the page that restores it", () => {
  const attempt = new PurchaseAttempt("p_0123456789abcdef", "stripe", "pro_yearly", "yearly", true, 39.99, "USD");
  assert.equal(attempt.isOpen(), false);
  assert.ok(attempt.start());
  assert.equal(attempt.isOpen(), true);
  const saved = JSON.parse(JSON.stringify(attempt));

  const restored = restorePurchaseAttempt(saved);
  assert.ok(restored);
  assert.equal(restored.isOpen(), true);
  assert.equal(restored.start(), null);
  const completed = restored.complete("cs_test_a1B2c3D4_secret_q9W8e7R6");
  assert.deepEqual(completed, {
    name: "purchase.completed",
    props: { store: "stripe", product: "pro_yearly", plan: "yearly", trial: true, price: 39.99, currency: "USD", purchase_id: "p_0123456789abcdef", store_ref: "cs_test_a1B2c3D4" },
  });
  assert.equal(restored.isOpen(), false);

  // saved again after the end: a reload of the return page ends nothing
  const again = restorePurchaseAttempt(JSON.parse(JSON.stringify(restored)));
  assert.ok(again);
  assert.equal(again.complete("cs_test_a1B2c3D4"), null);
  assert.equal(again.cancel(), null);

  // what is not a saved attempt restores as none
  for (const value of [null, undefined, "p_0123456789abcdef", {}, { purchase_id: "p_xyz" }, { purchase_id: "p_0123456789ABCDEF" }]) {
    assert.equal(restorePurchaseAttempt(value), null);
  }
});
