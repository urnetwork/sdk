//go:build !ios_extension && !js

// What earlier sign-ins left on this device, and its erase, for the screen where nobody is signed in (owner decision 1471).
// Its person may have no way back to it, so the app offers the erase there itself:
//
//	LeftData       when the signed-out screen opens. Some false: the screen shows nothing of it
//	EraseLeftData  after the person said yes to the question that says what is lost. The app asks that question, and calls
//	               this for nothing else: never by itself, never for an agent, never as the end of a sign-out
//
// The question names every network of Networks, and the person can leave one out: EraseLeftData takes the ones they left
// chosen, and the others stay as they are. On a computer one of them may be that of their own ur in the terminal, which runs
// nothing at the moment, and nothing in the state tells the two apart: where a chosen one is Enrolled the question says that
// ur is signed out of it too. Whose the data is, nothing says. With somebody signed in there is nothing to see and
// nothing goes: what is theirs has a sign-out of its own. The app's own network space says whether anybody is, since a phone
// app has a host before it has a device.

package sdk

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// EraseLeftData's code while the data is in use: somebody signed in meanwhile, or, on a computer, ur runs. Nothing changed
// of what is in use.
const SidecarLeftDataInUse = "in_use"

// EraseLeftData's code on a Mac where ur runs that the app didn't start. Nothing changed. ur logout is its way out, and the
// app says so.
const SidecarLeftDataOtherUr = "other_ur"

// One network of what is left, a row of the question.
type SidecarLeftNetwork struct {
	// what EraseLeftData takes for it
	Id string `json:"id"`
	// both empty for data that can't be read: nothing says of which networks it is
	NetworkId   string `json:"network_id"`
	NetworkName string `json:"network_name"`
	// this device is in the network as far as its data says: on a computer ur is signed out of it by the erase
	Enrolled         bool  `json:"enrolled"`
	ByteCount        int64 `json:"byte_count"`
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
}

type SidecarLeftNetworkList struct {
	exportedList[*SidecarLeftNetwork]
}

func NewSidecarLeftNetworkList() *SidecarLeftNetworkList {
	return &SidecarLeftNetworkList{exportedList: *newExportedList[*SidecarLeftNetwork]()}
}

type SidecarLeftData struct {
	// anything of a network at all, its keys alone included
	Some bool `json:"some"`
	// what its storage takes, zero where there is none or it can't be read
	ByteCount int64 `json:"byte_count"`
	// when one of its files was written last, in ms since the epoch, zero for no such file
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
	// a Mac's: an ur that the app didn't start has it, so the app can't erase it and names ur logout instead
	OtherUr bool `json:"other_ur"`
	// every network there is something of, never nil, and never empty where Some is true and OtherUr false
	Networks *SidecarLeftNetworkList `json:"networks"`
}

func newSidecarLeftData() *SidecarLeftData {
	return &SidecarLeftData{Networks: NewSidecarLeftNetworkList()}
}

// A row's id: the state it is in, which a phone has one of for each person and network, and the network, empty for a state
// that can't be read.
func sidecarLeftId(instance string, networkId string) string {
	return instance + "/" + networkId
}

// The networks that ids, the question's rows that the person left chosen, name in each state: none in one that can't be
// read. errSidecarLeftDataUnnamed for no row at all.
func sidecarLeftChosen(ids *StringList) (map[string][]sidecar.Id, error) {
	chosen := map[string][]sidecar.Id{}
	if ids == nil || ids.Len() == 0 {
		return nil, errSidecarLeftDataUnnamed
	}
	for i := range ids.Len() {
		instance, text, ok := strings.Cut(ids.Get(i), "/")
		if !ok {
			return nil, errSidecarLeftDataUnnamed
		}
		if text == "" {
			chosen[instance] = append(chosen[instance], []sidecar.Id{}...)
			continue
		}
		networkId, err := sidecar.ParseId(text)
		if err != nil {
			return nil, err
		}
		chosen[instance] = append(chosen[instance], networkId)
	}
	return chosen, nil
}

type SidecarLeftDataCallback interface {
	// left is nil with an error
	Result(left *SidecarLeftData, err error)
}

var (
	errSidecarLeftDataInUse   = errors.New("the data on this device is in use")
	errSidecarLeftDataOtherUr = errors.New("the data on this device is in use by an ur that the app didn't start")
	errSidecarLeftDataUnnamed = errors.New("the erase names no network")
)

func (self *SidecarLeftData) add(instance string, left sidecar.SidecarStateLeft) {
	usedAt := func(changedAt time.Time) int64 {
		if changedAt.IsZero() {
			return 0
		}
		return changedAt.UnixMilli()
	}
	self.Some = self.Some || left.Some
	self.ByteCount += left.ByteCount
	self.LastUsedAtMillis = max(self.LastUsedAtMillis, usedAt(left.ChangedAt))
	for _, network := range left.Networks {
		self.Networks.Add(&SidecarLeftNetwork{
			Id: sidecarLeftId(instance, network.NetworkId.String()), NetworkId: network.NetworkId.String(), NetworkName: network.NetworkName,
			Enrolled: network.Enrolled, ByteCount: network.ByteCount, LastUsedAtMillis: usedAt(network.ChangedAt),
		})
	}
	if left.Some && len(left.Networks) == 0 {
		self.Networks.Add(&SidecarLeftNetwork{Id: sidecarLeftId(instance, "")})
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
	left := newSidecarLeftData()
	self.followKeptPurchases(networkSpace)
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
		left.add(instance, one)
	}
	return left, nil
}

func (self *SidecarAppHost) hasAccount() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.account != nil
}

// Erases what earlier sign-ins left on this phone of the networks of ids, the ids of LeftData's rows that the person left
// chosen. The same call goes on with one that left something of them.
func (self *SidecarAppHost) EraseLeftData(networkSpace *NetworkSpace, ids *StringList, callback SidecarResultCallback) {
	go func() {
		_, err := traceWithReturnError(func() (any, error) { return nil, self.eraseLeftData(self.ctx, networkSpace, ids) })
		if callback != nil {
			callback.Result(newSidecarLeftDataResult(err), nil)
		}
	}()
}

// One state that fails holds up no other.
func (self *SidecarAppHost) eraseLeftData(ctx context.Context, networkSpace *NetworkSpace, ids *StringList) error {
	if sidecarHoldsSignIn(networkSpace) {
		return errSidecarLeftDataInUse
	}
	chosen, err := sidecarLeftChosen(ids)
	if err != nil {
		return err
	}
	instances, err := self.platform.states()
	if err != nil {
		return err
	}
	errs := []error{}
	for _, instance := range instances {
		networkIds, ok := chosen[instance]
		if !ok {
			continue
		}
		if err := self.holdLeft(ctx, instance); err != nil {
			return errors.Join(append(errs, err)...)
		}
		whole, err := self.platform.eraseLeft(instance, networkIds)
		if err == nil {
			err = eraseSidecarKeptPurchasesIn(sidecarKeptPurchaseStoreOf(networkSpace), instance, networkIds)
		}
		self.update(func() {
			self.freeWithLock(instance)
			if whole {
				self.leftErasedWithLock(instance)
				self.eraseFillWithLock(instance)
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

func (self *sidecarAppPhone) eraseLeft(instance string, networkIds []sidecar.Id) (bool, error) {
	args, err := self.instanceArgs(instance)
	if err != nil {
		return false, err
	}
	if err := sidecar.EraseSidecarStateLeft(context.Background(), args, sidecarAppNoWorkspaceDirectory, networkIds, sidecar.SidecarActConfirmed); err != nil {
		return false, err
	}
	if left, err := sidecar.SidecarStateLeftOf(args); err != nil || left.Some {
		return false, err
	}
	return true, self.removeFileBeside(instance, sidecarAppEnrolledUnderSuffix)
}
