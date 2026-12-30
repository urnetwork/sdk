/**
 * A card purchase that the server refused to start because one of its limits was
 * reached: what a plan screen says, and the question that "Skip the trial and pay now"
 * asks once a free trial was refused.
 *
 * This is the TypeScript twin of `sdk/stripe_refused_start.go`, whose comment says why:
 * `stripeRefusedStart` is Go's `StripeCheckoutRefusedStart` and
 * `StripePaymentSheetRefusedStart`, and `stripePayNowQuestion` is what Go's
 * `Api.StripePayNowQuestion` answers for the refused start it keeps. On the web the page
 * keeps it. test/refused_start_vectors.json holds the vectors both test suites replay.
 */

/** The error of POST /stripe/create-checkout-session and /subscription/stripe/payment-sheet. */
export interface StripeStartError {
  code?: string;
  message?: string;
  /** "trial" or "general"; absent for any other refusal and from an older server */
  limit?: string;
  /** RFC 3339, on a full minute */
  retry_at?: string;
}

/** What a plan screen does after a limit refused to start a purchase. Nothing was charged. */
export interface StripeRefusedStart {
  /**
   * "trial": the free trial was started too often (trial_refused_try_after, with
   * retryAt). "general": every card purchase is refused until then
   * (purchase_refused_try_after, with retryAt). "": the screen's own line for a purchase
   * that didn't start.
   */
  line: "" | "trial" | "general";
  /** when it can be started again; null when the server didn't say */
  retryAt: Date | null;
  /** the purchase was the free trial's, so paying without it asks first */
  trial: boolean;
}

/**
 * The question before a purchase without the free trial, once the trial was refused:
 * trial_refused_pay_title, with trial_refused_wait and trial_refused_pay_now.
 */
export interface StripePayNowQuestion {
  /** what is charged today: in the title, the text and the button */
  priceUsd: number;
  /** what every later year costs */
  renewalUsd: number;
  /**
   * priceUsd is the first year's alone, so the text names both prices
   * (trial_refused_pay_charge_offer in place of trial_refused_pay_charge)
   */
  firstYear: boolean;
  /**
   * when the free trial can be started again (trial_refused_pay_time); null when it isn't
   * known or has come, for no such line
   */
  retryAt: Date | null;
}

const LIMIT_CODES = new Set(["too_many_attempts", "rate_limited"]);
const CENT_USD = 0.01;

/**
 * The refusal of a purchase start by a limit, null for any other error. `withTrial` is
 * whether the purchase was the yearly plan's with its free trial.
 */
export function stripeRefusedStart(
  error: StripeStartError | null | undefined,
  withTrial: boolean,
): StripeRefusedStart | null {
  if (!error || (!error.limit && !LIMIT_CODES.has(error.code ?? ""))) return null;
  const time = error.retry_at ? new Date(error.retry_at) : null;
  const retryAt = time && !Number.isNaN(time.getTime()) ? time : null;
  const line = retryAt && (error.limit === "trial" || error.limit === "general") ? error.limit : "";
  return { line, retryAt, trial: withTrial };
}

/**
 * The question that a purchase without the trial asks after `refused`; null when no
 * trial was refused, and the purchase starts at once. `priceUsd` is what the screen says
 * is charged today, and `renewalUsd` what every later year costs. A time that has passed
 * at `now` isn't named.
 */
export function stripePayNowQuestion(
  refused: StripeRefusedStart | null | undefined,
  priceUsd: number,
  renewalUsd: number,
  now: Date = new Date(),
): StripePayNowQuestion | null {
  if (!refused?.trial) return null;
  const retryAt = refused.retryAt && now < refused.retryAt ? refused.retryAt : null;
  return { priceUsd, renewalUsd, firstYear: CENT_USD / 2 < renewalUsd - priceUsd, retryAt };
}
