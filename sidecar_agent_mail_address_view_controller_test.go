//go:build !ios_extension && !js

package sdk

import (
	"context"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The mailbox of Edit inbox's tests, where an agent's address is made too.
type testAgentMailAddress struct {
	*testMailInboxes
}

func (self *testAgentMailAddress) createAgentAddress(ctx context.Context, name string) error {
	return self.write(ctx, "create "+name, func() {
		self.setAddresses(func(addresses []*sidecarDeskAddress) []*sidecarDeskAddress {
			return append(addresses, &sidecarDeskAddress{address: name + "@net.example", kind: sidecarDeskKindAgent, known: true, mine: true})
		})
	})
}

func openTestAgentMailAddress(ctx context.Context, source *testAgentMailAddress, name string) *SidecarAgentMailAddressViewController {
	view := newSidecarAgentMailAddressViewController(ctx, source, newSidecarMailDesk(ctx, source, defaultSidecarMailDeskSettings()), name,
		defaultSidecarAgentMailAddressSettings())
	view.Start()
	sidecarViewSettle()
	return view
}

// An agent with no address gets the one of its name, by one press each time, also after an approval it waited for; and
// the person deletes it.
func TestAgentMailAddressIsMadeAndDeleted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testAgentMailAddress{testMailInboxes: newTestMailInboxes()}
		view := openTestAgentMailAddress(ctx, source, "fixer")
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarAgentMailAddressNone || snapshot.Address != "fixer@net.example" || !snapshot.CanCreate || snapshot.CanDelete || snapshot.Task != nil {
			t.Fatalf("it opens as %+v", snapshot)
		}
		approvalId := sidecar.NewId()
		source.do(func() { source.writeErr = sidecarMailRefusalOf(&sidecar.ApprovalPendingError{ApprovalId: approvalId}) })
		view.Create()
		view.Create()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Task.State != SidecarMailTaskWaiting || snapshot.Task.ApprovalId != approvalId.String() || !snapshot.CanCreate || len(source.writes) != 1 {
			t.Fatalf("it waits as %+v after %v", snapshot, source.writes)
		}
		source.do(func() { source.writeErr = nil })
		view.Create()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarAgentMailAddressOwn || snapshot.Task.State != SidecarMailTaskDone ||
			snapshot.TaskKind != SidecarAgentMailAddressTaskCreate || !snapshot.CanDelete || snapshot.CanCreate {
			t.Fatalf("made it is %+v", snapshot)
		}
		view.Delete()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarAgentMailAddressNone || snapshot.TaskKind != SidecarAgentMailAddressTaskDelete || len(source.writes) != 3 ||
			source.writes[2] != "delete fixer@net.example" {
			t.Fatalf("deleted it is %+v after %v", snapshot, source.writes)
		}
	})
}

// Another's address of that name is not the agent's: nothing makes or deletes it. A name no address can have says so, and
// a network with no mail shows nothing.
func TestAgentMailAddressIsNeverAnothers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testAgentMailAddress{testMailInboxes: newTestMailInboxes()}
		for name, want := range map[string]string{
			"work": SidecarAgentMailAddressTaken, "dana": SidecarAgentMailAddressTaken, "family": SidecarAgentMailAddressTaken,
			"postmaster": SidecarAgentMailAddressRefused, "helper": SidecarAgentMailAddressOwn,
		} {
			view := openTestAgentMailAddress(ctx, source, name)
			view.Create()
			if want != SidecarAgentMailAddressOwn {
				view.Delete()
			}
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.StateId != want || snapshot.CanCreate || snapshot.CanDelete != (want == SidecarAgentMailAddressOwn) {
				t.Errorf("%s: %+v", name, snapshot)
			}
		}
		if len(source.writes) != 0 {
			t.Errorf("it wrote %v", source.writes)
		}
		source.setAddresses(func(addresses []*sidecarDeskAddress) []*sidecarDeskAddress { return nil })
		view := openTestAgentMailAddress(ctx, source, "fixer")
		if snapshot := view.GetSnapshot(); snapshot.StateId != SidecarAgentMailAddressNoMail || snapshot.CanCreate {
			t.Errorf("with no mail: %+v", snapshot)
		}
		// nobody has to have made admin@ first
		book := sidecarDeskBookOf(&sidecarMailBookState{AdminInbox: &sidecarMailBookAdminInbox{Address: "admin@k3xr2v9fq0.ur.xyz", State: "absent"}})
		if zone := book.zone(); zone != "k3xr2v9fq0.ur.xyz" {
			t.Errorf("the network's domain is %q", zone)
		}
	})
}
