# The memory of Apple's AutoFill extension

The system starts the extension above another app's form and ends it where it takes too much. Apple names no number. So the
extension doesn't link the sdk: `URnetworkFillSdk.xcframework` is bound from `fillkit` alone, which brings along the standard
library, `sidecar/fill`, and x/net's `idna` and `publicsuffix` (`fillkit/imports_test.go`, and check's layering row in sidecar).

Measured on 2026-12-27 with Go 1.27.5, on linux/amd64, in a process of its own (`TestTheMemoryOfTheLargestCopy`): what Go has
from the system, less what it gave back, sampled every 5 ms from the start to the filled login.

| Logins in the copy | Copy | Most at once | Until the list shows, after the unlock |
| --- | ---: | ---: | ---: |
| 100 | 0.04 MiB | 4.8 MiB | 2 ms |
| 20,000, the most a copy holds | 7.3 MiB | 17.1 MiB | 227 ms |

`fillkit` sets Go's own limit to 40 MiB. The linked part of the executable is 3.7 MiB (a stripped program with it is
5,091,490 bytes, an empty one 1,178,738). A sixth of that is `net/http`, which `publicsuffix` names for one interface; a copy of
its table would save 0.6 MiB and have to be kept up to date by hand.

`check_apple_size.sh --fill-sdk` holds the bound archive to 16 MiB. The archive and the footprint on a device
(`phys_footprint` in Xcode's memory gauge while the list of a large vault shows) are the Mac builder's to measure:
the first builds write them here.
