# AUTHZ-CLIENT: which credential the SDK sends

The server refuses a client token on the routes that administer the network or
the account (`server/api/route_authz.go`, `server/AUTHZ1.md`). Until this
change, a device installed its client token (`by_client_jwt`) as the `Api`'s
only credential. After that, every SDK call, account administration included,
carried the client token. The apps passed only because the 27 App admin routes
still accept a client token from an ordinary network.

## What the SDK does now

- **Two credentials in one `Api`.** The current credential is `GetByJwt()`,
  which is the device's client token once a device starts. The network
  credential is the network's sign-in token (a `by_jwt` with no `client_id`)
  or an API key (`urn_…`). It is kept beside the client token
  (`api_network_credential.go`).
- **Where the network credential comes from.**
  - `SetByJwt(networkCredential)` at sign-in sets it.
  - After a relaunch, the device adopts the `by_jwt` that its LocalState
    pairs with the client, when the `Api` holds none.
  - The SDK never adopts a client token as the network credential. Shipped
    Apple extensions stored a client token as `by_jwt`, and that value is
    ignored.
  - An app's `by_jwt` can hold a client token too: an earlier SDK stored each
    refreshed client token there, over the sign-in token. Such an app keeps
    its device and has no network credential. Its account needs a sign-in, as
    after a rejected one (`AccountSignInRequired`,
    `LocalAuthStateSnapshot.GetAccountSignInRequired`).
  - It never keeps another network's credential.
- **What keeps it and what ends it.** It survives device start, client token
  refresh and device close, and a renewal replaces it with the renewed token.
  It ends when:
  - `SetByJwt` is called with any other value: sign-out (`""`), a client token
    (which replaces the session), or another network's token;
  - the server confirms that it rejects the client token, which signs the app
    out;
  - the server rejects the network token itself when it is renewed (401).
    That ends only the network credential, as described under Renewal.

  A hosted device's session `Api` never receives a network credential.
- **Renewal.** `/auth/refresh` refreshes only client tokens ("Client ID is
  required"), and the SDK refreshes the client token on the schedule of
  `apiTokenRefreshSettings` (`device_token_manager.go`), described under When
  below. The network token renews at `POST /auth/network-refresh`
  (`api_network_credential_renewal.go`), a Network only route.
  - **Which `Api` renews.** An `Api` renews the network token it keeps beside
    a device's client token when the LocalState that device started from
    stores exactly that token. That is the apps' `Api`:
    - Android: the network space's `Api`, which its in-process DeviceLocal
      and every account screen use.
    - Apple: the app's network space `Api`, which its DeviceRemote and every
      account screen use. The network extension has its own LocalState and
      never stores a network token (shipped extensions kept a client token in
      `by_jwt`), so it never renews.

    Nothing else renews: ur.io's account host (ur.io keeps and renews its own
    token), a headless backend, and a hosted device's session `Api` have no
    LocalState behind a network token. One `Api` has one renewer.
  - **When.** On the client token's schedule (`apiTokenRefreshSettings` in
    `device_token_manager.go`): at the token's point between 40% and 50% of
    its lifetime, measured from `iat`, so never later than its half-life. The
    point is a hash of the token's id (`jti`), else of its signature, else of
    its whole text (an unsigned token without an id, or text that is not a
    JWT), so points are uniform across tokens: every renewal answers a token
    with its own point, clients that renewed together do not stay in lockstep,
    and every process that loads a token takes the same point. A restart
    therefore moves no token's point and renews nothing early, but a token
    loaded past its point renews at once, including every token whose point
    passed while its app was not running: after a fleet-wide outage those
    renew together when the apps come back (before the window they renewed 5
    minutes after the load). Within one process, a renewal is never sooner
    than 5 minutes after the previous renewal of the same token, also when a
    device starts from another LocalState that keeps it. The floor is not
    persisted: another process, or this one relaunched, may renew a token that
    is already past its point at once, so a renewal that answers such a token
    (a device clock far ahead of the server's) can renew once more right after
    a relaunch. A token with no `exp` (a legacy token) or an expired one
    renews at once. That works while the server still accepts it (vault
    `auth.yml` `reject_missing_expiration` and `reject_expired` off), which is
    how the installed base moves to renewable tokens before those gates flip.
    An API key never renews: it does not expire, and the server refuses it.
  - **Persisted.** The renewal replaces `by_jwt` in LocalState with a
    compare-and-swap that keeps the client token, the instance and the device
    owner. A sign-out or a new sign-in that races it wins, and the renewal is
    discarded. A relaunch adopts the renewed token. When another `Api` sharing
    the LocalState renewed first, this one keeps that token instead.
  - **Outcomes.**
    - A 401 drops the network credential from the `Api` only:
      `HasNetworkCredential()` goes false, the device keeps its client token,
      LocalState keeps both tokens, and the app is not signed out. The `Api`
      does not adopt the rejected token again; a new sign-in starts over.
    - A refusal in the result, or a renewal that names another identity,
      stops renewal and keeps the token.
    - Transient failures back off: 10 seconds plus jitter that doubles from 30
      seconds to 15 minutes. A device transport that becomes usable ends the
      wait of a failed renewal.
    - Another 4xx (a server that predates the route answers 404) waits a day.
    - A renewal that answers a token already due (no `exp`, or a skewed clock)
      is spaced from 5 minutes, doubling to 7 days.
- **How a credential is chosen.** The choice is made at the request seam
  (`getHttpPostRaw`, `getHttpGetRaw`, `getHttpPostStreamRaw`), from the method
  and path. `apiAdminRouteAccess` mirrors the server's App admin and Network
  only classes.
  - On an admin route, the request carries the network credential.
  - With no network credential, the call fails with
    `ErrNetworkCredentialRequired`, and the message names the route. The
    request is not sent, and the SDK never falls back to the client token.
  - Every other route carries the current credential, unchanged.
  - The network credential is never sent to a URL outside the API.
- **New public API.**
  - `Api.HasNetworkCredential() bool`, on gomobile and in the C ABI as
    `urnet_api_has_network_credential`.
  - The Go error `ErrNetworkCredentialRequired`.
  - Go only: `Api.NetworkRefreshSyncWithContextAndJwt(ctx, byJwt)`, the
    renewal request for a Go owner that keeps its network token outside a
    LocalState (the subnet miner's token file). It answers a
    `RefreshJwtResult`; a 401 satisfies `ConfirmedClientRefreshRejection`.
    gobind and the C ABI skip it (it takes a `context.Context`).

  Nothing existing changed signature.

## Call → credential

The "before" column describes an app with a running device.

| Server class | SDK calls | Before | Now |
|---|---|---|---|
| App admin (`GET` and `POST /account/payout-wallet` have no SDK call since USDC payouts ended on 2026-11-12. Since 2026-12-15 also the purchases paid with the network's own money, server AUTHZ1.md §12: `POST /stripe/payment-intent`, `POST /subscription/stripe/payment-sheet`, `POST /pay/gamma/intent`, `POST /pay/gift/gamma-intent`, `GET /pay/gift/gamma-orders`, and `POST /subscription/stripe/trial-answer`; the SDK calls the three Stripe ones) | `GetNetworkClients` (DevicesViewController), `GetNetworkUser` (NetworkUserViewController), `SetNetworkLeaderboardPublic`, `SetPointsLeaderboardPublic`, `SetEmojiTag`, `NetworkBlockLocation`, `NetworkUnblockLocation`, `AccountPreferencesUpdate` (AccountPreferencesViewController), `EpochEarningsEmailUpdate`, `CreateStripePaymentIntent`, `StripePaymentSheet`, `StripeCreateCustomerPortal`, `CreateAccountWallet`, `GetAccountWallets`, `RemoveWallet` (WalletViewController), `VerifySeekerHolder`, `GetAccountPayments`, `UnlinkReferralNetwork`, `SetNetworkReferral`, `ChangeNetworkName`, `ClaimNetworkName`, `GetNetworkRedeemedBalanceCodes` | client token | **network credential** |
| Network only | `NetworkDelete`, `TeamDelete`, `AuthCodeCreate`, `AddAuth`, `RemoveAuth`, `GenerateSeedphrase`, `RegenerateSeedphrase`, `WalletCircleInit`, `WalletBalance`, `WalletCircleTransferOut`, `NetworkUserUpdate` (NetworkUserViewController.UpdateNetworkUser), `CreateApiKey`, `ListApiKeys`, `DeleteApiKey`, the agent keys' `RevokeApiKey`, `SetApiKeyPolicy` and `GetApiKeyUsage` (an agent key may revoke itself and read its own usage), `SnNetworkWalletMappingChallengeSync[WithContext]`, `RegisterNetworkClientSyncWithContext`, `SubscriptionPlanChangePreview` and `SubscriptionPlanChange` (the change of a monthly card plan to yearly) | client token (server 403) | **network credential** |
| Network only (renewal) | the renewer's `POST /auth/network-refresh` (internal) | none (new) | **the network token it renews** |
| Own client payout | `SnWalletMappingChallengeSync[WithContext]`, `SnSetWallet[Sync[WithContext]]`, `SnGetWallet[SyncWithContext]` | client token | client token. These are the provider's own client. The server refuses them only for an Embed network's client token, and an Embed backend never sends one there |
| Own device | `GetSidecarAvailability` and the shell's own question | network token | the shell asks with the network token while the space holds one, and otherwise with the device's client token, all that Windows' and Linux's apps keep over a restart. `GetSidecarAvailability` sends the network token alone. The server refuses an Embed network's client token |
| Own client | `AuthNetworkClient[SyncWithContext]`, `DeviceSetName`, `RemoveNetworkClient[Sync…]` | client token | client token. The server limits it to its own client and its children. `RemoveNetworkClientSyncWithContextAndJwt` sends the credential its caller passes |
| Client | `RefreshJwt` (`/auth/refresh`), `GetLeaderboard`, `WalletValidateAddress`, `SubscriptionBalance[ForStorefront]`, `SubscriptionCreatePaymentId`, `GetNetworkReferralCode`, `GetReferralNetwork`, `SendFeedback`, log upload, `AccountPreferencesGet`, `GetTransferStats`, `GetNetworkLeaderboardRanking`, `GetAccountPoints`, `GetNetworkBlockedLocations`, `GetNetworkReliability`, `GetProviderStatus`, `CreateSolanaPaymentIntent`, `CreateStripeCheckoutSession`, `RedeemBalanceCode`, `CheckBalanceCode`, `VerifyPlayPurchase`, `VerifyAppleTransaction`, `OnboardingOfferIssue`, `StripePrices`, `ClientEventsSend`, `AccountEpochs`, `SnHead`, `SnPoolClaimSync` | client token | client token |
| Public | `AuthLogin`, `AuthWalletChallenge`, `AuthLoginWithPassword`, `AuthVerify`, `AuthPasswordReset`, `AuthVerifySend`, `NetworkCheck`, `NetworkCreate`, `AuthCodeLogin`, `GetProviderLocations`, `FindProviderLocations`, `FindProviders2`, `ValidateReferralCode`, `GetPointsLeaderboard`, `OnboardingClick`, `OnboardingFeedbackToken`, `SnEpoch`. These send none: `GetClientKeySync…`, `VerifyKeysSync…`, `SnValidateWallet` | current | current |

The compute usage read `GET /compute/paygo` uses the current credential.
On a device, `Api.ComputePaygo` sends the client token. Its response
contains no billing account identifiers. The setup route
`POST /compute/paygo` belongs to the signed-in web page. It requires the
network credential and a current Owner or Billing admin. The device SDK
offers only the read. A credit checkout cannot activate metered billing.

The Gamma intent, gift intent and gift orders routes are App admin routes even
before the SDK has calls for them. They require the network credential because
they spend or report spending from the network's deposit.

An `Api` that holds only a network credential sends it on every route, as
before. That covers the sign-in phase before a device starts, the ur.io
account host and remotes, and backends.

`api_network_credential_test.go` pins each call to its route and
credential. `TestApiCredentialCasesCoverEverySdkRoute` fails for
any SDK route without a row. `TestApiAdminRoutesMatchTheServer` compares the
SDK's table with the server's `api/route_authz.go` at the pinned server commit
(see "The server route pin"), class by class, and fails on a server class that
the SDK has not decided on.

## The server route pin

The SDK's route tests and its agent key wire tests compare the SDK with the
server at one pinned commit, never with a server checkout beside it. A server
merge alone does not change their verdict. The pin moves only in an SDK commit
(owner decision, 2026-12-21).

- `testdata/server-route-pin.txt` is the pin. It holds the server commit, then
  every route that the server's `api/route_authz.go` classifies at that commit
  (`routeAccessByRoute`), one route a line with its class. The server's
  `TestEveryRouteIsClassified` keeps that table equal to the routes the server
  serves. `tools/serverroutepin` writes the pin; do not edit it by hand.
- `TestApiAdminRoutesMatchTheServer` is strict against the pin:
  - every App admin and Network only route of the pinned server is in
    `apiAdminRouteAccess`, with the same class;
  - every route there is an admin route of the pinned server, or a planned
    one (`sdkApiUrlsPlannedOnServer`);
  - a class the SDK does not know fails.
- `TestSdkApiUrlsMatchServerRoutes` requires every URL the SDK calls (every
  `fmt.Sprintf("%s/...", apiUrl)` in its sources) to be a route of the pinned
  server, of any method, or a planned one.
- The agent key wire tests, `TestAgentKeyWireMatchesTheServer`
  (`api_agent_key_test.go`) and `TestAgentKeyCallWireMatchesTheServer`
  (`api_agent_key_calls_test.go`), hold the agent key calls' request and
  answer types, the answers their tests serve, the usage query and the calls'
  routes to the server's sources at the pinned commit:
  `model/agent_key_model.go`, `model/agent_usage_model.go`,
  `model/account_api_key_model.go`, `controller/account_api_key_controller.go`,
  `api/handlers/agent_handlers.go` and `api/api.go`. They read each with
  `git -C ../server show <commit>:<path>`, as the tool reads
  `api/route_authz.go`: never from the working tree, and never fetching, so
  the state of the server checkout beside the SDK does not change their
  verdict. When `../server` is missing or does not hold the commit they fail;
  they never skip (owner decision, 2026-12-21). A field, route or query key
  the server gains, drops or renames fails them when the pin moves to it.

To move the pin, run these from the SDK repo. The server repository must be
at `../server` and hold the commit: the tool reads it with `git show`, never
from its working tree, and never fetches. `-server <dir>` names another
server repository.

```sh
go run ./tools/serverroutepin check origin/main   # what changed since the pin
go run ./tools/serverroutepin update <server commit on main>
go test -run '^(TestApiAdminRoutesMatchTheServer|TestSdkApiUrlsMatchServerRoutes|TestAgentKeyWireMatchesTheServer|TestAgentKeyCallWireMatchesTheServer)$' .
```

Decide the credential of each administration route the check lists, in
`apiAdminRouteAccess` and its row in the table above, in the same commit as
the pin. Bring the agent key wire to the server's there too, where the wire
tests fail at the new commit. To review a pin change, run
`go run ./tools/serverroutepin verify`: it renders the pin again from its own
commit and exits 1 if the two differ by a byte.

`check` reports drift. Its exit codes are those of the server's
`local/source-graph/nightly-lock-check.sh`:
- 0 when the server at the ref (`HEAD` by default) serves the pinned routes
  with the pinned classes;
- 1 when it differs;
- 2 when it cannot tell, for example when the repository lacks the commit.

These are the built tool's codes. Through `go run`, any failure exits 1 and
go prints the tool's own code (`exit status 2`). A script that needs the codes
builds the tool first: `go build -o <dir>/serverroutepin ./tools/serverroutepin`.

It lists first the differences the SDK must decide: an administration route
or class added, removed or changed, a removed route (the SDK may call it),
and a class the SDK does not know.

Right after the gofmt gate, `test.sh` builds the tool and runs it against the
server beside the SDK (`../server`):
- `verify` fails the suite when the pin is not the route table of its own
  commit: a pin edited by hand, or its commit line moved without `update`. The
  content of a commit never changes, so a server merge cannot change this
  verdict. When the server is missing or lacks the commit, `verify` cannot
  tell (exit 2) and the suite goes on; the agent key wire tests then fail in
  the test run, since they read the server at that commit.
- `check` (at the server's `HEAD`) prints the report whether or not the server
  is in step. In RUN-ALL and the nightly that server is server main, so every
  SDK suite run says whether server main has moved past the pin. The suite
  never fails on the report, because the route tests read only the pin.

## The connect spec pin

The SDK's js API client (`js/src/generated/openapi.ts` and `client.ts`) is
generated from pinned copies of the two files of the API's spec: connect's
`api/bringyour.yml` and, for Sidecar's routes, sidecar's `api/sidecar.yml`. It
is never generated from a checkout beside it. A merge in connect or sidecar
alone does not change the client or the verdict of the checks on it. The pin moves only in an SDK commit (owner
decision, 2026-12-21).

- `js/connect-spec-pin/bringyour.yml` and `sidecar.yml` are the pin: connect's
  spec at one connect commit and sidecar's at one sidecar commit, byte for
  byte. `js/connect-spec-pin/pin.txt` holds the two commits.
  `tools/connectspecpin` writes all three; do not edit any by hand.
- Of `sidecar.yml` the client takes only the operations marked
  `x-js-client: true`. A sidecar calls the others with its own credentials,
  some at hosts of their own.
- `make generate_openapi` and `make check_openapi` in `js/` (and so
  `check_generated` in `test.sh`) read the copies, as do the js tests
  `openapi_drift`, `openapi_public_api` and `generated_freshness`. Each file
  `gen_openapi.go` writes records the sha256 of the two specs, one after the
  other, so a pin moved or edited without generating again fails
  `check_openapi`.
- The Go wire tests `TestOpenVpnWireMatchesTheConnectSpec` and
  `TestResidentialLockWireMatchesTheConnectSpec` read connect's copy too. A field or
  value connect's spec gains without the SDK fails them when the pin moves,
  not when connect merges.

To move the pin, run these from the SDK repo. The connect and sidecar
repositories must be at `../connect` and `../sidecar` and hold the commits: the
tool reads them with `git show`, never from a working tree, and never fetches.
`-connect <dir>` and `-sidecar <dir>` name other repositories. The two specs are
one API in two files, so take commits that belong together: the tool refuses two
that share a path.

```sh
go run ./tools/connectspecpin check origin/main origin/main   # what changed since the pin
go run ./tools/connectspecpin update <connect commit on main> <sidecar commit on main>
make -C js generate_openapi check_openapi
```

Commit the pin and the generated client together. To review a pin change, run
`go run ./tools/connectspecpin verify`: it reads each spec again at the pin's
own commit and exits 1 if a copy differs by a byte.

`check` reports drift, with the exit codes of `tools/serverroutepin check`:
- 0 when both specs at the refs (`HEAD` by default) are the pinned copies;
- 1 when one differs;
- 2 when it cannot tell, for example when the repository lacks the commit.

As with the route tool, these are the built tool's codes; through `go run` any
failure exits 1. It lists the operations (`METHOD path`, marked when
`x-internal` leaves them out of the client), the component schemas and the
other parts of each spec that were added (`+`), removed (`-`) or changed (`~`)
since the pin.

Right after the route pin, `test.sh` does the same for this pin against the
connect and the sidecar beside the SDK (`../connect`, `../sidecar`). `verify`
fails the suite when a copy is not its repository's spec at the pin's commit,
byte for byte, and goes on when it cannot tell. `check` reports whether either,
at its `HEAD`, has moved past the pin; the suite never fails on it, because the js client and its checks read
only the pin.

## The localizations LOCALES pin

This pin is not about credentials. It sits here with the SDK's other pins
because it works the same way. The connection region order table
(`connection_region_order_table.go`) holds an order for every language the
apps ship: the LOCALES of the localizations store (`gen/store.mjs`). The SDK
reads those languages from one pinned list, never from a localizations
checkout beside it. A localizations merge alone does not change the table or
the verdict of its test. The pin moves only in an SDK commit (owner decision,
2026-12-21).

- `testdata/localizations-locales-pin.txt` is the pin. It holds the
  localizations commit, then the store's LOCALES at that commit, in its order,
  one a line. `tools/localespin` writes it; do not edit it by hand.
- `tools/regionorder` generates the table from the pin (`-locales`, through
  the `go:generate` in `connection_region_order.go`).
- `TestConnectionRegionOrderTableCoversEveryShippedLanguage` requires the
  table to order every language of the pin.

To move the pin, run these from the SDK repo. The localizations repository
must be at `../localizations` and hold the commit: the tool reads it with
`git show`, never from its working tree, and never fetches.
`-localizations <dir>` names another localizations repository.

```sh
go run ./tools/localespin check origin/main   # what changed since the pin
go run ./tools/localespin update <localizations commit on main>
go generate ./...
go test -run '^TestConnectionRegionOrder' .
```

Commit the pin and the generated table together. `go run ./tools/localespin
verify` exits 1 if the pin is not the LOCALES of its own commit.

`check` exits 0, 1 or 2 like the other pins' tools. It lists the languages
added (`+`) and removed (`-`) from the pin to localizations, or the new order
when only the order changed. The order matters: a base language the store
ships only with a region takes the order of its first such locale.

`test.sh` runs `verify` and `check` against the localizations beside the SDK
(`../localizations`) right after the connect spec pin. `verify` fails the
suite on exit 1 and goes on when it cannot tell; `check` only reports.

## Deleting an account or a Team

`Api.NetworkDelete` and the web host's `networkDelete()` always target the signed-in person's account. An active Team member can close their own account. The Team survives. Show a `last_team_owner` refusal with the affected Team name and help assigning another Owner. Show the message of a `last_team_idp_owner` refusal alone: other Owners exist, and none of them has signed in through the IdP that the Team requires. Keep the account signed in on refusal. The self-account warning controller shows a general subscription caution on a Team sign-in and never offers that Team's billing portal.

Expose `Api.TeamDelete` and the web host's `teamDelete` only in a separate Team confirmation for an Owner. Pass the Team ID, exact name and member ID captured for that confirmation. Cancel the prompt on any identity, network or membership change. After success refresh the surviving networks. A refusal of one operation must never trigger the other.

Keep the payout key backup warning. Before submitting a self-account deletion and before acting on its answer, verify `AccountDeletionViewController.Current()` and the same captured identity. A committed personal deletion may return `deleted_network_id` (`NetworkDeleteResult.DeletedNetworkId`). Only that exact matching personal network can identify a key for cleanup. A Team sign-in can outlive a conversion. Never infer which key to remove from the active network. A legacy empty success allows sign-out and supplies no key identity. A lost response, refusal or changed sign-in authorizes no cleanup.

Both operations require the network sign-in. They reject a stale login and use a distinct idempotency key for each invocation. Automatic transport retries share the key. A completed deletion retires the sign-in and can prevent the service from replaying the answer. Check account state after a lost result before soliciting fresh confirmation.

## Existing app admin credential selection

**Nothing is required.** None of the App admin call sites in AUTHZ1 §7 builds
its own request. They all call SDK `Api` methods or SDK view controllers, so
the fix ships with the SDK when the apps rebuild against it. Checked:

- apple: `UrApiService.swift`, `UsdcWalletsClient.swift`,
  `StripeBillingClient.swift`, `PointsLeaderboardStore.swift`,
  `NetworkUserViewModel.swift`, `AccountPreferencesViewModel.swift`
- android: `SettingsViewModel.kt`, `SdkLegacyWalletSource.kt`,
  `NetworkPeersViewModel.kt`, `LeaderboardViewModel.kt`,
  `PointsLeaderboardViewModel.kt`, `BlockedRegionsViewModel.kt`,
  `EarningsViewModel.kt`, `UpdateReferralNetworkBottomSheetViewModel.kt`,
  `ProfileViewModel.kt`, `BalanceCodesViewModel.kt`, `AccountViewModel.kt`

The apps' only raw HTTP requests are unauthenticated: android
`MainApplication.kt:749` probes `/status`, and apple only loads web views.

**The fix depends on what the apps already do. Keep it:**

- Save the sign-in token in LocalState, then set it on the `Api` before
  starting the device:
  - apple: `DeviceManager.swift:1790` (`localState.setByJwt(jwt)`) and
    `:1802` (`api.setByJwt(jwt)`)
  - android: `MainApplication.kt:2112-2114`
- After a relaunch, the device adopts that LocalState token. Android already
  refuses to start without a valid `by_jwt` (`MainApplication.kt:1347`).
- Clear it at sign-out:
  - apple: `api?.setByJwt(nil)` at `DeviceManager.swift:990`, `:1879`,
    `:1934`
  - android: `api?.byJwt = null` at `MainApplication.kt:2244`
- Never call `api.setByJwt(clientJwt)`. That replaces the session and drops
  the network credential. Neither app does it.

**Optional, one line each.** An install whose LocalState has lost `by_jwt`,
or whose network token the server rejected on renewal, now gets
`ErrNetworkCredentialRequired` on account screens, where it used to send the
client token. Ask the user to sign in again when `api.hasNetworkCredential()`
is false:

- apple: in `UrApiService.requireApi()`, or before presenting account settings
- android: in `SettingsViewModel`, before account actions

**Embed apps** hold only a client token. Their admin calls fail locally and
nothing is sent. The customer backend administers with the root token or an
API key.

**JS.** The generated TS client (`createURNetworkApiClient`) sends whatever
token its caller configures. ur.io and the web manager configure the root
token. The wasm account host and the device remotes receive the network token
from ur.io, so they are unchanged. A caller that keeps a network token renews
it itself with the generated `authNetworkRefresh()`
(`POST /auth/network-refresh`); `authRefreshToken()` refuses a network token.

## Transition: making the 27 App admin routes Network only

Today the server refuses the App admin routes for a client token of an Embed
network, including one that was ever Embed. The flip refuses them for every
client token. It can happen when all of these hold:

1. **The apps ship this SDK.** Apple and Android releases built against it
   send the network credential on every admin call.
2. **Old builds are gone.** Add a counter to the router gate for client
   tokens that App admin routes let through, by route and by app version.
   Flip when the counter stays near zero for two weeks. The other way to meet
   this is to raise the minimum app version (`upgrade_required` from
   `/network/auth-client`) to the first build with this SDK.
3. **The network token outlives 30 days.** Addressed by renewal: the server
   renews a network token at `POST /auth/network-refresh`, which a client
   token can never call, and the SDK renews the kept one between 40% and 50%
   of its lifetime (Renewal, above). What still holds:
   - Renewal runs only while the app runs. A token of an app that was not
     opened for 30 days expires. While `reject_expired` is off it renews on
     the next launch; once it is on, that user signs in again for the account
     screens.
   - A user whose token the server already rejected (a password reset, or an
     expiration it enforces) signs in again. The app can ask when
     `api.hasNetworkCredential()` is false.
   - Turn `reject_expired` on only once apps with this SDK are the installed
     base and the server's
     `urnetwork_auth_jwt_legacy_accepts_total{cause="expired",kind="network"}`
     stays near zero. `urnetwork_auth_network_refreshes_total` charts the
     renewals by outcome.

Order of the flip:

1. Move G5 and G6 first: `/auth/code-create`, `/auth/add-auth`, both
   seedphrase routes, `/auth/network-delete` and `/auth/remove-auth`.
   **Done 2026-12-12**, ahead of the counter: a security report showed that
   one device's token of an ordinary network could delete the account, and
   through these routes sign in as the network. An app build from before this
   SDK (2026-10-09) gets the 403 on these six; it updates, or uses ur.io.
2. Then move the rest.

For each route, change `routeAccessAppAdmin` to `routeAccessNetwork` in
`route_authz.go`. Then change the class in `apiAdminRouteAccess`, and move the
server route pin to the server commit with the change. The SDK's behavior
does not change, because it already sends the network credential for both
classes. `TestApiAdminRoutesMatchTheServer` keeps the SDK's table equal to
the pinned server's.

After the flip, an old build gets the server's 403 on its account screens.
Connecting and providing are unaffected.
