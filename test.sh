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

# The pins (AUTHZ-CLIENT.md, "The server route pin", "The connect spec pin" and
# "The localizations LOCALES pin"). The route tests compare the sdk with the
# server at its pinned commit, the js client is generated from the pinned copies
# of connect's and sidecar's specs, and the region order table from the pinned LOCALES; none
# reads the checkout beside the sdk (the agent key wire tests read the server
# repository beside it, but only at the route pin's commit, with git). For each
# pin, in the repository beside the sdk:
# - verify fails the suite when the pin is not what its tool writes at the
#   pin's own commit: a pin edited by hand, or a commit moved without its pin.
#   A commit's content never changes, so no merge beside the sdk changes this
#   verdict. When that repository is missing or lacks the commit, verify cannot
#   tell, and the suite goes on.
# - check only reports whether that repository, at its HEAD, has moved past the
#   pin; the suite goes on whatever it finds. In RUN-ALL and the nightly the
#   server, connect and localizations beside the sdk are their main.
# The tools are built, not run with go run, which turns every failure into
# exit 1: here verify's 1 (the pin is broken) and 2 (cannot tell) differ.
(
    cd "$sdk_dir" || exit $?
    pin_tools=$(mktemp -d) || exit $?
    broken=0
    pin_report() {
        local tool=$1 name=$2 repository_flag=$3 repository=$4 reader=$5
        shift 5
        if [[ ! -d tools/$tool ]]; then
            echo "SDK $name: there is no tools/$tool, so the pin was not checked"
            return
        fi
        if ! go build -o "$pin_tools/$tool" "./tools/$tool"; then
            echo "SDK $name: tools/$tool does not build, so the pin cannot be verified" >&2
            broken=1
            return
        fi
        "$pin_tools/$tool" "$repository_flag" "$repository" "$@" verify
        case $? in
            0) ;;
            1)
                echo "SDK $name: the pin is not what tools/$tool writes at its own commit (above); move it with the tool, not by hand" >&2
                broken=1
                ;;
            *)
                echo "SDK $name: $repository could not verify the pin (above), so the suite goes on"
                ;;
        esac
        if ! "$pin_tools/$tool" "$repository_flag" "$repository" "$@" check; then
            echo "SDK $name: $repository is not in step with the pin, or could not be checked (above); $reader only the pin, so the suite goes on"
        fi
    }
    pin_report serverroutepin "server route pin" -server "${sdk_dir:h}/server" "the route tests read"
    pin_report connectspecpin "connect spec pin" -connect "${sdk_dir:h}/connect" "the js client and its checks read" -sidecar "${sdk_dir:h}/sidecar"
    pin_report localespin "localizations LOCALES pin" -localizations "${sdk_dir:h}/localizations" "the region order table and its test read"
    rm -rf "$pin_tools"
    exit $broken
) || exit $?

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

# Run the race-relaxed tests next, without -race, each package directory in
# its own process. The race detector doubles goroutine stacks, drops a quarter
# of sync.Pool puts and adds its own allocations, so these tests skip or relax
# their memory ceilings, heap bounds and deadlines under -race, and only a run
# without it judges them. race_relaxed_tests.txt lists them, and
# TestRaceRelaxedTestsRunWithoutRace keeps the list complete. -race=false
# overrides a -race in GOFLAGS. It goes before the script's arguments, since a
# -args among them hands what follows to the test binary, so a -race among
# the arguments still wins.
race_relaxed_list="$sdk_dir/race_relaxed_tests.txt"
typeset -A race_relaxed_dir_names
if [[ -f "$race_relaxed_list" ]]; then
    while IFS=' ' read -r test_dir test_name || [[ -n "$test_dir" ]]; do
        [[ -n "$test_dir" && "$test_dir" != \#* ]] || continue
        race_relaxed_dir_names[$test_dir]+="${race_relaxed_dir_names[$test_dir]:+|}$test_name"
    done < "$race_relaxed_list"
fi
# the sdk has race-relaxed tests, so finding none there means the list broke;
# a module without the list, as the launcher's own test fixtures are, has none
if (( ${#race_relaxed_dir_names} == 0 )) && [[ "$(cd "$sdk_dir" && go list -m)" == github.com/urnetwork/sdk ]]; then
    echo "SDK race-relaxed test list names no tests: $race_relaxed_list" >&2
    exit 1
fi
for d in ${(ok)race_relaxed_dir_names}; do
    (
        cd "$sdk_dir/$d" || exit $?
        go test "${sdk_test_runtime_args[@]}" -timeout 0 -v -race=false -run "^(${race_relaxed_dir_names[$d]})\$" "$@"
    ) || exit $?
done

# The root's tests that only the sidecar_testhooks build has, which every run
# above leaves out without a word. Go says which files they are in, so no list
# of them is kept. Those that test-t4.sh names run there, under its limits.
(
    cd "$sdk_dir" || exit $?
    listed='{{range .TestGoFiles}}{{println .}}{{end}}{{range .XTestGoFiles}}{{println .}}{{end}}'
    ordinary=$(go list -e -find -f "$listed" .) || exit $?
    hooked=$(go list -e -find -tags sidecar_testhooks -f "$listed" .) || exit $?
    ordinary_files=(${(f)ordinary})
    hooked_files=(${(f)hooked})
    hooks_tests=()
    for test_file in ${hooked_files:|ordinary_files}; do
        for test_name in $(sed -nE 's/^func (Test([^a-z(][A-Za-z0-9_]*)?)\(.*/\1/p' "$test_file"); do
            grep -qw -- "$test_name" test-t4.sh 2>/dev/null || hooks_tests+=("$test_name")
        done
    done
    if (( ${#hooks_tests} == 0 )); then
        exit 0
    fi
    go test "${sdk_test_runtime_args[@]}" -timeout 0 -v -tags sidecar_testhooks -run "^(${(j:|:)hooks_tests})\$" "$@" .
) || exit $?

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
# sdk's pinned copies of the two specs (js/connect-spec-pin) and the sdk's Go
# types (check_generated), then the package tests (node --test via the package
# script): fetch_retry + the wasm surface guard, and the Go tests that only a
# browser's build has, in Node (js/test/sdk_page_go.test.ts, js_go.test.ts,
# sidecarwasm_*)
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

# The other npm packages of the repository, egress/npm and js/lag-cli: every one
# that git has and whose package.json has a test script. One with dependencies
# gets those its lock file names first, unless they are there.
npm_packages=$(git -C "$sdk_dir" ls-files -- '*/package.json') || exit $?
for package_file in ${(f)npm_packages}; do
    [[ "$package_file" != js/package.json ]] || continue
    (
        cd "$sdk_dir/${package_file:h}" || exit $?
        node -e 'process.exit(JSON.parse(require("node:fs").readFileSync("package.json", "utf8")).scripts?.test ? 0 : 1)' || exit 0
        echo "SDK npm package ${package_file:h}: npm test"
        if [[ -f package-lock.json && ! -d node_modules ]]; then
            npm ci --ignore-scripts --no-audit --no-fund || exit $?
        fi
        npm test
    ) || exit $?
done

# ./test.sh -run 'pattern' (applies to the go modules; npm test ignores it)
