import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// stripeSkipTrialButton replays test/skip_trial_vectors.json, the vectors
// sdk/stripe_skip_trial_test.go replays against the Go twin, so the apps and ur.io
// offer the year without its trial in the same cases.

registerTsResolve();
const { stripeSkipTrialButton } = await import("../src/utils/skip_trial.ts");
const utils = await import("../src/utils/index.ts");

const vectors = JSON.parse(readFileSync(new URL("./skip_trial_vectors.json", import.meta.url), "utf8"));

test("skip trial button vectors", () => {
  assert.deepEqual([...new Set(vectors.map((vector) => vector.want))].sort(), ["", "room", "shown"]);
  for (const vector of vectors) {
    assert.equal(stripeSkipTrialButton(vector.prices, vector.plan, vector.pay_by_card), vector.want, vector.name);
  }
  assert.equal(stripeSkipTrialButton(undefined, "yearly", true), "room", "nothing read yet");
});

test("the skip trial rule is exported from utils", () => {
  assert.equal(utils.stripeSkipTrialButton, stripeSkipTrialButton);
});
