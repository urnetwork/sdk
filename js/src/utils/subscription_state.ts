/**
 * The subscription notices ur.io shows beside the plan (owner, 2026-11-30):
 * the payment failed notice, while a store retries a payment that did not go
 * through, and the free trial's status line, while the network is in a
 * store's free trial. The web shows no trial reminder; the apps do. And the
 * Pro-ending notice (owner, 2026-12-15, the monetize spec D4): a year of Pro
 * that will not renew on its own, from 14 days before it ends
 * (`proEndingBannerShows`, `proEndingNotificationDue`). And the other-plan
 * notice (owner, 2026-12-22), after a crypto or card payment was credited beside
 * another plan: we turned that plan's renewal off, or the user has to cancel it
 * (`otherPlanNoticeShows`). And, of the same day, when a guest is asked to add a
 * sign-in (`guestSignInFor`) and the button that sells Pro beside the plan
 * (`buyProOfferFor`).
 *
 * This is the TypeScript twin of `sdk/subscription_state.go`:
 * `subscriptionStateFor` is Go's `SubscriptionStateFor`. The Go version is
 * what the apps bind; this is what the web imports.
 * test/subscription_state_vectors.json holds the vectors both test suites
 * replay. The strings are the localizations keys named here.
 */

import { cryptoPaidAsset } from "./crypto_pay";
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

/** The Pro-ending banner's and notification's localizations keys: the title with {date}, the body. */
export const ProEndingTitle = "pro_ending_title";
export const ProEndingBody = "pro_ending_body";

/**
 * The other-plan notice's localizations keys: we turned the other plan's
 * renewal off, or it still renews, a whole sentence per store; and the action.
 */
export const OtherPlanMessageRenewalOff = "other_plan_renewal_off";
export const OtherPlanMessageRenewsApple = "other_plan_renews_apple";
export const OtherPlanMessageRenewsGoogle = "other_plan_renews_google";
export const OtherPlanMessageRenewsCard = "other_plan_renews_card";
export const OtherPlanMessageRenewsGamma = "other_plan_renews_gamma";
/** The same after a card payment. */
export const OtherPlanCardMessageRenewalOff = "other_plan_card_renewal_off";
export const OtherPlanCardMessageRenewsApple = "other_plan_card_renews_apple";
export const OtherPlanCardMessageRenewsGoogle = "other_plan_card_renews_google";
export const OtherPlanCardMessageRenewsGamma = "other_plan_card_renews_gamma";
export const OtherPlanActionCancel = "other_plan_cancel";

/** What the button that sells Pro does (BuyProOffer.kind). */
export const BuyProKindGetPro = "get_pro";
export const BuyProKindAddYear = "add_year";
export const BuyProKindChangeToYearly = "change_to_yearly";

/** The localizations keys of that button and of the line under it. */
export const BuyProLabelGetPro = "get_pro";
export const BuyProLabelRenew = "crypto_term_renew";
export const BuyProLabelAddYear = "buy_pro_add_year";
export const BuyProLabelChangeToYearly = "buy_pro_change_to_yearly";
export const BuyProNoteNewYear = "buy_pro_new_year_note";
export const BuyProNoteDifference = "buy_pro_difference_note";
export const BuyProNoteNewPlan = "buy_pro_new_plan_note";

/** When a guest is asked to add a sign-in (guestSignInFor). */
export const GuestSignInBeforePayment = "before_payment";
export const GuestSignInAfterPayment = "after_payment";

/** The localizations keys of the request after a payment; the title is also its button. */
export const GuestSignInTitle = "add_a_sign_in_method";
export const GuestSignInBody = "guest_paid_add_sign_in_body";
export const GuestSignInPutOff = "not_now";

/** The localizations keys of the question before a guest that has paid signs out; its first button is GuestSignInTitle. */
export const GuestSignOutTitle = "guest_paid_sign_out_title";
export const GuestSignOutBody = "guest_paid_sign_out_body";
export const GuestSignOutAnyway = "guest_paid_sign_out_anyway";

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

/** A year of Pro that will not renew on its own (Go's ProEndingStatus). */
export interface ProEndingStatus {
  /** the store (market) of the window whose end it is, as the server names it: "gift", "manual", "solana", "stripe", "gamma", ... */
  store: string;
  /** when Pro ends, unix milliseconds: the window's end_time, which for a year paid in a coin is the end of its grace */
  endTimeMillis: number;
  /** when the banner and the notification may start: 14 days before the end, and for a coin's year never before its paid term ends */
  noticeTimeMillis: number;
  /** a year paid in a coin */
  crypto: boolean;
  /** the end may post the one local notification: a gift, manual, google, apple, stripe or gamma window; never a coin's or x402's */
  notificationAllowed: boolean;
}

/** The other plan beside a credited payment (Go's OtherPlanNotice). */
export interface OtherPlanNotice {
  /** names the plan's store and the payment: keep it when the user closes the notice, for otherPlanNoticeShows */
  id: string;
  /** the store that bills the other plan: stripe | apple | google | gamma */
  store: string;
  /** we turned its renewal off: the notice can be closed and has no action. Otherwise it still renews, and can't be closed. */
  renewalOff: boolean;
  /** the sentence's localizations key (OtherPlanMessage*) */
  messageKey: string;
  /** what the action opens, https only: the page where the plan is canceled; "" for no action */
  cancelUrl: string;
  /** cancelUrl is ur.io's own Manage subscription */
  cancelOnUrIo: boolean;
}

export interface SubscriptionState {
  paymentFailed: PaymentFailedNotice | null;
  trial: TrialStatus | null;
  /** the trial is known: the balance is read, and it shows no plan or the details are read too */
  trialKnown: boolean;
  /** a year of Pro that will not renew on its own; null while Pro renews, is in a trial or is not a year, and while the details are not read */
  proEnding: ProEndingStatus | null;
  /** the other plan beside a credited payment, also a closed one (otherPlanNoticeShows); null for none */
  otherPlan: OtherPlanNotice | null;
  /** when the guest is asked to add a sign-in: GuestSignIn*, "" for never. The page itself keeps that the user put it off. */
  guestSignIn: string;
}

/** The button that sells Pro beside the plan (Go's BuyProOffer). */
export interface BuyProOffer {
  /** BuyProKind* */
  kind: string;
  /** the button's localizations key */
  labelKey: string;
  /** the localizations key of the line under it, "" for none */
  noteKey: string;
  /** only a coin can pay for it: the button opens the crypto payment, not the plans */
  cryptoOnly: boolean;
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
 * - The payment failed notice is the balance's payment_past_due, except of a
 *   store the other-plan notice speaks for.
 * - The other-plan notice is the balance's crypto_other_plan or card_other_plan
 *   (otherPlanFor), also one the user closed (otherPlanNoticeShows).
 *   closedOtherPlanId is the id of the one closed last: when both have something
 *   to say, closing one shows the other.
 * - The trial is the first details entry in a free trial that ends after
 *   nowMillis, while the balance shows a plan (current_subscription). It
 *   renews unless the store said renewal is off.
 * - The Pro-ending notice is the year of Pro that will not renew, from the
 *   details while the balance shows a plan, and the balance's crypto_term for
 *   a year paid in a coin (proEndingFor).
 */
export function subscriptionStateFor(
  balance: Loose,
  details: Loose,
  cryptoPaySupported: boolean,
  nowMillis: number,
  closedOtherPlanId = "",
): SubscriptionState {
  const state: SubscriptionState = {
    paymentFailed: null,
    trial: null,
    trialKnown: false,
    proEnding: null,
    otherPlan: null,
    guestSignIn: "",
  };
  if (!balance) return state;

  state.otherPlan = otherPlanFor(balance, closedOtherPlanId);
  state.guestSignIn = guestSignInFor(balance);
  const pastDue = field(balance, "payment_past_due");
  if (pastDue && !otherPlanSpeaksFor(balance, storeKey(field(pastDue, "store")))) {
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
  state.proEnding = proEndingFor(balance, details, nowMillis);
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

// ----- the Pro-ending notice -----
//
// Go's subscription_state_pro_ending.go, rule for rule (its file comment has
// the rules and where each was decided): unknown renews for every store, and
// apple_family renews; only the windows that end after now count, and if any
// renews or is in a store's free trial Pro does not end; else Pro ends at the
// latest end, if that window is a year (a store subscription only when its
// cadence is yearly, any other window unless it is monthly; on a tie the
// year, then the one not paid in a coin, decides); a coin's year ends at its
// window's end (the grace end), needs the balance's crypto_term for that
// window, and is never prompted before term_end_time; the notification only
// for gift, manual, google, apple, stripe and gamma.

const PRO_ENDING_LEAD_MS = 14 * 24 * 60 * 60 * 1000;
const PRO_ENDING_CRYPTO_TERM_MATCH_MS = 60 * 1000;
const PRO_ENDING_STORE_APPLE_FAMILY = "apple_family";
const PRO_ENDING_STORE_SUBSCRIPTIONS: ReadonlySet<string> = new Set(["stripe", "apple", "google", "gamma"]);
const PRO_ENDING_STORE_NOTIFIES: ReadonlySet<string> = new Set(["gift", "manual", "google", "apple", "stripe", "gamma"]);

function storeKey(store: unknown): string {
  return typeof store === "string" ? store.trim().toLowerCase() : "";
}

function storeCoin(store: string): boolean {
  return store !== "" && cryptoPaidAsset(store, "") !== "";
}

/** The milliseconds of an RFC 3339 time, null when it does not parse. */
function knownMillis(value: unknown): number | null {
  return typeof value === "string" ? parseRfc3339(value.trim()) : null;
}

/**
 * The window renews: unknown renews. Go reads `auto_renew_known` when it is
 * sent (the c abi's json of a detail), else whether `auto_renew` is a boolean.
 */
function windowRenews(detail: Loose): boolean {
  if (storeKey(field(detail, "store")) === PRO_ENDING_STORE_APPLE_FAMILY) return true;
  if (field(detail, "cancel_at_period_end") === true) return false;
  const autoRenew = field(detail, "auto_renew");
  const knownField = field(detail, "auto_renew_known");
  const known = typeof knownField === "boolean" ? knownField : typeof autoRenew === "boolean";
  return !known || autoRenew === true;
}

function windowIsYear(detail: Loose): boolean {
  const cadence = String(field(detail, "cadence") ?? "").trim().toLowerCase();
  if (PRO_ENDING_STORE_SUBSCRIPTIONS.has(storeKey(field(detail, "store")))) return cadence === "yearly";
  return cadence !== "monthly";
}

/** The Pro-ending notice the balance and the details call for at nowMillis, null for none. */
function proEndingFor(balance: Loose, details: Loose, nowMillis: number): ProEndingStatus | null {
  const subscriptions = field(details, "subscriptions");
  if (!balance || !field(balance, "current_subscription") || !details || !Array.isArray(subscriptions)) return null;
  let last: Loose = null;
  let lastEndMillis = 0;
  let lastYear = false;
  for (const detail of subscriptions) {
    if (!detail) continue;
    const endMillis = knownMillis(field(detail, "end_time"));
    // a window whose end is not known: neither is the end of Pro
    if (endMillis === null) return null;
    // ended: it holds nothing back, renewing or not
    if (endMillis <= nowMillis) continue;
    if (windowRenews(detail) || field(detail, "trial")) return null;
    const year = windowIsYear(detail);
    const replaces =
      last === null ||
      lastEndMillis < endMillis ||
      (lastEndMillis === endMillis && year && !lastYear) ||
      (lastEndMillis === endMillis &&
        year &&
        storeCoin(storeKey(field(last, "store"))) &&
        !storeCoin(storeKey(field(detail, "store"))));
    if (!replaces) continue;
    last = detail;
    lastEndMillis = endMillis;
    lastYear = year;
  }
  if (last === null || !lastYear) return null;

  const store = storeKey(field(last, "store"));
  const ending: ProEndingStatus = {
    store: String(field(last, "store") ?? ""),
    endTimeMillis: lastEndMillis,
    noticeTimeMillis: lastEndMillis - PRO_ENDING_LEAD_MS,
    crypto: false,
    notificationAllowed: false,
  };
  if (storeCoin(store)) {
    ending.crypto = true;
    // the window's crypto term, from the balance; without it there is no crypto prompt
    const term = field(balance, "crypto_term");
    const graceEndMillis = knownMillis(field(term, "grace_end_time"));
    const termEndMillis = knownMillis(field(term, "term_end_time"));
    if (graceEndMillis === null || termEndMillis === null) return null;
    // a term of another window
    if (PRO_ENDING_CRYPTO_TERM_MATCH_MS <= Math.abs(graceEndMillis - lastEndMillis)) return null;
    ending.noticeTimeMillis = Math.max(ending.noticeTimeMillis, termEndMillis);
  }
  ending.notificationAllowed = !ending.crypto && PRO_ENDING_STORE_NOTIFIES.has(store);
  return ending;
}

/**
 * Whether the Pro-ending banner shows now: from the notice time until the end.
 * cryptoTermNoticeOnScreen: the crypto term's own renewal notice is visible on
 * the screen the banner would be on, which then shows that one alone. Go's
 * ProEndingBannerShows.
 */
export function proEndingBannerShows(
  ending: ProEndingStatus | null | undefined,
  cryptoTermNoticeOnScreen: boolean,
  nowMillis: number,
): boolean {
  if (!ending || cryptoTermNoticeOnScreen) return false;
  return ending.noticeTimeMillis <= nowMillis && nowMillis < ending.endTimeMillis;
}

/**
 * Whether the Pro-ending notice's one local notification is due now: allowed,
 * from the notice time until the end, once per end. Go's
 * ProEndingNotificationDue.
 */
export function proEndingNotificationDue(ending: ProEndingStatus | null | undefined, nowMillis: number): boolean {
  if (!ending || !ending.notificationAllowed) return false;
  return ending.noticeTimeMillis <= nowMillis && nowMillis < ending.endTimeMillis;
}

// ----- the other-plan notice -----
//
// Go's subscription_state_other_plan.go, rule for rule (its file comment has
// the rules): the balance's crypto_other_plan and card_other_plan, which the
// server sends only once the payment is credited. A web page is sold in no app
// store, so it may link to every store's page.

const OTHER_PLAN_CARD_RENEWS_MESSAGES: ReadonlyMap<string, string> = new Map([
  ["apple", OtherPlanCardMessageRenewsApple],
  ["google", OtherPlanCardMessageRenewsGoogle],
  ["gamma", OtherPlanCardMessageRenewsGamma],
]);

const OTHER_PLAN_RENEWS_MESSAGES: ReadonlyMap<string, string> = new Map([
  ["stripe", OtherPlanMessageRenewsCard],
  ["apple", OtherPlanMessageRenewsApple],
  ["google", OtherPlanMessageRenewsGoogle],
  ["gamma", OtherPlanMessageRenewsGamma],
]);

/** The notice for one payment's other plan, null for none, with that payment's sentences. */
function otherPlanNoticeFor(
  plan: Loose,
  renewalOffMessage: string,
  renewsMessages: ReadonlyMap<string, string>,
): OtherPlanNotice | null {
  if (!plan) return null;
  const creditTimeMillis = millis(field(plan, "credit_time"));
  // no payment is credited
  if (creditTimeMillis <= 0) return null;
  const store = storeKey(field(plan, "store"));
  const renewalOff = field(plan, "renewal_off") === true;
  const messageKey = renewalOff ? renewalOffMessage : renewsMessages.get(store);
  if (messageKey === undefined) return null;
  const cancelUrl = renewalOff ? "" : httpsUrl(field(plan, "manage_url"));
  return {
    id: `${store}@${creditTimeMillis}`,
    store,
    renewalOff,
    messageKey,
    cancelUrl,
    cancelOnUrIo: cancelUrl !== "" && store === "stripe",
  };
}

/** The notices of the balance's payments, in the order they show, closed ones too. */
function otherPlanNotices(balance: Loose): OtherPlanNotice[] {
  const notices = [
    otherPlanNoticeFor(field(balance, "crypto_other_plan"), OtherPlanMessageRenewalOff, OTHER_PLAN_RENEWS_MESSAGES),
    otherPlanNoticeFor(field(balance, "card_other_plan"), OtherPlanCardMessageRenewalOff, OTHER_PLAN_CARD_RENEWS_MESSAGES),
  ].filter((notice): notice is OtherPlanNotice => notice !== null);
  return notices.sort((a, b) => {
    if (a.renewalOff !== b.renewalOff) return b.renewalOff ? -1 : 1;
    const order = otherPlanCreditMillis(a.id) - otherPlanCreditMillis(b.id);
    return a.renewalOff ? order : -order;
  });
}

/**
 * The other-plan notice the balance calls for: the first that shows after the
 * user closed closedId, else the first closed one; null for none.
 */
function otherPlanFor(balance: Loose, closedId: string): OtherPlanNotice | null {
  const notices = otherPlanNotices(balance);
  return notices.find((notice) => otherPlanNoticeShows(notice, closedId)) ?? notices[0] ?? null;
}

/** Whether an other-plan notice of the balance, closed or not, is about store. */
function otherPlanSpeaksFor(balance: Loose, store: string): boolean {
  return otherPlanNotices(balance).some((notice) => notice.store === store);
}

/** The payment's credit time in a notice's id, 0 for "". */
function otherPlanCreditMillis(noticeId: string): number {
  const value = noticeId.slice(noticeId.indexOf("@") + 1);
  return /^\d+$/.test(value) ? Number(value) : 0;
}

/**
 * Whether the other-plan notice shows: always while the other plan still
 * renews, and until the user closes it, or one of a later payment, once we
 * turned the renewal off. closedId is the id of the notice closed last, "" for
 * none. Go's OtherPlanNoticeShows.
 */
export function otherPlanNoticeShows(notice: OtherPlanNotice | null | undefined, closedId: string): boolean {
  if (!notice) return false;
  if (!notice.renewalOff) return true;
  return notice.id !== closedId && otherPlanCreditMillis(closedId) <= otherPlanCreditMillis(notice.id);
}

// ----- the guest's sign-in -----

/**
 * When the balance's network is asked to add a sign-in: before a payment while
 * the server doesn't take a guest's (GuestSignInBeforePayment), after one, right
 * away and at every visit until a sign-in is added (GuestSignInAfterPayment), ""
 * for never. Go's GuestSignInFor.
 */
export function guestSignInFor(balance: Loose): string {
  if (!balance) return "";
  if (field(balance, "paid_without_sign_in") === true) return GuestSignInAfterPayment;
  if (field(balance, "guest") === true && field(balance, "guest_can_pay") !== true) return GuestSignInBeforePayment;
  return "";
}

/**
 * The email or phone of the account whose code is still to be entered, "" for
 * none: it was added after the payment and its code never was, so the request
 * opens on that code, not on the choice of a sign-in again. Go's
 * GuestSignInCodeUserAuth.
 */
export function guestSignInCodeUserAuth(balance: Loose, user: Loose): string {
  if (field(balance, "paid_without_sign_in") !== true || field(balance, "guest") === true) return "";
  const userAuths = field(user, "user_auths");
  if (!Array.isArray(userAuths)) return "";
  for (const userAuth of userAuths) {
    const address = String(field(userAuth, "user_auth") ?? "");
    if (address) return address;
  }
  return "";
}

// ----- the button that sells Pro beside the plan -----
//
// Go's subscription_state_buy_pro.go, rule for rule (its file comment has the
// rules), for a page that sells every way to pay.

/**
 * The localizations key of the line under the button that buys a plan on the
 * plans, "" for none: the plan starts when the time already paid for ends
 * (paid_time_end). A year says so however it is paid for, a month for a card,
 * the only way to pay for one. Go's BuyProPlanNoteFor.
 */
export function buyProPlanNoteFor(balance: Loose, yearly: boolean, card: boolean, nowMillis: number): string {
  if (!(nowMillis < millis(field(balance, "paid_time_end")))) return "";
  if (yearly) return BuyProNoteNewYear;
  return card ? BuyProNoteNewPlan : "";
}

/**
 * False for a Team, whose own plan takes the place of Pro: a page asks before it
 * offers or opens a payment for Pro. True while the balance is not yet read, and
 * the server refuses a Team then. Go's SubscriptionStateTracker.CanBuyPro.
 */
export function canBuyPro(balance: Loose): boolean {
  return field(balance, "team") !== true;
}

/**
 * The button for the shown plan ("pro" | "free" | "unknown") with the balance
 * and the details at nowMillis, either of them null while not yet read; null for
 * no button. Go's BuyProOfferFor.
 */
export function buyProOfferFor(
  shownPlan: string,
  balance: Loose,
  details: Loose,
  nowMillis: number,
): BuyProOffer | null {
  if (!canBuyPro(balance)) return null;
  if (shownPlan !== "pro") {
    return { kind: BuyProKindGetPro, labelKey: BuyProLabelGetPro, noteKey: "", cryptoOnly: false };
  }
  // an older server starts a new year at once, beside the days already paid for
  if (field(balance, "store_overlap_added") !== true) return null;
  if (field(balance, "payment_past_due")) return null;
  const subscriptions = field(details, "subscriptions");
  const windows = (Array.isArray(subscriptions) ? subscriptions : []).filter((detail: Loose) => {
    if (!detail) return false;
    const endMillis = knownMillis(field(detail, "end_time"));
    return endMillis === null || nowMillis < endMillis;
  });
  const renewing = windows.filter(windowRenews);
  const cards = renewing.filter((detail: Loose) => storeKey(field(detail, "store")) === "stripe");
  const monthly = cards.find((detail: Loose) => storeKey(field(detail, "cadence")) === "monthly");
  // the notice after a crypto payment asks to end the card plan; after a card payment the later card plan goes on
  const cryptoOther = otherPlanNoticeFor(
    field(balance, "crypto_other_plan"),
    OtherPlanMessageRenewalOff,
    OTHER_PLAN_RENEWS_MESSAGES,
  );
  if (monthly && cryptoOther?.store !== "stripe") {
    return {
      kind: BuyProKindChangeToYearly,
      labelKey: BuyProLabelChangeToYearly,
      // a month bought beside other paid time keeps its days: the year costs its full price and starts after them
      noteKey: field(monthly, "paid_ahead") === true ? BuyProNoteNewYear : BuyProNoteDifference,
      cryptoOnly: false,
    };
  }
  // the store said that a card plan renews: the server refuses a second card year
  const cryptoOnly = cards.some((detail: Loose) => typeof field(detail, "auto_renew") === "boolean");
  const cryptoAssets = field(balance, "crypto_assets");
  if (cryptoOnly && !(Array.isArray(cryptoAssets) && 0 < cryptoAssets.length)) return null;
  return {
    kind: BuyProKindAddYear,
    // Renew when Pro ends by itself; Add a year when a store renews it, or it is not known whether one does
    labelKey: 0 < windows.length && renewing.length === 0 ? BuyProLabelRenew : BuyProLabelAddYear,
    noteKey: nowMillis < millis(field(balance, "paid_time_end")) ? BuyProNoteNewYear : "",
    cryptoOnly,
  };
}
