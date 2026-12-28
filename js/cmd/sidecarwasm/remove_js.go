//go:build js && wasm && (sidecar_http || sidecar_page)

// Signing out for good: a person's sidecar leaves this browser (§18.8's sign-out and storage rows). An ordinary sign-out
// from ur.io keeps the sealed state for the person's return; this one signs the browser out of its network, ends the
// sidecar and deletes the database it had open, keys and files together. No other database is named, so another person's
// in the same browser stays as it is.
//
// It works offline too. The network then can't be told, so it goes on listing the browser until the person removes it on
// another device, and the answer says so. The keys are gone all the same: nobody can act as that browser any more.
//
// On the free plan the browser may hold the network's own storage, which nothing opens without those keys, so the two go
// together or not at all (owner decision 1187). One that only this browser uses goes after the person's own yes to that.
// Without it, and where others use the storage or it can't be read, the removal answers what is there and changes
// nothing. Once the core has signed out, a mark stands in the database: a removal that ends in the middle is finished
// before the next start opens anything, the storage first and the keys with the mark last. The core judges the storage
// again as it signs out, so nothing it refuses is ever marked. A page that goes away before the mark leaves the sidecar
// as the core has it: still here, or signed out by the core's own mark, which its next start finishes.
//
// worker.js calls it only as the holder of the person's Web Lock, and asks nothing of this Worker after it but, where
// the database could not be deleted, to remove again.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"syscall/js"
	"time"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
)

// How long each step may take before the next goes ahead without it.
const (
	removeSignOutTimeout = 15 * time.Second
	removeCloseTimeout   = 10 * time.Second
	removeDeleteTimeout  = 10 * time.Second
)

// The mark of a removal that began, in the database's keys store, whose other names are the key store's own.
const pageRemovingKey = "removing"

// What remove answers.
type pageRemovedView struct {
	// whether the network still lists this browser, since it could not be told
	Listed bool `json:"listed"`
	// the storage in this browser that nothing was removed for: own without the person's yes, shared or unknown. Nil:
	// it is all removed
	Storage *pageRemoveStorageView `json:"storage,omitempty"`
	// what would be lost for everyone and the person has said no yes to: nothing was removed for it either. Nil for none
	LostInboxes any `json:"lost_inboxes,omitempty"`
}

// What remove takes.
type pageRemoveRequest struct {
	// the person said yes to losing the storage that only this browser uses
	DeleteStorage bool `json:"delete_storage"`
	// what they said yes to losing for everyone
	LostInboxes []pageLossAgreed `json:"lost_inboxes"`
}

// An inbox or project whose keys may go, and where the keys stood as the person was told.
type pageLossAgreed struct {
	RepoId string `json:"repo_id"`
	KeysId string `json:"keys_id"`
}

// Set by leaving_losses_js.go: what a removal would lose for everyone beyond agreed, nil for nothing. Nil in a build whose
// core reviews no sign-out.
var pageLosesBeyond func(signsOut pageSignsOut, agreed []pageLossAgreed) (any, error)

// Whose the storage in this browser is, and what is in it. The core's SidecarLogoutStorage, without the ids, which the
// page has no use for.
type pageRemoveStorageView struct {
	// own, shared or unknown
	State          string `json:"state"`
	FolderCount    int    `json:"folder_count"`
	MailboxCount   int    `json:"mailbox_count"`
	VaultCount     int    `json:"vault_count"`
	StoreByteCount int64  `json:"store_byte_count"`
	// this browser was removed from the network and still has the storage it kept, which nobody else can use any more. A page
	// that has the sentences for it asks this before state, names the others, whose files go too if they are only here, and
	// has Export beside its buttons: then delete_storage takes it. removed_by_servers where only our servers say so
	Removed          bool `json:"removed"`
	RemovedByServers bool `json:"removed_by_servers"`
	// for shared, and who else the log of a removed one names: the names this browser knows of who else uses it, and how many
	// more devices and people there are
	Names       []string `json:"names"`
	DeviceCount int      `json:"device_count"`
	PersonCount int      `json:"person_count"`
}

// A sidecar on its way out of the browser: its database's name, and the answer once that is gone.
type pageRemoval struct {
	databaseName string
	// whose stores go, as the disk names them
	instance string
	view     *pageRemovedView
}

func init() {
	registerPageCall("remove", func(worker *pageWorker, args []js.Value) js.Value {
		return newBrowserPromise(func() (js.Value, error) {
			request := &pageRemoveRequest{}
			if raw, ok := stringArgument(args); ok && json.Unmarshal([]byte(raw), request) != nil {
				return js.Undefined(), errPageCall("remove takes its request as a JSON string")
			}
			view, err := worker.remove(worker.ctx, request.DeleteStorage, request.LostInboxes...)
			if err != nil {
				return js.Undefined(), errPageCall("the sidecar was not removed")
			}
			encoded, err := json.Marshal(view)
			if err != nil {
				return js.Undefined(), errPageCall("the sidecar was not removed")
			}
			return js.ValueOf(string(encoded)), nil
		})
	})
}

// The core's sign-out, *sidecar.Sidecar's.
type pageSignsOut interface {
	LogoutStorage(ctx context.Context) (*sidecar.SidecarLogoutStorage, error)
	LogoutWith(ctx context.Context, args *sidecar.SidecarLogoutArgs) error
}

// Whose the storage in this browser is. One that isn't in a network has none.
func pageLogoutStorage(ctx context.Context, signsOut interface {
	LogoutStorage(ctx context.Context) (*sidecar.SidecarLogoutStorage, error)
}) (*sidecar.SidecarLogoutStorage, error) {
	held, err := signsOut.LogoutStorage(ctx)
	if errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		return &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageNone}, nil
	}
	return held, err
}

func newPageRemoveStorageView(held *sidecar.SidecarLogoutStorage) *pageRemoveStorageView {
	view := &pageRemoveStorageView{
		State: string(held.State), FolderCount: held.FolderCount, MailboxCount: held.MailboxCount,
		VaultCount: held.VaultCount, StoreByteCount: held.StoreByteCount, Names: []string{},
	}
	if held.State == sidecar.SidecarLogoutStorageOwn && held.Removed {
		view.Removed, view.RemovedByServers = true, held.RemovedByServers
		if 0 < len(held.Others) {
			// "only this browser uses it" would be untrue
			view.State = string(sidecar.SidecarLogoutStorageShared)
		}
	}
	for _, other := range held.Others {
		switch {
		case other.Name != "":
			view.Names = append(view.Names, other.Name)
		case other.SidecarId != sidecar.Id{}:
			view.DeviceCount += 1
		default:
			view.PersonCount += 1
		}
	}
	return view
}

// Signs the open sidecar out of its network, closes it and deletes its storage and its database. Refused where the
// storage may not go (pageRemovedView.Storage), or where something is lost for everyone that agreed doesn't name
// (pageRemovedView.LostInboxes), and then nothing has changed. An error means that something is still
// there, closed, and another call goes on from that. ErrSidecarClosed where nothing is open, or a quick burner, which
// keeps nothing.
func (self *pageWorker) remove(ctx context.Context, deleteStorage bool, agreed ...pageLossAgreed) (*pageRemovedView, error) {
	self.removeLock.Lock()
	defer self.removeLock.Unlock()
	if network := self.current(); network != nil {
		if network.database == nil {
			return nil, sidecar.ErrSidecarClosed
		}
		view, err := network.signOut(ctx, deleteStorage, agreed)
		if err != nil || view.Storage != nil || view.LostInboxes != nil {
			return view, err
		}
		self.removal = &pageRemoval{
			databaseName: network.database.name,
			instance:     sidecar.SidecarInstanceForMember(network.networkId, network.memberId),
			view:         view,
		}
		closeCtx, cancel := context.WithTimeout(ctx, removeCloseTimeout)
		defer cancel()
		self.close(closeCtx)
	}
	if self.removal == nil {
		return nil, sidecar.ErrSidecarClosed
	}
	deleteCtx, cancel := context.WithTimeout(ctx, removeDeleteTimeout)
	defer cancel()
	if err := removePageStores(self.removal.instance); err != nil {
		return nil, err
	}
	if err := deleteIndexedDb(deleteCtx, self.removal.databaseName); err != nil {
		return nil, err
	}
	view := self.removal.view
	self.removal = nil
	return view, nil
}

// Signs this browser out as the page's own sign_out does, with the person's word about the storage in it, and answers
// whether the network still lists it. Refused, it leaves everything as it was. Past that the mark stands.
func (self *pageNetwork) signOut(ctx context.Context, deleteStorage bool, agreed []pageLossAgreed) (*pageRemovedView, error) {
	enrolled := false
	for _, record := range self.instance.Networks() {
		enrolled = enrolled || record.NetworkId == self.networkId
	}
	if !enrolled {
		return &pageRemovedView{}, self.database.put(indexedDbKeysStore, pageRemovingKey, js.ValueOf(true))
	}
	storageCtx, storageCancel := context.WithTimeout(ctx, removeSignOutTimeout)
	defer storageCancel()
	held, err := pageLogoutStorage(storageCtx, self.signsOut)
	if err != nil {
		return nil, err
	}
	if !pageMayRemove(held, deleteStorage) {
		return &pageRemovedView{Storage: newPageRemoveStorageView(held)}, nil
	}
	if pageLosesBeyond != nil {
		lost, err := pageLosesBeyond(self.signsOut, agreed)
		if err != nil || lost != nil {
			return &pageRemovedView{LostInboxes: lost}, err
		}
	}
	// the look for another reader takes time of its own
	signOutCtx, cancel := context.WithTimeout(ctx, removeSignOutTimeout)
	defer cancel()
	isRefused := false
	reply := self.worker.SignOut(signOutCtx, func(ctx context.Context) error {
		if err := self.Ready(ctx); err != nil {
			return err
		}
		err := self.signsOut.LogoutWith(ctx, &sidecar.SidecarLogoutArgs{DeleteStorage: deleteStorage, Origin: sidecar.SidecarActConfirmed})
		// the storage became another's between the two readings
		isRefused = errors.Is(err, sidecar.ErrSidecarLogoutStorageOwn) || errors.Is(err, sidecar.ErrSidecarLogoutStorageShared) ||
			errors.Is(err, sidecar.ErrSidecarLogoutStorageUnknown)
		if errors.Is(err, sidecar.ErrSidecarErasePending) {
			// signed out: what is left of the storage goes with this removal
			return nil
		}
		return err
	})
	if !isRefused {
		if err := self.database.put(indexedDbKeysStore, pageRemovingKey, js.ValueOf(true)); err != nil {
			return nil, err
		}
		return &pageRemovedView{Listed: !reply.Ok && reply.Code != sidecarworker.CodeSignedOut}, nil
	}
	if held, err = pageLogoutStorage(signOutCtx, self.signsOut); err != nil {
		return nil, err
	}
	return &pageRemovedView{Storage: newPageRemoveStorageView(held)}, nil
}

// Whether the storage held may go, or there is none.
func pageMayRemove(held *sidecar.SidecarLogoutStorage, deleteStorage bool) bool {
	return held.State == sidecar.SidecarLogoutStorageNone || held.State == sidecar.SidecarLogoutStorageOwn && deleteStorage
}

// Finishes the removal that database is marked with: true once the storage and the database are gone. An error closes
// it too.
func finishRemoval(ctx context.Context, database *indexedDb, instance string) (bool, error) {
	marked, err := database.get(indexedDbKeysStore, pageRemovingKey)
	if err == nil && marked.IsUndefined() {
		return false, nil
	}
	database.close()
	if err != nil {
		return false, err
	}
	if err := removePageStores(instance); err != nil {
		return false, err
	}
	deleteCtx, cancel := context.WithTimeout(ctx, removeDeleteTimeout)
	defer cancel()
	if err := deleteIndexedDb(deleteCtx, database.name); err != nil {
		return false, err
	}
	return true, nil
}

// Deletes the database name, if there is one, with every store in it. The browser waits for each connection to it to
// close, and so does this until ctx ends.
func deleteIndexedDb(ctx context.Context, name string) error {
	factory := js.Global().Get("indexedDB")
	if factory.IsUndefined() || factory.IsNull() {
		return fmt.Errorf("%w: no IndexedDB", errBrowserCall)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := awaitRequest(factory.Call("deleteDatabase", name))
		deleted <- err
	}()
	select {
	case err := <-deleted:
		return err
	case <-ctx.Done():
		return errors.Join(errBrowserCall, ctx.Err())
	}
}
