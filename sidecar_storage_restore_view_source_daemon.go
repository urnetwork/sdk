//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_storage_restore_view_source_daemon.go -- "Restore from an export" over the ur services that a desktop app runs in
// its own process, which it reaches as any daemon (sidecar's daemon_storage_restore_wire.go). The daemon runs one check or
// restore at a time, answers at once as it starts and says how far it is only when it is asked, so what runs is asked for
// again and again until it has ended.
//
// A person's own ur daemon answers the same calls. There this page restores nothing: its device starts its storage by itself,
// and ur has the restore (`ur storage restore`).

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	// how often what runs is asked for
	sidecarStorageRestoreDaemonPollInterval = 500 * time.Millisecond
	// how many answers in a row may fail while something runs
	sidecarStorageRestoreDaemonMissMaxCount = 10
	// a call that only ends or lets go of something
	sidecarStorageRestoreDaemonEndTimeout = time.Minute
)

// The params of storage.restore.check: a folder on this computer, by its whole path.
type sidecarControlStorageRestoreCheckParams struct {
	Network string `json:"network,omitempty"`
	Dir     string `json:"dir"`
}

// See sidecarStorageRestoreSource. Safe for concurrent use.
type sidecarStorageRestoreDaemonSource struct {
	owner  *Sidecar
	remote sidecarBackend
	// whether the services are this app's own
	isInApp      func() bool
	pollInterval time.Duration

	stateLock sync.Mutex
	// tells the page that there is another answer, nil while nobody listens
	changed func()
	// the export of the last answer, which restore names
	exportId *sidecar.Id
}

func newSidecarStorageRestoreDaemonSource(owner *Sidecar, remote sidecarBackend, isInApp func() bool) *sidecarStorageRestoreDaemonSource {
	return &sidecarStorageRestoreDaemonSource{
		owner: owner, remote: remote, isInApp: isInApp, pollInterval: sidecarStorageRestoreDaemonPollInterval,
	}
}

func (self *sidecarStorageRestoreDaemonSource) follow(ctx context.Context, changed func()) {
	tell := func() {
		if ctx.Err() == nil {
			changed()
		}
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.changed = tell
	}()
	sub := self.owner.AddEventListener(sidecarStorageRestoreEvents(tell))
	context.AfterFunc(ctx, sub.Close)
}

type sidecarStorageRestoreEvents func()

func (self sidecarStorageRestoreEvents) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch event.Kind {
	case string(sidecar.SidecarEventStorage), string(sidecar.SidecarEventNetworkStart), string(sidecar.SidecarEventState), string(sidecar.SidecarEventWaiting):
		self()
	}
}

func (self *sidecarStorageRestoreDaemonSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

// One call, on a session of its own since some take long. The standing is where the restore stands after it.
func (self *sidecarStorageRestoreDaemonSource) call(
	ctx context.Context,
	method string,
	confirmed bool,
	paramsOf func(network string) any,
) (*sidecar.DaemonStorageRestoreStatus, error) {
	if !self.isInApp() {
		return nil, errSidecarViewUnavailable
	}
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	network := sidecarBackendNetwork(self.remote)
	reply := &sidecar.DaemonStorageRestoreReply{}
	if err := session.call(ctx, method, paramsOf(network), confirmed, reply); err != nil {
		return nil, err
	}
	if network != sidecarBackendNetwork(self.remote) {
		return nil, errSidecarViewNetworkChanged
	}
	if err := reply.Err(); err != nil {
		return nil, err
	}
	if reply.Restore == nil {
		return nil, errSidecarViewUnavailable
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.exportId = nil
	if export := reply.Restore.Export; export != nil {
		self.exportId = &export.ExportId
	}
	return reply.Restore, nil
}

func sidecarStorageRestoreDaemonParams(network string) any {
	return &sidecar.DaemonStorageRestoreParams{Network: network}
}

// The page asks by itself, which is no use of the keychain.
func (self *sidecarStorageRestoreDaemonSource) status(ctx context.Context) (*sidecar.DaemonStorageRestoreStatus, error) {
	return self.call(sidecarQuiet(ctx), sidecar.DaemonMethodStorageRestoreStatus, false, sidecarStorageRestoreDaemonParams)
}

func (self *sidecarStorageRestoreDaemonSource) reading(ctx context.Context) (*sidecarStorageRestoreReading, error) {
	if !self.isInApp() {
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}, nil
	}
	status, err := self.status(ctx)
	switch {
	case err != nil:
		return nil, err
	case status.Phase == sidecar.StorageRestoreAloneNone && !status.InUse && status.Act == sidecar.StorageRestoreAloneActNone:
		// the store opens a while after the sign-in, and until then nobody can say
		return nil, sidecar.ErrStorageStoreUnreachable
	}
	return sidecarStorageRestoreReadingOf(status.Standing()), nil
}

func (self *sidecarStorageRestoreDaemonSource) check(ctx context.Context, file string) (*SidecarStorageRestoreExport, error) {
	_, err := self.call(ctx, sidecar.DaemonMethodStorageRestoreCheck, true, func(network string) any {
		return &sidecarControlStorageRestoreCheckParams{Network: network, Dir: file}
	})
	if err != nil {
		return nil, err
	}
	standing, err := self.awaitEnd(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarStorageRestoreExportOf(standing.Run.Export), nil
}

func (self *sidecarStorageRestoreDaemonSource) restore(ctx context.Context, code *sidecar.RecoveryCode) error {
	self.stateLock.Lock()
	exportId := self.exportId
	self.stateLock.Unlock()
	if err := self.callWithWords(ctx, sidecar.DaemonMethodStorageRestoreStart, exportId, code); err != nil {
		return err
	}
	return self.await(ctx)
}

func (self *sidecarStorageRestoreDaemonSource) goOn(ctx context.Context, code *sidecar.RecoveryCode) error {
	return self.callWithWords(ctx, sidecar.DaemonMethodStorageRestoreContinue, nil, code)
}

// Erases code.
func (self *sidecarStorageRestoreDaemonSource) callWithWords(ctx context.Context, method string, exportId *sidecar.Id, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	words, err := sidecarRecoveryWordsOf(code)
	if err != nil {
		return err
	}
	defer clear(words)
	_, err = self.call(ctx, method, true, func(network string) any {
		return &sidecar.DaemonStorageRestoreWordsParams{Network: network, ExportId: exportId, Words: words}
	})
	return err
}

func (self *sidecarStorageRestoreDaemonSource) await(ctx context.Context) error {
	_, err := self.awaitEnd(ctx)
	return err
}

// Asks until nothing runs, tells the page of each step, and answers how the last act ended. One that was cancelled ended well.
func (self *sidecarStorageRestoreDaemonSource) awaitEnd(ctx context.Context) (*sidecar.StorageRestoreAloneStanding, error) {
	missCount := 0
	for {
		status, err := self.status(ctx)
		switch {
		case err != nil:
			if missCount += 1; sidecarStorageRestoreDaemonMissMaxCount < missCount {
				return nil, err
			}
		case status.Act == sidecar.StorageRestoreAloneActNone:
			standing := status.Standing()
			return standing, standing.Run.Err
		default:
			missCount = 0
			self.tell()
		}
		if err := sidecarViewWait(ctx, self.pollInterval); err != nil {
			return nil, err
		}
	}
}

func (self *sidecarStorageRestoreDaemonSource) otherHolder(ctx context.Context) (SidecarStorageOtherHolder, error) {
	return self.owner.storageOtherHolder(ctx)
}

func (self *sidecarStorageRestoreDaemonSource) holderLost(ctx context.Context, key string) error {
	return self.owner.storageHolderLost(ctx, key)
}

func (self *sidecarStorageRestoreDaemonSource) giveUp(ctx context.Context) error {
	_, err := self.call(ctx, sidecar.DaemonMethodStorageRestoreGiveUp, true, sidecarStorageRestoreDaemonParams)
	return err
}

func (self *sidecarStorageRestoreDaemonSource) cancel() {
	self.end(sidecar.DaemonMethodStorageRestoreCancel)
}

// The folder stays where it is, so a restore goes on without its page.
func (self *sidecarStorageRestoreDaemonSource) leave(closed bool, holds bool) (kept bool) {
	if closed && holds {
		self.end(sidecar.DaemonMethodStorageRestoreLetGo)
	}
	return !closed
}

// Sends method past the page's end. What comes of it, the wait for what runs says.
func (self *sidecarStorageRestoreDaemonSource) end(method string) {
	go connect.HandleError(func() {
		ctx, cancel := context.WithTimeout(self.owner.ctx, sidecarStorageRestoreDaemonEndTimeout)
		defer cancel()
		_, _ = self.call(ctx, method, true, sidecarStorageRestoreDaemonParams)
	})
}

func (self *sidecarStorageRestoreDaemonSource) errorId(err error) string {
	return sidecarStorageRestoreErrorOf(err)
}
