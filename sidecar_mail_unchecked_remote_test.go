//go:build !ios_extension && !js && !ios && !android

package sdk

// What removed devices had deleted, over ur daemon's methods and against the root's own
// types: the page opens as a desktop app opens it, from its Sidecar and its sign-in.

import (
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestRemovedDeletionsOverTheDaemon(t *testing.T) {
	phoneId := sidecar.Id{0xa1}
	review := &sidecar.MailUncheckedReview{SidecarId: phoneId, Device: "Old phone", LoginCount: 2, MessageCount: 7, LoginNames: []string{"Bank"}, Review: "as shown"}
	refused := make(chan sidecar.PersonUnlockReason, 1)
	daemon, person, mail := newTestSecretMail(t, func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodMailUnchecked:
			return &sidecar.DaemonMailUncheckedReply{Reviews: []*sidecar.MailUncheckedReview{review}}, nil, true
		case sidecar.DaemonMethodMailUncheckedAnswer:
			select {
			case reason := <-refused:
				return &sidecar.DaemonMailUncheckedReply{Refused: reason}, nil, true
			default:
			}
			return &sidecar.DaemonMailUncheckedReply{Answered: &sidecar.MailUncheckedAnswered{LoginCount: 2, MessageCount: 7}}, nil, true
		}
		return nil, nil, false
	})
	answers := &sidecarMailRemoteUnchecked{backend: mail, person: person}
	ctx := t.Context()
	if reviews, err := answers.uncheckedDeletions(ctx); err != nil || len(reviews) != 1 || reviews[0].SidecarId != phoneId || reviews[0].Review != "as shown" {
		t.Fatalf("the list %+v, %v", reviews, err)
	}
	if answered, err := answers.answerUnchecked(ctx, phoneId, sidecar.MailUncheckedDelete, "as shown"); err != nil || answered.LoginCount != 2 || answered.MessageCount != 7 {
		t.Fatalf("a delete %+v, %v", answered, err)
	}
	if _, err := answers.answerUnchecked(ctx, phoneId, sidecar.MailUncheckedKeep, "as shown"); err != nil {
		t.Fatal(err)
	}
	for reason, id := range map[sidecar.PersonUnlockReason]string{
		sidecar.PersonUnlockDeclined: SidecarUnlockDeclined,
		sidecar.PersonUnlockChanged:  SidecarUnlockChanged,
	} {
		refused <- reason
		if answered, err := answers.answerUnchecked(ctx, phoneId, sidecar.MailUncheckedDelete, "as shown"); answered != nil || sidecarMailErrorIdOf(err) != id {
			t.Fatalf("%s: %+v, %v", reason, answered, err)
		}
	}

	// each call names the network, the device and the member, and the answer what was shown
	scope := sidecar.MemberReviewScope{Network: daemon.networkId.String(), SidecarId: daemon.sidecarId, Generation: 1, MemberId: person.memberId}
	listed := testSecretRequests(daemon, sidecar.DaemonMethodMailUnchecked)
	answered := testSecretRequests(daemon, sidecar.DaemonMethodMailUncheckedAnswer)
	if len(listed) != 1 || !listed[0].UrConfirmed || len(answered) != 4 {
		t.Fatalf("%d lists and %d answers were asked for", len(listed), len(answered))
	}
	testSecretParams(t, listed[0].Params, sidecar.DaemonMailUncheckedParams{MemberReviewScope: scope})
	for i, answer := range []sidecar.MailUncheckedAnswer{sidecar.MailUncheckedDelete, sidecar.MailUncheckedKeep} {
		if !answered[i].UrConfirmed {
			t.Fatalf("answer %d was not confirmed", i)
		}
		testSecretParams(t, answered[i].Params, sidecar.DaemonMailUncheckedAnswerParams{MemberReviewScope: scope, SidecarId: phoneId, Review: "as shown", Answer: answer})
	}
}

// The whole way of a desktop app: its page asks for no unlock of its own, since ur does,
// and an older ur is told apart from one that has nothing to ask.
func TestRemovedDeletionsPageOverTheDaemon(t *testing.T) {
	phoneId := sidecar.Id{0xa1}
	review := &sidecar.MailUncheckedReview{SidecarId: phoneId, Device: "Old phone", LoginCount: 2, Review: "as shown"}
	older := make(chan struct{})
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	gone := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		select {
		case <-older:
			return nil, nil, false
		default:
		}
		switch request.Method {
		case sidecar.DaemonMethodMailUnchecked:
			reply := &sidecar.DaemonMailUncheckedReply{}
			if !gone {
				reply.Reviews = append(reply.Reviews, review)
			}
			return reply, nil, true
		case sidecar.DaemonMethodMailUncheckedAnswer:
			gone = true
			return &sidecar.DaemonMailUncheckedReply{Answered: &sidecar.MailUncheckedAnswered{LoginCount: 2}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	owner, backend, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := backend.pair(t.Context(), "a-synthetic-child-token"); err != nil {
		t.Fatal(err)
	}
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, daemon.networkId.String()))

	view := owner.OpenRemovedDeletionsViewController(api)
	t.Cleanup(view.Close)
	view.Start()
	wait := func(what string, is func(snapshot *SidecarRemovedDeletionsSnapshot) bool) *SidecarRemovedDeletionsSnapshot {
		t.Helper()
		for ends := time.Now().Add(testSidecarTimeout); ; time.Sleep(10 * time.Millisecond) {
			snapshot := view.GetSnapshot()
			if is(snapshot) {
				return snapshot
			}
			if time.Now().After(ends) {
				t.Fatalf("%s: %+v, %+v", what, snapshot, snapshot.Read)
			}
		}
	}
	row := wait("the row", func(snapshot *SidecarRemovedDeletionsSnapshot) bool { return snapshot.Rows.Len() == 1 }).Rows.Get(0)
	if row.DeviceName != "Old phone" || row.LoginCount != 2 || row.LoginMoreCount != 2 {
		t.Fatalf("the row is %+v", row)
	}
	view.Delete(row.Key, row.Review)
	done := wait("the delete", func(snapshot *SidecarRemovedDeletionsSnapshot) bool { return snapshot.NoticeId != "" })
	if done.NoticeId != SidecarRemovedDeletionsNoticeDeleted || done.LoginCount != 2 || done.UnlockNumber != 0 {
		t.Fatalf("after the delete %+v", done)
	}
	wait("nothing left", func(snapshot *SidecarRemovedDeletionsSnapshot) bool { return snapshot.Read.State == SidecarReadEmpty })

	close(older)
	second := owner.OpenRemovedDeletionsViewController(api)
	t.Cleanup(second.Close)
	view = second
	view.Start()
	if snapshot := wait("an older ur", func(snapshot *SidecarRemovedDeletionsSnapshot) bool { return snapshot.Read.State != SidecarReadLoading }); snapshot.Read.State != SidecarReadFailed {
		t.Fatalf("an older ur reads as %+v", snapshot.Read)
	}
}
