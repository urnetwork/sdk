//go:build !sidecar_page

package sdk

// device_local_unique_exit.go -- Unique IP on a device (the Advanced editor's
// Unique IP, LocalState.SetUniqueIp, UR Pro): the device exits through one
// provider whose exit IP no other device and no unique-exit proxy of the
// network holds (/network/client-exit, connect.ClientExit).
//
//   - Unique IP is on while the profile asks for it (PerformanceProfile.UniqueIp,
//     which LocalState.BuildPerformanceProfile carries) and the destination is
//     a place: a location, a location group or best available. A destination
//     that names a provider (a network peer, a chosen device) keeps its own
//     exit.
//   - The device asks the platform for its exit with its own client token,
//     for the destination, the profile's exit class (residential exits only)
//     and replace "auto", and connects through the exit's provider as a
//     client-id destination. It reads the exit every exit.poll_seconds (15)
//     and connects again when the provider changes. It keeps the provider in
//     every state, assigned, replacing and no_supply: the platform moves a
//     failed exit.
//   - Until the platform gives it an exit the device is held: its multi client
//     carries nothing (connect ApiMultiClientGenerator.SetDestinationHold), so
//     nothing leaves through a provider the platform did not give it, nor
//     through the local route.
//   - A new destination or exit class asks again. The platform answers the
//     same place and exit class with the exit the device holds, and keeps the
//     exit beside error.rate_limited or error.no_unique_supply: the device
//     stays on it and asks again after the poll interval.
//   - error.upgrade_required: the network is not on UR Pro. The device drops
//     the pin, connects as it would without Unique IP, releases the exit, and
//     asks no more until the destination or the exit class changes.
//   - Unique IP off releases the exit (/network/client-exit/release). A device
//     that may hold an exit marks it in the local state, so one turned off
//     while the device was not running is released the next time it runs.
//     Disconnecting keeps the exit for the next connect.
//   - RotateUniqueIp moves the exit to a new one (/network/client-exit/rotate),
//     as one idempotent operation per rotation, which a failed rotation
//     never repeats. What it came to is GetUniqueIpRotationState
//     (device_local_unique_exit_rotation.go).
//   - The status (GetExitFilterStatus): ExitFilterStatusNoUniqueSupply while
//     the platform has no unique exit for the destination (no exit, an exit
//     kept beside error.no_unique_supply, or an exit in state no_supply),
//     ExitFilterStatusUniqueRateLimited while it refuses a new exit for now,
//     ExitFilterStatusUpgradeRequired for UR Pro.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	// ClientExitArgs.Replace: the platform moves a failed exit
	uniqueExitReplaceAuto = "auto"
	// ClientExit.State of an exit that failed with no other to move to
	uniqueExitStateNoSupply = "no_supply"
	// marks the fingerprint of a held connection, so holding and releasing
	// the hold each build a new connection
	uniqueExitHoldFingerprint = "|unique-exit-hold"
)

type deviceUniqueExitSettings struct {
	// How often the device reads its exit when the platform names no
	// interval (exit.poll_seconds), and how soon it asks again after an
	// answer with no exit or with an exit kept beside an error.
	PollInterval time.Duration
	// The shortest interval the device takes from exit.poll_seconds.
	MinPollInterval time.Duration
	// The wait before asking again after a request that failed.
	RetryInterval time.Duration
	// The longest one request may take.
	RequestTimeout time.Duration
	// A rotation's idempotent operation (connect api_idempotency.go), which
	// the loop starts when it takes a rotate signal: the rotation's request
	// carries its key, and is retried with it while its outcome is unknown,
	// until the operation's deadline. The default's deadline is RequestTimeout,
	// one request's budget, as the rotation had before keys.
	RotateOperation *connect.IdempotentOperationSettings
	// How long the rotation state keeps what a rotation came to before it is
	// ready again: the minute the platform waits between two rotations.
	RotationOutcomeDuration time.Duration
}

func defaultDeviceUniqueExitSettings() *deviceUniqueExitSettings {
	requestTimeout := 30 * time.Second
	rotateOperation := connect.DefaultIdempotentOperationSettings()
	rotateOperation.Timeout = requestTimeout
	return &deviceUniqueExitSettings{
		PollInterval:            15 * time.Second,
		MinPollInterval:         5 * time.Second,
		RetryInterval:           15 * time.Second,
		RequestTimeout:          requestTimeout,
		RotateOperation:         rotateOperation,
		RotationOutcomeDuration: time.Minute,
	}
}

// What the device asks of Unique IP. Comparable: a change asks again.
type uniqueExitWant struct {
	// the profile asks for Unique IP
	uniqueIp bool
	// and the destination is a place, which the rest name
	enabled         bool
	locationId      connect.Id
	locationGroupId connect.Id
	exitClass       string
}

// The want of a profile and the specs of the user's destination.
func uniqueExitWantOf(performanceProfile *PerformanceProfile, specs []*connect.ProviderSpec) uniqueExitWant {
	if performanceProfile == nil || !performanceProfile.UniqueIp {
		return uniqueExitWant{}
	}
	want := uniqueExitWant{uniqueIp: true}
	if len(specs) != 1 || specs[0] == nil || specs[0].ClientId != nil {
		return want
	}
	spec := specs[0]
	switch {
	case spec.LocationId != nil:
		want.locationId = *spec.LocationId
	case spec.LocationGroupId != nil:
		want.locationGroupId = *spec.LocationGroupId
	case spec.BestAvailable:
	default:
		return want
	}
	want.enabled = true
	if performanceProfile.ResidentialOnly {
		want.exitClass = connect.ExitClassResidential
	}
	return want
}

// The request for the want's exit.
func (self uniqueExitWant) args() *connect.ClientExitArgs {
	args := &connect.ClientExitArgs{
		ExitClass: self.exitClass,
		Replace:   uniqueExitReplaceAuto,
	}
	if self.locationId != (connect.Id{}) {
		locationId := self.locationId
		args.LocationId = &locationId
	}
	if self.locationGroupId != (connect.Id{}) {
		locationGroupId := self.locationGroupId
		args.LocationGroupId = &locationGroupId
	}
	return args
}

// What Unique IP does to the device's connection.
type uniqueExitPin struct {
	// Unique IP holds the connection
	engaged bool
	// through this provider's exit; the zero id while the device waits for one
	providerClientId connect.Id
}

// Whether the connection carries nothing until an exit comes.
func (self uniqueExitPin) held() bool {
	return self.engaged && self.providerClientId == (connect.Id{})
}

// The specs of the connection: the exit's provider as a client-id
// destination, else the user's own.
func (self uniqueExitPin) specs(userSpecs []*connect.ProviderSpec) []*connect.ProviderSpec {
	if !self.engaged || self.providerClientId == (connect.Id{}) {
		return userSpecs
	}
	providerClientId := self.providerClientId
	return []*connect.ProviderSpec{{ClientId: &providerClientId}}
}

// The platform's unique exit routes, with the device's own client token.
type uniqueExitApi interface {
	setClientExit(ctx context.Context, args *connect.ClientExitArgs) (*connect.ClientExitResult, error)
	getClientExit(ctx context.Context) (*connect.ClientExitResult, error)
	// sends one rotation as its operation, which the loop started when it took
	// the rotate signal (deviceUniqueExit.run)
	rotateClientExit(ctx context.Context, operation *connect.IdempotentOperation) (*connect.ClientExitResult, error)
	releaseClientExit(ctx context.Context) (*connect.ClientExitResult, error)
}

// Whether the device may hold an exit the platform has not released, kept
// across the device's runs.
type uniqueExitHeldStore interface {
	getUniqueExitHeld() bool
	setUniqueExitHeld(held bool) error
}

type uniqueExitRequest int

const (
	uniqueExitRequestSet uniqueExitRequest = iota
	uniqueExitRequestGet
	uniqueExitRequestRotate
)

// Unique IP's requests and the pin and status they lead to. Safe for
// concurrent use. The device's callbacks run with no lock of this held.
type deviceUniqueExit struct {
	ctx      context.Context
	settings *deviceUniqueExitSettings
	api      uniqueExitApi
	// nil keeps the mark in memory only
	heldStore uniqueExitHeldStore
	// the pin changed: the device connects again under it
	pinChanged func()
	// the status changed: applies it at once (setUniqueStatus) and returns
	// the listeners' notification. Called with stateLock held, so it takes
	// only its own lock and calls nothing of this.
	statusChanged func(status string) func()
	// the rotation state changed: as statusChanged, for the rotation state
	rotationStateChanged func(rotationState string) func()

	stateLock sync.Mutex
	// whether update has run, so the first one acts on a mark left by an
	// earlier run
	updated bool
	want    uniqueExitWant
	// the provider of the exit the platform gave; the zero id for none. It
	// stays across a new want until the platform moves it.
	providerClientId connect.Id
	// the want the platform refused for UR Pro, which engages nothing
	refused     bool
	refusedWant uniqueExitWant
	status      string
	// the request loop of the current want: its generation, and its cancel
	// and rotation, nil while there is none
	loopGeneration uint64
	loopCancel     context.CancelFunc
	loopRotate     chan struct{}
	// the rotation asked for, or what the last one came to while that is
	// still told; UniqueIpRotationStateUnavailable for neither. Each change
	// takes the next generation, so an old outcome's end clears no later one.
	rotation           string
	rotationGeneration uint64
	// what the device was last told (rotationStateWithLock)
	rotationState string
	// in memory, for a device with no store
	held bool
}

func newDeviceUniqueExit(
	ctx context.Context,
	settings *deviceUniqueExitSettings,
	api uniqueExitApi,
	heldStore uniqueExitHeldStore,
	pinChanged func(),
	statusChanged func(status string) func(),
	rotationStateChanged func(rotationState string) func(),
) *deviceUniqueExit {
	return &deviceUniqueExit{
		ctx:                  ctx,
		settings:             settings,
		api:                  api,
		heldStore:            heldStore,
		pinChanged:           pinChanged,
		statusChanged:        statusChanged,
		rotationStateChanged: rotationStateChanged,
	}
}

// The pin of the connection to a destination of want.
func (self *deviceUniqueExit) pin(want uniqueExitWant) uniqueExitPin {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pinWithLock(want)
}

func (self *deviceUniqueExit) pinWithLock(want uniqueExitWant) uniqueExitPin {
	if !want.enabled || (self.refused && self.refusedWant == want) {
		return uniqueExitPin{}
	}
	return uniqueExitPin{engaged: true, providerClientId: self.providerClientId}
}

// Takes the device's want: a change starts its requests over, Unique IP off
// releases the exit. Returns the status notification, to run with no lock
// held.
func (self *deviceUniqueExit) update(want uniqueExitWant) func() {
	release := false
	var notify func()
	var rotationNotify func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.updated && want == self.want {
			return
		}
		first := !self.updated
		self.updated = true
		previous := self.want
		self.want = want
		self.stopLoopWithLock()
		if self.refused && self.refusedWant != want {
			self.refused = false
		}
		if !want.uniqueIp {
			// off: the exit goes, and so does a refusal
			self.providerClientId = connect.Id{}
			self.refused = false
			release = previous.uniqueIp || (first && self.heldWithLock())
		}
		if want.enabled && !(self.refused && self.refusedWant == want) {
			self.startLoopWithLock(want)
		}
		if !self.refused {
			notify = self.setStatusWithLock(ExitFilterStatusNone)
		}
		// a rotation of the earlier want is no longer anyone's
		rotationNotify = self.setRotationWithLock(UniqueIpRotationStateUnavailable)
	}()
	if release {
		go connect.HandleError(func() {
			self.release(self.ctx)
		})
	}
	return joinNotifications(notify, rotationNotify)
}

// One notification of those that are set, nil for none.
func joinNotifications(notifications ...func()) func() {
	notifications = slices.DeleteFunc(slices.Clone(notifications), func(notify func()) bool {
		return notify == nil
	})
	if len(notifications) == 0 {
		return nil
	}
	return func() {
		for _, notify := range notifications {
			notify()
		}
	}
}

// Asks the platform for a new exit for the current want, after any request
// in flight. Returns false while there is no exit to move: Unique IP is not
// on, the platform refused it, or it gave no exit yet. A rotation asked for
// while another runs is that one.
func (self *deviceUniqueExit) rotate() bool {
	rotating := false
	var notify func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch self.rotationStateWithLock() {
		case UniqueIpRotationStateUnavailable, UniqueIpRotationStateWaiting:
			return
		case UniqueIpRotationStateChanging:
			rotating = true
			return
		}
		select {
		case self.loopRotate <- struct{}{}:
		default:
		}
		rotating = true
		notify = self.setRotationWithLock(UniqueIpRotationStateChanging)
	}()
	if notify != nil {
		notify()
	}
	return rotating
}

// Must be called with stateLock. The rotation state: what the last rotation
// came to, else whether there is an exit to move.
func (self *deviceUniqueExit) rotationStateWithLock() string {
	switch {
	case self.loopRotate == nil:
		return UniqueIpRotationStateUnavailable
	case self.rotation != UniqueIpRotationStateUnavailable:
		return self.rotation
	case self.providerClientId == (connect.Id{}):
		return UniqueIpRotationStateWaiting
	default:
		return UniqueIpRotationStateReady
	}
}

// Must be called with stateLock. Takes the rotation asked for, what one came
// to, or neither (UniqueIpRotationStateUnavailable), and returns the rotation
// state's notification, to run with no lock held. What a rotation came to ends
// after RotationOutcomeDuration.
func (self *deviceUniqueExit) setRotationWithLock(rotation string) func() {
	self.rotationGeneration += 1
	self.rotation = rotation
	switch rotation {
	case UniqueIpRotationStateUnavailable, UniqueIpRotationStateChanging:
	default:
		generation := self.rotationGeneration
		time.AfterFunc(self.settings.RotationOutcomeDuration, func() {
			connect.HandleError(func() {
				self.endRotationOutcome(generation)
			})
		})
	}
	return self.tellRotationStateWithLock()
}

// The outcome of generation has been told long enough.
func (self *deviceUniqueExit) endRotationOutcome(generation uint64) {
	var notify func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if generation != self.rotationGeneration || self.ctx.Err() != nil {
			return
		}
		notify = self.setRotationWithLock(UniqueIpRotationStateUnavailable)
	}()
	if notify != nil {
		notify()
	}
}

// Must be called with stateLock, after anything the rotation state is made of
// changed. Applies a changed state at once and returns its notification, to
// run with no lock held.
func (self *deviceUniqueExit) tellRotationStateWithLock() func() {
	rotationState := self.rotationStateWithLock()
	if self.rotationState == rotationState {
		return nil
	}
	self.rotationState = rotationState
	if self.rotationStateChanged == nil {
		return nil
	}
	return self.rotationStateChanged(rotationState)
}

// Must be called with stateLock.
func (self *deviceUniqueExit) startLoopWithLock(want uniqueExitWant) {
	self.loopGeneration += 1
	generation := self.loopGeneration
	ctx, cancel := context.WithCancel(self.ctx)
	rotate := make(chan struct{}, 1)
	self.loopCancel = cancel
	self.loopRotate = rotate
	go connect.HandleError(func() {
		defer cancel()
		self.run(ctx, generation, want, rotate)
	})
}

// Must be called with stateLock.
func (self *deviceUniqueExit) stopLoopWithLock() {
	self.loopGeneration += 1
	if self.loopCancel != nil {
		self.loopCancel()
	}
	self.loopCancel = nil
	self.loopRotate = nil
}

// The requests of one want: set, then read every poll interval, until the
// want changes or the platform refuses it for UR Pro. A rotate signal the loop
// takes starts one rotation: one idempotent operation
// (deviceUniqueExitSettings.RotateOperation), which its request carries and
// which ends with that request. A rotation that failed is not sent again: the
// loop goes on with the request the signal came before (a set while the want
// is not met, else a read), and only a new signal rotates again.
func (self *deviceUniqueExit) run(ctx context.Context, generation uint64, want uniqueExitWant, rotate chan struct{}) {
	request := uniqueExitRequestSet
	// the rotation the loop took a signal for, nil while none is asked for,
	// and the request its signal came before
	var rotation *connect.IdempotentOperation
	rotationNext := uniqueExitRequestGet
	for {
		result, err := self.request(ctx, request, want, rotation)
		rotation = nil
		if ctx.Err() != nil {
			return
		}
		wait, next, done := self.handle(generation, want, result, err, request)
		if done {
			return
		}
		if request == uniqueExitRequestRotate && (err != nil || result.Exit != nil) {
			next = rotationNext
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-rotate:
			timer.Stop()
			rotationNext = next
			next = uniqueExitRequestRotate
			rotation = connect.NewIdempotentOperation(self.settings.RotateOperation)
		}
		request = next
	}
}

// Sends one request of the loop; a rotation as `rotation`, the operation the
// loop started for it.
func (self *deviceUniqueExit) request(ctx context.Context, request uniqueExitRequest, want uniqueExitWant, rotation *connect.IdempotentOperation) (*connect.ClientExitResult, error) {
	if 0 < self.settings.RequestTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, self.settings.RequestTimeout)
		defer cancel()
	}
	var result *connect.ClientExitResult
	var err error
	switch request {
	case uniqueExitRequestGet:
		result, err = self.api.getClientExit(ctx)
	case uniqueExitRequestRotate:
		result, err = self.api.rotateClientExit(ctx, rotation)
	default:
		result, err = self.api.setClientExit(ctx, want.args())
	}
	if err == nil && result == nil {
		err = errors.New("no answer")
	}
	return result, err
}

// Takes one answer of the loop of generation: the pin, the mark and the
// status it leads to. Returns the wait before the next request and which it
// is, or done when the loop ends.
func (self *deviceUniqueExit) handle(
	generation uint64,
	want uniqueExitWant,
	result *connect.ClientExitResult,
	err error,
	request uniqueExitRequest,
) (wait time.Duration, next uniqueExitRequest, done bool) {
	pinChanged := false
	release := false
	var markHeld *bool
	var notify func()
	var rotationNotify func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if generation != self.loopGeneration {
			done = true
			return
		}
		previousPin := self.pinWithLock(self.want)
		previousProviderClientId := self.providerClientId
		defer func() {
			// after the switch, which the rotation state follows
			rotation := self.rotation
			switch {
			case request == uniqueExitRequestRotate:
				rotation = uniqueExitRotationOutcome(previousProviderClientId, result, err)
			case rotation == UniqueIpRotationStateUnconfirmed && self.providerClientId != (connect.Id{}) &&
				self.providerClientId != previousProviderClientId:
				// the rotation whose answer was lost moved the exit
				rotation = UniqueIpRotationStateChanged
			}
			if request == uniqueExitRequestRotate || rotation != self.rotation {
				rotationNotify = self.setRotationWithLock(rotation)
			} else {
				rotationNotify = self.tellRotationStateWithLock()
			}
		}()
		switch {
		case err != nil:
			// nothing changes: ask again, a set until an exit came
			wait = self.settings.RetryInterval
			next = request
			return
		case result.Error != nil && result.Error.UpgradeRequired:
			// not on UR Pro: connect without Unique IP, release the exit, and
			// ask no more for this want
			self.refused = true
			self.refusedWant = want
			self.providerClientId = connect.Id{}
			self.loopCancel = nil
			self.loopRotate = nil
			release = true
			notify = self.setStatusWithLock(ExitFilterStatusUpgradeRequired)
			done = true
		case result.Exit != nil:
			self.providerClientId = result.Exit.ProviderClientId
			held := true
			markHeld = &held
			if request != uniqueExitRequestRotate || result.Error == nil {
				// a refused rotation says nothing about the connection
				notify = self.setStatusWithLock(uniqueExitStatus(result))
			}
			wait = self.pollInterval(result.Exit.PollSeconds)
			next = uniqueExitRequestGet
			if result.Error != nil {
				// the exit kept beside a refusal: ask for the want again
				next = uniqueExitRequestSet
			}
		default:
			// no exit: wait for one with the connection held
			self.providerClientId = connect.Id{}
			held := false
			markHeld = &held
			notify = self.setStatusWithLock(uniqueExitStatus(result))
			wait = self.settings.PollInterval
			next = uniqueExitRequestSet
		}
		pinChanged = previousPin != self.pinWithLock(self.want)
	}()
	if markHeld != nil {
		self.setHeld(*markHeld)
	}
	if notify := joinNotifications(notify, rotationNotify); notify != nil {
		notify()
	}
	if pinChanged && self.pinChanged != nil {
		self.pinChanged()
	}
	if release {
		self.release(self.ctx)
	}
	return wait, next, done
}

// The status of an answer that leaves the device on Unique IP.
func uniqueExitStatus(result *connect.ClientExitResult) string {
	switch {
	case result.Error != nil && result.Error.NoUniqueSupply:
		return ExitFilterStatusNoUniqueSupply
	case result.Error != nil && result.Error.RateLimited:
		return ExitFilterStatusUniqueRateLimited
	case result.Exit != nil && result.Exit.State == uniqueExitStateNoSupply:
		return ExitFilterStatusNoUniqueSupply
	default:
		return ExitFilterStatusNone
	}
}

// The interval of exit.poll_seconds, no shorter than MinPollInterval;
// PollInterval when the platform names none.
func (self *deviceUniqueExit) pollInterval(pollSeconds int) time.Duration {
	if pollSeconds <= 0 {
		return self.settings.PollInterval
	}
	return max(time.Duration(pollSeconds)*time.Second, self.settings.MinPollInterval)
}

// Releases the exit, and clears the mark once the platform answered.
func (self *deviceUniqueExit) release(ctx context.Context) {
	if 0 < self.settings.RequestTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, self.settings.RequestTimeout)
		defer cancel()
	}
	if _, err := self.api.releaseClientExit(ctx); err == nil {
		self.setHeld(false)
	}
}

// Must be called with stateLock. Applies a changed status at once and returns
// its notification, to run with no lock held.
func (self *deviceUniqueExit) setStatusWithLock(status string) func() {
	if self.status == status {
		return nil
	}
	self.status = status
	if self.statusChanged == nil {
		return nil
	}
	return self.statusChanged(status)
}

// Must be called with stateLock.
func (self *deviceUniqueExit) heldWithLock() bool {
	if self.heldStore != nil {
		return self.heldStore.getUniqueExitHeld()
	}
	return self.held
}

func (self *deviceUniqueExit) setHeld(held bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.held = held
	if self.heldStore != nil && self.heldStore.getUniqueExitHeld() != held {
		_ = self.heldStore.setUniqueExitHeld(held)
	}
}

// The unique exit routes over the device's api, with the device's own client
// token: the shared api's credential may be the network's for a moment, and
// the routes refuse a credential without a client.
type deviceUniqueExitApi struct {
	device *DeviceLocal
}

// Posts args to path; as `operation` when it is not nil (connect
// api_idempotency.go).
func (self *deviceUniqueExitApi) post(ctx context.Context, path string, args any, operation *connect.IdempotentOperation) (*connect.ClientExitResult, error) {
	api := self.device.GetApi()
	if api == nil {
		return nil, errors.New("no api")
	}
	httpPostRaw := api.getHttpPostRaw()
	if operation != nil {
		httpPostRaw = operation.HttpPostRaw(httpPostRaw)
	}
	return connect.HttpPostWithRawFunction(
		ctx,
		httpPostRaw,
		fmt.Sprintf("%s%s", api.apiUrl, path),
		args,
		self.device.GetClientJwt(),
		&connect.ClientExitResult{},
		connect.NewNoopApiCallback[*connect.ClientExitResult](),
	)
}

func (self *deviceUniqueExitApi) setClientExit(ctx context.Context, args *connect.ClientExitArgs) (*connect.ClientExitResult, error) {
	return self.post(ctx, "/network/client-exit", args, nil)
}

func (self *deviceUniqueExitApi) getClientExit(ctx context.Context) (*connect.ClientExitResult, error) {
	api := self.device.GetApi()
	if api == nil {
		return nil, errors.New("no api")
	}
	return connect.HttpGetWithRawFunction(
		ctx,
		api.getHttpGetRaw(),
		fmt.Sprintf("%s/network/client-exit", api.apiUrl),
		self.device.GetClientJwt(),
		&connect.ClientExitResult{},
		connect.NewNoopApiCallback[*connect.ClientExitResult](),
	)
}

// A rotation moves the exit and spends the device's rotation quota. Its
// request carries the rotation's idempotency key, and is retried with it while
// its outcome is unknown, so the server answers a request whose answer was
// lost with the exit it moved to, and spends no second rotation.
func (self *deviceUniqueExitApi) rotateClientExit(ctx context.Context, operation *connect.IdempotentOperation) (*connect.ClientExitResult, error) {
	return self.post(ctx, "/network/client-exit/rotate", &connect.ClientExitRotateArgs{}, operation)
}

func (self *deviceUniqueExitApi) releaseClientExit(ctx context.Context) (*connect.ClientExitResult, error) {
	return self.post(ctx, "/network/client-exit/release", &connect.ClientExitReleaseArgs{}, nil)
}

// The want and the pin of the user's destination specs, under the device's
// profile.
func (self *DeviceLocal) uniqueExitPinFor(userSpecs []*connect.ProviderSpec) (uniqueExitWant, uniqueExitPin) {
	if self.uniqueExit == nil {
		return uniqueExitWant{}, uniqueExitPin{}
	}
	self.stateLock.Lock()
	performanceProfile := self.performanceProfile
	self.stateLock.Unlock()
	want := uniqueExitWantOf(performanceProfile, userSpecs)
	return want, self.uniqueExit.pin(want)
}

// Connects again to the current destination under Unique IP's new pin, as
// the network retry does (networkRetryConnect): under the lock every
// destination change takes, so a user's own change made in between wins, and
// nothing is saved. A destination the pin leaves as it was keeps its
// connection.
func (self *DeviceLocal) reapplyUniqueExitPin() {
	notify := func() func() {
		self.preferenceMutationLock.Lock()
		defer self.preferenceMutationLock.Unlock()
		if self.authPublication != nil {
			release := self.authPublication.Begin()
			if release == nil {
				// signing out or closing
				return nil
			}
			defer release()
		}
		location, specs, ok := func() (*ConnectLocation, *ProviderSpecList, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed || !self.destinationInitialized {
				return nil, nil, false
			}
			return cloneConnectLocation(self.connectLocation), cloneProviderSpecList(self.destinationUserSpecs), true
		}()
		if !ok {
			return nil
		}
		notify, err := self.applyDestination(location, specs, false)
		if err != nil {
			return nil
		}
		return notify
	}()
	if notify != nil {
		notify()
	}
}

// Unique IP's status, onto the device's exit filter status.
func (self *DeviceLocal) uniqueExitStatusChanged(status string) func() {
	if self.exitFilterStatus == nil {
		return nil
	}
	return self.exitFilterStatus.setUniqueStatus(status)
}

// The device's want after its profile changed. Returns the status
// notification. When the connection is not the one the pin builds now, as
// after Unique IP turns on or off, it connects again off the caller's locks.
func (self *DeviceLocal) updateUniqueExitForProfile() func() {
	if self.uniqueExit == nil {
		return nil
	}
	userSpecs := func() []*connect.ProviderSpec {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.destinationInitialized {
			return nil
		}
		return toConnectProviderSpecs(self.destinationUserSpecs)
	}()
	want, _ := self.uniqueExitPinFor(userSpecs)
	notify := self.uniqueExit.update(want)
	if self.uniqueExitPinStale(userSpecs) {
		go connect.HandleError(self.reapplyUniqueExitPin)
	}
	return notify
}

// Whether the installed connection is not the one the current pin builds,
// as after a profile change turns Unique IP on or off.
func (self *DeviceLocal) uniqueExitPinStale(userSpecs []*connect.ProviderSpec) bool {
	if len(userSpecs) == 0 {
		return false
	}
	_, pin := self.uniqueExitPinFor(userSpecs)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.destinationInitialized {
		return false
	}
	_, fingerprint := uniqueExitConnectSpecs(self.connectLocation, pin, userSpecs)
	return self.destinationSpecsFingerprint != fingerprint
}

// The specs of the connection to the user's specs under the pin, with the
// location's transport hint, and their fingerprint, which a held connection
// marks.
func uniqueExitConnectSpecs(
	location *ConnectLocation,
	pin uniqueExitPin,
	userSpecs []*connect.ProviderSpec,
) ([]*connect.ProviderSpec, string) {
	specs := pin.specs(userSpecs)
	setConnectLocationTransportHint(location, specs)
	fingerprint := providerSpecsFingerprint(specs)
	if pin.held() {
		fingerprint += uniqueExitHoldFingerprint
	}
	return specs, fingerprint
}

// RotateUniqueIp moves the device's unique exit to a new one in its
// destination (once a minute, 60 times a day). The new exit arrives as a new
// connection, and GetUniqueIpRotationState says what the rotation came to.
// Returns false, and does nothing, while there is no exit to move.
func (self *DeviceLocal) RotateUniqueIp() bool {
	if self.uniqueExit == nil {
		return false
	}
	return self.uniqueExit.rotate()
}

// The LocalState mark of a unique exit the platform may not have released.
const uniqueExitHeldFileName = ".unique_exit_held"

func (self *LocalState) getUniqueExitHeld() bool {
	_, err := os.Stat(filepath.Join(self.localStorageDir, uniqueExitHeldFileName))
	return err == nil
}

func (self *LocalState) setUniqueExitHeld(held bool) error {
	var data []byte
	if held {
		data = []byte("1")
	}
	return self.writeSignedIn(func() error {
		return self.writePreferenceBytesWithLock(uniqueExitHeldFileName, data)
	})
}

func cloneProviderSpecList(specs *ProviderSpecList) *ProviderSpecList {
	if specs == nil {
		return nil
	}
	cloned := NewProviderSpecList()
	for i := 0; i < specs.Len(); i += 1 {
		if spec := specs.Get(i); spec != nil {
			copied := *spec
			cloned.Add(&copied)
		}
	}
	return cloned
}

func toConnectProviderSpecs(specs *ProviderSpecList) []*connect.ProviderSpec {
	connectSpecs := []*connect.ProviderSpec{}
	if specs == nil {
		return connectSpecs
	}
	for i := 0; i < specs.Len(); i += 1 {
		if spec := specs.Get(i); spec != nil {
			connectSpecs = append(connectSpecs, spec.toConnectProviderSpec())
		}
	}
	return connectSpecs
}
