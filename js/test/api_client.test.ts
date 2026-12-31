import { test } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { registerTsResolve } from "./ts-resolve.ts";

registerTsResolve();
const {
  createURNetworkApiClient,
  URNetworkApiClient,
  URNetworkApiError,
  URNetworkAPI,
  DEFAULT_API_BASE_URL,
} = await import("../src/client.ts");

// the generated client against a recording fetch — never the live api

interface Recorded {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: unknown;
}

const json = (status: number, body: unknown, init: ResponseInit = {}) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
    ...init,
  });

function recorder(responses: Array<Response | Error | (() => Response | Error)>) {
  const calls: Recorded[] = [];
  const fetchImpl = async (input: string | URL | Request, init?: RequestInit): Promise<Response> => {
    const headers: Record<string, string> = {};
    new Headers(init?.headers).forEach((v, k) => {
      headers[k] = v;
    });
    calls.push({
      url: String(input),
      method: init?.method ?? "GET",
      headers,
      body: init?.body,
    });
    const next = responses.shift();
    if (next === undefined) {
      throw new Error("unexpected fetch");
    }
    const value = typeof next === "function" ? next() : next;
    if (value instanceof Error) {
      throw value;
    }
    return value;
  };
  return { calls, fetchImpl };
}

const fastRetry = { retryMinTimeoutMillis: 0, retryMaxTimeoutMillis: 1 };

test("direct overrun decisions preserve the displayed revision and surface conflicts", async () => {
  const question = {
    provider: "engy", state: "paused", open: true, revision: 2, count: 2, overrun_nano_usd: 100,
  };
  const { calls, fetchImpl } = recorder([
    json(200, { can_answer: true, providers: [question], overruns: [] }),
    json(200, { revision: 3 }),
    json(409, { error: "overrun_conflict" }),
  ]);
  const client = createURNetworkApiClient({
    baseURL: "https://api.example.test/",
    token: "device",
    fetch: fetchImpl,
  });
  const page = await client.computeOverruns({ cursor: "a/b+" });
  assert.deepEqual(page.providers, [question]);
  const choice = { provider: "engy", answer: "keep", revision: page.providers[0].revision } as const;
  assert.deepEqual(await client.computeAnswerOverrun(choice), { revision: 3 });
  await assert.rejects(client.computeAnswerOverrun(choice), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.status, 409);
    return true;
  });
  assert.equal(calls.length, 3);
  const url = new URL(calls[0].url);
  assert.equal(url.pathname, "/compute/overruns");
  assert.equal(url.searchParams.get("cursor"), "a/b+");
  assert.equal(calls[0].method, "GET");
  for (const call of calls) {
    assert.equal(call.headers.authorization, "Bearer device");
  }
  for (const call of calls.slice(1)) {
    assert.equal(call.method, "POST");
    assert.equal(call.url, "https://api.example.test/compute/overruns");
    assert.deepEqual(JSON.parse(String(call.body)), choice);
  }
});

// A page's fetch answers a redirect that it does not follow with no status and no body: a person reads what came, not "HTTP 0".
test("a redirect that a page's fetch hides is told as one", async () => {
  const client = createURNetworkApiClient({
    baseURL: "https://api.example",
    token: "synthetic-jwt",
    fetch: async () => {
      const hidden = Response.error();
      Object.defineProperty(hidden, "type", { value: "opaqueredirect" });
      return hidden;
    },
  });
  await assert.rejects(client.getNetworkUser(), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.match(error.message, /answered with a redirect/);
    return true;
  });
});

// The runtime's own fetch against two local servers: what a redirect's target gets.
test("a request with a credential or a body follows no redirect, and a public read does", async () => {
  const reached: string[] = [];
  const target = createServer((request, response) => {
    request.resume();
    reached.push(`${request.method} ${request.url}`);
    response.end("{}");
  });
  const origin = createServer((request, response) => {
    request.resume();
    if (request.url?.startsWith("/moved")) {
      reached.push(`${request.method} ${request.url}`);
      response.end("{}");
      return;
    }
    const away = request.url?.startsWith("/network") ? "/moved" : `http://127.0.0.1:${(target.address() as AddressInfo).port}/other`;
    response.writeHead(307, { Location: away }).end();
  });
  for (const server of [target, origin]) {
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  }
  try {
    const client = createURNetworkApiClient({
      baseURL: `http://127.0.0.1:${(origin.address() as AddressInfo).port}`,
      token: "synthetic-jwt",
    });
    const redirected = (error: unknown) => {
      assert.ok(error instanceof URNetworkApiError);
      assert.equal(error.status, 307);
      assert.match(error.message, /answered with a redirect/);
      return true;
    };
    // a bearer, to the same origin
    await assert.rejects(client.getNetworkUser(), redirected);
    // a body with no credential, and one under a key
    await assert.rejects(client.authLogin({ user_auth: "person@mail.example" }), redirected);
    await assert.rejects(client.accountCreateApiKey({ name: "n" }, { idempotent: true }), redirected);
    // a caller's own credential on a public route
    await assert.rejects(client.privacyTxt({ headers: { authorization: "Basic synthetic" } }), redirected);
    assert.deepEqual(reached, []);
    await client.privacyTxt();
    assert.deepEqual(reached, ["GET /other"]);
  } finally {
    for (const server of [origin, target]) {
      server.closeAllConnections();
      server.close();
    }
  }
});

test("the plan preserves zero daily admissions and omits a closed program", async () => {
  const plan = { early_access: { sidecar: { state: "guest", daily_admit: 0, paused: false } } };
  const { fetchImpl } = recorder([json(200, plan), json(200, {})]);
  const client = createURNetworkApiClient({
    baseURL: "https://service.example", token: "test-network", fetch: fetchImpl,
  });
  assert.equal((await client.subscriptionBalance()).early_access?.sidecar.daily_admit, 0);
  assert.equal((await client.subscriptionBalance()).early_access, undefined);
});

test("POST json: url, method, bearer, content type and body", async () => {
  const { calls, fetchImpl } = recorder([json(200, { api_key: "k", name: "n" })]);
  const client = createURNetworkApiClient({
    baseURL: "https://api.example.test/",
    token: "jwt-1",
    fetch: fetchImpl,
    headers: { "X-Client-Version": "1.0.0-test" },
  });
  const result = await client.accountCreateApiKey({ name: "n" });
  assert.deepEqual(result, { api_key: "k", name: "n" });
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "https://api.example.test/account/api-key");
  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].headers["authorization"], "Bearer jwt-1");
  assert.equal(calls[0].headers["content-type"], "application/json");
  assert.equal(calls[0].headers["x-client-version"], "1.0.0-test");
  assert.equal(calls[0].body, JSON.stringify({ name: "n" }));
});

test("credit invoice quantities stay with the invoice and reuse never adds a refund code", async () => {
  const body = { asset: "btc", item_id: "compute_credits", quantity: 2, shows_refund_code: true } as const;
  const status = { status: "pending", item_id: "compute_credits", quantity: 2 };
  const invoice = { intent_id: "invoice", item_id: "compute_credits", quantity: 2, status };
  const { calls, fetchImpl } = recorder([
    json(200, { ...invoice, status_token: "original", refund_code: "synthetic" }),
    json(200, { ...invoice, status_token: "reused", refund_code: "" }),
    json(200, status),
    json(200, { error: { code: "daily_limit", message: "Synthetic refusal" } }),
    json(200, { item_id: "data_1tib", status: { status: "pending", item_id: "data_1tib" } }),
  ]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "network", fetch: fetchImpl });
  const first = await client.cryptoPaymentIntent(body);
  assert.equal(first.quantity, 2);
  assert.equal(first.status?.quantity, 2);
  assert.equal(first.refund_code, "synthetic");
  const again = await client.cryptoPaymentIntent(body);
  assert.equal(again.refund_code, "");
  const read = { intent_id: "invoice", status_token: "reused" };
  assert.deepEqual(await client.cryptoPaymentStatus(read), status);
  const denied = await client.cryptoPaymentIntent({ ...body, quantity: 20 });
  assert.equal(denied.error?.code, "daily_limit");
  const data = await client.cryptoPaymentIntent({ asset: "btc", item_id: "data_1tib" });
  assert.equal(data.quantity, undefined);
  assert.equal(data.status?.quantity, undefined);
  assert.deepEqual(calls.map(c => JSON.parse(String(c.body))), [
    body, body, read, { ...body, quantity: 20 }, { asset: "btc", item_id: "data_1tib" },
  ]);
  assert.equal(calls[2].headers.authorization, undefined);
  assert.equal(calls[2].url, "https://api.example/pay/crypto/status");
});

test("ordinary x402 quotes preserve the step count and omit device payment material", async () => {
  const sku = { sku_id: "compute_credits", description: "Credits", price_usd: 5, pro: false, quantity: 1, quantity_max: 20 };
  const { calls, fetchImpl } = recorder([
    json(200, { x402_version: 2, networks: ["base"], asset: "USDC", skus: [sku] }),
    json(402, { x402Version: 1, accepts: [] }),
    json(403, { error: "Synthetic refusal" }),
  ]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "network", fetch: fetchImpl });
  const catalog = await client.x402Skus();
  assert.equal(catalog.skus[0].quantity, 1);
  assert.equal(catalog.skus[0].quantity_max, 20);
  for (const [quantity, expected] of [[0, 402], [20, 403]] as const) {
    await assert.rejects(client.x402Purchase({}, { sku_id: "compute_credits", quantity }), (error: unknown) => {
      assert.ok(error instanceof URNetworkApiError);
      assert.equal(error.status, expected);
      return true;
    });
  }
  assert.equal(calls.length, 3);
  assert.equal(calls[0].headers.authorization, undefined);
  assert.deepEqual(calls.slice(1).map(c => JSON.parse(String(c.body))), [
    { sku_id: "compute_credits", quantity: 0 }, { sku_id: "compute_credits", quantity: 20 },
  ]);
  for (const call of calls.slice(1)) {
    assert.equal(call.url, "https://api.example/x402/purchase");
    assert.equal(call.headers.authorization, "Bearer network");
    assert.equal(call.headers["payment-signature"], undefined);
    assert.equal(call.headers["x-payment"], undefined);
  }
});

test("public operations send no token unless the call passes one", async () => {
  const { calls, fetchImpl } = recorder([json(200, {}), json(200, {})]);
  const client = createURNetworkApiClient({ token: "jwt-1", fetch: fetchImpl });
  assert.equal(client.baseURL, DEFAULT_API_BASE_URL);
  await client.authLogin({ user_auth: "a@b.c" });
  assert.equal(calls[0].url, "https://api.bringyour.com/auth/login");
  assert.equal(calls[0].headers["authorization"], undefined);
  await client.authLogin({ user_auth: "a@b.c" }, { token: "explicit" });
  assert.equal(calls[1].headers["authorization"], "Bearer explicit");
});

test("token function is read per request; setToken replaces it", async () => {
  const { calls, fetchImpl } = recorder([json(200, {}), json(200, {}), json(200, {})]);
  let current = "a";
  const client = new URNetworkApiClient({ token: async () => current, fetch: fetchImpl });
  await client.accountGetApiKeys();
  current = "b";
  await client.accountGetApiKeys();
  client.setToken(null);
  await client.accountGetApiKeys();
  assert.deepEqual(
    calls.map((c) => c.headers["authorization"]),
    ["Bearer a", "Bearer b", undefined],
  );
  // a GET carries no body and no content type
  assert.equal(calls[0].method, "GET");
  assert.equal(calls[0].body, undefined);
  assert.equal(calls[0].headers["content-type"], undefined);
});

test("path and query params are encoded; header params are sent", async () => {
  const { calls, fetchImpl } = recorder([
    json(200, { public_key: null }),
    json(200, {}),
    json(200, { ok: true }),
  ]);
  const client = createURNetworkApiClient({ fetch: fetchImpl });
  await client.getClientKey({ clientId: "a b/c" });
  assert.equal(calls[0].url, "https://api.bringyour.com/key/a%20b%2Fc");
  await client.snArtifactHistory({ deployment_id: "d&x", netuid: 7, limit: undefined, after: "a b" });
  const url = new URL(calls[1].url);
  assert.equal(url.pathname, "/sn/artifacts");
  assert.deepEqual([...url.searchParams], [["deployment_id", "d&x"], ["netuid", "7"], ["after", "a b"]]);
  await client.x402Purchase({ "X-PAYMENT": "signed" }, { sku_id: "s" });
  assert.equal(calls[2].headers["x-payment"], "signed");
});

test("a GET is retried once on 503; a POST is never replayed", async () => {
  const { calls, fetchImpl } = recorder([
    new Response("busy", { status: 503 }),
    json(200, { locations: [] }),
  ]);
  const client = createURNetworkApiClient({ fetch: fetchImpl, retry: fastRetry });
  const result = await client.networkProviderLocations();
  assert.deepEqual(result, { locations: [] });
  assert.equal(calls.length, 2);

  const post = recorder([new Response("busy", { status: 503 })]);
  const postClient = createURNetworkApiClient({ fetch: post.fetchImpl, retry: fastRetry });
  await assert.rejects(postClient.networkFindProviderLocations({ query: "de" }), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.kind, "http");
    assert.equal(error.status, 503);
    return true;
  });
  assert.equal(post.calls.length, 1);
});

test("retry: false disables the GET retry", async () => {
  const { calls, fetchImpl } = recorder([new Response("", { status: 502 })]);
  const client = createURNetworkApiClient({ fetch: fetchImpl, retry: false });
  await assert.rejects(client.networkProviderLocations(), URNetworkApiError);
  assert.equal(calls.length, 1);
});

test("compute tiers keep the public read anonymous and never retry a refused credential anonymously", async () => {
  const plans = ["community", "network_pro", "mini", "pro", "ultra", "team"].map(plan => ({
    plan, name: plan, month_nano_usd: 0,
  }));
  const catalog = { plans, price_list: { catalog_version: 21, enclaves: [], models: [] } };
  const member = { ...catalog, network_plan: "team", may_buy: false, sales_open: true };
  const { calls, fetchImpl } = recorder([
    json(200, catalog), json(200, member), json(401, { code: "unauthenticated" }),
  ]);
  const anonymous = createURNetworkApiClient({ fetch: fetchImpl });
  const signedIn = createURNetworkApiClient({ token: "device", fetch: fetchImpl });
  assert.deepEqual(await anonymous.computeTiers(), catalog);
  assert.deepEqual(await signedIn.computeTiers(), member);
  await assert.rejects(signedIn.computeTiers(), URNetworkApiError);
  assert.deepEqual(calls.map(call => call.headers.authorization), [undefined, "Bearer device", "Bearer device"]);
  for (const call of calls) {
    assert.equal(call.method, "GET");
    assert.equal(call.url, "https://api.bringyour.com/compute/tiers");
    assert.equal(call.body, undefined);
  }
});

test("plan requests carry only the action and keep invoice credentials out of the public client", async () => {
  const { calls, fetchImpl } = recorder([json(200, {}), json(403, { code: "credential_refused" })]);
  const client = createURNetworkApiClient({ token: "device", fetch: fetchImpl });
  assert.deepEqual(await client.computeRequest({ action: "model" }), {});
  await assert.rejects(client.computeRequest({ action: "search" }), URNetworkApiError);
  assert.deepEqual(calls.map(call => JSON.parse(String(call.body))), [{ action: "model" }, { action: "search" }]);
  for (const call of calls) {
    assert.equal(call.method, "POST");
    assert.equal(call.url, "https://api.bringyour.com/compute/request");
    assert.equal(call.headers.authorization, "Bearer device");
  }
  assert.equal("computeCreditsCrypto" in client, false);
});

test("pay as you go reads current usage and keeps setup on the signed-in web page", async () => {
  const status = {
    state: "on", threshold_nano_usd: 5000000000, block_nano_usd: 5000000000,
    bill_at_nano_usd: 50000000000, cap_nano_usd: 200000000000, period_blocks_nano_usd: 10000000000,
    first_paid: false,
  };
  const { calls, fetchImpl } = recorder([json(200, status), json(403, { code: "credential_refused" })]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "device", fetch: fetchImpl });
  assert.deepEqual(await client.computePaygo(), status);
  await assert.rejects(client.computePaygo(), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.status, 403);
    assert.deepEqual(error.body, { code: "credential_refused" });
    return true;
  });
  assert.equal(calls.length, 2);
  for (const call of calls) {
    assert.equal(call.url, "https://api.example/compute/paygo");
    assert.equal(call.method, "GET");
    assert.equal(call.headers.authorization, "Bearer device");
    assert.equal(call.body, undefined);
  }
  for (const method of ["computeSetPaygo", "computeAutoRenew", "computeSetAutoRenew"]) {
    assert.equal(method in client, false);
  }
});

test("monthly reserves preserve the filter, an explicit off, an unfunded month and a refusal", async () => {
  const enclave_id = "be27f5a2-a204-4ec7-bc9d-2a7dea598332";
  const month = {
    reserve_id: "63b526c7-189a-4d3f-b936-1013b5a1a88b",
    enclave_id, period_start_ms: 1700000000000, period_end_ms: 1702592000000,
    amount_nano_usd: 1000, drawn_nano_usd: 400, returned_nano_usd: 0, left_nano_usd: 600,
    source: "person", renew: true, open: true,
  };
  const ended = { reserve: null, returned_nano_usd: 600, unfunded: false, need_nano_usd: 0, available_nano_usd: 0 };
  const unfunded = { reserve: null, returned_nano_usd: 0, unfunded: true, need_nano_usd: 1000, available_nano_usd: 600 };
  const { calls, fetchImpl } = recorder([
    json(200, { reserves: [] }), json(200, { reserves: [month] }),
    json(200, ended), json(200, unfunded), json(403, { code: "role_required" }),
  ]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "device", fetch: fetchImpl });
  assert.deepEqual(await client.computeReserve(), { reserves: [] });
  assert.deepEqual(await client.computeReserve({ enclave_id }), { reserves: [month] });
  assert.deepEqual(await client.computeSetReserve({ enclave_id, on: false }), ended);
  assert.deepEqual(await client.computeSetReserve({ enclave_id, on: true }), unfunded);
  await assert.rejects(client.computeSetReserve({ enclave_id, on: true }), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.status, 403);
    assert.deepEqual(error.body, { code: "role_required" });
    return true;
  });
  const endpoint = "https://api.example/compute/reserve";
  assert.deepEqual(calls.map(c => c.method), ["GET", "GET", "POST", "POST", "POST"]);
  assert.deepEqual(calls.map(c => c.url), [endpoint, endpoint + "?enclave_id=" + enclave_id, endpoint, endpoint, endpoint]);
  assert.deepEqual(calls.slice(2).map(c => JSON.parse(String(c.body))), [
    { enclave_id, on: false }, { enclave_id, on: true }, { enclave_id, on: true },
  ]);
  for (const call of calls) {
    assert.equal(call.headers.authorization, "Bearer device");
    assert.equal(call.headers["idempotency-key"], undefined);
    assert.equal(call.headers["payment-signature"], undefined);
  }
});

test("a non-2xx maps to URNetworkApiError with the server's message and body", async () => {
  const { fetchImpl } = recorder([json(400, { error: { message: "bad name" } }, { statusText: "Bad Request" })]);
  const client = createURNetworkApiClient({ fetch: fetchImpl });
  await assert.rejects(client.accountCreateApiKey({ name: "" }), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.kind, "http");
    assert.equal(error.status, 400);
    assert.equal(error.statusText, "Bad Request");
    assert.equal(error.message, "bad name");
    assert.deepEqual(error.body, { error: { message: "bad name" } });
    assert.equal(error.operationId, "accountCreateApiKey");
    assert.equal(error.method, "POST");
    assert.equal(error.url, "https://api.bringyour.com/account/api-key");
    return true;
  });
});

test("an html gateway page and a network failure are URNetworkApiErrors too", async () => {
  const { fetchImpl } = recorder([
    new Response("<html>bad gateway</html>", { status: 502 }),
    new Response("<html>bad gateway</html>", { status: 502 }),
    new TypeError("fetch failed"),
    new TypeError("fetch failed"),
  ]);
  const client = createURNetworkApiClient({ fetch: fetchImpl, retry: fastRetry });
  await assert.rejects(client.accountGetApiKeys(), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.kind, "http");
    assert.equal(error.body, "<html>bad gateway</html>");
    assert.match(error.message, /GET \/account\/api-keys failed: HTTP 502/);
    return true;
  });
  await assert.rejects(client.accountGetApiKeys(), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.kind, "network");
    assert.equal(error.status, 0);
    assert.ok(error.cause instanceof TypeError);
    return true;
  });
});

test("a 2xx that is not json is a parse error; an empty 2xx is {}", async () => {
  const { fetchImpl } = recorder([
    new Response("<html>portal</html>", { status: 200 }),
    new Response(null, { status: 200 }),
  ]);
  const client = createURNetworkApiClient({ fetch: fetchImpl });
  await assert.rejects(client.accountGetApiKeys(), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.kind, "parse");
    return true;
  });
  assert.deepEqual(await client.accountGetApiKeys(), {});
});

test("timeoutMs aborts the request and rejects with kind timeout", async () => {
  const fetchImpl = (_input: string | URL | Request, init?: RequestInit) =>
    new Promise<Response>((_resolve, reject) => {
      init?.signal?.addEventListener("abort", () => {
        const error = new Error("aborted");
        error.name = "AbortError";
        reject(error);
      });
    });
  const client = createURNetworkApiClient({ fetch: fetchImpl, timeoutMs: 20 });
  await assert.rejects(client.authLogin({ user_auth: "x" }), (error: unknown) => {
    assert.ok(error instanceof URNetworkApiError);
    assert.equal(error.kind, "timeout");
    assert.equal(error.isTimeout, true);
    return true;
  });
});

test("a caller abort rejects with the AbortError itself", async () => {
  const fetchImpl = (_input: string | URL | Request, init?: RequestInit) =>
    new Promise<Response>((_resolve, reject) => {
      init?.signal?.addEventListener("abort", () => reject(init.signal!.reason));
    });
  const client = createURNetworkApiClient({ fetch: fetchImpl, timeoutMs: 5000 });
  const controller = new AbortController();
  const pending = client.authLogin({ user_auth: "x" }, { signal: controller.signal });
  controller.abort();
  await assert.rejects(pending, (error: unknown) => {
    assert.ok(!(error instanceof URNetworkApiError));
    assert.equal((error as Error).name, "AbortError");
    return true;
  });
});

test("form bodies are url-encoded; binary responses are blobs", async () => {
  const { calls, fetchImpl } = recorder([
    json(200, { access_token: "t" }),
    new Response(new Uint8Array([137, 80, 78, 71]), { status: 200, headers: { "Content-Type": "image/png" } }),
  ]);
  const client = createURNetworkApiClient({ fetch: fetchImpl });
  await client.oauthToken({ grant_type: "authorization_code", client_id: "c", code: "x y" });
  assert.ok(calls[0].body instanceof URLSearchParams);
  assert.equal(String(calls[0].body), "grant_type=authorization_code&client_id=c&code=x+y");
  const png = await client.deviceShareCodeQr({ code: "abc" });
  assert.ok(png instanceof Blob);
  assert.equal(png.size, 4);
  assert.equal(calls[1].url, "https://api.bringyour.com/device/share-code/abc/qr.png");
});

// A team IdP's SCIM resources are JSON sent as application/scim+json, the
// media type connect/api/bringyour.yml declares for them (RFC 7644 section
// 3.1), on the configured bearer.
test("SCIM bodies are JSON sent as application/scim+json", async () => {
  const { calls, fetchImpl } = recorder([new Response(null, { status: 201 })]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "scim-bearer", fetch: fetchImpl });
  await client.scimUserCreate({ networkId: "n 1" }, { userName: "a@example.com" });
  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].url, "https://api.example/scim/v2/n%201/Users");
  assert.equal(calls[0].headers["content-type"], "application/scim+json");
  assert.equal(calls[0].headers["authorization"], "Bearer scim-bearer");
  assert.deepEqual(JSON.parse(String(calls[0].body)), { userName: "a@example.com" });
});

// NetworkJwtAuth routes take the configured network JWT, as BearerAuth does.
test("a NetworkJwtAuth operation sends the configured token", async () => {
  const { calls, fetchImpl } = recorder([json(200, { networks: [] })]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "network-jwt", fetch: fetchImpl });
  await client.accountNetworks();
  assert.equal(calls[0].url, "https://api.example/account/networks");
  assert.equal(calls[0].headers["authorization"], "Bearer network-jwt");
});

// The Team request has its own account route. In particular a withdrawal
// must send false and must never change product updates.
test("the Team notice uses the account JWT for one explicit boolean", async () => {
  const refused = { error: { code: "off", message: "Closed" } };
  const { calls, fetchImpl } = recorder([json(200, { notify: true }), json(200, { notify: false }), json(200, refused)]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", token: "network-jwt", fetch: fetchImpl });
  assert.deepEqual(await client.teamLaunchNotice({ notify: true }), { notify: true });
  assert.deepEqual(await client.teamLaunchNotice({ notify: false }), { notify: false });
  assert.deepEqual(await client.teamLaunchNotice({ notify: true }), refused);
  assert.deepEqual(calls.map(call => JSON.parse(String(call.body))), [{ notify: true }, { notify: false }, { notify: true }]);
  for (const call of calls) {
    assert.equal(call.url, "https://api.example/team-launch/notice");
    assert.equal(call.method, "POST");
    assert.equal(call.headers.authorization, "Bearer network-jwt");
  }
});

// Both the shared header and the token endpoint's inline declaration must
// leave the generated method's arguments unchanged.
test("the proof header belongs to one call and keeps JSON and form bodies intact", async () => {
  const { calls, fetchImpl } = recorder([json(200, {}), json(200, {}), json(200, {}), json(200, {})]);
  const client = createURNetworkApiClient({ baseURL: "https://api.example", fetch: fetchImpl });
  await client.authRefreshToken({ headers: { DPoP: "refresh-proof" } });
  await client.authNetworkClient({ client_id: "synthetic-client" }, { headers: { DPoP: "client-proof" } });
  await client.oauthToken(
    { grant_type: "urn:ietf:params:oauth:grant-type:token-exchange", subject_token: "synthetic-subject" },
    { headers: { DPoP: "exchange-proof" } },
  );
  await client.authRefreshToken();
  assert.deepEqual(calls.map(call => call.headers.dpop), ["refresh-proof", "client-proof", "exchange-proof", undefined]);
  assert.deepEqual(JSON.parse(String(calls[1].body)), { client_id: "synthetic-client" });
  assert.ok(calls[2].body instanceof URLSearchParams);
  assert.equal(calls[2].body.get("subject_token"), "synthetic-subject");
});

test("request() reaches a route by hand with the same behavior", async () => {
  const { calls, fetchImpl } = recorder([json(200, { ok: 1 })]);
  const client = createURNetworkApiClient({ token: "t", fetch: fetchImpl });
  const result = await client.request<{ ok: number }>({
    method: "GET",
    path: "/things/{id}",
    params: { id: "a/b", page: 2 },
  });
  assert.deepEqual(result, { ok: 1 });
  assert.equal(calls[0].url, "https://api.bringyour.com/things/a%2Fb?page=2");
  assert.equal(calls[0].headers["authorization"], "Bearer t");
});

// the legacy wrapper keeps its result-shaped contract on top of the client
test("URNetworkAPI keeps its legacy contract", async () => {
  const errors = console.error;
  const logs = console.log;
  console.error = () => {};
  console.log = () => {};
  try {
    const { calls, fetchImpl } = recorder([
      json(500, { error: { message: "boom" } }),
      new Response("bad code", { status: 400 }),
      json(200, { network: { by_jwt: "j" } }),
      new Response("", { status: 503 }),
      new Response("", { status: 503 }),
      json(200, { api_keys: [] }),
    ]);
    const api = new URNetworkAPI({ baseURL: "https://api.example.test", fetch: fetchImpl, retry: fastRetry });
    assert.ok(api.client instanceof URNetworkApiClient);

    assert.deepEqual(await api.authLogin({ user_auth: "a" }), {
      error: { message: "HTTP error! status: 500" },
    });
    assert.deepEqual(await api.authCodeLogin({ auth_code: "c" }), {
      by_jwt: "",
      error: { message: "bad code" },
    });

    // networkCreate posts to the route the api serves
    const created = await api.networkCreate({ terms: true, guest_mode: true, user_auth: "u", password: "p" });
    assert.deepEqual(created, { network: { by_jwt: "j" } });
    assert.equal(calls[2].url, "https://api.example.test/auth/network-create");
    assert.deepEqual(JSON.parse(String(calls[2].body)), {
      terms: true,
      guest_mode: false,
      user_auth: "u",
      password: "p",
    });

    await assert.rejects(api.networkProviderLocations(), /Failed to fetch provider locations: 503/);
    assert.equal(calls.length, 5); // the GET was retried once

    assert.deepEqual(await api.listApiKeys("tok"), { api_keys: [] });
    assert.equal(calls[5].headers["authorization"], "Bearer tok");

    assert.deepEqual(await api.networkCreate({ terms: false, guest_mode: false }), {
      error: { message: "Terms must be accepted to create a network." },
    });
    assert.equal(calls.length, 6);
  } finally {
    console.error = errors;
    console.log = logs;
  }
});

test("URNetworkAPI.authNetworkClient rethrows an abort", async () => {
  const logs = console.log;
  console.log = () => {};
  try {
    const fetchImpl = (_input: string | URL | Request, init?: RequestInit) =>
      new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () => reject(init.signal!.reason));
      });
    const api = new URNetworkAPI({ fetch: fetchImpl });
    const controller = new AbortController();
    const pending = api.authNetworkClient({ description: "d", device_spec: "s" }, "tok", controller.signal);
    controller.abort();
    await assert.rejects(pending, { name: "AbortError" });
  } finally {
    console.log = logs;
  }
});

test("optional-auth operations work anonymously and send the token when there is one", async () => {
  const { calls, fetchImpl } = recorder([json(200, {}), json(200, {})]);
  const anonymous = createURNetworkApiClient({ fetch: fetchImpl });
  await anonymous.statsPointsLeaderboard({ sort: "points" } as never);
  assert.equal(calls[0].url, "https://api.bringyour.com/stats/points-leaderboard");
  assert.equal(calls[0].headers["authorization"], undefined);
  const signedIn = createURNetworkApiClient({ token: "jwt-1", fetch: fetchImpl });
  await signedIn.statsPointsLeaderboard({ sort: "points" } as never);
  assert.equal(calls[1].headers["authorization"], "Bearer jwt-1");
});

// The operations the embed work added to the spec (data caps, ACL groups, the
// Services inquiry), the older routes it documented and the streaming posts
// documented after them. A spec edit that changes any of these wire shapes
// fails here.
type Client = ReturnType<typeof createURNetworkApiClient>;
const generatedOperations: Array<{
  name: string;
  call: (client: Client) => Promise<unknown>;
  method: "GET" | "POST";
  path: string;
  query?: Array<[string, string]>;
  bearer: boolean;
  body?: unknown;
}> = [
  { name: "getNetworkClientDataCap", call: c => c.getNetworkClientDataCap({ client_id: "c 1" }),
    method: "GET", path: "/network/client-data-cap", query: [["client_id", "c 1"]], bearer: true },
  { name: "setNetworkClientDataCap", call: c => c.setNetworkClientDataCap({ client_id: "c1", monthly_byte_limit: 10000000000 }),
    method: "POST", path: "/network/client-data-cap", bearer: true, body: { client_id: "c1", monthly_byte_limit: 10000000000 } },
  { name: "listNetworkClientDataCaps", call: c => c.listNetworkClientDataCaps({ cursor: "next/1", limit: 50 }),
    method: "GET", path: "/network/client-data-caps", query: [["cursor", "next/1"], ["limit", "50"]], bearer: true },
  { name: "getNetworkClientAclGroup", call: c => c.getNetworkClientAclGroup({ client_id: "c1" }),
    method: "GET", path: "/network/client-acl-group", query: [["client_id", "c1"]], bearer: true },
  { name: "setNetworkClientAclGroup", call: c => c.setNetworkClientAclGroup({ client_id: "c1", acl_group: "isolated" }),
    method: "POST", path: "/network/client-acl-group", bearer: true, body: { client_id: "c1", acl_group: "isolated" } },
  { name: "getNetworkEmbed", call: c => c.getNetworkEmbed(),
    method: "GET", path: "/network/embed", bearer: true },
  { name: "servicesContactSales",
    call: c => c.servicesContactSales({ name: "N", email: "n@example.com", company: "C", monthly_active_users: 5000, monthly_data_budget_byte_count: 10995116277760, message: "embed" }),
    method: "POST", path: "/services/contact-sales", bearer: false,
    body: { name: "N", email: "n@example.com", company: "C", monthly_active_users: 5000, monthly_data_budget_byte_count: 10995116277760, message: "embed" } },
  { name: "getProviderWorkOwners", call: c => c.getProviderWorkOwners({ domain: "d", client: "c", key: "k", generation: 3 } as never),
    method: "GET", path: "/provider-work/v1/owners", query: [["domain", "d"], ["client", "c"], ["key", "k"], ["generation", "3"]], bearer: false },
  { name: "listProviderWorkRequests", call: c => c.listProviderWorkRequests({ domain: "d", client: "c", generation: 3, key: "k" } as never),
    method: "GET", path: "/provider-work/v1/requests", query: [["domain", "d"], ["client", "c"], ["generation", "3"], ["key", "k"]], bearer: false },
  { name: "getProviderWorkRequest", call: c => c.getProviderWorkRequest({ requestHash: "ab/cd" } as never),
    method: "GET", path: "/provider-work/v1/requests/ab%2Fcd", bearer: false },
  { name: "getProviderWorkCut", call: c => c.getProviderWorkCut({ cutHash: "ef" } as never),
    method: "GET", path: "/provider-work/v1/cuts/ef", bearer: false },
  { name: "getProviderWorkWindow", call: c => c.getProviderWorkWindow({ domain: "d", epoch: 7, artifact: "a", authority: "o" } as never),
    method: "GET", path: "/provider-work/v1/windows", query: [["domain", "d"], ["epoch", "7"], ["artifact", "a"], ["authority", "o"]], bearer: false },
  { name: "getVerifyOriginalRequest", call: c => c.getVerifyOriginalRequest({ request_id: "r" } as never),
    method: "POST", path: "/verify/original", bearer: false, body: { request_id: "r" } },
  // the streaming post: the request closure
  { name: "closeVerifyOriginalRequest", call: c => c.closeVerifyOriginalRequest({ epoch: 7 } as never),
    method: "POST", path: "/verify/original/close", bearer: false, body: { epoch: 7 } },
  { name: "registerNetworkClient", call: c => c.registerNetworkClient({ registration_id: "g" } as never),
    method: "POST", path: "/network/register-client-v1", bearer: true, body: { registration_id: "g" } },
];

// Operations the spec marks x-internal are not in the client: the Go sdk
// makes these calls itself (the provider work intake, the extender directory
// calls), and the acceptance-test routes are for the test runner. Their wire
// shapes are the server's route tests and the Go sdk's.
for (const name of [
  "submitProviderWorkOwner", "submitProviderWorkRequest", "submitProviderWorkCut", "submitProviderWorkAuthority",
  "extenderRelease", "extenderBlockReport", "testBalanceDrain", "testBalanceRestore",
]) {
  test(`the public client has no ${name} (x-internal)`, () => {
    const client = createURNetworkApiClient({ fetch: async () => json(200, {}) });
    assert.equal((client as unknown as Record<string, unknown>)[name], undefined);
  });
}

for (const op of generatedOperations) {
  test(`generated ${op.name}: ${op.method} ${op.path}, ${op.bearer ? "bearer" : "no token"}`, async () => {
    const { calls, fetchImpl } = recorder([json(200, {})]);
    const client = createURNetworkApiClient({ baseURL: "https://api.example.test", token: "jwt-1", fetch: fetchImpl });
    assert.equal(typeof (client as unknown as Record<string, unknown>)[op.name], "function");
    await op.call(client);
    assert.equal(calls.length, 1);
    const url = new URL(calls[0].url);
    assert.equal(calls[0].method, op.method);
    assert.equal(url.origin + url.pathname, `https://api.example.test${op.path}`);
    assert.deepEqual([...url.searchParams], op.query ?? []);
    assert.equal(calls[0].headers["authorization"], op.bearer ? "Bearer jwt-1" : undefined);
    if (op.body === undefined) {
      assert.equal(calls[0].body, undefined);
    } else {
      assert.equal(calls[0].headers["content-type"], "application/json");
      assert.equal(calls[0].body, JSON.stringify(op.body));
    }
  });
}

test("getNetworkEmbed parses the status, and returns a 200 refusal as data rather than throwing", async () => {
  const { calls, fetchImpl } = recorder([
    json(200, { enabled: true, client_limit: 5000, active_client_count: 12 }),
    json(200, { error: { message: "Requires the network's root token or an API key." } }),
  ]);
  const client = createURNetworkApiClient({ token: "jwt-1", fetch: fetchImpl });
  const status = await client.getNetworkEmbed();
  assert.deepEqual(status, { enabled: true, client_limit: 5000, active_client_count: 12 });
  const refused = await client.getNetworkEmbed();
  assert.equal(refused.error?.message, "Requires the network's root token or an API key.");
  assert.equal(refused.enabled, undefined);
  assert.equal(calls.length, 2);
  for (const call of calls) {
    assert.equal(call.method, "GET");
    assert.equal(call.body, undefined);
  }
});

test("setNetworkClientDataCap sends merge semantics as written: omitted stays absent, null and 0 are sent", async () => {
  const { calls, fetchImpl } = recorder([json(200, {}), json(200, {}), json(200, {})]);
  const client = createURNetworkApiClient({ token: "jwt-1", fetch: fetchImpl });
  await client.setNetworkClientDataCap({ client_id: "c1", monthly_byte_limit: 5000000000 });
  await client.setNetworkClientDataCap({ client_id: "c1", total_byte_limit: null });
  await client.setNetworkClientDataCap({ client_id: "c1", monthly_byte_limit: 0, reset_total: true });
  const bodies = calls.map(call => JSON.parse(String(call.body)));
  assert.deepEqual(bodies[0], { client_id: "c1", monthly_byte_limit: 5000000000 });
  assert.equal("total_byte_limit" in bodies[0], false);
  assert.deepEqual(bodies[1], { client_id: "c1", total_byte_limit: null });
  assert.deepEqual(bodies[2], { client_id: "c1", monthly_byte_limit: 0, reset_total: true });
});

test("each request with a provider's token carries the token's one secret, and no other body gets one", async () => {
  const { calls, fetchImpl } = recorder(Array.from({ length: 6 }, () => json(200, {})));
  const client = createURNetworkApiClient({ token: "jwt-1", fetch: fetchImpl });
  const api = new URNetworkAPI({ fetch: fetchImpl });
  const token = { auth_jwt: "synthetic.first.signature", auth_jwt_type: "google" as const };
  await api.authLogin(token);
  await api.networkCreate({ ...token, terms: true, guest_mode: false });
  await client.authLogin({ ...token, auth_jwt: "synthetic.first.respelled" });
  await client.authLogin({ ...token, auth_jwt: "synthetic.second.signature" });
  await client.authLogin({ user_auth: "person@mail.example" });
  // a secret of the caller's own stays
  const own = { ...token, sign_in_secret: "synthetic-own-secret" };
  await client.authLogin(own);
  assert.deepEqual(Object.keys(token), ["auth_jwt", "auth_jwt_type"]);
  const bodies = calls.map(call => JSON.parse(String(call.body)));
  const secret = bodies[0].sign_in_secret;
  assert.match(secret, /^[0-9a-f]{64}$/);
  assert.deepEqual(bodies[0], { ...token, sign_in_secret: secret });
  assert.deepEqual(bodies[1], { ...token, terms: true, guest_mode: false, sign_in_secret: secret });
  assert.equal(bodies[2].sign_in_secret, secret);
  assert.match(bodies[3].sign_in_secret, /^[0-9a-f]{64}$/);
  assert.notEqual(bodies[3].sign_in_secret, secret);
  assert.deepEqual(bodies[4], { user_auth: "person@mail.example" });
  assert.deepEqual(bodies[5], own);
});
