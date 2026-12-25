//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Requests whose run is told to stop asking elsewhere.
type testAgentApprovalsAwaySource struct {
	*testAgentApprovalsSource
	stopErr error
}

func (self *testAgentApprovalsAwaySource) stopAskingAway(ctx context.Context, card *sidecarAgentApprovalCard) error {
	self.set(func(source *testAgentApprovalsSource) { source.calls = append(source.calls, "stop "+card.key()) })
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return err
	}
	return self.stopErr
}

// A request of the run runId that warns of device by the note noteId.
func testAgentApprovalAwayCard(key string, runId string, atMillis int64, noteId string, device string) *sidecarAgentApprovalCard {
	card := testAgentApprovalCard(key, "one", atMillis, key)
	card.runId = runId
	note := &SidecarApprovalNote{Id: noteId, Values: NewSidecarApprovalNoteValueList()}
	note.Values.Add(&SidecarApprovalNoteValue{Id: "device", KindId: SidecarApprovalValueDevice, Text: device})
	card.detail.Warnings = NewSidecarApprovalNoteList()
	card.detail.Warnings.Add(note)
	return card
}

// The button is on the cards that name an offline device. The person's word goes once, is about that device in that run, and answers no
// request.
func TestSidecarAgentApprovalsStopAsking(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testAgentApprovalsAwaySource{testAgentApprovalsSource: &testAgentApprovalsSource{}}
		readOnly := testAgentApprovalAwayCard("read-only", "run", 1000, SidecarApprovalNoteActOffline, "laptop")
		readOnly.row.CanDecide = false
		source.cards = []*sidecarAgentApprovalCard{
			testAgentApprovalAwayCard("a", "run", 7000, SidecarApprovalNoteActOffline, "laptop"),
			testAgentApprovalAwayCard("b", "run", 6000, SidecarApprovalNoteActOffline, "laptop"),
			testAgentApprovalAwayCard("other device", "run", 5000, SidecarApprovalNoteActOffline, "phone"),
			testAgentApprovalAwayCard("other run", "run 2", 4000, SidecarApprovalNoteActOffline, "laptop"),
			testAgentApprovalAwayCard("known act", "run", 3000, SidecarApprovalNoteActUnconfirmed, "laptop"),
			testAgentApprovalCard("no note", "one", 2000, "text"),
			readOnly,
		}
		controller := newSidecarAgentApprovalsViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarAgentApprovalsSettings())
		controller.Start()
		// what the page has now, and once everything on its way has ended
		now := func(calls string, a string, errorId string, others string) *SidecarAgentApproval {
			t.Helper()
			synctest.Wait()
			if asked := source.take(); asked != calls {
				t.Fatalf("the source was asked %q, not %q", asked, calls)
			}
			approvals := controller.GetSnapshot().Approvals.getAll()
			if len(approvals) != 7 {
				t.Fatalf("%d requests wait, want 7", len(approvals))
			}
			for i, want := range []string{a, a, others, others, "", "", ""} {
				wantErrorId := ""
				if i < 2 {
					wantErrorId = errorId
				}
				if approvals[i].StopAskingId != want || approvals[i].StopAskingErrorId != wantErrorId {
					t.Fatalf("%s is at %q %q, want %q %q", approvals[i].Key, approvals[i].StopAskingId, approvals[i].StopAskingErrorId, want, wantErrorId)
				}
			}
			return approvals[0]
		}
		shows := func(calls string, a string, errorId string, others string) *SidecarAgentApproval {
			t.Helper()
			sidecarViewSettle()
			return now(calls, a, errorId, others)
		}
		offered := SidecarThreadStopAskingOffered
		shown := shows("read", offered, "", offered)
		controller.StopAskingAway("a", shown.Version+100)
		controller.StopAskingAway("no note", controller.GetSnapshot().Approvals.Get(5).Version)
		controller.StopAskingAway("read-only", controller.GetSnapshot().Approvals.Get(6).Version)
		shows("", offered, "", offered)

		source.stopErr = &sidecarReadError{id: SidecarThreadLinkNotAnswering, cause: errors.New("no route")}
		controller.StopAskingAway("a", shown.Version)
		shown = now("stop a", SidecarThreadStopAskingAsking, "", offered)
		controller.StopAskingAway("a", shown.Version)
		time.Sleep(2 * time.Second)
		shown = shows("", SidecarThreadStopAskingFailed, SidecarThreadLinkNotAnswering, offered)

		source.stopErr = nil
		controller.StopAskingAway("a", shown.Version)
		time.Sleep(2 * time.Second)
		shown = shows("stop a, read", SidecarThreadStopAskingStopped, "", offered)
		if !shown.Detail.CanApprove || !shown.Detail.CanDeny {
			t.Fatal("the request takes no answer any more")
		}
		controller.StopAskingAway("a", shown.Version)
		shows("", SidecarThreadStopAskingStopped, "", offered)
		controller.Close()
	})
}

// The apps' source has no such word: there the run's own thread offers it.
func TestSidecarAgentApprovalsWithoutStopAsking(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentApprovals(t, ownerCtx, testAgentApprovalAwayCard("a", "run", 1000, SidecarApprovalNoteActOffline, "laptop"))
		shown := screen.shows("read", "a").Approvals.Get(0)
		if shown.StopAskingId != "" {
			t.Fatalf("it is offered as %q", shown.StopAskingId)
		}
		screen.StopAskingAway("a", shown.Version)
		screen.shows("", "a")
	})
}
