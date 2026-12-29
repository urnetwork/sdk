# URnetwork SDK for Swift

The URnetwork SDK as a Swift package, for iOS 16, macOS 13.5 and later. In
Xcode, choose File › Add Package Dependencies and enter
`https://github.com/urnetwork/sdk-swift`. In a `Package.swift`, add the package
and its product:

```swift
.package(url: "https://github.com/urnetwork/sdk-swift", from: "0.0.1-dev.0")
.product(name: "URnetworkSdk", package: "sdk-swift")
```

```swift
import URnetworkSdk

print(Sdk.version())
```

SwiftPM downloads the framework from the URnetwork release that `Package.swift`
names and checks its SHA-256 sum. The iOS Simulator needs a Mac with Apple
silicon.

`openSocket` with nil TLS options opens plain TCP or UDP; with
`SdkSocketTLSOptions` it opens TLS or DTLS. These calls block, so make them on a
worker queue, and close the socket before its device.

An app that uses the XCFramework without SwiftPM must link `libresolv`.

See the [Swift socket example](https://github.com/urnetwork/examples/tree/main/swift/socket)
and the [socket design](https://github.com/urnetwork/sdk/blob/main/SOCKET.md).
