/**
 * The paywall impression (`paywall.shown`): one event each time a surface
 * that sells Pro is presented, carrying where it was opened from.
 *
 * This is the TypeScript twin of `sdk/client_events_paywall.go`: the
 * functions have the Go names in camelCase, and the constants the Go names in
 * UPPER_SNAKE_CASE. The Go version is what the apps bind; this is what the
 * web imports. The two must stay in step, and
 * test/paywall_purchase_vectors.json holds the vectors both test suites
 * replay. The entry points and features are closed sets, the same in the
 * server schema, which refuses a whole event for a value outside them; a
 * value outside them here becomes `other` (an entry point) or is left out (a
 * feature), so the impression still counts.
 *
 * The page sends one event per presentation of a sheet, not per render.
 */

export const EVENT_PAYWALL_SHOWN = "paywall.shown";

/** The onboarding's plan picker, its first step. */
export const PAYWALL_ENTRY_POINT_ONBOARDING_PLAN = "onboarding_plan";
/** The onboarding's welcome-offer page, its last step. */
export const PAYWALL_ENTRY_POINT_ONBOARDING_OFFER = "onboarding_offer";
/** A plan button the user chose with no other reason in view: Get Pro, Upgrade, Change or Renew. */
export const PAYWALL_ENTRY_POINT_GET_PRO = "get_pro";
/** The balance ran out or is running out: an out-of-data notice, a connect the balance refused. */
export const PAYWALL_ENTRY_POINT_OUT_OF_DATA = "out_of_data";
/** A Pro feature the network does not have; the event's feature names it. */
export const PAYWALL_ENTRY_POINT_FEATURE_GATE = "feature_gate";
/** A payment that did not go through: the past due notice, or a refused purchase tried again. */
export const PAYWALL_ENTRY_POINT_PAYMENT_FAILED = "payment_failed";
/** A campaign email's offer link. */
export const PAYWALL_ENTRY_POINT_EMAIL_LINK = "email_link";
/** Anything else, and any value outside this set. */
export const PAYWALL_ENTRY_POINT_OTHER = "other";

/** The network's client limit: a device held at the limit, or a proxy over it. */
export const PAYWALL_FEATURE_CLIENT_LIMIT = "client_limit";
/** A SOCKS, WireGuard or OpenVPN proxy (pro.yml socks_proxy, wireguard_proxy and openvpn_proxy). */
export const PAYWALL_FEATURE_PROXY_PROTOCOL = "proxy_protocol";
/** A proxy whose exit no other proxy of the network uses. */
export const PAYWALL_FEATURE_UNIQUE_EXIT = "unique_exit";

export const PAYWALL_ENTRY_POINTS: readonly string[] = Object.freeze([
  PAYWALL_ENTRY_POINT_ONBOARDING_PLAN,
  PAYWALL_ENTRY_POINT_ONBOARDING_OFFER,
  PAYWALL_ENTRY_POINT_GET_PRO,
  PAYWALL_ENTRY_POINT_OUT_OF_DATA,
  PAYWALL_ENTRY_POINT_FEATURE_GATE,
  PAYWALL_ENTRY_POINT_PAYMENT_FAILED,
  PAYWALL_ENTRY_POINT_EMAIL_LINK,
  PAYWALL_ENTRY_POINT_OTHER,
]);

export const PAYWALL_FEATURES: readonly string[] = Object.freeze([
  PAYWALL_FEATURE_CLIENT_LIMIT,
  PAYWALL_FEATURE_PROXY_PROTOCOL,
  PAYWALL_FEATURE_UNIQUE_EXIT,
]);

/** An event's name and props, as the page's event queue takes them. */
export interface ClientEventDraft {
  name: string;
  props: Record<string, string | number | boolean>;
}

/**
 * A surface that sells Pro was presented. `entryPoint` is one of the
 * PAYWALL_ENTRY_POINT_* values; `feature` one of the PAYWALL_FEATURE_*
 * values, sent only with PAYWALL_ENTRY_POINT_FEATURE_GATE; `offer` whether
 * the welcome offer is on the surface.
 */
export function newPaywallShownEvent(entryPoint: string, feature: string, offer: boolean): ClientEventDraft {
  let entry = typeof entryPoint === "string" ? entryPoint.trim() : "";
  if (!PAYWALL_ENTRY_POINTS.includes(entry)) entry = PAYWALL_ENTRY_POINT_OTHER;
  const props: Record<string, string | number | boolean> = { entry_point: entry };
  const named = typeof feature === "string" ? feature.trim() : "";
  if (entry === PAYWALL_ENTRY_POINT_FEATURE_GATE && PAYWALL_FEATURES.includes(named)) {
    props.feature = named;
  }
  props.offer = offer === true;
  return { name: EVENT_PAYWALL_SHOWN, props };
}
