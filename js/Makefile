all: clean build

clean:
	rm -rf wasm
	rm -rf dist
	rm -rf build

# The sdk's pinned copies of connect's api/bringyour.yml and of sidecar's
# api/sidecar.yml (connect-spec-pin, AUTHZ-CLIENT.md "The connect spec pin"),
# never a checkout, so a merge there alone changes neither the client nor its
# check. Override with OPENAPI_SPEC=path and OPENAPI_SIDECAR_SPEC=path to
# generate from other copies.
OPENAPI_SPEC ?= connect-spec-pin/bringyour.yml
OPENAPI_SIDECAR_SPEC ?= connect-spec-pin/sidecar.yml

# Generate TypeScript types from Go structs, and the api client from the
# OpenAPI specs
generate_types: generate_openapi
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_types.go;

# Generate src/generated/openapi.ts + client.ts from the pinned specs. The
# output is committed so npm consumers build without connect; this target
# fails (clearly) when a spec is missing.
generate_openapi:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_openapi.go -spec "$(OPENAPI_SPEC)" -sidecar-spec "$(OPENAPI_SIDECAR_SPEC)";

# Fail when the committed generated client differs from a fresh generation
check_openapi:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_openapi.go -spec "$(OPENAPI_SPEC)" -sidecar-spec "$(OPENAPI_SIDECAR_SPEC)" -check;

# Tests consume the committed output; they must not repair source drift while
# another source-pinned SDK/MAIN lane is validating the same checkout.
check_types:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_types.go -check;

# Generate the lag.dev SDK's country colors and test vectors from the Go sdk
# and connect (lag.dev/PLAN.md S1)
generate_lag:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_lag.go;

check_lag:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_lag.go -check;

# What ur.io's page may ask of the sidecar's view controllers, from page_views.json and the sdk's source
generate_views:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_views.go;

check_views:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_views.go -check;

# What the core in ur.io's page can ask the person to confirm, from sidecar's and the sdk's source
generate_saves:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_saves.go;

check_saves:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_saves.go -check;

# Generate the vectors that hold src/lag's own crypto to Go's
generate_crypto_parity:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_crypto_parity.go;

check_crypto_parity:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	go run gen_crypto_parity.go -check;

check_generated: check_openapi check_types check_lag check_views check_saves check_crypto_parity

# Build the WASM binary and the Go JS runtime support file.
#
# wasm_exec.js is ABI-paired with the Go toolchain that compiled the wasm, so
# it is always copied from the building toolchain (never vendored) and sourced
# from `go env GOROOT` (which honors the toolchain directive in go.mod), not a
# hardcoded path. Go >= 1.24 keeps it under lib/wasm; older toolchains under
# misc/wasm. `check_wasm` then gates on the pairing.
#
# `$(MAKE) check_wasm` stays on its own recipe line: make executes any line that
# names $(MAKE) even under `make -n`, so joined to the commands above it would
# make a dry run compile the wasm and write wasm/.
#
# The recipe stops at the first failed step (set -e), and it removes the
# previous pair before compiling, so a failed build leaves no stale sdk.wasm for
# build_bundle or an npm publish to ship as this build's output.
build_wasm:
	set -e; \
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	export GOEXPERIMENT=greenteagc; \
	mkdir -p wasm; \
	rm -f wasm/sdk.wasm wasm/wasm_exec.js; \
	CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -trimpath \
		-ldflags "-X github.com/urnetwork/sdk.Version=$${WARP_VERSION}" \
		-o wasm/sdk.wasm .; \
	GOROOT="$$(go env GOROOT)"; \
	if [ -f "$$GOROOT/lib/wasm/wasm_exec.js" ]; then \
		cp "$$GOROOT/lib/wasm/wasm_exec.js" wasm/; \
	else \
		cp "$$GOROOT/misc/wasm/wasm_exec.js" wasm/; \
	fi
	$(MAKE) check_wasm

# Build the page Worker's sidecar.wasm (sidecar §18.10, D-SDK-19): the sidecar_http leg of the
# sidecar root and protocol, linking no sdk or connect package, which dependency_boundary_test.go's
# leg for cmd/sidecarwasm holds. Unstripped, as §18.10's 41,943,040 B goal and sidecar's make size
# measure it, so no -s or -w. Like build_wasm, it takes wasm_exec.js from the building toolchain,
# removes the previous binary before compiling, and stops at the first failed step.
build_sidecar_wasm:
	set -e; \
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	mkdir -p wasm; \
	rm -f wasm/sidecar.wasm wasm/wasm_exec.js; \
	CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -tags sidecar_http -trimpath \
		-ldflags "-X github.com/urnetwork/sidecar.Version=$${WARP_VERSION}" \
		-o wasm/sidecar.wasm ./cmd/sidecarwasm; \
	GOROOT="$$(go env GOROOT)"; \
	if [ -f "$$GOROOT/lib/wasm/wasm_exec.js" ]; then \
		cp "$$GOROOT/lib/wasm/wasm_exec.js" wasm/; \
	else \
		cp "$$GOROOT/misc/wasm/wasm_exec.js" wasm/; \
	fi
	$(MAKE) check_wasm

# Build ur.io's page Worker's sidecar.wasm on the sidecar_page leg (sidecar §18.10, owner decision 794): the apps'
# leg of the sidecar root with its compute families and the full connect client, the server engines' hosts left out,
# stripped, with one sort for all types, then packed (cmd/packwasm leaves out what a page doesn't read, its functions'
# names and lines among it), as sidecar's make size measures it against the size spike's gate (sidecar check/size_page_test.go).
# What a release checks, sums and serves is the packed file; a Go that cmd/packwasm doesn't know stops the build before
# there is one. A release keeps wasm/sidecar_page.unpacked.wasm too and serves it nowhere: go run ./cmd/packwasm stack
# finds the names and lines of a page's error in it. It
# writes wasm/sidecar_page.wasm beside the sidecar_http leg's, so build_sidecar_wasm's binary, which the extension's
# Worker keeps and ur.io's loader serves until a release names this one (M13a), is left as it was. Like
# build_sidecar_wasm, it takes wasm_exec.js from the building toolchain, removes the previous binary before compiling,
# and stops at the first failed step.
build_sidecar_page_wasm:
	set -e; \
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	mkdir -p wasm; \
	rm -f wasm/sidecar_page.wasm wasm/sidecar_page.unpacked.wasm wasm/wasm_exec.js; \
	go run ./cmd/packwasm build -o wasm/sidecar_page.wasm -unpacked wasm/sidecar_page.unpacked.wasm -- \
		-tags sidecar_page -trimpath \
		-ldflags "-s -w -X github.com/urnetwork/sidecar.Version=$${WARP_VERSION}" ./cmd/sidecarwasm; \
	GOROOT="$$(go env GOROOT)"; \
	if [ -f "$$GOROOT/lib/wasm/wasm_exec.js" ]; then \
		cp "$$GOROOT/lib/wasm/wasm_exec.js" wasm/; \
	else \
		cp "$$GOROOT/misc/wasm/wasm_exec.js" wasm/; \
	fi
	$(MAKE) check_wasm

# Build a program that ur.io loads beside sidecar_page.wasm once a page needs it (mmm's sidecar.ur.io/v1/loader.js), packed
# the same way, with the file that it is packed from. cmd/packwasm takes an earlier build of both away first. The program
# runs on build_sidecar_page_wasm's wasm_exec.js. sidecar's size gate builds both into a folder of its own.
PROGRAM_DIRECTORY ?= wasm

# sidecar-store.wasm: a person's own storage in the browsers that hold one.
build_sidecar_store_wasm: PROGRAM := sidecar-store
build_sidecar_store_wasm: PROGRAM_TAGS := sidecar_page
# the rules of the config log, by which a store judges. Nothing else that the core's root registers is a store's
build_sidecar_store_wasm: PROGRAM_FLAGS := -inits 'github.com/urnetwork/sidecar=config_*,acl_*,bridge_statement*,!acl_compute_view.go'
build_sidecar_store_wasm: PROGRAM_MAIN := ./cmd/sidecarstorewasm

# sidecar-whole.wasm: the page's program with the storage service in it, which a browser runs in the place of
# sidecar_page.wasm while its storage moves to a plan's hosted storage.
build_sidecar_whole_wasm: PROGRAM := sidecar-whole
build_sidecar_whole_wasm: PROGRAM_TAGS := sidecar_page,sidecar_page_whole
build_sidecar_whole_wasm: PROGRAM_MAIN := ./cmd/sidecarwasm

# sidecar-proof.wasm: the proof that lets a mail leave URnetwork. In quotes, by which a release finds an import path and
# gives it its version (build's all/run.sh, go_edit_require_subpackages).
build_sidecar_proof_wasm: PROGRAM := sidecar-proof
build_sidecar_proof_wasm: PROGRAM_TAGS := smtpproof_part
build_sidecar_proof_wasm: PROGRAM_MAIN := "github.com/urnetwork/sidecar/smtpproof/cmd/smtpproofworker"

# sidecar-tuning.wasm: finds a model's best settings (sidecar's tuning/program.go). It needs nothing that the core's root
# registers
build_sidecar_tuning_wasm: PROGRAM := sidecar-tuning
build_sidecar_tuning_wasm: PROGRAM_TAGS := sidecar_page
build_sidecar_tuning_wasm: PROGRAM_FLAGS := -inits 'github.com/urnetwork/sidecar=!*'
build_sidecar_tuning_wasm: PROGRAM_MAIN := ./cmd/sidecartuningwasm

# sidecar-cloud.wasm: Google's and Amazon's interfaces for machines in a person's own cloud (sidecar's
# cloud_program_serve.go). It needs nothing that the core's root registers
build_sidecar_cloud_wasm: PROGRAM := sidecar-cloud
build_sidecar_cloud_wasm: PROGRAM_TAGS := sidecar_page
build_sidecar_cloud_wasm: PROGRAM_FLAGS := -inits 'github.com/urnetwork/sidecar=!*'
build_sidecar_cloud_wasm: PROGRAM_MAIN := ./cmd/sidecarcloudwasm

build_sidecar_store_wasm build_sidecar_proof_wasm build_sidecar_tuning_wasm build_sidecar_cloud_wasm build_sidecar_whole_wasm:
	set -e; \
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	mkdir -p "$(PROGRAM_DIRECTORY)"; \
	go run ./cmd/packwasm build -o "$(PROGRAM_DIRECTORY)/$(PROGRAM).wasm" -unpacked "$(PROGRAM_DIRECTORY)/$(PROGRAM).unpacked.wasm" $(PROGRAM_FLAGS) -- \
		-tags $(PROGRAM_TAGS) -trimpath \
		-ldflags "-s -w -X github.com/urnetwork/sidecar.Version=$${WARP_VERSION}" $(PROGRAM_MAIN)

# Verify the packaged wasm_exec.js is byte-identical to the building toolchain's
# copy, so a committed or published glue can never skew from the wasm it loads.
# The wasm binary itself is paired by construction (built and copied in the same
# build_wasm target from one toolchain); `go version <wasm>` cannot read js/wasm
# build info, so the glue byte-check is the reliable gate. Run this standalone in
# CI (against the committed artifacts) to catch a stale wasm_exec.js.
check_wasm:
	export PATH="$$PATH:/usr/local/go/bin:$$HOME/go/bin"; \
	GOROOT="$$(go env GOROOT)"; \
	toolchain_version="$$(go version | awk '{print $$3}')"; \
	glue="$$GOROOT/lib/wasm/wasm_exec.js"; \
	if [ ! -f "$$glue" ]; then glue="$$GOROOT/misc/wasm/wasm_exec.js"; fi; \
	if ! cmp -s "$$glue" wasm/wasm_exec.js; then \
		echo "packaged wasm_exec.js does not match the toolchain ($$toolchain_version)"; \
		exit 1; \
	fi; \
	echo "wasm_exec.js paired with $$toolchain_version"

# Package the standalone browser bundle (wasm + sample loader) for release.
# set -e stops at a failed copy, before the zip: a partial bundle is never zipped.
build_bundle: build_wasm
	set -e; \
	rm -rf build; \
	mkdir -p build/URnetworkSdkJs; \
	cp wasm/sdk.wasm wasm/wasm_exec.js index.js index.html build/URnetworkSdkJs/; \
	(cd build && zip -r URnetworkSdkJs.zip URnetworkSdkJs);

# Build the npm package (dist) from the wasm artifacts
build: generate_types build_bundle
	npm ci && \
	npm run build;

# Keep the developer build's explicit generation behavior. The smoke path
# checks first, then builds only untracked artifacts from the committed inputs.
build_checked: check_generated
	$(MAKE) build_bundle
	npm ci && \
	npm run build;

# The Go tests that only a browser's build has, as wasm in Node: the sdk's own and this module's. npm test runs them with
# the rest.
test_go:
	node --test test/sdk_page_go.test.ts test/js_go.test.ts

# The parts of them that only a real browser shows, in a headless one: the disk (test/sidecarwasm_opfs_chromium.mjs) and
# the TLS group (cmd/sidecarwasm/leg_page_chrome_test.go). By hand, since they need a Chrome, which CHROME names, and
# Playwright, whose index.mjs PLAYWRIGHT names. The test program stays in build/, which clean empties.
test_go_browser:
	set -e; \
	mkdir -p build; \
	GOOS=js GOARCH=wasm CGO_ENABLED=0 $${GO:-go} test -c -tags sidecar_page -o build/sidecarwasm.test.wasm ./cmd/sidecarwasm; \
	node test/sidecarwasm_opfs_chromium.mjs build/sidecarwasm.test.wasm "$$($${GO:-go} env GOROOT)/lib/wasm/wasm_exec.js" "$(PLAYWRIGHT)"; \
	SIDECAR_TLS_GROUP_CHROME="$(CHROME)" $${GO:-go} test -count=1 -tags sidecar_tls_group_chrome -run '^TestPageWorkerReadsTheGroupInChrome$$' ./cmd/sidecarwasm

.PHONY: test_go test_go_browser package check-package smoke publish generate_types generate_openapi check_openapi check_types generate_lag check_lag generate_views check_views generate_saves check_saves generate_crypto_parity check_crypto_parity check_generated build_checked build_sidecar_wasm build_sidecar_page_wasm build_sidecar_store_wasm build_sidecar_proof_wasm build_sidecar_tuning_wasm build_sidecar_whole_wasm build_sidecar_cloud_wasm
package: build
	go -C ../packaging run . npm package
check-package:
	npm test
	go -C ../packaging run . npm check
smoke: build_checked
	node --test test/smoke.test.ts
publish:
	go -C ../packaging run . publish npm
