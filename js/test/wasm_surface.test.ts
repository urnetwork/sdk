import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const source = (relative: string): string =>
  readFileSync(new URL(relative, import.meta.url), "utf8");

// Only SDK-owned exported closes return a join promise. The inbound transport
// callback remains synchronous and must not be confused with a WASM owner.
test("owned WASM close promises do not change caller-supplied transport callbacks", () => {
  const declarations = source("../src/types.ts");
  for (const name of ["ProxyDevice", "DeviceRemote", "ConnectViewController", "ContractDetailsViewController",
    "ContractViewController", "BlockActionViewController", "OptimizeViewController", "LocationsViewController", "DevicesViewController",
    "PointsLeaderboardViewController", "ProviderLocationsViewController", "PeerViewController",
    "AccountPreferencesViewController", "NetworkUserViewController", "FeedbackViewController", "ReferralCodeViewController",
    "SubscriptionBalanceViewController", "AccountDeletionViewController", "PlanChangeViewController", "TrialQuestionViewController", "AccountHost"]) {
    const body = declarations.match(new RegExp(`export interface ${name}\\b[\\s\\S]*?\\n}`))?.[0];
    assert.match(body || "", /close\(\): Promise<void>/, name);
  }
  const transport = declarations.match(/export interface DeviceRpcTransportConnection[\s\S]*?\n}/)?.[0];
  assert.match(transport || "", /close\(\): void/);
  assert.match(source("../account_host.go"), /m\["close"\] = jsViewControllerClose\(/);
  assert.match(source("../device_remote.go"), /m\["close"\] = jsViewControllerClose\(device.Close, socketHandles.close, subprotocolHandles.close\)/);
  assert.match(source("../main.go"), /"close": jsViewControllerClose\(proxyDevice.Close\)/);
  assert.match(source("../main.go"), /m\["close"\] = jsViewControllerClose\(device.Close, handles.close\)/);
});

// The WASM bindings are authored in Go while the public declarations are
// authored in TypeScript. Keep a small explicit baseline for the
// contract-details surface so a rename cannot compile on one side and become
// undefined at runtime on the other.
test("contract-details declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const deviceRuntime = source("../device_remote.go");
  const controllerRuntime = source("../view_controllers.go");

  for (const method of [
    "openContractDetailsViewController",
    "openClientContractDetailsViewController",
    "openProviderContractDetailsViewController",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`));
    assert.match(deviceRuntime, new RegExp(`m\\[\"${method}\"\\]`));
  }

  for (const method of [
    "getContractRows",
    "setAtTop",
    "pendingCount",
    "getClientContractRows",
    "getProviderContractRows",
    "addContractRowsListener",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`));
    assert.match(controllerRuntime, new RegExp(`m\\[\"${method}\"\\]`));
  }

  for (const field of [
    "sendContracts",
    "receiveContracts",
    "sendByteCount",
    "receiveByteCount",
    "lastActivityMillis",
    "closing",
  ]) {
    assert.match(declarations, new RegExp(`\\b${field}\\s*:`));
    assert.match(controllerRuntime, new RegExp(`\"${field}\"\\s*:`));
  }
});

// The provider status a JavaScript provider shows reads these bindings
// (device_remote.go): the provide state, the provider's connected state and
// client limit status, and the provider traffic with its contract rows.
test("provider status declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const deviceRuntime = source("../device_remote.go");
  const controllerRuntime = source("../view_controllers.go");

  for (const method of [
    "addProvidePausedChangeListener",
    "getProvideMode",
    "setProvideMode",
    "addProvideModeChangeListener",
    "addProvideChangeListener",
    "getProviderConnected",
    "getClientLimitStatus",
    "addClientLimitStatusChangeListener",
    "retryClientLimit",
    "retryClientLimitAfterChange",
    "getProviderPacketStats",
    "addProviderPacketStatsChangeListener",
    "getProviderEgressContractDetails",
    "getProviderIngressContractDetails",
    "addProviderEgressContractDetailsChangeListener",
    "addProviderIngressContractDetailsChangeListener",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`), method);
    assert.match(deviceRuntime, new RegExp(`m\\["${method}"\\]`), method);
  }

  for (const field of [
    "retryTime",
    "prompt",
    "contractId",
    "contractUsedByteCount",
    "contractByteCount",
    "contractBitRate",
    "contractTransferPath",
    "sourceId",
    "destinationId",
    "streamId",
  ]) {
    assert.match(declarations, new RegExp(`\\b${field}\\s*:`), field);
    assert.match(deviceRuntime, new RegExp(`"${field}"\\s*:`), field);
  }

  // the contract details controller's entries carry the stream id too
  const entry = declarations.match(/export interface ContractEntry\b[\s\S]*?\n}/)?.[0];
  assert.match(entry || "", /\bstreamId\s*:/);
  assert.match(controllerRuntime, /"streamId"\s*:/);
});

// Same guard for the block-action surface, whose runtime lives in
// view_controllers2.go.
test("block-action declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const controllerRuntime = source("../view_controllers2.go");

  for (const method of [
    "getBlockStats",
    "getBlockActions",
    "getWindowDurationSeconds",
    "setWindowDurationSeconds",
    "getMaxBlockActions",
    "setMaxBlockActions",
    "addBlockActionsListener",
    "addBlockActionStatsListener",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`));
    assert.match(controllerRuntime, new RegExp(`m\\[\"${method}\"\\]`));
  }

  // BlockAction feed row fields (jsBlockAction) and the BlockStats counters
  // (jsBlockStats)
  for (const field of [
    "time",
    "block",
    "local",
    "ips",
    "hosts",
    "matchedIps",
    "matchedHosts",
    "allowedCount",
    "blockedCount",
  ]) {
    assert.match(declarations, new RegExp(`\\b${field}\\s*:`));
    assert.match(controllerRuntime, new RegExp(`\"${field}\"\\s*:`));
  }

  // the row's reading, the sdk's one rule for every app (sdk 9203a138): the
  // "Safety rule" chip, the "Route locally" offer and what decided the action,
  // declared on BlockAction itself and set by jsBlockAction
  const blockAction = declarations.match(/export interface BlockAction \{[\s\S]*?\n}/)?.[0] || "";
  const jsBlockAction = controllerRuntime.match(/func jsBlockAction\([\s\S]*?\n}\n/)?.[0] || "";
  for (const [field, runtime] of [
    ["reason", "a.Reason"],
    ["safetyRule", "a.SafetyRule"],
    ["offersRouteLocal", "a.OffersRouteLocal"],
    ["hasBlockOverride", "a.BlockOverride != nil"],
    ["hasRouteOverride", "a.RouteOverride != nil"],
    ["packetCount", "a.PacketCount"],
    ["byteCount", "a.ByteCount"],
  ]) {
    assert.match(blockAction, new RegExp(`\\b${field}: (string|boolean|number);`), field);
    assert.ok(jsBlockAction.includes(`"${field}":`) && jsBlockAction.includes(runtime), field);
  }
  assert.match(blockAction, /\boverrideId\?: string;/);
  assert.match(jsBlockAction, /m\["overrideId"\] = a.OverrideId.String\(\)/);
});

test("hosted DeviceRemote requires the server instance and surfaces sync refusals", () => {
  const declarations = source("../src/types.ts");
  const publicWrapper = source("../src/index.ts");
  const runtime = source("../device_remote.go");

  assert.match(declarations, /\binstanceId\s*:\s*string/);
  assert.match(declarations, /\bgetSyncError\s*\(/);
  assert.match(publicWrapper, /options\.instanceId/);
  assert.match(runtime, /len\(args\) < 6/);
  assert.match(runtime, /sdk\.ParseId\(args\[5\]\.String\(\)\)/);
  assert.doesNotMatch(runtime, /instanceId := sdk\.NewId\(\)/);
  assert.match(runtime, /m\["getSyncError"\]/);
});

test("extension DeviceRemote exposes an opaque transport without page credentials", () => {
  const declarations = source("../src/types.ts");
  const publicWrapper = source("../src/index.ts");
  const loader = source("../src/loader.ts");
  const runtime = source("../device_remote.go");
  const main = source("../main.go");

  assert.match(declarations, /interface DeviceRpcTransport\b/);
  assert.match(declarations, /open\(callbacks: DeviceRpcTransportCallbacks\)/);
  assert.match(declarations, /interface ExtensionDeviceRemoteOptions\b/);
  assert.match(publicWrapper, /createExtensionDeviceRemote/);
  assert.match(publicWrapper, /options\.transport/);
  const extensionOptions =
    declarations.match(/interface ExtensionDeviceRemoteOptions[\s\S]*?\n}/)?.[0] ?? "";
  assert.doesNotMatch(extensionOptions, /(proxyUrl|signedProxyId|apiBaseUrl)/);
  assert.match(runtime, /sdk\.NewExtensionDeviceRemote/);
  assert.match(main, /URnetworkNewExtensionDeviceRemote/);
  assert.match(loader, /URnetworkNewExtensionDeviceRemote/);
});

// Same guard for the account-plane and peer controllers (view_controllers3.go)
// and the account host (account_host.go).
test("account host and controller declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const controllerRuntime = source("../view_controllers3.go");
  const hostRuntime = source("../account_host.go");
  const deviceRuntime = source("../device_remote.go");

  assert.match(deviceRuntime, /m\["openPeerViewController"\]/);
  assert.match(declarations, /\bopenPeerViewController\s*\(/);

  for (const method of [
    "getPeers",
    "getPeerCount",
    "getConnectedCount",
    "addPeersListener",
    "getAllowProductUpdates",
    "updateAllowProductUpdates",
    "addAllowProductUpdatesListener",
    "getEarningsEmailView",
    "getEarningsEmailError",
    "updateEarningsEmail",
    "addEarningsEmailViewListener",
    "fetchNetworkUser",
    "getNetworkUser",
    "updateNetworkUser",
    "addNetworkUserUpdateErrorListener",
    "addNetworkUserUpdateSuccessListener",
    "addIsUpdatingListener",
    "sendFeedback",
    "setEmailReason",
    "addIsSendingFeedbackListener",
    "getReferralCode",
    "addReferralCodeListener",
    "getIsPro",
    "getAvailableByteCount",
    "getCurrentSubscription",
    "getPurchaseConfirmationState",
    "startPurchaseConfirmation",
    "jwtRefreshed",
    "addSubscriptionBalanceChangeListener",
    "addPurchaseConfirmationListener",
    "addAccountDeletionListener",
    "cancelPage",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`));
    assert.match(controllerRuntime, new RegExp(`m\\[\"${method}\"\\]`));
  }

  // the referral controller's snapshot and actions, which ur.io's referral
  // panel and Refer and earn draw: declared on the referral controller itself
  // and bound by its own constructor
  const referralDeclaration = declarations.match(/export interface ReferralCodeViewController\b[\s\S]*?\n}/)?.[0] || "";
  const referralRuntime = controllerRuntime.match(/func jsReferralCodeViewController\([\s\S]*?\n}\n/)?.[0] || "";
  for (const method of [
    "getSnapshot",
    "addSnapshotListener",
    "retry",
    "refreshReferralNetwork",
    "updateReferralNetwork",
    "unlinkReferralNetwork",
    "referralCodeComplete",
  ]) {
    assert.match(referralDeclaration, new RegExp(`\\b${method}\\s*\\(`), method);
    assert.match(referralRuntime, new RegExp(`m\\[\"${method}\"\\]`), method);
  }
  assert.match(declarations, /export type \{[^}]*\bReferralSnapshot\b[^}]*\} from "\.\/generated\/types"/);

  for (const method of [
    "openLocationsViewController",
    "openDevicesViewController",
    "openAccountPreferencesViewController",
    "openNetworkUserViewController",
    "openFeedbackViewController",
    "openReferralCodeViewController",
    "openSubscriptionBalanceViewController",
    "openAccountDeletionViewController",
    "openPlanChangeViewController",
    "openTrialQuestionViewController",
    "getNetworkClients",
    "removeNetworkClient",
    "getNetworkReferralCode",
    "validateReferralCode",
    "setNetworkReferral",
    "getReferralNetwork",
    "unlinkReferralNetwork",
    "authCodeCreate",
    "networkDelete",
    "getLeaderboard",
    "getNetworkLeaderboardRanking",
    "setNetworkLeaderboardPublic",
    "getNetworkReliability",
    "getNetworkRedeemedBalanceCodes",
    "redeemBalanceCode",
    "checkBalanceCode",
    "subscriptionBalance",
    "getNetworkUser",
    "snNetworkConsentChallenge",
    "snNetworkConsentSubmit",
    "snNetworkConsentStatus",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`));
    assert.match(hostRuntime, new RegExp(`m\\[\"${method}\"\\]`));
  }

  for (const field of ["colorHex"]) {
    assert.match(declarations, new RegExp(`\\b${field}\\s*:`));
    assert.match(deviceRuntime, new RegExp(`\"${field}\"\\s*:`));
  }
});

// ur.io's create forms draw the sign-up referral code field from the sdk
// ReferralCodeEntry, opened with no session, as the apps' create forms do.
test("referral code entry declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const runtime = source("../referral_code_entry.go");
  assert.match(source("../main.go"), /js.Global\(\).Set\("URnetworkNewReferralCodeEntry", js.FuncOf\(NewReferralCodeEntry\)\)/);
  const loader = source("../src/loader.ts");
  assert.match(loader, /URnetworkNewReferralCodeEntry: any;/);
  assert.match(loader, /URnetworkNewReferralCodeEntry: runtimeGlobal.URnetworkNewReferralCodeEntry,/);
  const index = source("../src/index.ts");
  assert.match(index, /createReferralCodeEntry\(options: ReferralCodeEntryOptions\): ReferralCodeEntry \{/);
  assert.match(index, /URnetworkNewReferralCodeEntry\(options.apiUrl, options.platformUrl\)/);
  const entry = declarations.match(/export interface ReferralCodeEntry \{[\s\S]*?\n}/)?.[0] || "";
  for (const method of ["close", "getSnapshot", "addListener", "setCode", "checkNow"]) {
    assert.match(entry, new RegExp(`\\b${method}\\(`), method);
    assert.match(runtime, new RegExp(`m\\["${method}"\\] = `), method);
  }
  assert.match(declarations, /export type ReferralCodeVerdict = "unchecked" \| "checking" \| "valid" \| "invalid" \| "capped" \| "check_failed";/);
  assert.match(declarations, /export type \{[^}]*\bReferralCodeEntrySnapshot\b[^}]*\} from "\.\/generated\/types"/);
  const snapshot = source("../src/generated/types.ts").match(/export interface ReferralCodeEntrySnapshot \{[\s\S]*?\n}/)?.[0] || "";
  for (const field of ["code", "verdict", "create_code"]) {
    assert.match(snapshot, new RegExp(`\\b${field}: string;`), field);
  }
});

// The post quantum identity rows (sdk f828a7a0), the device's own and the
// providers', carry the hash in the forms the screens show, so a page draws
// the sdk's grouping rather than its own.
test("post quantum identity declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const runtime = source("../post_quantum_identity.go");
  assert.match(source("../device_remote.go"), /m\["openPostQuantumIdentityViewController"\] = js.FuncOf\(/);
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  assert.match(deviceRemote, /openPostQuantumIdentityViewController\(\): PostQuantumIdentityViewController;/);
  const controller = declarations.match(/export interface PostQuantumIdentityViewController \{[\s\S]*?\n}/)?.[0] || "";
  for (const method of ["close", "start", "stop", "getOwnIdentity", "getProviderIdentityRows", "addPostQuantumIdentityListener"]) {
    assert.match(controller, new RegExp(`\\b${method}\\(`), method);
  }
  assert.match(runtime, /lifecycle\(m, vc.Start, vc.Stop, closeController\)/);
  for (const method of ["getOwnIdentity", "getProviderIdentityRows", "addPostQuantumIdentityListener"]) {
    assert.match(runtime, new RegExp(`m\\["${method}"\\] = js.FuncOf\\(`), method);
  }
  const row = declarations.match(/export interface PostQuantumIdentityRow \{[\s\S]*?\n}/)?.[0] || "";
  for (const [field, type] of [["clientId", "string"], ["publicKey", "Uint8Array"], ["publicKeyHash", "string"], ["displayHash", "string"], ["groupedHash", "string"]]) {
    assert.match(row, new RegExp(`\\b${field}: ${type};`), field);
    assert.match(runtime, new RegExp(`"${field}":`), field);
  }
});

// The connect screen's Optimize control draws the sdk's snapshot as it is, so
// a page needs every field and state under the same names.
test("optimize declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const runtime = source("../optimize.go");
  assert.match(source("../device_remote.go"), /m\["openOptimizeViewController"\] = js.FuncOf\(/);
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  assert.match(deviceRemote, /openOptimizeViewController\(\): OptimizeViewController;/);
  const controller = declarations.match(/export interface OptimizeViewController \{[\s\S]*?\n}/)?.[0] || "";
  for (const method of ["close", "start", "stop", "getSnapshot", "optimize", "addListener"]) {
    assert.match(controller, new RegExp(`\\b${method}\\(`), method);
  }
  assert.match(runtime, /lifecycle\(m, vc.Start, vc.Stop, closeController\)/);
  for (const method of ["getSnapshot", "optimize", "addListener"]) {
    assert.match(runtime, new RegExp(`m\\["${method}"\\] = js.FuncOf\\(`), method);
  }
  const snapshot = declarations.match(/export interface OptimizeSnapshot \{[\s\S]*?\n}/)?.[0] || "";
  for (const field of ["version", "shown", "state", "canTap", "progress", "automatic", "result", "removedCount", "textKey"]) {
    assert.match(snapshot, new RegExp(`\\b${field}: `), field);
    assert.match(runtime, new RegExp(`"${field}": `), field);
  }
});

// Any program with a device runs Optimize without the control.
test("the device's own optimize declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  for (const method of ["optimize", "getOptimizeStatus", "addOptimizeStatusChangeListener", "getAutomaticOptimize", "setAutomaticOptimize"]) {
    assert.match(deviceRemote, new RegExp(`\\b${method}\\(`), method);
    assert.match(source("../device_remote.go"), new RegExp(`m\\["${method}"\\] = js.FuncOf\\(`), method);
  }
  const status = declarations.match(/export interface OptimizeStatus \{[\s\S]*?\n}/)?.[0] || "";
  const runtime = source("../optimize.go").match(/func jsOptimizeStatus\([\s\S]*?\n}/)?.[0] || "";
  for (const field of ["supported", "state", "canTap", "progress", "automatic", "result", "removedCount", "testRunId"]) {
    assert.match(status, new RegExp(`\\b${field}: `), field);
    assert.match(runtime, new RegExp(`"${field}": `), field);
  }
});

test("suggestEmojiTag declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const main = source("../main.go");
  assert.match(declarations, /\bsuggestEmojiTag\s*\(/);
  assert.match(source("../account_host.go"), /m\["suggestEmojiTag"\]/);
  assert.match(source("../device_remote.go"), /m\["suggestEmojiTag"\]/);
  assert.match(main, /URnetworkSuggestEmojiTag/);
});

test("license declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const device = declarations.match(/export interface Device extends[\s\S]*?\n}/)?.[0] || "";
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  assert.match(device, /getLicenses\(app: LicenseApp\): LicenseInfo\[\]/);
  assert.match(deviceRemote, /getLicenses\(app: LicenseApp\): LicenseInfo\[\]/);
  assert.match(source("../main.go"), /m\["getLicenses"\] = js.FuncOf\(/);
  assert.match(source("../main.go"), /js.Global\(\).Set\("URnetworkGetLicenses", js.FuncOf\(jsGetLicenses\)\)/);
  assert.match(source("../device_remote.go"), /m\["getLicenses"\] = js.FuncOf\(/);
  const info = declarations.match(/export interface LicenseInfo \{[\s\S]*?\n}/)?.[0] || "";
  const runtime = source("../license.go");
  assert.match(info, /\bkind: "data" \| "software" \| "font";/);
  assert.match(runtime, /"kind":/);
  for (const field of ["name", "version", "origin", "url", "spdx", "copyright", "notice", "text"]) {
    assert.match(info, new RegExp(`\\b${field}: string;`), field);
    assert.match(runtime, new RegExp(`"${field}":`), field);
  }
});

test("filteredLocations declarations match the WASM runtime", () => {
  const declarations = source("../src/types.ts");
  const index = source("../src/index.ts");
  const loader = source("../src/loader.ts");
  const main = source("../main.go");
  const runtime = source("../view_controllers2.go");

  // the global, registered by main.go and surfaced by the loader and URNetwork
  assert.match(main, /js.Global\(\).Set\("URnetworkFilteredLocationsFromResult", js.FuncOf\(FilteredLocationsFromResult\)\)/);
  assert.match(main, /return jsFilteredLocations\(sdk.GetFilteredLocationsFromResult\(&result, filter\)\)/);
  assert.match(loader, /URnetworkFilteredLocationsFromResult: any;/);
  assert.match(loader, /URnetworkFilteredLocationsFromResult: runtimeGlobal.URnetworkFilteredLocationsFromResult/);
  assert.match(index, /filteredLocations\(\s*result: [^)]*string,\s*filter: string = "",?\s*\): FilteredLocations \| null/);
  assert.match(index, /URnetworkFilteredLocationsFromResult\(json, filter\)/);

  // the go side takes (resultJson string, filter string)
  assert.match(main, /args\[0\].Type\(\) != js.TypeString/);

  // every group key jsFilteredLocations emits is declared, and vice versa
  const filtered = declarations.match(/export interface FilteredLocations \{[\s\S]*?\n}/)?.[0] || "";
  const emitted = runtime.match(/func jsFilteredLocations[\s\S]*?\n}/)?.[0] || "";
  const runtimeKeys = [...emitted.matchAll(/"(\w+)":/g)].map((m) => m[1]).sort();
  const declaredKeys = [...filtered.matchAll(/^\s{2}(\w+): /gm)].map((m) => m[1]).sort();
  assert.deepEqual(declaredKeys, runtimeKeys);
  assert.deepEqual(runtimeKeys, ["bestMatches", "cities", "countries", "devices", "promoted", "regionGroups", "regions"]);
  assert.match(filtered, /regionGroups: RegionGroupInfo\[\];/);

  const group = declarations.match(/export interface RegionGroupInfo \{[\s\S]*?\n}/)?.[0] || "";
  const groupRuntime = runtime.match(/func jsRegionGroupList[\s\S]*?\n}/)?.[0] || "";
  assert.match(group, /region: ConnectLocationInfo \| null;/);
  assert.match(group, /cities: ConnectLocationInfo\[\];/);
  assert.match(groupRuntime, /"region": region,/);
  assert.match(groupRuntime, /"cities": jsConnectLocationList\(group.Cities\),/);

  // each location is the ConnectLocationInfo shape jsConnectLocation emits
  const info = declarations.match(/export interface ConnectLocationInfo \{[\s\S]*?\n}/)?.[0] || "";
  const location = source("../device_remote.go").match(/func jsConnectLocation\([\s\S]*?\n}/)?.[0] || "";
  for (const key of ["name", "locationType", "countryCode", "providerCount", "colorHex",
    "connectLocationId", "locationId", "locationGroupId", "clientId", "bestAvailable"]) {
    assert.match(location, new RegExp(`"${key}"`), key);
    assert.match(info, new RegExp(`\\b${key}\\??: `), key);
  }
});

// The web's connect options (mode, Fixed IP, post quantum encryption) reach the
// hosted device only through these bindings; a declaration without its runtime
// key would leave ur.io's Fixed IP toggle storing a choice nothing applies.
test("performance-profile declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const runtime = source("../device_remote.go");
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  assert.match(deviceRemote, /getPerformanceProfile\(\): PerformanceProfile \| null;/);
  assert.match(deviceRemote, /setPerformanceProfile\(profile: PerformanceProfile \| null\): void;/);
  assert.match(deviceRemote, /addPerformanceProfileChangeListener\(\s*cb: \(profile: PerformanceProfile \| null\) => void,?\s*\): Unsubscribe;/);
  for (const method of ["getPerformanceProfile", "setPerformanceProfile", "addPerformanceProfileChangeListener"]) {
    assert.match(runtime, new RegExp(`m\\["${method}"\\] = js.FuncOf\\(`), method);
  }

  // every key jsPerformanceProfile emits is declared, and parsed back
  const emitted = runtime.match(/func jsPerformanceProfile\([\s\S]*?\n}/)?.[0] || "";
  const parsed = runtime.match(/func parsePerformanceProfile\([\s\S]*?\n}/)?.[0] || "";
  const profile = declarations.match(/export interface PerformanceProfile \{[\s\S]*?\n}/)?.[0] || "";
  const windowSize = declarations.match(/export interface WindowSizeSettings \{[\s\S]*?\n}/)?.[0] || "";
  for (const key of ["windowType", "windowSize", "allowDirect", "postQuantumEncryption"]) {
    assert.match(emitted, new RegExp(`"${key}":`), key);
    assert.match(parsed, new RegExp(`"${key}"`), key);
    assert.match(profile, new RegExp(`\\b${key}: `), key);
  }
  for (const key of ["windowSizeMin", "windowSizeMax", "windowSizeMinP2pOnly", "windowSizeHardMax",
    "windowSizeReconnectScale", "keepHealthiestCount", "ulimit"]) {
    assert.match(emitted, new RegExp(`"${key}":`), key);
    assert.match(parsed, new RegExp(`"${key}"`), key);
    assert.match(windowSize, new RegExp(`\\b${key}\\??: number;`), key);
  }
  assert.match(declarations, /export type WindowType = "auto" \| "quality" \| "speed";/);
});

// A page re-applies its own device settings on this event (the first connect,
// a recreated hosted device), so a rename on either side would leave every
// recreated device on its provisioned settings without an error anywhere.
test("device configuration changed declaration matches the WASM runtime key", () => {
  const declarations = source("../src/types.ts");
  const runtime = source("../device_remote.go");
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  assert.match(deviceRemote, /addDeviceConfigurationChangedListener\(cb: \(\) => void\): Unsubscribe;/);
  assert.match(runtime, /m\["addDeviceConfigurationChangedListener"\] = js.FuncOf\(/);
  assert.match(runtime, /device\.AddDeviceConfigurationChangedListener\(&jsDeviceConfigurationChangedListener\{cb: cb\}\)/);
});

// ur.io shows "This session was signed out from another device." only for the
// trusted cause, which it reads from the account host or the device remote,
// and the session controller's error carries the same fact as a flag.
test("logout cause declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const accountHost = declarations.match(/export interface AccountHost\b[\s\S]*?\n}/)?.[0] || "";
  const deviceRemote = declarations.match(/export interface DeviceRemote extends[\s\S]*?\n}/)?.[0] || "";
  for (const [name, body] of [["AccountHost", accountHost], ["DeviceRemote", deviceRemote]]) {
    assert.match(body, /getAuthLogoutCause\(\): AuthLogoutCause;/, name);
  }
  assert.match(declarations, /export type AuthLogoutCause = "session_revoked" \| "";/);
  assert.match(source("../account_host.go"), /m\["getAuthLogoutCause"\] = js\.FuncOf\([\s\S]*?api\.GetAuthLogoutCause\(\)/);
  assert.match(source("../device_remote.go"), /m\["getAuthLogoutCause"\] = js\.FuncOf\([\s\S]*?device\.GetAuthLogoutCause\(\)/);
  const sessionError = source("../src/generated/types.ts").match(/export interface ClientSessionError \{[\s\S]*?\n}/)?.[0] || "";
  assert.match(sessionError, /\bsession_revoked: boolean;/);
});

// The dns resolver surface (ADBLOCK3RD E3, C5, I3): the selection the device
// derives the lists from, the resolver status and the blocked-lookups count,
// declared in TypeScript as the WASM bindings in device_remote.go map them.
test("dns resolver declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const deviceRuntime = source("../device_remote.go");

  for (const method of [
    "getDnsResolverSettings",
    "setDnsResolverSettings",
    "getDefaultDnsResolverSettings",
    "addDnsResolverSettingsChangeListener",
    "getDnsResolverStatus",
    "addDnsResolverStatusChangeListener",
    "getDnsBlockedCount",
  ]) {
    assert.match(declarations, new RegExp(`\\b${method}\\s*\\(`), method);
    assert.match(deviceRuntime, new RegExp(`m\\["${method}"\\]`), method);
  }

  const settings = declarations.match(/export interface DnsResolverSettings\b[\s\S]*?\n}/)?.[0] || "";
  for (const field of ["presetId", "presetPersonalId"]) {
    assert.match(settings, new RegExp(`\\b${field}\\s*:`), field);
    assert.match(deviceRuntime, new RegExp(`"${field}"\\s*:`), field);
    // the page's object is read back with the same key
    assert.match(deviceRuntime, new RegExp(`str\\("${field}"\\)`), field);
  }

  const status = declarations.match(/export interface DnsResolverStatus\b[\s\S]*?\n}/)?.[0] || "";
  for (const field of ["state", "verification", "presetId", "sinceTime", "blockedCount"]) {
    assert.match(status, new RegExp(`\\b${field}\\s*:`), field);
    assert.match(deviceRuntime, new RegExp(`"${field}"\\s*:\\s*`), field);
  }
});

// The sdk's reading of a failure it rejects with (api_error.go, sdk
// api_error_kind.go): main.go sets the two globals, the loader hands them to
// URNetwork.apiErrorKindFor and apiErrorRetryAfterMillisFor, and the kinds
// the page names are the sdk's own.
test("api error kind declarations match WASM runtime keys", () => {
  const runtime = source("../main.go");
  const loader = source("../src/loader.ts");
  const index = source("../src/index.ts");
  const declarations = source("../src/types.ts");
  for (const name of ["URnetworkApiErrorKindFor", "URnetworkApiErrorRetryAfterMillisFor"]) {
    assert.match(runtime, new RegExp(`js\\.Global\\(\\)\\.Set\\("${name}"`), name);
    assert.match(loader, new RegExp(`\\b${name}: any;`), name);
    assert.match(loader, new RegExp(`\\b${name}: runtimeGlobal\\.${name},`), name);
    assert.match(index, new RegExp(`const \\{ ${name} \\} = getWasmGlobals\\(\\)`), name);
  }
  assert.match(index, /\bapiErrorKindFor\(error: unknown\)/);
  assert.match(index, /\bapiErrorRetryAfterMillisFor\(error: unknown\)/);

  const apiError = source("../api_error.go");
  assert.match(apiError, /jsApiErrorKindKey\s+= "apiErrorKind"/);
  assert.match(apiError, /jsApiErrorRetryAfterMillisKey\s+= "retryAfterMillis"/);

  // Release preparation moves the Go SDK to the major-version directory
  // named by the JS module's dependency.
  const sdkMajor = source("../go.mod").match(/^\s*github\.com\/urnetwork\/sdk\/(v\d+)\s+/m)?.[1];
  const sdkSource = sdkMajor ? `../../${sdkMajor}/api_error_kind.go` : "../../api_error_kind.go";
  const goKinds = [...source(sdkSource).matchAll(/^\tApiErrorKind\w+\s+=\s+"(\w+)"$/gm)]
    .map((match) => match[1])
    .sort();
  const union = source("../src/api_error_kind.ts").match(/export type ApiErrorKind = ([^;]+);/)?.[1] || "";
  const tsKinds = [...union.matchAll(/"(\w+)"/g)].map((match) => match[1]).sort();
  assert.equal(goKinds.length, 6);
  assert.deepEqual(tsKinds, goKinds);
});

// The account changes that re-check what they did, on the account host
// (SDK-W3): account_host.go registers each, and src/types.ts declares it.
test("account host re-check declarations match WASM runtime keys", () => {
  const declarations = source("../src/types.ts");
  const runtime = source("../account_host.go");
  const host = declarations.match(/export interface AccountHost\b[\s\S]*?\n}/)?.[0] || "";
  for (const method of [
    "authEmailChangeAndRecheck",
    "authEmailChangeConfirmAndRecheck",
    "authEmailChangeStatus",
    "authEmailChangeCancel",
    "snWalletDisconnectCode",
    "snWalletDisconnectAndRecheck",
  ]) {
    assert.match(host, new RegExp(`\\b${method}\\s*\\(`), method);
    assert.match(runtime, new RegExp(`m\\["${method}"\\]`), method);
  }
  for (const field of ["outcome", "result", "error_kind", "retry_after_millis"]) {
    const recheck = declarations.match(/export interface Recheck<R>[\s\S]*?\n}/)?.[0] || "";
    assert.match(recheck, new RegExp(`\\b${field}\\??\\s*:`), field);
  }
});
