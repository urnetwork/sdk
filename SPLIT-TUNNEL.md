# Split tunnel: one model in the sdk for every app

The owner's request, 2026-12-21: "We need to split tunnel rules on all platforms to be the same with shared logic in go. Can we adopt the changes from windows to all platforms?" Two follow-ups:

- "The android app already allows inclusion decisions per app. It sounds like we should make sure the android framework already in place is included in any general go changes".
- "Add tests to the new sdk functions that cover the unique behavior of each app".

This document is the design and the record of the decisions. Phase 1 is the sdk core. It is on `feat/split-unify-1221`, and every app repo has a branch of the same name. The adopters' API reference is the section "API" below.

The rules are the CODESTYLE "SDK" rule and the owner's 2026-12-08 decision: each complex screen has one sdk view controller, and the apps only draw it. Platforms keep only their OS enforcement (the adapter), their installed-app listing and their strings.

## 1. What each app had (2026-12-21)

| | Windows | macOS | iOS | Android | Linux |
|---|---|---|---|---|---|
| App bypass | exe path, driver, children inherit; unavailable on retail installs (unsigned driver) | 15+, signing id, transparent proxy | no (MDM-only) | package, `addDisallowedApplication` | only apps opened from "(outside VPN)" launchers, outside the sdk model |
| App include (allowlist) | yes | no | no | yes, `addAllowedApplication` | no |
| App pin | no UI, but every attributed flow was pinned (R2) | no | no | yes, API 29+ | no |
| Host bypass / tunnel | from activity only | typed, activity, presets | same as macOS | typed, activity (no tunnel UI) | from activity |
| Host pin | no | yes | yes | no | no |
| Host block / allow | inspector | no | no | no | inspector |
| Hidden built-in exclusions | own exe and service | – | – | 12 packages, no UI | – |

The shared model existed: `BlockActionOverride` {Hosts, AppIds, BlockOverride, RouteOverride{Local, Pin}}, connect's host matcher, and `GetLocalOverrideAppIds`/`GetPinnedAppIds`. Everything above it was written four times, and the copies drifted: four mode sets, two host validators, two quick-action copies, and three derivations of the app sets.

## 2. The rule model (`split_tunnel_rule.go`)

### Storage: unchanged

A rule is still a `BlockActionOverride` in LocalState `.block_action_overrides`, per network space. The device's add/remove/set API is unchanged. Android's stored decisions, and every other app's, read back byte for byte, and no stored rule is ever rewritten.

Three fields make a rule mean the same on any device, so rules can sync network-wide later with no format change (owner decision 4). Each field is empty on rules stored before it, and the device rpc carries all three.

| field | meaning |
|---|---|
| `AppIdKind` | the identity the AppIds are in: `android_package`, `apple_signing_id`, `windows_exe_path` or `linux_desktop_id`. `""` means this device's own platform (every rule stored before). |
| `Origin` | `""` (the user), `default` (a built-in default), `import` (migrated from a platform store) or `preset:<id>` |
| `ModifiedTime` | unix ms of the last change (0 = before the field), for last-writer-wins when sync comes |

### Modes

A rule targets hosts or apps. Its mode is read from its shape (`SplitRuleModeOf`). The app shapes are Android's `AppSplitMode.of(local, pin)`, exactly: local is bypass whatever the pin, else pin, else include.

| mode | host rule shape | app rule shape | meaning |
|---|---|---|---|
| bypass | Route{Local} + Block{false} | Route{Local} | outside the tunnel: device address, native DNS, never held by the kill switch, no ad blocker |
| tunnel | Route{remote} | – | through the tunnel (countermand of a broader bypass) |
| include | – | Route{remote} | only included apps use the tunnel (allowlist) |
| pin | Route{remote, Pin} | Route{remote, Pin} | through the tunnel, held to one exit |
| block | Block{true} | – | dropped |
| allow | Block{false} | – | un-blocked (countermand of a blocker or safety block) |

- **Host bypass carries the allow (owner decision 2).** A host bypass stored as a plain local route, which is how every app wrote bypass rules before, reads as bypass. It gets the allow where the rules go to connect (`connectBlockActionOverrides`), so its bytes never change.
- **Hosted devices.** A hosted device still never routes locally, and gets no allow.
- **Mixed rules (R7).** A rule with both hosts and apps is `mixed`. connect applied its hosts to every app. The migration splits it into a host rule, which keeps the id, and an app rule, which does exactly what the one rule did. The editors never write one.

### App identity, and children

`SplitAppIdMatches(kind, ruleId, observedId)` is the one matcher:

- **Windows exe paths:** compared ignoring case and slash direction.
- **Apple signing ids:** compared ignoring case. An id with three or more labels also covers `<id>.<helper>`. This is macOS's helper rule, which never lets a vendor prefix take a whole vendor out.
- **Android packages:** exact.
- **Linux desktop ids:** exact, with or without `.desktop`.

Child processes follow their app wherever the OS allows (`SplitTunnelCapabilities.AppChildProcesses`):

- **Windows:** the driver's process-tree tracking.
- **Linux:** the slice's cgroup.
- **macOS:** helpers by signing id.
- **Android:** one uid per app.

### Precedence and conflicts

Hosts follow connect's merge, which is order-independent (`SplitHostDecision`):

- A block wins over an allow or a bypass.
- A local route wins over a pin.
- A pin wins over a remote route.
- A block stops the route.
- A block also extends to the destination's address cluster in connect. A local route applies only to the destination it matches.

Apps:

- Per app, the first rule that names it decides (the sdk's and Android's dedup). Mode changes go through `AppSplitViewController.SetAppMode`, which keeps one rule per app.
- Allowlist: when any app is included (and the platform can include), only the included apps and the pinned apps use the tunnel. Bypass rules then have no effect, and the screen says so (`IncludeNotice`) and draws them inactive (R4).

### Validation and the shared host checker

- **`ValidateSplitRuleHost(raw, existing)`.** This is Android's `SplitRuleHostInput` and Apple's copy, moved here. It is never more permissive than connect's matcher. It accepts:
  - exact names of two or more ASCII labels;
  - `*.H` and `**.H`;
  - IPv4 and IPv6 addresses, stored canonical, with an IPv4-mapped address stored as IPv4;
  - ranges, stored masked.

  It refuses `not_ascii`, `bad_name`, `bad_wildcard`, `bad_range`, `duplicate`, and `covered` (with the covering value).
- **`SplitHostDecision(overrides, host)`.** The shared host checker. It returns the effective mode and the deciding rule ids, for "already bypassed by *.example.com", and for each app's inspector.
- **`SplitHostResolvesNatively(overrides, name)`.** The DNS decision (owner decision 1).

### Presets

`SplitPresets()`: Microsoft Teams calls and Google Meet calls. These are the ranges each service publishes for routing around a VPN; Apple's list, now every app's. Each preset makes one bypass rule with `Origin preset:<id>`, applied once.

## 3. Storage and migration (`split_tunnel_migration.go`)

`LocalState.MigrateSplitTunnelRules(capabilities, legacyBypassAppIds)` is called once per start, signed in, before the space's device is created. It is idempotent. A record `.split_tunnel_migration` keeps what it has added.

- **Android (lossless).** The stored decisions are read as they are. The 12 hard-coded exclusions are Discord, Session, Solana Mobile ×2, Grass and 7 Spectrum apps (`MainService.defaultExcludedPackageNames`). They become explicit bypass rules with `Origin default`, added once. A default the user removes stays removed, and an app the user already has a rule for keeps the user's rule.
- **Linux.** The "(outside VPN)" launcher copies (`X-URnetwork-Exclude-Source`) come in once as bypass rules by desktop id, with `Origin import`. The app's own entry is never imported. The launchers become derived from the sdk set (the adapter writes and removes them), so the sdk list is the only store.
- **Windows.** Its rules already are sdk rules (`AppIds=[exe path]`). Its separate LocalState/device double write (`UrstUpsertAppRule`) goes away with the view controller.
- **macOS.** The transparent proxy's `providerConfiguration.excluded_apps` is derived from the plan. It is not a store.
- **iOS.** Host rules only. Nothing to migrate.
- **Mixed rules** are split (above).

A sign-out removes the rules and the record with the rest of the space's state: logout wipes settings (owner, 2026-10-02) until rules sync network-wide. The next sign-in starts from the defaults again.

## 4. The two view controllers

Both open from the view controller manager on a DeviceLocal or DeviceRemote, and both follow CODESTYLE "SDK":

- One snapshot with a `Version`.
- One listener.
- Actions.
- Values that the apps map to their own strings: modes, origins, preset ids, labels, reason codes and notes.

Writes go one rule at a time (`AddBlockActionOverride`, which replaces a rule with the same id, and `RemoveBlockActionOverride`). A DeviceRemote that has not heard the device's list yet therefore adds to it instead of replacing it. Rules can be made while disconnected on every platform, which fixes R8 (Windows refused host rules without a session) and Apple's "Connect once to load" gate.

### SplitRulesViewController: the split rules screen, its editor, its presets and the inspector

**State (`SplitRulesSnapshot`):**

- `Version`, `Loaded`, `CanCreateRule`.
- `Rules` (newest first). Each row has `RuleId`, the display `Hosts`, `Mode`, `Origin`, `PresetId` and `ModifiedTime`.
- `EditorModes`: bypass, tunnel, pin, block.
- `Presets`, each with `Applied`.
- `AppsNote`: `app_rules` (link to the app screen) or `hosts_only` (iOS and macOS before 15: "Apple allows per-app VPN only on managed devices…").
- Counts per mode.

**Actions:**

- `ValidateHost`, `CheckHost`.
- `CreateHostRule`, `UpdateHostRule`, `RemoveRule`.
- `ApplyPreset`.
- From an activity row: `EditorChoicesFor` (the values, the `*.<base>` choices and the preselection), `QuickActionsFor` / `RunQuickAction` (Block/Allow and Bypass/Use tunnel), and `RouteLocally` (the safety row's offer).

The quick-action labels are `block`, `allow`, `bypass`, `tunnel`, `remove_block`, `remove_allow`, `remove_bypass` and `remove_tunnel`.

This replaces:

- Windows' `CreateSplitRule`/`CreateTunnelRule`/`CreateBlockRule`/`UpdateSplitRule` and `ConnectPage::QuickActionFor`.
- Linux's `QuickAction.hpp`, `AddHostBlockRule`/`AddHostRouteRule` and its sheet filter.
- Android's and Apple's `SplitRuleHostInput`.
- Apple's `SplitRulePreset` and its mode mapping.

**Each row draws its real kind, which fixes R3.** Windows drew every override as an amber "Local" chip, app rules and block rules included.

### AppSplitViewController: the app rules screen

**State (`AppSplitSnapshot`):**

- `Version`, `Loaded`.
- `Supported`: the screen and its Settings row show only when true.
- `Availability`, `UnavailableReason`, `CanAddRule`.
- `Modes`: the platform's, in order.
- `AppMode`.
- `IncludeNotice`.
- `ChildProcesses`.
- `Rows`: ruled apps first, then the installed apps, each sorted by name. A row has:
  - `AppId`, `Name`, `Installed`;
  - `Mode` (`""` = Default);
  - `Origin` (`default` draws a "Default" tag);
  - `Active`;
  - `Modes`, the row's choices.
- Counts per mode.

**Actions:** `SetCapabilities`, `SetInstalledApps` (the platform's list), and `SetAppMode(appId, mode)`, where Default removes the rule.

**While the mechanism is unavailable** (Windows' unsigned driver, Linux without cgroup v2):

- No rule can be added.
- A row with a rule offers only its own mode and Default, so the rule is kept for when it can apply, or cleared.

This is Windows' `AppSplitPresentation`, now every platform's. The screen replaces:

- Android's `AppSplitRulesScreen`, `AppSplitRulePolicy` and `AppRuleMode.toRouteOverride`.
- Windows' `AppRulesSheet` logic, `UrstUpsertAppRule` and `UrstRemoveAppRule`.
- macOS's Apps section rules.

## 5. The enforcement adapter and the capability matrix (`split_tunnel_plan.go`, `split_tunnel_enforcement.go`)

The platform opens `SplitTunnelEnforcement` where it enforces: Android's VpnService, the Windows and Linux daemons, and the macOS app that configures the proxy. It gives the enforcement its capabilities and its `SplitTunnelAdapter`. The adapter gets each `SplitTunnelPlan` the rules make:

- `AppMode` (none, denylist or allowlist).
- `BypassAppIds` or `TunnelAppIds`.
- `PinnedAppIds`.
- `AppChildProcesses`.
- The four rules of the owner's decisions, which are always true:
  - `BypassDnsNative`;
  - `KillSwitchHoldsTunnelOnly`;
  - `EnforceWhileCapturing`;
  - `Ipv6FollowsDecisions`.
- `ChangedAppIds`: the apps whose decision changed since the last plan; `*` means the mode moved into or out of allowlist. The adapter resets their open connections.
- `HostRulesChanged`.

**The derivation is Android's** (`tunnelAppSplit`, `vpnPacketFlowMode`), now every platform's: in allowlist mode, the included apps and the pinned apps use the tunnel, and the platform's own apps are never in a set. The pure helpers `SplitTunnelAppOutside`, `SplitTunnelAppHeldByKillSwitch` and `SplitTunnelAppResolvesNatively` give every firewall and every test the same answers.

**The capability matrix (`NewSplitTunnelCapabilities(platform, osMajorVersion)`):**

| | app bypass | app include | app pin | children | host rules |
|---|---|---|---|---|---|
| Android | yes | yes | API 29+ (`getConnectionOwnerUid`) | uid | yes |
| iOS | no (per-app VPN is MDM-only) | no | no | – | yes |
| macOS | 15+ (NETransparentProxy) | no (needs MDM per-app VPN) | no (no flow owner in the packet tunnel) | helpers | yes |
| Windows | yes, while the driver loads | yes, while the driver loads | no until FlowOwner answers new TCP flows | yes | yes |
| Linux | yes, while cgroup v2 + nft socket cgroupv2 | yes (include slice) | no (sock_diag → cgroup not built) | cgroup | yes |

The screens show only what this says. No app forks on its platform. Runtime availability is the adapter's:

- **Windows:** `Available` / `NotSigned` / `Blocked` / `LoadFailed`.
- **Linux:** `NotCgroupV2` / `NftMissing` / `SocketCgroupUnsupported` / `RulesRefused`.

**Pins (R2).** `DeviceLocal.SetFlowOwnerLookup` now keeps connect's contract whatever the platform answers:

- The lookup reaches connect only while an app is pinned.
- An answer counts only when it names a pinned app, returned in the rule's spelling.

Windows' lookup, which answered the owner of every attributable flow, pins nothing it was not asked to. Android's memo becomes optional.

## 6. Owner decisions (2026-12-21, all decided)

1. **DNS for bypassed apps and hosts: native, like their traffic. Tunnelled apps keep the VPN's DNS.**
   - Recommended because a tunnel-side answer is exit-geo and can send a local connection to a far CDN node.
   - The cost: the bypassed names are visible to the local resolver. That is inherent in bypassing.
   - Apps: each adapter (Android already; macOS's proxy dials by hostname; Linux redirects to a daemon forwarder; Windows: the driver and dnscache limit, see risks).
   - Hosts: the sdk, phase 1b.
2. **The kill switch on: excluded apps and hosts go out. The kill switch protects only traffic meant for the VPN.**
   - Recommended because otherwise a bypass silently stops working when the kill switch is on.
   - The cost: those apps and hosts leak by design. That is what bypass means.
   - Encoded in the plan and in the host translation.
3. **Include mode: yes wherever the OS can enforce it** (Android, Windows, Linux). It is hidden on macOS (bypass, 15+) and on iOS (host rules only), by the capability flags.
   - Recommended because Android users rely on it.
   - The cost: the precedence footgun. One included app moves every other app out, which the screen states and draws.
4. **Rules stay per device, wiped on logout, for now.** The model is sync-ready (`AppIdKind`, `Origin`, `ModifiedTime`, stable ids), so network-wide sync needs no format change. Sync also needs deletion tombstones, a separate record, when it comes.

## 7. What Android already has and how the sdk adopts it

| Android today | sdk equivalent |
|---|---|
| `AppSplitMode` EXCLUDED/INCLUDED/PINNED = `of(local, pin)` | `SplitRuleModeOf` on an app rule: bypass/include/pin, the same reading; `NewSplitAppRule` makes the same shapes |
| per-app storage: `BlockActionOverride{AppIds=[package], RouteOverride{Local, Pin}}` in `.block_action_overrides` | unchanged; lossless (round-trip test); `AppIdKind ""` reads as `android_package` |
| `AppSplitRulePolicy.partition`, `isIncludeMode`, `isRuleActive` | `AppSplitSnapshot.AppMode`, `IncludeNotice`, `SplitAppRow.Active` |
| `AppRuleMode.toRouteOverride`, `copyOverride` | `AppSplitViewController.SetAppMode` |
| `MainService.tunnelAppSplit` (inversion, pinned union in allowlist minus defaults/excluded/self) | `NewSplitTunnelPlan` → `TunnelAppIds` / `BypassAppIds` (pinned in the allow set, self via `SelfAppIds`) |
| `vpnPacketFlowMode` ALLOWLIST/DENYLIST | `SplitTunnelPlan.AppMode`; ESCAPE stays Android's (a provide-only tunnel, not a rule) |
| `configureVpnTunnel`: `addAllowedApplication` / `addDisallowedApplication` | the Android adapter applies the plan's sets unchanged (OS enforcement stays in the app) |
| `sanitizeTunnelAppSplit` (drop own package, uninstalled) | own package: `SelfAppIds`; uninstalled: stays in the adapter (PackageManager) |
| `PinnedAppFlowLookup` + `applyPinnedAppLookup` (installed only while pinned) | the contract, now enforced by the device for every platform (`pinnedOnlyFlowOwnerLookup`) |
| `defaultExcludedPackageNames` (12 hidden) | seeded once as visible default bypass rules (`Origin default`) |
| `SplitRuleHostInput` (355 lines) | `ValidateSplitRuleHost` |
| `SplitRulePersistencePolicy` (offline writes to LocalState) | per-rule device writes work offline through DeviceRemote; the migration is the only direct LocalState write |
| no host tunnel/pin/block/allow UI | all host modes from `SplitRulesViewController` |

Android's adoption is mostly deleting: the policy, partition, input validation, default list and set derivation go. The Compose screens draw the two snapshots, and `MainService` applies `SplitTunnelPlan`.

## 8. Fixes the unification includes (from the 12-21 comparison)

- **R1: the Windows firewall blocked excluded apps, and in allowlist mode every non-included app.** It must be fixed before any signed driver ships.
  - The WFP policy (`BuildFilterSet`) takes the plan's outside set: app-scoped permits for `BypassAppIds`, or in allowlist mode a permit for all but `TunnelAppIds`. It does this in every state, the kill switch included (`KillSwitchHoldsTunnelOnly`).
  - Test: `BuildFilterSet` driven with an excluded path (SPLIT-WIN).
- **R2: Windows' FlowOwner pinned every attributable flow.** Fixed in the sdk device for every platform (above). Windows also stops answering when nothing is pinned.
- **R3: Windows drew every rule as "Local".** Rows now carry their real mode from `SplitRulesViewController`.
- **Rule changes reaching existing connections.** `SplitTunnelPlan.ChangedAppIds` and `HostRulesChanged`.
  - Windows resets the changed apps' TCP flows; the driver redirects only new sockets.
  - Android rebuilds the interface (and `reconcilePfd` on package events).
  - macOS cancels relays.
  - Linux reinstalls the marks.
- **IPv6 on Windows.** `Ipv6FollowsDecisions`: a v4-only tun keeps the v6 floor for tunnel-bound traffic. The driver already redirects both families for outside apps.
- **R4: the include footgun.** `IncludeNotice` and inactive bypass rows on every platform that offers include.
- **R5: Linux per-app outside the model.** Imported, and the launchers derived from the plan.
- **R6: wrong copy.** `split_rules_info_note` claimed a local route extends to the address cluster. Only blocks do. The copy is corrected with the adopters' strings.
- **R7: mixed rules.** Split by the migration; never written.
- **R8: Windows host rules needed a session.** Per-rule device writes work offline.
- **R9: Android's hidden exclusions.** Explicit defaults.
- **Stale text:** the `GetLocalOverrideAppIds` comment (fixed here), ur.io `TOUR-LINUX.md`/`FAQ.md`, and linux `docs/linux_agent_help.md` (adopters).

## 9. Phases

1. **sdk core (this branch, merged once the sdk suite passes).** The model, precedence, validation, host checker, presets, migration, plan, enforcement, the two view controllers, the R2 device filter, decision 2's host translation, and the c abi and bindings regenerated. Deterministic tests are listed below. About 1 day.
2. **sdk/connect packet path (phase 1b, SPLITUNIFY).** About 1–2 days, with connect tests.
   - Names a bypass decides resolve over the device's local sockets on the tunnel's DNS path (decision 1 for hosts).
   - While the kill switch holds traffic with no window (no multi client), bypass-host traffic routes locally and bypassed names resolve natively (decision 2 in the held state).
   - The sdk cannot attribute lookups that reach the stand-in through a system resolver (mDNSResponder, dnscache). Native DNS for excluded *apps* while held stays each adapter's.
3. **Adoption, in parallel, on `feat/split-unify-1221` in each app repo** (SPLIT-ANDROID, SPLIT-WIN, SPLIT-APPLE, SPLIT-LINUX). Each adopter:
   - calls the migration;
   - draws both view controllers;
   - implements the adapter;
   - deletes its local rule logic;
   - adds strings via localizations.

   Effort: Android about 1 day; Windows about 2 days (R1 WFP, driver sets, FlowOwner, sheets, VM build); macOS/iOS about 1.5 days; Linux about 2 days (include slice, native DNS forwarder, launcher derivation). ur.io has no split settings, so only its docs change.

### Risks

- **Windows.**
  - The driver is still unsigned, so app rules stay unavailable on retail installs. R1 must land with its test before a signed driver ships.
  - dnscache attributes lookups to svchost, so excluded apps' DNS stays tunnel-side unless the driver redirects their own port-53 sockets.
  - FlowOwner misses most new TCP flows, so pin stays off on Windows.
- **macOS.**
  - Include is impossible without MDM.
  - The proxy must run whenever the tunnel captures, not only while connected (decision 2). Apple adopted this.
- **Android.**
  - With system "Block connections without VPN", Android itself blocks excluded apps. The app should say so (`isLockdownEnabled`).
  - Package events must reconcile the interface.
- **Linux.**
  - Per-app rules apply only to apps started through the launchers. Flatpak and Snap move apps out of the slice.
  - Include mode needs the include slice and an inverse mark.
- **All platforms.**
  - Bypass is unencrypted by URnetwork by design (classical and PQ).
  - A host bypass now also skips the ad blocker. That is the consistent reading of "as if URnetwork were off".
  - Behaviour changes ship with the next nightly once each app merges. Phase 1 alone changes two things: the kill switch with legacy host bypass rules (decision 2), and Windows' implicit pins (R2).

### Test plan per platform (compile checks only for apps, per the no-app-tests rule)

- **sdk:** the tests below (`go test -run TestSplitTunnel`, `-race`), the route-locally composed tests, the binding equality guard, and the cgo generator's currentness tests.
- **Android:** `compileDebugKotlin`, plus the Go round-trip test of its stored decisions.
- **Windows:** the VM build; the host harness for `BuildFilterSet` with excluded paths and allowlist mode; FlowOwner unit tests.
- **macOS/iOS:** a type-check of the changed files; the Go root tests the Apple branch carries.
- **Linux:** the mini unit run (`AppSplit`, `NativeDns`, `IncludeMode`), and `g++ -fsyntax-only` in the 22.04 container.

## 10. Tests (sdk, phase 1)

Each test names the platform behaviour it pins, through the shared functions with that platform's capabilities. All data is synthetic: `.example` hosts, RFC 5737/3849 addresses, made-up app ids.

| test | pins |
|---|---|
| `TestSplitTunnelWindowsIncludeAndBypassByExePathWithChildren` | Windows include/bypass by exe path, case/slash-insensitive, allowlist sends non-included apps direct, children follow |
| `TestSplitTunnelWindowsBypassByExePathDenylist` | Windows denylist |
| `TestSplitTunnelWindowsKillSwitchHoldsOnlyTunnelTraffic` | the firewall inputs: excluded out under the kill switch, only VPN-bound held, allowlist non-included direct |
| `TestSplitTunnelWindowsIpv6FollowsDecisions` | IPv6: plan flag, v6 routes, v6 host ranges, v4-mapped and v6 range normalization |
| `TestSplitTunnelWindowsFlowOwnerAnswersOnlyPinnedApps` | R2: no lookup without a pin; answers filtered to pinned apps |
| `TestSplitTunnelWindowsBlockAndAllowFromActivity` | inspector Block/Allow from activity, state from the live rules |
| `TestSplitTunnelWindowsUnavailableKeepsRules` | unsigned driver: no new rules, existing kept or cleared |
| `TestSplitTunnelAndroidIncludeBypassPinPerPackage` | Android modes per package, allowlist with pinned apps, pin needs API 29 |
| `TestSplitTunnelAndroidStoredDecisionsMigrateLosslessly` | round trip of Android's stored JSON; the sets equal Android's legacy derivation |
| `TestSplitTunnelAndroidBuiltInExclusionsAreExplicitDefaults` | the 12 exclusions as visible defaults, once; user rule wins; removal sticks |
| `TestSplitTunnelAndroidBypassedAppsResolveNatively` | native DNS for bypassed apps, every platform's plan |
| `TestSplitTunnelAndroidPinLookupInstalledOnlyWhilePinned` | the lookup installed only while a pin exists, on the device |
| `TestSplitTunnelAndroidAppRulesScreen` | rows, default tag, include precedence, mode changes keep one rule, self excluded |
| `TestSplitTunnelMacosExcludeOnlyFrom15` | macOS bypass only from 15, include has no effect, helper matching |
| `TestSplitTunnelMacosKillSwitchLetsExcludedTrafficOut` | excluded apps out under the kill switch (a change) |
| `TestSplitTunnelMacosHostModesAndPresets` | host bypass/tunnel/pin and the Teams/Meet presets |
| `TestSplitTunnelIosHostRulesOnly` | iOS: host rules only, app rules no effect |
| `TestSplitTunnelLinuxLauncherExcludesMigrateIntoModel` | launcher excludes imported once, self never |
| `TestSplitTunnelLinuxTypedHostsAndNativeDnsForBypass` | typed host validation; native DNS for bypassed hosts |
| `TestSplitTunnelLinuxActivityAndTypedHostRules` | rules from activity and typed, quick route actions, update |
| `TestSplitTunnelPrecedenceLocalOverPinOverRemote` | precedence; block wins; app first rule wins |
| `TestSplitTunnelHostValidationRefusesConflicts` | duplicate and covered values |
| `TestSplitTunnelViewControllerOptionsPerCapabilities` | visible options per capability set, all five platforms |
| `TestSplitTunnelSyncReadySerializationRoundTrip` | json and rpc round trip of the new fields; legacy reads; foreign kinds kept, not applied |
| `TestSplitTunnelLogoutWipesRules` | logout wipes rules and the migration record |
| `TestSplitTunnelMixedRuleSplitsInTwo` | R7 |
| `TestSplitTunnelRuleChangesReachOpenConnections` | the adapter's changed apps and host-rule signal |
| `TestSplitTunnelSnapshotsVersionEveryChange` | snapshot versions move on list-only changes |
| `TestSplitTunnelKillSwitchLetsLegacyBypassHostOut` | decision 2 on a real connect multi client, legacy rule; hosted still never local |
| `TestSplitTunnelKillSwitchLetsBypassHostOutAndBlockWins` | decision 2 with the canonical bypass; block wins |

## API

The adopters' reference, with the C abi names, is the job's `SDK-API.md`; it is kept in step with this list.

- **Model:**
  - `SplitRuleModeOf`, `SplitRuleKindOf`;
  - `NewSplitHostRule(hosts, mode)`, `NewSplitAppRule(appId, kind, mode)`;
  - `ValidateSplitRuleHost`, `SplitHostDecision`, `SplitHostResolvesNatively`;
  - `SplitPresets`, `SplitAppIdMatches`, `SplitTunnelDefaultBypassApps`;
  - the `SplitMode*`, `SplitAppIdKind*`, `SplitRuleOrigin*` and `SplitHostError*` constants.
- **Capabilities and plan:**
  - `NewSplitTunnelCapabilities(platform, osMajorVersion)`;
  - `SplitTunnelCapabilities{Platform, AppIdKind, AppBypass, AppInclude, AppPin, AppChildProcesses, HostRules, AppSplitAvailability, AppSplitUnavailableReason, SelfAppIds}`;
  - `NewSplitTunnelPlan(overrides, capabilities)`;
  - `SplitTunnelAppOutside`, `SplitTunnelAppHeldByKillSwitch`, `SplitTunnelAppResolvesNatively`.
- **Adapter:**
  - `SplitTunnelAdapter.ApplySplitTunnelPlan(plan)`;
  - `device.OpenSplitTunnelEnforcement()` with `SetCapabilities`, `SetAdapter`, `GetPlan`.
- **Migration:** `LocalState.MigrateSplitTunnelRules(capabilities, legacyBypassAppIds)`.
- **View controllers:**
  - `device.OpenSplitRulesViewController()`: `GetSnapshot`, `AddListener`, `SetCapabilities`, `ValidateHost`, `CheckHost`, `CreateHostRule`, `UpdateHostRule`, `RemoveRule`, `ApplyPreset`, `EditorChoicesFor`, `QuickActionsFor`, `RunQuickAction`, `RouteLocally`.
  - `device.OpenAppSplitViewController()`: `GetSnapshot`, `AddListener`, `SetCapabilities`, `SetInstalledApps`, `SetAppMode`.
- **Kept for the apps until they adopt:** `GetLocalOverrideAppIds`, `GetPinnedAppIds`, `BlockActionViewController.GetLocalOverrideAppIds`.
