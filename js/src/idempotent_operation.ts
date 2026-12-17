// One keyed api operation, for a page or a worker that calls the api with
// this package's client and no wasm: the TypeScript twin of connect's
// IdempotentOperation (api_idempotency.go), moved here from the web manager's
// api.ts (SDK-W1). CODESTYLE's "Idempotent API requests" governs it.
//
// The app decides where an operation starts: one per action it starts, such
// as a person's tap. A person who tries again starts a new operation, with a
// new key, even when the request is the same. The one exception is a request
// the app resumes because its earlier operation never got a definitive answer
// (a sign-up, sign_up_resume.ts): it is built with the key it kept (SDK-W7),
// for the same body, within the server's record of the key. Inside its operation, a request
// whose outcome is unknown (no answer, an answer that did not arrive whole,
// or the server's 409 idempotency_in_progress) is sent again with the same
// key, until the operation's deadline. Any other answer ends the operation
// and goes to the caller: a success, a final refusal, or an answer the server
// does not keep for the key (a refused credential, a rate limit, a server
// error). At the deadline, or on the server's 409
// idempotency_outcome_unknown, the operation has failed with its outcome
// unknown: it rejects with IdempotentOperationFailedError, and nothing is sent
// for it again. A request is never started past the deadline, however late a
// timer fires (the manager's WEB-9). Two requests in flight never share a
// key. A server that does not deduplicate ignores the key.
//
// A browser sends the key's header only after the api's CORS preflight allows
// it, and refuses the request otherwise: send keys only to an api whose CORS
// allows X-UR-Idempotency-Key.

import type { FetchLike } from "./utils/fetch_retry";
import { apiErrorKindOfOperationFailure } from "./api_error_kind";
import type { ApiErrorKind } from "./api_error_kind";

/** The header the key is sent in. The server also takes the IETF draft's
 * Idempotency-Key; URnetwork's clients send this one. */
export const IDEMPOTENCY_KEY_HEADER = "X-UR-Idempotency-Key";

/** Tunables of an operation. */
export interface IdempotentOperationSettings {
  /**
   * How long an operation runs, its retries included, in milliseconds from
   * its start: a minute, as the Go sdk's keyed calls and the server's claim of
   * a key's first copy, and well before the server's shortest record of an
   * answer (5 minutes). At its end the operation has failed. Non-positive
   * ends it at its first outcome that is unknown.
   */
  timeoutMillis: number;
  /**
   * The first wait before a retry, in milliseconds, doubled per retry up to
   * retryMaxIntervalMillis. A longer Retry-After from the server is waited
   * instead. Non-positive makes no retry: the first outcome that is unknown
   * fails the operation.
   */
  retryIntervalMillis: number;
  /** The longest wait between retries, unless the server asks for longer. */
  retryMaxIntervalMillis: number;
}

/** A new instance on every call. */
export function defaultIdempotentOperationSettings(): IdempotentOperationSettings {
  return {
    timeoutMillis: 60 * 1000,
    // the server answers a copy in progress with Retry-After: 1
    retryIntervalMillis: 1000,
    retryMaxIntervalMillis: 10 * 1000,
  };
}

/** What an answer means for its operation. */
export type IdempotencyOutcome =
  // a success or a final refusal (one the caller discards included): the
  // key's answer, which ends the operation
  | "answered"
  // an answer the server does not keep for the key (a refused credential, a
  // payment quote, a rate limit, a server error): the call returns it
  | "notFinal"
  // no answer yet (no status, or another copy in progress): retry with the key
  | "unknown"
  // the server cannot tell: a copy of the request ended without an answer
  | "outcomeLost";

/**
 * The outcome of an answer with `status` (null for no answer) and, for a 409,
 * the `code` of its JSON body, as the server keeps answers for a key (connect
 * idempotencyOutcomeOf): a status it keeps is an answer, and one it gives
 * back for a retry is not final.
 */
export function idempotencyOutcomeOf(status: number | null, code: string | null): IdempotencyOutcome {
  if (status === null) return "unknown";
  if (status === 409) {
    switch (code) {
      case "idempotency_in_progress":
        return "unknown";
      case "idempotency_answer_not_retained":
        // it ran, and does not run again under the key
        return "answered";
      case "idempotency_outcome_unknown":
        return "outcomeLost";
    }
    // the handler's own conflict
    return "notFinal";
  }
  if (status < 200) return "notFinal";
  if (status < 400) return "answered";
  if ([401, 402, 403, 408, 412, 425, 429].includes(status)) return "notFinal";
  if (status < 500) return "answered";
  return "notFinal";
}

/** What the last request of an operation that failed got. */
export interface IdempotentOperationLastOutcome {
  /** the answer's status, absent when it got none */
  status?: number;
  /** the `code` of a 409 answer's JSON body */
  code?: string;
  /** the answer's Retry-After, in milliseconds */
  retryAfterMillis?: number;
  /** the request timed out with no answer, so it may still run */
  timedOut?: boolean;
  /** the error the request failed with, when it got no answer */
  error?: unknown;
}

/** The message of an operation that failed with its outcome unknown. */
export const IDEMPOTENT_OPERATION_FAILED_MESSAGE =
  "The request may or may not have completed. Check before trying again.";

/**
 * The operation ended without a definitive answer: its deadline passed while
 * the outcome was unknown, or the server answered that it cannot know it.
 * The request may or may not have taken effect. apiErrorKindFor reads it as
 * "in_progress" when its last answer was another copy in progress or its last
 * request timed out, else "outcome_unknown", as `apiErrorKind`, and the
 * server's last Retry-After as `retryAfterMillis`. The message is for a log,
 * never for display.
 */
export class IdempotentOperationFailedError extends Error {
  readonly lastOutcome: IdempotentOperationLastOutcome;
  /** the failure's kind (api_error_kind.ts) */
  readonly apiErrorKind: ApiErrorKind;
  /** the last answer's Retry-After, in milliseconds; 0 for none */
  readonly retryAfterMillis: number;

  constructor(lastOutcome: IdempotentOperationLastOutcome = {}) {
    super(IDEMPOTENT_OPERATION_FAILED_MESSAGE);
    this.name = "IdempotentOperationFailedError";
    this.lastOutcome = lastOutcome;
    this.apiErrorKind = apiErrorKindOfOperationFailure(lastOutcome);
    this.retryAfterMillis = 0 < (lastOutcome.retryAfterMillis ?? 0) ? (lastOutcome.retryAfterMillis as number) : 0;
  }
}

/** The clock an operation reads its deadline from and waits on. */
export interface IdempotentOperationClock {
  /** monotonic milliseconds */
  now: () => number;
  sleep: (millis: number) => Promise<void>;
}

/** The real clock; tests pass their own. */
export const idempotentOperationClock: IdempotentOperationClock = {
  now: () => performance.now(),
  sleep: (millis) =>
    new Promise<void>((resolve) => {
      setTimeout(() => resolve(), millis);
    }),
};

/** A new key: 128 random bits written as a UUID. */
export function newIdempotencyKey(): string {
  if (typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/** The `code` of a refusal's JSON body, null when it has none. */
function idempotencyRefusalCode(body: string): string | null {
  try {
    const parsed: unknown = JSON.parse(body);
    if (parsed !== null && typeof parsed === "object" && "code" in parsed) {
      const code = (parsed as { code: unknown }).code;
      return typeof code === "string" ? code : null;
    }
  } catch {
    // not JSON: the handler's own answer
  }
  return null;
}

/** The wait an answer's Retry-After asks for, in milliseconds; 0 without one. */
export function retryAfterMillisOf(response: Response): number {
  const seconds = Number(response.headers.get("Retry-After"));
  return Number.isFinite(seconds) && 0 < seconds ? seconds * 1000 : 0;
}

/**
 * One operation an app started, with a key of its own (see the file comment).
 * It sends one request at a time. `key` is a key the app kept from an earlier
 * operation that never got a definitive answer, to resume it (SDK-W7): only
 * for the same request body, and only within the server's record of the key
 * (5 minutes from its first copy); left out, the operation draws a new key.
 * Its deadline starts at its own start either way.
 */
export class IdempotentOperation {
  readonly key: string;
  private readonly settings: IdempotentOperationSettings;
  private readonly clock: IdempotentOperationClock;
  /** the operation fails when the clock reaches this */
  private readonly deadline: number;
  private inFlight = false;
  private ended = false;

  constructor(
    settings: IdempotentOperationSettings = defaultIdempotentOperationSettings(),
    clock: IdempotentOperationClock = idempotentOperationClock,
    key?: string,
  ) {
    if (key !== undefined && key === "") {
      throw new Error("a kept key is not empty");
    }
    this.settings = settings;
    this.clock = clock;
    this.key = key ?? newIdempotencyKey();
    this.deadline = clock.now() + settings.timeoutMillis;
  }

  /**
   * Sends the POST with the operation's key, and sends it again with the same
   * key while its outcome is unknown, until the deadline. Resolves to the
   * answer that ends the operation, its body unread; rejects with
   * IdempotentOperationFailedError when the operation failed with its outcome
   * unknown. No request outlives the deadline, and none starts after it. A
   * request that gets no answer within `attemptTimeoutMillis` (when positive)
   * is one whose outcome is unknown. A caller's abort (init.signal) ends the
   * operation with the abort's error. The body must be sendable again (a
   * string, not a stream).
   */
  async post(
    url: string,
    init: RequestInit,
    fetchImpl: FetchLike = (input, requestInit) => globalThis.fetch(input, requestInit),
    attemptTimeoutMillis = 0,
  ): Promise<Response> {
    if (this.ended) throw new Error("the operation already ended");
    if (this.inFlight) throw new Error("a request of the operation is in flight");
    this.inFlight = true;
    try {
      let retryInterval = this.settings.retryIntervalMillis;
      let lastOutcome: IdempotentOperationLastOutcome = {};
      for (;;) {
        if (0 < this.settings.timeoutMillis && this.deadline <= this.clock.now()) {
          // a late timer: the deadline passed while the operation waited
          this.ended = true;
          throw new IdempotentOperationFailedError(lastOutcome);
        }
        const headers = new Headers(init.headers);
        headers.set(IDEMPOTENCY_KEY_HEADER, this.key);
        const attempt = new AbortController();
        let timedOut = false;
        const abort = () => attempt.abort();
        const timeout = () => {
          timedOut = true;
          attempt.abort();
        };
        init.signal?.addEventListener("abort", abort);
        if (init.signal?.aborted) attempt.abort();
        const remaining = Math.max(0, this.deadline - this.clock.now());
        const budget =
          0 < this.settings.timeoutMillis
            ? 0 < attemptTimeoutMillis
              ? Math.min(remaining, attemptTimeoutMillis)
              : remaining
            : attemptTimeoutMillis;
        const timer = 0 < budget ? setTimeout(timeout, budget) : undefined;
        let response: Response | null = null;
        try {
          response = await fetchImpl(url, { ...init, headers, signal: attempt.signal });
          // the body is part of the answer: one that does not arrive whole is
          // no answer, and the clone leaves the body for the caller
          const body = await response.clone().text();
          lastOutcome = {
            status: response.status,
            retryAfterMillis: retryAfterMillisOf(response),
            code: response.status === 409 ? (idempotencyRefusalCode(body) ?? undefined) : undefined,
          };
        } catch (error) {
          if (init.signal?.aborted) throw error;
          response = null;
          lastOutcome = { error, timedOut };
        } finally {
          clearTimeout(timer);
          init.signal?.removeEventListener("abort", abort);
        }
        switch (idempotencyOutcomeOf(lastOutcome.status ?? null, lastOutcome.code ?? null)) {
          case "answered":
          case "notFinal":
            this.ended = true;
            return response as Response;
          case "outcomeLost":
            this.ended = true;
            throw new IdempotentOperationFailedError(lastOutcome);
        }
        // unknown: send again with the same key while the deadline allows
        const wait = Math.max(retryInterval, lastOutcome.retryAfterMillis ?? 0);
        if (retryInterval <= 0 || this.settings.timeoutMillis <= 0 || this.deadline <= this.clock.now() + wait) {
          this.ended = true;
          throw new IdempotentOperationFailedError(lastOutcome);
        }
        await this.clock.sleep(wait);
        if (init.signal?.aborted) {
          this.ended = true;
          throw new Error("the request was aborted");
        }
        retryInterval = Math.min(2 * retryInterval, Math.max(retryInterval, this.settings.retryMaxIntervalMillis));
      }
    } finally {
      this.inFlight = false;
    }
  }
}
