#!/usr/bin/env zsh

sdk_dir=${0:A:h}
workspace_root=${URNETWORK_ROOT:-${WARP_HOME:-${sdk_dir:h}}}
network_test_gate="$workspace_root/tests/network-intensive-suite-lock.sh"
if [[ ! -x "$network_test_gate" ]]; then
    echo "SDK test suite gate is missing or not executable: $network_test_gate" >&2
    exit 127
fi
if [[ "${URNETWORK_NETWORK_TEST_LOCK_HELD:-}" != 1 ]]; then
    exec "$network_test_gate" run-all run-all-sdk -- "$sdk_dir/test.sh" "$@"
fi
if ! "$network_test_gate" --verify-held run-all; then
    echo "SDK test suite inherited an invalid network-intensive lock" >&2
    exit 70
fi

# Only the runner-owned test binary changes its Go temp directory. Go's driver
# keeps the inherited compiler scratch/cache; native consumers inherit TMPDIR.
sdk_test_runtime_args=()
if [[ -n "${URNETWORK_SDK_TEST_RUNTIME_DIR:-}" ]]; then
    sdk_test_runtime="$URNETWORK_SDK_TEST_RUNTIME_DIR"
    if [[ "$sdk_test_runtime" != /* || ! -d "$sdk_test_runtime" ||
          "$sdk_test_runtime" == *\'* || "$sdk_test_runtime" == *$'\n'* ||
          "$sdk_test_runtime" == *$'\r'* ]]; then
        echo "SDK test runtime must be an absolute existing launcher-safe directory" >&2
        exit 64
    fi
    # Go splits -exec itself: quote each complete assignment, not just its value.
    sdk_test_runtime_args=("-exec=/usr/bin/env 'GOTMPDIR=$sdk_test_runtime' 'TMPDIR=$sdk_test_runtime'")
fi

# Formatting gate, ahead of every test: each tracked Go file must be
# gofmt-clean, checked with the gofmt of the toolchain the go commands below
# use. A file whose header carries the generated-code line ("// Code generated
# ... DO NOT EDIT." before the package clause) is its generator's output and is
# skipped. The sdk tracks no vendored code. Untracked files are not checked.
(
    cd "$sdk_dir" || exit $?
    tracked_go_files=$(git ls-files -z -- '*.go')
    if [[ $? != 0 ]]; then
        echo "SDK gofmt gate could not list the tracked Go files" >&2
        exit 1
    fi
    go_files=(${(0)tracked_go_files})
    go_files=(./${^go_files})
    generated_go_files=()
    if (( $#go_files )); then
        generated_go_files=(${(f)"$(awk '/^package /{nextfile} /^\/\/ Code generated .* DO NOT EDIT\.$/{print FILENAME; nextfile}' $go_files)"})
    fi
    checked_go_files=(${go_files:|generated_go_files})
    if (( $#checked_go_files )); then
        gofmt_path="$(go env GOROOT)/bin/gofmt" || exit $?
        unformatted=$("$gofmt_path" -l $checked_go_files) || exit $?
        if [[ -n "$unformatted" ]]; then
            printf 'SDK gofmt gate: run gofmt -w on these tracked Go files:\n%s\n' "$unformatted" >&2
            exit 1
        fi
    fi
    printf 'SDK gofmt gate: %d tracked Go files are gofmt-clean, %d generated skipped\n' $#checked_go_files $#generated_go_files
) || exit $?

# The server route pin's drift report (AUTHZ-CLIENT.md, "The server route
# pin"). The route tests compare the sdk with the server at the pinned commit
# and never read the server beside the sdk, so this only reports whether that
# server, at its HEAD, has moved past the pin; the suite goes on whatever it
# finds. In RUN-ALL and the nightly the server beside the sdk is server main.
(
    cd "$sdk_dir" || exit 0
    if ! go run ./tools/serverroutepin -server "${sdk_dir:h}/server" check; then
        echo "SDK server route pin: ${sdk_dir:h}/server is not in step with the pin, or could not be checked (above); the route tests read only the pin, so the suite goes on"
    fi
)

# The connect spec pin's drift report (AUTHZ-CLIENT.md, "The connect spec
# pin"). The js client is generated from, and checked against, the sdk's pinned
# copy of connect's api/bringyour.yml and never the connect beside the sdk, so
# this only reports whether that connect, at its HEAD, has moved past the pin;
# the suite goes on whatever it finds.
(
    cd "$sdk_dir" || exit 0
    if ! go run ./tools/connectspecpin -connect "${sdk_dir:h}/connect" check; then
        echo "SDK connect spec pin: ${sdk_dir:h}/connect is not in step with the pin, or could not be checked (above); the js client reads only the pin, so the suite goes on"
    fi
)

# root sdk module
# Run the public-surface smoke on its own so a load/constructor regression is
# reported before the longer race-enabled suite. The full command below runs it
# again as part of the complete root-module test, including subpackages such
# as sn/evm. Go's ./... stops at nested go.mod boundaries; those run below.
go test "${sdk_test_runtime_args[@]}" -count=1 -timeout 30s -v -race -run '^TestSDKSmoke$'
if [[ $? != 0 ]]; then
    exit 1
fi
go test "${sdk_test_runtime_args[@]}" -timeout 0 -v -race "$@" ./...
if [[ $? != 0 ]]; then
    exit 1
fi

# Match the test command's package-loading flags. Go applies GOFLAGS itself,
# including test-only flags that go list correctly ignores. Consume test flag
# values so a pattern such as `-run -tags` is not mistaken for a build flag.
list_args=(-race)
for ((arg_index = 1; arg_index <= $#; arg_index++)); do
    argument=$argv[arg_index]
    option=${argument%%=*}
    option=${option/#--/-}
    option=${option/#-test./-}
    case "$option" in
        -race|-msan|-asan)
            list_args+=("$argument")
            ;;
        -tags|-mod|-modfile|-overlay|-compiler|-buildmode|-installsuffix)
            list_args+=("$argument")
            if [[ "$argument" != *=* ]]; then
                ((arg_index++))
                list_args+=("$argv[arg_index]")
            fi
            ;;
        -args) break ;;
        -run|-skip|-list|-bench|-benchtime|-count|-cpu|-parallel|-timeout|-shuffle|\
        -fuzz|-fuzztime|-fuzzminimizetime|\
        -blockprofile|-blockprofilerate|-coverprofile|-covermode|-coverpkg|\
        -cpuprofile|-memprofile|-memprofilerate|-mutexprofile|-mutexprofilefraction|\
        -outputdir|-trace|-vet|-o|-p|-asmflags|-gcflags|-gccgoflags|-ldflags|-pgo|-toolexec)
            if [[ "$argument" != *=* ]]; then
                ((arg_index++))
            fi
            ;;
    esac
done

# A filename alone does not make a test runnable for this target. Go's package
# metadata honors platform suffixes, build/race tags, and nested module
# boundaries. Keep discovery errors fatal and run every package in an admitted
# module, including build's host contracts and cgo/gen's ABI baseline.
for mod in "$sdk_dir"/*(N/); do
    [[ -f "$mod/go.mod" ]] || continue
    (
        cd "$mod" || exit $?
        # Missing sibling dependencies are failures. Let Go resolve
        # replacements and report the error; a printed skip cannot establish
        # complete SDK coverage.
        host_tests=$(go list "${list_args[@]}" \
            -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...) || exit $?
        if [[ -z "$host_tests" ]]; then
            printf 'SDK Go module %s: no tests for the active Go target\n' "${mod:t}"
            exit 0
        fi
        go test "${sdk_test_runtime_args[@]}" -timeout 0 -v -race "$@" ./...
    ) || exit $?
done

# js package: the committed OpenAPI client and TypeScript types must match the
# sdk's pinned copy of the connect spec (js/connect-spec-pin) and the sdk's Go
# types (check_generated), then the package tests (node --test via the package
# script): fetch_retry + the wasm surface guard
if [[ -f js/package.json ]]; then
    pushd js
    make check_generated
    result=$?
    if [[ $result == 0 ]]; then
        npm test
        result=$?
    fi
    popd
    if [[ $result != 0 ]]; then
        exit $result
    fi
fi

# ./test.sh -run 'pattern' (applies to the go modules; npm test ignores it)
