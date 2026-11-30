/**
 * The subscription notices ur.io shows beside the plan (owner, 2026-11-30):
 * the payment failed notice, while a store retries a payment that did not go
 * through, and the free trial's status line, while the network is in a
 * store's free trial. The web shows no trial reminder; the apps do.
 *
 * This is the TypeScript twin of `sdk/subscription_state.go`:
 * `subscriptionStateFor` is Go's `SubscriptionStateFor`. The Go version is
 * what the apps bind; this is what the web imports.
 * test/subscription_state_vectors.json holds the vectors both test suites
 * replay. The strings are the localizations keys named here.
 */

import { parseRfc3339 } from "./rfc3339";

/** The payment failed notice's localizations keys. */
export const PaymentFailedMessageFirstCharge = "payment_failed_trial_notice";
export const PaymentFailedMessageRenewal = "payment_past_due_notice";
export const PaymentFailedActionRetry = "payment_failed_retry";
export const PaymentFailedActionUpdatePayment = "payment_past_due_update_payment";
export const PaymentFailedActionPayWithCrypto = "payment_failed_pay_with_crypto";

/** The trial status line's localizations keys: {date} the end, {price} the price. */
export const TrialStatusMessageThenYearly = "trial_status_then_yearly";
export const TrialStatusMessageThenMonthly = "trial_status_then_monthly";
export const TrialStatusMessageRenews = "trial_status_renews";
export const TrialStatusMessageNoRenew = "trial_status_no_renew";

export interface PaymentFailedNotice {
  /** the store retrying the payment: "stripe" */
  store: string;
  /** when the payment first failed, unix milliseconds; 0 when not known */
  failTimeMillis: number;
  /** a free trial's first charge failed, not a renewal */
  firstCharge: boolean;
  /** PaymentFailedMessageFirstCharge or PaymentFailedMessageRenewal */
  messageKey: string;
  /** Retry payment: the failing invoice's Stripe-hosted page; "" when none is on file */
  retryUrl: string;
  /** Update payment method: ur.io's Manage subscription */
  updatePaymentUrl: string;
  /** Pay with crypto: the page sells crypto, and the balance lists a coin */
  cryptoOffered: boolean;
}

export interface TrialStatus {
  /** stripe | apple | google */
  store: string;
  /** yearly | monthly | "" */
  cadence: string;
  /** when the free period ends, unix milliseconds */
  endTimeMillis: number;
  /** the store charges at the end: renewal is on, or not known to be off */
  renews: boolean;
  /** priceAmountMicros of priceCurrency is what the store charges then */
  hasPrice: boolean;
  priceAmountMicros: number;
  priceCurrency: string;
  /** the status line's localizations key */
  messageKey: string;
}

export interface SubscriptionState {
  paymentFailed: PaymentFailedNotice | null;
  trial: TrialStatus | null;
  /** the trial is known: the balance is read, and it shows no plan or the details are read too */
  trialKnown: boolean;
}

type Loose = Record<string, any> | null | undefined;

/** A field by its wire name, else its camelCase name (ur.io's sdk objects). */
function field(object: Loose, wire: string): any {
  if (!object) return undefined;
  if (object[wire] !== undefined) return object[wire];
  const camel = wire.replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase());
  return object[camel];
}

function httpsUrl(value: unknown): string {
  const url = typeof value === "string" ? value.trim() : "";
  return url.startsWith("https://") ? url : "";
}

function millis(value: unknown): number {
  return typeof value === "string" ? (parseRfc3339(value.trim()) ?? 0) : 0;
}

/**
 * What ur.io shows from the balance (GET /subscription/balance) and the
 * details (GET /subscription/details) at nowMillis. Either may be null while
 * not yet read. cryptoPaySupported: the page sells crypto.
 *
 * - The payment failed notice is the balance's payment_past_due.
 * - The trial is the first details entry in a free trial that ends after
 *   nowMillis, while the balance shows a plan (current_subscription). It
 *   renews unless the store said renewal is off.
 */
export function subscriptionStateFor(
  balance: Loose,
  details: Loose,
  cryptoPaySupported: boolean,
  nowMillis: number,
): SubscriptionState {
  const state: SubscriptionState = { paymentFailed: null, trial: null, trialKnown: false };
  if (!balance) return state;

  const pastDue = field(balance, "payment_past_due");
  if (pastDue) {
    const cryptoAssets = field(balance, "crypto_assets");
    const firstCharge = field(pastDue, "first_charge") === true;
    state.paymentFailed = {
      store: String(field(pastDue, "store") ?? ""),
      failTimeMillis: millis(field(pastDue, "fail_time")),
      firstCharge,
      messageKey: firstCharge ? PaymentFailedMessageFirstCharge : PaymentFailedMessageRenewal,
      retryUrl: httpsUrl(field(pastDue, "payment_url")),
      updatePaymentUrl: httpsUrl(field(pastDue, "update_payment_url")),
      cryptoOffered: cryptoPaySupported && Array.isArray(cryptoAssets) && 0 < cryptoAssets.length,
    };
  }

  const subscriptions = field(details, "subscriptions");
  state.trialKnown = !field(balance, "current_subscription") || details != null;
  if (!field(balance, "current_subscription") || !Array.isArray(subscriptions)) return state;
  for (const detail of subscriptions) {
    const trialObject = field(detail, "trial");
    if (!trialObject) continue;
    const endTimeMillis = millis(field(trialObject, "end_time"));
    if (endTimeMillis <= nowMillis) continue;
    const autoRenew = field(detail, "auto_renew");
    const renews = autoRenew !== false && field(detail, "cancel_at_period_end") !== true;
    const price = field(trialObject, "price");
    const amountMicros = Number(field(price, "amount_micros") ?? 0);
    const currency = String(field(price, "currency") ?? "").trim().toUpperCase();
    const hasPrice = Boolean(price) && 0 < amountMicros && currency.length === 3;
    const cadence = String(field(detail, "cadence") ?? "");
    let messageKey = TrialStatusMessageRenews;
    if (!renews) {
      messageKey = TrialStatusMessageNoRenew;
    } else if (hasPrice && cadence === "yearly") {
      messageKey = TrialStatusMessageThenYearly;
    } else if (hasPrice && cadence === "monthly") {
      messageKey = TrialStatusMessageThenMonthly;
    }
    state.trial = {
      store: String(field(detail, "store") ?? ""),
      cadence,
      endTimeMillis,
      renews,
      hasPrice,
      priceAmountMicros: hasPrice ? amountMicros : 0,
      priceCurrency: hasPrice ? currency : "",
      messageKey,
    };
    break;
  }
  return state;
}
