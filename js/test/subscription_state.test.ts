import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// subscriptionStateFor replays test/subscription_state_vectors.json, the
// vectors sdk/subscription_state_test.go replays against the Go twin, so the
// apps and ur.io show the same payment failed notice and trial status.

registerTsResolve();
const { subscriptionStateFor } = await import("../src/utils/subscription_state.ts");
const utils = await import("../src/utils/index.ts");

const vectors = JSON.parse(readFileSync(new URL("./subscription_state_vectors.json", import.meta.url), "utf8"));

// The vector's want, in the twin's camelCase.
function camel(want: any): any {
  const out: any = { paymentFailed: null, trial: null, trialKnown: want.trial_known };
  if (want.payment_failed) {
    const p = want.payment_failed;
    out.paymentFailed = {
      store: p.store,
      failTimeMillis: p.fail_time_millis,
      firstCharge: p.first_charge,
      messageKey: p.message_key,
      retryUrl: p.retry_url,
      updatePaymentUrl: p.update_payment_url,
      cryptoOffered: p.crypto_offered,
    };
  }
  if (want.trial) {
    const t = want.trial;
    out.trial = {
      store: t.store,
      cadence: t.cadence,
      endTimeMillis: t.end_time_millis,
      renews: t.renews,
      hasPrice: t.has_price,
      priceAmountMicros: t.price_amount_micros,
      priceCurrency: t.price_currency,
      messageKey: t.message_key,
    };
  }
  return out;
}

test("subscription state vectors", () => {
  assert.ok(vectors.length >= 10);
  for (const vector of vectors) {
    const now = Date.parse(vector.now);
    const got = subscriptionStateFor(vector.balance, vector.details, vector.crypto_pay_supported, now);
    assert.deepEqual(got, camel(vector.want), vector.name);
  }
});

// ur.io's sdk objects name the balance's top-level fields in camelCase
// (paymentPastDue, currentSubscription, cryptoAssets): the same answers.
test("subscription state reads camelCase balance fields", () => {
  for (const vector of vectors) {
    if (!vector.balance) continue;
    const balance: any = {};
    for (const [key, value] of Object.entries(vector.balance)) {
      balance[key.replace(/_([a-z])/g, (_: string, letter: string) => letter.toUpperCase())] = value;
    }
    const now = Date.parse(vector.now);
    const got = subscriptionStateFor(balance, vector.details, vector.crypto_pay_supported, now);
    assert.deepEqual(got, camel(vector.want), vector.name);
  }
});

test("subscription state is exported from utils", () => {
  assert.equal(utils.subscriptionStateFor, subscriptionStateFor);
});
