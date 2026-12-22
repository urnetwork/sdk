import { test } from "node:test";
import assert from "node:assert/strict";
import { registerTsResolve } from "./ts-resolve.ts";

// The Pro step between a sign-in and Connect. The rules that matter most: a plan
// that was not read keeps nobody from Connect; while a payment can still arrive,
// the step does not offer to make it a second time by itself; and nobody is kept
// from paying.

registerTsResolve();
const pro = await import("../src/utils/pro_step.ts");
const client = await import("../src/client.ts");

const {
  proStepFor,
  proPurchaseStarted,
  proPurchaseReported,
  proPurchaseFrom,
  proOfferFor,
  proOfferAt,
  proOfferPriceText,
  proOfferTermsValues,
} = pro;

const NOW = Date.UTC(2030, 0, 15, 12, 0, 0);
const MINUTE = 60 * 1000;
const HOUR = 60 * MINUTE;
const NETWORK = "network-1";
const OTHER = "network-2";

const said = (prompt: "" | "grace" | "pro_required") => ({ prompt });
const input = { status: said("pro_required"), readFailed: false, purchase: null, notNow: false, now: NOW };
const NO_STEP = {
  step: "",
  canSkip: false,
  sells: false,
  asksNotPaid: false,
  askAgainMillis: 0,
  purchaseDone: false,
};

test("pro step: the browser entry exports it", () => {
  assert.equal(client.proStepFor, proStepFor);
  assert.equal(client.proOfferFor, proOfferFor);
  assert.equal(client.proPurchaseFrom, proPurchaseFrom);
});

test("pro step: each plan state", () => {
  assert.deepEqual(proStepFor({ ...input, status: said("") }), NO_STEP);
  assert.deepEqual(proStepFor({ ...input, status: said("grace") }), {
    ...NO_STEP,
    step: "grace",
    canSkip: true,
    sells: true,
  });
  assert.deepEqual(proStepFor(input), { ...NO_STEP, step: "pro_required", sells: true });
});

test("pro step: Not now ends the grace step, and does not end pro_required", () => {
  assert.deepEqual(proStepFor({ ...input, status: said("grace"), notNow: true }), NO_STEP);
  assert.equal(proStepFor({ ...input, notNow: true }).step, "pro_required");
});

test("pro step: a plan that was not read keeps nobody from Connect", () => {
  // nothing was ever said: no step at all, with or without a failed read
  for (const readFailed of [false, true]) {
    assert.deepEqual(proStepFor({ ...input, status: null, readFailed }), NO_STEP);
  }
  // the server's older word shows, and can be skipped
  const older = proStepFor({ ...input, readFailed: true });
  assert.equal(older.step, "pro_required");
  assert.equal(older.canSkip, true);
  assert.deepEqual(proStepFor({ ...input, readFailed: true, notNow: true }), NO_STEP);
  // so does a purchase that is waited for
  const opened = proPurchaseStarted(NETWORK, NOW);
  for (const purchase of [opened, proPurchaseReported(opened, NETWORK, NETWORK, NOW)]) {
    const waiting = proStepFor({ ...input, status: null, readFailed: true, purchase });
    assert.notEqual(waiting.step, "");
    assert.equal(waiting.canSkip, true);
    const skipped = proStepFor({ ...input, status: null, readFailed: true, purchase, notNow: true });
    assert.equal(skipped.step, "");
    assert.ok(0 < skipped.askAgainMillis);
  }
});

// what the step says of `kept` at `now`, with the caller's copy read back
// from storage each time
const stepAt = (kept: object, now: number, readFailed = false) =>
  proStepFor({ ...input, purchase: proPurchaseFrom(JSON.parse(JSON.stringify(kept)), NETWORK, now), readFailed, now });

test("pro step: ur.io opened to pay sells again after an hour, or as soon as the user has not paid", () => {
  const opened = proPurchaseStarted(NETWORK, NOW);
  for (const after of [0, 59 * MINUTE, HOUR - 1]) {
    const step = stepAt(opened, NOW + after);
    assert.equal(step.step, "paying", `${after}`);
    assert.equal(step.sells, false, `${after}`);
    assert.equal(step.asksNotPaid, true, `${after}`);
    assert.ok(0 < step.askAgainMillis, `${after}`);
  }
  assert.deepEqual(stepAt(opened, NOW + HOUR), { ...NO_STEP, step: "pro_required", sells: true });
});

test("pro step: a reported payment sells again after an hour, or as soon as the user has not paid", () => {
  const reportedAt = NOW + 5 * MINUTE;
  const reported = proPurchaseReported(proPurchaseStarted(NETWORK, NOW), NETWORK, NETWORK, reportedAt)!;
  for (const [after, name] of [
    [0, "checking"],
    [2 * MINUTE - 1, "checking"],
    [2 * MINUTE, "unconfirmed"],
    [HOUR - 1, "unconfirmed"],
  ] as const) {
    for (const readFailed of [false, true]) {
      const step = stepAt(reported, reportedAt + after, readFailed);
      assert.equal(step.step, name, `${after}`);
      assert.equal(step.sells, false, `${after}`);
      assert.equal(step.asksNotPaid, true, `${after}`);
      assert.ok(0 < step.askAgainMillis, `${after}`);
    }
  }
  assert.deepEqual(stepAt(reported, reportedAt + HOUR), { ...NO_STEP, step: "pro_required", sells: true });
  // a plan that cannot be read then keeps nobody from paying either
  assert.equal(stepAt(reported, reportedAt + HOUR, true).sells, true);
});

test("pro step: Pro seen ends the purchase and goes on to Connect", () => {
  const purchase = proPurchaseStarted(NETWORK, NOW);
  assert.deepEqual(proStepFor({ ...input, status: said(""), purchase }), { ...NO_STEP, purchaseDone: true });
});

test("pro step: a purchase during the grace can be skipped, and is still waited for", () => {
  const purchase = proPurchaseStarted(NETWORK, NOW);
  const grace = { ...input, status: said("grace"), purchase };
  assert.equal(proStepFor(grace).step, "paying");
  assert.equal(proStepFor(grace).canSkip, true);
  const skipped = proStepFor({ ...grace, notNow: true });
  assert.equal(skipped.step, "");
  assert.ok(0 < skipped.askAgainMillis);
});

test("pro purchase: only the network's own is reported and read back", () => {
  const purchase = proPurchaseStarted(NETWORK, NOW);
  assert.equal(proPurchaseReported(purchase, NETWORK, OTHER, NOW), purchase);
  assert.equal(proPurchaseReported(null, NETWORK, OTHER, NOW), null);
  assert.equal(proPurchaseReported(null, "", "", NOW), null);
  assert.equal(proPurchaseFrom(purchase, OTHER, NOW), null);
  assert.equal(proPurchaseFrom(purchase, "", NOW), null);
  // another network's purchase that was kept gives way to this one's
  assert.deepEqual(proPurchaseReported(purchase, OTHER, OTHER, NOW + 1), {
    networkId: OTHER,
    openedAt: NOW + 1,
    reportedAt: NOW + 1,
  });
});

test("pro purchase: a report that comes again does not start the wait over", () => {
  const first = proPurchaseReported(null, NETWORK, NETWORK, NOW);
  assert.deepEqual(first, { networkId: NETWORK, openedAt: NOW, reportedAt: NOW });
  assert.equal(proPurchaseReported(first, NETWORK, NETWORK, NOW + HOUR), first);
});

test("pro purchase: how long it is waited for", () => {
  const opened = proPurchaseStarted(NETWORK, NOW);
  assert.deepEqual(proPurchaseFrom(opened, NETWORK, NOW + HOUR - 1), opened);
  assert.equal(proPurchaseFrom(opened, NETWORK, NOW + HOUR), null);
  const reported = proPurchaseReported(opened, NETWORK, NETWORK, NOW + MINUTE);
  assert.deepEqual(proPurchaseFrom(reported, NETWORK, NOW + MINUTE + HOUR - 1), reported);
  assert.equal(proPurchaseFrom(reported, NETWORK, NOW + MINUTE + HOUR), null);
  // a clock set back a little keeps waiting; one that is far off does not hold it for years
  assert.deepEqual(proPurchaseFrom(opened, NETWORK, NOW - HOUR), opened);
  assert.equal(proPurchaseFrom(opened, NETWORK, NOW - HOUR - 1), null);
});

test("pro purchase: anything that is no purchase is none", () => {
  for (const stored of [
    undefined,
    null,
    "purchase",
    {},
    { networkId: NETWORK },
    { networkId: NETWORK, openedAt: "1", reportedAt: 0 },
    { networkId: NETWORK, openedAt: NOW, reportedAt: Number.NaN },
    { networkId: NETWORK, openedAt: -1, reportedAt: 0 },
  ]) {
    assert.equal(proPurchaseFrom(stored, NETWORK, NOW), null, JSON.stringify(stored));
  }
});

const PRICES = { currency: "USD", yearly_usd: 40, yearly_trial_days: 14, offer_eligible: false };
const WELCOME = {
  state: "active",
  expires_at: new Date(NOW + HOUR).toISOString(),
  percent_off: 25,
  first_year_usd: 30,
};

test("pro offer: the trial and the price are the server's", () => {
  const offer = proOfferFor(PRICES, null, NOW);
  assert.deepEqual(offer, {
    yearlyPrice: 40,
    firstYearPrice: 0,
    percentOff: 0,
    offerEndTime: 0,
    currency: "USD",
    trialDays: 14,
    buttonKey: "start_free_trial",
    termsKey: "plan_terms_yearly",
    noteKey: "trial_rule_note",
  });
  assert.deepEqual(proOfferTermsValues(offer!, "en"), { days: "14", price: "$40" });
});

test("pro offer: no trial from the server is Get Pro", () => {
  for (const days of [0, undefined, null, -1, 0.5]) {
    const offer = proOfferFor({ ...PRICES, yearly_trial_days: days }, null, NOW);
    assert.equal(offer?.trialDays, 0);
    assert.equal(offer?.buttonKey, "get_pro");
    assert.equal(offer?.termsKey, "plan_terms_yearly_billed_today");
    assert.equal(offer?.noteKey, "");
    assert.deepEqual(proOfferTermsValues(offer!, "en"), { yearly_price: "$40" });
  }
});

test("pro offer: an account that had its free trial reads so, also past the welcome offer's end", () => {
  const used = { ...PRICES, yearly_trial_days: 0, yearly_trial_used: true, offer_eligible: true };
  const offer = proOfferFor(used, WELCOME, NOW)!;
  assert.equal(offer.noteKey, "trial_used_account_note");
  assert.equal(offer.buttonKey, "get_pro");
  assert.equal(proOfferAt(offer, NOW + HOUR).noteKey, "trial_used_account_note");
});

test("pro offer: the welcome offer's first year, only while checkout applies it", () => {
  const eligible = { ...PRICES, offer_eligible: true };
  const offer = proOfferFor(eligible, WELCOME, NOW);
  assert.equal(offer?.termsKey, "offer_terms_first_year");
  assert.equal(offer?.buttonKey, "offer_cta_start_trial_percent_off");
  assert.equal(offer?.percentOff, 25);
  // its own end, as the server sent it: nothing here starts it over
  assert.equal(offer?.offerEndTime, NOW + HOUR);
  assert.deepEqual(proOfferTermsValues(offer!, "en"), { days: "14", offer_price: "$30", regular_price: "$40" });

  const noTrial = proOfferFor({ ...eligible, yearly_trial_days: 0 }, WELCOME, NOW);
  assert.equal(noTrial?.termsKey, "plan_terms_first_year_billed_today");
  assert.equal(noTrial?.buttonKey, "get_pro");
  assert.deepEqual(proOfferTermsValues(noTrial!, "en"), { first_year_price: "$30", yearly_price: "$40" });

  // checkout takes nothing off: the regular price, and no word of the offer
  assert.deepEqual(proOfferFor(PRICES, WELCOME, NOW), proOfferFor(PRICES, null, NOW));
});

test("pro offer: the regional tier's first year, in its own numbers", () => {
  const regional = { ...PRICES, yearly_usd: 4, offer_eligible: true };
  const offer = proOfferFor(regional, { ...WELCOME, first_year_usd: 3 }, NOW);
  assert.deepEqual(proOfferTermsValues(offer!, "en"), { days: "14", offer_price: "$3", regular_price: "$4" });
});

test("pro offer: a percent that is not known is not said, and the price is all the same", () => {
  for (const percent of [undefined, null, 0, -5, 100, Number.NaN]) {
    const offer = proOfferFor({ ...PRICES, offer_eligible: true }, { ...WELCOME, percent_off: percent }, NOW);
    assert.equal(offer?.percentOff, 0, String(percent));
    assert.equal(offer?.buttonKey, "start_free_trial", String(percent));
    assert.equal(offer?.termsKey, "offer_terms_first_year", String(percent));
  }
});

test("pro offer: kept past the welcome offer's end, it is the regular price with the same trial", () => {
  const offer = proOfferFor({ ...PRICES, offer_eligible: true }, WELCOME, NOW)!;
  assert.equal(proOfferAt(offer, NOW + HOUR - 1), offer);
  for (const now of [NOW + HOUR, NOW + 48 * HOUR]) {
    assert.deepEqual(proOfferAt(offer, now), proOfferFor(PRICES, null, NOW));
  }
  // one without an end stays as it is
  const regular = proOfferFor(PRICES, null, NOW)!;
  assert.equal(proOfferAt(regular, NOW + 48 * HOUR), regular);
});

test("pro offer: a first year whose price is not known states no price", () => {
  const eligible = { ...PRICES, offer_eligible: true };
  for (const welcome of [
    null,
    undefined,
    { ...WELCOME, state: "redeemed" },
    { ...WELCOME, redeemed_at: new Date(NOW - HOUR).toISOString() },
    { ...WELCOME, expires_at: new Date(NOW).toISOString() },
    { ...WELCOME, expires_at: "soon" },
    { ...WELCOME, first_year_usd: 0 },
  ]) {
    const offer = proOfferFor(eligible, welcome, NOW);
    assert.equal(offer?.termsKey, "", JSON.stringify(welcome));
    assert.equal(offer?.percentOff, 0, JSON.stringify(welcome));
    assert.equal(offer?.buttonKey, "start_free_trial");
    assert.deepEqual(proOfferTermsValues(offer!, "en"), {});
  }
});

test("pro offer: prices that did not come are no offer", () => {
  for (const prices of [
    null,
    undefined,
    {},
    { ...PRICES, error: { message: "no" } },
    { ...PRICES, yearly_usd: 0 },
    { ...PRICES, yearly_usd: null },
    { ...PRICES, currency: "" },
    { ...PRICES, currency: "dollars" },
  ]) {
    assert.equal(proOfferFor(prices, null, NOW), null, JSON.stringify(prices));
  }
});

test("pro offer: amounts as the site writes them", () => {
  assert.equal(proOfferPriceText(40, "USD", "en"), "$40");
  assert.equal(proOfferPriceText(39.99, "USD", "en"), "$39.99");
  assert.equal(proOfferPriceText(40.5, "USD", "en"), "$40.50");
  assert.equal(proOfferPriceText(40, "not a currency", "en"), "40 not a currency");
});
