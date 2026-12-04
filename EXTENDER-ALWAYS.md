# Always use extenders: the sdk interface for the drawer toggle

Owner request, 2026-12-04: "In the app connect drawer, for the extender
section, there should be a setting to "always use extenders" for extenders,
where the client strategy will always use an extender. also all extender
selection should use weighting towards a linear path to the network operator
locations."

Branch `feat/extender-always-1204` in connect and sdk (from origin/main). The
sdk copy of this file is `EXTENDER-ALWAYS.md`. The logic is all in connect and
the sdk; an app only shows the toggle and the state below.

## The setting

- Name: always use extenders. Type: bool. On or off. Default: off.
- Go, on the `Device` interface (so on `DeviceLocal` and `DeviceRemote`):

  ```go
  SetAlwaysUseExtenders(alwaysUseExtenders bool)
  GetAlwaysUseExtenders() bool
  ```

- gomobile:
  - Swift: `device.setAlwaysUseExtenders(true)`, `device.getAlwaysUseExtenders()`
    (on `SdkDeviceRemote` / `SdkDeviceLocal` / the `SdkDeviceProtocol`).
  - Kotlin: `device.alwaysUseExtenders` (Java `getAlwaysUseExtenders()`) and
    `device.setAlwaysUseExtenders(true)`, wherever the app has `device.routeLocal`.
- C abi (`cgo/include/urnetwork_sdk.h`, generated):

  ```c
  bool urnet_device_get_always_use_extenders(uint64_t self);
  void urnet_device_set_always_use_extenders(uint64_t self, bool always_use_extenders);
  ```

- C++ (`urnetwork_sdk.hpp`, generated): `device->getAlwaysUseExtenders()` and
  `device->setAlwaysUseExtenders(bool always_use_extenders)` on `urnet::Device`,
  `urnet::DeviceLocal` and `urnet::DeviceRemote`, next to `getBlockerEnabled`.
  The csharp, java, python, ruby and rust raw bindings are regenerated from the
  header in the same commit.

The setter never blocks on the network: a `DeviceRemote` sends it over the rpc
when the device is up and queues it otherwise, as `SetBlockerEnabled` does.

### Before there is a device ("Always available", owner 2026-12-04)

The switch is shown even before any extender is found, and can be set before
the first Connect. With no device, set and read it on the signed-in account's
`LocalState`, as the apps already do for the ad blocker:

- Go: `LocalState.SetAlwaysUseExtenders(alwaysUseExtenders bool) error`,
  `LocalState.GetAlwaysUseExtenders() bool`.
- gomobile: Swift `try localState.setAlwaysUseExtenders(true)`,
  `localState.getAlwaysUseExtenders()`; Kotlin
  `localState.setAlwaysUseExtenders(true)` (throws), `localState.alwaysUseExtenders`.
- C abi:

  ```c
  bool urnet_local_state_get_always_use_extenders(uint64_t self);
  bool urnet_local_state_set_always_use_extenders(uint64_t self, bool always_use_extenders, char** out_error);
  ```

- C++: `localState->getAlwaysUseExtenders()`,
  `localState->setAlwaysUseExtenders(bool always_use_extenders)` (throws
  `urnet::Error`), on `urnet::LocalState`.

It is the same record the device saves. The device created next starts with
it on, before its `Load`; a `DeviceRemote` created next reads it with the
tunnel down and queues it for its device. Once a device exists, set it on the
device: a value set on the device later wins. The LocalState setter reaches a
device running in the same process (android), but not one in another process
(the ios and macos extension, the windows service, the linux daemon). A write
while signed out is dropped, and a sign-out removes it, so the next device
after a logout starts off.

The app's own api calls (account screens and the rest) follow the setting too,
on every app: the app process's space puts the account's saved value on its
strategy when it starts, and follows the LocalState setter, a sign-out and
whatever the app sets through its `DeviceRemote`. Nothing for the apps to do.

## Where it persists

- In the device: the preference catalog entry `always-use-extenders`, the file
  `.always_use_extenders` (a JSON boolean) in the signed-in account's local
  state directory, which `LocalState.SetAlwaysUseExtenders` writes too.
  `SetAlwaysUseExtenders` saves it (the hosts already turn on
  `DeviceLocal.SetAutoSave`), and `DeviceLocal.Load` applies it at the device's
  start. So it holds across app and device restarts, and it is enforced in the
  tunnel/device process: the rule works with the app closed.
- In the app: a `DeviceRemote` also saves the value it sets or learns in the
  app's own local state and replays it to every device it syncs with, as it
  does for the ad blocker (`device_remote_saved_settings.go`). This covers the
  windows service and the linux daemon, which build a new device per session
  and do not load preferences.
- No file means off. Sign out clears it with the other device settings.
- An app needs no `LocalState` call of its own for this setting.

## What the UI shows

In the connect drawer's extender section (android `ExtenderPanel`, and its
apple, windows and linux counterparts):

1. One toggle row: "Always use extenders", always shown. Its value is
   `device.getAlwaysUseExtenders()` when the section appears, then
   `ExtenderStatus.AlwaysUseExtenders` from each extender status update; with
   no device yet, `localState.getAlwaysUseExtenders()`. A tap calls
   `device.setAlwaysUseExtenders(on)`, or `localState.setAlwaysUseExtenders(on)`
   when there is no device yet.
2. A short help line under the toggle, muted style: "Connect only through
   extenders, never directly."
3. While `ExtenderStatus.NoExtenderReachable` is true, a status line in the
   section: "No extender reachable" (the warning color the panel uses for a
   disconnected gossip state). Nothing extra while it is false.
4. Show the toggle always, even before any extender is found and before the
   first Connect (owner, 2026-12-04, "Always available"); today the panel
   hides when nothing is present.

New `ExtenderStatus` fields (gomobile getters `getAlwaysUseExtenders()`,
`getNoExtenderReachable()`; in the C/C++ status json the keys
`AlwaysUseExtenders` and `NoExtenderReachable`):

- `AlwaysUseExtenders bool`: the setting in force in the device.
- `NoExtenderReachable bool`: the setting is on, no extender carries a live
  connection right now, and the device's last full attempt to reach the
  platform through extenders reached none (no usable extender, or every one
  failed). It clears at the first extender connection.

## When no extender is reachable

Chosen behaviour: the device keeps trying extenders and never falls back to a
direct connection, because the user asked never to go direct. Discovery keeps
running (dns bootstrap, embedded seeds, the feed), every request keeps
retrying extenders on its usual backoff, and the drawer shows "No extender
reachable" until one answers. Turning the setting off is how the user goes
direct again. (Owner question 1 below.)

## New strings (28 languages)

| key | English |
| --- | --- |
| `always_use_extenders` | Always use extenders |
| `always_use_extenders_help` | Connect only through extenders, never directly. |
| `no_extender_reachable` | No extender reachable |

## What the setting does (connect)

- On: the device's client strategy dials the platform only through extender
  dialers (api calls, the h1/websocket platform transports, the hello). The
  normal, resilient, VLESS and alt dialers are left out, the h3 carriers wait
  unless the strategy has an extender to carry them (a transport mode the user
  pinned to h3 or dns carries on h1 meanwhile), the extender hint is read
  through the extenders for the platform's location only, and live
  transports move to extender paths when the setting turns on.
- A device is built with the account's saved value, else off, and its `Load`
  applies the same record; a sign-out removes it, so the next device after a
  logout starts off.
- Off: exactly today's strategy.
- Extender choice everywhere uses the path weight toward the operator's
  platform location (EXTENDER.md E8): weight = d(client, platform) /
  (d(client, extender) + d(extender, platform)), the inverse of the detour
  ratio, as a weight in the weighted random selection, never as a filter.

## Decisions (2026-12-04)

1. No extender reachable: keep trying and show the state, never go direct.
2. A providing device keeps its provider transports and extender role direct,
   since the platform must see the provider's own address.
3. The app process's own api calls follow the setting on every app (done on
   this branch).
4. One operator location today; a second site waits.
5. VLESS is not used while the setting is on, and the path weight turns
   neutral once the client's location is older than 7 days.
