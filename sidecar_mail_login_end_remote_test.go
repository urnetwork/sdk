//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_login_end_remote_test.go -- the end of a login over ur daemon's
// methods, against the root's own types.

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The daemon is asked in its own words, and what it answers comes back whole. One
// answer for the act alone waits for the person.
func TestMailLoginEndOverTheDaemon(t *testing.T) {
	entryId := sidecar.Id{0x21}
	steps := sidecar.MailLoginEndState{Unsubscribe: sidecar.MailLoginEndSkipped, Burn: sidecar.MailLoginEndDone, Delete: sidecar.MailLoginEndDone}
	refused := sidecar.PersonUnlockReason("")
	failed := false
	daemon, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodMailLoginEndReview:
			return &sidecar.DaemonMailLoginEndReply{Review: &sidecar.MailLoginEndReview{EntryId: entryId, Site: "Corner Shop", Review: "as shown"}}, nil, true
		case sidecar.DaemonMethodMailLoginEnd:
			if refused != "" {
				return &sidecar.DaemonMailLoginEndReply{Refused: refused}, nil, true
			}
			return &sidecar.DaemonMailLoginEndReply{State: &steps, Failed: failed}, nil, true
		case sidecar.DaemonMethodMailLoginEndState:
			return &sidecar.DaemonMailLoginEndReply{State: &steps}, nil, true
		case sidecar.DaemonMethodMailLoginTrash:
			return &sidecar.DaemonMailLoginTrashReply{Logins: []*sidecar.MailTrashedLogin{{EntryId: entryId, Name: "Corner Shop", EndsMillis: 5000}}}, nil, true
		case sidecar.DaemonMethodMailLoginPutBack:
			return &sidecar.DaemonMailLoginTrashReply{}, nil, true
		}
		return nil, nil, false
	})
	ends := &sidecarMailRemoteLoginEnds{backend: mail, person: person}
	ctx := t.Context()
	if review, err := ends.reviewLoginEnd(ctx, entryId); err != nil || review.Review != "as shown" || review.EntryId != entryId {
		t.Fatalf("the review %+v, %v", review, err)
	}
	if ended, err := ends.endLogin(ctx, entryId, "as shown"); err != nil || *ended != steps {
		t.Fatalf("the act %+v, %v", ended, err)
	}
	if state, err := ends.loginEndState(ctx, entryId); err != nil || *state != steps {
		t.Fatalf("the steps %+v, %v", state, err)
	}
	if trash, err := ends.trashedLogins(ctx); err != nil || len(trash) != 1 || trash[0].EntryId != entryId || trash[0].EndsMillis != 5000 {
		t.Fatalf("Trash %+v, %v", trash, err)
	}
	if err := ends.putBackLogin(ctx, entryId); err != nil {
		t.Fatal(err)
	}
	scope := sidecar.MemberReviewScope{Network: daemon.networkId.String(), SidecarId: daemon.sidecarId, Generation: 1, MemberId: person.memberId}
	paramsOf := func(method string) json.RawMessage {
		requests := testSecretRequests(daemon, method)
		if len(requests) != 1 || !requests[0].UrConfirmed {
			t.Fatalf("%s: %d requests", method, len(requests))
		}
		return requests[0].Params
	}
	for _, method := range []string{sidecar.DaemonMethodMailLoginEndReview, sidecar.DaemonMethodMailLoginEndState, sidecar.DaemonMethodMailLoginPutBack} {
		testSecretParams(t, paramsOf(method), sidecar.DaemonMailLoginParams{MemberReviewScope: scope, EntryId: entryId})
	}
	testSecretParams(t, paramsOf(sidecar.DaemonMethodMailLoginEnd), sidecar.DaemonMailLoginEndParams{MemberReviewScope: scope, EntryId: entryId, Review: "as shown"})
	testSecretParams(t, paramsOf(sidecar.DaemonMethodMailLoginTrash), sidecar.DaemonMailLoginTrashParams{MemberReviewScope: scope})

	// a burn that failed answers its steps, and a refused unlock none
	failed = true
	if ended, err := ends.endLogin(ctx, entryId, "as shown"); ended == nil || sidecarMailErrorIdOf(err) != sidecarMailCodeUnavailable {
		t.Fatalf("a failure %+v, %v", ended, err)
	}
	refused = sidecar.PersonUnlockDeclined
	if ended, err := ends.endLogin(ctx, entryId, "as shown"); ended != nil || sidecarMailErrorIdOf(err) != SidecarUnlockDeclined {
		t.Fatalf("a refused unlock %+v, %v", ended, err)
	}
}
