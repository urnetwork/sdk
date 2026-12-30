//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_storage_pages_source.go -- where the pages of bringing files into a storage and of its full copies read and act:
// the core in this process, natively and in ur.io's page Worker (sidecar's storage_pages.go), or ur daemon
// (sidecar_storage_pages_daemon.go). The core judges every act again, and its refusal is the answer.

import (
	"context"
	"errors"
	"runtime"

	"github.com/urnetwork/sidecar"
)

// The calls behind the pages. An act answers a *sidecar.StorageRefusalError where it did nothing.
type sidecarStoragePagesBackend interface {
	join(ctx context.Context) (*sidecar.StorageJoinPage, error)
	joinAct(ctx context.Context, act *sidecar.StorageJoinAct) error
	bringBack(ctx context.Context) (*sidecar.StorageBringBackPage, error)
	// file is what the person picked, for a check
	bringBackAct(ctx context.Context, act *sidecar.StorageBringBackAct, file string) error
	copies(ctx context.Context) (*sidecar.StorageCopies, error)
	copiesAct(ctx context.Context, act *sidecar.StorageCopiesAct) error
	// calls changed when one of the pages may have changed, until ctx ends
	follow(ctx context.Context, changed func())
}

// Opens "Bring this device's files in", for the member signed in to api. It shows nothing once they are not.
func (self *Sidecar) OpenStorageJoinViewController(api *Api) *SidecarStorageJoinViewController {
	return newSidecarStorageJoinViewController(self.ctx, newSidecarViewMember(self, api), &sidecarStorageJoinCoreSource{backend: self.storagePages(nil)}, defaultSidecarViewSettings())
}

// Opens "Bring files back", as OpenStorageJoinViewController.
func (self *Sidecar) OpenStorageBringBackViewController(api *Api) *SidecarStorageBringBackViewController {
	files := self.storagePageFiles()
	return newSidecarStorageBringBackViewController(self.ctx, newSidecarViewMember(self, api), &sidecarStorageBringBackCoreSource{backend: self.storagePages(files)}, defaultSidecarViewSettings())
}

// Opens "Full copies", as OpenStorageJoinViewController.
func (self *Sidecar) OpenStorageCopiesViewController(api *Api) *SidecarStorageCopiesViewController {
	return newSidecarStorageCopiesViewController(self.ctx, newSidecarViewMember(self, api), &sidecarStorageCopiesCoreSource{backend: self.storagePages(nil)}, defaultSidecarViewSettings())
}

// How a host opens what the person picked.
type sidecarStoragePageFiles struct {
	open func(file string) (sidecar.StorageFolder, error)
	// lets go of the picked files, nil for a host whose files stay when the page goes
	letGo func()
}

// The core of this process.
type sidecarStoragePagesCore struct {
	owner *Sidecar
	files *sidecarStoragePageFiles
}

func (self *sidecarStoragePagesCore) core() (*sidecar.Sidecar, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return core, nil
}

func (self *sidecarStoragePagesCore) follow(ctx context.Context, changed func()) {
	core, err := self.core()
	if err != nil {
		return
	}
	context.AfterFunc(ctx, core.AddEventCallback(func(event sidecar.SidecarEvent) {
		if sidecarStoragePagesHear(event.Kind) {
			changed()
		}
	}))
}

// Whether an event can change one of the pages.
func sidecarStoragePagesHear(kind sidecar.SidecarEventKind) bool {
	switch kind {
	case sidecar.SidecarEventStorage, sidecar.SidecarEventNetworkStart, sidecar.SidecarEventState, sidecar.SidecarEventWaiting:
		return true
	}
	return false
}

func (self *sidecarStoragePagesCore) join(ctx context.Context) (*sidecar.StorageJoinPage, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	return core.StorageJoinPage(ctx)
}

func (self *sidecarStoragePagesCore) joinAct(ctx context.Context, act *sidecar.StorageJoinAct) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	return core.ActOnStorageJoin(ctx, act, sidecar.SidecarActConfirmed)
}

func (self *sidecarStoragePagesCore) bringBack(ctx context.Context) (*sidecar.StorageBringBackPage, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	return core.StorageBringBackPage(ctx)
}

func (self *sidecarStoragePagesCore) bringBackAct(ctx context.Context, act *sidecar.StorageBringBackAct, file string) error {
	core, err := self.core()
	if err != nil {
		if act.Code != nil {
			act.Code.Erase()
		}
		return err
	}
	if act.Act == sidecar.StorageBringBackActCheck {
		folder, err := self.files.open(file)
		if err != nil {
			return &sidecar.StorageRefusalError{Code: sidecar.StorageRefusalFolder, Message: "the folder can't be read"}
		}
		act.Folder, act.Close = folder, self.files.letGo
	}
	return core.ActOnStorageBringBack(ctx, act, sidecar.SidecarActConfirmed)
}

func (self *sidecarStoragePagesCore) copies(ctx context.Context) (*sidecar.StorageCopies, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	return core.StorageCopies(ctx)
}

func (self *sidecarStoragePagesCore) copiesAct(ctx context.Context, act *sidecar.StorageCopiesAct) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	return core.ActOnStorageCopies(ctx, act, sidecar.SidecarActConfirmed, self.owner.storageCopiesPresence(ctx))
}

// An act's answer as a result's. The core's own refusal is an answer, and any other error is one that was lost.
func sidecarStoragePageResult(err error) (*SidecarResult, error) {
	var refusal *sidecar.StorageRefusalError
	switch {
	case err == nil:
		return &SidecarResult{Ok: true}, nil
	case errors.As(err, &refusal):
		return &SidecarResult{Code: refusal.Code, Message: refusal.Message}, nil
	case errors.Is(err, errSidecarPresenceRefused):
		return &SidecarResult{Code: sidecarStorageCodeNotUnlocked}, nil
	case runtime.GOOS == "js" && errors.Is(err, errSidecarPresenceNoSigner):
		return &SidecarResult{Code: SidecarStorageNoticeNoKey}, nil
	case errors.Is(err, sidecar.ErrSidecarActPresence), errors.Is(err, errSidecarPresenceNoSigner):
		return &SidecarResult{Code: SidecarStorageNoticeNoUnlock}, nil
	}
	return nil, err
}

// See sidecarStorageJoinSource.
type sidecarStorageJoinCoreSource struct {
	backend sidecarStoragePagesBackend
}

func (self *sidecarStorageJoinCoreSource) follow(ctx context.Context, changed func()) {
	self.backend.follow(ctx, changed)
}

func (self *sidecarStorageJoinCoreSource) reading(ctx context.Context) (*sidecar.StorageJoinPage, error) {
	return self.backend.join(ctx)
}

func (self *sidecarStorageJoinCoreSource) answer(ctx context.Context, answer *sidecar.StorageJoinAnswer) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.joinAct(ctx, &sidecar.StorageJoinAct{Act: sidecar.StorageJoinActAnswer, Answer: answer}))
}

func (self *sidecarStorageJoinCoreSource) askAgain(ctx context.Context) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.joinAct(ctx, &sidecar.StorageJoinAct{Act: sidecar.StorageJoinActAskAgain}))
}

func (self *sidecarStorageJoinCoreSource) readers(ctx context.Context, reader *sidecar.StorageBroughtReader, allow bool) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.joinAct(ctx, &sidecar.StorageJoinAct{
		Act: sidecar.StorageJoinActReaders, RepoId: &reader.RepoId, Allow: allow, ReadersMark: reader.Mark,
	}))
}

func (self *sidecarStorageJoinCoreSource) seen(ctx context.Context) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.joinAct(ctx, &sidecar.StorageJoinAct{Act: sidecar.StorageJoinActSeen}))
}

func (self *sidecarStorageJoinCoreSource) bring(ctx context.Context, repoId *sidecar.Id) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.joinAct(ctx, &sidecar.StorageJoinAct{Act: sidecar.StorageJoinActBring, RepoId: repoId}))
}

// See sidecarStorageBringBackSource.
type sidecarStorageBringBackCoreSource struct {
	backend sidecarStoragePagesBackend
}

func (self *sidecarStorageBringBackCoreSource) follow(ctx context.Context, changed func()) {
	self.backend.follow(ctx, changed)
}

func (self *sidecarStorageBringBackCoreSource) reading(ctx context.Context) (*sidecar.StorageBringBackPage, error) {
	return self.backend.bringBack(ctx)
}

func (self *sidecarStorageBringBackCoreSource) check(ctx context.Context, file string) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.bringBackAct(ctx, &sidecar.StorageBringBackAct{Act: sidecar.StorageBringBackActCheck}, file))
}

func (self *sidecarStorageBringBackCoreSource) checkCopy(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, sidecar.StorageBringBackActCheckCopy)
}

func (self *sidecarStorageBringBackCoreSource) open(ctx context.Context, code *sidecar.RecoveryCode) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.bringBackAct(ctx, &sidecar.StorageBringBackAct{Act: sidecar.StorageBringBackActOpen, Code: code}, ""))
}

func (self *sidecarStorageBringBackCoreSource) choose(ctx context.Context, keys []string, on bool) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.bringBackAct(ctx, &sidecar.StorageBringBackAct{Act: sidecar.StorageBringBackActChoose, Keys: keys, On: on}, ""))
}

func (self *sidecarStorageBringBackCoreSource) act(ctx context.Context, act string) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.bringBackAct(ctx, &sidecar.StorageBringBackAct{Act: act}, ""))
}

func (self *sidecarStorageBringBackCoreSource) bring(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, sidecar.StorageBringBackActBring)
}

func (self *sidecarStorageBringBackCoreSource) cancel(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, sidecar.StorageBringBackActCancel)
}

func (self *sidecarStorageBringBackCoreSource) giveUp(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, sidecar.StorageBringBackActGiveUp)
}

func (self *sidecarStorageBringBackCoreSource) seen(ctx context.Context) (*SidecarResult, error) {
	return self.act(ctx, sidecar.StorageBringBackActSeen)
}

// See sidecarStorageCopiesSource.
type sidecarStorageCopiesCoreSource struct {
	backend sidecarStoragePagesBackend
}

func (self *sidecarStorageCopiesCoreSource) follow(ctx context.Context, changed func()) {
	self.backend.follow(ctx, changed)
}

func (self *sidecarStorageCopiesCoreSource) reading(ctx context.Context) (*sidecar.StorageCopies, error) {
	return self.backend.copies(ctx)
}

func (self *sidecarStorageCopiesCoreSource) setCopy(ctx context.Context, sidecarId sidecar.Id, on bool) (*SidecarResult, error) {
	act := sidecar.StorageCopiesActRemove
	if on {
		act = sidecar.StorageCopiesActAdd
	}
	return sidecarStoragePageResult(self.backend.copiesAct(ctx, &sidecar.StorageCopiesAct{Act: act, SidecarId: &sidecarId}))
}

func (self *sidecarStorageCopiesCoreSource) deleteCopy(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.copiesAct(ctx, &sidecar.StorageCopiesAct{Act: sidecar.StorageCopiesActDelete, SidecarId: &sidecarId}))
}

func (self *sidecarStorageCopiesCoreSource) takeOver(ctx context.Context, sidecarId sidecar.Id, missingMark string) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.copiesAct(ctx, &sidecar.StorageCopiesAct{
		Act: sidecar.StorageCopiesActTakeOver, SidecarId: &sidecarId, MissingMark: missingMark,
	}))
}

func (self *sidecarStorageCopiesCoreSource) holderLost(ctx context.Context, sidecarId sidecar.Id) (*SidecarResult, error) {
	return sidecarStoragePageResult(self.backend.copiesAct(ctx, &sidecar.StorageCopiesAct{Act: sidecar.StorageCopiesActHolderLost, SidecarId: &sidecarId}))
}
