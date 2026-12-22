import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// subscriptionStateFor replays test/subscription_state_vectors.json, the
// vectors sdk/subscription_state_test.go replays against the Go twin, so the
// apps and ur.io show the same payment failed notice, trial status, Pro-ending
// notice and other-plan notice.

registerTsResolve();
const { subscriptionStateFor, proEndingBannerShows, proEndingNotificationDue, otherPlanNoticeShows } = await import(
  "../src/utils/subscription_state.ts"
);
const utils = await import("../src/utils/index.ts");

const vectors = JSON.parse(readFileSync(new URL("./subscription_state_vectors.json", import.meta.url), "utf8"));

// The vector's want, in the twin's camelCase.
function camel(want: any): any {
  const out: any = { paymentFailed: null, trial: null, trialKnown: want.trial_known, proEnding: null, otherPlan: null };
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
  if (want.pro_ending) {
    const p = want.pro_ending;
    out.proEnding = {
      store: p.store,
      endTimeMillis: p.end_time_millis,
      noticeTimeMillis: p.notice_time_millis,
      crypto: p.crypto,
      notificationAllowed: p.notification_allowed,
    };
  }
  if (want.other_plan) {
    const p = want.other_plan;
    out.otherPlan = {
      id: p.id,
      store: p.store,
      renewalOff: p.renewal_off,
      messageKey: p.message_key,
      cancelUrl: p.cancel_url,
      cancelOnUrIo: p.cancel_on_ur_io,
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
    assert.equal(
      proEndingBannerShows(got.proEnding, vector.crypto_term_notice_on_screen === true, now),
      vector.want.pro_ending_banner_shows,
      `${vector.name}: banner`,
    );
    assert.equal(
      proEndingNotificationDue(got.proEnding, now),
      vector.want.pro_ending_notification_due,
      `${vector.name}: notification`,
    );
    assert.equal(
      otherPlanNoticeShows(got.otherPlan, vector.closed_other_plan_id ?? ""),
      vector.want.other_plan_shows,
      `${vector.name}: other plan shows`,
    );
  }
});

// The other-plan vectors cover both forms and every store's sentence.
test("subscription state vectors cover the other-plan rules", () => {
  const otherPlan = vectors.filter((vector: any) => vector.name.startsWith("other plan: "));
  const keys = new Set(otherPlan.map((vector: any) => vector.want.other_plan?.message_key));
  for (const key of [
    utils.OtherPlanMessageRenewalOff,
    utils.OtherPlanMessageRenewsApple,
    utils.OtherPlanMessageRenewsGoogle,
    utils.OtherPlanMessageRenewsCard,
    utils.OtherPlanMessageRenewsGamma,
  ]) {
    assert.ok(keys.has(key), key);
  }
  assert.ok(otherPlan.some((vector: any) => vector.want.other_plan && !vector.want.other_plan_shows));
});

// The Pro-ending vectors cover every decided rule (the monetize spec, 2026-12-15).
test("subscription state vectors cover the Pro-ending rules", () => {
  const proEnding = vectors.filter((vector: any) => vector.name.startsWith("pro ending: "));
  assert.ok(proEnding.length >= 20);
  assert.ok(proEnding.some((vector: any) => vector.want.pro_ending?.crypto && vector.want.pro_ending_banner_shows));
  assert.ok(proEnding.some((vector: any) => vector.want.pro_ending?.crypto && !vector.want.pro_ending_banner_shows));
  assert.ok(proEnding.some((vector: any) => vector.want.pro_ending_notification_due));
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
  assert.equal(utils.proEndingBannerShows, proEndingBannerShows);
  assert.equal(utils.proEndingNotificationDue, proEndingNotificationDue);
  assert.equal(utils.otherPlanNoticeShows, otherPlanNoticeShows);
  assert.equal(utils.OtherPlanActionCancel, "other_plan_cancel");
  assert.equal(utils.ProEndingTitle, "pro_ending_title");
  assert.equal(utils.ProEndingBody, "pro_ending_body");
});
