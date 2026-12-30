# The macOS app's provider

Owner decision, 2026-11-28, on apple#174 ("Build it for macOS"): macOS runs the
provider in the app while the VPN is off, opens at login, and hands the provider
to and from the packet tunnel extension when the VPN connects or disconnects.
There is still one client per install. iOS is unchanged, since its extension is
its only background runtime.

Before this, Apple kept the tunnel up whenever providing was on
(`VPNDesiredState.shouldRun` counted provide), because the extension's
`DeviceLocal` was the only provider. Android keeps one `DeviceLocal` in the app
process. Windows runs a provider-only device in its service while there is no
tunnel session (`ProvideLifecycle.h`). macOS now does what Windows does, in the
app process, with a handoff between two processes.

The code: `client_lease.go`, `client_identity.go`, `app_provider.go` and
`app_provider_host.go`.

## Processes

- **The app** keeps its `DeviceRemote`, which drives the screens, as before. It
  also keeps an `AppProvider`, which runs a provider-only `DeviceLocal` while the
  VPN is off.
- **The tunnel** is the packet tunnel extension: an app extension in the App
  Store build, a system extension (root) in the direct build. It runs its
  `DeviceLocal` while the VPN is on, as before.

The app's device is a separate client host, like the extension. It imports the
app's network space into a directory of its own, so it never takes the API or
local state of the app's `DeviceRemote`: each of those has a single
`deviceAuthOwner`, so two devices cannot share them. It serves the device rpc on the extension's loopback address with the
extension's certificates, so the app's `DeviceRemote` reaches whichever device
runs the client. When the device behind it changes, the remote resyncs
(`DeviceConfigurationChanged`) and the screens do not change.

The app's device only provides. It has no tunnel and never restores a
destination. Each start clears the stored destination before `Load`, as the
extension does for an explicit disconnect. A destination the remote pushed in
the moment before the tunnel took the client is therefore not replayed. It runs
at the extension's macOS memory tier: a 128 MiB device target in a 384 MiB
process budget, or 256 MiB in 768 MiB above 7 GiB. It pauses providing on the
extension's rules: the network path (Wi-Fi or wired, not expensive or
constrained, macOS 15+) and the power state.

## The state machine

The app's side (`appProviderView.next`, one action at a time):

| state | the app does | moves when |
|---|---|---|
| off | nothing | signed in, the mode provides while the VPN is off (`always`, `network`, `auto`), the app does not want the tunnel, and the VPN status is `disconnected` or `invalid` → waiting |
| waiting | tries the lease every `AcquireRetryInterval` | lease taken → starting; any input above stops holding → off |
| starting | builds the device under the hold | built → running; build failed → hold released, waiting after `RestartBackoff` |
| running | provides; applies provide paused and rpc live | the tunnel asks, the app wants the tunnel, the VPN status leaves off, the mode stops providing, a sign-out, or another client → stopping |
| stopping | closes the device and waits for the close to complete | closed → the hold ends with the close, then off or waiting |

The four phases of a handoff:

1. **VPN off, provider in the app.** The app holds the lease and runs its device.
2. **VPN connecting, handoff to the tunnel.** Either the app's VPN manager wants
   the tunnel (`SetTunnelWanted`) or the status reads `connecting`. Or the system
   starts the tunnel on its own (on demand, System Settings, a crash restart), and
   the tunnel asks for the lease. The app closes its device and releases the lease
   only once the close has completed. The tunnel builds its device only after it
   holds the lease.
3. **VPN on, provider in the tunnel.** The tunnel holds the lease and refuses
   every request.
4. **VPN off, handoff back.** `stopTunnel` closes the tunnel's device, and the
   tunnel's hold ends when that close completes. Then the status reads
   `disconnected`, and the app takes the lease once it is free.

After the tunnel has taken the client on request, a VPN status the app read
before the request does not bring the client back, for `ReleaseHoldoff`. A
status that changes after the request ends the holdoff at once.

## One client per install: the client lease

The lease is a loopback listener on `127.0.0.1:port`. Holding the lease means
having bound that port. The port, in 12200–12999, and a 32-byte key are drawn
from the instance id by SHA-256. The app and the tunnel both hold the instance
id, so they agree on the port and key without shared storage. This works across
the sandbox and across the system extension's root boundary.

- **Exclusion.** Both sides bind the exact address, and a second exact bind
  fails. The kernel releases the port when its process dies.
- **Holds.** A device is built only under a `ClientLeaseHold`. The hold is
  bound to that device and ends only when the device's close has completed
  (`lifecycleDone`). A hold that no device was built under is ended with
  `End` (not `Release`: gomobile would give Objective-C a `release` selector).
  The port is let go when the last hold ends, and the listener closes before
  the lease reads as not held. A device that replaces another in the same
  process takes its hold before the old one ends, so the port is never free in
  between. Finding the lease and counting the new hold are one step under the
  lease's lock.
- **Release request.** A requester that finds the port held connects to it. The
  holder sends a nonce. The requester sends its role and an HMAC of the nonce
  and role. The holder answers "releasing" or "refused" under an HMAC of the
  nonce and the request. The app's holder tells its owner before it answers
  "releasing". It honors only the tunnel's role. The tunnel's holder refuses
  everyone. A request with the wrong key gets no answer. A holder serves at most
  `MaxConcurrentRequests` requests at a time.
- **The tunnel's wait.** `Acquire` binds, asks and retries for up to its
  timeout. Suppose this install's holder answered and still holds at the end.
  Then the tunnel fails its start rather than run a second client. Suppose
  instead that nothing ever answered under the key. Then the port is held
  outside the install, and no client of this install can be behind it. The
  tunnel starts, and keeps trying to bind in the background. Meanwhile the app
  does not start its device while the VPN status is not off.

## Who owns what

- **The session** is the client credential, the instance id and the network
  space. The app's own local state owns it, as before. The tunnel gets it in its
  profile (`providerConfiguration`). The App Store build also keeps the shared
  keychain copy. The app's device gets it from `AppProvider.SetIdentity`. A
  credential refreshed by either device reaches the app through the
  `DeviceRemote`, as before. A refresh of the same client never restarts the
  app's device. Each start picks the newer credential
  (`SelectClientJwtForInstance`).
- **The client identity** is everything the client presents and peers pin: the
  client key seed, the provide TLS certificate and key, the extender key, the
  per-network extender keys, and the lag.dev measurement key
  (`clientIdentityDocument`). It is owned by the app's provider storage. The
  app hands it to the tunnel in the profile (`client_identity`), and the tunnel
  imports it before it builds its device (`ImportClientIdentityJson`). An
  identity of another network is refused. Once per tunnel session, the app asks
  the running tunnel for its identity (`ExportClientIdentityJson`, by provider
  message) and adopts it before its next start. An install whose tunnel made its
  keys before this change therefore keeps them, and identities that drift
  converge.
- **Settings** reach whichever device runs through the device rpc, as before.
  Each device's own storage persists them (autosave).
- **Provide secret keys** stay in the app's local state, and the `DeviceRemote`
  loads them into whichever device runs, as before.

## Crashes and failures

- **App crash.** The port frees with the process. The tunnel can start. At
  relaunch the app takes the lease back if the VPN is off.
- **Tunnel crash.** The port frees with the process. The app takes the lease
  when the status reads off. If the system restarts the tunnel on demand, the
  tunnel asks and the app gives it back.
- **A device that will not close.** The lease stays held, and is never let go
  under a client still running. The process exit is the backstop.
  `AppProvider.Close` waits `CloseTimeout` and then leaves the hold bound to
  the close.
- **Build failure, or a device that closes on its own.** The hold ends with it.
  The app retries after `RestartBackoff`, doubling up to `RestartBackoffMax`.
- **Races.** A request during the build stops the device as soon as it exists.
  A request that arrives as the last hold ends does nothing.

## The login item

`AppProviderShouldRegisterLoginItem`: the app registers itself to open at login
(`SMAppService.mainApp`, macOS 13+) when the user provides from this Mac, the
item is not on, and the app has not registered it before. A login item the user
turned off stays off. Providing is opt-in (a new install's mode is `never`), so
the item appears only after the user chose to provide.

## Platform glue (apple)

- `AppProviderHost` (macOS only; only the main app's `DeviceManager` owns one,
  not the intents or previews) reports to its `AppProvider`: the identity, the
  rpc session (prepared at launch, so the remote reaches the app's device
  before the first connect), the mode, the VPN status of every profile, the VPN
  manager's wanted tunnel, and the provide pause. While the app provides, it
  holds a `userInitiatedAllowingIdleSystemSleep` activity, so App Nap and
  automatic termination do not stop the provider. The system still sleeps when
  idle.
- The VPN status comes from the app's own profiles only (`TunnelStatusObserver`):
  it observes the connections of the profiles it loaded, never every connection
  object in the process, and loads the profiles at start and on a configuration
  change, one load at a time with at most one more queued. A status change is
  read from those connections without a load. Until 2026.12.3 the host observed
  every connection and loaded every profile on each notification; a load's new
  connection objects post their status, so each load started the next, and the
  app ran out of mach ports.
- The identity request, and the provide power mode message of the iOS and macOS
  apps, go to a tunnel once per connect: `TunnelConnectOnce` decides, keyed by
  the session's connect time (`NEVPNConnection.connectedDate`), so the repeated
  status reports of one connect act once.
- On macOS the tunnel no longer runs for provide alone:
  `shouldRun = connect || kill switch`.
- The profile carries `client_identity`. The tunnel answers the
  `client-identity` provider message. Before the VPN manager stops a running
  tunnel, the app asks for its identity if it keeps none yet, waiting at most
  3 s.
- The tunnel acquires the lease before it builds its device (at most 20 s),
  binds the hold to that device, and ends an unbound hold when its start ends.
  A stop during the wait builds nothing. iOS takes no lease.

## Tests

The tests use real loopback leases and fakes for the device and host, ordered by
barriers rather than timing.

- `client_lease_test.go`: exclusion; the lease outliving the device's close;
  the last hold; the app releasing to the tunnel; tunnel refusal; app refusal;
  a foreign holder with the background retry; another install's key; a forged
  answer; a crash; the request bound.
- `client_identity_test.go`: every part round trips; another network is refused
  with nothing written; errors never quote the document; malformed documents are
  rejected; absent parts are left alone; export from a running device; the next
  device presents an imported identity.
- `app_provider_test.go`: the decision table over every input. With the run loop:
  running while the VPN is off; the handoff to the tunnel only after the close;
  the handoff back; a tunnel crash; an app crash; a request during the build;
  the wanted tunnel; never; a sign-out closing before it wipes; another client
  under its own lease; a refreshed credential; restart; a build failure; a second
  app; adoption before the next start; a stale request; close keeping the lease
  under a closing device.
- `tunnel_connect_once_test.go`: one action per connect time over many
  reports, a reconnect acting once more, the same connect after a disconnected
  report from a new connection object, a connect without a time acting once per
  disconnect, other statuses changing nothing, and concurrent reports.
- `app_provider_host_test.go`, on a real `DeviceLocal`: a provider-only device
  (no tunnel, no destination); a saved destination dropped at the next start;
  the identity kept across starts; a handed over identity presented; a
  sign-out wiping the identity; the tunnel's reset rule for another instance
  or network.

## Open

- App Store review of the login item (guideline 2.4.5(iii), consent). The item is
  registered only after the user chose to provide, the toggle stays in Settings,
  and macOS shows its own notice. If review objects, ask once before the first
  registration.
- Memory: the app process carries the provider's device while the VPN is off,
  at the extension's tier. On macOS the app's Go soft limit rises from 64 MiB
  to the tier's budget, 384 or 768 MiB.
- macOS 13 and 14: the extension's path rule never provides before macOS 15,
  and the app keeps that rule, so the app's device runs paused there.
