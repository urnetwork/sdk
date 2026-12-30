# URnetwork's vcpkg registry

This registry has the URnetwork SDK for C and C++ as the vcpkg package `urnetwork`.

## Install

Open your project's `vcpkg-configuration.json`, or create it with `vcpkg new --application`. Add this entry to its `registries` list. A new file doesn't have that list yet, so add it too: `"registries": [ … ]`.

```json
{
  "kind": "git",
  "repository": "https://github.com/urnetwork/vcpkg-registry",
  "baseline": "0000000000000000000000000000000000000000",
  "packages": ["urnetwork"]
}
```

The baseline is the commit of this repository that has version 0.0.1-dev.0.

Then install the package:

```sh
vcpkg add port urnetwork && vcpkg install
```

## Use

```cmake
find_package(urnetwork CONFIG REQUIRED)
target_link_libraries(my_c_app PRIVATE urnetwork::sdk)
target_link_libraries(my_cpp_app PRIVATE urnetwork::sdk-cpp)
```

The package installs ready-built libraries from the [SDK's releases](https://github.com/urnetwork/sdk/releases) for macOS, Linux and Windows on x64 and arm64. They support macOS 13.5 and later, Linux with glibc 2.35 and later, and Windows 10 and later. vcpkg checks each download's SHA-512.

See the examples for [C](https://github.com/urnetwork/examples/tree/main/c) and [C++](https://github.com/urnetwork/examples/tree/main/cpp).
