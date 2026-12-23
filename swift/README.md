# URnetwork SDK for Swift

Add `https://github.com/urnetwork/sdk-swift` in Xcode or a SwiftPM manifest, selecting a socket-capable release.

Swift uses the existing **gomobile XCFramework**, with `SdkDeviceLocal`, `SdkSocket` and `SdkSocketTLSOptions`. It does not use the desktop CGo/JNA ABI. `openSocket` with nil TLS options opens plain TCP/UDP; nonnil options select TLS/DTLS. Perform these blocking operations on a worker queue and close the Socket before its Device.

Build the Apple SDK first, then package its output:

```sh
make -C sdk/swift package check-package SDK_XCFRAMEWORK_ZIP=/path/to/URnetworkSdk.xcframework.zip
```

The Go helper generates an immutable-URL/checksum SwiftPM manifest and a Carthage JSON. SwiftPM includes the static runtime's `resolv` dependency. Direct XCFramework/Carthage consumers must link `libresolv`. The SDK baseline is iOS 16 and macOS 13.5; the URLSession proxy example uses macOS 14 APIs.

`make publish` skips without `SDK_SWIFT_GIT_TOKEN`. The pipeline waits for the exact public XCFramework asset before publishing.

See the [executable Swift socket example](https://github.com/urnetwork/examples/tree/main/swift/socket), [socket design](https://github.com/urnetwork/sdk/blob/main/SOCKET.md), and [package plan](https://github.com/urnetwork/sdk/blob/main/PACKAGEMANAGERS.md).
