/**
 * What a surface says about hosted proxies once they are part of Pro: nothing,
 * "yours works until {date}", or "part of Pro".
 *
 * This is the TypeScript twin of `sdk/hosted_proxies_status.go`: the functions
 * have the Go names in camelCase, and the constants the Go names in
 * UPPER_SNAKE_CASE. The Go version is what the apps bind; this is what the web
 * and the extension import. The two must stay in step, and
 * test/hosted_proxies_vectors.json holds the vectors both test suites replay.
 *
 * The server decides, and reports it beside the network's proxies
 * (GET /network/proxies `plan`):
 *   - no `hosted_proxies`: the rule is not in force, or the server is from
 *     before it. Every surface reads and behaves as it did before the rule;
 *   - "included": the network has hosted proxies, by Pro or another allowance;
 *   - "grace": the network has no Pro and keeps its hosted proxy until
 *     `hosted_proxies_end_time`;
 *   - "pro_required": the network needs Pro for a hosted proxy.
 *
 * A create the rule refuses says the same: auth-client's error with the reason
 * "proxy_pro_required" (hostedProxiesStatusForRefusal). The reason decides,
 * never a flag beside it.
 *
 * No clock is read here, and a date is said only when the server sent one.
 */

import { parseRfc3339 } from "./rfc3339";

/** The server's words for what the network has (plan `hosted_proxies`). */
export const HOSTED_PROXIES_INCLUDED = "included";
export const HOSTED_PROXIES_GRACE = "grace";
export const HOSTED_PROXIES_PRO_REQUIRED = "pro_required";

/** Nothing to say. */
export const HOSTED_PROXIES_PROMPT_NONE = "";
/** Hosted proxies are moving to Pro, and the network's works until endTime. */
export const HOSTED_PROXIES_PROMPT_GRACE = "grace";
/** Hosted proxies are part of Pro, and the network has no Pro. */
export const HOSTED_PROXIES_PROMPT_PRO_REQUIRED = "pro_required";

export type HostedProxiesPrompt =
  | typeof HOSTED_PROXIES_PROMPT_NONE
  | typeof HOSTED_PROXIES_PROMPT_GRACE
  | typeof HOSTED_PROXIES_PROMPT_PRO_REQUIRED;

/** The settings entry to the proxies page, as before the rule: its note says which proxy types need Pro. */
export const HOSTED_PROXIES_ENTRY_UNCHANGED = "";
/** The entry opens the page, and its note says only that. */
export const HOSTED_PROXIES_ENTRY_SITE = "site";
/** The entry says hosted proxies are part of Pro and opens the surface's own upgrade flow. */
export const HOSTED_PROXIES_ENTRY_UPGRADE = "upgrade";

export type HostedProxiesEntry =
  | typeof HOSTED_PROXIES_ENTRY_UNCHANGED
  | typeof HOSTED_PROXIES_ENTRY_SITE
  | typeof HOSTED_PROXIES_ENTRY_UPGRADE;

/** The `reason` of an auth-client refused because hosted proxies are part of Pro. */
export const AUTH_NETWORK_CLIENT_REASON_PROXY_PRO_REQUIRED = "proxy_pro_required";

/**
 * Where someone whose proxy needs go beyond the plans writes to us, as a text
 * shows it: an email address, so a link to it is a mailto. The name is from when
 * the line pointed at the Embed plan; it stays because released packages export it.
 */
export const HOSTED_PROXIES_EMBED_ADDRESS = "support@ur.io";

/** One readout of what to say about hosted proxies (Go `HostedProxiesStatus`). */
export interface HostedProxiesStatus {
  /** What a surface that offers hosted proxies says. */
  prompt: HostedProxiesPrompt;
  /** When the network's hosted proxy stops working without Pro, in unix epoch milliseconds; 0 for any other prompt. */
  endTime: number;
  /** The rule is in force, so no text may say that the free plan has a hosted proxy. */
  partOfPro: boolean;
  /** What a settings entry to the proxies page says and opens. */
  entry: HostedProxiesEntry;
  /**
   * HOSTED_PROXIES_EMBED_ADDRESS with a prompt, for the line that asks someone
   * with special proxy needs to tell us about their use case; else "".
   */
  embedAddress: string;
}

/** The plan fields read here, as they arrive, loosely. */
export interface HostedProxiesPlan {
  pro?: boolean | null;
  hosted_proxies?: string | null;
  hosted_proxies_end_time?: string | null;
}

/** The proxies list as it arrives, loosely: a surface may hand over any part of it. */
export type HostedProxiesList = { plan?: HostedProxiesPlan | null } | null | undefined;

function nothingToSay(): HostedProxiesStatus {
  return {
    prompt: HOSTED_PROXIES_PROMPT_NONE,
    endTime: 0,
    partOfPro: false,
    entry: HOSTED_PROXIES_ENTRY_UNCHANGED,
    embedAddress: "",
  };
}

/**
 * Reads the network's proxies list (GET /network/proxies) into what to say. A
 * missing list, or one whose plan does not report hosted proxies, says nothing.
 */
export function hostedProxiesStatusFor(result: HostedProxiesList): HostedProxiesStatus {
  const status = nothingToSay();
  const plan = result?.plan;
  if (!plan || typeof plan.hosted_proxies !== "string" || plan.hosted_proxies === "") return status;
  status.partOfPro = true;
  status.entry = HOSTED_PROXIES_ENTRY_SITE;
  // a network that holds Pro is never told to upgrade
  if (plan.pro === true) return status;
  if (plan.hosted_proxies === HOSTED_PROXIES_GRACE) {
    const endTime =
      typeof plan.hosted_proxies_end_time === "string" ? parseRfc3339(plan.hosted_proxies_end_time) : null;
    if (endTime !== null) {
      status.prompt = HOSTED_PROXIES_PROMPT_GRACE;
      status.endTime = endTime;
      status.embedAddress = HOSTED_PROXIES_EMBED_ADDRESS;
    }
  } else if (plan.hosted_proxies === HOSTED_PROXIES_PRO_REQUIRED) {
    status.prompt = HOSTED_PROXIES_PROMPT_PRO_REQUIRED;
    status.entry = HOSTED_PROXIES_ENTRY_UPGRADE;
    status.embedAddress = HOSTED_PROXIES_EMBED_ADDRESS;
  }
  return status;
}

/**
 * What to say for a refused auth-client: that hosted proxies are part of Pro
 * when that is the reason, and nothing for any other refusal.
 */
export function hostedProxiesStatusForRefusal(
  refusal: { reason?: string | null } | null | undefined,
): HostedProxiesStatus {
  const status = nothingToSay();
  if (refusal?.reason !== AUTH_NETWORK_CLIENT_REASON_PROXY_PRO_REQUIRED) return status;
  status.prompt = HOSTED_PROXIES_PROMPT_PRO_REQUIRED;
  status.partOfPro = true;
  status.entry = HOSTED_PROXIES_ENTRY_UPGRADE;
  status.embedAddress = HOSTED_PROXIES_EMBED_ADDRESS;
  return status;
}
