# URnetwork SDK for Kotlin

Install:

```text
Gradle: implementation("io.ur:urnetwork:<version>")
```

`io.ur:urnetwork` has two builds. Gradle gives Android apps the Android library
(package `com.bringyour.sdk`) and JVM projects the desktop library (package
`io.ur.sdk`). Their classes differ, so code written for one doesn't compile with
the other. If an Android project doesn't find `com.bringyour.sdk`, ask for the
Android library directly: `io.ur:urnetwork:<version>@aar`.

Build a local package with `make -C sdk/kotlin` and verify it with
`make -C sdk/kotlin check-package`. Native desktop builds reuse the CGo module;
set `SDK_NATIVE_MANIFEST` to package an already built platform matrix.

The native package exposes the complete generated raw C ABI plus owned Device
and Conn wrappers where applicable. Devices must be initialized using the SDK
authentication and connection setup before dialing. Close Devices and connections;
raw callback users must retain callbacks until their subscriptions are removed.

See [the package plan](https://github.com/urnetwork/sdk/blob/main/PACKAGEMANAGERS.md), [socket design](https://github.com/urnetwork/sdk/blob/main/SOCKET.md), and
[language examples](https://github.com/urnetwork/examples/tree/main/kotlin).
