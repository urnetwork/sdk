// Exercise the generated methods as anonymous links even in a signed-in app.
// The synthetic fetch is the entire transport.
import assert from "node:assert/strict";
import { test } from "node:test";
import { registerTsResolve } from "./ts-resolve.ts";

registerTsResolve();
const { createURNetworkApiClient } = await import("../src/client.ts");

test("Team launch links use only the signed token and the separately confirmed choice", async () => {
  const token = "synthetic.test";
  const replies = [
    { ok: true, step: "feedback", answer: "labs", follow_up: "labs", answer_version: "team-2", locale: "ar" },
    { ok: true, answer: "labs", follow_up: "labs", call_available: true },
    { ok: false, error: "invalid" },
    { ok: true },
    { ok: true, step: "feedback", answer: "files", follow_up: "general" },
    { ok: true },
  ];
  const calls: unknown[] = [];
  const client = createURNetworkApiClient({
    baseURL: "https://api.example", token: "synthetic-account", retry: false,
    fetch: async (input, init) => {
      assert.equal(new Headers(init?.headers).get("authorization"), null);
      const url = new URL(String(input));
      calls.push([init?.method ?? "GET", url.pathname + url.search, init?.body ? JSON.parse(String(init.body)) : null]);
      return Response.json(replies.shift());
    },
  });
  const link = await client.onboardingFeedbackToken({ token, job: "labs" });
  assert.equal(link.answer_version, "team-2");
  assert.equal(link.locale, "ar");
  assert.equal(link.follow_up, "labs");
  assert.equal(calls.length, 1);
  const saved = await client.onboardingAnswer({ token, answer: "labs" });
  assert.equal(saved.call_available, true);
  assert.equal(calls.length, 2);
  assert.equal((await client.onboardingAnswerCall({ token, answer: "bill" })).error, "invalid");
  assert.equal((await client.onboardingAnswerCall({ token, answer: "labs" })).ok, true);
  const old = await client.onboardingFeedbackToken({ token, job: "files" });
  assert.equal(old.answer_version, undefined);
  assert.equal((await client.onboardingAnswerCall({ token })).ok, true);
  assert.deepEqual(calls, [
    ["GET", "/onboarding/feedback/synthetic.test?job=labs", null],
    ["POST", "/onboarding/answer", { token, answer: "labs" }],
    ["POST", "/onboarding/answer/call", { token, answer: "bill" }],
    ["POST", "/onboarding/answer/call", { token, answer: "labs" }],
    ["GET", "/onboarding/feedback/synthetic.test?job=files", null],
    ["POST", "/onboarding/answer/call", { token }],
  ]);
});
