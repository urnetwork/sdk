//go:build !ios_extension && !js && !ios && !android

// The book's address rotation (AN-10, B13, B14; §15.9's Rotation): State folds a rotated category's labels into one
// category under its current label, with its current address, its address history oldest first and the sites of
// every address it had; RotateAddress answers the new address, the old one and its end, the approval it waits on, or
// the core's refusal by its code, and tells the listeners; and on the remote backend it is burner.rotate,
// unconfirmed as burner.create is, with burner.ls carrying the chain. Every name is synthetic.

package sdk

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A scripted backend that rotates: the rotation it answers, or its error, and each call's address and mode.
type testMailRotateBackend struct {
	*testMailBackend
	rotateLock sync.Mutex
	rotated    *sidecarMailBurnerRotated
	rotateErr  error
	calls      []string
}

func (self *testMailRotateBackend) rotateBurner(ctx context.Context, address string, stopNow bool) (*sidecarMailBurnerRotated, error) {
	self.rotateLock.Lock()
	defer self.rotateLock.Unlock()
	mode := "keep"
	if stopNow {
		mode = "stop_now"
	}
	self.calls = append(self.calls, address+" "+mode)
	return self.rotated, self.rotateErr
}

// The book's network with otter-4821 rotated to kite-0042, its site entry still at the old address.
func newTestMailRotateBookBackend() *testMailBackend {
	backend := newTestMailBookBackend()
	backend.burnersAnswer = []*sidecarMailBurnerInfo{
		{label: "heron-0937", state: "paused", createdMillis: 2000},
		{label: "kite-0042", state: "live", createdMillis: 5000, name: "shop", predecessor: "otter-4821"},
		{label: "otter-4821", state: "live", createdMillis: 1000, name: "shop", successor: "kite-0042", rotatedMillis: 5000, endsMillis: 9000},
	}
	return backend
}

// A rotated category is one category under its current label: its current address, its addresses oldest first with
// the old one's rotation and end, and the site still at the old address joined to it; a category never rotated has
// its one address as current.
func TestSidecarMailRotateStateFoldsACategorysAddresses(t *testing.T) {
	mail := newTestSidecarMail(t, newTestMailRotateBookBackend())
	state, stateJson := testMailBookState(t, mail.Book())
	if len(state.Categories) != 2 {
		t.Fatalf("categories %s", stateJson)
	}
	heron, kite := state.Categories[0], state.Categories[1]
	if heron.Label != "heron-0937" || len(heron.AddressHistory) != 1 || !heron.AddressHistory[0].Current || heron.CurrentAddress != "" {
		t.Errorf("the category never rotated %+v", heron)
	}
	if kite.Label != "kite-0042" || kite.CurrentAddress != "shop@kite-0042.net.example" || kite.Domain != "kite-0042.net.example" || kite.State != "live" {
		t.Errorf("the rotated category %+v", kite)
	}
	if len(kite.AddressHistory) != 2 {
		t.Fatalf("its history %s", stateJson)
	}
	old, current := kite.AddressHistory[0], kite.AddressHistory[1]
	if old.Address != "shop@otter-4821.net.example" || old.Label != "otter-4821" || old.Current || old.RotatedMillis != 5000 || old.EndsAtMs != 9000 ||
		current.Address != "shop@kite-0042.net.example" || !current.Current || current.EndsAtMs != 0 {
		t.Errorf("its addresses %+v, %+v", old, current)
	}
	if len(kite.Sites) != 1 || kite.Sites[0].Address != "shop@otter-4821.net.example" || len(kite.Addresses) != 1 {
		t.Errorf("its sites %+v", kite.Sites)
	}
	if strings.Contains(stateJson, `"labels"`) {
		t.Errorf("the state carries the join's labels: %s", stateJson)
	}
}

// RotateAddress answers the rotation and tells the listeners; the approval it waits on; a second rotation of an old
// address by MAIL_TAKEN; a request with no address as malformed; and a backend that rotates nothing as unavailable.
func TestSidecarMailRotateAddressAnswers(t *testing.T) {
	backend := &testMailRotateBackend{testMailBackend: newTestMailRotateBookBackend()}
	backend.rotated = &sidecarMailBurnerRotated{
		address: "shop@wren-0101.net.example", label: "wren-0101", previousAddress: "shop@kite-0042.net.example", endsMillis: 7000,
	}
	mail := newTestSidecarMail(t, backend)
	book := mail.Book()
	listener := newTestMailBookListener()
	book.AddListener(listener)

	answer := testMailBookAction(t, book.RotateAddress, `{"address":"shop@kite-0042.net.example","stop_now":true}`)
	if !answer.Ok || answer.Address != "shop@wren-0101.net.example" || answer.Label != "wren-0101" ||
		answer.PreviousAddress != "shop@kite-0042.net.example" || answer.EndsAtMs != 7000 {
		t.Fatalf("the rotation %+v", answer)
	}
	listener.await(t)
	if len(backend.calls) != 1 || backend.calls[0] != "shop@kite-0042.net.example stop_now" {
		t.Errorf("the backend's calls %v", backend.calls)
	}

	approvalId := sidecar.NewId()
	backend.rotateLock.Lock()
	backend.rotated, backend.rotateErr = nil, &sidecar.ApprovalPendingError{ApprovalId: approvalId}
	backend.rotateLock.Unlock()
	if answer := testMailBookAction(t, book.RotateAddress, `{"address":"kite-0042"}`); answer.Ok || answer.ApprovalId == nil ||
		answer.ApprovalId.id != [16]byte(approvalId) {
		t.Errorf("a rotation the gate holds %+v", answer)
	}
	backend.rotateLock.Lock()
	backend.rotateErr = sidecar.ErrMailBurnerRotated
	backend.rotateLock.Unlock()
	if answer := testMailBookAction(t, book.RotateAddress, `{"address":"shop@otter-4821.net.example"}`); answer.Ok || answer.Code != sidecarMailCodeTaken {
		t.Errorf("a second rotation of an old address %+v", answer)
	}
	if backend.calls[1] != "kite-0042 keep" {
		t.Errorf("the keep mode's call %v", backend.calls)
	}
	for _, malformed := range []string{`{"address":""}`, `{"address":"kite-0042","keep_days":30}`, `not json`} {
		if _, err := book.RotateAddress(malformed); err == nil {
			t.Errorf("a malformed request %s parsed", malformed)
		}
	}

	plain := newTestSidecarMail(t, newTestMailRotateBookBackend())
	if answer := testMailBookAction(t, plain.Book().RotateAddress, `{"address":"kite-0042"}`); answer.Ok || answer.Code != sidecarMailCodeUnavailable {
		t.Errorf("a backend that rotates nothing %+v", answer)
	}
}

// On the remote backend RotateAddress is burner.rotate, unconfirmed as burner.create is, its params the address and
// the mode, its hold the gate's; burner.ls's chain fields reach State.
func TestSidecarMailRotateRemoteCallsMatchTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	approvalId := sidecar.NewId()
	held := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodBurnerRotate:
			if held {
				return map[string]any{"approval_id": approvalId}, nil, true
			}
			return map[string]any{"address": "shop@kite-0042.net.example", "label": "kite-0042", "previous_address": "shop@otter-4821.net.example",
				"previous_label": "otter-4821", "ends_ms": 9000}, nil, true
		case sidecarControlMethodBurnerList:
			return map[string]any{"burners": []any{
				map[string]any{"label": "kite-0042", "state": "live", "created_ms": 5000, "name": "shop", "predecessor": "otter-4821"},
				map[string]any{"label": "otter-4821", "state": "live", "created_ms": 1000, "name": "shop", "successor": "kite-0042",
					"rotated_ms": 5000, "ends_ms": 9000},
			}}, nil, true
		case sidecarControlMethodMailCoverage:
			return map[string]any{"coverage": "indexer"}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	book := remote.GetMail().Book()

	answer := testMailBookAction(t, book.RotateAddress, `{"address":"shop@otter-4821.net.example","stop_now":true}`)
	if !answer.Ok || answer.Address != "shop@kite-0042.net.example" || answer.Label != "kite-0042" ||
		answer.PreviousAddress != "shop@otter-4821.net.example" || answer.EndsAtMs != 9000 {
		t.Fatalf("the rotation %+v", answer)
	}
	held = true
	if answer := testMailBookAction(t, book.RotateAddress, `{"address":"kite-0042"}`); answer.Ok || answer.ApprovalId == nil ||
		answer.ApprovalId.id != [16]byte(approvalId) {
		t.Errorf("a rotation the gate holds %+v", answer)
	}
	state, stateJson := testMailBookState(t, book)
	var kite *sidecarMailBookCategory
	for _, category := range state.Categories {
		if category.Label == "kite-0042" {
			kite = category
		}
	}
	if kite == nil || len(kite.AddressHistory) != 2 || kite.AddressHistory[0].Label != "otter-4821" || kite.AddressHistory[0].EndsAtMs != 9000 {
		t.Errorf("the state %s", stateJson)
	}

	rotations := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecarControlMethodBurnerRotate {
			continue
		}
		rotations += 1
		if request.UrConfirmed {
			t.Errorf("burner.rotate went confirmed")
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if rotations == 1 && (params["burner"] != "shop@otter-4821.net.example" || params["stop_now"] != true) {
			t.Errorf("the first rotation's params %s", request.Params)
		}
		if rotations == 2 && (params["burner"] != "kite-0042" || params["stop_now"] != nil) {
			t.Errorf("the second rotation's params %s", request.Params)
		}
	}
	if rotations != 2 {
		t.Errorf("%d rotations reached the daemon", rotations)
	}
}
