package sdk

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	// "hash/fnv"
	"encoding/json"
	"flag"
	"math"

	// "math/big"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"time"

	// "strings"

	"github.com/urnetwork/glog/v2026"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
	"golang.org/x/crypto/nacl/box"
)

// note: publicly exported types must be fully contained in the `client` package tree
// the `gomobile` native interface compiler won't be able to map types otherwise
// a number of types (struct, function, interface) are redefined in `client`,
// somtimes in a simplified way, and then internally converted back to the native type
// examples:
// - fixed primitive arrays are not exportable. Use slices instead.
// - raw structs are not exportable. Use pointers to structs instead.
//   e.g. Id that is to be exported needs to be *Id
// - redefined primitive types are not exportable. Use type aliases instead.
// - arrays of structs are not exportable. See https://github.com/golang/go/issues/13445
//   use the "ExportableList" workaround from `gomobile.go`
// - exported names start with Get* and Set* to be compatible with target language features
//
// additionally, the entire bringyour.com/bringyour tree cannot be used because it pulls in the
// `warp` environment expectations, which is not compatible with the client lib

func init() {
	// Version is populated by the linker before package initialization. Stamp
	// the shared Connect core once so a device acting as an exit publishes the
	// actual SDK/app build rather than an empty provider identity.
	stampConnectBuildVersion()

	// gc pacing: the go soft memory limit (see SetMemoryLimit) is the
	// footprint backstop; gogc paces how often the collector runs below it.
	// The 24-MiB profile uses 25: the measured 20-MiB candidate's value of 10
	// held more than two MiB of unused headroom while collecting roughly every
	// 2.5 seconds during a low-throughput transfer, while 50 let a stalled H3
	// page reach 29.95 MiB. The aggregate packet gate, quiet reclaim, and
	// 32-MiB soft limit remain the burst backstops. Android and iOS deliberately
	// use the same value so the measurable Android surrogate does not hide iOS
	// allocator float. Desktop/server retains the runtime default.
	debug.SetGCPercent(gcPercentForPlatform(runtime.GOOS))

	initGlog()
}

func stampConnectBuildVersion() {
	connect.SetBuildVersion(Version)
}

func gcPercentForPlatform(goos string) int {
	switch goos {
	case "android", "ios":
		return 25
	default:
		return 100
	}
}

func initGlog() {
	// flag.Set("logtostderr", "true")
	flag.Set("alsologtostderr", "true")
	flag.Set("stderrthreshold", "INFO")
	flag.Set("v", "0")
	// unlike unix, the android/ios standard is for diagnostics to go to
	// stdout (redirectStderrForPlatform is a no-op on other platforms —
	// desktop consumers like sim-latency need stdout clean for data output)
	redirectStderrForPlatform()
}

// Bounds what a process's log directory keeps when a process starts
// (clearOldLogs).
//
// Retention counts processes, not files. A process that writes a warning or an
// error leaves three glog files (INFO, WARNING, ERROR), so a count of files
// lets a few short lives erase everything before them: on 2026-12-15 an iOS
// packet tunnel that was killed and restarted about 25 times in 18 minutes kept
// only its last two lives, and the logs of every earlier exit were gone from
// the user's export.
type logRetentionSettings struct {
	// The most processes whose files are kept, the newest first; the process
	// that starts is one of them. Non-positive keeps every process the byte
	// count allows.
	MaxProcessCount int
	// The most bytes the kept files take. The newest process is kept whatever
	// its size; an older one is kept only while the total stays within this.
	// Two directories (an ios app and its packet tunnel) together stay under
	// the 96 MiB one upload carries (uploadLogsMaxByteCount). Non-positive
	// keeps every process the count allows.
	MaxByteCount int64
}

func defaultLogRetentionSettings() *logRetentionSettings {
	return &logRetentionSettings{
		// a restart loop leaves a few small files a life; 12 lives keep the
		// minutes before the newest, and at most 36 files, under the 64 the
		// upload opens from another process (uploadLogsMaxOpenFileCount)
		MaxProcessCount: 12,
		// two 16 MiB glog files (setLogDirWithRoot) of a long life, beside the
		// newest
		MaxByteCount: 32 * 1024 * 1024,
	}
}

func clearOldLogs(logDir string) {
	clearOldLogsWithSettings(logDir, defaultLogRetentionSettings())
}

// Keeps the glog files of the newest processes of logDir, as settings bound
// them, and removes the rest. A glog file's name ends in the pid of the
// process that wrote it (<program>.<host>.<user>.log.<severity>.<time>.<pid>),
// so the files of one life share that suffix; a process is as new as its
// newest file. Other files in the directory (the go crash file, the exit
// diagnostics) are never touched.
func clearOldLogsWithSettings(logDir string, settings *logRetentionSettings) {
	files, err := os.ReadDir(logDir)
	if err != nil {
		glog.Errorf("Failed to read log directory %q: %v", logDir, err)
		return
	}

	type logProcess struct {
		paths     []string
		byteCount int64
		modTime   time.Time
	}
	processes := map[string]*logProcess{}
	fileCount := 0
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !(bytes.Contains([]byte(name), []byte(".log.INFO")) || bytes.Contains([]byte(name), []byte(".log.WARNING")) || bytes.Contains([]byte(name), []byte(".log.ERROR")) || bytes.Contains([]byte(name), []byte(".log.FATAL"))) {
			continue
		}
		path := filepath.Join(logDir, name)
		info, err := os.Stat(path)
		if err != nil {
			glog.Errorf("Failed to stat log file %q: %v", path, err)
			continue
		}
		fileCount += 1
		// the pid suffix; a name without one is a process of its own
		processKey := path
		if i := bytes.LastIndexByte([]byte(name), '.'); 0 <= i {
			if _, err := strconv.Atoi(name[i+1:]); err == nil {
				processKey = name[i+1:]
			}
		}
		process, ok := processes[processKey]
		if !ok {
			process = &logProcess{}
			processes[processKey] = process
		}
		process.paths = append(process.paths, path)
		process.byteCount += info.Size()
		if process.modTime.Before(info.ModTime()) {
			process.modTime = info.ModTime()
		}
	}

	glog.Infof("Found %d log files of %d processes in %q", fileCount, len(processes), logDir)

	// newest first
	orderedProcesses := []*logProcess{}
	for _, process := range processes {
		orderedProcesses = append(orderedProcesses, process)
	}
	slices.SortStableFunc(orderedProcesses, func(a *logProcess, b *logProcess) int {
		if c := b.modTime.Compare(a.modTime); c != 0 {
			return c
		}
		// a stable order for files written in the same instant
		return cmp.Compare(b.paths[0], a.paths[0])
	})

	// the kept processes are the newest, without a gap: once one is dropped,
	// every older one is too
	keptProcessCount := 0
	keptByteCount := int64(0)
	full := false
	for _, process := range orderedProcesses {
		if !full {
			full = 0 < keptProcessCount &&
				((0 < settings.MaxProcessCount && settings.MaxProcessCount <= keptProcessCount) ||
					(0 < settings.MaxByteCount && settings.MaxByteCount < keptByteCount+process.byteCount))
		}
		if !full {
			keptProcessCount += 1
			keptByteCount += process.byteCount
			continue
		}
		for _, path := range process.paths {
			if err := os.Remove(path); err != nil {
				glog.Errorf("Failed to remove old log file %q: %v", path, err)
			} else {
				glog.Infof("Removed old log file %q", path)
			}
		}
	}
}

// currentLogDir is the directory glog was last pointed at, guarded by
// currentLogDirMu because SetLogDir and GetLogDir are called from whatever
// thread the embedder happens to be on.
//
// glog.SetLogDir mutates only glog's internal logDirs/dirSet, never the
// log_dir flag, so that flag is not a readback path. Recording the directory
// here is what makes GetLogDir answerable at all: since the flag write was
// dropped from SetLogDir, reading the flag returned "" in every process,
// including the one that had just called SetLogDir.
var currentLogDirMu sync.Mutex
var currentLogDir string

func GetLogDir() string {
	currentLogDirMu.Lock()
	dir := currentLogDir
	currentLogDirMu.Unlock()
	if dir != "" {
		return dir
	}
	// fall back to an explicit --log_dir, for embedders that point glog at a
	// directory with the flag and never call SetLogDir
	if f := flag.Lookup("log_dir"); f != nil {
		return f.Value.String()
	}
	return ""
}

func FlushGlog() {
	glog.Flush()
}

func SetLogDir(logDir string) error {
	// the legacy single-directory configuration: after this call there is no
	// per-process root, so the recorded one is cleared rather than left naming
	// a directory glog is no longer writing under. A reader that enumerates
	// GetLogRoot would otherwise walk per-process directories this process has
	// abandoned and miss the one it is actually using.
	return setLogDirWithRoot(logDir, "")
}

// setLogDirWithRoot points glog at logDir and records logDir and root
// together, under one lock. They describe the same decision -- GetLogRoot must
// always name the parent of the directory GetLogDir names -- so nothing may
// update one without the other.
func setLogDirWithRoot(logDir string, root string) error {

	glog.SetMaxLogSize(1024 * 1024 * 16)
	err := glog.SetLogDir(logDir)
	if err != nil {
		glog.Infof("SetLogDir to %q failed: %v", logDir, err)
	} else {
		// only record a directory glog accepted. glog returns before touching
		// logDirs when it fails, so it keeps writing wherever it already was,
		// and GetLogDir has to keep naming that directory rather than this one.
		currentLogDirMu.Lock()
		currentLogDir = logDir
		currentLogRoot = root
		currentLogDirMu.Unlock()
		// a Go crash of this process lands beside its logs too (crash_output.go)
		if err := setGoCrashOutputDir(logDir, defaultGoCrashSettings()); err != nil {
			glog.Infof("[log]the go crash output stays on stderr only: %v", err)
		}
		// and the app's last Java crash joins its java crash file (java_crash.go)
		if err := takeJavaCrashPending(logDir, defaultJavaCrashSettings()); err != nil {
			glog.Infof("[log]the pending java crash record was not taken: %v", err)
		}
	}
	glog.Infof("New glog initialized")
	clearOldLogs(logDir)
	if err == nil {
		// how often this process kind started lately (process_starts.go)
		noteProcessStartOnce(logDir)
		// glog's files every second in the process's first seconds, so a
		// process killed then keeps its lines (startup_trace.go)
		startStartupGlogFlush()
	}

	return err
}

// currentLogRoot is the parent of the per-process log directories, recorded so
// a reader can enumerate every process's logs rather than only this process's.
// Empty when only the legacy SetLogDir was used. Guarded by currentLogDirMu,
// and always written together with currentLogDir.
var currentLogRoot string

// SetLogDirForProcess points glog at <root>/<processName> and records root.
//
// Each process gets its own subdirectory because clearOldLogs keeps the files
// of the newest processes in whatever directory it is handed: processes sharing one
// directory delete each other's history. On ios that is the app and the
// network extension, which both log. The subdirectory name is also a reliable
// label for which process wrote a file, rather than parsing it back out of
// glog's <program>.<host>.<user>.log.<SEVERITY>.<time>.<pid> names.
//
// When root cannot be used it falls back to a process-local directory under
// the os temp dir and returns nil -- logging must never be what breaks a
// launch. It returns a non-nil error only when processName is empty, which is
// a caller bug rather than an environment failure, or when neither directory
// can be opened for logging; in the latter case glog keeps its previous
// destination, and GetLogDir and GetLogRoot keep describing that destination.
// The directory actually in use is always readable back from GetLogDir.
func SetLogDirForProcess(root string, processName string) error {
	if processName == "" {
		return fmt.Errorf("log process name cannot be empty")
	}

	if root != "" {
		dir := filepath.Join(root, processName)
		if err := os.MkdirAll(dir, LocalStorageDirectoryPermissions); err == nil {
			if err := setLogDirWithRoot(dir, root); err == nil {
				return nil
			}
		}
	}

	// fall back to a process-local directory under the os temp dir, and record
	// its parent as the root so a reader still finds this process's files
	fallbackRoot := filepath.Join(os.TempDir(), "urnetwork-logs")
	fallbackDir := filepath.Join(fallbackRoot, processName)
	if err := os.MkdirAll(fallbackDir, LocalStorageDirectoryPermissions); err != nil {
		return err
	}
	return setLogDirWithRoot(fallbackDir, fallbackRoot)
}

// GetLogRoot returns the parent of the per-process log directories, or "" when
// only the legacy SetLogDir was used.
func GetLogRoot() string {
	currentLogDirMu.Lock()
	defer currentLogDirMu.Unlock()
	return currentLogRoot
}

// The glog verbosity levels this sdk exposes, named for the labels the apps
// show beside them: Default, Verbose and Trace at 0, 1 and 2.
//
// The names follow the ui rather than the other way round. A bug report
// quotes the word the user read on the screen, so a constant that disagreed
// with that label by one level would be read as the level below the one
// actually running -- exactly the direction that makes a log look emptier
// than it should.
//
// The `connect` package gates its diagnostics at V(1) and V(2) only (see its
// log.go logging convention), so this is the whole meaningful range -- and it
// is most of what that package has to say: close to half its log statements
// (roughly 290 of some 700) sit behind one of the two, and at level 0 none of
// them are written.
const (
	// LogVerbosityDefault is the level every process starts at: Info,
	// Warning and Error only -- abnormal behavior, backpressure and
	// connectivity timeouts, recoverable exits.
	LogVerbosityDefault = 0
	// LogVerbosityVerbose adds the V(1) key events, which is what a contract or
	// connection report needs: contract accounting ([contract] add, close,
	// expire, provide ping), send/receive and stream lifecycle ([s], [r],
	// [sm], [cr]), transport dial and handshake ([tls], [p2p], [peerconn],
	// [pt]), and multi-client window formation ([multi]).
	LogVerbosityVerbose = 1
	// LogVerbosityTrace adds the V(2) per-use-case detail on top: per-message
	// transfer and routing ([tr], [mrr], [mrw], [f%d], [r%d]), network and
	// control traffic ([net], [control]), and rtt samples ([rtt]). High volume
	// on a busy connection -- it is for reproducing one bug, not for running
	// on.
	LogVerbosityTrace = 2
)

// SetLogVerbosity sets THIS process's glog verbosity, and takes effect on the
// next log statement -- no restart.
//
// glog registers the -v flag as a flag.Value (glog_flags.go, flag.Var over
// Level), and V() re-reads the value on every call, so setting the flag at
// runtime is the supported way to change the level in a process that never
// parses a command line. TestLogVerbosityTakesEffectAtRuntime pins that.
//
// The level is clamped to LogVerbosityDefault..LogVerbosityTrace rather than
// rejected: `connect` only ever asks for V(1) and V(2), so a higher number is
// volume with nothing to show for it and a negative one is meaningless. The
// clamped value is what GetLogVerbosity then reports.
//
// This reaches only the calling process. On ios the transport runs in the
// network extension, which has its own glog state -- use
// Device.SetLogVerbosity, which sets both.
//
// Safe to call from any thread. It is exported to gomobile and to the C ABI,
// and inside the sdk both DeviceRemote.SetLogVerbosity and the restore a
// device runs at construction reach it off whatever goroutine the caller is
// on, so concurrent callers are ordinary rather than exotic.
func SetLogVerbosity(level int) error {
	return setLogVerbosityFlag(clampLogVerbosity(level))
}

// logVerbosityMu serializes writes to the -v flag, a sibling of
// currentLogDirMu and for the same reason: the flag package is not the
// concurrency-safe store it looks like.
//
// flag.Set records the value in flag.CommandLine.actual, an unsynchronized
// map, so two goroutines setting the level race on a map write -- which the go
// runtime can report as an unrecoverable fatal error rather than a data race
// it merely survives. Reads need no lock: GetLogVerbosity goes through glog's
// Level.String, an atomic load, and flag.Lookup only reads the formal map that
// registration froze.
var logVerbosityMu sync.Mutex

// setLogVerbosityFlag is the one write path for the -v flag, taking the level
// exactly as given. Callers that must honor the sdk's range clamp first -- see
// SetLogVerbosity. Restoring a level captured from GetLogVerbosity goes
// through here unclamped, so a -v an embedder set above LogVerbosityTrace on
// the command line comes back as what it was.
func setLogVerbosityFlag(level int) error {
	logVerbosityMu.Lock()
	defer logVerbosityMu.Unlock()
	return flag.Set("v", strconv.Itoa(level))
}

// GetLogVerbosity returns the verbosity THIS process is logging at.
//
// It reads the flag rather than a shadow copy, so it also reports a level an
// embedder set some other way, including a -v on the command line above
// LogVerbosityTrace -- what is reported is what V() will honor.
func GetLogVerbosity() int {
	f := flag.Lookup("v")
	if f == nil {
		return LogVerbosityDefault
	}
	level, err := strconv.Atoi(f.Value.String())
	if err != nil {
		return LogVerbosityDefault
	}
	return level
}

// applyPersistedLogVerbosity restores the level the user last chose into THIS
// process, and is what makes the setting survive the reconnect that the bug
// being captured usually needs. Every process that starts a device runs
// initGlog first, which resets the level to 0.
//
// A nil localState (a network space with no local storage), or one with no
// level ever written, leaves the process at whatever it is already logging at
// -- restoring is for a level the user chose, and must not clear one an
// embedder set another way.
//
// It reports the restored level and whether one was written at all. The app
// side needs the difference: this local state is the app process's own, and a
// level found in it still has to be replayed to the device process, which
// keeps a separate one. See DeviceRemote.SetLogVerbosity.
func applyPersistedLogVerbosity(localState *LocalState, log connect.Logger) (int, bool) {
	if localState == nil {
		return LogVerbosityDefault, false
	}
	level, ok := localState.logVerbosityIfSet()
	if !ok {
		return LogVerbosityDefault, false
	}
	if err := SetLogVerbosity(level); err != nil && log != nil {
		log.Infof("[device]restore log verbosity %d err = %s\n", level, err)
	}
	return level, true
}

func clampLogVerbosity(level int) int {
	if level < LogVerbosityDefault {
		return LogVerbosityDefault
	}
	if LogVerbosityTrace < level {
		return LogVerbosityTrace
	}
	return level
}

// Control-plane address family policy.
//
// Plain ints rather than a named type: gomobile binds these as constants that
// Swift and Kotlin read directly, and a named Go int type crosses the binding
// as an opaque wrapper the ui cannot compare against a literal.
const (
	// Use whatever the platform's dual-stack resolution and Happy Eyeballs
	// choose, and route around a family this process has proven fails after
	// connecting.
	IpFamilyPolicyAuto = 0
	// Control-plane dials use IPv4 only.
	IpFamilyPolicyForce4 = 1
	// Control-plane dials use IPv6 only.
	IpFamilyPolicyForce6 = 2
)

// SetControlIpFamilyPolicy sets the address family THIS process uses for
// control-plane dials: the api, the platform control websocket, and the h3
// transport's name resolution. It does not affect tunnelled user traffic,
// which is dual-stack: each flow carries the family of its own packets, and
// which families a provider can egress is discovered per provider (see
// IPV6.md in the connect repo and ip_family.go here).
//
// This process only. On ios the api dial happens in the packet tunnel
// extension whenever the tunnel is up, so a value set here reaches that
// process through Device.SetControlIpFamilyPolicy -- see device_rpc.go. It is
// not persisted here either; NetworkSpace.SetControlIpFamilyPolicy is the
// entry point that both sets and records.
//
// An out-of-range value is Auto rather than an error, so a value written by a
// newer build and read by an older one degrades to the default behavior.
func SetControlIpFamilyPolicy(policy int) {
	connect.SetControlIpFamilyPolicy(connect.IpFamilyPolicy(clampIpFamilyPolicy(policy)))
}

// GetControlIpFamilyPolicy returns the policy THIS process is dialing under.
//
// The policy ALONE: a family this process demoted on its own after a proven
// failure is reported by GetControlIpFamilyStatus and never here, so a ui row
// round-trips exactly what was set.
func GetControlIpFamilyPolicy() int {
	return int(connect.ControlIpFamilyPolicy())
}

// GetControlIpFamilyStatus describes any family this process has demoted, and
// is empty when there is none. For the developer ui's detail line: without it
// Auto looks identical whether the heuristic has fired or not.
func GetControlIpFamilyStatus() string {
	return connect.ControlFamilyStatus()
}

func clampIpFamilyPolicy(policy int) int {
	switch policy {
	case IpFamilyPolicyForce4, IpFamilyPolicyForce6:
		return policy
	}
	return IpFamilyPolicyAuto
}

// applyPersistedControlIpFamilyPolicy restores the policy the user last chose
// into THIS process, and reports whether there was one.
//
// Called from NetworkSpaceManager (see restoreControlIpFamilyPolicyOnce), NOT
// from the Device constructors where applyPersistedLogVerbosity is called. The
// login api call is made before any Device exists, and for a user whose ipv6
// path is broken that is the call they are stuck on -- restoring at Device
// construction would leave the setting inert for exactly the request it was
// set to fix.
//
// Once per manager, from the space the manager is bound to. The runtime policy
// is process-global while the persisted copy is per-space, so restoring from
// every space the manager constructs would let the last one built win over the
// active one.
//
// A nil localState (a network space with no local storage), or one with no
// policy ever written, leaves the process dialing under whatever it already
// had.
func applyPersistedControlIpFamilyPolicy(localState *LocalState, log connect.Logger) (int, bool) {
	if localState == nil {
		return IpFamilyPolicyAuto, false
	}
	policy, ok := localState.controlIpFamilyPolicyIfSet()
	if !ok {
		return IpFamilyPolicyAuto, false
	}
	SetControlIpFamilyPolicy(policy)
	if log != nil {
		log.Infof("[family]restore policy=%d\n", clampIpFamilyPolicy(policy))
	}
	return clampIpFamilyPolicy(policy), true
}

// SetMemoryLimit tunes the sdk to a process memory budget. the app-facing
// process-level knob:
//   - bounds the global message pool free lists to a sixteenth of the budget,
//     the same rule on every platform (setMessagePoolsForMemoryLimit)
//   - scales the remaining memory-dominant connect defaults (receive
//     windows, socket buffers, cache bounds) for objects constructed after
//     this call
//   - sets the go runtime soft memory limit
//
// call this at process start. It deliberately does NOT size per-device
// memory: each DeviceLocal's target is passed explicitly where the device
// is created, so a multi-device process bounds every device independently.
//
// The limit it sets is the device's own: a process that hands the sdk its
// limit here runs one device under it, as the phone and desktop apps do, and
// that device's memory brake keeps its transfer root under the measured
// headroom after its startup window too (memory_brake_headroom.go). A host of
// many devices sets the Go limit itself (runtime/debug.SetMemoryLimit), and
// its devices cap their roots in their startup windows only.
func SetMemoryLimit(limit int64) {
	appMemoryLimitByteCount.Store(limit)
	setMessagePoolsForMemoryLimit(limit)
	// Pre-warm a bounded part of the packet class so the first traffic burst
	// skips the cold allocation storm. Mobile retains 256 KiB; desktop/server
	// preserve the historical 1 MiB.
	// Startup only — the pressure path (FreeMemory) deliberately leaves pools
	// cold.
	if mobileRuntime() {
		connect.WarmMessagePoolsTo(mobilePacketPoolWarmByteCount)
	} else {
		connect.WarmMessagePools()
	}
	connect.SetMemoryBudget(limit)
	debug.SetMemoryLimit(limit)
	startMobileIdleMemoryTrimmer()
}

// The message pools' part of the process budget, and what SetMemoryLimit
// sizes them to: their free lists together retain at most a sixteenth of the
// limit (connect ResizeMessagePoolsForMemoryBudget), 2 MiB at the iOS packet
// tunnel's 32 MiB, 4 MiB at Android's 64 MiB and 24 MiB at the macOS
// tunnel's 384 MiB, split among the size classes by what the transfer path
// takes in a start's burst. The same rule on every platform: the budget is the
// only difference.
//
// Pool retention is live heap the go soft limit counts, and no device ledger
// charges it: the startup brake counts it as untracked memory against its
// headroom (memory_brake_headroom.go), and the rest of the limit backs the
// device targets, each set where its device is created (see
// DeviceLocalSettings.MemoryTargetByteCount and NewDeviceLocalWithMemoryTarget).
// The caps only need to cover the in-flight high-water: oversized caps squeeze
// the collector into assist mode near the limit (measured as an ios throughput
// regression at 22 MB of caps), and undersized ones drop every root a burst
// returns past them. Until 2026-12-17 the generic split gave the pools 14 of 34
// parts of the limit (41%) and mobile capped them at 256 KiB of packet classes
// and 512 KiB of large classes, which the 4- and 8-KiB floors took whole: at
// 32/32 the 12-KiB class kept no free list, so each coalesced 8-frame Pack
// received dropped a fresh 12-KiB root (sdk memory_bound_scratch_transfer_test.go).
//
// Returns the bytes the pools may retain.
func setMessagePoolsForMemoryLimit(limit int64) ByteCount {
	return connect.ResizeMessagePoolsForMemoryBudget(ByteCount(limit))
}

// SetMessagePoolMemoryTargets bounds the global message pool free lists:
// packetPoolByteCount is split between the 256-byte small/control and 2048-byte
// full-MTU packet classes, and largeObjectPoolByteCount is split evenly among
// the larger size classes.
// The pools are the process-global complement to the per-device memory
// target (DeviceLocalSettings.MemoryTargetByteCount). Applies live.
func SetMessagePoolMemoryTargets(
	packetPoolByteCount int64,
	largeObjectPoolByteCount int64,
) {
	connect.ResizeMessagePools(packetPoolByteCount, largeObjectPoolByteCount)
}

// SetEgressInterfaceIndex binds the sdk's outbound sockets to the given
// physical network interface indices (IPv4 and IPv6), so that when this process
// provides a VPN tunnel its own platform and provider connections do not loop
// back into that tunnel. Pass 0 for a family to leave it unbound. This is the
// Windows self-exclusion mechanism (R1) and the macOS controlled-peer
// acceptance mechanism; it is a no-op on other platforms, where the OS handles
// self-exclusion. The Windows service updates these on every network change.
func SetEgressInterfaceIndex(index4 int, index6 int) {
	connect.SetEgressInterfaceIndex(uint32(index4), uint32(index6))
}

// NetworkChanged reports a host network path change to a process that holds no
// DeviceLocal -- the Windows app, whose service owns the tunnel -- so the
// process's own API connections drop their pooled sockets and re-dial over the
// new path instead of stalling on the old one until a timeout. A process with
// a DeviceLocal calls DeviceLocal.NetworkChanged, which also does this.
func NetworkChanged() {
	connect.NetworkChanged()
}

// Reports the country of the mobile network this device is on: Android's
// TelephonyManager.networkCountryIso while the default network is cellular,
// and "" on Wi-Fi or any other network whose country the platform does not
// report. The code is ISO 3166-1 alpha-2 in either case; anything else clears
// it. Apps call it on every default network change, and once at startup
// before the network space manager is built, so the first dials of every space
// already have it.
//
// It never leaves the process. It is the fallback for the extender hint's
// country, which picks the spoof list extender dials front with: while the
// hint endpoint cannot be reached -- on a whitelist-only mobile network no
// URnetwork address is routable -- the extender dials still draw their outer
// names from the list of the country the device is in (connect
// ExtenderDirectory.SpoofCountryCode). One value for the process, applied in
// place to every running space from its next extender dial.
//
// This process only: on ios the extender dials of a connected tunnel happen
// in the packet tunnel extension, which this does not reach.
func SetNetworkCountryCode(countryCode string) {
	connect.SetNetworkCountryCode(countryCode)
}

// FreeMemory drops recoverable memory in response to host memory pressure.
// Calls closer together than freeMemorySettings.MinInterval are coalesced
// into the release before them (memoryRelease): a host calls it from the
// OS's memory pressure callback, which iOS sends tens of times a second while
// the packet tunnel sits at its warning line.
func FreeMemory() {
	coalescedCount, admitted := processMemoryRelease.admit(time.Now())
	if !admitted {
		return
	}
	startTime := time.Now()
	totalByteCountBefore := runtimeTotalByteCount()
	// drop recoverable caches (resolver caches, pooled DoH connections, affinity maps)
	// before releasing the pools and returning free spans to the OS
	connect.ShedMemory()
	connect.ClearMessagePools()
	debug.FreeOSMemory()
	glog.Infof(
		"[mem]free memory %.1fmib -> %.1fmib (%dms, %d coalesced)",
		float64(totalByteCountBefore)/float64(1024*1024),
		float64(runtimeTotalByteCount())/float64(1024*1024),
		time.Since(startTime)/time.Millisecond,
		coalescedCount,
	)
}

// Tunes how often FreeMemory releases.
type freeMemorySettings struct {
	// The least time between two releases. On 2026-11-13 an iOS packet
	// tunnel near its 40-MiB warning line got 349 releases in 19 minutes, up
	// to 42 in one second. Each one forced a full collection (11-17ms) that
	// freed little the one before had not, and shed the tunnel's DNS
	// answers, its pooled DoH connections and its affinity maps, so the
	// lookups and flows after it started cold. 30s lets the first warning of
	// a burst release everything and a pressure that lasts release again,
	// twice a minute instead of tens of times a second; the releases after
	// the first freed about 0.15 MiB each. Non-positive releases on every
	// call.
	MinInterval time.Duration
}

func defaultFreeMemorySettings() *freeMemorySettings {
	return &freeMemorySettings{
		MinInterval: 30 * time.Second,
	}
}

// Admits FreeMemory's releases. Safe for concurrent use.
type memoryRelease struct {
	settings *freeMemorySettings

	stateLock       sync.Mutex
	lastReleaseTime time.Time
	// calls coalesced since the last release
	coalescedCount int
}

func newMemoryRelease(settings *freeMemorySettings) *memoryRelease {
	return &memoryRelease{
		settings: settings,
	}
}

// the process's releases: the memory and the caches FreeMemory sheds are the
// process's
var processMemoryRelease = newMemoryRelease(defaultFreeMemorySettings())

// Returns whether a release runs now, and how many calls were coalesced
// since the last one that did.
func (self *memoryRelease) admit(now time.Time) (coalescedCount int, admitted bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < self.settings.MinInterval && !self.lastReleaseTime.IsZero() && now.Sub(self.lastReleaseTime) < self.settings.MinInterval {
		self.coalescedCount += 1
		return 0, false
	}
	coalescedCount = self.coalescedCount
	self.coalescedCount = 0
	self.lastReleaseTime = now
	return coalescedCount, true
}

// TrimMemory rebuilds burst-sized message-pool free lists as their warm reuse
// set and returns the old spans to the OS. Clearing before collection and
// warming afterward matters: retaining an arbitrary subset of burst buffers
// can pin sparsely occupied allocator spans even when their byte sum is small.
// Unlike FreeMemory, this preserves resolver/connection/affinity caches and
// every pool's configured capacity. Hosts may use it after a verified
// traffic-quiescent interval; active and in-flight buffers are never affected.
func TrimMemory() {
	trimMemory(true)
}

// A forced collection has a latency and battery cost. Automatic maintenance
// therefore rebuilds allocator spans only after at least one additional MiB
// accumulated above the warm set. Smaller idle refills are still pruned from
// the free lists, but normal GC can reclaim them; explicit host pressure always
// forces release.
const automaticIdleMemoryRebuildMinDroppedByteCount ByteCount = 1024 * 1024

// trimMemory returns the bytes dropped by a material pool rebuild. Automatic
// idle maintenance skips the forced collection when the pools are already warm
// or only trivially above it; an explicit host request still forces release so
// it has deterministic pressure semantics.
func trimMemory(force bool) ByteCount {
	warmByteCount := ByteCount(1024 * 1024)
	if mobileRuntime() {
		warmByteCount = mobilePacketPoolWarmByteCount
	}
	return rebuildMessagePools(force, warmByteCount)
}

func rebuildMessagePools(force bool, warmByteCount ByteCount) ByteCount {
	startTime := time.Now()
	totalByteCountBefore := runtimeTotalByteCount()
	// This first decay is a cheap no-op test for automatic maintenance. If an
	// idle high-water exists, clear all remaining free-list references so the
	// collector can release whole spans rather than leaving sparse survivors.
	droppedByteCount := connect.TrimMessagePoolsTo(warmByteCount)
	if !force && droppedByteCount < automaticIdleMemoryRebuildMinDroppedByteCount {
		return 0
	}
	retainedBefore := connect.GetMessagePoolAggregateStats().RetainedByteCount
	connect.ClearMessagePools()
	debug.FreeOSMemory()
	connect.WarmMessagePoolsTo(warmByteCount)
	retainedAfter := connect.GetMessagePoolAggregateStats().RetainedByteCount
	droppedByteCount += max(ByteCount(0), retainedBefore-retainedAfter)
	glog.Infof(
		"[mem]rebuild idle pools %.1fmib -> %.1fmib dropped=%.1fmib (%dms)",
		float64(totalByteCountBefore)/float64(1024*1024),
		float64(runtimeTotalByteCount())/float64(1024*1024),
		float64(droppedByteCount)/float64(1024*1024),
		time.Since(startTime)/time.Millisecond,
	)
	return droppedByteCount
}

func MessagePoolGet(n int) []byte {
	b := connect.MessagePoolGet(n)
	// return b[:cap(b)]
	return b
}

func MessagePoolGetRaw(n int) []byte {
	b := connect.MessagePoolGet(n)
	return b[:cap(b)]
}

func MessagePoolReturn(b []byte) {
	connect.MessagePoolReturn(b)
}

// this value is set via the linker, e.g.
// -ldflags "-X github.com/urnetwork/sdk.Version=$WARP_VERSION-$WARP_VERSION_CODE"
//
// MUST stay a `var`. `-X` only sets string *variables* declared uninitialized
// or initialized to a constant expression — against a `const` it is silently a
// no-op, and every build reports "". This was a const until 2026-08-05, so
// `urnet_version()` had always returned the empty string despite the flag being
// passed. Verified by rebuilding with -X set and reading it back.
//
// The var/const distinction also changes the SHAPE of the gomobile binding.
// gomobile binds a package-level var as an accessor pair rather than a
// constant, so the bound call sites had to change with it:
//
//	as const:  apple `SdkVersion`      · android `Sdk.Version`
//	as var:    apple `SdkVersion()`    · android `Sdk.getVersion()`
//
// Do NOT add a hand-written `func GetVersion()` alongside this — gobind already
// emits `Java_com_bringyour_sdk_Sdk_getVersion` for the var, and the extra func
// collides with it ("redefinition of ...Sdk_getVersion") and breaks
// build_android. The cgo C ABI is unaffected either way: exports_core.go reads
// the var directly at runtime.
var Version string = "2026.12.31+1139544630"

type Id struct {
	id [16]byte
	// store this on the object to support gomobile "equals" and "hashCode"
	IdStr string
}

func newId(id [16]byte) *Id {
	return &Id{
		id:    id,
		IdStr: encodeUuid(id),
	}
}

func NewId() *Id {
	return newId(connect.NewId())
}

func IdFromBytes(idBytes []byte) (*Id, error) {
	if len(idBytes) != 16 {
		return nil, fmt.Errorf("Id bytes must be length 16")
	}
	return newId([16]byte(idBytes)), nil
}

func RequireIdFromBytes(idBytes []byte) *Id {
	id, err := IdFromBytes(idBytes)
	if err != nil {
		panic(err)
	}
	return id
}

func ParseId(src string) (*Id, error) {
	dst, err := parseUuid(src)
	if err != nil {
		return nil, err
	}
	return newId(dst), nil
}

func (self *Id) Bytes() []byte {
	return self.id[:]
}

func (self *Id) String() string {
	return self.IdStr
}

/*
func (self *Id) StringForConsole() string {
	// the macOS console shows <private> for ids which makes them hard to debug
	// https://mjtsai.com/blog/2019/11/21/catalinas-log-cant-be-unprivatised/
	// note this can be decoded with `echo -n "obase=16;<id>" | bc | xxd -r -p`
	i := &big.Int{}
	i.SetBytes([]byte(self.String()))
	return i.Text(10)
}
*/

func (self *Id) Cmp(b *Id) int {
	for i, v := range self.id {
		if v < b.id[i] {
			return -1
		}
		if b.id[i] < v {
			return 1
		}
	}
	return 0
}

func (self *Id) toConnectId() connect.Id {
	return self.id
}

func (self *Id) MarshalJSON() ([]byte, error) {
	var buf [16]byte
	copy(buf[0:16], self.id[0:16])
	var buff bytes.Buffer
	buff.WriteByte('"')
	buff.WriteString(encodeUuid(buf))
	buff.WriteByte('"')
	b := buff.Bytes()
	// gmLog("MARSHAL ID TO: %s", string(b))
	return b, nil
}

func (self *Id) UnmarshalJSON(src []byte) error {
	if len(src) != 38 {
		return fmt.Errorf("invalid length for UUID: %v", len(src))
	}
	buf, err := parseUuid(string(src[1 : len(src)-1]))
	if err != nil {
		return err
	}
	self.id = buf
	self.IdStr = encodeUuid(buf)
	return nil
}

// Android support

// func (self *Id) IdEquals(b *Id) bool {
// 	if b == nil {
// 		return false
// 	}
// 	return self.id == b.id
// }

// func (self *Id) IdHashCode() int32 {
// 	h := fnv.New32()
// 	h.Write(self.id[:])
// 	return int32(h.Sum32())
// }

// parseUuid converts a string UUID in standard form to a byte array.
func parseUuid(src string) (dst [16]byte, err error) {
	switch len(src) {
	case 36:
		src = src[0:8] + src[9:13] + src[14:18] + src[19:23] + src[24:]
	case 32:
		// dashes already stripped, assume valid
	default:
		// assume invalid.
		return dst, fmt.Errorf("cannot parse UUID %v", src)
	}

	buf, err := hex.DecodeString(src)
	if err != nil {
		return dst, err
	}

	copy(dst[:], buf)
	return dst, err
}

// The canonical text form, lowercase hex in 8-4-4-4-12 groups, as
// fmt's %x-%x-%x-%x-%x of the five byte ranges writes it. Encoded in place,
// it allocates only the string: the contract stats tracker encodes ids for
// every contract on every stats epoch, where fmt allocated each boxed slice,
// its buffer and the string.
func encodeUuid(src [16]byte) string {
	var dst [36]byte
	encodeUuidTo(&dst, src)
	return string(dst[:])
}

// The canonical text form (encodeUuid) written into dst, allocating nothing:
// for a caller that hashes the text rather than keeping it
// (logRedactor.idToken).
func encodeUuidTo(dst *[36]byte, src [16]byte) {
	hex.Encode(dst[0:8], src[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], src[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], src[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], src[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], src[10:16])
}

type TransferPath struct {
	SourceId      *Id
	DestinationId *Id
	StreamId      *Id
}

func NewTransferPath(sourceId *Id, destinationId *Id, streamId *Id) *TransferPath {
	return &TransferPath{
		SourceId:      sourceId,
		DestinationId: destinationId,
		StreamId:      streamId,
	}
}

func fromConnect(path connect.TransferPath) *TransferPath {
	return &TransferPath{
		SourceId:      newId(path.SourceId),
		DestinationId: newId(path.DestinationId),
		StreamId:      newId(path.StreamId),
	}
}

func (self *TransferPath) toConnect() connect.TransferPath {
	path := connect.TransferPath{}
	if self.SourceId != nil {
		path.SourceId = connect.Id(self.SourceId.id)
	}
	if self.DestinationId != nil {
		path.DestinationId = connect.Id(self.DestinationId.id)
	}
	if self.StreamId != nil {
		path.StreamId = connect.Id(self.StreamId.id)
	}
	return path
}

type ProvideMode = int

const (
	ProvideModeNone             int = int(protocol.ProvideMode_None)
	ProvideModeNetwork          int = int(protocol.ProvideMode_Network)
	ProvideModeFriendsAndFamily int = int(protocol.ProvideMode_FriendsAndFamily)
	ProvideModePublic           int = int(protocol.ProvideMode_Public)
	ProvideModeStream           int = int(protocol.ProvideMode_Stream)
)

type LocationType = string

const (
	LocationTypeCountry string = "country"
	LocationTypeRegion  string = "region"
	LocationTypeCity    string = "city"
)

type ProvideControlMode = string

const (
	ProvideControlModeNever  string = "never"
	ProvideControlModeAlways string = "always"
	ProvideControlModeAuto   string = "auto"
	ProvideControlModeManual string = "manual"
	// the private provider: the provider is always on, but provides ONLY to
	// same-network peers (Network provide mode) — never publicly
	ProvideControlModeNetwork string = "network"
)

type ProvideNetworkMode = string

const (
	ProvideNetworkModeWiFi string = "wifi"
	ProvideNetworkModeAll  string = "all" // allow providing on wifi and cell networks
)

type ByteCount = int64

type NanoCents = int64

func UsdToNanoCents(usd float64) NanoCents {
	return NanoCents(math.Round(usd * float64(1000000000)))
}

func NanoCentsToUsd(nanoCents NanoCents) float64 {
	return float64(nanoCents) / float64(1000000000)
}

type NanoPoints = int64

// 1 point = 1_000_000 nano points

func PointsToNanoPoints(points float64) NanoPoints {
	return NanoPoints(math.Round(float64(points) * 1_000_000))
}

func NanoPointsToPoints(nanoPoints NanoPoints) float64 {
	return math.Round(float64(nanoPoints) / 1_000_000)
}

// merged location and location group
type ConnectLocation struct {
	ConnectLocationId *ConnectLocationId `json:"connect_location_id,omitempty"`
	Name              string             `json:"name,omitempty"`

	ProviderCount int32 `json:"provider_count,omitempty"`
	Promoted      bool  `json:"promoted,omitempty"`
	MatchDistance int32 `json:"match_distance,omitempty"`

	LocationType LocationType `json:"location_type,omitempty"`

	City        string `json:"city,omitempty"`
	Region      string `json:"region,omitempty"`
	Country     string `json:"country,omitempty"`
	CountryCode string `json:"country_code,omitempty"`

	CityLocationId    *Id `json:"city_location_id,omitempty"`
	RegionLocationId  *Id `json:"region_location_id,omitempty"`
	CountryLocationId *Id `json:"country_location_id,omitempty"`

	Stable        bool `json:"stable"`
	StrongPrivacy bool `json:"strong_privacy"`

	// NetworkPeer marks this location as one of the user's own trusted network
	// peers (selected from the network peers list). Such a connection egresses
	// under ProvideMode_Network. This is explicit state set by the caller — a
	// fixed client id alone does not imply a trusted peer (it can be a public exit).
	NetworkPeer bool `json:"network_peer,omitempty"`

	// ExtenderIp pins a stayed-on exit to the extender that carried it
	// (EXTENDER.md K10): with a client id, the exit is reached through this
	// extender address alone, over H1, and waits for it while it is down. Empty
	// is no pin; a location without a client id never carries one. Set it only
	// against a device that reports GetSupportsExtenderPin.
	ExtenderIp string `json:"extender_ip,omitempty"`

	// ExcludeLocationIds are the places this connection's picks avoid: the
	// user's excluded exit locations as they stood when the connection was
	// made (ConnectViewController.Connect sets them, LocalState holds the
	// list). A provider located in one of them is not used, unless the pick
	// is that place itself or lies inside it, since an explicit pick wins
	// (exit_location_exclusion.go). nil or empty excludes nothing; a device
	// older than the field drops it and uses every provider.
	ExcludeLocationIds *IdList `json:"exclude_location_ids,omitempty"`
}

func (self *ConnectLocation) IsGroup() bool {
	return self.ConnectLocationId.IsGroup()
}

func (self *ConnectLocation) IsDevice() bool {
	return self.ConnectLocationId.IsDevice()
}

func (self *ConnectLocation) ToRegion() *ConnectLocation {
	return &ConnectLocation{
		ConnectLocationId: self.ConnectLocationId,
		Name:              self.Region,

		ProviderCount: self.ProviderCount,
		Promoted:      false,
		MatchDistance: 0,

		LocationType: LocationTypeRegion,

		City:        "",
		Region:      self.Region,
		Country:     self.Country,
		CountryCode: self.CountryCode,

		CityLocationId:    nil,
		RegionLocationId:  self.RegionLocationId,
		CountryLocationId: self.CountryLocationId,
	}
}

func (self *ConnectLocation) ToCountry() *ConnectLocation {
	return &ConnectLocation{
		ConnectLocationId: self.ConnectLocationId,
		Name:              self.Country,

		ProviderCount: self.ProviderCount,
		Promoted:      false,
		MatchDistance: 0,

		LocationType: LocationTypeCountry,

		City:        "",
		Region:      "",
		Country:     self.Country,
		CountryCode: self.CountryCode,

		CityLocationId:    nil,
		RegionLocationId:  nil,
		CountryLocationId: self.CountryLocationId,
	}
}

func (self *ConnectLocation) Equals(b *ConnectLocation) bool {
	if b == nil {
		return false
	}
	if self.ConnectLocationId == nil || b.ConnectLocationId == nil {
		return self.ConnectLocationId == nil && b.ConnectLocationId == nil
	}
	return self.ConnectLocationId.Cmp(b.ConnectLocationId) == 0
}

// merged location and location group
type ConnectLocationId struct {
	// if set, the location is a direct connection to another device
	ClientId        *Id  `json:"client_id,omitempty"`
	LocationId      *Id  `json:"location_id,omitempty"`
	LocationGroupId *Id  `json:"location_group_id,omitempty"`
	BestAvailable   bool `json:"best_available,omitempty"`
}

func (self *ConnectLocationId) IsGroup() bool {
	return self.LocationGroupId != nil
}

func (self *ConnectLocationId) IsDevice() bool {
	return self.ClientId != nil
}

func (self *ConnectLocationId) Cmp(b *ConnectLocationId) int {
	// - direct
	// - group
	if b == nil {
		return -1
	}
	if self.ClientId != nil && b.ClientId != nil {
		if c := self.ClientId.Cmp(b.ClientId); c != 0 {
			return c
		}
	} else if self.ClientId != nil {
		return -1
	} else if b.ClientId != nil {
		return 1
	}

	if self.LocationGroupId != nil && b.LocationGroupId != nil {
		if c := self.LocationGroupId.Cmp(b.LocationGroupId); c != 0 {
			return c
		}
	} else if self.LocationGroupId != nil {
		return -1
	} else if b.LocationGroupId != nil {
		return 1
	}

	if self.LocationId != nil && b.LocationId != nil {
		if c := self.LocationId.Cmp(b.LocationId); c != 0 {
			return c
		}
	} else if self.LocationId != nil {
		return -1
	} else if b.LocationId != nil {
		return 1
	}

	if self.BestAvailable != b.BestAvailable {
		if self.BestAvailable {
			return -1
		} else {
			return 1
		}
	}

	return 0
}

func (self *ConnectLocationId) String() string {
	jsonBytes, err := json.Marshal(self)
	if err != nil {
		panic(err)
	}
	return string(jsonBytes)
}

// One provider-mode secret. JSON preserves binary bytes without changing the
// existing Go fields or gob representation.
type ProvideSecretKey struct {
	ProvideMode int `json:"provide_mode"`
	// Raw bytes, not UTF-8 text. Forward opaque native lists or use the device's
	// SaveProvideSecretKeys; NSString/jstring extraction can lose these bytes.
	ProvideSecretKey string `json:"provide_secret_key"`
}

type WindowType = string

const (
	// no fixed window type: traffic balances across the window types and the
	// window size settings are ignored, but for Fixed IP, a window of exactly
	// one exit (IsFixedIpPerformanceProfile). The default profile's window
	// type (DefaultPerformanceProfile).
	WindowTypeAuto    string = "auto"
	WindowTypeQuality string = "quality"
	WindowTypeSpeed   string = "speed"
)

// a profile with window type auto (or unset) uses the default "auto" mode.
// The orthogonal settings (`AllowDirect`, `PostQuantumEncryption`) apply in
// every mode. On an app device no profile means the default profile
// (DefaultPerformanceProfile); a hosted device keeps no profile, which runs
// auto without post-quantum encryption.
type PerformanceProfile struct {
	WindowType WindowType          `json:"window_type"`
	WindowSize *WindowSizeSettings `json:"window_size"`
	// setting this to true exposes the real source IP to the provider
	AllowDirect bool `json:"allow_direct"`
	// enable the post-quantum e2e sessions to providers. Required when set:
	// a provider that cannot seal the session is skipped, never used in
	// plaintext at this layer, and discovery and the location list hold only
	// providers that negotiate it. On by default (DefaultPerformanceProfile);
	// unset, no session is opened to the provider. A hosted device always
	// runs it unset (DeviceLocal.hostedSafePerformanceProfile).
	PostQuantumEncryption bool `json:"post_quantum_encryption"`

	// The user's advanced provider settings (advanced_provider_settings.go),
	// as LocalState.BuildPerformanceProfile puts them on the profile it builds.
	// Each zero value is the behavior before the settings existed.

	// Auto only: the most providers its windows keep, the user's chosen most
	// (LocalState.SetMaxProviders). The device applies the smaller of it and
	// its carrier capacity (publicH3WindowSizeLimitWithLock) as the window
	// size limit. 0 keeps Auto's own sizes. Web and Streaming carry their
	// counts in WindowSize and ignore it.
	AutoWindowSizeLimit int `json:"auto_window_size_limit,omitempty"`
	// Every exit must be a home internet connection: discovery asks
	// find-providers2 for exit class "residential" (UR Pro). There is no
	// fallback to other exits (server HOSTED-PROXY-RESIDENTIAL-LOCK.md §3.5).
	ResidentialOnly bool `json:"residential_only,omitempty"`
	// One mobile carrier's id, as the carrier list gives it: discovery asks
	// find-providers2 for exits on that carrier. "" is any carrier.
	CarrierId string `json:"carrier_id,omitempty"`
	// Fixed IP only: the exit or place the window falls back to while its
	// fixed exit is offline. nil is none. Unique IP has no backup: the device
	// keeps its unique exit (device_local_unique_exit.go).
	FixedIpBackup *FixedIpBackupSpec `json:"fixed_ip_backup,omitempty"`
	// The device exits through a unique exit: one provider whose exit IP no
	// other device of the network holds (POST /network/client-exit, UR Pro),
	// for a destination that is a place. ResidentialOnly is its exit class;
	// the carrier does not apply (device_local_unique_exit.go).
	UniqueIp bool `json:"unique_ip,omitempty"`
	// The user's opt-out of nearby locations (LocalState.SetUseNearbyLocations):
	// every request to find-providers2 is strict, so a chosen city or region
	// without a provider is never answered from its region or country. Unset,
	// as in every profile before the option, it may be.
	StrictLocation bool `json:"strict_location,omitempty"`
}

// Fixed IP's backup as a profile carries it to the device: one of its ids, in
// the uuid string form, so the profile crosses the device rpc as it is.
type FixedIpBackupSpec struct {
	// an exit: one member's device
	ClientId string `json:"client_id,omitempty"`
	// a country, region or city
	LocationId string `json:"location_id,omitempty"`
	// a collection
	LocationGroupId string `json:"location_group_id,omitempty"`
}

// Post-quantum encryption in the default profile (DefaultPerformanceProfile):
// on (owner, 2026-11-24). A constant, so an app's connect options can start
// from it before the device or the saved profile answers without calling
// into the sdk (gomobile binds it as a compile-time constant).
const DefaultPostQuantumEncryption bool = true

// The profile of a device the user has not configured: auto, with
// post-quantum encryption on. A new install starts with it, a profile saved
// before the default changed loads with post-quantum on, once
// (performanceProfileRecord), and on an app device setting no profile
// restores it. A new instance on every call.
func DefaultPerformanceProfile() *PerformanceProfile {
	return &PerformanceProfile{
		WindowType:            WindowTypeAuto,
		PostQuantumEncryption: DefaultPostQuantumEncryption,
	}
}

type WindowSizeSettings struct {
	WindowSizeMin int `json:"window_size_min"`
	// the minimumum number of items in the windows that must be connected via p2p only
	// leave 0 for default behavior
	WindowSizeMinP2pOnly int `json:"window_size_min_p2p_only"`
	// inclusive, soft limit
	WindowSizeMax int `json:"window_size_max"`
	// leave 0 to disable (no hard limit)
	WindowSizeHardMax int `json:"window_size_hard_max"`
	// clients per source
	// leave 0 to use the default value
	WindowSizeReconnectScale float64 `json:"window_size_reconnect_scale"`
	// leave 0 to disable
	KeepHealthiestCount int `json:"keep_healthiest_count"`
	// leave 0 to use the default value
	Ulimit int `json:"ulimit"`
}

/**
 * =============================================================
 * Utils for encoding/decoding base58, box encryption/decryption
 * Used for fetching the wallet address from Solflare
 * =============================================================
 */

func EncodeBase58(data []byte) string {
	return base58Encode(data)
}

func DecodeBase58(data string) ([]byte, error) {
	result := base58Decode(data)
	if len(result) == 0 {
		err := fmt.Errorf("DecodeBase58 error: invalid base58 string")
		glog.Errorf("DecodeBase58 error: %v", err)
		return nil, err
	}

	return result, nil

}

func EncryptData(data []byte, nonceBase58, sharedSecretBase58 string) (string, error) {
	nonce := base58Decode(nonceBase58)
	sharedSecret := base58Decode(sharedSecretBase58)

	if len(nonce) != 24 {
		return "", fmt.Errorf("invalid nonce length")
	}

	if len(sharedSecret) != 32 {
		return "", fmt.Errorf("invalid shared secret length")
	}

	var n [24]byte
	var k [32]byte
	copy(n[:], nonce)
	copy(k[:], sharedSecret)

	// Encrypt the data
	encrypted := box.SealAfterPrecomputation(nil, data, &n, &k)

	// Return base58 encoded encrypted data
	return base58Encode(encrypted), nil
}

func GenerateNonce() string {
	var nonce [24]byte

	// Use crypto/rand to fill the nonce with random bytes
	if _, err := rand.Read(nonce[:]); err != nil {
		// In a production system we would handle this error properly
		// but for a cryptographic random source, this should rarely if ever happen
		glog.Errorf("Failed to generate random nonce: %v", err)
		panic(err)
	}

	return base58Encode(nonce[:])
}

func DecryptData(encryptedDataBase58, nonceBase58, sharedSecretBase58 string) ([]byte, error) {
	encryptedData := base58Decode(encryptedDataBase58)
	nonce := base58Decode(nonceBase58)
	sharedSecret := base58Decode(sharedSecretBase58)

	if len(nonce) != 24 {
		return nil, fmt.Errorf("invalid nonce length")
	}

	if len(sharedSecret) != 32 {
		return nil, fmt.Errorf("invalid shared secret length")
	}

	var n [24]byte
	var k [32]byte
	copy(n[:], nonce)
	copy(k[:], sharedSecret)

	decrypted, ok := box.OpenAfterPrecomputation(nil, encryptedData, &n, &k)
	if !ok {
		return nil, fmt.Errorf("decryption failed")
	}

	return decrypted, nil
}

func GenerateSharedSecret(privateKey, publicKey []byte) ([]byte, error) {
	if len(privateKey) != 32 || len(publicKey) != 32 {
		return nil, fmt.Errorf("invalid key length")
	}

	var priv, pub [32]byte
	copy(priv[:], privateKey)
	copy(pub[:], publicKey)

	shared := new([32]byte)
	box.Precompute(shared, &pub, &priv)

	return shared[:], nil
}

// WalletKeyPair is an ephemeral Curve25519 keypair (base58-encoded) for the
// wallet-connect (Phantom/Solflare) NaCl-box handshake. Apple apps generate this
// with CryptoKit; desktop (cgo) apps that lack a Curve25519 primitive call
// GenerateWalletKeyPair so the keypair is wire-compatible with
// GenerateSharedSecret / EncryptData / DecryptData.
type WalletKeyPair struct {
	PrivateKeyBase58 string
	PublicKeyBase58  string
}

func GenerateWalletKeyPair() (*WalletKeyPair, error) {
	publicKey, privateKey, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &WalletKeyPair{
		PrivateKeyBase58: base58Encode(privateKey[:]),
		PublicKeyBase58:  base58Encode(publicKey[:]),
	}, nil
}

// ColorHex is the location's dot color the way every app derives it: a
// country by its country code, anything else (a region, a city, a group, a
// device) by its bare id, so the same location is the same color on every
// platform. "" for best available and for a location with no id.
func (self *ConnectLocation) ColorHex() string {
	if self == nil {
		return ""
	}
	if self.LocationType == LocationTypeCountry && self.CountryCode != "" {
		return GetColorHex(self.CountryCode)
	}
	id := self.ConnectLocationId
	if id == nil || id.BestAvailable {
		return ""
	}
	switch {
	case id.LocationId != nil:
		return GetColorHex(id.LocationId.String())
	case id.LocationGroupId != nil:
		return GetColorHex(id.LocationGroupId.String())
	case id.ClientId != nil:
		return GetColorHex(id.ClientId.String())
	}
	return ""
}
