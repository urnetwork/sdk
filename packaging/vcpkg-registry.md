# URnetwork's vcpkg registry

This registry has the URnetwork SDK for C and C++ as the vcpkg package `urnetwork`.

## Install

In your project's `vcpkg-configuration.json`, add this entry to `registries`. If the project doesn't have that file yet, `vcpkg new --application` creates it.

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

The package installs ready-built libraries from the [SDK's releases](https://github.com/urnetwork/sdk/releases) for macOS, Linux and Windows on x64 and arm64. vcpkg checks each download's SHA-512.

See the examples for [C](https://github.com/urnetwork/examples/tree/main/c) and [C++](https://github.com/urnetwork/examples/tree/main/cpp).
