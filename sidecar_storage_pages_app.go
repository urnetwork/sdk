//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_storage_pages_app.go -- an app's half of sidecar_storage_pages_source.go: its folder seam, its presence key, and
// ur daemon in place of a core of its own.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func (self *Sidecar) storagePageFiles() *sidecarStoragePageFiles {
	return &sidecarStoragePageFiles{open: self.pickedStorageFiles}
}

// What the person picked to bring back: through the app's folder seam where it set one, else a folder or one file at an
// absolute path.
func (self *Sidecar) pickedStorageFiles(file string) (sidecar.StorageFolder, error) {
	self.stateLock.Lock()
	folders := self.storageFolders
	self.stateLock.Unlock()
	if folders != nil {
		return newSidecarStorageSeamFolder(folders, file), nil
	}
	return sidecar.OpenStoragePicked(file)
}

func (self *Sidecar) storagePages(files *sidecarStoragePageFiles) sidecarStoragePagesBackend {
	if _, remote := self.backends(); remote != nil {
		return &sidecarStoragePagesDaemon{owner: self, remote: remote}
	}
	return &sidecarStoragePagesCore{owner: self, files: files}
}

func (self *Sidecar) storageCopiesPresence(ctx context.Context) sidecar.SidecarPresenceCheck {
	return sidecarActCheckOf(self.presenceSigner, SidecarPresenceActStoreIndexer, "")
}

// The pages over ur daemon.
type sidecarStoragePagesDaemon struct {
	owner  *Sidecar
	remote sidecarBackend
}

type sidecarStoragePagesEvents func()

func (self sidecarStoragePagesEvents) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && sidecarStoragePagesHear(sidecar.SidecarEventKind(event.Kind)) {
		self()
	}
}

func (self *sidecarStoragePagesDaemon) follow(ctx context.Context, changed func()) {
	sub := self.owner.AddEventListener(sidecarStoragePagesEvents(changed))
	context.AfterFunc(ctx, sub.Close)
}

// One page of the daemon's, on a session of its own since an act takes long.
func sidecarStoragePagesDaemonRead[T any](ctx context.Context, self *sidecarStoragePagesDaemon, method string) (*T, error) {
	return sidecarDaemonCall[T](ctx, self.remote, method, false, func(network string) any {
		return &sidecar.DaemonStoragePageParams{Network: network}
	})
}

func (self *sidecarStoragePagesDaemon) act(ctx context.Context, method string, paramsOf func(network string) any) error {
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	reply := &sidecar.DaemonStoragePageReply{}
	if err := session.call(ctx, method, paramsOf(sidecarBackendNetwork(self.remote)), true, reply); err != nil {
		return err
	}
	return reply.Err()
}

func (self *sidecarStoragePagesDaemon) join(ctx context.Context) (*sidecar.StorageJoinPage, error) {
	return sidecarStoragePagesDaemonRead[sidecar.StorageJoinPage](ctx, self, sidecar.DaemonMethodStorageJoinPage)
}

func (self *sidecarStoragePagesDaemon) joinAct(ctx context.Context, act *sidecar.StorageJoinAct) error {
	return self.act(ctx, sidecar.DaemonMethodStorageJoinAct, func(network string) any {
		return &sidecar.DaemonStorageJoinActParams{Network: network, StorageJoinAct: *act}
	})
}

func (self *sidecarStoragePagesDaemon) bringBack(ctx context.Context) (*sidecar.StorageBringBackPage, error) {
	return sidecarStoragePagesDaemonRead[sidecar.StorageBringBackPage](ctx, self, sidecar.DaemonMethodStorageBringBackPage)
}

func (self *sidecarStoragePagesDaemon) bringBackAct(ctx context.Context, act *sidecar.StorageBringBackAct, file string) error {
	sent := *act
	sent.Dir = file
	if act.Code != nil {
		defer act.Code.Erase()
		words, err := act.Code.Words()
		if err != nil {
			return err
		}
		sent.Words = words
	}
	return self.act(ctx, sidecar.DaemonMethodStorageBringBackAct, func(network string) any {
		return &sidecar.DaemonStorageBringBackActParams{Network: network, StorageBringBackAct: sent}
	})
}

func (self *sidecarStoragePagesDaemon) copies(ctx context.Context) (*sidecar.StorageCopies, error) {
	return sidecarStoragePagesDaemonRead[sidecar.StorageCopies](ctx, self, sidecar.DaemonMethodStorageCopiesPage)
}

// A designation is countersigned where the network's rules ask for it: the daemon builds it, this app's key signs.
func (self *sidecarStoragePagesDaemon) copiesAct(ctx context.Context, act *sidecar.StorageCopiesAct) error {
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	network := sidecarBackendNetwork(self.remote)
	reply := &sidecar.DaemonStoragePageReply{}
	refusal, err := sidecarRemotePresenceAct(ctx, session, network, sidecar.DaemonMethodStorageCopiesBegin,
		&sidecar.DaemonStorageCopiesActParams{Network: network, StorageCopiesAct: *act}, sidecar.DaemonMethodStorageCopiesFinish, self.owner.presenceSigner, reply)
	switch {
	case err != nil:
		return err
	case refusal != nil:
		return &sidecar.StorageRefusalError{Code: refusal.Code}
	}
	return reply.Err()
}
