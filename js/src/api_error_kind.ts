// The kind of an api call's failure, for a page or a worker that calls the
// api with this package's client and no wasm: the TypeScript twin of the Go
// sdk's ApiErrorKindFor (sdk/api_error_kind.go), with the same kinds. Both
// replay test/api_error_kind_vectors.json (SDK-W1). It reads the failure's
// type and fields, never its text.
//
// Every error this package rejects with carries its kind as `apiErrorKind`
// and the server's wait as `retryAfterMillis`, set when it is made, so any
// reader gets the same answer (the wasm's Claim now reads them off a page's
// rejection, SDK-W5):
//
// - IdempotentOperationFailedError, a keyed call's operation that ended
//   without a definitive answer (idempotent_operation.ts): "in_progress" when
//   its last answer was the server's 409 idempotency_in_progress or its last
//   request timed out, since its first copy may still run, else
//   "outcome_unknown" (apiErrorKindOfOperationFailure);
// - URNetworkApiError: a 503 is "retry_shortly"; a 409 idempotency_in_progress
//   (the caller ended the call while another copy ran) "in_progress"; a 409
//   idempotency_answer_not_retained (a repeat of a request that ran, whose
//   answer was too large to keep, which IdempotentOperation hands back as
//   the key's answer) or idempotency_outcome_unknown (a copy ended without an
//   answer, met without an operation) "outcome_unknown", since the request
//   may have run and must not simply be tried again (owner 2026-12-15); a 403
//   sign_in_again (the act asks for a recent sign-in) "not_sent", since the
//   server refused it before any of it ran and signs nobody out;
//   anything else "failed", a call without a key that got no answer and a
//   2xx whose body is not JSON ("parse") included (apiErrorKindOfCallFailure);
// - a client's own token source that refused (a session guard): the call was
//   never sent, and its error is marked "not_sent" (SDK-W6);
// - an Error an sdk promise of the wasm rejected with carries the Go sdk's
//   reading the same way.
//
// apiErrorKindFor reads `apiErrorKind`, "failed" for an error without one, and
// "" for null or undefined. What an app does with each kind:
// - outcome_unknown: the call may or may not have taken effect: re-check the
//   state before saying it failed, and say "couldn't confirm" when it can't
//   tell;
// - in_progress: the same, while its first copy may still run: wait, then
//   re-check;
// - not_sent: refused before it was sent, or until the person signs in again:
//   nothing ran; sign in again;
// - retry_shortly: the server could not take it now: nothing ran; try again
//   after apiErrorRetryAfterMillisFor;
// - list_too_long: a list the Go sdk reads a page at a time (the wasm's
//   getNetworkClients) is longer than it keeps in one list, so it refused the
//   whole list rather than hand on part of it; reading again refuses the same
//   while the list is that long: say the list is too long to show here. Only
//   the wasm makes it; this package's own client never does;
// - failed: any other failure.
//
// This module imports nothing, so the error classes can use its rules.

/** The kind of a failure (sdk ApiErrorKind* constants). */
export type ApiErrorKind = "outcome_unknown" | "in_progress" | "not_sent" | "retry_shortly" | "list_too_long" | "failed";

export const ApiErrorKindOutcomeUnknown = "outcome_unknown";
export const ApiErrorKindInProgress = "in_progress";
export const ApiErrorKindNotSent = "not_sent";
export const ApiErrorKindRetryShortly = "retry_shortly";
export const ApiErrorKindListTooLong = "list_too_long";
export const ApiErrorKindFailed = "failed";

const apiErrorKinds: readonly string[] = [
  ApiErrorKindOutcomeUnknown,
  ApiErrorKindInProgress,
  ApiErrorKindNotSent,
  ApiErrorKindRetryShortly,
  ApiErrorKindListTooLong,
  ApiErrorKindFailed,
];

/** The codes of the server's 409 answers about a keyed request (server router/idempotency.go). */
const idempotencyErrorCodeInProgress = "idempotency_in_progress";
const idempotencyErrorCodeAnswerNotRetained = "idempotency_answer_not_retained";
const idempotencyErrorCodeOutcomeUnknown = "idempotency_outcome_unknown";

/** The code of the server's 403 to an act that asks for a recent sign-in (server session/limited_sign_in.go). */
const signInAgainErrorCode = "sign_in_again";

/** The `code` a JSON refusal body carries, "" for none. */
function refusalCode(body: unknown): string {
  if (body !== null && typeof body === "object") {
    const code = (body as { code?: unknown }).code;
    if (typeof code === "string") {
      return code;
    }
  }
  return "";
}

/**
 * The kind of a keyed operation that failed (IdempotentOperationFailedError),
 * from what its last request got.
 */
export function apiErrorKindOfOperationFailure(last: { status?: number; code?: string; timedOut?: boolean }): ApiErrorKind {
  if ((last.status === 409 && last.code === idempotencyErrorCodeInProgress) || last.timedOut === true) {
    return ApiErrorKindInProgress;
  }
  return ApiErrorKindOutcomeUnknown;
}

/**
 * The kind of a call that failed without a keyed operation's failure
 * (URNetworkApiError): from its kind ("http", "network", "timeout", "parse"),
 * its status and its JSON body.
 */
export function apiErrorKindOfCallFailure(kind: string, status: number, body: unknown): ApiErrorKind {
  if (kind === "http" && status === 503) {
    return ApiErrorKindRetryShortly;
  }
  if (kind === "http" && status === 403 && refusalCode(body) === signInAgainErrorCode) {
    return ApiErrorKindNotSent;
  }
  if (kind === "http" && status === 409) {
    switch (refusalCode(body)) {
      case idempotencyErrorCodeInProgress:
        return ApiErrorKindInProgress;
      case idempotencyErrorCodeAnswerNotRetained:
      case idempotencyErrorCodeOutcomeUnknown:
        // the server cannot give the answer: the request may have run
        return ApiErrorKindOutcomeUnknown;
    }
  }
  return ApiErrorKindFailed;
}

/**
 * Marks `error`, a client's own refusal before sending (its token source
 * threw), as not sent, keeping the error itself so its own fields stay. A
 * value that cannot carry the mark is wrapped in an Error that does.
 */
export function markApiErrorNotSent(error: unknown): unknown {
  if (error !== null && typeof error === "object" && Object.isExtensible(error)) {
    Object.defineProperty(error, "apiErrorKind", { value: ApiErrorKindNotSent, configurable: true, writable: true });
    Object.defineProperty(error, "retryAfterMillis", { value: 0, configurable: true, writable: true });
    return error;
  }
  return markApiErrorNotSent(new Error(typeof error === "string" ? error : "the request was not sent"));
}

/** The kind of `error`, an api call's failure: "" for null or undefined. */
export function apiErrorKindFor(error: unknown): ApiErrorKind | "" {
  if (error === null || error === undefined) {
    return "";
  }
  if (typeof error === "object") {
    const kind = (error as { apiErrorKind?: unknown }).apiErrorKind;
    if (typeof kind === "string" && apiErrorKinds.includes(kind)) {
      return kind as ApiErrorKind;
    }
  }
  return ApiErrorKindFailed;
}

/** The wait the server asked for before another attempt, in milliseconds; 0 for none. */
export function apiErrorRetryAfterMillisFor(error: unknown): number {
  if (error === null || typeof error !== "object") {
    return 0;
  }
  const millis = (error as { retryAfterMillis?: unknown }).retryAfterMillis;
  return typeof millis === "number" && 0 < millis ? millis : 0;
}
