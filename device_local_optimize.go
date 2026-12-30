//go:build !sidecar_page

package sdk

// device_local_optimize.go -- runs Optimize (device_optimize.go) in the
// device: one goroutine gathers the facts, steps the core on every change and
// while it waits or runs, acts for it, and tells its status.
//
// The status crosses the device rpc like the exit filter status
// (device_local_advanced.go).
//
// A process holds many hosted devices, and a run starts by itself on one only
// while somebody listens to its status. Until somebody first listens, taps or
// asks, such a device has only its deviceOptimizeNotes: since when its window
// is full. The goroutine and its listeners exist there only from the first
// listener or tap until the last listener has gone and no run is left.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// What Optimize does now (Device.Optimize), as the device tells it. A screen
// can read OptimizeViewController instead, which adds the texts' keys.
//
// State goes from OptimizeStateHidden, with nothing to optimize, to
// OptimizeStateWaiting for a new connection's providers, OptimizeStateReady,
// OptimizeStateRunning with Progress, and OptimizeStateDone with Result for 6
// seconds, then OptimizeStateReady again. Result is OptimizeResultRemoved with
// RemovedCount providers replaced; OptimizeResultNone when every provider is
// good, or none may go; and OptimizeResultFailed when the run could not tell
// good from bad and removed nothing, as over a slow link of the device's own.
// An automatic run that fails goes to OptimizeStateReady at once.
type OptimizeStatus struct {
	// false from a device process that predates Optimize
	Supported bool
	// an OptimizeState* value
	State string
	// a tap starts a run now
	CanTap bool
	// the running run's progress, 0 to 1, never back; 0 unless running
	Progress float64
	// the run started by itself
	Automatic bool
	// an OptimizeResult* value, and how many providers the run removed; ""
	// and 0 unless done
	Result       string
	RemovedCount int
	// the speed check run (Exit.TestRunId) of the running run's test of every
	// exit, 0 for none, so the Advanced editor shows its rows
	TestRunId int64
}

// fires on every change of `Device.GetOptimizeStatus`, with the new status.
// Called with no lock held, on an sdk goroutine.
type OptimizeStatusChangeListener interface {
	OptimizeStatusChanged(status *OptimizeStatus)
}

// A run starts by itself on a device with a memory brake
// (memory_brake.go) only at or below this footprint. 36 MiB: under the 38 MiB
// at which the iOS brake releases, and 14 under the kill.
const optimizeMemoryByteCount = ByteCount(36 * 1024 * 1024)

// How many exits are replaced at once, and on a device short of memory or of
// spare exits.
const (
	optimizeReplaceCount    = 2
	optimizeReplaceCountLow = 1
)

// The least time between two steps that changes wake: a window that forms
// reports many in a second.
const optimizeStepInterval = 100 * time.Millisecond

// What every device has of Optimize, and all that one has which nobody asked.
type deviceOptimizeNotes struct {
	device *DeviceLocal

	stateLock sync.Mutex
	// no run starts by itself (SetAutomaticOptimize)
	automaticOff bool
	// the latest window's
	windowTimes optimizeWindowTimes
	// nil until needed. Then it stays, also at rest: it knows which window had
	// its run and what the day has left
	optimize *deviceOptimize
}

type deviceOptimize struct {
	device *DeviceLocal
	notes  *deviceOptimizeNotes
	core   *optimizeCore
	// wakes the goroutine: something changed, or somebody tapped
	monitor   *connect.Monitor
	tapped    atomic.Bool
	listeners *connect.CallbackList[OptimizeStatusChangeListener]

	// Whether the goroutine runs, which steps the core with no lock. While it
	// does not, whoever holds runLock may. Taken before stateLock and the
	// device's locks.
	runLock sync.Mutex
	running bool

	// guards what follows, and is never held over a call
	stateLock sync.Mutex
	// what the listeners were told last
	status OptimizeStatus
	// since when somebody listens, zero for nobody
	followTime time.Time
}

func newDeviceOptimizeNotes(device *DeviceLocal) *deviceOptimizeNotes {
	return &deviceOptimizeNotes{device: device}
}

// The device's Optimize, made for the first who needs it.
func (self *deviceOptimizeNotes) need() *deviceOptimize {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.optimize == nil {
		self.optimize = newDeviceOptimize(self, defaultOptimizeSettings())
	}
	return self.optimize
}

// nil until somebody needed it
func (self *deviceOptimizeNotes) made() *deviceOptimize {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.optimize
}

func (self *deviceOptimizeNotes) wake() {
	if optimize := self.made(); optimize != nil {
		optimize.wake()
	}
}

func (self *deviceOptimizeNotes) setAutomaticOff(automaticOff bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.automaticOff = automaticOff
}

func (self *deviceOptimizeNotes) isAutomaticOff() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.automaticOff
}

// Notes since when the window has a choice of exits and is full. The device
// tells every change of its window status, whether the goroutine runs or not.
// The exits of a window the profile does not use count too: the status does not
// tell them apart.
func (self *deviceOptimizeNotes) noteWindow(windowStatus *WindowStatus) {
	now := time.Now()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.windowTimes.note(
		now, toOptimizeWindow(windowStatus), windowStatus.ProviderStateAdded, optimizeMinProviderCount, windowStatus.Filled,
	)
}

// What was noted of the window, nothing for another one.
func (self *deviceOptimizeNotes) timesOf(window optimizeWindow) optimizeWindowTimes {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.windowTimes.window != window {
		return optimizeWindowTimes{window: window}
	}
	return self.windowTimes
}

func newDeviceOptimize(notes *deviceOptimizeNotes, settings *optimizeSettings) *deviceOptimize {
	device := notes.device
	self := &deviceOptimize{
		device:    device,
		notes:     notes,
		monitor:   connect.NewMonitor(),
		status:    OptimizeStatus{Supported: true, State: OptimizeStateHidden},
		listeners: connect.NewCallbackList[OptimizeStatusChangeListener](),
	}
	self.core = newOptimizeCore(settings, deviceOptimizeActions{device}, device.optimizeHistory())
	return self
}

func (self *deviceOptimize) wake() {
	self.monitor.NotifyAll()
}

func (self *deviceOptimize) WindowStatusChanged(windowStatus *WindowStatus) {
	self.wake()
}

func (self *deviceOptimize) ConnectChanged(connectEnabled bool) {
	self.wake()
}

func (self *deviceOptimize) ContractStatusChanged(contractStatus *ContractStatus) {
	self.wake()
}

func (self *deviceOptimize) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	self.wake()
}

// Has the goroutine step the core, and starts it when it does not run.
func (self *deviceOptimize) start() {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	if !self.running {
		device := self.device
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		if device.closed || device.ctx.Err() != nil {
			return
		}
		self.running = true
		device.startLifecycleWorkerWithLock(func() {
			self.run(device.ctx)
		})
	}
	self.wake()
}

// Whether the goroutine is to end: on a hosted device that nobody follows, once
// no run is left. It must not touch the core after that.
func (self *deviceOptimize) rest() bool {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	if !self.device.settings.HostedIncompatible || self.tapped.Load() || !self.followedSince().IsZero() || !self.core.atRest() {
		return false
	}
	self.running = false
	return true
}

func (self *deviceOptimize) followedSince() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.followTime
}

func toOptimizeWindow(windowStatus *WindowStatus) optimizeWindow {
	return optimizeWindow{
		connectionGeneration: windowStatus.ConnectionGeneration,
		formGeneration:       windowStatus.FormGeneration,
	}
}

// Steps the core until ctx is done, or a hosted device rests.
func (self *deviceOptimize) run(ctx context.Context) {
	subs := []Sub{
		self.device.AddWindowStatusChangeListener(self),
		self.device.AddConnectChangeListener(self),
		self.device.AddContractStatusChangeListener(self),
		self.device.AddPerformanceProfileChangeListener(self),
	}
	rested := false
	defer func() {
		for _, sub := range subs {
			sub.Close()
		}
		if !rested {
			// gives back what the run holds of its host
			self.core.end()
		}
	}()
	for {
		update := self.monitor.NotifyChannel()
		wait := self.step(time.Now())
		if rested = self.rest(); rested {
			return
		}
		var timeout <-chan time.Time
		if 0 < wait {
			timeout = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-timeout:
			continue
		case <-update:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(optimizeStepInterval):
		}
	}
}

func (self *deviceOptimize) step(now time.Time) time.Duration {
	status, wait := self.core.step(self.facts(now), self.tapped.Swap(false))
	self.publish(status)
	return wait
}

// Tells the listeners a status that differs from the last.
func (self *deviceOptimize) publish(status OptimizeStatus) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.status == status {
			return false
		}
		self.status = status
		return true
	}()
	if !changed {
		return
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			told := status
			listener.OptimizeStatusChanged(&told)
		})
	}
}

func (self *deviceOptimize) get() *OptimizeStatus {
	if status, ok := self.getAtRest(); ok {
		return status
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	status := self.status
	return &status
}

// The status of a device whose goroutine rests; ok is false when it does not.
// Nobody follows, so no run starts, and nobody is told.
func (self *deviceOptimize) getAtRest() (status *OptimizeStatus, ok bool) {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	if self.running || self.device.ctx.Err() != nil {
		return nil, false
	}
	facts := self.facts(time.Now())
	// whoever comes meanwhile is left to the goroutine, which waits to start
	facts.followTime = time.Time{}
	restStatus, _ := self.core.step(facts, false)
	return &restStatus, true
}

func (self *deviceOptimize) addListener(listener OptimizeStatusChangeListener) (callbackId int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.listeners.Get()) == 0 {
		self.followTime = time.Now()
	}
	return self.listeners.Add(listener)
}

func (self *deviceOptimize) removeListener(callbackId int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.listeners.Remove(callbackId)
	if len(self.listeners.Get()) == 0 {
		self.followTime = time.Time{}
	}
}

func (self *deviceOptimize) facts(now time.Time) *optimizeFacts {
	device := self.device
	facts := &optimizeFacts{
		now:          now,
		hosted:       device.settings.HostedIncompatible,
		followTime:   self.followedSince(),
		automaticOff: self.notes.isAutomaticOff(),
		replaceCount: optimizeReplaceCount,
	}
	facts.memoryReady, facts.memoryOver, facts.memoryFull = device.optimizeMemory(now)
	if facts.hosted || device.settings.LowMemoryProfile || device.steadyMemoryBrake() {
		facts.replaceCount = optimizeReplaceCountLow
	}
	facts.replacesLate = facts.hosted || device.settings.LowMemoryProfile
	if device.speedCheck != nil {
		facts.pass = device.speedCheck.view()
	}
	multi, ok := device.multiClient()
	if !ok || !device.GetConnectEnabled() {
		return facts
	}
	facts.connected = true
	performanceProfile := device.GetPerformanceProfile()
	fixed, place := device.optimizePlace(performanceProfile)
	facts.place = place
	facts.replaceable = !fixed && !IsFixedIpPerformanceProfile(performanceProfile) &&
		!(performanceProfile != nil && performanceProfile.UniqueIp)
	facts.minKeep = speedCheckMinKeep(performanceProfile)
	windowStatus := device.readWindowStatus()
	facts.window = toOptimizeWindow(windowStatus)
	facts.filled = windowStatus.Filled
	facts.windowTimes = self.notes.timesOf(facts.window)
	if contractStatus := device.GetContractStatus(); contractStatus != nil {
		facts.insufficientBalance = contractStatus.InsufficientBalance
	}
	if packetStats := device.GetPacketStats(); packetStats != nil {
		facts.receivedByteCount = ByteCount(packetStats.RemoteIngressByteCount)
	}
	windowType, _, _ := toConnectPerformanceProfile(performanceProfile).FixedWindow()
	facts.providerClientIds, facts.retiringClientIds = optimizeProviderClientIds(
		multi.Exits(), device.connectedProviderLocations().getAll(), windowType,
	)
	return facts
}

// The providers of the exits that new connections use and the provider list
// shows, each once, those on their way out apart. windowType is the one window
// that the profile uses, WindowTypeAuto for all: the other one holds a few exits
// too, which take no new connection and must not count as ones that are left.
// The limited window's carry only what the others can't, and are not in the
// list.
func optimizeProviderClientIds(
	exits []*connect.ExitInfo,
	locations []*ConnectedProviderLocation,
	windowType connect.WindowType,
) (providerClientIds []connect.Id, retiringClientIds []connect.Id) {
	listed := map[connect.Id]bool{}
	for _, location := range locations {
		if location != nil && location.ClientId != nil {
			listed[location.ClientId.toConnectId()] = true
		}
	}
	for _, exit := range exits {
		if exit == nil || exit.Done || exit.WindowType == connect.WindowTypeLimited || !listed[exit.ProviderClientId] ||
			windowType != connect.WindowTypeAuto && exit.WindowType != windowType {
			continue
		}
		clientIds := &providerClientIds
		if exit.Retiring {
			clientIds = &retiringClientIds
		}
		if !slices.Contains(*clientIds, exit.ProviderClientId) {
			*clientIds = append(*clientIds, exit.ProviderClientId)
		}
	}
	return providerClientIds, retiringClientIds
}

// What the core asks of the device (optimizeActions).
type deviceOptimizeActions struct {
	device *DeviceLocal
}

func (self deviceOptimizeActions) allow() (release func(), allowed bool) {
	return self.device.speedCheckAllowed()
}

func (self deviceOptimizeActions) startPass(options speedCheckPassOptions) bool {
	_, runId := self.device.startSpeedCheckPass(options, func() {})
	return runId == options.runId
}

func (self deviceOptimizeActions) stopPass(runId int64) {
	if runId != 0 && self.device.speedCheck != nil {
		self.device.speedCheck.stopRun(runId, time.Now())
	}
}

func (self deviceOptimizeActions) removeProvider(providerClientId connect.Id) {
	self.device.RemoveConnectedProvider(newId(providerClientId))
}

func (self deviceOptimizeActions) retireProvider(providerClientId connect.Id) {
	if multi, ok := self.device.multiClient(); ok {
		multi.RetireProvider(providerClientId)
	}
}

func (self deviceOptimizeActions) storeHistory(history optimizeHistory) {
	self.device.storeOptimizeHistory(history)
}

func (self deviceOptimizeActions) log(line string) {
	self.device.log.Infof("[optimize]%s\n", line)
}

func (self deviceOptimizeActions) newRunId() int64 {
	return rand.Int64N(math.MaxInt64) + 1
}

func (self deviceOptimizeActions) spread(most time.Duration) time.Duration {
	return rand.N(max(1, most))
}

// GetOptimizeStatus is what Optimize does now (Device.GetOptimizeStatus).
func (self *DeviceLocal) GetOptimizeStatus() *OptimizeStatus {
	if self.optimize == nil {
		return &OptimizeStatus{State: OptimizeStateHidden}
	}
	return self.optimize.need().get()
}

func (self *DeviceLocal) AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub {
	if self.optimize == nil {
		return newSub(func() {})
	}
	optimize := self.optimize.need()
	callbackId := optimize.addListener(listener)
	// a hosted device may start its window's run now
	optimize.start()
	return newSub(func() {
		optimize.removeListener(callbackId)
		// and rest after the last
		optimize.wake()
	})
}

// Optimize starts a run unless one runs or there is nothing to optimize
// (Device.Optimize). Returns at once; the status tells the rest.
func (self *DeviceLocal) Optimize() {
	if self.optimize == nil {
		return
	}
	optimize := self.optimize.need()
	optimize.tapped.Store(true)
	optimize.start()
}

// SetAutomaticOptimize turns the runs that start by themselves on or off, for
// the device's life (Device.SetAutomaticOptimize).
func (self *DeviceLocal) SetAutomaticOptimize(automaticOptimize bool) {
	if self.optimize == nil {
		return
	}
	self.optimize.setAutomaticOff(!automaticOptimize)
	self.optimize.wake()
}

// GetAutomaticOptimize is whether runs start by themselves. On until set.
func (self *DeviceLocal) GetAutomaticOptimize() bool {
	return self.optimize != nil && !self.optimize.isAutomaticOff()
}

// Whether the destination is one the person chose by provider or device, whose
// exits are never replaced, and what tells its place and mode apart from
// others: a digest, as it is stored.
func (self *DeviceLocal) optimizePlace(performanceProfile *PerformanceProfile) (fixed bool, place string) {
	mode := ""
	if performanceProfile != nil {
		windowSizeMin, windowSizeMax := 0, 0
		if performanceProfile.WindowSize != nil {
			windowSizeMin = performanceProfile.WindowSize.WindowSizeMin
			windowSizeMax = performanceProfile.WindowSize.WindowSizeMax
		}
		mode = fmt.Sprintf(
			"%s/%d/%d/%t/%s",
			performanceProfile.WindowType, windowSizeMin, windowSizeMax,
			performanceProfile.ResidentialOnly, performanceProfile.CarrierId,
		)
		if performanceProfile.StrictLocation {
			// fewer providers to choose from. Unset, the digest is the one
			// stored before the option
			mode += "/strict"
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.destinationUserSpecs != nil {
		fixed = slices.ContainsFunc(self.destinationUserSpecs.getAll(), func(spec *ProviderSpec) bool {
			return spec != nil && spec.ClientId != nil
		})
	}
	digest := sha256.Sum256([]byte(self.destinationUserFingerprint + "\n" + mode))
	return fixed, hex.EncodeToString(digest[:8])
}

// Whether the device's memory brake watches the footprint all the time, as the
// iOS packet tunnel's does.
func (self *DeviceLocal) steadyMemoryBrake() bool {
	return self.memoryBrake != nil && self.memoryBrake.settings.enabled()
}

// Gives the gate of a pass the device's memory to read, on a device with a
// steady brake.
func (self *DeviceLocal) armSpeedStepGate(gate *speedStepGate) {
	if gate != nil && self.steadyMemoryBrake() {
		gate.memory = self.speedStepMemory
		gate.log = self.log
	}
}

// What a step of a pass asks (speedStepGate). Only with a steady brake.
func (self *DeviceLocal) speedStepMemory() speedStepMemory {
	state, _ := self.memoryBrake.snapshot()
	footprintByteCount, _ := self.memoryBrake.footprint()
	return speedStepMemory{
		low:                state == memoryBrakeEngaged,
		full:               speedStepMemoryByteCount <= footprintByteCount,
		footprintByteCount: footprintByteCount,
	}
}

// Whether memory allows a run to start by itself, whether it ends one that did,
// and whether it is too short for any step of one the person asked for. Always,
// never and never without a steady brake.
func (self *DeviceLocal) optimizeMemory(now time.Time) (ready bool, over bool, full bool) {
	if !self.steadyMemoryBrake() {
		return true, false, false
	}
	state, _ := self.memoryBrake.snapshot()
	footprintByteCount, _ := self.memoryBrake.footprint()
	return optimizeMemoryAllows(state, footprintByteCount, now.Before(self.memoryBrake.startupEndTime))
}

// startup is the brake's startup window, in which the system hands the tunnel
// every flow it held. A footprint the host does not give, 0, holds nothing
// back.
func optimizeMemoryAllows(state memoryBrakeState, footprintByteCount ByteCount, startup bool) (ready bool, over bool, full bool) {
	ready = state == memoryBrakeReleased && !startup && footprintByteCount <= optimizeMemoryByteCount
	return ready, state == memoryBrakeEngaged, speedStepMemoryByteCount <= footprintByteCount
}

const optimizeHistoryFileName = ".optimize_history"

// The automatic runs so far, none for a device with no storage of its own.
func (self *DeviceLocal) optimizeHistory() optimizeHistory {
	localState := self.optimizeLocalState()
	if localState == nil {
		return optimizeHistory{}
	}
	return localState.getOptimizeHistory()
}

func (self *DeviceLocal) storeOptimizeHistory(history optimizeHistory) {
	localState := self.optimizeLocalState()
	if localState == nil {
		return
	}
	if err := localState.setOptimizeHistory(history); err != nil {
		self.log.Infof("[optimize]could not store the last run: %s\n", err)
	}
}

func (self *DeviceLocal) optimizeLocalState() *LocalState {
	if self.settings.HostedIncompatible || self.networkSpace == nil || self.networkSpace.asyncLocalState == nil {
		return nil
	}
	return self.networkSpace.asyncLocalState.localState
}

// A file that can't be read or parsed is no history. It holds a digest of the
// place and times, and goes with the account at a sign-out.
func (self *LocalState) getOptimizeHistory() optimizeHistory {
	history := optimizeHistory{}
	stateBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, optimizeHistoryFileName))
	if err != nil {
		return history
	}
	if err := json.Unmarshal(stateBytes, &history); err != nil {
		return optimizeHistory{}
	}
	return history
}

// Written beside the stored file and renamed over it. Dropped while signed out.
func (self *LocalState) setOptimizeHistory(history optimizeHistory) error {
	stateBytes, err := json.Marshal(history)
	if err != nil {
		return err
	}
	return self.writeSignedIn(func() error {
		path := filepath.Join(self.localStorageDir, optimizeHistoryFileName)
		tempPath := path + ".tmp"
		if err := os.WriteFile(tempPath, stateBytes, LocalStorageFilePermissions); err != nil {
			return err
		}
		return os.Rename(tempPath, path)
	})
}
