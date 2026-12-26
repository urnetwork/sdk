//go:build !ios_extension && !js

// What earlier sign-ins left on this device, and its erase, for the screen where nobody is signed in (owner decision 1471).
// Its person may have no way back to it, so the app offers the erase there itself:
//
//	LeftData       when the signed-out screen opens. Some false: the screen shows nothing of it
//	EraseLeftData  after the person said yes to the question that says what is lost. The app asks that question, and calls
//	               this for nothing else: never by itself, never for an agent, never as the end of a sign-out
//
// The answer says neither whose the data is nor of which network. With somebody signed in there is nothing to see and
// nothing goes: what is theirs has a sign-out of its own. The app's own network space says whether anybody is, since a phone
// app has a host before it has a device.

package sdk

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/urnetwork/sidecar"
)

// EraseLeftData's code while the data is in use: somebody signed in meanwhile, or, on a computer, ur runs. Nothing changed
// of what is in use.
const SidecarLeftDataInUse = "in_use"

// EraseLeftData's code on a Mac where ur runs that the app didn't start. Nothing changed. ur logout is its way out, and the
// app says so.
const SidecarLeftDataOtherUr = "other_ur"

type SidecarLeftData struct {
	// anything of a network at all, its keys alone included
	Some bool `json:"some"`
	// what its storage takes, zero where there is none or it can't be read
	ByteCount int64 `json:"byte_count"`
	// when one of its files was written last, in ms since the epoch, zero for no such file
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
	// a Mac's: an ur that the app didn't start has it, so the app can't erase it and names ur logout instead
	OtherUr bool `json:"other_ur"`
}

type SidecarLeftDataCallback interface {
	// left is nil with an error
	Result(left *SidecarLeftData, err error)
}

var (
	errSidecarLeftDataInUse   = errors.New("the data on this device is in use")
	errSidecarLeftDataOtherUr = errors.New("the data on this device is in use by an ur that the app didn't start")
)

func (self *SidecarLeftData) add(left sidecar.SidecarStateLeft) {
	self.Some = self.Some || left.Some
	self.ByteCount += left.ByteCount
	if !left.ChangedAt.IsZero() {
		self.LastUsedAtMillis = max(self.LastUsedAtMillis, left.ChangedAt.UnixMilli())
	}
}

func newSidecarLeftDataResult(err error) *SidecarResult {
	result := sidecarResultOf("", err)
	switch {
	case errors.Is(err, errSidecarLeftDataInUse):
		result.Code = SidecarLeftDataInUse
	case errors.Is(err, errSidecarLeftDataOtherUr):
		result.Code = SidecarLeftDataOtherUr
	}
	return result
}

// Whether the app of networkSpace holds a sign-in, one that asks to be renewed included. Yes where that can't be read.
func sidecarHoldsSignIn(networkSpace *NetworkSpace) bool {
	if networkSpace == nil || networkSpace.GetAsyncLocalState() == nil {
		return true
	}
	auth, err := networkSpace.GetAsyncLocalState().GetLocalState().GetAuthStateSnapshot()
	return err != nil || auth.GetByJwt() != "" || auth.GetByClientJwt() != ""
}

// What earlier sign-ins left on this phone, for the app of networkSpace.
func (self *SidecarAppHost) LeftData(networkSpace *NetworkSpace, callback SidecarLeftDataCallback) {
	if callback == nil {
		return
	}
	go func() {
		callback.Result(traceWithReturnError(func() (*SidecarLeftData, error) { return self.leftData(networkSpace) }))
	}()
}

func (self *SidecarAppHost) leftData(networkSpace *NetworkSpace) (*SidecarLeftData, error) {
	left := &SidecarLeftData{}
	if sidecarHoldsSignIn(networkSpace) || self.hasAccount() {
		return left, nil
	}
	instances, err := self.platform.states()
	if err != nil {
		return nil, err
	}
	for _, instance := range instances {
		one, err := self.platform.left(instance)
		if err != nil {
			return nil, err
		}
		left.add(one)
	}
	return left, nil
}

func (self *SidecarAppHost) hasAccount() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.account != nil
}

// Erases everything that earlier sign-ins left on this phone, of every person and network. The same call goes on with one
// that left something.
func (self *SidecarAppHost) EraseLeftData(networkSpace *NetworkSpace, callback SidecarResultCallback) {
	go func() {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseLeftData(self.ctx, networkSpace) })
		if callback != nil {
			callback.Result(newSidecarLeftDataResult(err), nil)
		}
	}()
}

// One state that fails holds up no other.
func (self *SidecarAppHost) eraseLeftData(ctx context.Context, networkSpace *NetworkSpace) error {
	if sidecarHoldsSignIn(networkSpace) {
		return errSidecarLeftDataInUse
	}
	instances, err := self.platform.states()
	if err != nil {
		return err
	}
	errs := []error{}
	for _, instance := range instances {
		if err := self.holdLeft(ctx, instance); err != nil {
			return errors.Join(append(errs, err)...)
		}
		err := self.platform.eraseLeft(instance)
		self.update(func() {
			self.freeWithLock(instance)
			if err == nil {
				self.leftErasedWithLock(instance)
			}
		})
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Waits until nothing has the state in instance, which the sign-in before may still be closing, and holds it: whoever signs
// in meanwhile waits for the erase.
func (self *SidecarAppHost) holdLeft(ctx context.Context, instance string) error {
	for {
		freed := self.freed.NotifyChannel()
		held, err := func() (bool, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed || self.account != nil {
				return false, errSidecarLeftDataInUse
			}
			if self.inUseWithLock(instance) {
				return false, nil
			}
			self.busy[instance] += 1
			return true, nil
		}()
		if held || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-freed:
		}
	}
}

// Nothing of instance is here any more, so the page of a network that was deleted has nothing to offer of it either.
func (self *SidecarAppHost) leftErasedWithLock(instance string) {
	self.enrolled[instance] = ""
	deletion := self.deletions[instance]
	if deletion == nil || deletion.record.Erased {
		return
	}
	deletion.record = sidecarAppDeletedNetwork{NetworkId: deletion.record.NetworkId, Erased: true, instance: instance}
	deletion.refusal = nil
	record := deletion.record
	self.step(func() { self.platform.keepDeletedNetwork(record) })
	self.deletionsChangedWithLock()
}

// --- the phone's ---

// See sidecarAppPlatform.
func (self *sidecarAppPhone) states() ([]string, error) {
	entries, err := os.ReadDir(self.settings.StateRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	instances := []string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		// asked first, for opening the files' store makes what is missing of it
		if _, err := os.Lstat(filepath.Join(self.stateDir(entry.Name()), "sidecar.json")); !errors.Is(err, fs.ErrNotExist) {
			instances = append(instances, entry.Name())
		}
	}
	return instances, nil
}

func (self *sidecarAppPhone) left(instance string) (sidecar.SidecarStateLeft, error) {
	args, err := self.instanceArgs(instance)
	if err != nil {
		return sidecar.SidecarStateLeft{}, err
	}
	return sidecar.SidecarStateLeftOf(args)
}

func (self *sidecarAppPhone) eraseLeft(instance string) error {
	args, err := self.instanceArgs(instance)
	if err != nil {
		return err
	}
	if err := sidecar.EraseSidecarStateLeft(context.Background(), args, sidecarAppNoWorkspaceDirectory, sidecar.SidecarActConfirmed); err != nil {
		return err
	}
	return self.removeFileBeside(instance, sidecarAppEnrolledUnderSuffix)
}
