import { test } from "node:test";
import assert from "node:assert/strict";
import { registerTsResolve } from "./ts-resolve.ts";
import type { NetworkCreateArgs } from "../src/generated/openapi.ts";

registerTsResolve();
const {
  apiErrorKindFor,
  createURNetworkApiClient,
  IDEMPOTENCY_KEY_HEADER,
  PENDING_SIGN_UP_STORAGE_KEY,
  SignUpResume,
} = await import("../src/client.ts");

// The root cause of SDK-W2 (the TypeScript twin of the Go sdk's SDK-6): a
// sign-up whose answer was lost was sent again with a new key, so a seedphrase
// sign-up made a second network and the first, with the only copy of its
// recovery phrase, was lost. SignUpResume keeps the sign-up's key until a
// definitive answer and sends the same request again with it, so the server
// answers what the first copy did. Against a fake server that keeps answers
// as the server does (by key and body) and a fake wall clock; nothing sleeps.

const SECOND = 1000;
const MINUTE = 60 * SECOND;

type Step = "answer" | "lose" | "busy" | "refuse";

// network create as the server keeps it: a request runs once per key and
// body, and a copy is answered with what it did
class FakeSignUpServer {
  networks = 0;
  steps: Step[] = [];
  // a request is answered only once this many requests arrived, so calls
  // made at once are in flight together
  answerAfter = 0;
  readonly requests: { key: string | null; body: string }[] = [];
  private readonly records = new Map<string, unknown>();
  private arrivals: (() => void)[] = [];

  readonly fetch = async (_input: string | URL | Request, init?: RequestInit): Promise<Response> => {
    const key = new Headers(init?.headers).get(IDEMPOTENCY_KEY_HEADER);
    const body = String(init?.body);
    this.requests.push({ key, body });
    for (const wake of this.arrivals.splice(0)) wake();
    while (this.requests.length < this.answerAfter) {
      await new Promise<void>((resolve) => this.arrivals.push(resolve));
    }
    const step = this.steps.shift() ?? "answer";
    if (step === "busy") {
      return json(503, { error: "synthetic busy", code: "idempotency_unavailable" }, { "Retry-After": "1" });
    }
    if (step === "refuse") {
      return json(400, { error: "synthetic refusal" });
    }
    const recordKey = `${key}\n${body}`;
    let answer = this.records.get(recordKey);
    if (answer === undefined) {
      this.networks += 1;
      answer = {
        network: { network_id: `00000000-0000-4000-8000-00000000000${this.networks}`, by_jwt: `synthetic-jwt-${this.networks}` },
        seedphrase: `synthetic phrase ${this.networks}`,
      };
      this.records.set(recordKey, answer);
    }
    if (step === "lose") {
      // it ran; its answer never arrived
      throw new TypeError("synthetic lost answer");
    }
    return json(200, answer);
  };
}

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });

class MemoryStore {
  readonly items = new Map<string, string>();
  getItem(key: string): string | null {
    return this.items.get(key) ?? null;
  }
  setItem(key: string, value: string): void {
    this.items.set(key, value);
  }
  removeItem(key: string): void {
    this.items.delete(key);
  }
}

// a lost answer fails its operation at once, with its outcome unknown
const operationSettings = { timeoutMillis: 60_000, retryIntervalMillis: 0, retryMaxIntervalMillis: 0 };

const harness = (store: MemoryStore | null = new MemoryStore(), server = new FakeSignUpServer()) => {
  const clock = { time: 1_800_000_000_000 };
  const client = createURNetworkApiClient({
    baseURL: "https://api.example",
    fetch: server.fetch,
    idempotentOperationSettings: operationSettings,
  });
  const signUps = () => new SignUpResume({ client, store, operationSettings, now: () => clock.time });
  return { server, store, clock, client, signUps };
};

const lost = (error: unknown) => {
  assert.equal(apiErrorKindFor(error), "outcome_unknown");
  return true;
};

test("a seedphrase sign-up whose answer was lost resumes with its key and gets its network", async () => {
  const { server, signUps } = harness();

  // CONTROL: a keyed call sent again after a lost answer has a new key, and
  // makes a second network
  const control = harness();
  control.server.steps = ["lose"];
  const placeholder: NetworkCreateArgs = { terms: true, network_name: "placeholder-1" };
  await assert.rejects(control.client.authNetworkCreate(placeholder, { idempotent: true }), lost);
  await control.client.authNetworkCreate(placeholder, { idempotent: true });
  assert.equal(control.server.networks, 2, "CONTROL FAILED: a new key made no second network");

  const resume = signUps();
  server.steps = ["lose"];
  await assert.rejects(resume.networkCreate({ terms: true, network_name: "placeholder-1", product_updates: false }), lost);
  const pending = resume.pendingSignUp(true);
  assert.ok(pending);
  assert.equal(pending.seedphrase, true);
  assert.equal(pending.productUpdatesOptOut, true);
  assert.equal(pending.networkName, "");
  assert.equal(pending.remainingMillis, 4 * MINUTE);

  // the person taps again; the page drew a new placeholder and built its args in another order
  const answer = await resume.networkCreate({ product_updates: false, network_name: "placeholder-2", terms: true });
  assert.equal(answer.network?.network_id, "00000000-0000-4000-8000-000000000001");
  assert.equal(answer.seedphrase, "synthetic phrase 1");
  assert.equal(server.networks, 1);
  assert.equal(server.requests.length, 2);
  assert.ok(server.requests[0].key);
  assert.equal(server.requests[1].key, server.requests[0].key);
  assert.equal(server.requests[1].body, server.requests[0].body);
  assert.equal(resume.pendingSignUp(true), null);
});

test("a seedphrase sign-up resumes after a reload, from its store only", async () => {
  const stored = harness();
  stored.server.steps = ["lose"];
  await assert.rejects(stored.signUps().networkCreate({ terms: true, network_name: "placeholder-1" }), lost);
  // a reload: a new page's sign-ups on the same store
  const answer = await stored.signUps().networkCreate({ terms: true, network_name: "placeholder-2" });
  assert.equal(answer.network?.network_id, "00000000-0000-4000-8000-000000000001");
  assert.equal(stored.server.networks, 1);
  assert.equal(stored.store?.getItem(PENDING_SIGN_UP_STORAGE_KEY), null);

  // without a store it waits in memory, which a reload loses
  const memory = harness(null);
  memory.server.steps = ["lose"];
  await assert.rejects(memory.signUps().networkCreate({ terms: true, network_name: "placeholder-1" }), lost);
  await memory.signUps().networkCreate({ terms: true, network_name: "placeholder-1" });
  assert.equal(memory.server.networks, 2);
});

test("a sign-up resumes only the same request within its wait", async () => {
  const { server, clock, signUps } = harness();
  const resume = signUps();
  server.steps = ["lose", "lose", "lose"];
  await assert.rejects(resume.networkCreate({ terms: true, referral_code: "SYNTHETIC1" }), lost);
  // another referral code is another sign-up, with a new key, in its place
  await assert.rejects(resume.networkCreate({ terms: true, referral_code: "SYNTHETIC2" }), lost);
  assert.notEqual(server.requests[1].key, server.requests[0].key);
  assert.equal(resume.pendingSignUp(true)?.referralCode, "SYNTHETIC2");
  // past its wait, the same request is a new sign-up
  clock.time += 4 * MINUTE;
  assert.equal(resume.pendingSignUp(true), null);
  await assert.rejects(resume.networkCreate({ terms: true, referral_code: "SYNTHETIC2" }), lost);
  assert.notEqual(server.requests[2].key, server.requests[1].key);
  // within it, it resumes
  clock.time += 4 * MINUTE - 1;
  await resume.networkCreate({ terms: true, referral_code: "SYNTHETIC2" });
  assert.equal(server.requests[3].key, server.requests[2].key);
  assert.equal(server.networks, 3);
});

test("a sign-up waits through a busy server and ends with a definitive answer", async () => {
  const { server, signUps } = harness();
  const resume = signUps();
  server.steps = ["busy"];
  await assert.rejects(resume.networkCreate({ terms: true }), (error: unknown) => apiErrorKindFor(error) === "retry_shortly");
  assert.ok(resume.pendingSignUp(true));
  server.steps = ["refuse"];
  await assert.rejects(resume.networkCreate({ terms: true }), (error: unknown) => apiErrorKindFor(error) === "failed");
  assert.equal(server.requests[1].key, server.requests[0].key);
  assert.equal(resume.pendingSignUp(true), null);
  // the next is a new sign-up
  await resume.networkCreate({ terms: true });
  assert.notEqual(server.requests[2].key, server.requests[1].key);
});

test("a sign-up with a password waits in memory, and the store keeps no secret", async () => {
  const { server, store, signUps } = harness();
  const resume = signUps();
  server.steps = ["lose"];
  const email: NetworkCreateArgs = {
    terms: true,
    user_auth: "person@example.com",
    password: "synthetic-password",
    network_name: "synthetic-net",
  };
  await assert.rejects(resume.networkCreate(email), lost);
  assert.equal(store?.items.size, 0);
  const pending = resume.pendingSignUp(false);
  assert.equal(pending?.userAuth, "person@example.com");
  assert.equal(pending?.networkName, "synthetic-net");
  assert.equal(resume.pendingSignUp(true), null);
  await resume.networkCreate({ ...email });
  assert.equal(server.requests[1].key, server.requests[0].key);
  assert.equal(server.networks, 1);

  server.steps = ["lose"];
  await assert.rejects(resume.networkCreate({ terms: true, balance_code: "SYNTHETIC-BALANCE-CODE" }), lost);
  const text = store?.getItem(PENDING_SIGN_UP_STORAGE_KEY) ?? "";
  assert.ok(text.includes(server.requests[2].key ?? "?"));
  assert.ok(!text.includes("SYNTHETIC-BALANCE-CODE"));
  assert.equal(resume.pendingSignUp(true)?.hasBalanceCode, true);
  resume.clear();
  assert.equal(store?.getItem(PENDING_SIGN_UP_STORAGE_KEY), null);
  assert.equal(resume.pendingSignUp(true), null);
});

test("two calls of one sign-up at once share its key", async () => {
  const { server, signUps } = harness();
  const resume = signUps();
  server.answerAfter = 2;
  const [first, second] = await Promise.all([resume.networkCreate({ terms: true }), resume.networkCreate({ terms: true })]);
  assert.equal(server.requests.length, 2);
  assert.equal(server.requests[1].key, server.requests[0].key);
  assert.equal(server.networks, 1);
  assert.equal(first.network?.network_id, second.network?.network_id);
});
