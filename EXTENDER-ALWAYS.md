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

## Where it persists

- In the device: the preference catalog entry `always-use-extenders`, the file
  `.always_use_extenders` (a JSON boolean) in the local state directory.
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

1. One toggle row: "Always use extenders". Its value is
   `device.getAlwaysUseExtenders()` when the section appears, then
   `ExtenderStatus.AlwaysUseExtenders` from each extender status update. A tap
   calls `device.setAlwaysUseExtenders(on)`.
2. A short help line under the toggle, muted style: "Connect only through
   extenders, never directly."
3. While `ExtenderStatus.NoExtenderReachable` is true, a status line in the
   section: "No extender reachable" (the warning color the panel uses for a
   disconnected gossip state). Nothing extra while it is false.
4. Show the extender section, toggle included, whenever
   `ExtenderStatus.AlwaysUseExtenders` is true, even with no extender known
   (today the panel hides when nothing is present). Otherwise the user could
   not see why nothing connects, or turn the setting off.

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
- The device builds with the setting off and its `Load` applies the saved
  value, as for every catalog preference; so a sign-out's next device never
  inherits it.
- Off: exactly today's strategy.
- Extender choice everywhere uses the path weight toward the operator's
  platform location (EXTENDER.md E8): weight = d(client, platform) /
  (d(client, extender) + d(extender, platform)), the inverse of the detour
  ratio, as a weight in the weighted random selection, never as a filter.

## Owner questions (recommendations)

1. No extender reachable: keep trying and show the state, never fall back to
   direct (recommended), or fall back after some time?
2. Providing: a device that provides keeps its provider transports and its
   extender role direct, since the platform must see the provider's own
   address. Recommended: yes, the setting covers this device's own connection
   to the network, not providing.
3. The app process's own api calls on ios, macos, windows and linux (account
   screens) run in the app process, which keeps its own strategy. Recommended:
   a follow-up that applies the same rule there once each app process is known
   to feed its own extender directory; on android the app and the device share
   one process, so it applies there already.
