package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// What the urnetwork packages may allocate in their package inits in the ios
// network extension's library, in bytes, as GODEBUG=inittrace=1 reports them.
// The extension is killed at about 50 MiB of phys_footprint and is near 34 MiB
// when it is created, and init memory is spent before the extension does
// anything: so patterns and tables are built on first use, not at init
// (2026-12-16). Each budget is set just above the value measured when it was
// set (go1.27.5, linux/amd64, 1000 runs). The bytes of an init are the same
// from run to run up to its maps' growth, so a budget exceeded is an init that
// grew: make the new value lazy rather than raise the budget, or raise it on
// purpose with the measurement in the commit.
var iosExtensionInitByteBudgets = map[string]int64{
	// 20,280 to 20,296 bytes; 413,760 before
	"github.com/urnetwork/sdk": 21 * 1024,
	// 31,528 to 32,032 bytes; 155,520 before
	"github.com/urnetwork/connect": 33 * 1024,
}

// The budget of all the urnetwork packages' inits together, the two above
// included and sidecar's not (iosExtensionSidecarInitByteBudget): 200,752 to
// 204,816 bytes when it was set, with connect/releasesig's 11,776, which the
// extension no longer links (release_signatures.go builds only without
// ios_extension); 775,232 before. Most of the spread is connect/protocol's
// descriptor registration, 114,472 bytes in most runs and up to 121,432 as
// the registry's maps happen to grow, which the budget leaves room for.
const iosExtensionUrnetworkInitByteBudget = 208 * 1024

// The budget of the inits of github.com/urnetwork/sidecar's packages together,
// which the extension links for its forwarding (owner decisions 215 and 216)
// and which the budget above, set before that, leaves out: 749,816 to 801,024
// bytes when it was set (2026-12-28, go1.27.5, linux/amd64). Nearly all of it
// is the registration of the generated messages' descriptors, which can't wait
// for a first use.
const iosExtensionSidecarInitByteBudget = 800 * 1024

const iosExtensionSidecarPackagePrefix = "github.com/urnetwork/sidecar"

// One line of the runtime's init trace.
var initTraceLinePattern = regexp.MustCompile(`^init (\S+) @\S+ ms, \S+ ms clock, (\d+) bytes, (\d+) allocs$`)

// The urnetwork packages' inits in the ios network extension stay within their
// budgets. This builds the packages the extension's binding binds with its
// tags (testdata/initbudget), runs the program with GODEBUG=inittrace=1, and
// reads the bytes each package's init allocated. Linux only: the budgets are
// of a linux build of the extension's packages, which runs here where an ios
// build cannot, and another host's build links its own platform's files.
func TestIosExtensionInitAllocationBudget(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the init budgets are measured on a linux build of the extension's packages")
	}
	program := filepath.Join(t.TempDir(), "initbudget")
	build := exec.CommandContext(
		t.Context(),
		"go", "build",
		"-trimpath",
		"-tags", "sdk_mobile_bind,ios_extension",
		"-o", program,
		"./testdata/initbudget",
	)
	build.Env = append(os.Environ(),
		"CGO_ENABLED=1", "GOEXPERIMENT=greenteagc", "GOFIPS140=off", "GOWORK=off",
	)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the extension's packages: %v\n%s", err, output)
	}

	run := exec.CommandContext(t.Context(), program)
	run.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	var trace strings.Builder
	run.Stderr = &trace
	if err := run.Run(); err != nil {
		t.Fatalf("run the extension's packages: %v\n%s", err, trace.String())
	}

	initByteCounts := map[string]int64{}
	var urnetworkInitByteCount, sidecarInitByteCount int64
	for _, line := range strings.Split(trace.String(), "\n") {
		match := initTraceLinePattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		byteCount, err := strconv.ParseInt(match[2], 10, 64)
		if err != nil {
			t.Fatalf("read the init trace line %q: %v", line, err)
		}
		initByteCounts[match[1]] += byteCount
		if match[1] == iosExtensionSidecarPackagePrefix || strings.HasPrefix(match[1], iosExtensionSidecarPackagePrefix+"/") {
			sidecarInitByteCount += byteCount
		} else if strings.HasPrefix(match[1], "github.com/urnetwork/") {
			urnetworkInitByteCount += byteCount
		}
	}
	for packagePath, budget := range iosExtensionInitByteBudgets {
		byteCount, ok := initByteCounts[packagePath]
		if !ok {
			t.Errorf("the init trace has no line for %s:\n%s", packagePath, trace.String())
			continue
		}
		t.Logf("%s init allocated %d bytes (budget %d)", packagePath, byteCount, budget)
		if budget < byteCount {
			t.Errorf("%s init allocated %d bytes, over its budget of %d", packagePath, byteCount, budget)
		}
	}
	t.Logf("the urnetwork inits allocated %d bytes (budget %d)", urnetworkInitByteCount, iosExtensionUrnetworkInitByteBudget)
	if iosExtensionUrnetworkInitByteBudget < urnetworkInitByteCount {
		t.Errorf(
			"the urnetwork inits allocated %d bytes, over their budget of %d",
			urnetworkInitByteCount, iosExtensionUrnetworkInitByteBudget,
		)
	}
	t.Logf("sidecar's inits allocated %d bytes (budget %d)", sidecarInitByteCount, iosExtensionSidecarInitByteBudget)
	if sidecarInitByteCount == 0 {
		t.Errorf("the init trace has no line for a package of %s:\n%s", iosExtensionSidecarPackagePrefix, trace.String())
	}
	if iosExtensionSidecarInitByteBudget < sidecarInitByteCount {
		t.Errorf(
			"sidecar's inits allocated %d bytes, over their budget of %d",
			sidecarInitByteCount, iosExtensionSidecarInitByteBudget,
		)
	}
}
