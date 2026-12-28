//go:build !sidecar_page

package sdk

// device_local_unique_exit_rotation.go -- what a rotation of the device's
// unique exit comes to (Device.RotateUniqueIp, the apps' "New address"), so a
// screen can say it. A rotation answers later than the tap that asked for it,
// and in five ways: the exit moved, the platform refused it for now (once a
// minute, 60 times a day), the location has no other unique exit, it failed,
// or its answer was lost and nobody knows. RotateUniqueIp alone only says that
// it was asked for.
//
// A refused rotation leaves the device on the exit it has, so it changes
// neither the connection nor the exit filter status, which is about the
// connection.

import (
	"errors"
	"sync"

	"github.com/urnetwork/connect"
)

// Device.GetUniqueIpRotationState. Keep these untyped so gomobile exports them
// on every app platform.
const (
	// there is nothing to rotate: Unique IP is off or refused, the device is
	// not connected, or its destination names a provider
	UniqueIpRotationStateUnavailable = ""
	// Unique IP is on, and the device waits for its first exit
	UniqueIpRotationStateWaiting = "waiting"
	// the exit can be rotated
	UniqueIpRotationStateReady = "ready"
	// a rotation was asked for and is not answered yet
	UniqueIpRotationStateChanging = "changing"
	// what the last rotation came to, for a while after it
	// (deviceUniqueExitSettings.RotationOutcomeDuration). The exit can be
	// rotated again in each of them.
	//
	// the device has a new exit
	UniqueIpRotationStateChanged = "changed"
	// refused for now: too many rotations. The exit stays
	UniqueIpRotationStateRateLimited = "rate_limited"
	// refused: the location has no other unique exit. The exit stays
	UniqueIpRotationStateNoSupply = "no_supply"
	// the answer was lost: the exit may have moved. The device reads its exit
	// again, and the state becomes changed when it did
	UniqueIpRotationStateUnconfirmed = "unconfirmed"
	// it failed, and the exit stays
	UniqueIpRotationStateFailed = "failed"
)

// fires on every change of `Device.GetUniqueIpRotationState`, with the new
// state. Called with no lock held, on an sdk goroutine.
type UniqueIpRotationStateChangeListener interface {
	UniqueIpRotationStateChanged(uniqueIpRotationState string)
}

// What an answered rotation came to. previousProviderClientId is the exit's
// provider before it.
func uniqueExitRotationOutcome(
	previousProviderClientId connect.Id,
	result *connect.ClientExitResult,
	err error,
) string {
	switch {
	case err != nil:
		if uniqueExitRotationRefused(err) {
			return UniqueIpRotationStateFailed
		}
		return UniqueIpRotationStateUnconfirmed
	case result.Error != nil && result.Error.RateLimited:
		return UniqueIpRotationStateRateLimited
	case result.Error != nil && result.Error.NoUniqueSupply:
		return UniqueIpRotationStateNoSupply
	case result.Error != nil || result.Exit == nil || result.Exit.ProviderClientId == previousProviderClientId:
		return UniqueIpRotationStateFailed
	default:
		return UniqueIpRotationStateChanged
	}
}

// Whether a failed rotation certainly did not run: it was never sent, or the
// server answered that it did not take it. Any other failure lost the answer.
func uniqueExitRotationRefused(err error) bool {
	switch ApiErrorKindFor(err) {
	case ApiErrorKindNotSent, ApiErrorKindRetryShortly:
		return true
	case ApiErrorKindFailed:
		var statusError *connect.HttpStatusError
		return errors.As(err, &statusError) && statusError != nil && statusError.StatusCode < 500
	default:
		return false
	}
}

// The rotation state and its listeners. Safe for concurrent use; listeners are
// called with no lock held.
type deviceLocalUniqueIpRotationState struct {
	stateLock sync.Mutex
	state     string
	listeners *connect.CallbackList[UniqueIpRotationStateChangeListener]
}

func newDeviceLocalUniqueIpRotationState() *deviceLocalUniqueIpRotationState {
	return &deviceLocalUniqueIpRotationState{
		state:     UniqueIpRotationStateUnavailable,
		listeners: connect.NewCallbackList[UniqueIpRotationStateChangeListener](),
	}
}

// Applies a state at once. Returns the listeners' notification when it is a
// change, to run with no lock held.
func (self *deviceLocalUniqueIpRotationState) set(state string) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.state == state {
		return nil
	}
	self.state = state
	listeners := self.listeners.Get()
	return func() {
		// the state as it stands when the listeners hear of it, so the last to
		// run tells the current one whatever order they run in
		state := self.get()
		for _, listener := range listeners {
			connect.HandleError(func() {
				listener.UniqueIpRotationStateChanged(state)
			})
		}
	}
}

func (self *deviceLocalUniqueIpRotationState) get() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.state
}

// GetUniqueIpRotationState is whether the device's unique exit can be rotated
// now, and what the last rotation came to: one of the UniqueIpRotationState
// values.
func (self *DeviceLocal) GetUniqueIpRotationState() string {
	if self.uniqueIpRotationState == nil {
		return UniqueIpRotationStateUnavailable
	}
	return self.uniqueIpRotationState.get()
}

func (self *DeviceLocal) AddUniqueIpRotationStateChangeListener(listener UniqueIpRotationStateChangeListener) Sub {
	if self.uniqueIpRotationState == nil {
		return newSub(func() {})
	}
	listeners := self.uniqueIpRotationState.listeners
	callbackId := listeners.Add(listener)
	return newSub(func() {
		listeners.Remove(callbackId)
	})
}

// The controller's rotation state, onto the device's.
func (self *DeviceLocal) uniqueExitRotationStateChanged(state string) func() {
	if self.uniqueIpRotationState == nil {
		return nil
	}
	return self.uniqueIpRotationState.set(state)
}
