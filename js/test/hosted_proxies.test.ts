import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerTsResolve } from "./ts-resolve.ts";

// What is said about hosted proxies once they are part of Pro replays
// test/hosted_proxies_vectors.json, the vectors
// sdk/hosted_proxies_status_test.go replays against the Go twin, so the two
// cannot drift apart.

registerTsResolve();
const hosted = await import("../src/utils/hosted_proxies.ts");
const { proFeaturesStatusFor, ...features } = await import("../src/utils/pro_features.ts");
const utils = await import("../src/utils/index.ts");
const client = await import("../src/client.ts");

const { hostedProxiesStatusFor, hostedProxiesStatusForRefusal } = hosted;

const vectors = JSON.parse(readFileSync(new URL("./hosted_proxies_vectors.json", import.meta.url), "utf8"));

// The wire strings are the server's and the Go sdk's.
test("hosted proxies constants", () => {
  assert.deepEqual(
    {
      HOSTED_PROXIES_INCLUDED: hosted.HOSTED_PROXIES_INCLUDED,
      HOSTED_PROXIES_GRACE: hosted.HOSTED_PROXIES_GRACE,
      HOSTED_PROXIES_PRO_REQUIRED: hosted.HOSTED_PROXIES_PRO_REQUIRED,
      HOSTED_PROXIES_PROMPT_NONE: hosted.HOSTED_PROXIES_PROMPT_NONE,
      HOSTED_PROXIES_PROMPT_GRACE: hosted.HOSTED_PROXIES_PROMPT_GRACE,
      HOSTED_PROXIES_PROMPT_PRO_REQUIRED: hosted.HOSTED_PROXIES_PROMPT_PRO_REQUIRED,
      HOSTED_PROXIES_ENTRY_UNCHANGED: hosted.HOSTED_PROXIES_ENTRY_UNCHANGED,
      HOSTED_PROXIES_ENTRY_SITE: hosted.HOSTED_PROXIES_ENTRY_SITE,
      HOSTED_PROXIES_ENTRY_UPGRADE: hosted.HOSTED_PROXIES_ENTRY_UPGRADE,
      HOSTED_PROXIES_EMBED_ADDRESS: hosted.HOSTED_PROXIES_EMBED_ADDRESS,
      AUTH_NETWORK_CLIENT_REASON_PROXY_PRO_REQUIRED: hosted.AUTH_NETWORK_CLIENT_REASON_PROXY_PRO_REQUIRED,
      PRO_FEATURES_PROMPT_STOPPED_GRACE: features.PRO_FEATURES_PROMPT_STOPPED_GRACE,
      PRO_FEATURES_PROMPT_HOSTED_PROXIES_GRACE: features.PRO_FEATURES_PROMPT_HOSTED_PROXIES_GRACE,
      PRO_FEATURES_PROMPT_HOSTED_PROXIES_PRO_REQUIRED: features.PRO_FEATURES_PROMPT_HOSTED_PROXIES_PRO_REQUIRED,
    },
    {
      HOSTED_PROXIES_INCLUDED: "included",
      HOSTED_PROXIES_GRACE: "grace",
      HOSTED_PROXIES_PRO_REQUIRED: "pro_required",
      HOSTED_PROXIES_PROMPT_NONE: "",
      HOSTED_PROXIES_PROMPT_GRACE: "grace",
      HOSTED_PROXIES_PROMPT_PRO_REQUIRED: "pro_required",
      HOSTED_PROXIES_ENTRY_UNCHANGED: "",
      HOSTED_PROXIES_ENTRY_SITE: "site",
      HOSTED_PROXIES_ENTRY_UPGRADE: "upgrade",
      HOSTED_PROXIES_EMBED_ADDRESS: "support@ur.io",
      AUTH_NETWORK_CLIENT_REASON_PROXY_PRO_REQUIRED: "proxy_pro_required",
      PRO_FEATURES_PROMPT_STOPPED_GRACE: "stopped_grace",
      PRO_FEATURES_PROMPT_HOSTED_PROXIES_GRACE: "hosted_proxies_grace",
      PRO_FEATURES_PROMPT_HOSTED_PROXIES_PRO_REQUIRED: "hosted_proxies_pro_required",
    },
  );
});

test("the utils index exports the hosted proxies rule", () => {
  assert.equal(utils.hostedProxiesStatusFor, hostedProxiesStatusFor);
  assert.equal(utils.hostedProxiesStatusForRefusal, hostedProxiesStatusForRefusal);
});

test("hosted proxies status vectors", () => {
  assert.ok(vectors.status.length > 0);
  for (const { name, result, want } of vectors.status) {
    const expected = {
      prompt: want.prompt,
      endTime: want.end_time,
      partOfPro: want.part_of_pro,
      entry: want.entry,
      embedAddress: want.embed_address,
    };
    assert.deepEqual(hostedProxiesStatusFor(result), expected, name);
    const status = proFeaturesStatusFor(result);
    assert.deepEqual(status.hostedProxies, expected, `${name}: the notice's`);
    assert.equal(status.proxyCount, want.proxy_count, `${name}: proxies`);
    assert.equal(status.prompt, want.notice_prompt, `${name}: the notice`);
  }
});

test("hosted proxies refusal vectors", () => {
  assert.ok(vectors.refusal.length > 0);
  for (const { name, error, want } of vectors.refusal) {
    assert.deepEqual(
      hostedProxiesStatusForRefusal(error),
      {
        prompt: want.prompt,
        endTime: 0,
        partOfPro: want.part_of_pro,
        entry: want.entry,
        embedAddress: want.embed_address,
      },
      name,
    );
  }
});

// The web hands over whatever the server sent: a date it cannot read promises
// nothing, and nulls read as absent.
test("hosted proxies status tolerates an unreadable date and nulls", () => {
  for (const end of ["next month", "2030-01-31", null, 1896080400000]) {
    const status = hostedProxiesStatusFor({
      plan: { pro: false, hosted_proxies: "grace", hosted_proxies_end_time: end as never },
    });
    assert.equal(status.prompt, "", String(end));
    assert.equal(status.endTime, 0, String(end));
  }
  assert.equal(hostedProxiesStatusFor({ plan: null }).partOfPro, false);
  assert.equal(hostedProxiesStatusFor({ plan: { hosted_proxies: null } }).partOfPro, false);
  assert.equal(hostedProxiesStatusForRefusal(undefined).prompt, "");
});

// The browser extension's service worker imports the client entry alone, so the
// rule and its names are there too, the same ones as the package root's.
test("the client entry exports the whole rule", () => {
  for (const [name, value] of Object.entries(hosted)) {
    assert.equal((client as Record<string, unknown>)[name], value, name);
    assert.equal((utils as Record<string, unknown>)[name], value, name);
  }
});
