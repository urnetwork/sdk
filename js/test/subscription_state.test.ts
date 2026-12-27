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
  const out: any = {
    paymentFailed: null,
    trial: null,
    trialKnown: want.trial_known,
    proEnding: null,
    otherPlan: null,
    guestSignIn: want.guest_sign_in ?? "",
  };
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
    const closedOtherPlanId = vector.closed_other_plan_id ?? "";
    const got = subscriptionStateFor(vector.balance, vector.details, vector.crypto_pay_supported, now, closedOtherPlanId);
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
      otherPlanNoticeShows(got.otherPlan, closedOtherPlanId),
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
    utils.OtherPlanCardMessageRenewalOff,
    utils.OtherPlanCardMessageRenewsApple,
    utils.OtherPlanCardMessageRenewsGoogle,
    utils.OtherPlanCardMessageRenewsGamma,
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
    const got = subscriptionStateFor(
      balance,
      vector.details,
      vector.crypto_pay_supported,
      now,
      vector.closed_other_plan_id ?? "",
    );
    assert.deepEqual(got, camel(vector.want), vector.name);
  }
});

// When a guest is asked to add a sign-in: test/guest_sign_in_vectors.json, the
// Go twin's too (sdk/subscription_state_guest_test.go).
test("guest sign-in vectors", () => {
  const guests = JSON.parse(readFileSync(new URL("./guest_sign_in_vectors.json", import.meta.url), "utf8"));
  assert.ok(guests.length >= 8);
  for (const vector of guests) {
    assert.equal(utils.guestSignInFor(vector.balance), vector.want, vector.name);
  }
});

// The request opens on the code of an address added without it, as Go's
// GuestSignInCodeUserAuth (TestGuestSignInCodeUserAuth has the same cases).
test("the guest sign-in's code step", () => {
  const user = (...addresses: string[]) => ({ user_auths: addresses.map((address) => ({ user_auth: address, auth_type: "email" })) });
  const added = { paid_without_sign_in: true };
  assert.equal(utils.guestSignInCodeUserAuth(added, user("a@example.com")), "a@example.com");
  assert.equal(utils.guestSignInCodeUserAuth(added, user("", "a@example.com", "b@example.com")), "a@example.com");
  assert.equal(utils.guestSignInCodeUserAuth({ ...added, guest: true }, user("a@example.com")), "");
  assert.equal(utils.guestSignInCodeUserAuth({}, user("a@example.com")), "");
  for (const none of [user(), {}, null]) {
    assert.equal(utils.guestSignInCodeUserAuth(added, none), "");
  }
  assert.equal(utils.guestSignInCodeUserAuth(null, user("a@example.com")), "");
});

// The line under the button that buys a plan: test/buy_pro_plan_note_vectors.json,
// replayed by the Go rule too. The page is no app store's build.
test("the line under a plan's button matches the shared vectors", () => {
  const vectors = JSON.parse(readFileSync(new URL("./buy_pro_plan_note_vectors.json", import.meta.url), "utf8"));
  let replayed = 0;
  for (const vector of vectors) {
    if (vector.app_store !== "") continue;
    replayed += 1;
    assert.equal(
      utils.buyProPlanNoteFor(vector.balance, vector.yearly, vector.card, Date.parse(vector.now)),
      vector.want,
      vector.name,
    );
  }
  assert.ok(replayed >= 7);
});

// The button that sells Pro beside the plan: test/buy_pro_offer_vectors.json,
// the Go twin's too (sdk/subscription_state_buy_pro_test.go). A page is sold in
// no app store, so it skips those builds' vectors.
test("buy pro offer vectors", () => {
  const offers = JSON.parse(readFileSync(new URL("./buy_pro_offer_vectors.json", import.meta.url), "utf8"));
  const pages = offers.filter((vector: any) => vector.app_store === "");
  assert.ok(pages.length >= 25);
  for (const vector of pages) {
    const got = utils.buyProOfferFor(vector.shown_plan, vector.balance, vector.details, Date.parse(vector.now));
    const want = vector.want && {
      kind: vector.want.kind,
      labelKey: vector.want.label_key,
      noteKey: vector.want.note_key,
      cryptoOnly: vector.want.crypto_only,
    };
    assert.deepEqual(got, want, vector.name);
  }
});

// A Team's own plan takes the place of Pro, whatever plan the page shows.
test("a team is offered no pro", () => {
  const now = Date.parse("2026-12-23T00:00:00Z");
  for (const shownPlan of ["free", "unknown", "pro"]) {
    const balance = { store_overlap_added: true };
    assert.equal(utils.canBuyPro(balance), true);
    assert.notEqual(utils.buyProOfferFor(shownPlan, balance, null, now), null, shownPlan);
    assert.equal(utils.canBuyPro({ ...balance, team: true }), false);
    assert.equal(utils.buyProOfferFor(shownPlan, { ...balance, team: true }, null, now), null, shownPlan);
  }
  assert.equal(utils.canBuyPro(null), true);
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
