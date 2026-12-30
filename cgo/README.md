# URnetwork SDK c abi

A c abi around the full sdk surface, embedded into native Windows and Linux
desktop apps as a single shared library. Targets Windows 10+ (amd64, arm64) and
Ubuntu 22.04+ (amd64, arm64; glibc >= 2.35).

Most of the abi is generated from the sdk surface — see `gen/gen.go` for the
mapping model and the curated classification lists, and `coverage_report.txt`
for exactly what is exported and what is skipped with the reason.

Two headers ship with the libraries:
- `include/urnetwork_sdk.h` — the raw c abi.
- `include/urnetwork_sdk.hpp` — a generated header-only c++17 wrapper
  (requires nlohmann/json): raii handle classes (`urnet::DeviceLocal`,
  `urnet::DeviceRemote`, ...; `urnet::Sub` closes on destruction), typed
  structs with json serialization for every data type, `std::function`
  callbacks, and `urnet::Error` exceptions. This is the intended api for the
  c++ apps; the c header is the stable abi underneath. Header-only, it costs
  every including file over a minute of g++ time. An app compiles the functions
  once instead: it defines `URNETWORK_SDK_DECLARATIONS` for all of its files,
  and adds one file that defines `URNETWORK_SDK_BODIES` and includes the header.

The exported
surface tracks what the macOS app uses (the gomobile surface), including the
device rpc control flow (`urnet_generate_device_rpc_key_material`,
`urnet_device_local_set_rpc_server`, `urnet_new_device_remote_with_defaults`).

## abi contract

See the header comment in `include/urnetwork_sdk.h`. In short:

- objects are opaque `uint64_t` handles; release every returned handle with
  `urnet_release`. Releasing does not close/stop the object — call the object's
  `*_close`/`*_stop` first where one exists.
- returned `char*` are owned by the caller; free with `urnet_free_string`.
- a callback that returns `char*` returns a copy made by `urnet_copy_string`,
  which the sdk frees with `urnet_free_string`. Never return a buffer from the
  host's own `malloc`: the host and the library may link different C runtimes.
- an answer that arrives and does not decode in the host may have taken effect:
  use the text of `urnet_unreadable_answer_error` as the call's error, as the
  c++ wrapper does, and the sdk's kind of it is "outcome_unknown".
- a `char*` result the header marks "error id" is `""` on success, else the
  id of the refusal, and `URNET_ERROR_ID_INTERNAL` (never NULL, which the c++
  wrapper would read as `""`) when the call could not run. The sdk marks such
  a function by naming its string result `errorId`.
- structured data crosses as utf-8 json. Ids are uuid strings; times are unix
  epoch milliseconds (0 = none).
- callbacks fire on arbitrary threads and their arguments are only valid during
  the call; handles passed to callbacks are owned by the receiver.
- `urnet_live_handle_count` supports leak checks in app tests.

## building

The Makefile assumes a macOS build host with cross toolchains (`make init`):
mingw-w64 (windows/amd64), llvm-mingw (windows/arm64), and zig (linux, pinning
the ubuntu 22.04 glibc floor). `make` produces:

- `build/windows/{amd64,arm64}/URnetworkSdk.dll` + header + `urnetwork_sdk.def`,
  zipped as `build/URnetworkSdkWindows.zip`
- `build/linux/{amd64,arm64}/libURnetworkSdk.so` + header, zipped as
  `build/URnetworkSdkLinux.zip`

`make -C ../build build_windows` / `build_linux` delegate here, like `build_js`.

`make vet_linux` runs `go vet` for linux, amd64 and arm64, by the same zig
compilers. A plain `GOOS=linux go vet` turns cgo off, and then no file of this
package is left to check.

To consume from MSVC, generate an import library from the def file:
`lib /def:urnetwork_sdk.def /machine:x64 /out:URnetworkSdk.lib` (or link the
dll directly with lld). On linux, link with `-lURnetworkSdk`.

## the def

`include/urnetwork_sdk.def` names every hand-written export that ships, and
`gen.TestTheDefNamesEveryHandWrittenExportThatShips` is what keeps it that way —
it used to name 0 of the messaging surface while a test logged the gap and
passed. Nothing at runtime reads the def; it builds MSVC import libraries.

The messaging abi (`urnet_message_*` and `include/urnetwork_message.h`) is not
part of this library. It moved to github.com/urnetwork/message with the rest of
messaging, and that repository builds its own native composition.

## testing

`make smoke` builds a host (macOS) library and runs `smoke/smoke.cpp` against
it: strings, ids, buffer-out, json, handle lifecycle, and async callbacks.

`go test ./... ` in this module holds the rest, including `-race` over the
handle registry.

## regenerating

After changing the sdk surface, run `make generate` and commit the regenerated
files. Review the `coverage_report.txt` diff to confirm surface changes are
intentional. The generator fails on c name collisions and warns on data types
with empty json shapes (usually a type that should be classified behavioral),
which `go test ./gen` fails on.

The Python, Java, C#, Rust and Ruby packages bind `include/urnetwork_sdk.h`
through `../packaging/generate.go`. When the header changes, also run
`go -C ../packaging run . generate` and commit those five files. `go test ./gen`
fails until both the header and the bindings are current.

`manualExports()` publishes the hand-written `//export`s into the `.def`. It
skips files the default build excludes (`inDefaultBuild`) — a `.def` naming a
symbol the dll lacks is a link error at the consumer — and its scan pattern
tolerates CRLF, which every Windows clone of this repo has and which used to
make it find nothing at all.
## testing

`make smoke` builds a host (macOS) library and runs `smoke/smoke.cpp` against
it: strings, ids, buffer-out, json, handle lifecycle, and async callbacks.

`make smoke_memory_usage_json` checks the shipped C++ memory snapshot's JSON
round-trip and legacy defaults without linking the SDK library. It also runs
as part of `make smoke_hpp`.
