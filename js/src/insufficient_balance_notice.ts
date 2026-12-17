// The quiet time of the out of data notice (the apps' insufficient balance
// notice): the notice that says the account is out of data, or a paying
// account is at a data limit. Near the end of the data the notice comes and
// goes, as data that open contracts give back clears the refusal for a while
// and gets used up. So a notice that comes back within the quiet time (10
// minutes) of the last one going away shows again without alerting (owner,
// 2026-12-04): no pop-up, no sound. Every other notice alerts: the first one,
// one after the quiet time, and the first one after 00:00 UTC (when the free
// data refreshes) since the last one went away, so each day's new run out is
// announced.
//
// This is the TypeScript twin of `sdk/insufficient_balance_notice.go`, for
// the browser extension, which runs without the Go sdk. The two must stay in
// step, and test/insufficient_balance_notice_vectors.json holds the vectors
// both test suites replay. The Go version reads a monotonic clock too, since
// the apps keep the time in memory; a caller here keeps the time it stores
// across restarts (a service worker's), so it reads the wall clock alone, and
// a clock set back since the notice went away alerts.

/** A notice back within this long of the last one going away is quiet, in ms. */
export const INSUFFICIENT_BALANCE_NOTICE_QUIET_TIME_MS = 10 * 60 * 1000;

const DAY_MS = 24 * 60 * 60 * 1000;

/**
 * Whether a notice that goes up at `now` alerts, the last one having gone away
 * at `removeTime` (both ms since the epoch), or null when none went away yet.
 * False shows it without alerting.
 */
export function insufficientBalanceNoticeAlerts(
  removeTime: number | null,
  now: number,
  quietTimeMs: number = INSUFFICIENT_BALANCE_NOTICE_QUIET_TIME_MS,
): boolean {
  if (removeTime === null) {
    return true;
  }
  const elapsed = now - removeTime;
  // a clock set back says nothing about the time between
  if (elapsed < 0 || quietTimeMs <= elapsed) {
    return true;
  }
  // the free data refreshes at 00:00 UTC: a run out on a new day is new
  return Math.floor(now / DAY_MS) !== Math.floor(removeTime / DAY_MS);
}
