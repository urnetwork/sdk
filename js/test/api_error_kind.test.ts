import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

registerTsResolve();
const {
  apiErrorKindFor,
  apiErrorRetryAfterMillisFor,
  markApiErrorNotSent,
  IdempotentOperation,
  IdempotentOperationFailedError,
  IDEMPOTENCY_KEY_HEADER,
  URNetworkApiError,
  createURNetworkApiClient,
} = await import("../src/client.ts");

// The TypeScript twin of the sdk's ApiErrorKindFor (src/api_error_kind.ts)
// replays the vectors the Go classifier replays (sdk
// api_error_kind_vectors_test.go), and the keyed operation the manager's api.ts
// carried (src/idempotent_operation.ts) runs one operation per call: its retry
// carries its key, its deadline is never passed, and its failure reads as its
// kind. Every fetch is a fake one; every wait is the fake clock's.

interface Failure {
  keyed?: boolean;
  status?: number;
  code?: string;
  retry_after_seconds?: number;
  timeout?: boolean;
  network?: boolean;
  not_sent?: boolean;
  not_json?: boolean;
}

// The failure as the TypeScript client meets it; null for one it cannot meet.
const failureError = (failure: Failure | null): unknown => {
  if (failure === null) {
    return null;
  }
  if (failure.not_sent) {
    // the client's own token source refused; it is read before an
    // operation's first request, so a keyed one cannot meet it
    return failure.keyed ? undefined : markApiErrorNotSent(new Error("synthetic stale sign-in"));
  }
  const retryAfterMillis = (failure.retry_after_seconds ?? 0) * 1000;
  if (failure.keyed) {
    return new IdempotentOperationFailedError({
      status: failure.status,
      code: failure.status === 409 ? failure.code : undefined,
      retryAfterMillis: failure.status === undefined ? undefined : retryAfterMillis,
      timedOut: failure.timeout === true ? true : undefined,
      error: failure.network ? new TypeError("synthetic fetch failure") : undefined,
    });
  }
  const common = { operationId: "synthetic", method: "POST", url: "https://api.example/synthetic" };
  if (failure.status !== undefined) {
    return new URNetworkApiError({
      ...common,
      kind: "http",
      message: "synthetic",
      status: failure.status,
      body: failure.code ? { error: "synthetic", code: failure.code } : { error: "synthetic" },
      retryAfterMillis,
    });
  }
  if (failure.not_json) {
    return new URNetworkApiError({ ...common, kind: "parse", message: "synthetic", status: 200, body: "<html>synthetic</html>" });
  }
  if (failure.timeout) {
    return new URNetworkApiError({ ...common, kind: "timeout", message: "synthetic" });
  }
  return new URNetworkApiError({ ...common, kind: "network", message: "synthetic" });
};

test("apiErrorKindFor replays the vectors the Go classifier replays", () => {
  const { vectors } = JSON.parse(readFileSync(new URL("./api_error_kind_vectors.json", import.meta.url), "utf8")) as {
    vectors: { name: string; failure: Failure | null; kind: string; retry_after_millis: number }[];
  };
  let replayed = 0;
  for (const v of vectors) {
    const error = failureError(v.failure);
    if (error === undefined) {
      continue;
    }
    replayed += 1;
    assert.equal(apiErrorKindFor(error), v.kind, v.name);
    assert.equal(apiErrorRetryAfterMillisFor(error), v.retry_after_millis, v.name);
  }
  assert.ok(20 <= replayed, `replayed ${replayed} vectors`);
});

test("apiErrorKindFor reads the kind the wasm set on its Error as it is", () => {
  const rejected = Object.assign(new Error("synthetic"), { apiErrorKind: "not_sent", retryAfterMillis: 0 });
  assert.equal(apiErrorKindFor(rejected), "not_sent");
  const busy = Object.assign(new Error("synthetic"), { apiErrorKind: "retry_shortly", retryAfterMillis: 2000 });
  assert.equal(apiErrorKindFor(busy), "retry_shortly");
  assert.equal(apiErrorRetryAfterMillisFor(busy), 2000);
  assert.equal(apiErrorKindFor(new Error("a page's own")), "failed");
  assert.equal(apiErrorKindFor(undefined), "");
});

// A fake clock: now advances only by its sleeps, by `overshoot` more than
// asked, as a hidden tab's late timer does.
const fakeClock = (overshoot = 0) => {
  const clock = {
    time: 0,
    sleeps: [] as number[],
    now: () => clock.time,
    sleep: async (millis: number) => {
      clock.sleeps.push(millis);
      clock.time += millis + overshoot;
    },
  };
  return clock;
};

const settings = { timeoutMillis: 60_000, retryIntervalMillis: 1000, retryMaxIntervalMillis: 10_000 };

// Answers each request with the next of `answers`: a Response, or an error
// to throw (no answer). Records each request's key.
const fakeFetch = (answers: (Response | Error)[]) => {
  const keys: (string | null)[] = [];
  const fetchImpl = async (_input: string | URL | Request, init?: RequestInit) => {
    keys.push(new Headers(init?.headers).get(IDEMPOTENCY_KEY_HEADER));
    const answer = answers.shift();
    if (answer === undefined) {
      throw new Error("no answer scripted");
    }
    if (answer instanceof Error) {
      throw answer;
    }
    return answer;
  };
  return { keys, fetchImpl };
};

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });

test("an operation retries a lost answer with its key, and a new operation carries a new key", async () => {
  const { keys, fetchImpl } = fakeFetch([new TypeError("synthetic fetch failure"), json(200, { ok: true }), json(200, { ok: true })]);
  const clock = fakeClock();
  const operation = new IdempotentOperation(settings, clock);
  const response = await operation.post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl);
  assert.equal(response.status, 200);
  await new IdempotentOperation(settings, clock).post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl);
  assert.equal(keys.length, 3);
  assert.ok(keys[0]);
  assert.equal(keys[1], keys[0]);
  assert.notEqual(keys[2], keys[0]);
});

test("an operation whose copy is in progress past its deadline fails in progress, with the server's wait", async () => {
  const { keys, fetchImpl } = fakeFetch([json(409, { error: "synthetic", code: "idempotency_in_progress" }, { "Retry-After": "3600" })]);
  const operation = new IdempotentOperation(settings, fakeClock());
  await assert.rejects(
    operation.post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl),
    (error: unknown) => {
      assert.ok(error instanceof IdempotentOperationFailedError);
      assert.equal(apiErrorKindFor(error), "in_progress");
      assert.equal(apiErrorRetryAfterMillisFor(error), 3_600_000);
      return true;
    },
  );
  assert.equal(keys.length, 1);
});

test("an operation the server says ended without an answer fails at once, its outcome unknown", async () => {
  const { keys, fetchImpl } = fakeFetch([json(409, { error: "synthetic", code: "idempotency_outcome_unknown" })]);
  await assert.rejects(
    new IdempotentOperation(settings, fakeClock()).post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl),
    (error: unknown) => apiErrorKindFor(error) === "outcome_unknown",
  );
  assert.equal(keys.length, 1);
});

// The manager's WEB-9: a timer that fires late must not send a request after
// the deadline.
test("an operation sends nothing after its deadline, however late its timer fires", async () => {
  const { keys, fetchImpl } = fakeFetch([new TypeError("synthetic fetch failure"), json(200, { ok: true })]);
  const operation = new IdempotentOperation(settings, fakeClock(120_000));
  await assert.rejects(
    operation.post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl),
    (error: unknown) => apiErrorKindFor(error) === "outcome_unknown",
  );
  assert.equal(keys.length, 1);
});

test("a keyed client call carries its key, retries a lost answer with it, and a busy server reads as retry_shortly", async () => {
  const { keys, fetchImpl } = fakeFetch([
    new TypeError("synthetic fetch failure"),
    json(200, { result: "synthetic" }),
    json(503, { error: "synthetic", code: "idempotency_unavailable" }, { "Retry-After": "1" }),
  ]);
  const client = createURNetworkApiClient({
    baseURL: "https://api.example",
    token: "synthetic-token",
    fetch: fetchImpl,
    idempotentOperationSettings: { timeoutMillis: 60_000, retryIntervalMillis: 1, retryMaxIntervalMillis: 1 },
  });
  const answer = await client.request<{ result: string }>(
    { method: "POST", path: "/synthetic", body: {} },
    { idempotent: true },
  );
  assert.equal(answer.result, "synthetic");
  assert.equal(keys.length, 2);
  assert.ok(keys[0]);
  assert.equal(keys[1], keys[0]);

  await assert.rejects(
    client.request({ method: "POST", path: "/synthetic", body: {} }, { idempotent: true }),
    (error: unknown) => {
      assert.ok(error instanceof URNetworkApiError);
      assert.equal(apiErrorKindFor(error), "retry_shortly");
      assert.equal(apiErrorRetryAfterMillisFor(error), 1000);
      return true;
    },
  );
  assert.equal(keys.length, 3);
  assert.notEqual(keys[2], keys[0]);
});

// The root cause of SDK-W6: a token source that refused (ur.io's session guard
// throws stale_sign_in) rejected the call with its own error, which read as
// "failed", so a page said the action failed when nothing was sent. The call
// now rejects with that error marked not sent, and nothing is sent.
test("a call the client's own token source refused reads as not sent", async () => {
  const { keys, fetchImpl } = fakeFetch([json(200, { result: "synthetic" })]);
  class StaleSignIn extends Error {
    readonly code = "stale_sign_in";
  }
  const client = createURNetworkApiClient({
    baseURL: "https://api.example",
    token: async () => {
      throw new StaleSignIn("synthetic stale sign-in");
    },
    fetch: fetchImpl,
  });
  for (const options of [undefined, { idempotent: true }]) {
    await assert.rejects(client.request({ method: "POST", path: "/synthetic", body: {} }, options), (error: unknown) => {
      // the source's own error, its fields kept
      assert.ok(error instanceof StaleSignIn);
      assert.equal(error.code, "stale_sign_in");
      assert.equal(apiErrorKindFor(error), "not_sent");
      assert.equal(apiErrorRetryAfterMillisFor(error), 0);
      return true;
    });
  }
  assert.equal(keys.length, 0);

  // a source that throws something that is not an object still reads so
  const thrower = createURNetworkApiClient({
    baseURL: "https://api.example",
    token: () => {
      throw "synthetic refusal";
    },
    fetch: fetchImpl,
  });
  await assert.rejects(thrower.request({ method: "GET", path: "/synthetic" }), (error: unknown) => {
    assert.equal(apiErrorKindFor(error), "not_sent");
    return true;
  });
  assert.equal(keys.length, 0);
});

// SDK-W7: an operation built with a kept key sends that key, for a request the
// app resumes; a new operation draws its own.
test("an operation built with a kept key sends it", async () => {
  const { keys, fetchImpl } = fakeFetch([new TypeError("synthetic fetch failure"), json(200, { ok: true }), json(200, { ok: true })]);
  const kept = "00000000-0000-4000-8000-0000000000a1";
  const operation = new IdempotentOperation(settings, fakeClock(), kept);
  assert.equal(operation.key, kept);
  await operation.post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl);
  await new IdempotentOperation(settings, fakeClock()).post("https://api.example/synthetic", { method: "POST", body: "{}" }, fetchImpl);
  assert.deepEqual(keys.slice(0, 2), [kept, kept]);
  assert.notEqual(keys[2], kept);
  assert.throws(() => new IdempotentOperation(settings, fakeClock(), ""));
});
