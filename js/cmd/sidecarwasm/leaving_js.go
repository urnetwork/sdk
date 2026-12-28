//go:build js && wasm && sidecar_page

// What a sign-out, or going to another network, would leave in this browser alone, for the question that ur.io asks
// before it, as every app does (the sdk's sidecar_sign_out_view_controller.go, AskIfAnythingIsLost). A sign-out from
// ur.io deletes nothing here, so this is what would be lost with this browser, or its site's data. It reads, and changes
// nothing. Taking the browser out for good is another act, with its own question (remove_js.go).

package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	pageLeavingOperation = "browser_leaving"
	// How long the reading may take. The page says then that it can't be told.
	pageLeavingTimeout = 10 * time.Second
)

// What stays here alone.
type pageLeavingView struct {
	// whether the person is asked: false only where nothing of theirs would be here alone, and they can get in again
	Asks bool `json:"asks"`
	// the network's storage in this browser, nil for none
	Storage *pageRemoveStorageView `json:"storage"`
	// it is on its way from or to this browser
	Moving bool `json:"moving"`
	// without this browser nothing could let the person in again
	LastDevice bool `json:"last_device"`
	// changes made here that the storage doesn't have. They stay with the browser, and go with it where it is taken out
	// as it signs out; nobody is asked for them alone
	ChangeCount int `json:"change_count"`
	// there may be more than ChangeCount
	ChangesUnread bool `json:"changes_unread"`
	// asked with losses, what taking this browser out may lose for everyone (leaving_losses_js.go)
	Losses *pageLossesView `json:"losses,omitempty"`
}

// What the reading needs of the core.
type pageLeavingSidecar interface {
	LogoutStorage(ctx context.Context) (*sidecar.SidecarLogoutStorage, error)
	OnlyDevice() sidecar.SidecarOnlyDevice
	UnsavedChangeCount() (count int, unread bool)
	pageReviewsLogout
}

// The reply to browser_leaving.
type pageLeavingReply struct {
	Id      string           `json:"id"`
	Ok      bool             `json:"ok"`
	Code    string           `json:"code,omitempty"`
	Leaving *pageLeavingView `json:"leaving,omitempty"`
}

type pageLeaving struct {
	local pageLeavingSidecar
}

var _ pageRequestHandler = (*pageLeaving)(nil)

func init() {
	registerPageComponent(&pageComponentRegistration{
		name: "leaving",
		start: func(network *pageNetwork) (pageComponent, error) {
			return &pageLeaving{local: network.local}, nil
		},
		operations: func(op string) bool { return op == pageLeavingOperation },
	})
}

// A storage that can't be read is said as such, and never as none.
func readPageLeaving(ctx context.Context, local pageLeavingSidecar) (*pageLeavingView, error) {
	held, err := pageLogoutStorage(ctx, local)
	if err != nil {
		return nil, err
	}
	view := &pageLeavingView{Moving: held.Moving, LastDevice: local.OnlyDevice() == sidecar.SidecarOnlyDeviceAccess}
	if held.State != sidecar.SidecarLogoutStorageNone {
		view.Storage = newPageRemoveStorageView(held)
	}
	view.ChangeCount, view.ChangesUnread = local.UnsavedChangeCount()
	view.Asks = view.Storage != nil || view.Moving || view.LastDevice
	return view, nil
}

// See pageRequestHandler.
func (self *pageLeaving) HandleJson(ctx context.Context, requestJson []byte) []byte {
	request := &struct {
		Id string `json:"id"`
		// read what a removal may lose for everyone too, which can take as long as this browser looks for another reader
		Losses bool `json:"losses"`
	}{}
	reply := &pageLeavingReply{Code: "failed"}
	if json.Unmarshal(requestJson, request) == nil {
		reply.Id = request.Id
		readCtx, cancel := context.WithTimeout(ctx, pageLeavingTimeout)
		defer cancel()
		view, err := readPageLeaving(readCtx, self.local)
		if err == nil && request.Losses {
			view.Losses, err = readPageLosses(self.local)
		}
		if err == nil {
			reply.Ok, reply.Code, reply.Leaving = true, "", view
		}
	}
	encoded, _ := json.Marshal(reply)
	return encoded
}

// See pageComponent.
func (self *pageLeaving) Close() {}
