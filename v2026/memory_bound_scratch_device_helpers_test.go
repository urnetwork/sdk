package sdk

// Helpers of the device area's scratch memory bounds
// (memory_bound_scratch_device_*_test.go): the device's construction, the
// device rpc the app drives, the status snapshots, logging, the memory
// monitor and report, the extender bootstrap, the blocker and security
// tables, and the traffic windows, on the iOS packet tunnel's 32/32 policy.
//
// The budget charges only the bytes an owner holds on purpose (the dns,
// transfer root, dial and carrier ledgers, the blocker's update, the rpc queues,
// the traffic windows and the memory sampler). These tests measure what an
// operation really costs beside that: the bytes it allocates, the heap and
// goroutine stacks it holds while in flight, and the goroutines it starts.
//
// What these operations allocate is gone when they return, a few KiB at most at
// a time and no more than one at a time each, and the device's runtime reserve
// (DeviceLocalSettings.RuntimeReserveByteCount, 14 MiB on iOS) is what covers
// the garbage the collector has yet to take. So no ledger refuses them, and each
// is held to a ceiling instead: what it was measured to cost, so that it cannot
// grow unnoticed (judgeScratchDeviceCeiling). An operation that now costs less
// should have its ceiling lowered to the new measure. A ceiling of 0 was the
// bound of these tests until 2026-12-19, as the operations are charged nothing;
// an operation that hands out a new object, logs a line or reads a file cannot
// meet it, so thirteen of them were committed skipped and watched nothing.
//
// Every measuring test runs in a fresh process of the test binary
// (scratchDeviceInFreshProcess), as connect's allocationsInFreshProcess and
// the sdk's runIsolatedLoadTest do, so no goroutine of another test allocates
// during the count. Where the operation runs beside a live device, whose own
// goroutines allocate on timers, the count is the allocation profile's at
// every allocation (runtime.MemProfileRate 1), taken over the stacks that pass
// through the operation's own entry functions, so only the operation's bytes
// are counted.

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The test a fresh child process runs.
const scratchDeviceFreshProcessEnv = "URNETWORK_TEST_SCRATCH_DEVICE_FRESH"

// The processors a fresh child process runs on from its start (GOMAXPROCS),
// and the rpc tests' app process with it: one, so that a measure is the same
// on any host. What the device rpc allocates grows with the processors and
// with how the host schedules them: on its path crypto/tls's record buffers
// and encoding/gob's encoder buffers come from sync.Pools, whose
// per-processor array a collection clears and the next use makes again at
// GOMAXPROCS entries (sync.(*Pool).pinSlow), and a buffer put back on one
// processor is not taken from another's private slot, so it is made again. A
// GetTunnelStarted in the tunnel cost 150 bytes at 1 processor, 206 at 4, 306
// at 6 and 627 at 12, and pinned at an iPhone's 6 cores its measures still
// went past their ceilings in 10 of 250 tests with the host loaded and in 6 of
// 75 on four of its cores. On one processor a pool gives back what was put in
// it, so the ceilings watch what the rpc itself allocates, as the per-call
// measures count on one processor too (scratchDeviceAllocationsPerCall). The
// pools' churn on a phone's six cores is beside them: about 150 bytes more a
// status call and 400 a notification.
const scratchDeviceProcessorCount = 1

// Fails when what costs more than its ceiling. measuredByteCount is the most it
// cost in ten runs when the ceiling was set, and the ceiling a tenth above it,
// for what varies between runs: in ten more runs a file read and a sync varied
// by a few bytes past the most of the first ten, a session's goroutines and
// buffers by up to a third within them. Nothing is nothing: an operation
// measured at 0 may allocate nothing.
func judgeScratchDeviceCeiling(t *testing.T, what string, byteCount float64, measuredByteCount float64) {
	t.Helper()
	if ceilingByteCount := measuredByteCount * 1.1; ceilingByteCount < byteCount {
		t.Errorf("%s costs %.0f bytes, over its ceiling of %.0f (measured at %.0f)", what, byteCount, ceilingByteCount, measuredByteCount)
	}
}

// Skips a ceiling test under -race. The race detector's instrumentation
// allocates beside the operation (a log line costs 359 bytes rather than 264)
// and slows it several times over, so what it measures there is not what the
// operation costs in the tunnel, which is built without it. The ceilings are
// judged in the unit tests without -race.
func scratchDeviceSkipCeilingUnderRace(t *testing.T) {
	t.Helper()
	if raceEnabled {
		t.Skip("under -race the instrumentation allocates beside the operation; the ceiling is judged without -race")
	}
}

// A glog line: severity, date, time, thread and file.
var scratchDeviceGlogLinePattern = regexp.MustCompile(`^[IWEF]\d{4} \d\d:\d\d:\d\d\.\d{6} `)

// Runs the calling test's body in a fresh process of this test binary, on
// scratchDeviceProcessorCount processors, unless it already runs in one, and
// reports whether the caller should return because the child ran the body.
// The child's glog lines are dropped from the parent's log; its test lines,
// failures and panics are kept. A child that skips skips the parent.
func scratchDeviceInFreshProcess(t *testing.T) bool {
	t.Helper()
	if os.Getenv(scratchDeviceFreshProcessEnv) == t.Name() {
		return false
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bodyTimeout := 5 * time.Minute
	if deadline, ok := t.Deadline(); ok {
		bodyTimeout = min(bodyTimeout, time.Until(deadline)-10*time.Second)
	}
	ctx, cancel := context.WithTimeout(t.Context(), bodyTimeout+5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable,
		"-test.run=^"+regexp.QuoteMeta(t.Name())+"$",
		"-test.v",
		"-test.count=1",
		"-test.timeout="+bodyTimeout.String(),
	)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, scratchDeviceFreshProcessEnv+"=") && !strings.HasPrefix(entry, "GOMAXPROCS=") {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env,
		scratchDeviceFreshProcessEnv+"="+t.Name(),
		"GOMAXPROCS="+strconv.Itoa(scratchDeviceProcessorCount),
	)
	output, err := command.CombinedOutput()
	kept := []string{}
	for _, line := range strings.Split(string(output), "\n") {
		if scratchDeviceGlogLinePattern.MatchString(line) || strings.TrimSpace(line) == "" {
			continue
		}
		kept = append(kept, line)
	}
	filtered := strings.Join(kept, "\n")
	if err != nil {
		t.Fatalf("fresh process of %s: %v\n%s", t.Name(), err, filtered)
	}
	if strings.Contains(filtered, "--- SKIP: "+t.Name()) {
		t.Skipf("fresh process skipped:\n%s", filtered)
	}
	t.Logf("fresh process:\n%s", filtered)
	return true
}

// The runtime's memory, read from runtime/metrics.
type scratchDeviceRuntime struct {
	// the heap marked live by the last collection
	heapLiveByteCount uint64
	// the heap occupied by objects, live or awaiting the sweep
	heapObjectByteCount uint64
	// the goroutine stacks
	stackByteCount uint64
	// what the runtime has mapped, less the heap it released: the memory the
	// Go soft limit counts
	totalByteCount uint64
	goroutineCount int
}

// The runtime's memory now, with no collection forced.
func scratchDeviceReadRuntime() scratchDeviceRuntime {
	samples := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/sched/goroutines:goroutines"},
	}
	metrics.Read(samples)
	value := func(i int) uint64 {
		if samples[i].Value.Kind() != metrics.KindUint64 {
			return 0
		}
		return samples[i].Value.Uint64()
	}
	return scratchDeviceRuntime{
		heapLiveByteCount:   value(0),
		heapObjectByteCount: value(1),
		stackByteCount:      value(2),
		totalByteCount:      value(3) - value(4),
		goroutineCount:      int(value(5)),
	}
}

// The runtime after two full collections: the live heap is exact.
func scratchDeviceSettledRuntime() scratchDeviceRuntime {
	runtime.GC()
	runtime.GC()
	return scratchDeviceReadRuntime()
}

// The bytes and objects one call of op allocates, the mean of count calls
// after two collections. Use it where nothing else in the process allocates
// during the calls. It counts as testing.AllocsPerRun does: from ReadMemStats,
// which is exact without a collection, and on one processor. Otherwise the
// count took in the runtime's own allocations, 16 bytes to 5.6 KB, for a
// collection before the second read, for the storage runtime/metrics reads
// into, for a goroutine's first wait on a processor and for a new thread, and
// an op that allocates nothing measured more than nothing. A thread is the
// runtime's even on one processor: when a call blocks in a write (a log line
// to the parent's pipe, which a loaded host reads late), the runtime hands
// the processor to an idle thread, and starts one when it has none, its m,
// g0, signal g and profile stacks 5,576 bytes on the heap, 2.8 bytes a line
// over 2,000 lines. So the calls find spare threads started before they are
// counted. The scavenger is the runtime's too: after a collection it returns
// free pages to the system in the background, woken by sysmon up to 10 ms
// later, and the first time it sleeps between rounds its timer grows the
// processor's timer heap from room for two timers to four, 64 bytes. In a
// fresh process the collections here are its first, so that sleep fell
// inside 8 of 1,500 counts of the brake's 400 samples
// (TestMemoryBoundScratchDeviceMemoryBrakeSampleIos, ceiling 0) with the host
// loaded, and inside every count that lasted past the wake. So the second
// collection is FreeOSMemory's, which returns every free page before the
// calls: the scavenger, woken, finds none, and parks without its timer.
func scratchDeviceAllocationsPerCall(count int, op func()) (byteCount float64, objectCount float64) {
	var before runtime.MemStats
	var after runtime.MemStats
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	scratchDeviceStartSpareThreads(2)
	runtime.GC()
	debug.FreeOSMemory()
	runtime.ReadMemStats(&before)
	for range count {
		op()
	}
	runtime.ReadMemStats(&after)
	return float64(after.TotalAlloc-before.TotalAlloc) / float64(count),
		float64(after.Mallocs-before.Mallocs) / float64(count)
}

// Leaves the runtime at least spareCount idle threads. Each goroutine locks a
// thread of its own until all are locked, so the runtime starts the threads
// it lacks, and then lets its thread go idle, where the runtime keeps it for
// the next processor it hands off.
func scratchDeviceStartSpareThreads(spareCount int) {
	var locked sync.WaitGroup
	var done sync.WaitGroup
	locked.Add(spareCount)
	release := make(chan struct{})
	for range spareCount {
		done.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			locked.Done()
			<-release
		})
	}
	locked.Wait()
	close(release)
	done.Wait()
}

// Records every allocation in the heap profile from now on. Call first in a
// fresh process.
func scratchDeviceProfileEveryAllocation() {
	runtime.MemProfileRate = 1
}

// One stack's allocations in the heap profile, summed over its object sizes.
type scratchDeviceAllocRecord struct {
	stack        []uintptr
	allocBytes   int64
	allocObjects int64
	inUseBytes   int64
}

// The heap profile by stack.
type scratchDeviceAllocProfile map[string]*scratchDeviceAllocRecord

// The heap profile after two collections, so every allocation made before
// the call is published. Read from the profile's text form, whose stacks go
// as deep as the runtime records (runtime.MemProfile cuts them at 32 frames).
func scratchDeviceReadAllocProfile() scratchDeviceAllocProfile {
	runtime.GC()
	runtime.GC()
	var text bytes.Buffer
	if err := pprof.Lookup("heap").WriteTo(&text, 1); err != nil {
		panic(err)
	}
	profile := scratchDeviceAllocProfile{}
	for _, line := range strings.Split(text.String(), "\n") {
		// "inuse objects: inuse bytes [alloc objects: alloc bytes] @ pc pc ..."
		match := scratchDeviceHeapRecordPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		inUseBytes, _ := strconv.ParseInt(match[2], 10, 64)
		allocObjects, _ := strconv.ParseInt(match[3], 10, 64)
		allocBytes, _ := strconv.ParseInt(match[4], 10, 64)
		key := strings.TrimSpace(match[5])
		record, ok := profile[key]
		if !ok {
			record = &scratchDeviceAllocRecord{}
			for _, field := range strings.Fields(key) {
				pc, err := strconv.ParseUint(strings.TrimPrefix(field, "0x"), 16, 64)
				if err == nil {
					record.stack = append(record.stack, uintptr(pc))
				}
			}
			profile[key] = record
		}
		record.allocBytes += allocBytes
		record.allocObjects += allocObjects
		record.inUseBytes += inUseBytes
	}
	return profile
}

var scratchDeviceHeapRecordPattern = regexp.MustCompile(`^(\d+): (\d+) \[(\d+): (\d+)\] @(.*)$`)

// One stack's allocations between two profiles, and what of them is still in
// use at the second.
type scratchDeviceAllocSite struct {
	functions    []string
	allocBytes   int64
	allocObjects int64
	inUseBytes   int64
}

var scratchDeviceFunctionsLock sync.Mutex
var scratchDeviceFunctionsByPc = map[uintptr][]string{}

// The functions of a profile stack, leaf first, inlined frames expanded.
func scratchDeviceStackFunctions(stack []uintptr) []string {
	functions := []string{}
	scratchDeviceFunctionsLock.Lock()
	defer scratchDeviceFunctionsLock.Unlock()
	for _, pc := range stack {
		pcFunctions, ok := scratchDeviceFunctionsByPc[pc]
		if !ok {
			frames := runtime.CallersFrames([]uintptr{pc})
			for {
				frame, more := frames.Next()
				if frame.Function != "" {
					pcFunctions = append(pcFunctions, frame.Function)
				}
				if !more {
					break
				}
			}
			scratchDeviceFunctionsByPc[pc] = pcFunctions
		}
		functions = append(functions, pcFunctions...)
	}
	return functions
}

// The allocations made between before and this profile, by stack.
func (self scratchDeviceAllocProfile) since(before scratchDeviceAllocProfile) []*scratchDeviceAllocSite {
	sites := []*scratchDeviceAllocSite{}
	for key, record := range self {
		allocBytes, allocObjects, inUseBytes := record.allocBytes, record.allocObjects, record.inUseBytes
		if previous, ok := before[key]; ok {
			allocBytes -= previous.allocBytes
			allocObjects -= previous.allocObjects
			inUseBytes -= previous.inUseBytes
		}
		if allocBytes <= 0 && inUseBytes <= 0 {
			continue
		}
		sites = append(sites, &scratchDeviceAllocSite{
			functions:    scratchDeviceStackFunctions(record.stack),
			allocBytes:   allocBytes,
			allocObjects: allocObjects,
			inUseBytes:   inUseBytes,
		})
	}
	return sites
}

// Whether any function of the stack has one of the prefixes. A prefix is a
// full name start, such as "github.com/urnetwork/sdk/v2026.(*DeviceLocal).GetPacketStats".
func scratchDeviceStackHas(functions []string, prefixes ...string) bool {
	for _, function := range functions {
		for _, prefix := range prefixes {
			if strings.HasPrefix(function, prefix) {
				return true
			}
		}
	}
	return false
}

// The sites whose stacks pass through one of the prefixes.
func scratchDeviceSitesThrough(sites []*scratchDeviceAllocSite, prefixes ...string) []*scratchDeviceAllocSite {
	through := []*scratchDeviceAllocSite{}
	for _, site := range sites {
		if scratchDeviceStackHas(site.functions, prefixes...) {
			through = append(through, site)
		}
	}
	return through
}

// The sites that are not the measurement's own: the helpers of these tests
// and the profile reads.
func scratchDeviceWithoutHelpers(sites []*scratchDeviceAllocSite) []*scratchDeviceAllocSite {
	kept := []*scratchDeviceAllocSite{}
	for _, site := range sites {
		if !scratchDeviceStackHas(site.functions,
			"github.com/urnetwork/sdk/v2026.scratchDeviceReadAllocProfile",
			"github.com/urnetwork/sdk/v2026.scratchDeviceGoroutinesByFunction",
			"github.com/urnetwork/sdk/v2026.scratchDeviceStackFunctions",
			"github.com/urnetwork/sdk/v2026.(scratchDeviceAllocProfile).since",
			"github.com/urnetwork/sdk/v2026.scratchDeviceTop",
			"runtime/pprof.",
		) {
			kept = append(kept, site)
		}
	}
	return kept
}

// The bytes, objects and in-use bytes of the sites.
func scratchDeviceSitesSum(sites []*scratchDeviceAllocSite) (allocBytes int64, allocObjects int64, inUseBytes int64) {
	for _, site := range sites {
		allocBytes += site.allocBytes
		allocObjects += site.allocObjects
		inUseBytes += site.inUseBytes
	}
	return
}

// Shortens a function name to its package's last element and the function.
func scratchDeviceShortFunction(function string) string {
	if i := strings.LastIndex(function, "/"); 0 <= i {
		function = function[i+1:]
	}
	return function
}

// The site's first frame outside the runtime and the standard allocation
// wrappers, the call site that asked for the memory.
func scratchDeviceCallSite(functions []string) string {
	for _, function := range functions {
		if strings.HasPrefix(function, "runtime.") || strings.HasPrefix(function, "internal/") ||
			strings.HasPrefix(function, "reflect.") || strings.HasPrefix(function, "strings.(*Builder)") ||
			strings.HasPrefix(function, "bytes.(*Buffer)") || strings.HasPrefix(function, "bytes.growSlice") ||
			strings.HasPrefix(function, "slices.") || strings.HasPrefix(function, "maps.") {
			continue
		}
		return scratchDeviceShortFunction(function)
	}
	if 0 < len(functions) {
		return scratchDeviceShortFunction(functions[0])
	}
	return "?"
}

// One line per group of the top count groups by bytes, with key choosing the
// group of a site and value its bytes.
func scratchDeviceTop(
	sites []*scratchDeviceAllocSite,
	count int,
	key func(site *scratchDeviceAllocSite) string,
	value func(site *scratchDeviceAllocSite) int64,
) string {
	byteCounts := map[string]int64{}
	objectCounts := map[string]int64{}
	for _, site := range sites {
		if v := value(site); 0 < v {
			k := key(site)
			byteCounts[k] += v
			objectCounts[k] += site.allocObjects
		}
	}
	keys := []string{}
	for k := range byteCounts {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a string, b string) int {
		if byteCounts[a] != byteCounts[b] {
			if byteCounts[a] < byteCounts[b] {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	var out bytes.Buffer
	for i, k := range keys {
		if count <= i {
			break
		}
		fmt.Fprintf(&out, "  %10d B %8d obj  %s\n", byteCounts[k], objectCounts[k], k)
	}
	return out.String()
}

// The top call sites by bytes allocated.
func scratchDeviceTopCallSites(sites []*scratchDeviceAllocSite, count int) string {
	return scratchDeviceTop(sites, count, func(site *scratchDeviceAllocSite) string {
		return scratchDeviceCallSite(site.functions)
	}, func(site *scratchDeviceAllocSite) int64 {
		return site.allocBytes
	})
}

// Whether a function only wraps the work of the goroutine it roots, so the
// goroutine is named for the function it calls instead.
func scratchDeviceWrapperFunction(function string) bool {
	for _, prefix := range []string{
		"github.com/urnetwork/connect/v2026.HandleError",
		"sync.(*WaitGroup).Go",
		"golang.org/x/sync/errgroup.",
	} {
		if strings.HasPrefix(function, prefix) {
			return true
		}
	}
	return false
}

// The goroutines of the process by the function each runs (the root frame of
// its stack, past the wrappers that only recover), counted.
func scratchDeviceGoroutinesByFunction() map[string]int {
	buffer := make([]byte, 1024*1024)
	for {
		n := runtime.Stack(buffer, true)
		if n < len(buffer) {
			buffer = buffer[:n]
			break
		}
		buffer = make([]byte, 2*len(buffer))
	}
	counts := map[string]int{}
	for _, goroutine := range strings.Split(string(buffer), "\n\n") {
		lines := strings.Split(strings.TrimSpace(goroutine), "\n")
		// the header, then a function line and a file line per frame, then
		// the creator's function and file lines
		functions := []string{}
		for i := 1; i+1 < len(lines); i += 2 {
			line := lines[i]
			if strings.HasPrefix(line, "created by ") {
				break
			}
			if j := strings.LastIndex(line, "("); 0 < j && strings.HasSuffix(line, ")") {
				line = line[:j]
			}
			functions = append(functions, line)
		}
		counts[scratchDeviceShortFunction(scratchDeviceGoroutineRoot(functions))] += 1
	}
	return counts
}

// The function a goroutine runs, from its stack's functions, leaf first: the
// root, or the function a wrapper at the root calls.
func scratchDeviceGoroutineRoot(functions []string) string {
	i := len(functions) - 1
	for 0 <= i && (functions[i] == "runtime.goexit" || strings.HasPrefix(functions[i], "runtime.goexit")) {
		i -= 1
	}
	for 0 < i && scratchDeviceWrapperFunction(functions[i]) {
		i -= 1
		// a wrapper's own closure, such as HandleError's deferred recover
		for 0 < i && strings.HasPrefix(functions[i], "github.com/urnetwork/connect/v2026.HandleError") {
			i -= 1
		}
	}
	if i < 0 {
		return "?"
	}
	return functions[i]
}

// The goroutines of the process whose stacks pass through a function with one
// of the prefixes (full names, as scratchDeviceStackHas takes them).
func scratchDeviceGoroutinesThrough(prefixes ...string) int {
	buffer := make([]byte, 1024*1024)
	for {
		n := runtime.Stack(buffer, true)
		if n < len(buffer) {
			buffer = buffer[:n]
			break
		}
		buffer = make([]byte, 2*len(buffer))
	}
	count := 0
	for _, goroutine := range strings.Split(string(buffer), "\n\n") {
		lines := strings.Split(strings.TrimSpace(goroutine), "\n")
		functions := []string{}
		for i := 1; i+1 < len(lines); i += 2 {
			line := lines[i]
			if strings.HasPrefix(line, "created by ") {
				break
			}
			if j := strings.LastIndex(line, "("); 0 < j && strings.HasSuffix(line, ")") {
				line = line[:j]
			}
			functions = append(functions, line)
		}
		if scratchDeviceStackHas(functions, prefixes...) {
			count += 1
		}
	}
	return count
}

// The goroutines added between two counts by function, as lines, most first.
func scratchDeviceGoroutinesAdded(before map[string]int, after map[string]int) (string, int) {
	type added struct {
		function string
		count    int
	}
	addeds := []added{}
	total := 0
	for function, count := range after {
		if d := count - before[function]; 0 < d {
			addeds = append(addeds, added{function: function, count: d})
			total += d
		}
	}
	slices.SortFunc(addeds, func(a added, b added) int {
		if a.count != b.count {
			return b.count - a.count
		}
		return strings.Compare(a.function, b.function)
	})
	var out bytes.Buffer
	for _, a := range addeds {
		fmt.Fprintf(&out, "  %4d  %s\n", a.count, a.function)
	}
	return out.String(), total
}

// The iOS packet tunnel's device settings: the low-memory profile at the
// tunnel's 32-MiB target with the iOS policy (applyIosDeviceLocalSettings),
// as NewDeviceLocalWithMemoryTarget builds them on iOS.
func scratchDeviceIosSettings() *DeviceLocalSettings {
	return defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(
		iosPacketTunnelMemoryTargetByteCount, "ios", false,
	)
}

// Turns on what the test suite turns off and an iOS process runs: the
// extender network client, the member role's gossip node and the provider
// extender role. The network client resolves and says hello in process
// (testConfigureInProcessExtenderNetworkClient), and the suite's offline
// resolver and loopback-only dials (TestMain) stay, so nothing leaves the
// machine.
func scratchDeviceEnableIosExtenders(t *testing.T) {
	t.Helper()
	SetExtenderNetworkClientEnabled(true)
	extenderNetworkClientConfigure = testConfigureInProcessExtenderNetworkClient
	extenderNodeEnabled = true
	extenderProvideRoleEnabled = true
	t.Cleanup(func() {
		SetExtenderNetworkClientEnabled(false)
		extenderNetworkClientConfigure = nil
		extenderNodeEnabled = false
		extenderProvideRoleEnabled = false
	})
}

// A production-shaped space, as the packet tunnel imports it: a main
// environment whose api, platform and extender names derive from the host
// name, on the suite's offline resolver. The host is a documentation name.
func scratchDeviceNewSpace(t *testing.T) *NetworkSpace {
	t.Helper()
	networkSpace := newNetworkSpace(
		context.Background(),
		*NewNetworkSpaceKey("space.example", "main"),
		NetworkSpaceValues{},
		t.TempDir(),
	)
	t.Cleanup(networkSpace.close)
	return networkSpace
}

// Key material as the packet tunnel reads it from its local state on a start
// after the first: a stored client key seed.
func scratchDeviceKeyMaterial(t *testing.T) *DeviceLocalKeyMaterial {
	t.Helper()
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	return NewDeviceLocalKeyMaterial(seed, nil, nil)
}

// A device on the iOS packet tunnel's settings, built as the tunnel builds
// it (NewDeviceLocalWithMemoryTarget, rpc off until SetRpcServer) with the
// mobile runtime's choices. Closed and joined at cleanup.
func scratchDeviceNewIosDevice(
	t *testing.T,
	networkSpace *NetworkSpace,
	keyMaterial *DeviceLocalKeyMaterial,
	configure func(settings *DeviceLocalSettings),
) *DeviceLocal {
	t.Helper()
	settings := scratchDeviceIosSettings()
	settings.EnableRpc = false
	settings.KeyMaterial = keyMaterial
	if configure != nil {
		configure(settings)
	}
	device, err := newDeviceLocalWithOverridesForPlatform(
		networkSpace,
		testingRefreshableJwtWithMarker(t, "scratch-device"),
		"ios-network-extension",
		"scratch-device-test",
		"0.0.0-0",
		NewId(),
		settings,
		connect.NewId(),
		true,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("device did not join: %v", err)
		}
	})
	return device
}

// Bytes in KiB with one decimal.
func scratchDeviceKib(byteCount float64) string {
	return fmt.Sprintf("%.1f KiB", byteCount/1024)
}

// Bytes in MiB with two decimals.
func scratchDeviceMib(byteCount float64) string {
	return fmt.Sprintf("%.2f MiB", byteCount/(1024*1024))
}
