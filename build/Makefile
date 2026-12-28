
# Mobile release libraries disable Go heap-profile sampling before runtime
# initialization. Set MOBILE_MEMORY_PROFILE_RATE to a positive rate only for a
# private diagnostic artifact. Preserve any compatibility defaults selected by
# the module's Go version when adding the mobile-specific setting.
MOBILE_MEMORY_PROFILE_RATE ?= 0
# Every mobile library (Android, the iOS app and the iOS packet tunnel
# extension) starts each goroutine at the minimum stack, adaptivestackstart=0
# (owner 2026-12-17). Go's default sizes a new goroutine's first stack from the
# average it has seen, up to 32 KiB, and the extension, killed by iOS at 50 MB,
# starts a few hundred goroutines in the second after its tunnel starts (about
# 19 KiB of stack each on the owner's phone). A goroutine that needs more grows
# its stack by copying. A Go runtime reads the setting only at its own start,
# and an app process is forked from zygote with no launch environment of its
# own, so a link-time default is the only way to set it.
MOBILE_RUNTIME_STACK_START := adaptivestackstart=0
# The Android app's build still passes adaptivestackstart=0 for its debug
# ios-memory-audit-v5 profile (empty for the others); every library links it
# now, so the extra adds nothing. Any other value stops the build.
MOBILE_RUNTIME_GODEBUG_EXTRA ?=
ifneq ($(filter-out adaptivestackstart=0,$(MOBILE_RUNTIME_GODEBUG_EXTRA)),)
$(error MOBILE_RUNTIME_GODEBUG_EXTRA may only be adaptivestackstart=0, not "$(MOBILE_RUNTIME_GODEBUG_EXTRA)")
endif
MOBILE_RUNTIME_GODEBUG_COMMA := ,
MOBILE_RUNTIME_GODEBUG_SUFFIX := $(MOBILE_RUNTIME_GODEBUG_COMMA)$(MOBILE_RUNTIME_STACK_START)
MOBILE_RUNTIME_GODEBUG_COMMAND = mobile_default_godebug="$$(go list -f '{{.DefaultGODEBUG}}' .)" && \
	printf '%smemprofilerate=%s%s' "$${mobile_default_godebug:+$$mobile_default_godebug,}" "$(MOBILE_MEMORY_PROFILE_RATE)" "$(MOBILE_RUNTIME_GODEBUG_SUFFIX)"
MOBILE_RUNTIME_GODEBUG = $(shell $(MOBILE_RUNTIME_GODEBUG_COMMAND) || printf 'memprofilerate=%s%s' "$(MOBILE_MEMORY_PROFILE_RATE)" "$(MOBILE_RUNTIME_GODEBUG_SUFFIX)")
MOBILE_RUNTIME_LDFLAG = -X=runtime.godebugDefault=$(MOBILE_RUNTIME_GODEBUG)
SDK_BUILD_MAKEFILE := $(abspath $(lastword $(MAKEFILE_LIST)))
ANDROID_OUTPUT_GATE := $(dir $(SDK_BUILD_MAKEFILE))sdk-android-output-lock.sh
GOMOBILE_BIND_RETRY := $(dir $(SDK_BUILD_MAKEFILE))gomobile-bind-retry.sh
MOBILE_TOOL_ENV = PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin" GOEXPERIMENT=greenteagc

# The SDK binding checks read the release tags and package names from the recipe.
ANDROID_BIND_FLAGS = -javapkg com.bringyour \
	-trimpath -gcflags "-dwarf=false" \
	-ldflags "-w -X github.com/urnetwork/sdk.Version=$${WARP_VERSION} $(1) -compressdwarf=false -buildid= -checklinkname=0"

# Android SDK staging, publication, cleanup, and input initialization share a
# nonblocking kernel lock. Waiting would hide overlapping build ownership and
# let an acceptance attempt claim an artifact whose provenance is ambiguous.
# The hidden lock file is persistent metadata and is not matched by android*.

# build_windows is not in `all`: the shipped Windows SDK (amd64+arm64) builds
# inside the Windows VM (build/all/build-windows.sh), which provisions Go +
# llvm-mingw and copies URnetworkSdkWindows.zip back to ../cgo/build. The
# host-side target below stays for local dev (needs the ../cgo init toolchains;
# arm64 additionally needs llvm-mingw, which has no brew formula).
all: init clean build_android build_apple build_js build_linux

clean:
	@"$(ANDROID_OUTPUT_GATE)" sdk-clean -- \
		"$(MAKE)" --no-print-directory -f "$(SDK_BUILD_MAKEFILE)" _clean

.PHONY: _clean
_clean:
	@"$(ANDROID_OUTPUT_GATE)" --verify-held
	rm -rf android*
	rm -rf apple*
	rm -rf ios*

# to reduce binary file size:
# -s omit symbol table and debug info
# -w omit DWARF symbol table
# see https://go.dev/doc/gdb
# see https://github.com/xaionaro/documentation/blob/master/golang/reduce-binary-size.md
# the android library keeps its symbol table (-w without -s): the app's bundle carries it
# as the native debug symbols Play symbolizes native crashes with (the app's ndk
# debugSymbolLevel SYMBOL_TABLE), and the app's packaging strips it from the installed
# library with the ndk the app's ndkVersion names, so the download does not grow

build_android:
	@"$(ANDROID_OUTPUT_GATE)" sdk-build-android -- \
		"$(MAKE)" --no-print-directory -f "$(SDK_BUILD_MAKEFILE)" _build_android

# AN-6's Android bind check, opt in: check_android_bind.sh binds android/arm64 at API 24 with the
# release's flags and tags into a directory under ../temp that git ignores, then runs mobileexports'
# strict check on the generated Java. It downloads nothing: the module proxy is off, so a module the
# module cache lacks fails the check rather than being fetched, and GOSUMDB=off only stands beside
# that. The generated accessors an owner decision keeps are declared in
# check_android_bind_exceptions.txt, and the check reports each on every run. The tools come from
# where build_android finds them: PATH with MOBILE_TOOL_ENV's additions (go, gomobile, jar), and the
# NDK gomobile finds through ANDROID_NDK_HOME or ANDROID_HOME. Like the release, it reads the
# module's DefaultGODEBUG, here from the build module wherever make started.
.PHONY: check_android_bind
check_android_bind:
	@set -e; \
	cd "$(dir $(SDK_BUILD_MAKEFILE))"; \
	export $(MOBILE_TOOL_ENV); \
	export GOPROXY=off GONOPROXY=none GOSUMDB=off GOTOOLCHAIN=local GOENV=off GOWORK=off; \
	export GOFLAGS="$${GOFLAGS:+$$GOFLAGS }-mod=readonly"; \
	mobile_runtime_godebug="$$( $(MOBILE_RUNTIME_GODEBUG_COMMAND) )"; \
	"$(dir $(SDK_BUILD_MAKEFILE))check_android_bind.sh" \
		-androidapi 24 -tags sdk_mobile_bind \
		$(call ANDROID_BIND_FLAGS,-X=runtime.godebugDefault=$$mobile_runtime_godebug) \
		"github.com/urnetwork/sdk" \
		"github.com/urnetwork/sdk/hotspot"

.PHONY: _build_android
_build_android:
	@"$(ANDROID_OUTPUT_GATE)" --verify-held
	# *important* gradle does not handle symbolic links consistently
	# the build dir swap is non-atomic
	# note the recipe sets no GODEBUG: go 1.27 removed gotypesalias, and a go 1.27 program exits at startup
	# when the environment sets it to 0. gobind therefore sees type aliases, and x/mobile still mishandles an
	# alias as a const's type, a struct field's bool or numeric type or an interface method's type
	# (https://github.com/golang/go/issues/71827), so the mobile api spells the basic type in those places,
	# which the cmd/mobileexports tests enforce
	# note android/amd64 is needed for chromebook devices
	# FIXME edit the built aar to remove platform-specific comments, for reproducibility across platforms
	# validate that all types could be exported
	# note the device_rpc types (DeviceLocalRpc, DeviceRemote*, DeviceRpcDialer/Listener, their
	# Websocket* transports, and the *Rpc gob payload types) should not be included in gomobile
	# but due to limitations they are and should be ignored
	# Companion subprotocol RPC types are excluded by sdk_mobile_bind, and the peer
	# pin-store helper is unexported; neither may appear as an accepted omission
	# the same applies to the DeviceLocalSettings struct fields, the DeviceLocal security-policy
	# generator setters, and testing-only constructors whose unsupported field/param types gomobile skips
	# the Sim* simulation scaffolding is a Go-embedder surface excluded by sdk_mobile_bind.
	# CollapseHostNames is the go-side ([]string) variant
	# of CollapseHostNamesList — both are expected skips, not part of the mobile surface
	# the extender network's []string surface is the same case: the ExtenderHosts and
	# ExtenderRootPublicKeys package helpers and the NetworkSpaceValues fields they read are
	# the go-side variants of the StringList form the mobile ExtenderSettings carries
	# NetworkSpaceValues.ExtenderSeedMirrors is a go-side setting too: a build's seed mirrors come
	# from the bundled table for its host, and no app screen sets them
	# note the .comment section is stripped from the build library for cross-platform build reproducibility, see
	# https://f-droid.org/en/docs/Reproducible_Builds/#ndk-clang-version-string-in-comment-section
	# note llvm-objcopy and checksec take one library per call (objcopy reads a second path as its output file).
	# find's -exec ... \; form ignores their exit status, so each runs in a loop that stops at the first failure,
	# and find's -exec ... + form fails when the loop does
	# note the 1.26 linker on android needs to use an additional -checklinkname=0 parameter, which is fixed in a pending PR to the anet lib
	# see https://github.com/wlynxg/anet/pull/9
	# see https://github.com/pion/webrtc/issues/2640
	# note the android binding also binds the hotspot proxy (../hotspot, java package
	# com.bringyour.hotspot), the only package that links the proxy repo; on apple only the
	# packet tunnel extension's binding carries it (build_apple), as does the desktop c abi (../cgo)
	# note gomobile runs the first gobind on PATH, so cmd/gobind goes first: it runs the installed one and fixes
	# the binding's handling of a java exception a callback throws
	# note cmd/linkcheck fails the build when a library links one module under two paths (with and without
	# a release's /vNNNN): the two copies' inits collide as the library loads (2026.12.5 and 2026.12.6 linked
	# two glogs, and every launch panicked with "flag redefined: log_dir")
	set -e; \
	BUILD_OWNER="$${URNETWORK_ANDROID_SDK_BUILD_OWNER:-unattributed}"; \
	case "$$BUILD_OWNER" in ''|*[!A-Za-z0-9._:-]*) \
		echo "invalid Android SDK build owner" >&2; exit 64;; esac; \
	export $(MOBILE_TOOL_ENV); \
	OBJCOPY=`find "$$ANDROID_NDK_HOME" -type f -iname 'llvm-objcopy' -print -quit`; \
	test -n "$$OBJCOPY"; \
	BUILD_DIR=android.`date +%s`; \
	test ! -e "$$BUILD_DIR"; \
	mkdir "$$BUILD_DIR"; \
	go build -C "$(dir $(SDK_BUILD_MAKEFILE))" -o "$$PWD/$$BUILD_DIR/bin/gobind" ./cmd/gobind; \
	export PATH="$$PWD/$$BUILD_DIR/bin:$$PATH"; \
	"$(GOMOBILE_BIND_RETRY)" gomobile bind \
		-target android/arm64,android/arm,android/amd64 -androidapi 24 \
		-tags sdk_mobile_bind \
		$(call ANDROID_BIND_FLAGS,$(MOBILE_RUNTIME_LDFLAG)) \
		-o "$$BUILD_DIR/URnetworkSdk.aar" \
		"github.com/urnetwork/sdk" \
		"github.com/urnetwork/sdk/hotspot"; \
	test -s "$$BUILD_DIR/URnetworkSdk.aar"; \
	test -s "$$BUILD_DIR/URnetworkSdk-sources.jar"; \
	unzip "$$BUILD_DIR/URnetworkSdk.aar" -d "$$BUILD_DIR/edit"; \
	go run -C "$(dir $(SDK_BUILD_MAKEFILE))" ./cmd/linkcheck "$$PWD/$$BUILD_DIR/edit"; \
	find "$$BUILD_DIR/edit" -iname '*.so' -exec sh -c \
		'objcopy="$$1"; shift; for so in "$$@"; do "$$objcopy" --remove-section .comment "$$so" || exit; done' \
		sh "$$OBJCOPY" {} +; \
	find "$$BUILD_DIR/edit" -iname '*.so' -exec sh -c \
		'for so in "$$@"; do checksec file "$$so" --output json || exit; done' \
		sh {} +; \
	jar cvf "$$BUILD_DIR/URnetworkSdk.aar" -C "$$BUILD_DIR/edit" .; \
	(cd "$$BUILD_DIR"; \
		if [ -e validate ]; then mv validate validate.$$(date +%s); fi; \
		mkdir validate; \
		cp URnetworkSdk-sources.jar validate/; \
		cd validate; \
		jar -xf URnetworkSdk-sources.jar); \
	go run ./cmd/mobileexports "$$BUILD_DIR/validate"; \
	rm -rf "$$BUILD_DIR/edit"; \
	rm -rf "$$BUILD_DIR/validate"; \
	rm -rf "$$BUILD_DIR/bin"; \
	printf '%s\n' "$$BUILD_OWNER" >"$$BUILD_DIR/.build-owner"; \
	chmod 600 "$$BUILD_DIR/.build-owner"; \
	if [ -e "android" ]; then mv android android.old.`date +%s`; fi; \
	mv "$$BUILD_DIR" android;

build_ios:
	$(MAKE) build_apple

build_apple:
	# *important* Xcode does not handle symbolic links consistently
	# the build dir swap is non-atomic
	# note the recipe sets no GODEBUG, and the mobile api spells basic types where gobind mishandles
	# type aliases; see _build_android
	# note the extension's binding also binds the hotspot proxy (../hotspot), which runs next to the
	# device in the packet tunnel extension; the app reaches it through the device rpc, so the app's
	# binding does not link the proxy repo
	# note the AutoFill extension has a binding of its own, of ../fillkit alone: the system gives it little
	# memory, so nothing else of the sdk may come along (APPLE_FILL_MEMORY.md)
	# gomobile sets CGO_CFLAGS and CGO_CXXFLAGS to Apple platform flags.
	# Pass -Oz through CGO_CPPFLAGS to optimize the generated bindings for size.
	# Build the pinned Apple binder without the obsolete LLVM bitcode flag.
	set -e; \
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	export GOEXPERIMENT=greenteagc; \
	export GOFIPS140=off; \
	export MACOSX_DEPLOYMENT_TARGET=13.5; \
	apple_cgo_cppflags="$$(go env CGO_CPPFLAGS)"; \
	export CGO_CPPFLAGS="$${apple_cgo_cppflags:+$$apple_cgo_cppflags }-Oz"; \
	BUILD_DIR=apple.`date +%s`; \
	test ! -e "$$BUILD_DIR"; \
	mkdir "$$BUILD_DIR"; \
	go run ./cmd/applegomobile "$$PWD/$$BUILD_DIR/bin/gomobile"; \
	export PATH="$$PWD/$$BUILD_DIR/bin:$$PATH"; \
	"$(GOMOBILE_BIND_RETRY)" gomobile bind \
		-target ios/arm64,iossimulator/arm64,macos/arm64,macos/amd64 -iosversion 16.0 \
		-tags sdk_mobile_bind \
		-bundleid network.ur \
		-trimpath \
		-gcflags "-dwarf=false" \
		-ldflags "-s -w -X github.com/urnetwork/sdk.Version=$${WARP_VERSION} $(MOBILE_RUNTIME_LDFLAG) -compressdwarf=false -buildid=" \
		-o "$$BUILD_DIR/URnetworkSdk.xcframework" \
		"github.com/urnetwork/sdk"; \
	test -d "$$BUILD_DIR/URnetworkSdk.xcframework"; \
	"$(GOMOBILE_BIND_RETRY)" gomobile bind \
		-target ios/arm64,iossimulator/arm64,macos/arm64,macos/amd64 -iosversion 16.0 \
		-bundleid network.ur \
		-tags sdk_mobile_bind,ios_extension \
		-trimpath \
		-gcflags "-dwarf=false" \
		-ldflags "-s -w -X github.com/urnetwork/sdk.Version=$${WARP_VERSION} $(MOBILE_RUNTIME_LDFLAG) -compressdwarf=false -buildid=" \
		-o "$$BUILD_DIR/URnetworkExtensionSdk.xcframework" \
		"github.com/urnetwork/sdk" \
		"github.com/urnetwork/sdk/hotspot"; \
	test -d "$$BUILD_DIR/URnetworkExtensionSdk.xcframework"; \
	"$(GOMOBILE_BIND_RETRY)" gomobile bind \
		-target ios/arm64,iossimulator/arm64,macos/arm64,macos/amd64 -iosversion 16.0 \
		-bundleid network.ur \
		-trimpath \
		-gcflags "-dwarf=false" \
		-ldflags "-s -w $(MOBILE_RUNTIME_LDFLAG) -compressdwarf=false -buildid=" \
		-o "$$BUILD_DIR/URnetworkFillSdk.xcframework" \
		"github.com/urnetwork/sdk/fillkit"; \
	test -d "$$BUILD_DIR/URnetworkFillSdk.xcframework"; \
	./check_apple_size.sh \
		--sdk "$$BUILD_DIR/URnetworkSdk.xcframework" \
		--extension-sdk "$$BUILD_DIR/URnetworkExtensionSdk.xcframework" \
		--fill-sdk "$$BUILD_DIR/URnetworkFillSdk.xcframework"; \
	rm -rf "$$BUILD_DIR/bin"; \
	(cd "$$BUILD_DIR" && zip -r URnetworkSdk.xcframework.zip URnetworkSdk.xcframework); \
	test -s "$$BUILD_DIR/URnetworkSdk.xcframework.zip"; \
	if [ -e "ios" ]; then mv ios ios.old.`date +%s`; fi; \
	cp -r "$$BUILD_DIR" ios; \
	if [ -e "apple" ]; then mv apple apple.old.`date +%s`; fi; \
	mv "$$BUILD_DIR" apple;

.PHONY: check_mobile_runtime_policy
check_mobile_runtime_policy:
	SDK_EXPECT_MEMORY_PROFILE_RATE="$(MOBILE_MEMORY_PROFILE_RATE)" \
	SDK_EXPECT_ADAPTIVE_STACK_START=0 \
	go test \
		-ldflags "$(MOBILE_RUNTIME_LDFLAG)" \
		-run '^TestMobileBuild(MemoryProfileRate|AdaptiveStackStart)$$' \
		..

.PHONY: check_apple_size
check_apple_size:
	./check_apple_size.sh \
		--sdk apple/URnetworkSdk.xcframework \
		--extension-sdk apple/URnetworkExtensionSdk.xcframework \
		--fill-sdk apple/URnetworkFillSdk.xcframework

# Build the JavaScript/WASM version of the SDK in the js dir
build_js:
	$(MAKE) -C ../js

# Build the c abi libraries for desktop apps in the cgo dir
# note these need the cross toolchains from `make -C ../cgo init` on the build host
build_windows:
	$(MAKE) -C ../cgo build_windows

build_linux:
	$(MAKE) -C ../cgo build_linux


GOMOBILE_VERSION ?= v0.0.0-20260820023541-8e8303b9da6c
CHECKSEC_VERSION ?= v3.1.0

# Install only the pinned build tools. Platform setup scripts use this target
# so acceptance builds do not install tools or clean shared Go caches.
# gomobile init installs gobind@latest, so restore the matching version after it.
.PHONY: init_tools _init_tools init _init
init_tools:
	@"$(ANDROID_OUTPUT_GATE)" sdk-init-android-tools -- \
		"$(MAKE)" --no-print-directory -f "$(SDK_BUILD_MAKEFILE)" _init_tools

_init_tools:
	@"$(ANDROID_OUTPUT_GATE)" --verify-held
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin" && \
	go install golang.org/x/mobile/cmd/gomobile@$(GOMOBILE_VERSION) && \
	gomobile init && \
	go install golang.org/x/mobile/cmd/gobind@$(GOMOBILE_VERSION) && \
	go install github.com/slimm609/checksec/v3@$(CHECKSEC_VERSION)

init:
	@"$(ANDROID_OUTPUT_GATE)" sdk-init-android -- \
		"$(MAKE)" --no-print-directory -f "$(SDK_BUILD_MAKEFILE)" _init

_init:
	@"$(ANDROID_OUTPUT_GATE)" --verify-held
	"$(MAKE)" --no-print-directory -f "$(SDK_BUILD_MAKEFILE)" _init_tools
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin" && \
	go get golang.org/x/mobile/bind@$(GOMOBILE_VERSION) && \
	go mod download "github.com/urnetwork/sdk" && \
	go mod download "github.com/urnetwork/connect";
