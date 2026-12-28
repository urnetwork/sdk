//go:build !ios_extension && !js

// Connections() of an app on a desktop's daemon (sidecar_connections_remote.go), on a stand-in daemon: each read and act
// sent to its method on the paired network, the acts confirmed; a sign-in's page opened by the app and its end told once;
// a refusal before the page the act's error, one after it the listener's.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A daemon that runs a sign-in on a session of the act's own: its page shown where it has one, then its answer.
type testConnectionsRemote struct {
	*testModelsDaemon
	page     *sidecar.DaemonConnectionBrowser
	reply    any
	replyErr error
	methods  []string
	params   []json.RawMessage
	closed   int
}

func (self *testConnectionsRemote) dialOwn(context.Context) (sidecarControlChannel, error) {
	return self, nil
}

func (self *testConnectionsRemote) close() {
	self.closed += 1
}

func (self *testConnectionsRemote) connectSignIn(ctx context.Context, method string, params any, open func(page *sidecar.DaemonConnectionBrowser) error) (json.RawMessage, error) {
	sent, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	self.methods, self.params = append(self.methods, method), append(self.params, sent)
	if self.page != nil {
		if err := open(self.page); err != nil {
			return nil, err
		}
	}
	if self.replyErr != nil {
		return nil, self.replyErr
	}
	return json.Marshal(self.reply)
}

// Hears a sign-in's end.
type testSidecarConnectEnded struct {
	ended chan string
}

func newTestSidecarConnectEnded() *testSidecarConnectEnded {
	return &testSidecarConnectEnded{ended: make(chan string, 4)}
}

func (self *testSidecarConnectEnded) ConnectEnded(resultJson string) {
	self.ended <- resultJson
}

func testSidecarConnectionRefusal(code string) *sidecar.DaemonConnectionRefusalReply {
	return &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: code}}
}

// The reads answer the shapes the core in process answers: a connection's status with nothing the daemon answers beside it,
// the services, their disclosures in the language asked, and what to replace; an empty answer is an empty array and a
// refusal the core's error of it.
func TestSidecarConnectionsReadThroughTheDaemon(t *testing.T) {
	status := sidecar.ConnectionStatus{Label: "personal", Service: "google", Account: "bo@mail.example", State: sidecar.ConnectionStateActive,
		Features: []sidecar.ConnectionFeature{{Name: "calendar", On: true}}, Scopes: []string{"openid"}}
	repoId := sidecar.NewId()
	service := &sidecar.ServiceListedService{Id: "google", Name: "Google", Features: []*sidecar.ServiceListedWords{{Name: "calendar", Words: "reads events"}}}
	daemon := newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodConnectionsStatuses: {[]*sidecar.ConnectionView{{RepoId: repoId, ConnectionStatus: status, Egress: sidecar.AclComputeEgressAuto}}, []*sidecar.ConnectionView{}, testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeNotEnrolled)},
		sidecar.DaemonMethodConnectionsServices: {[]*sidecar.ServiceListedService{service}},
		sidecar.DaemonMethodConnectionsServicesShown: {[]*sidecar.ConnectionServiceWithDisclosure{{ServiceListedService: service, PolicyVersion: 7,
			Disclosure: sidecar.ConnectionServiceDisclosure{Id: "connect:google", Version: 2, Locale: "fr", Summary: "Google voit"}}}},
		sidecar.DaemonMethodConnectionsReplaceLs: {[]*sidecar.ConnectionReplaceView{
			{Kind: sidecar.ReplaceKindCalendar, RepoId: sidecar.NewId(), Label: "home", Host: "calendar.example"},
			{Kind: sidecar.ReplaceKindConnection, RepoId: repoId, Label: "personal", Service: "google", Account: "bo@mail.example",
				KeepsOld: true, Page: "https://myapps.example"}}},
	})
	connections := (&Sidecar{remote: daemon}).Connections()
	want, err := json.Marshal([]sidecar.ConnectionStatus{status})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := connections.List(); err != nil || data != string(want) {
		t.Fatalf("the list %s, %v, want %s", data, err, want)
	}
	if data, err := connections.List(); err != nil || data != "[]" {
		t.Fatalf("no connection reads %s, %v", data, err)
	}
	if data, err := connections.List(); data != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Fatalf("a device that is not enrolled reads %s, %v", data, err)
	}
	if data, err := connections.Services(); err != nil || !strings.Contains(data, `"words":"reads events"`) {
		t.Fatalf("the services %s, %v", data, err)
	}
	disclosed := []*sidecar.ConnectionServiceWithDisclosure{}
	data, err := connections.ServicesWithDisclosures("fr-CA")
	if err != nil || json.Unmarshal([]byte(data), &disclosed) != nil || len(disclosed) != 1 || disclosed[0].Id != "google" || disclosed[0].PolicyVersion != 7 ||
		disclosed[0].Disclosure.Summary != "Google voit" {
		t.Fatalf("the disclosures %s, %v", data, err)
	}
	asked := &sidecar.DaemonConnectionServicesShownParams{}
	calls := daemon.taken(sidecar.DaemonMethodConnectionsServicesShown)
	if len(calls) != 1 || json.Unmarshal(calls[0].params, asked) != nil || asked.Locale != "fr-CA" || asked.Network != daemon.network() || calls[0].confirmed {
		t.Fatalf("the disclosures were asked as %+v", calls)
	}
	offers := []*sidecar.ConnectionReplaceOffer{}
	data, err = connections.ToReplace()
	if err != nil || json.Unmarshal([]byte(data), &offers) != nil || len(offers) != 1 || offers[0].RepoId != repoId || !offers[0].KeepsOld || offers[0].Label != "personal" || offers[0].Pages[0].Url != "https://myapps.example" {
		t.Fatalf("what to replace %s, %v", data, err)
	}
}

// Each sign-in is sent to its method on the paired network, its page opened by the app with where the person removes the
// app first; what the app's browser answers goes nowhere, and the listener hears the daemon's answer once.
func TestSidecarConnectionsSignInThroughTheDaemon(t *testing.T) {
	page := &sidecar.DaemonConnectionBrowser{Url: "https://accounts.google.example/o/oauth2/v2/auth?state=synthetic", RedirectUri: "http://127.0.0.1:49152/cb/google",
		ExpiresAtMs: 1767323045000, Pages: []*sidecar.ServiceRevocationPage{{Url: "https://myapps.example"}}}
	daemon := &testConnectionsRemote{testModelsDaemon: newTestModelsDaemon(nil), page: page, reply: &sidecar.DaemonConnectionConnected{
		Connection: &sidecar.ConnectionView{ConnectionStatus: sidecar.ConnectionStatus{Label: "personal"}}, FeaturesOff: []string{"mail"}}}
	owner := &Sidecar{remote: daemon}
	host := &testSidecarConnectHost{callback: "https://elsewhere.example/cb?code=planted"}
	owner.SetConnectHost(host)
	connections := owner.Connections()
	network := daemon.network()
	for index, c := range []struct {
		act    func(listener SidecarConnectListener) error
		method string
		want   any
	}{
		{act: func(listener SidecarConnectListener) error {
			return connections.Connect(`{"service":"google","features":["calendar"],"label":"personal","egress":"direct"}`, listener)
		}, method: sidecar.DaemonMethodConnectionsConnect, want: &sidecar.DaemonConnectionConnectParams{Network: network, Purpose: sidecar.ConnectPurposeNew,
			Service: "google", Features: []string{"calendar"}, Label: "personal", Egress: sidecar.AclComputeEgressDirect}},
		{act: func(listener SidecarConnectListener) error {
			return connections.AddFeature("personal", "mail", listener)
		},
			method: sidecar.DaemonMethodConnectionsConnect, want: &sidecar.DaemonConnectionConnectParams{Network: network, Purpose: sidecar.ConnectPurposeAddFeature,
				Label: "personal", Features: []string{"mail"}}},
		{act: func(listener SidecarConnectListener) error { return connections.UseHere("personal", listener) },
			method: sidecar.DaemonMethodConnectionsConnect, want: &sidecar.DaemonConnectionConnectParams{Network: network, Purpose: sidecar.ConnectPurposeUseHere, Label: "personal"}},
		{act: func(listener SidecarConnectListener) error { return connections.Replace("personal", listener) },
			method: sidecar.DaemonMethodConnectionsConnect, want: &sidecar.DaemonConnectionConnectParams{Network: network, Purpose: sidecar.ConnectPurposeReplace, Label: "personal"}},
	} {
		listener := newTestSidecarConnectEnded()
		if err := c.act(listener); err != nil {
			t.Fatalf("act %d: %v", index, err)
		}
		ended := <-listener.ended
		if !strings.Contains(ended, `"label":"personal"`) || !strings.Contains(ended, `"features_off":["mail"]`) || strings.Contains(ended, "refusal") {
			t.Fatalf("act %d ended as %s", index, ended)
		}
		want, err := json.Marshal(c.want)
		if err != nil {
			t.Fatal(err)
		}
		if len(daemon.methods) != index+1 || daemon.methods[index] != c.method || string(daemon.params[index]) != string(want) {
			t.Fatalf("act %d sent %v %s, want %s", index, daemon.methods, daemon.params[index], want)
		}
		open := &sidecarConnectOpen{}
		if len(host.opened) != index+1 || json.Unmarshal([]byte(host.opened[index]), open) != nil || open.Url != page.Url || open.RedirectUri != page.RedirectUri ||
			open.ExpiresAtMs != page.ExpiresAtMs || len(open.Pages) != 1 || open.Pages[0].Url != "https://myapps.example" {
			t.Fatalf("act %d opened %v", index, host.opened)
		}
	}
	if calls := daemon.taken(sidecar.DaemonMethodConnectionsConnect); len(calls) != 0 {
		t.Fatalf("a sign-in held the shared session: %+v", calls)
	}
}

// A sign-in the daemon refuses before its page is the act's error, a disclosure with the text the app shows, and the
// listener hears nothing; one refused after it, and one whose page the person left, end at the listener by their code.
func TestSidecarConnectionsSignInRefusedByTheDaemon(t *testing.T) {
	daemon := &testConnectionsRemote{testModelsDaemon: newTestModelsDaemon(nil), reply: &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{
		Code: sidecar.ComputeDisclosureCodeRequired, Disclosure: "connect:google", Version: 3, Summary: "Google sees your account"}}}
	owner := &Sidecar{remote: daemon}
	host := &testSidecarConnectHost{}
	owner.SetConnectHost(host)
	connections := owner.Connections()
	listener := newTestSidecarConnectEnded()
	var required *sidecar.DisclosureRequiredError
	if err := connections.Connect(`{"service":"google"}`, listener); !errors.As(err, &required) || required.Id != "connect:google" || required.Version != 3 ||
		required.Summary != "Google sees your account" {
		t.Fatalf("a disclosure not acknowledged: %v", err)
	}
	daemon.reply = testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeNotFound)
	if err := connections.UseHere("personal", listener); !errors.Is(err, sidecar.ErrConnectionNotFound) {
		t.Fatalf("no such connection: %v", err)
	}
	daemon.replyErr = errSidecarRemoteOffline
	if err := connections.Replace("personal", listener); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a daemon that went away: %v", err)
	}
	if err := connections.Connect(`{"service":"google","token":"planted"}`, listener); !errors.Is(err, errSidecarConnectRequest) || len(daemon.methods) != 3 {
		t.Fatalf("a request with a field it does not take: %v, sent %v", err, daemon.methods)
	}
	if len(host.opened) != 0 || len(listener.ended) != 0 {
		t.Fatalf("a refused act opened %v and told the listener %d times", host.opened, len(listener.ended))
	}

	daemon.replyErr, daemon.page = nil, &sidecar.DaemonConnectionBrowser{Url: "https://accounts.google.example/auth"}
	daemon.reply = testSidecarConnectionRefusal(string(sidecar.ServiceCodeAccountMismatch))
	if err := connections.Replace("personal", listener); err != nil {
		t.Fatal(err)
	}
	if ended := <-listener.ended; ended != `{"refusal":{"code":"account_mismatch"}}` {
		t.Fatalf("a sign-in as another account ended as %s", ended)
	}
	host.openErr = errors.New("the person closed it")
	if err := connections.Replace("personal", listener); err != nil {
		t.Fatal(err)
	}
	if ended := <-listener.ended; !strings.Contains(ended, `"code":"`+sidecar.DaemonConnectionCodeDeclined+`"`) || strings.Contains(ended, "the person closed it") {
		t.Fatalf("a page left ended as %s", ended)
	}
}

// A service the network's policy refuses is refused before the page in the words the core in process says it in, which the
// app shows the person.
func TestSidecarConnectionsRefusalKeepsTheDaemonsWords(t *testing.T) {
	refusal := testSidecarConnectionRefusal(string(sidecar.ServiceCodeRefused))
	refusal.Refusal.Message = "the network's policy does not let its members connect this service"
	owner := &Sidecar{remote: &testConnectionsRemote{testModelsDaemon: newTestModelsDaemon(nil), reply: refusal}}
	owner.SetConnectHost(&testSidecarConnectHost{})
	inProcess := &sidecar.ServiceError{Code: sidecar.ServiceCodeRefused, Message: refusal.Refusal.Message}
	if err := owner.Connections().Connect(`{"service":"google"}`, nil); !errors.Is(err, inProcess) || err.Error() != inProcess.Error() {
		t.Fatalf("a service the policy refuses: %v, want %v", err, inProcess)
	}
}

// Keeping a connection and disconnecting one go to the daemon as the person's confirmed acts, a disconnect over the links
// its plan named; a token the provider did not end is the core's own error.
func TestSidecarConnectionsActThroughTheDaemon(t *testing.T) {
	repoId, linkRepoId := sidecar.NewId(), sidecar.NewId()
	daemon := newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodConnectionsReplaceLs: {
			[]*sidecar.ConnectionReplaceView{{Kind: sidecar.ReplaceKindConnection, RepoId: repoId, Label: "personal"}},
			[]*sidecar.ConnectionReplaceView{{Kind: sidecar.ReplaceKindConnection, RepoId: repoId, Label: "personal"}},
			[]*sidecar.ConnectionReplaceView{{Kind: sidecar.ReplaceKindCalendar, RepoId: linkRepoId, Label: "home"}}},
		sidecar.DaemonMethodConnectionsReplaceDismiss: {struct{}{}, testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeNotFound)},
		sidecar.DaemonMethodConnectionsDisconnectPlan: {&sidecar.ConnectionDisconnectPlan{RepoId: repoId, Label: "personal", Links: []*sidecar.CalendarLinkView{{RepoId: linkRepoId}}}},
		sidecar.DaemonMethodConnectionsDisconnect:     {testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeNotRevoked), &sidecar.ConnectionDisconnected{RepoId: repoId}},
	})
	connections := (&Sidecar{remote: daemon}).Connections()
	if err := connections.DismissReplace("personal"); err != nil {
		t.Fatal(err)
	}
	if err := connections.DismissReplace("personal"); !errors.Is(err, sidecar.ErrConnectionNotFound) {
		t.Fatalf("a connection that went meanwhile: %v", err)
	}
	if err := connections.DismissReplace("home"); !errors.Is(err, sidecar.ErrConnectionNotFound) {
		t.Fatalf("no such connection to keep: %v", err)
	}
	kept := &sidecar.DaemonConnectionReplaceDismissParams{}
	calls := daemon.taken(sidecar.DaemonMethodConnectionsReplaceDismiss)
	if len(calls) != 2 || !calls[0].confirmed || json.Unmarshal(calls[0].params, kept) != nil || kept.RepoId != repoId || kept.Network != daemon.network() {
		t.Fatalf("keeping it sent %+v", calls)
	}
	if err := connections.Disconnect("personal"); !errors.Is(err, sidecar.ErrConnectionNotRevoked) {
		t.Fatalf("a token that was not ended: %v", err)
	}
	if err := connections.Disconnect("personal"); err != nil {
		t.Fatal(err)
	}
	calls = daemon.taken(sidecar.DaemonMethodConnectionsDisconnect)
	params := &sidecar.DaemonConnectionDisconnectParams{}
	if len(calls) != 2 || !calls[1].confirmed || json.Unmarshal(calls[1].params, params) != nil || params.RepoId != repoId || params.Anyway ||
		!slices.Equal(params.LinkRepoIds, []sidecar.Id{linkRepoId}) || params.Network != daemon.network() {
		t.Fatalf("the disconnect sent %+v", calls)
	}
}

// The daemon ends the person's logins at one provider after another, so the Leave goes on a session of its own: on the
// shared one a slow provider would run past a call's bound, and the app would report a failure of a Leave that goes on.
func TestSidecarConnectionsLeaveTakesItsOwnSession(t *testing.T) {
	daemon := &testConnectionsRemote{testModelsDaemon: newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodConnectionsLeavePlan: {&sidecar.ConnectionLeavePlan{Connections: []*sidecar.ConnectionDisconnectPlan{{RepoId: sidecar.NewId(), Label: "personal"}}}},
		sidecar.DaemonMethodConnectionsLeave:     {&sidecar.ConnectionLeaving{}},
	})}
	owner := &Sidecar{remote: daemon}
	t.Cleanup(owner.Plans().close)
	connections := owner.Connections()
	shown, err := connections.LeavePlan()
	if err != nil || daemon.closed != 0 {
		t.Fatalf("what leaving ends: %s, %v, %d sessions of its own", shown, err, daemon.closed)
	}
	if _, err := connections.Leave(shown, false); err != nil {
		t.Fatal(err)
	}
	if calls := daemon.taken(sidecar.DaemonMethodConnectionsLeave); len(calls) != 1 || !calls[0].confirmed || daemon.closed != 1 {
		t.Fatalf("the leave sent %+v, %d sessions of its own opened and closed", calls, daemon.closed)
	}
}

// What leaving would end, and a Leave refused with nothing done, are refused in the daemon's own words, or as the core's
// error where the code alone names it.
func TestSidecarConnectionsLeaveKeepsTheDaemonsWords(t *testing.T) {
	worded := testSidecarConnectionRefusal(string(sidecar.ServiceCodeRefused))
	worded.Refusal.Message = "the service does not answer for this account"
	owner := &Sidecar{remote: newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodConnectionsLeavePlan: {worded, testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeNotEnrolled)},
		sidecar.DaemonMethodConnectionsLeave:     {worded, testSidecarConnectionRefusal(sidecar.DaemonConnectionCodeChanged)},
	})}
	connections := owner.Connections()
	inProcess := &sidecar.ServiceError{Code: sidecar.ServiceCodeRefused, Message: worded.Refusal.Message}
	if shown, err := connections.LeavePlan(); shown != "" || !errors.Is(err, inProcess) || err.Error() != inProcess.Error() {
		t.Errorf("what leaving ends, refused: %s, %v, want %v", shown, err, inProcess)
	}
	if shown, err := connections.LeavePlan(); shown != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Errorf("what leaving ends on a device that is not enrolled: %s, %v", shown, err)
	}
	const plan = `{"connections":[]}`
	if answer, err := connections.Leave(plan, false); answer != "" || !errors.Is(err, inProcess) || err.Error() != inProcess.Error() {
		t.Errorf("a leave the service refuses: %s, %v, want %v", answer, err, inProcess)
	}
	if answer, err := connections.Leave(plan, false); answer != "" || !errors.Is(err, sidecar.ErrConnectionDisconnectChanged) {
		t.Errorf("a leave of what changed since: %s, %v", answer, err)
	}
}
