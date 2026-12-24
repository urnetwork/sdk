//go:build js && wasm && (sidecar_http || sidecar_page)

// Signing out for good: a person's sidecar leaves this browser (§18.8's sign-out and storage rows). An ordinary sign-out
// from ur.io keeps the sealed state for the person's return; this one signs the browser out of its network, ends the
// sidecar and deletes the database it had open, keys and files together. No other database is named, so another person's
// in the same browser stays as it is.
//
// It works offline too. The network then can't be told, so it goes on listing the browser until the person removes it on
// another device, and the answer says so. The keys are gone all the same: nobody can act as that browser any more.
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

// What remove answers.
type pageRemovedView struct {
	// whether the network still lists this browser, since it could not be told
	Listed bool `json:"listed"`
}

// A sidecar on its way out of the browser: its database's name, and the answer once that is gone.
type pageRemoval struct {
	databaseName string
	view         *pageRemovedView
}

func init() {
	registerPageCall("remove", func(worker *pageWorker, args []js.Value) js.Value {
		return newBrowserPromise(func() (js.Value, error) {
			view, err := worker.remove(worker.ctx)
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

// Signs the open sidecar out of its network, closes it and deletes its database. An error means the database is still
// there, closed, and another call goes on from that. ErrSidecarClosed where nothing is open, or a quick burner, which
// keeps nothing.
func (self *pageWorker) remove(ctx context.Context) (*pageRemovedView, error) {
	self.removeLock.Lock()
	defer self.removeLock.Unlock()
	if network := self.current(); network != nil {
		if network.database == nil {
			return nil, sidecar.ErrSidecarClosed
		}
		self.removal = &pageRemoval{
			databaseName: network.database.name,
			view:         &pageRemovedView{Listed: !network.signOut(ctx)},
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
	if err := deleteIndexedDb(deleteCtx, self.removal.databaseName); err != nil {
		return nil, err
	}
	view := self.removal.view
	self.removal = nil
	return view, nil
}

// Signs this browser out as the page's own sign_out does, and answers whether the network lists it no more.
func (self *pageNetwork) signOut(ctx context.Context) bool {
	enrolled := false
	for _, record := range self.instance.Networks() {
		enrolled = enrolled || record.NetworkId == self.networkId
	}
	if !enrolled {
		return true
	}
	signOutCtx, cancel := context.WithTimeout(ctx, removeSignOutTimeout)
	defer cancel()
	reply := self.worker.Handle(signOutCtx, &sidecarworker.Request{Id: "remove", Operation: sidecarworker.OperationSignOut})
	return reply.Ok || reply.Code == sidecarworker.CodeSignedOut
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
