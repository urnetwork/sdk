//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A book's backend with an admin inbox, as a test sets it.
type testMailAdminBackend struct {
	*testMailBackend
	inbox     *sidecarMailBookAdminInbox
	inboxErr  error
	createErr error
	creates   int
}

func (self *testMailAdminBackend) adminInbox(ctx context.Context) (*sidecarMailBookAdminInbox, error) {
	return self.inbox, self.inboxErr
}

func (self *testMailAdminBackend) createAdminInbox(ctx context.Context) (*SidecarAlias, error) {
	self.creates += 1
	if self.createErr != nil {
		return nil, self.createErr
	}
	return &SidecarAlias{Address: self.inbox.Address, Kind: "admin", Known: true}, nil
}

// State says how far admin@ is and whether it may be made here; its address is the person's inbox where they read it, a
// Team's admins' though no one member's mailbox holds it. The act answers the address, the approval it waits on or its
// refusal, and tells the listeners once it is made.
func TestMailBookAdminInbox(t *testing.T) {
	backend := &testMailAdminBackend{
		testMailBackend: newTestMailBookBackend(),
		inbox:           &sidecarMailBookAdminInbox{Address: "admin@net.example", State: "standing", Reads: true},
	}
	backend.peopleAnswer[0].addresses = []string{"sam@net.example"}
	book := newTestSidecarMail(t, backend).Book()
	mine := func() bool {
		t.Helper()
		state, stateJson := testMailBookState(t, book)
		if state.AdminInbox == nil || *state.AdminInbox != *backend.inbox || len(state.Unavailable) != 0 {
			t.Fatalf("the state %s", stateJson)
		}
		return state.Addresses[0].Mine
	}
	if !mine() {
		t.Error("an admin's admin@ is not theirs")
	}
	backend.inbox.Reads = false
	if mine() {
		t.Error("another member's book calls admin@ theirs")
	}

	listener := newTestMailBookListener()
	defer book.AddListener(listener).Close()
	act := func(string) (string, error) { return book.CreateAdminInbox() }
	if made := testMailBookAction(t, act, ""); !made.Ok || made.Address != "admin@net.example" || backend.creates != 1 {
		t.Fatalf("made %+v", made)
	}
	listener.await(t)
	approvalId := sidecar.NewId()
	backend.createErr = &sidecar.ApprovalPendingError{ApprovalId: approvalId}
	if waiting := testMailBookAction(t, act, ""); waiting.Ok || waiting.ApprovalId == nil || waiting.ApprovalId.id != [16]byte(approvalId) {
		t.Fatalf("waiting on a person %+v", waiting)
	}
	backend.createErr = sidecar.ErrMailAdminInboxAuthority
	if refused := testMailBookAction(t, act, ""); refused.Ok || refused.Code != sidecarMailCodeRefused {
		t.Fatalf("refused %+v", refused)
	}

	// a network with no mail and a daemon that predates it leave it out; another failure is a part that could not be read
	for _, absent := range []error{sidecar.ErrMailNoConfig, errSidecarMailNotLanded("read the admin inbox")} {
		backend.inboxErr = absent
		if state, stateJson := testMailBookState(t, book); state.AdminInbox != nil || len(state.Unavailable) != 0 {
			t.Errorf("%v: the state %s", absent, stateJson)
		}
	}
	backend.inboxErr = errors.New("a synthetic failure")
	if state, stateJson := testMailBookState(t, book); state.AdminInbox != nil || len(state.Unavailable) != 1 || state.Unavailable[0].Part != "admin_inbox" {
		t.Errorf("a failed read: the state %s", stateJson)
	}
	// a backend without it makes none
	plain := newTestSidecarMail(t, newTestMailBookBackend()).Book()
	if state, stateJson := testMailBookState(t, plain); state.AdminInbox != nil || strings.Contains(stateJson, "admin_inbox") {
		t.Errorf("without it: the state %s", stateJson)
	}
	if refused := testMailBookAction(t, func(string) (string, error) { return plain.CreateAdminInbox() }, ""); refused.Ok || refused.Code != sidecarMailCodeUnavailable {
		t.Errorf("without it: the act %+v", refused)
	}
}

// On the remote backend the read is id.admin, unconfirmed, and the act id.admin_create, confirmed, its hold read as
// approval_id.
func TestMailBookAdminInboxRemoteCallsMatchTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	approvalId := sidecar.NewId()
	acts := 0
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodIdList:
			return map[string]any{"addresses": []any{map[string]any{"address": "admin@net.example", "kind": "admin", "known": true}}}, nil, true
		case sidecarControlMethodIdAdmin:
			return map[string]any{"address": "admin@net.example", "state": "standing", "repo_id": sidecar.Id{0x0a}, "reads": true, "may_create": false}, nil, true
		case sidecarControlMethodIdAdminCreate:
			acts += 1
			if acts == 1 {
				return map[string]any{"approval_id": approvalId}, nil, true
			}
			return map[string]any{"address": map[string]any{"address": "admin@net.example", "kind": "admin", "known": true}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	book := remote.GetMail().Book()
	act := func(string) (string, error) { return book.CreateAdminInbox() }
	if waiting := testMailBookAction(t, act, ""); waiting.Ok || waiting.ApprovalId == nil || waiting.ApprovalId.id != [16]byte(approvalId) {
		t.Fatalf("waiting on a person %+v", waiting)
	}
	if made := testMailBookAction(t, act, ""); !made.Ok || made.Address != "admin@net.example" {
		t.Fatalf("made %+v", made)
	}
	if state, stateJson := testMailBookState(t, book); state.AdminInbox == nil || state.AdminInbox.State != "standing" || !state.AdminInbox.Reads ||
		len(state.Addresses) != 1 || !state.Addresses[0].Mine {
		t.Fatalf("the state %s", stateJson)
	}
	confirmed := map[string]bool{}
	for _, request := range daemon.seen() {
		confirmed[request.Method] = request.UrConfirmed
	}
	if confirmed[sidecarControlMethodIdAdmin] || !confirmed[sidecarControlMethodIdAdminCreate] {
		t.Errorf("confirmed %v", confirmed)
	}
}
