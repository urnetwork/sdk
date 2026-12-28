//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_away_test.go -- a run's card names the device that may
// have acted, and "Stop asking in this session" is the person's, once, where a card
// is about a device that was away.

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

const sidecarTestAwayDevice = "0d000000-0000-4000-8000-000000000001"

// A source that knows the devices' names and takes the person's word.
type sidecarTestAwaySource struct {
	sidecarTestThreadSource
	names    map[sidecar.Id]string
	namesErr error
	// what stopAskingAway answers, one after the other
	answers chan error
	asked   chan string
}

func (self *sidecarTestAwaySource) deviceNames(ctx context.Context) (map[sidecar.Id]string, error) {
	return self.names, self.namesErr
}

func (self *sidecarTestAwaySource) stopAskingAway(ctx context.Context, agentId string) error {
	self.asked <- agentId
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-self.answers:
		return err
	}
}

func newSidecarTestAwaySource(t *testing.T, thread *sidecarTestThread) *sidecarTestAwaySource {
	id, err := sidecar.ParseId(sidecarTestAwayDevice)
	if err != nil {
		t.Fatal(err)
	}
	return &sidecarTestAwaySource{sidecarTestThreadSource: sidecarTestThreadSource{thread}, names: map[sidecar.Id]string{id: "dana-laptop"},
		answers: make(chan error, 4), asked: make(chan string, 4)}
}

func newSidecarTestAwayApp(t *testing.T, ownerCtx context.Context, source sidecarThreadSource) *sidecarTestThreadApp {
	return newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, source, sidecarTestThreadAgentId, "",
		defaultSidecarThreadSettings(), defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), nil))
}

// The question about approvalId whose page has the note noteId of the device.
func sidecarTestAwayCard(approvalId string, noteId string) string {
	return `{"type":"approval_pending","approvalId":"` + approvalId + `","kind":"send","text":"send it","page":{"warnings":[{"id":"` + noteId +
		`","values":[{"id":"device","kind_id":"device","text":"` + sidecarTestAwayDevice + `"}],"text":"a device was offline"}]}}`
}

func TestSidecarThreadCardNamesTheDeviceThatMayHaveActed(t *testing.T) {
	const named, unnamed = "\u2068dana-laptop\u2069", "\u20680d000000\u2069"
	for _, c := range []struct {
		name     string
		namesErr error
		want     string
	}{
		{name: "the names can be read", want: named},
		{name: "they can't", namesErr: errors.New("locked"), want: unnamed},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			thread := newSidecarTestThread(t)
			thread.standing = [][]byte{[]byte(sidecarTestAwayCard("p1", SidecarApprovalNoteActOffline))}
			source := newSidecarTestAwaySource(t, thread)
			source.namesErr = c.namesErr
			app := newSidecarTestAwayApp(t, ownerCtx, source)
			app.Start()
			sidecarViewSettle()
			thread.emit(sidecarTestAwayCard("p2", SidecarApprovalNoteActUnconfirmed))
			sidecarViewSettle()
			waiting := app.GetSnapshot().Waiting
			if waiting.Len() != 2 {
				t.Fatalf("%s: %d wait, want one from before and one that came", c.name, waiting.Len())
			}
			for _, row := range waiting.getAll() {
				if got := row.Approval.Warnings.Get(0).Values.Get(0).Text; got != c.want {
					t.Errorf("%s: %s tells of %q, want %q", c.name, row.Approval.ApprovalId, got, c.want)
				}
			}
			app.Close()
		})
	}
}

// An agent that was started on another device or a cloud computer: the line says which.
func TestSidecarThreadNamesWhereAStartedAgentRuns(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		app := newSidecarTestAwayApp(t, ownerCtx, newSidecarTestAwaySource(t, thread))
		app.Start()
		sidecarViewSettle()
		wants := []string{}
		for _, c := range [][2]string{{"device:" + sidecarTestAwayDevice, "dana-laptop"}, {"device:0e000000-0000-4000-8000-000000000001", "0e000000"},
			{"device:none", ""}, {"enclave:studio", "studio"}, {"local", ""}, {"", ""}} {
			thread.emit(`{"type":"agent_spawned","child":"c","name":"helper","where":"` + c[0] + `"}`)
			wants = append(wants, c[1])
		}
		sidecarViewSettle()
		got := []string{}
		for _, row := range app.GetSnapshot().Rows.getAll() {
			if row.Kind == SidecarThreadLine && row.Line.What == SidecarThreadLineSpawned {
				got = append(got, row.Line.Detail)
			}
		}
		checkSidecarTestLines(t, "where they run", got, wants)
		app.Close()
	})
}

func TestSidecarThreadStopAskingIsOfferedWhereADeviceWasAway(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		source := newSidecarTestAwaySource(t, thread)
		app := newSidecarTestAwayApp(t, ownerCtx, source)
		is := func(when string, want string) {
			t.Helper()
			sidecarViewSettle()
			if got := app.GetSnapshot().StopAskingId; got != want {
				t.Errorf("%s it is %q, want %q", when, got, want)
			}
		}
		app.Start()
		is("with nothing to ask", "")
		app.StopAskingAway()
		is("where it isn't offered", "")
		thread.emit(sidecarTestAwayCard("p1", SidecarApprovalNoteActUnconfirmed))
		is("where the device's act is known", "")
		thread.emit(sidecarTestAwayCard("p2", SidecarApprovalNoteActOffline))
		is("where a device was away", SidecarThreadStopAskingOffered)
		app.StopAskingAway()
		is("while it is asked", SidecarThreadStopAskingAsking)
		app.StopAskingAway()
		source.answers <- errors.New("the storage is moving")
		is("once it failed", SidecarThreadStopAskingFailed)
		app.StopAskingAway()
		source.answers <- nil
		is("once it is done", SidecarThreadStopAskingStopped)
		app.StopAskingAway()
		is("and it stays", SidecarThreadStopAskingStopped)
		if len(source.asked) != 2 {
			t.Fatalf("asked %d times, want 2", len(source.asked))
		}
		if agentId := <-source.asked; agentId != sidecarTestThreadAgentId {
			t.Errorf("asked of %s", agentId)
		}
		if waiting := app.GetSnapshot().Waiting.Len(); waiting != 2 {
			t.Errorf("%d wait: it answers none of them", waiting)
		}
		thread.emit(`{"type":"approval_resolved","approvalId":"p2","state":"approved"}`)
		is("with that card answered", "")
		app.Close()
	})
}

// A screen that is hidden while the person's word is on its way doesn't take it back.
func TestSidecarThreadStopAskingOutlivesTheScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.standing = [][]byte{[]byte(sidecarTestAwayCard("p1", SidecarApprovalNoteActOffline))}
		source := newSidecarTestAwaySource(t, thread)
		app := newSidecarTestAwayApp(t, ownerCtx, source)
		app.Start()
		sidecarViewSettle()
		app.StopAskingAway()
		sidecarViewSettle()
		app.Stop()
		sidecarViewSettle()
		source.answers <- nil
		sidecarViewSettle()
		app.Start()
		sidecarViewSettle()
		if got := app.GetSnapshot().StopAskingId; got != SidecarThreadStopAskingStopped {
			t.Errorf("it is %q, want %q", got, SidecarThreadStopAskingStopped)
		}
		app.Close()
	})
}

// A thread that follows a session on another device shows no request, so it offers nothing: on ur.io the request's own card does
// (sidecar_agent_approvals_away.go).
func TestSidecarThreadOfALinkOffersNoStopAsking(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.standing = [][]byte{[]byte(sidecarTestAwayCard("p1", SidecarApprovalNoteActOffline))}
		app := newSidecarTestAwayApp(t, ownerCtx, sidecarTestThreadSource{thread})
		app.Start()
		sidecarViewSettle()
		if got := app.GetSnapshot().StopAskingId; got != "" {
			t.Errorf("a source without the act offers it as %q", got)
		}
		app.Close()
		if sidecarThreadCanStopAsking(&sidecarLinkThreadSource{}) || !sidecarThreadCanStopAsking(&sidecarHarnessThreadSource{}) {
			t.Error("the harness of this device takes it, and a link doesn't")
		}
	})
}
