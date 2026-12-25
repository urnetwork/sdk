//go:build !ios_extension && !js

// The storage that people left on this phone (owner decision 1255). Each person and network has a state directory of its
// own, and signing out of the app alone leaves it whole. Whoever is signed in now, or nobody, sees that there is one, its
// size and when it was used last, so the page can say what takes the space:
//
//	no name  the answer says neither whose it is nor of which network, and has no id
//	no act   nobody deletes it from here. Its own person does after signing in (Sidecar.KeptStorage, or a sign-out that
//	         deletes it). Clearing the app's data deletes everything on the phone, also what the person signed in now has
//
// Only the files' names and sizes and the core's sidecar.json are read: no key, and no Sidecar opens.

package sdk

import (
	"context"
	"os"
	"path/filepath"

	"github.com/urnetwork/sidecar"
)

// Storage on this phone of somebody who isn't signed in.
type SidecarLeftStorage struct {
	// SidecarKeptStorageLeftSignedIn: its person finds it again after signing in. SidecarKeptStorageSignOut: a sign-out
	// left it because it couldn't be read
	ReasonId  string `json:"reason"`
	ByteCount int64  `json:"byte_count"`
	// when one of its files was written last, in ms since the epoch
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
}

type SidecarLeftStorageList struct {
	exportedList[*SidecarLeftStorage]
	// one more is here that couldn't be read
	Partial bool
}

type SidecarLeftStorageCallback interface {
	// storages is nil with an error
	Result(storages *SidecarLeftStorageList, err error)
}

// The storage on this phone of everybody but the person signed in now, whose own the pages of their Sidecar show.
func (self *SidecarAppHost) LeftStorage(callback SidecarLeftStorageCallback) {
	if callback == nil {
		return
	}
	self.stateLock.Lock()
	own := ""
	if self.account != nil {
		own = self.place.instance
	}
	self.stateLock.Unlock()
	go func() {
		callback.Result(traceWithReturnError(func() (*SidecarLeftStorageList, error) {
			storages, partial, err := self.platform.leftStorage(own)
			if err != nil {
				return nil, err
			}
			list := &SidecarLeftStorageList{exportedList: *newExportedList[*SidecarLeftStorage](), Partial: partial}
			for _, storage := range storages {
				reasonId := SidecarKeptStorageSignOut
				if storage.KeysKept {
					reasonId = SidecarKeptStorageLeftSignedIn
				}
				list.addAll(&SidecarLeftStorage{ReasonId: reasonId, ByteCount: storage.ByteCount, LastUsedAtMillis: storage.ChangedAt.UnixMilli()})
			}
			return list, nil
		}))
	}()
}

// LeftStorage for the pages of a Sidecar this host opened (Sidecar.leftByOthers).
func (self *SidecarAppHost) eachLeftStorage(ctx context.Context, each func(byteCount int64, lastUsedAtMillis int64)) (partial bool, err error) {
	answered := make(chan func() (*SidecarLeftStorageList, error), 1)
	self.LeftStorage(sidecarLeftStorageAnswer(func(storages *SidecarLeftStorageList, err error) {
		answered <- func() (*SidecarLeftStorageList, error) { return storages, err }
	}))
	select {
	case answer := <-answered:
		storages, err := answer()
		if err != nil {
			return false, err
		}
		for _, storage := range storages.getAll() {
			each(storage.ByteCount, storage.LastUsedAtMillis)
		}
		return storages.Partial, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

type sidecarLeftStorageAnswer func(storages *SidecarLeftStorageList, err error)

// See SidecarLeftStorageCallback.
func (self sidecarLeftStorageAnswer) Result(storages *SidecarLeftStorageList, err error) {
	self(storages, err)
}

func (self *sidecarAppPhone) leftStorage(except string) (storages []sidecar.SidecarStateStorage, partial bool, err error) {
	entries, err := os.ReadDir(self.settings.StateRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == except {
			continue
		}
		// asked first, for opening the files' store makes what is missing of it
		if _, err := os.Lstat(filepath.Join(self.stateDir(entry.Name()), "sidecar.json")); err != nil {
			partial = partial || !os.IsNotExist(err)
			continue
		}
		args, err := self.instanceArgs(entry.Name())
		if err != nil {
			partial = true
			continue
		}
		found, err := sidecar.SidecarStateStorages(args)
		if err != nil {
			partial = true
			continue
		}
		storages = append(storages, found...)
	}
	return storages, partial, nil
}
