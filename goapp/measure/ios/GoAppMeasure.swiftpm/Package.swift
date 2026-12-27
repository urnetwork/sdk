// swift-tools-version: 5.9
//
// Measures the web engine that builds and runs Go apps on an iPhone (sidecar DESIGN-COMPUTE.md section 58). See
// ../../prepare.mjs, which copies the URnetwork app's own file and the programs into App.
import AppleProductTypes
import PackageDescription

let package = Package(
    name: "GoAppMeasure",
    platforms: [.iOS("16.0")],
    products: [
        .iOSApplication(
            name: "GoAppMeasure",
            targets: ["App"],
            displayVersion: "1.0",
            bundleVersion: "1",
            supportedDeviceFamilies: [.phone, .pad],
            supportedInterfaceOrientations: [.portrait]
        )
    ],
    targets: [
        .executableTarget(name: "App", dependencies: ["URnetworkSdk"], path: "App", resources: [.copy("assets")]),
        .target(name: "URnetworkSdk", path: "Sdk"),
    ]
)
