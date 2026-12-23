/**
 * Paying for the year at once, without its free trial: whether a plan screen has
 * the second button "Skip the trial and pay now".
 *
 * This is the TypeScript twin of `sdk/stripe_skip_trial.go`: `stripeSkipTrialButton`
 * is Go's `StripeSkipTrialButton`. The Go version is what the apps bind; this is
 * what the web imports. test/skip_trial_vectors.json holds the vectors both test
 * suites replay.
 */

/**
 * "": no button, and no room for one. "room": no button, and its room stays empty,
 * so that nothing on the screen moves when it comes. "shown": the button, with the
 * line that names today's charge.
 */
export type StripeSkipTrialButton = "" | "room" | "shown";

/** The fields of GET /subscription/stripe/prices the button depends on. */
export interface StripeSkipTrialPrices {
  yearly_trial_days?: number;
  /** absent from an older server, which starts the trial whatever is asked of it */
  yearly_skip_trial?: boolean;
  error?: unknown;
}

/**
 * The button stands beside the free trial of the yearly plan, paid by card, on a
 * server that can leave the trial out. With the monthly plan or with crypto nothing
 * starts a trial, and while the prices are on their way (null) it isn't known: its
 * room is kept. An account that gets no trial pays at once with the main button.
 */
export function stripeSkipTrialButton(
  prices: StripeSkipTrialPrices | null | undefined,
  plan: string,
  payByCard: boolean,
): StripeSkipTrialButton {
  if (!prices) return "room";
  if (prices.error || !(0 < (prices.yearly_trial_days ?? 0)) || prices.yearly_skip_trial !== true) return "";
  return plan === "yearly" && payByCard ? "shown" : "room";
}
