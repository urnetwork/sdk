/**
 * A purchase attempt's events: `purchase.started`, then exactly one of
 * `purchase.completed`, `purchase.cancelled` and `purchase.failed`, all four
 * carrying the attempt's `purchase_id`. A second end builds nothing, and an
 * end before the start builds nothing; `abandon()` ends an open attempt as
 * failed with the error class `abandoned`, for the ways out that know no
 * outcome. Completed and failed carry `store_ref`, the store's own id of the
 * record, chosen so it joins the server's ledgers; a Stripe client secret is
 * cut to its id, and a coin's payment is never linked (the privacy policy
 * keeps that link 30 days).
 *
 * This is the TypeScript twin of `sdk/purchase_attempt.go`: the functions
 * have the Go names in camelCase, and the constants the Go names in
 * UPPER_SNAKE_CASE. The Go version is what the apps bind; this is what the
 * web imports. The two must stay in step, and
 * test/paywall_purchase_vectors.json holds the vectors both replay. Two
 * differences, both the web's: a Play purchase token is never hashed here
 * (the web sells no Play purchase, and a browser has no synchronous
 * sha-256), so a Play store_ref is always left out; and an attempt can be
 * saved (`toJSON`) and restored (`restorePurchaseAttempt`), since a card
 * checkout leaves the page for Stripe and comes back to another one.
 * Unlike the Go type, an instance is not shared between threads: the page
 * has one.
 */

import type { ClientEventDraft } from "./paywall_events";

export const EVENT_PURCHASE_STARTED = "purchase.started";
export const EVENT_PURCHASE_COMPLETED = "purchase.completed";
export const EVENT_PURCHASE_CANCELLED = "purchase.cancelled";
export const EVENT_PURCHASE_FAILED = "purchase.failed";

/** The error class of an attempt that ended with no outcome known (abandon). */
export const PURCHASE_ERROR_CLASS_ABANDONED = "abandoned";

// the stores an attempt may name (the server's EventStores)
const PURCHASE_EVENT_STORES: readonly string[] = Object.freeze([
  "apple",
  "play",
  "stripe",
  "solana",
  "zcash",
  "monero",
  "bittensor",
  "bitcoin",
  "ethereum",
]);

// the server's bounds on a purchase prop
const PURCHASE_PRICE_MAX = 100000;
const PURCHASE_TOKEN_MAX_LEN = 64;
const PURCHASE_STRIPE_ID_MAX_LEN = 255;
const PURCHASE_APPLE_ID_MAX_LEN = 20;
const PURCHASE_STRIPE_ID_PREFIXES: readonly string[] = Object.freeze(["sub_", "cs_", "in_"]);
// a Stripe invoice id's prefix (purchaseReportStoreId)
const PURCHASE_STRIPE_INVOICE_PREFIX = "in_";
const PURCHASE_ID_PATTERN = /^p_[0-9a-f]{16}$/;

function isEventToken(value: string, maxLen: number): boolean {
  return 0 < value.length && value.length <= maxLen && /^[A-Za-z0-9_.:+-]+$/.test(value);
}

function trimmed(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function purchasePrice(price: unknown): number {
  if (typeof price !== "number" || !Number.isFinite(price) || price < 0 || PURCHASE_PRICE_MAX < price) return -1;
  return price;
}

function purchaseCurrency(currency: unknown): string {
  const code = trimmed(currency).toUpperCase();
  return /^[A-Z]{3}$/.test(code) ? code : "";
}

function purchaseErrorClass(errorClass: unknown): string {
  const value = trimmed(errorClass);
  return isEventToken(value, PURCHASE_TOKEN_MAX_LEN) ? value : "";
}

/** "p_" and 16 lowercase hex digits from 8 random bytes: a correlation id, not a secret. */
export function purchaseIdFrom(randomBytes: Uint8Array): string {
  let hex = "";
  for (let i = 0; i < 8; i += 1) hex += (randomBytes[i] ?? 0).toString(16).padStart(2, "0");
  return `p_${hex}`;
}

/** A new purchase id. */
export function newPurchaseId(): string {
  const randomBytes = new Uint8Array(8);
  globalThis.crypto.getRandomValues(randomBytes);
  return purchaseIdFrom(randomBytes);
}

/**
 * What a terminal event's store_ref says for the id the page holds, or ""
 * (left out): an App Store transaction id; a Stripe subscription, checkout
 * session or invoice id (a client secret cut to its id); nothing for Play
 * (see the file comment) or a coin.
 */
export function purchaseStoreRef(store: string, storeId: string): string {
  let id = trimmed(storeId);
  switch (store) {
    case "apple":
      return 0 < id.length && id.length <= PURCHASE_APPLE_ID_MAX_LEN && /^[0-9]+$/.test(id) ? id : "";
    case "stripe": {
      const secretAt = id.indexOf("_secret");
      if (0 <= secretAt) id = id.slice(0, secretAt);
      if (PURCHASE_STRIPE_ID_MAX_LEN < id.length) return "";
      const prefixed = PURCHASE_STRIPE_ID_PREFIXES.some((prefix) => id.startsWith(prefix) && prefix.length < id.length);
      return prefixed && /^[A-Za-z0-9_]+$/.test(id) ? id : "";
    }
    default:
      return "";
  }
}

/**
 * The store id a card purchase's attempt ends with, from its report's answer
 * (POST /subscription/verify-stripe-checkout; `null` for none): the invoice
 * the answer names (`invoice_id`, in_...), which the server's invoice ledger
 * and renewals key the credit on, else `reportedId`, the checkout session or
 * subscription the purchase was reported by. An older server names no
 * invoice, and neither does an answer no credit follows.
 */
export function purchaseReportStoreId(
  result: { invoice_id?: unknown } | null | undefined,
  reportedId: string,
): string {
  const invoiceId = trimmed(result?.invoice_id);
  if (invoiceId.startsWith(PURCHASE_STRIPE_INVOICE_PREFIX) && purchaseStoreRef("stripe", invoiceId) === invoiceId) {
    return invoiceId;
  }
  return reportedId;
}

/** A saved attempt (toJSON), for the page that comes back from a checkout. */
export interface PurchaseAttemptState {
  purchase_id: string;
  store: string;
  product: string;
  plan: string;
  trial: boolean;
  price: number;
  currency: string;
  started: boolean;
  ended: boolean;
}

export class PurchaseAttempt {
  private purchaseId: string;
  private store: string;
  private product: string;
  private plan: string;
  private trial: boolean;
  private price: number;
  private currency: string;
  private started = false;
  private ended = false;

  constructor(purchaseId: string, store: string, product: string, plan: string, trial: boolean, price: number, currency: string) {
    this.purchaseId = purchaseId;
    const named = trimmed(store);
    // the server refuses an event without a known store: build none
    this.store = PURCHASE_EVENT_STORES.includes(named) ? named : "";
    const productName = trimmed(product);
    this.product = isEventToken(productName, PURCHASE_TOKEN_MAX_LEN) ? productName : "";
    const planName = trimmed(plan);
    this.plan = planName === "yearly" || planName === "monthly" ? planName : "";
    this.trial = trial === true;
    this.price = purchasePrice(price);
    this.currency = purchaseCurrency(currency);
  }

  /** The id every event of the attempt carries. */
  getPurchaseId(): string {
    return this.purchaseId;
  }

  /** What the store will actually charge, once it says so: the events built after this carry it. */
  setTerms(trial: boolean, price: number, currency: string): void {
    this.trial = trial === true;
    this.price = purchasePrice(price);
    this.currency = purchaseCurrency(currency);
  }

  /** purchase.started, the first time; null after that, and for an attempt with no store. */
  start(): ClientEventDraft | null {
    if (this.store === "" || this.started) return null;
    this.started = true;
    return this.event(EVENT_PURCHASE_STARTED, "", "");
  }

  /** purchase.completed, with the store's id of the record; null unless the attempt is open. */
  complete(storeId: string): ClientEventDraft | null {
    return this.end(EVENT_PURCHASE_COMPLETED, "", storeId);
  }

  /** purchase.cancelled; null unless the attempt is open. */
  cancel(): ClientEventDraft | null {
    return this.end(EVENT_PURCHASE_CANCELLED, "", "");
  }

  /** purchase.failed with a short error class, never a message; null unless the attempt is open. */
  fail(errorClass: string, storeId: string): ClientEventDraft | null {
    return this.end(EVENT_PURCHASE_FAILED, errorClass, storeId);
  }

  /** purchase.failed with the error class abandoned when the attempt is open, else null. */
  abandon(): ClientEventDraft | null {
    return this.end(EVENT_PURCHASE_FAILED, PURCHASE_ERROR_CLASS_ABANDONED, "");
  }

  /** Whether the attempt started and nothing ended it. */
  isOpen(): boolean {
    return this.started && !this.ended;
  }

  toJSON(): PurchaseAttemptState {
    return {
      purchase_id: this.purchaseId,
      store: this.store,
      product: this.product,
      plan: this.plan,
      trial: this.trial,
      price: this.price,
      currency: this.currency,
      started: this.started,
      ended: this.ended,
    };
  }

  private end(name: string, errorClass: string, storeId: string): ClientEventDraft | null {
    if (!this.started || this.ended) return null;
    this.ended = true;
    return this.event(name, errorClass, storeId);
  }

  private event(name: string, errorClass: string, storeId: string): ClientEventDraft {
    const props: Record<string, string | number | boolean> = { store: this.store };
    if (this.product !== "") props.product = this.product;
    if (this.plan !== "") props.plan = this.plan;
    props.trial = this.trial;
    if (0 <= this.price) props.price = this.price;
    if (this.currency !== "") props.currency = this.currency;
    const error = purchaseErrorClass(errorClass);
    if (error !== "") props.error_class = error;
    props.purchase_id = this.purchaseId;
    if (name === EVENT_PURCHASE_COMPLETED || name === EVENT_PURCHASE_FAILED) {
      const storeRef = purchaseStoreRef(this.store, storeId);
      if (storeRef !== "") props.store_ref = storeRef;
    }
    return { name, props };
  }

  /** @internal restorePurchaseAttempt's: the saved progress */
  static withProgress(attempt: PurchaseAttempt, started: boolean, ended: boolean): PurchaseAttempt {
    attempt.started = started;
    attempt.ended = ended;
    return attempt;
  }
}

/**
 * An attempt to buy `product` on `plan` (yearly or monthly) from `store`, with
 * a free trial or not, at `price` (negative when not known) in `currency`,
 * with a new purchase id.
 */
export function newPurchaseAttempt(store: string, product: string, plan: string, trial: boolean, price: number, currency: string): PurchaseAttempt {
  return new PurchaseAttempt(newPurchaseId(), store, product, plan, trial, price, currency);
}

/** A saved attempt (PurchaseAttempt.toJSON) again, or null when the value is not one. */
export function restorePurchaseAttempt(state: unknown): PurchaseAttempt | null {
  if (state === null || typeof state !== "object") return null;
  const saved = state as Partial<PurchaseAttemptState>;
  if (typeof saved.purchase_id !== "string" || !PURCHASE_ID_PATTERN.test(saved.purchase_id)) return null;
  const attempt = new PurchaseAttempt(
    saved.purchase_id,
    trimmed(saved.store),
    trimmed(saved.product),
    trimmed(saved.plan),
    saved.trial === true,
    typeof saved.price === "number" ? saved.price : -1,
    trimmed(saved.currency),
  );
  return PurchaseAttempt.withProgress(attempt, saved.started === true, saved.ended === true);
}
