# Apple network-extension memory budget

Baseline: 2026-08-15, iPhone 16 Pro Max, iOS 26.6, signed Release build.

## Runtime

The packet tunnel samples Go runtime accounting and `phys_footprint` together
every five seconds. The same parseable `[memory]` line is sent to OSLog and the
extension diagnostic log.

| Gauge | Connected Release maximum (12 samples / 55 seconds) |
| --- | ---: |
| Go runtime total | 19.635 MiB |
| `phys_footprint` | 20.876 MiB |
| Go soft limit | 32 MiB |
| Per-`DeviceLocal` target | 20 MiB |

The provider load regression test separately measured 26.0–27.4 MiB across 12
fresh darwin/arm64 processes. Its hard ceiling is 27.75 MiB, leaving 256 KiB
below the 28 MiB product target.

Retrieve a device sample from the extension's data container and search it for
`[memory]`. The current log is under `Library/Caches/Logs/URnetworkVPN.INFO`.

## Compiled size

`check_apple_size.sh` enforces these byte-count ceilings:

| Artifact | Release baseline | Ceiling |
| --- | ---: | ---: |
| Full iOS arm64 SDK archive | 54.993 MiB (2026-08-18; 53.897 on 2026-08-15) | 96 MiB |
| Extension iOS arm64 SDK archive | 52.070 MiB (2026-08-18; 51.168 on 2026-08-15) | 92 MiB |
| Signed extension executable | 37.164 MiB (2026-08-18, unsigned Release; 36.598 signed on 2026-08-15) | 60 MiB |

The SDK archive ceilings were raised to 96/92 MiB on 2026-09-13 for the
extender-network additions. On 2026-09-14 the signed extension executable
ceiling was raised from 39 to 48 MiB as an explicitly reviewed release budget.
On 2026-10-08 it was raised to 50 MiB (52,428,800 bytes) by explicit operator
request after release `2026.10.8-1066912010` measured 50,437,408 bytes (48.101 MiB).
On 2026-11-10 the owner raised it to 54 MiB (56,623,104 bytes) for the sidecar
forwarding role the extension links (sidecar owner decision 215), which then
added at most 6 MiB of stripped executable; on 2026-11-16 that leg's budget rose
to 7.5 MiB (7,864,320 bytes, owner decision 491) with this ceiling unchanged.
The sidecar module's `make size` holds the leg; no signed extension with the
leg has been measured against this ceiling yet.
On 2026-12-16 the operator temporarily raised the signed extension ceiling
to 54 MiB (56,623,104 bytes). On 2026-12-17 the owner raised it to 60 MiB
(62,914,560 bytes) when the tunnel binding's sdk package was inlined again
(sdk 4b26ccbb, reverting the -l of 988ed01d): its arm64 object is 48.1 MB
inlined against 42.9 MB without. Executable size is mostly clean code pages,
which the extension's 50 MB jetsam limit does not count.
These compiled-artifact ceilings do not change the runtime-memory limits or
the FIPS build-metadata gate. The release builder uses this shared check.

2026-10-06 (Go 1.27.1): removed two unintended `runtime/pprof` roots from the
iOS binding. `WriteHeapProfileForDiag` follows `WriteHeapProfile`'s `!ios`
constraint; glog's iOS fatal fallback uses a complete `runtime.Stack` dump
instead of retaining every registered profiler through `pprof.Lookup`.
Android/native profile writers and the cross-platform memory-class counters
remain available. `TestMobileHeapProfileDependencies` guards all Apple binding
views, including gomobile's macOS slices with the `ios` tag.

Rebuilding release `2026.10.6-1065229510` with both fixes reduced the extension
SDK archive from 80,852,248 to 80,643,064 bytes and the signed extension from
50,448,992 to 50,284,368 bytes (47.955 MiB). The complete iOS archive, signature
verification, and existing size/FIPS gate passed with the unchanged
50,331,648-byte extension ceiling.

A later 2026-10-06 build with newer provider-state code reached 50,370,464
bytes. The license catalog was the only runtime importer of `gopkg.in/yaml.v3`;
parsing that generated static file retained the YAML parser and reflected
encoder methods. The license generator now also emits `license_data.json`,
which the SDK reads with its existing JSON decoder. The YAML catalog remains
reviewable, every license check enforces parity, and tests compare all fields,
verbatim texts, app filters and ordering. No public SDK API was removed.

With production SDK source through `7f596064`, both iOS frameworks rebuilt
and the complete signed archive passed: full SDK 85,431,152 bytes, extension
SDK 80,434,776 bytes, signed extension 50,058,320 bytes (47.739 MiB). This
removes 312,144 bytes from the failed extension and leaves 273,328 bytes below
the unchanged ceiling. The signature and FIPS checks also passed.

2026-11-02 (Go 1.27.3): turned on the linker's method pruning in the mobile
bindings. The signed extension had grown past the ceiling, and this took it from
52,827,232 to 47,738,704 bytes (45.527 MiB), with 4,690,096 bytes below it.

| Artifact (sdk `2ae5419a`, connect `1d39adab`, apple `81c486f7`) | Before | After |
| --- | ---: | ---: |
| Full iOS arm64 SDK archive | 91,776,784 | 84,756,160 |
| Extension iOS arm64 SDK archive | 85,890,912 | 78,977,376 |
| Extension executable, unsigned, from `xcodebuild archive` | 52,704,560 | 47,625,952 |
| Extension executable, signed | 52,827,232 | 47,738,704 |

The go.o in the extension archive went from 64,911 functions to 53,882, and from
18,484,388 to 16,536,532 bytes of text, 18,058,249 to 15,697,572 of pclntab, and
5,534,272 to 4,943,424 of type data. The bindings' API is unchanged. No code that
can run was removed: the linker drops a method only when nothing can reach it.

Go's linker drops an exported method that nothing can reach, until a reachable
function calls `reflect.Type.Method`, `reflect.Value.Method` or `MethodByName` with
a name it can't read. From then on it keeps every exported method of every type
that reaches an interface. The bindings had two such calls, each enough alone:

- `net/rpc.suitableMethods`, behind `rpc.Server.Register`. The device rpc now has
  its own client and server (`device_rpc_client.go`, `device_rpc_server.go`),
  derived from net/rpc and speaking its protocol, and serves the methods listed in
  `device_rpc_methods.go`. No mobile binding links net/rpc now, which also takes
  out html/template and text/template, needed only by net/rpc's debug page.
- `reflect.(*rtype).Methods` and `reflect.Value.Methods`, new in Go 1.26, whose
  closures make that call. The linker keeps a method of any type when something
  asks for a method of that name, and protobuf before v1.36.12 asked for one named
  `Methods` (`MethodByName("Methods")` in `internal/descfmt`). `build/go.mod`
  requires v1.36.12, which calls it through the interface. Only that module does:
  gomobile builds under it, and a higher requirement in the root module would force
  an update on every module that requires this one.

`check_apple_size.sh` fails an artifact that has lost pruning, since
`reflect.(*rtype).Methods` is in a binary's function table exactly when pruning is
off, and `TestMobileBindingsLinkNothingThatKeepsEveryMethod` holds the two causes
above without a build. To find a new cause: `gomobile bind -work -x` prints its
`go build` line and keeps its work directory. Run that line in
`$WORK/ios/src-arm64` with `-dumpdep` added to `-ldflags`, and read the lines marked
`<ReflectMethod>`. Most are generated wrappers of a marked method, and the root is
the one that a function, not a type, reaches first.

An `xcodebuild build` of the extension, as `apple/build.sh` runs, is not what ships:
it carries coverage instrumentation that `xcodebuild archive` doesn't (about 214 KB
at these sizes), and no signature (about 113 to 123 KB).

2026-08-18 bump (55 → 56 MiB, 52 → 53 MiB): intentional growth from the
transport settings work — the per-carrier packet stats breakdown, the
client/provider transport policy with its rpc plumbing and change listeners,
and the transport distribution view controller. The app-facing policy helpers
(`transport_settings_view.go`) are kept out of the `ios_extension` binding.

The `ios_extension` binding omits app-only view-controller implementations. It
removes 2.729 MiB from the arm64 SDK archive and about 1.3 MiB from the final
extension executable versus the former monolithic binding.

## The sidecar device role

2026-11-09 (Go 1.27.3, sdk on sidecar 2421b63): the keyless device role
(`device_sidecar.go`, sidecar §18.6) is in the extension, dark behind
`DeviceLocalSettings.EnableBridge`. It links sidecar's `device` and
`protocol/bridge` and nothing else of the sidecar module: not the root, not
`protocol`, and only `protocol/bridge`'s three descriptors
(`sidecar_ios_extension_test.go`, `TestSdkImportsTheSidecarModuleByRole`). Its
budget is 1 MiB of growth (sidecar D-SDK-20), which sidecar's `make size`
checks on its own probe.

| Measure | Without | With | Added |
| --- | ---: | ---: | ---: |
| sidecar `make size`, device's and protocol/bridge's whole surface, unstripped | 37,789,784 | 38,960,600 | 1,170,816 |
| ios/arm64 probe of `NewDeviceLocal` and the packet paths, unstripped | 48,710,896 | 49,799,440 | 1,088,544 |
| the same probe, `-ldflags=-s -w` | 43,902,088 | 44,854,168 | 952,080 |

`make size` fails its 1,048,576 B row, and the question
`sdk-m4-02-make-size-over` holds what restores a margin; the stripped growth, the
binary that ships, is 0.908 MiB. Of the unstripped probe's growth, device's own
symbols are 270 KB (the posture 93 KB, links 36 KB), protocol/bridge's 80 KB,
pclntab and runtime tables 366 KB, type data 142 KB and strings 87 KB. None of
it was measured on a device: memory with the role on waits for surrogates
(owner decision 100), and the tunnel builds no link until then.

## FIPS policy

The extension build sets `GOFIPS140=off`. The artifact gate rejects FIPS-enabled
Go build metadata, and the provider rejects a runtime `fips140=on` override.
Enabling FIPS requires a separately reviewed resident-memory budget because its
entropy implementation can physically back an additional 32 MiB scratch area.
