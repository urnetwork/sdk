//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// Connected services over a scripted daemon: what each method answers as the
// page shows it, and what each act names.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func testConnectionsOwner(handle func(method string, params json.RawMessage) (any, error)) (*sidecarConnectionsCoreSource, *testCloudDaemon) {
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		return handle(method, params)
	})
	return &sidecarConnectionsCoreSource{owner: &Sidecar{remote: daemon}}, daemon
}

func TestSidecarConnectionsOverADaemon(t *testing.T) {
	repoId, linkId := sidecar.NewId(), sidecar.NewId()
	source, daemon := testConnectionsOwner(func(method string, params json.RawMessage) (any, error) {
		switch method {
		case sidecar.DaemonMethodConnectionsLs:
			view := &sidecar.ConnectionView{RepoId: repoId, Egress: sidecar.AclComputeEgressDirect, ConnectedAtMs: 7}
			view.Label, view.Service, view.Account, view.State = "mail", "google", "sam@sdktest.example\n", sidecar.ConnectionStateActive
			view.Features = []sidecar.ConnectionFeature{{Name: "gmail", On: true}}
			return []*sidecar.ConnectionView{view, nil}, nil
		case sidecar.DaemonMethodConnectionsServicesShown:
			// an older one answers the services alone, with no disclosures' words
			return nil, &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
		case sidecar.DaemonMethodConnectionsServices:
			return []map[string]any{
				{"id": "google", "name": "Google", "features": []map[string]string{{"name": "gmail", "words": "Read and send mail"}, {"name": "later", "words": ""}}},
				{"id": "google", "name": "Google again", "features": []map[string]string{{"name": "gmail", "words": "Read"}}},
				{"id": "none", "name": "None", "features": []any{}},
			}, nil
		case sidecar.DaemonMethodConnectionsDisconnectPlan:
			return &sidecar.ConnectionDisconnectPlan{RepoId: repoId, Label: "mail", Links: []*sidecar.CalendarLinkView{{RepoId: linkId, Label: "Work"}}}, nil
		case sidecar.DaemonMethodConnectionsDisconnect:
			refusal := &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: sidecar.DaemonConnectionCodeNotRevoked}}
			refusal.Disconnected = &sidecar.ConnectionDisconnected{RepoId: repoId, Pages: []*sidecar.ServiceRevocationPage{nil, {Url: "https://one.example/apps"}}}
			return refusal, nil
		}
		return nil, errors.New("method not found")
	})
	ctx := context.Background()

	connections, err := source.connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, len(connections), 1)
	connect.AssertEqual(t, connections[0].row, SidecarConnectionRow{
		Key: repoId.String(), Label: "mail", ServiceId: "google", AccountName: "sam@sdktest.example", StateId: SidecarConnectionActive, Direct: true, ConnectedAtMillis: 7,
	})
	connect.AssertEqual(t, connections[0].features, []SidecarConnectionFeature{{Id: "gmail", On: true}})

	services, err := source.services(ctx)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, len(services), 1)
	connect.AssertEqual(t, services[0].Name, "Google")
	connect.AssertEqual(t, services[0].Features.Len(), 1)

	plan, err := source.plan(ctx, &connections[0].row)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, plan.calendarNames, []string{"Work"})
	ended, err := source.disconnect(ctx, plan, false)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, *ended, sidecarConnectionEnd{refusalId: SidecarConnectionErrorNotRevoked, providerPageUrl: "https://one.example/apps"})
	calls := daemon.taken()
	last := calls[len(calls)-1]
	connect.AssertEqual(t, last.confirmed, true)
	named := &sidecar.DaemonConnectionDisconnectParams{}
	if err := json.Unmarshal(last.params, named); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, *named, sidecar.DaemonConnectionDisconnectParams{Network: "the paired network", RepoId: repoId, LinkRepoIds: []sidecar.Id{linkId}})

	// a plan that is asked by its label and is another connection's is none
	if _, err := source.plan(ctx, &SidecarConnectionRow{Key: linkId.String(), Label: "mail"}); err == nil {
		t.Fatal("another connection's plan was shown")
	}
	// a phone's seam is not a desktop's: only the app's own launcher opens a page for ur
	source.owner.SetConnectHost(&testCloudConnectHost{})
	connect.AssertEqual(t, source.connects(), false)
	ended, err = source.signIn(ctx, &sidecarSignInAsk{actId: SidecarConnectionActConnect, serviceId: "google", featureIds: []string{"gmail"}})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, ended.refusalId, SidecarConnectionErrorNoBrowser)
}

func TestSidecarConnectionsRefusals(t *testing.T) {
	code := ""
	source, _ := testConnectionsOwner(func(method string, params json.RawMessage) (any, error) {
		if code == "" {
			return nil, errors.New("the daemon ended")
		}
		return &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: code}}, nil
	})
	ctx := context.Background()
	stateOf := func() *SidecarReadState {
		read := &sidecarRead{}
		_, err := source.connections(ctx)
		if err == nil {
			t.Fatal("a refusal was read as connections")
		}
		read.fail(err, time.Time{})
		return read.snapshot()
	}
	connect.AssertEqual(t, stateOf().State, SidecarReadFailed)
	code = sidecar.DaemonConnectionCodeNotEnrolled
	connect.AssertEqual(t, stateOf().State, SidecarReadUnavailable)
	code = sidecar.DaemonConnectionCodePolicyUnread
	connect.AssertEqual(t, stateOf().State, SidecarReadFailed)
	connect.AssertEqual(t, stateOf().ErrorId, sidecar.DaemonConnectionCodePolicyUnread)

	// an act whose answer was lost is not refused
	code = ""
	plan := &sidecarConnectionPlan{key: sidecar.NewId().String()}
	if _, err := source.disconnect(ctx, plan, false); err == nil {
		t.Fatal("an answer that was lost was read as one")
	}

	// the disclosure that was not acknowledged is named
	ended, err := sidecarConnectionRefused(&sidecar.DisclosureRequiredError{Id: "connect:google"})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, ended.refusalId, SidecarConnectionErrorDisclosure)
	connect.AssertEqual(t, ended.disclosureId, "connect:google")
}

// With neither a core nor a daemon there is nothing to show, and nothing is
// asked.
func TestSidecarConnectionsWithoutABackend(t *testing.T) {
	source := &sidecarConnectionsCoreSource{owner: &Sidecar{}}
	if _, err := source.connections(context.Background()); err != errSidecarViewUnavailable {
		t.Fatal(err)
	}
	if _, err := source.services(context.Background()); err != errSidecarViewUnavailable {
		t.Fatal(err)
	}
}

// What removed devices could still sign in to, one row for all the devices that
// held it, and the person's word, over a daemon. One from before it says that it is
// not known.
func TestSidecarConnectionReplacesOverADaemon(t *testing.T) {
	repoId, linkId := sidecar.NewId(), sidecar.NewId()
	older := false
	source, daemon := testConnectionsOwner(func(method string, params json.RawMessage) (any, error) {
		switch {
		case method == sidecar.DaemonMethodConnectionsReplaceLs && !older:
			held := sidecar.ConnectionReplaceView{Kind: sidecar.ReplaceKindConnection, RepoId: repoId, Label: "mail", Service: "google", ServiceName: "Google",
				Account: "sam@sdktest.example", Reason: "stood", Device: "Old phone", Renewed: true, Here: true, KeepsOld: true}
			second := held
			second.Reason, second.Device, second.Compromise, second.Renewed = "held", "Old laptop", true, false
			return []*sidecar.ConnectionReplaceView{&held, nil, &second, {Kind: sidecar.ReplaceKindCalendar, RepoId: linkId, Label: "Home",
				Form: sidecar.CalendarLinkFormCaldav, Host: "caldav.sdktest.example", Provider: "elsewhere", Here: true, Gone: true}}, nil
		case method == sidecar.DaemonMethodConnectionsReplaceDismiss && !older:
			asked := &sidecar.DaemonConnectionReplaceDismissParams{}
			if err := json.Unmarshal(params, asked); err != nil || asked.RepoId != linkId {
				return nil, errors.New("another calendar")
			}
			return struct{}{}, nil
		}
		return nil, &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	})
	ctx := context.Background()

	replaces, err := source.replaces(ctx)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(replaces), 2)
	mail, home := *replaces[0], *replaces[1]
	connect.AssertEqual(t, mail.DeviceNames.getAll(), []string{"Old phone", "Old laptop"})
	mail.DeviceNames = nil
	connect.AssertEqual(t, mail, SidecarConnectionReplace{Key: repoId.String(), KindId: SidecarReplaceConnection, Label: "mail", ServiceId: "google", ServiceName: "Google",
		AccountName: "sam@sdktest.example", LostOrStolen: true, Held: true, CanReplace: true, KeepsOld: true})
	connect.AssertEqual(t, home.DeviceNames.Len(), 0)
	home.DeviceNames = nil
	connect.AssertEqual(t, home, SidecarConnectionReplace{Key: linkId.String(), KindId: SidecarReplaceCalendar, Label: "Home", FormId: SidecarCalendarFormCaldav,
		Host: "caldav.sdktest.example", ReachId: SidecarCalendarReachOther, Gone: true})

	ended, err := source.dismissReplace(ctx, linkId.String())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, *ended, sidecarConnectionEnd{})
	calls := daemon.taken()
	connect.AssertEqual(t, calls[len(calls)-1].method, sidecar.DaemonMethodConnectionsReplaceDismiss)
	connect.AssertEqual(t, calls[len(calls)-1].confirmed, true)

	older = true
	_, err = source.replaces(ctx)
	connect.AssertEqual(t, err, errSidecarViewUnavailable)
}

// A phone's own core is asked in process, with no daemon, and takes the person's word.
// Before it has read its network's verified state it can't know what removed devices
// held: the page says that it couldn't check, and never that there is nothing. With that
// state it lists them (TestSidecarConnectionsListReadsAVerifiedEnrolledOwner).
func TestSidecarConnectionReplacesInProcess(t *testing.T) {
	source := &sidecarConnectionsCoreSource{owner: newTestEnrolledSidecar(t)}
	if replaces, err := source.replaces(t.Context()); err == nil {
		t.Fatalf("a core without a verified state listed %d", len(replaces))
	}
	view := newSidecarConnectionsViewController(t.Context(), &testShownMember{}, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
	defer view.Close()
	view.Start()
	snapshot := view.GetSnapshot()
	for ends := time.Now().Add(testSidecarTimeout); snapshot.ReplacesRead.State == SidecarReadLoading; snapshot = view.GetSnapshot() {
		if time.Now().After(ends) {
			t.Fatal("the page never said that it couldn't check")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snapshot.ReplacesRead.State != SidecarReadFailed || !snapshot.ReplacesRead.CanRetry || snapshot.Replaces.Len() != 0 {
		t.Fatalf("the page says %+v of %d", snapshot.ReplacesRead, snapshot.Replaces.Len())
	}

	ended, err := source.dismissReplace(t.Context(), sidecar.NewId().String())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, *ended, sidecarConnectionEnd{})
}

// How a replacement that this process's core ran ended. On an Android phone the account picker comes after every old
// sign-in ended, and the core says so with why it closed or failed; elsewhere a page comes then.
func TestSidecarConnectionReplaceEndsInProcess(t *testing.T) {
	flow := &sidecar.ConnectFlow{}
	after := func(cause error) error { return fmt.Errorf("%w: %w", sidecar.ErrConnectionReplaceEnded, cause) }
	fault := errors.New("a fault")
	for _, c := range []struct {
		name      string
		replacing *sidecar.ConnectionReplacing
		err       error
		signInErr error
		want      sidecarConnectionEnd
	}{
		{name: "the picker answered", replacing: &sidecar.ConnectionReplacing{Ended: true, Usable: true}, want: sidecarConnectionEnd{oldEnded: true}},
		{name: "the picker closed", err: after(sidecar.ErrConnectDeclined), want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined, oldEnded: true}},
		{name: "the picker failed", err: after(fault), want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable, oldEnded: true}},
		{name: "an old sign-in not ended", err: fmt.Errorf("%w: %w", sidecar.ErrConnectionNotRevoked, fault), want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorNotRevoked}},
		{name: "nothing begun", err: fault, want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable}},
		{name: "signed in on the page", replacing: &sidecar.ConnectionReplacing{Ended: true, Flow: flow}, want: sidecarConnectionEnd{oldEnded: true}},
		{name: "the page left", replacing: &sidecar.ConnectionReplacing{Ended: true, Flow: flow}, signInErr: errSidecarConnectLeft,
			want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined, oldEnded: true}},
		{name: "the page failed", replacing: &sidecar.ConnectionReplacing{Ended: true, Flow: flow}, signInErr: fault,
			want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable, oldEnded: true}},
		{name: "the page left at a service that keeps the old one", replacing: &sidecar.ConnectionReplacing{Flow: flow}, signInErr: errSidecarConnectLeft,
			want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined}},
	} {
		ended, err := sidecarReplaceEnded(c.replacing, c.err, func(asked *sidecar.ConnectFlow) (*sidecar.DaemonConnectionConnected, error) {
			if asked != flow {
				t.Fatalf("%s: another sign-in ran", c.name)
			}
			return &sidecar.DaemonConnectionConnected{}, c.signInErr
		})
		if err != nil || *ended != c.want {
			t.Fatalf("%s: %+v, %v", c.name, ended, err)
		}
	}
	if ended, err := sidecarReplaceEnded(&sidecar.ConnectionReplacing{Flow: flow}, nil, func(*sidecar.ConnectFlow) (*sidecar.DaemonConnectionConnected, error) {
		return nil, fault
	}); err == nil {
		t.Fatalf("a sign-in that failed without a reason ended %+v", ended)
	}
}
