/**
 * The Pro step: what a surface that runs on a hosted proxy shows between the
 * sign-in and Connect, once hosted proxies are part of Pro. The browser
 * extension shows it after a sign-in and in its popup alike.
 *
 * The payment happens on ur.io in another tab, so the surface never sees it
 * happen. Two rules decide everything here:
 *   - a plan that could not be read never keeps anyone from Connect
 *     (ProStepInput.status null, ProStepInput.readFailed);
 *   - once ur.io was opened to pay, the step does not sell again until the
 *     network has Pro, the user says that nothing was paid, ur.io says so, or
 *     PRO_PURCHASE_WAIT_MILLIS have passed. A payment that arrives late must not
 *     become a second one, and nobody is kept from paying: the user can say that
 *     nothing was paid at any time, also after ur.io said otherwise.
 *
 * The caller keeps the purchase (ProPurchase is plain JSON) and the user's "Not
 * now", reads the plan, and draws. No clock is read here, and no price, trial
 * length or date is said that the server did not send.
 */

import {
  HOSTED_PROXIES_PROMPT_GRACE,
  HOSTED_PROXIES_PROMPT_NONE,
  HOSTED_PROXIES_PROMPT_PRO_REQUIRED,
  type HostedProxiesPrompt,
} from "./hosted_proxies";
import { parseRfc3339 } from "./rfc3339";

/** No step: go on to Connect. */
export const PRO_STEP_NONE = "";
/** Hosted proxies are moving to Pro, and the network's still works. */
export const PRO_STEP_GRACE = "grace";
/** The network needs Pro. */
export const PRO_STEP_PRO_REQUIRED = "pro_required";
/** ur.io was opened to pay, and nothing is known since. */
export const PRO_STEP_PAYING = "paying";
/** ur.io said that the payment is being confirmed. */
export const PRO_STEP_CHECKING = "checking";
/** The same, for longer than a payment usually takes. */
export const PRO_STEP_UNCONFIRMED = "unconfirmed";

export type ProStepName =
  | typeof PRO_STEP_NONE
  | typeof PRO_STEP_GRACE
  | typeof PRO_STEP_PRO_REQUIRED
  | typeof PRO_STEP_PAYING
  | typeof PRO_STEP_CHECKING
  | typeof PRO_STEP_UNCONFIRMED;

/** Where a trial or a plan paid by card is canceled, as a text shows it. */
export const PRO_CANCEL_ADDRESS = "ur.io/app/subscription";

const SECOND_MILLIS = 1000;
const MINUTE_MILLIS = 60 * SECOND_MILLIS;
const HOUR_MILLIS = 60 * MINUTE_MILLIS;

/**
 * How long a purchase is waited for, from when ur.io was opened, or from when it
 * said that the payment is being confirmed: the step sells again after this.
 */
export const PRO_PURCHASE_WAIT_MILLIS = HOUR_MILLIS;
/** After this, "checking" becomes "unconfirmed". */
export const PRO_PURCHASE_CONFIRM_MILLIS = 2 * MINUTE_MILLIS;

const PAYING_ASK_MILLIS = 10 * SECOND_MILLIS;
const CHECKING_ASK_MILLIS = 5 * SECOND_MILLIS;
const UNCONFIRMED_ASK_MILLIS = 30 * SECOND_MILLIS;

/** A purchase the user went to ur.io for. Plain JSON, for the caller to keep. */
export interface ProPurchase {
  networkId: string;
  /** ur.io was opened to pay, in unix epoch milliseconds. */
  openedAt: number;
  /** ur.io said that the payment is being confirmed; 0 for not heard. */
  reportedAt: number;
}

/** ur.io is being opened for `networkId` to pay. */
export function proPurchaseStarted(networkId: string, now: number): ProPurchase {
  return { networkId, openedAt: now, reportedAt: 0 };
}

/**
 * ur.io said that a payment for `paidNetworkId` is being confirmed. Another
 * network's changes nothing. The first word counts: the wait is not started
 * over by a page that is loaded again. A payment that was not started here
 * (`purchase` null) is waited for all the same.
 */
export function proPurchaseReported(
  purchase: ProPurchase | null,
  networkId: string,
  paidNetworkId: string,
  now: number,
): ProPurchase | null {
  if (networkId === "" || paidNetworkId !== networkId) return purchase;
  if (purchase?.networkId !== networkId) return { networkId, openedAt: now, reportedAt: now };
  return 0 < purchase.reportedAt ? purchase : { ...purchase, reportedAt: now };
}

function isTime(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value) && 0 <= value;
}

/**
 * The purchase the caller kept, while it is still waited for: null for another
 * network's, for one whose time has passed, and for anything that is no
 * purchase. A clock that was set back does not end the wait, except one that is
 * off by more than the wait itself.
 */
export function proPurchaseFrom(stored: unknown, networkId: string, now: number): ProPurchase | null {
  if (typeof stored !== "object" || stored === null || networkId === "") return null;
  const { networkId: storedNetworkId, openedAt, reportedAt } = stored as Partial<Record<keyof ProPurchase, unknown>>;
  if (storedNetworkId !== networkId || !isTime(openedAt) || !isTime(reportedAt)) return null;
  const since = 0 < reportedAt ? reportedAt : openedAt;
  if (now - since >= PRO_PURCHASE_WAIT_MILLIS || since - now > PRO_PURCHASE_WAIT_MILLIS) return null;
  return { networkId, openedAt, reportedAt };
}

export interface ProStepInput {
  /**
   * What the server last said (hostedProxiesStatusFor); null when it said
   * nothing yet. Never the status of a list that did not come: that one reads as
   * nothing to say, which ends a purchase.
   */
  status: { prompt: HostedProxiesPrompt } | null;
  /** The newest read of the plan failed, or took too long. `status` is then an older word. */
  readFailed: boolean;
  /** proPurchaseFrom of what is kept. */
  purchase: ProPurchase | null;
  /** The user chose "Not now" since the step last could be skipped. */
  notNow: boolean;
  now: number;
}

export interface ProStep {
  step: ProStepName;
  /** "Not now", which goes on to Connect, is offered. */
  canSkip: boolean;
  /**
   * The button that opens ur.io to buy ("Start free trial", "Get Pro") is
   * offered. Never while a purchase is waited for.
   */
  sells: boolean;
  /**
   * "I haven't paid" is offered, which ends the purchase, so that the step sells
   * again at once. It is there from the start for as long as a purchase is waited
   * for, whatever ur.io said of it.
   */
  asksNotPaid: boolean;
  /** When a surface in view reads the plan again, in milliseconds; 0 for not by itself. */
  askAgainMillis: number;
  /** The purchase is over, because the network has what it paid for: forget it. */
  purchaseDone: boolean;
}

function noStep(): ProStep {
  return {
    step: PRO_STEP_NONE,
    canSkip: false,
    sells: false,
    asksNotPaid: false,
    askAgainMillis: 0,
    purchaseDone: false,
  };
}

function purchaseStep(purchase: ProPurchase, now: number): ProStep {
  const step = { ...noStep(), asksNotPaid: true };
  if (purchase.reportedAt === 0) {
    step.step = PRO_STEP_PAYING;
    step.askAgainMillis = PAYING_ASK_MILLIS;
  } else if (now - purchase.reportedAt < PRO_PURCHASE_CONFIRM_MILLIS) {
    step.step = PRO_STEP_CHECKING;
    step.askAgainMillis = CHECKING_ASK_MILLIS;
  } else {
    step.step = PRO_STEP_UNCONFIRMED;
    step.askAgainMillis = UNCONFIRMED_ASK_MILLIS;
  }
  return step;
}

/** What to show between the sign-in and Connect. */
export function proStepFor({ status, readFailed, purchase, notNow, now }: ProStepInput): ProStep {
  // the server's word that there is nothing to say ends a purchase: the
  // network has Pro, or the rule is not in force
  if (status?.prompt === HOSTED_PROXIES_PROMPT_NONE) {
    return { ...noStep(), purchaseDone: purchase !== null };
  }
  const canSkip = status === null || readFailed || status.prompt === HOSTED_PROXIES_PROMPT_GRACE;
  if (purchase) {
    const step = purchaseStep(purchase, now);
    // skipped, it is still waited for
    return canSkip && notNow
      ? { ...noStep(), askAgainMillis: step.askAgainMillis }
      : { ...step, canSkip };
  }
  if (status === null || (canSkip && notNow)) return noStep();
  return {
    ...noStep(),
    step: status.prompt === HOSTED_PROXIES_PROMPT_PRO_REQUIRED ? PRO_STEP_PRO_REQUIRED : PRO_STEP_GRACE,
    canSkip,
    sells: true,
  };
}

/** GET /subscription/stripe/prices, as it arrives, loosely. */
export interface ProPrices {
  currency?: string | null;
  yearly_usd?: number | null;
  yearly_trial_days?: number | null;
  yearly_trial_used?: boolean | null;
  offer_eligible?: boolean | null;
  error?: unknown;
}

/** The balance's `onboarding_offer`, as it arrives, loosely. */
export interface ProWelcomeOffer {
  state?: string | null;
  expires_at?: string | null;
  redeemed_at?: string | null;
  percent_off?: number | null;
  first_year_usd?: number | null;
}

/** The terms' text keys, by what a year of Pro starts with. */
export type ProOfferTermsKey =
  | "plan_terms_yearly"
  | "offer_terms_first_year"
  | "plan_terms_yearly_billed_today"
  | "plan_terms_first_year_billed_today"
  | "";

/** The small line's text keys: the rule beside a free trial, or that the account already had its one. */
export type ProOfferNoteKey = "trial_rule_note" | "trial_used_account_note" | "";

/** The button's text keys. With the welcome offer it says the percent: `{percent}`, ProOffer.percentOff. */
export type ProOfferButtonKey = "start_free_trial" | "get_pro" | "offer_cta_start_trial_percent_off";

/** What a year of Pro costs the network, in the server's numbers. */
export interface ProOffer {
  /** What the plan renews at, a year. */
  yearlyPrice: number;
  /** What the first year costs with the welcome offer; 0 for no offer. */
  firstYearPrice: number;
  /** What the welcome offer takes off the first year, in percent; 0 for no offer, or when the server did not say. */
  percentOff: number;
  /**
   * When the welcome offer ends, in unix epoch milliseconds; 0 for no offer. The
   * offer is issued once and its end never moves. A surface says it as a date
   * and time, with no countdown.
   */
  offerEndTime: number;
  currency: string;
  /** The free trial the year starts with, in days; 0 for none. */
  trialDays: number;
  buttonKey: ProOfferButtonKey;
  /**
   * The text that says the price and the trial; its values come from
   * proOfferTermsValues. "" when the first year's price is not known: checkout
   * takes something off, and the numbers here would not be what it charges.
   */
  termsKey: ProOfferTermsKey;
  /** The small line under the terms: each card and each account gets one free trial. "" for no line. */
  noteKey: ProOfferNoteKey;
}

function price(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) && 0 < value ? value : 0;
}

/** What the welcome offer takes off a year of Pro. */
interface WelcomeTerms {
  firstYearPrice: number;
  percentOff: number;
  endTime: number;
}

const NO_WELCOME: WelcomeTerms = { firstYearPrice: 0, percentOff: 0, endTime: 0 };

function welcomeTerms(offer: ProWelcomeOffer | null | undefined, now: number): WelcomeTerms {
  if (!offer || offer.state !== "active" || offer.redeemed_at) return NO_WELCOME;
  const endTime = typeof offer.expires_at === "string" ? parseRfc3339(offer.expires_at) : null;
  const first = price(offer.first_year_usd);
  if (endTime === null || endTime <= now || first === 0) return NO_WELCOME;
  const percent = price(offer.percent_off);
  return { firstYearPrice: first, percentOff: percent < 100 ? percent : 0, endTime };
}

function yearOfPro(
  yearlyPrice: number,
  currency: string,
  trialDays: number,
  noteKey: ProOfferNoteKey,
  welcome: WelcomeTerms,
): ProOffer {
  const first = 0 < welcome.firstYearPrice;
  const trial = 0 < trialDays;
  let buttonKey: ProOfferButtonKey = trial ? "start_free_trial" : "get_pro";
  if (trial && 0 < welcome.percentOff) buttonKey = "offer_cta_start_trial_percent_off";
  let termsKey: ProOfferTermsKey;
  if (trial) {
    termsKey = first ? "offer_terms_first_year" : "plan_terms_yearly";
  } else {
    termsKey = first ? "plan_terms_first_year_billed_today" : "plan_terms_yearly_billed_today";
  }
  return {
    yearlyPrice,
    firstYearPrice: welcome.firstYearPrice,
    percentOff: welcome.percentOff,
    offerEndTime: welcome.endTime,
    currency,
    trialDays,
    buttonKey,
    termsKey,
    noteKey,
  };
}

/**
 * What a year of Pro costs the network, from the prices the server charges and
 * the network's welcome offer. Null when the prices did not come: the surface
 * then says no price and offers Get Pro all the same.
 */
export function proOfferFor(
  prices: ProPrices | null | undefined,
  onboardingOffer: ProWelcomeOffer | null | undefined,
  now: number,
): ProOffer | null {
  if (!prices || prices.error) return null;
  const yearlyPrice = price(prices.yearly_usd);
  const currency = typeof prices.currency === "string" ? prices.currency : "";
  if (yearlyPrice === 0 || !/^[A-Za-z]{3}$/.test(currency)) return null;
  // the offer counts only where checkout applies it
  const eligible = prices.offer_eligible === true;
  const welcome = eligible ? welcomeTerms(onboardingOffer, now) : NO_WELCOME;
  const trialDays = Math.floor(price(prices.yearly_trial_days));
  let noteKey: ProOfferNoteKey = "";
  if (0 < trialDays) noteKey = "trial_rule_note";
  else if (prices.yearly_trial_used === true) noteKey = "trial_used_account_note";
  const offer = yearOfPro(yearlyPrice, currency.toUpperCase(), trialDays, noteKey, welcome);
  return eligible && welcome.firstYearPrice === 0 ? { ...offer, termsKey: "" } : offer;
}

/**
 * `offer`, which the caller kept, as it stands at `now`: from the moment the
 * welcome offer ends, a year costs its regular price, with the same trial. A
 * surface that stays open looks again at `offerEndTime`.
 */
export function proOfferAt(offer: ProOffer, now: number): ProOffer {
  if (offer.offerEndTime === 0 || now < offer.offerEndTime) return offer;
  return yearOfPro(offer.yearlyPrice, offer.currency, offer.trialDays, offer.noteKey, NO_WELCOME);
}

/** An amount in the reader's language: whole amounts without decimals ("$40"), others with the currency's own. */
export function proOfferPriceText(amount: number, currency: string, language: string): string {
  const whole = Number.isInteger(amount);
  const digits = whole ? { minimumFractionDigits: 0, maximumFractionDigits: 0 } : {};
  try {
    return new Intl.NumberFormat(language, { style: "currency", currency, ...digits }).format(amount);
  } catch {
    return `${amount} ${currency}`;
  }
}

/** The placeholders of the offer's `termsKey`, in the reader's language. */
export function proOfferTermsValues(offer: ProOffer, language: string): Record<string, string> {
  const yearly = proOfferPriceText(offer.yearlyPrice, offer.currency, language);
  const first = proOfferPriceText(offer.firstYearPrice, offer.currency, language);
  const days = String(offer.trialDays);
  switch (offer.termsKey) {
    case "plan_terms_yearly":
      return { days, price: yearly };
    case "offer_terms_first_year":
      return { days, offer_price: first, regular_price: yearly };
    case "plan_terms_yearly_billed_today":
      return { yearly_price: yearly };
    case "plan_terms_first_year_billed_today":
      return { first_year_price: first, yearly_price: yearly };
    default:
      return {};
  }
}
