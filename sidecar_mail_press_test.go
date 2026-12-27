//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_press_test.go -- what a page of Burner says to the core of a press
// that needs an approval (owner decision 1482): which request the press waited on.
// A no to that one answers the press. An earlier no answers none, and the next
// press asks anew. It is read here as a daemon reads it, off the wire.

import (
	"context"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The requests that each press waited on, as the daemon was told; nil for a press
// that says nothing of it.
func testMailPressWaits(t *testing.T, presses []context.Context) []*[]sidecar.Id {
	t.Helper()
	const method = "test.press"
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		return struct{}{}, nil, request.Method == method
	}
	daemon.start()
	_, remote, _ := openTestRemoteSidecar(t, socketPath)
	for _, press := range presses {
		var reply struct{}
		// what a call carries outlives the page's own end
		if err := remote.call(context.WithoutCancel(press), method, struct{}{}, true, &reply); err != nil {
			t.Fatal(err)
		}
	}
	waits := []*[]sidecar.Id{}
	for _, request := range daemon.seen() {
		if request.Method == method {
			waits = append(waits, request.UrWaits)
		}
	}
	return waits
}

// Each act of a page is pressed, waits, is pressed again and hears a no, and is
// pressed once more.
func TestMailPagesPressAgainAfterANo(t *testing.T) {
	approvalId := sidecar.NewId()
	waiting, denied := &sidecarMailRefusal{approvalId: approvalId.String()}, &sidecarMailRefusal{code: "denied"}
	// answer says what the next press comes to
	three := func(press func(), answer func(err error)) {
		for _, err := range []error{waiting, denied, waiting} {
			answer(err)
			press()
			sidecarViewSettle()
		}
	}
	for _, page := range []struct {
		name string
		run  func(t *testing.T, ctx context.Context) *testMailbox
	}{
		{"a group deleted", func(t *testing.T, ctx context.Context) *testMailbox {
			team := newTestMailTeam()
			group := openTestMailGroup(ctx, team)
			three(func() { group.Delete(testMailGroup) }, func(err error) { team.do(func() { team.writeErr = err }) })
			return team.testMailbox
		}},
		{"an address deleted", func(t *testing.T, ctx context.Context) *testMailbox {
			inboxes := newTestMailInboxes()
			edit := openTestMailInboxEdit(ctx, inboxes, testMailWork)
			three(func() { edit.Delete(testMailWork) }, func(err error) { inboxes.do(func() { inboxes.writeErr = err }) })
			return inboxes.testMailbox
		}},
		{"a category's address rotated", func(t *testing.T, ctx context.Context) *testMailbox {
			vault := newTestMailVault()
			category := openTestMailCategory(ctx, vault)
			category.OpenAddressRotation()
			three(func() { category.RotateAddress(testMailLabel) }, func(err error) { vault.do(func() { vault.writeErr = err }) })
			return vault.testMailbox
		}},
		{"a category made", func(t *testing.T, ctx context.Context) *testMailbox {
			vault := newTestMailVault()
			made := newSidecarNewCategoryViewController(ctx, vault, newSidecarMailDesk(ctx, vault, defaultSidecarMailDeskSettings()), defaultSidecarNewCategorySettings())
			made.Start()
			made.EditSite("store.example")
			sidecarViewSettle()
			three(made.Create, func(err error) { vault.do(func() { vault.writeErr = err }) })
			return vault.testMailbox
		}},
		{"a list left", func(t *testing.T, ctx context.Context) *testMailbox {
			box := newTestMailbox(3)
			desk := newSidecarMailDesk(ctx, box, defaultSidecarMailDeskSettings())
			three(func() { desk.unsubscribe(testMailId(1)) }, func(err error) { box.do(func() { box.unsubscribeErr = err }) })
			return box
		}},
		{"an address made", func(t *testing.T, ctx context.Context) *testMailbox {
			box := newTestMailHome(4)
			box.book = testMailFirstBook()
			home := newTestBurnerHome(t, ctx, box)
			defer home.Close()
			home.act(home.Start, func() { home.EditName("sam") })
			three(home.CreateAddress, func(err error) { box.do(func() { box.createErr = err }) })
			return box.testMailbox
		}},
		{"a message sent", func(t *testing.T, ctx context.Context) *testMailbox {
			outbox := newTestMailOutbox(t, ctx)
			for _, err := range []error{waiting, denied, waiting} {
				outbox.press("1", "t", false)
				outbox.post.answer(t, err)
			}
			return outbox.post.testMailbox
		}},
	} {
		t.Run(page.name, func(t *testing.T) {
			var presses []context.Context
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				box := page.run(t, ctx)
				presses = testMailHeld(box, &box.presses)
			})
			waits := testMailPressWaits(t, presses)
			if len(waits) != 3 {
				t.Fatalf("%d presses reached the source", len(waits))
			}
			for i, want := range [][]sidecar.Id{{}, {approvalId}, {}} {
				if waits[i] == nil || !slices.Equal(*waits[i], want) {
					t.Errorf("press %d waited on %v, want %v", i+1, waits[i], want)
				}
			}
		})
	}
}
