// The URnetwork api client alone — no wasm, no DOM — for a MV3 service
// worker, a web worker or any fetch-only runtime:
//
//   import { createURNetworkApiClient } from "@urnetwork/sdk/client";
//
// The package root ("@urnetwork/sdk") re-exports all of this too.

export * from "./api_client";
export * from "./client_info";
export * from "./session_limit";
export * from "./sign_in_code";
export * from "./insufficient_balance_notice";
// the kind of a call's failure, and one keyed operation (SDK-W1)
export * from "./api_error_kind";
export * from "./idempotent_operation";
// a sign-up that resumes with its key after its answer was lost (SDK-W2)
export * from "./sign_up_resume";
// what is said about hosted proxies once they are part of Pro, for the browser
// extension's service worker, whose proxy is one
export * from "./utils/hosted_proxies";
// what it shows between a sign-in and Connect then, and what Pro costs
export * from "./utils/pro_step";
export {
  URNetworkApiClient,
  createURNetworkApiClient,
  OPENAPI_SPEC_VERSION,
  OPENAPI_SPEC_SHA256,
} from "./generated/client";
// the spec's schema types, as a namespace so a spec name (e.g.
// OpenAPI.AuthLoginArgs) never collides with a hand-written or Go-reflected
// type of the same name
export type * as OpenAPI from "./generated/openapi";
export { URNetworkAPI } from "./api";
export type { URNetworkAPIConfig } from "./api";
