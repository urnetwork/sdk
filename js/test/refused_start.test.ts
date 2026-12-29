import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// Replays test/refused_start_vectors.json, the vectors sdk/stripe_refused_start_test.go
// replays against the Go twin: what a plan screen says after a limit refused a purchase,
// and what it asks before a purchase without the refused trial.

registerTsResolve();
const { stripeRefusedStart, stripePayNowQuestion } = await import("../src/utils/refused_start.ts");
const utils = await import("../src/utils/index.ts");

const vectors = JSON.parse(readFileSync(new URL("./refused_start_vectors.json", import.meta.url), "utf8"));
const time = (value?: string) => (value ? new Date(value) : null);

test("refused start vectors", () => {
  for (const { name, error, with_trial, want } of vectors.refused) {
    assert.deepEqual(stripeRefusedStart(error, with_trial), want && { line: want.line, retryAt: time(want.retry_at), trial: want.trial }, name);
  }
  assert.equal(stripeRefusedStart(undefined, true), null);
  const unreadable = stripeRefusedStart({ code: "too_many_attempts", limit: "trial", retry_at: "tomorrow" }, true);
  assert.deepEqual(unreadable, { line: "", retryAt: null, trial: true }, "a time that can't be read is none");
});

test("pay now question vectors", () => {
  for (const { name, refused, price_usd, renewal_usd, now, want } of vectors.questions) {
    assert.deepEqual(
      stripePayNowQuestion(refused && { line: refused.line, retryAt: time(refused.retry_at), trial: refused.trial }, price_usd, renewal_usd, new Date(now)),
      want && { priceUsd: want.price_usd, renewalUsd: want.renewal_usd, firstYear: want.first_year, retryAt: time(want.retry_at) },
      name,
    );
  }
});

test("the refused start rules are exported from utils", () => {
  assert.equal(utils.stripeRefusedStart, stripeRefusedStart);
  assert.equal(utils.stripePayNowQuestion, stripePayNowQuestion);
});
