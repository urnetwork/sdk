//go:build !ios_extension && !js

// The person's acts on their connected services through the SDK (sidecar_connections_acts.go; CONN-M13-10): the browser
// seam answers a sign-in's callback once, a desktop's page opened while its loopback takes the redirect; Android's
// AuthorizationClient answer read strictly into the core's shape; the App Link only where the app says its Auth Tab
// holds it verified; every act refused before anything is read without a core or a browser seam. An app on a desktop's
// daemon is in sidecar_connections_remote_test.go.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The app's browser seam: each request it was handed, and what it answers.
type testSidecarConnectHost struct {
	stateLock  sync.Mutex
	opened     []string
	authorized []string
	callback   string
	openErr    error
	authorize  string
}

func (self *testSidecarConnectHost) Open(requestJson string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.opened = append(self.opened, requestJson)
	return self.callback, self.openErr
}

func (self *testSidecarConnectHost) Authorize(requestJson string) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.authorized = append(self.authorized, requestJson)
	return self.authorize, nil
}

// A sign-in as the SDK runs it, its loopback a desktop's where loopback is set.
type testSidecarConnectFlow struct {
	loopback  *sidecar.ConnectLoopback
	completed []string
	waited    int
	closed    int
	result    *sidecar.ConnectResult
}

func (self *testSidecarConnectFlow) AuthorizationUrl() string {
	return "https://accounts.google.example/o/oauth2/v2/auth?state=synthetic"
}

func (self *testSidecarConnectFlow) RedirectUri() string {
	return "https://oauth.ur.example/cb/google"
}

func (self *testSidecarConnectFlow) Request() *sidecar.ConnectRequest {
	return nil
}

func (self *testSidecarConnectFlow) Loopback() *sidecar.ConnectLoopback {
	return self.loopback
}

func (self *testSidecarConnectFlow) Wait(ctx context.Context) (*sidecar.ConnectResult, error) {
	self.waited += 1
	return self.result, nil
}

func (self *testSidecarConnectFlow) Complete(ctx context.Context, redirectUrl string) (*sidecar.ConnectResult, error) {
	self.completed = append(self.completed, redirectUrl)
	return self.result, nil
}

func (self *testSidecarConnectFlow) Close() {
	self.closed += 1
}

// A phone's sign-in hands the host the page and its redirect once and completes with the one callback it answered; a
// host that answers none leaves the flow uncompleted, declined; a desktop's opens the page and waits on its loopback,
// never completing from what the host answered. Each closes its flow once.
func TestSidecarConnectHostCallbackOnce(t *testing.T) {
	callback := "https://oauth.ur.example/cb/google?code=synthetic&state=synthetic"
	host := &testSidecarConnectHost{callback: callback}
	flow := &testSidecarConnectFlow{result: &sidecar.ConnectResult{FeaturesOff: []string{"mail"}}}
	connected, err := sidecarConnectRun(context.Background(), flow, []*sidecar.ServiceRevocationPage{{Url: "https://myapps.example"}}, host, nil)
	if err != nil || !slices.Equal(flow.completed, []string{callback}) || flow.waited != 0 || flow.closed != 1 || len(host.opened) != 1 {
		t.Fatalf("a phone's sign-in: %v, completed %v, waited %d, closed %d, opened %v", err, flow.completed, flow.waited, flow.closed, host.opened)
	}
	open := &sidecarConnectOpen{}
	if err := json.Unmarshal([]byte(host.opened[0]), open); err != nil || open.Url != flow.AuthorizationUrl() || open.RedirectUri != flow.RedirectUri() ||
		len(open.Pages) != 1 || open.Pages[0].Url != "https://myapps.example" {
		t.Fatalf("the host was handed %s", host.opened[0])
	}
	reply := sidecarConnectReply(connected, nil)
	if !strings.Contains(reply, `"features_off":["mail"]`) || strings.Contains(reply, "refusal") {
		t.Fatalf("the listener heard %s", reply)
	}

	left := &testSidecarConnectHost{}
	leftFlow := &testSidecarConnectFlow{result: &sidecar.ConnectResult{}}
	if _, err := sidecarConnectRun(context.Background(), leftFlow, nil, left, nil); !errors.Is(err, sidecar.ErrConnectDeclined) || len(leftFlow.completed) != 0 ||
		leftFlow.closed != 1 {
		t.Fatalf("a sign-in left: %v, completed %v", err, leftFlow.completed)
	}
	if reply := sidecarConnectReply(nil, errSidecarConnectLeft); !strings.Contains(reply, `"code":"`+sidecar.DaemonConnectionCodeDeclined+`"`) {
		t.Fatalf("the listener heard %s", reply)
	}

	desktop := &testSidecarConnectHost{callback: "https://elsewhere.example/cb?code=planted"}
	desktopFlow := &testSidecarConnectFlow{loopback: &sidecar.ConnectLoopback{}, result: &sidecar.ConnectResult{}}
	if _, err := sidecarConnectRun(context.Background(), desktopFlow, nil, desktop, nil); err != nil || desktopFlow.waited != 1 ||
		len(desktopFlow.completed) != 0 || len(desktop.opened) != 1 || desktopFlow.closed != 1 {
		t.Fatalf("a desktop's sign-in: %v, waited %d, completed %v", err, desktopFlow.waited, desktopFlow.completed)
	}
}

// AuthorizationClient through the host: the request names the service, client, account and scopes; a token answered
// reaches the core as bytes with its lifetime; the host's codes are the core's errors, and an answer that does not
// read, or names no token, is declined.
func TestSidecarConnectionsAuthorizeAndroid(t *testing.T) {
	host := &testSidecarConnectHost{authorize: `{"access_token":"synthetic-access","expires_in_seconds":3599,"scopes":["calendar"]}`}
	authorizer := &sidecarConnectAuthorizer{host: host}
	request := &sidecar.ConnectAuthorizeRequest{Service: "google", ClientId: "synthetic.apps.example", Account: "bo@mail.example",
		Scopes: []string{"calendar"}, Interactive: true}
	authorization, err := authorizer.Authorize(context.Background(), request)
	if err != nil || string(authorization.AccessToken) != "synthetic-access" || authorization.ExpiresIn != 3599*time.Second ||
		!slices.Equal(authorization.Scopes, []string{"calendar"}) {
		t.Fatalf("the authorization %+v, %v", authorization, err)
	}
	asked := map[string]any{}
	if err := json.Unmarshal([]byte(host.authorized[0]), &asked); err != nil || asked["account"] != "bo@mail.example" || asked["interactive"] != true ||
		asked["client_id"] != "synthetic.apps.example" {
		t.Fatalf("the host was asked %s", host.authorized[0])
	}
	for answer, want := range map[string]error{
		`{"error":"consent_required"}`:             sidecar.ErrConnectConsentRequired,
		`{"error":"account_missing"}`:              sidecar.ErrConnectAccountMissing,
		`{"error":"declined"}`:                     sidecar.ErrConnectDeclined,
		`{"access_token":""}`:                      sidecar.ErrConnectDeclined,
		`{"access_token":"x","refresh_token":"y"}`: sidecar.ErrConnectDeclined,
		`not json`: sidecar.ErrConnectDeclined,
		`{"access_token":"x","expires_in_seconds":-1}`: sidecar.ErrConnectDeclined,
	} {
		host.authorize = answer
		if _, err := authorizer.Authorize(context.Background(), request); !errors.Is(err, want) {
			t.Errorf("%s answered %v, want %v", answer, err, want)
		}
	}
}

// revokeAccess() through the host: Authorize asked with revoke and the account, never for a token; an account the phone does
// not hold is nothing to end, and any other answer leaves the grant standing for the person to end again.
func TestSidecarConnectionsRevokeAndroid(t *testing.T) {
	host := &testSidecarConnectHost{authorize: `{}`}
	var revoker sidecar.ConnectAccessRevoker = &sidecarConnectAuthorizer{host: host}
	request := &sidecar.ConnectRevokeAccessRequest{Service: "google", ClientId: "synthetic.apps.example", Account: "bo@mail.example", Scopes: []string{"calendar"}}
	if err := revoker.RevokeAccess(context.Background(), request); err != nil {
		t.Fatalf("the grant's end: %v", err)
	}
	asked := map[string]any{}
	if err := json.Unmarshal([]byte(host.authorized[0]), &asked); err != nil || asked["revoke"] != true || asked["account"] != "bo@mail.example" ||
		asked["client_id"] != "synthetic.apps.example" {
		t.Fatalf("the host was asked %s", host.authorized[0])
	}
	for answer, want := range map[string]error{
		`{"error":"account_missing"}`:  sidecar.ErrConnectAccountMissing,
		`{"error":"consent_required"}`: sidecar.ErrConnectDeclined,
		`{"access_token":"planted"}`:   sidecar.ErrConnectDeclined,
		`not json`:                     sidecar.ErrConnectDeclined,
	} {
		host.authorize = answer
		if err := revoker.RevokeAccess(context.Background(), request); !errors.Is(err, want) {
			t.Errorf("%s answered %v, want %v", answer, err, want)
		}
	}
}

// The redirect is the definition's App Link only where the app says its Auth Tab holds oauth.ur.io's verified App Link;
// absent or false, the private-use scheme.
func TestAndroidAppLinkOnlyWhenVerified(t *testing.T) {
	for _, c := range []struct {
		json   string
		scheme bool
	}{
		{json: `{"service":"google"}`, scheme: true},
		{json: `{"service":"google","app_link":false}`, scheme: true},
		{json: `{"service":"google","app_link":true}`, scheme: false},
	} {
		request := &sidecarConnectRequest{}
		if err := json.Unmarshal([]byte(c.json), request); err != nil {
			t.Fatal(err)
		}
		args := sidecarConnectNewArgs(request, []string{"calendar"})
		if args.AndroidScheme != c.scheme || args.Origin != sidecar.SidecarActConfirmed || args.Purpose != sidecar.ConnectPurposeNew ||
			args.ServiceId != "google" {
			t.Errorf("%s: %+v", c.json, args)
		}
	}
}

// Without a core or a daemon every act answers ErrSidecarComputeNotBuilt; on a daemon a sign-in with no browser seam sends
// nothing, and with a core but no
// browser seam a sign-in is refused before anything is read; an answer that does not read is refused, and one to no card
// that waits is not found.
func TestSidecarConnectionsActsRefuseFailClosed(t *testing.T) {
	none := (&Sidecar{}).Connections()
	for name, err := range map[string]error{
		"connect":    none.Connect(`{"service":"google"}`, nil),
		"add":        none.AddFeature("personal", "mail", nil),
		"here":       none.UseHere("personal", nil),
		"replace":    none.Replace("personal", nil),
		"dismiss":    none.DismissReplace("personal"),
		"disconnect": none.Disconnect("personal"),
	} {
		if !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Errorf("%s without a core or a daemon: %v", name, err)
		}
	}
	if _, err := none.ToReplace(); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Errorf("what to replace without a core or a daemon: %v", err)
	}
	daemon := newTestComputeDaemon(nil)
	remote := (&Sidecar{remote: daemon}).Connections()
	for name, err := range map[string]error{
		"connect": remote.Connect(`{"service":"google"}`, nil),
		"add":     remote.AddFeature("personal", "mail", nil),
		"here":    remote.UseHere("personal", nil),
		"replace": remote.Replace("personal", nil),
	} {
		if !errors.Is(err, errSidecarConnectNoHost) {
			t.Errorf("%s on a daemon without a browser seam: %v", name, err)
		}
	}
	if err := (&Sidecar{}).Connections().Answer("request", `{}`); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Errorf("answer without a core or a daemon: %v", err)
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Errorf("unexpected remote calls: %+v", calls)
	}

	local := newTestSidecarWorld(t).open(t)
	connections := local.Connections()
	for name, err := range map[string]error{
		"connect": connections.Connect(`{"service":"google"}`, nil),
		"add":     connections.AddFeature("personal", "mail", nil),
		"here":    connections.UseHere("personal", nil),
		"replace": connections.Replace("personal", nil),
	} {
		if !errors.Is(err, errSidecarConnectNoHost) {
			t.Errorf("%s without a browser seam: %v", name, err)
		}
	}
	local.SetConnectHost(&testSidecarConnectHost{})
	if err := connections.Connect(`{"service":"google","token":"planted"}`, nil); !errors.Is(err, errSidecarConnectRequest) {
		t.Errorf("a request with a field it does not take: %v", err)
	}
	if err := connections.Connect(`{"service":"google","features":["calendar"]}`, nil); !errors.Is(err, sidecar.ErrSidecarNoIdentity) &&
		!errors.Is(err, sidecar.ErrComputeComponentUnavailable) && !errors.Is(err, sidecar.ErrConnectRefused) {
		t.Errorf("an unenrolled Sidecar's connect: %v", err)
	}
	if err := connections.Answer("request", `{"answer":"connected","label":"personal","token":"planted"}`); !errors.Is(err, errSidecarConnectRequest) {
		t.Errorf("an answer with a field it does not take: %v", err)
	}
	if err := connections.Answer("", `{"answer":"declined"}`); !errors.Is(err, errSidecarConnectRequest) {
		t.Errorf("an answer to no request: %v", err)
	}
	if err := connections.Answer(sidecar.NewId().String(), `{"answer":"declined"}`); !errors.Is(err, sidecar.ErrConnectionRequestNotFound) &&
		!errors.Is(err, sidecar.ErrComputeComponentUnavailable) {
		t.Errorf("an answer to a card that does not wait: %v", err)
	}
	local.SetConnectHost(nil)
	if connections.host() != nil {
		t.Error("a nil host left the seam set")
	}
}

// The hand-off to the core has landed, and the acts read the host the app set; a closed Sidecar refuses every act as
// closed, its host set or not.
func TestSidecarConnectionsActsEndAtClose(t *testing.T) {
	if sidecarConnectHostAdapter == nil {
		t.Fatal("CONN-M13-10's hand-off of the connect host is not set")
	}
	world := newTestSidecarWorld(t)
	local := world.open(t)
	connections := local.Connections()
	host := &testSidecarConnectHost{}
	local.SetConnectHost(host)
	if connections.host() != host {
		t.Fatal("the acts do not read the host the app set")
	}
	world.close(t, local)
	for name, err := range map[string]error{
		"connect":    connections.Connect(`{"service":"google"}`, nil),
		"add":        connections.AddFeature("personal", "mail", nil),
		"here":       connections.UseHere("personal", nil),
		"replace":    connections.Replace("personal", nil),
		"dismiss":    connections.DismissReplace("personal"),
		"disconnect": connections.Disconnect("personal"),
		"answer":     connections.Answer("request", `{}`),
	} {
		if !errors.Is(err, sidecar.ErrSidecarClosed) {
			t.Errorf("%s on a closed Sidecar: %v", name, err)
		}
	}
	if _, err := connections.LeavePlan(); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("what leaving ends on a closed Sidecar: %v", err)
	}
	if _, err := connections.Leave(`{"connections":[]}`, false); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("a leave on a closed Sidecar: %v", err)
	}
	if _, err := connections.ToReplace(); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("what to replace on a closed Sidecar: %v", err)
	}
}

// Hears a change of the person's plans.
type testSidecarPlansChanged struct {
	changed int
}

func (self *testSidecarPlansChanged) PlansChanged() { self.changed += 1 }

func (self *testSidecarPlansChanged) PlanLimit(eventJson string) {}

// The person's own Leave in an app on a desktop's daemon: the screen reads what would end, and the Leave sends exactly what
// it showed as the person's confirmed act; the plans' screen hears of it. A login that was not ended comes back with what
// came of each, a refusal that did nothing is an error by its code, and a plan that does not read sends nothing.
func TestSidecarConnectionsLeaveSendsWhatItShowed(t *testing.T) {
	connection, login, link := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	plan := &sidecar.ConnectionLeavePlan{
		Connections: []*sidecar.ConnectionDisconnectPlan{{RepoId: connection, Label: "personal", Links: []*sidecar.CalendarLinkView{{RepoId: link}}}},
		Plans:       []*sidecar.PlanEndPlan{{PlanId: sidecar.PlanIdChatGpt, RepoId: login, How: sidecar.PlanEndRevoked}},
		Links:       []*sidecar.CalendarLinkToReplace{},
	}
	ended := &sidecar.ConnectionLeaving{Plans: []*sidecar.PlanEnded{{PlanId: sidecar.PlanIdChatGpt, RepoId: login, Revoked: true, Deleted: true}}}
	partly := &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: sidecar.DaemonConnectionCodeNotRevoked},
		Left: &sidecar.ConnectionLeaving{Plans: []*sidecar.PlanEnded{{PlanId: sidecar.PlanIdChatGpt, RepoId: login}}}}
	changed := &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: sidecar.DaemonConnectionCodeChanged}}
	daemon := newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodConnectionsLeavePlan: {plan},
		sidecar.DaemonMethodConnectionsLeave:     {changed, partly, ended},
	})
	owner := &Sidecar{remote: daemon}
	heard := &testSidecarPlansChanged{}
	t.Cleanup(owner.Plans().close)
	owner.Plans().AddListener(heard)
	connections := owner.Connections()

	shown, err := connections.LeavePlan()
	if err != nil || !strings.Contains(shown, login.String()) || !strings.Contains(shown, connection.String()) {
		t.Fatalf("what leaving ends: %s, %v", shown, err)
	}
	for _, unread := range []string{"", "[]", "{}", `{"plans":[]}`} {
		if _, err := connections.Leave(unread, false); !errors.Is(err, errSidecarConnectRequest) {
			t.Errorf("a leave of %q: %v", unread, err)
		}
	}
	if calls := daemon.taken(sidecar.DaemonMethodConnectionsLeave); len(calls) != 0 {
		t.Fatalf("a plan that does not read was sent: %+v", calls)
	}
	var refused *sidecarConnectionsRefusalError
	if _, err := connections.Leave(shown, false); !errors.As(err, &refused) || refused.code != sidecar.DaemonConnectionCodeChanged || heard.changed != 0 {
		t.Fatalf("a leave of what changed since: %v, heard %d", err, heard.changed)
	}
	answer, err := connections.Leave(shown, false)
	reply := &sidecar.DaemonConnectionRefusalReply{}
	if err != nil || json.Unmarshal([]byte(answer), reply) != nil || reply.Refusal == nil || reply.Refusal.Code != sidecar.DaemonConnectionCodeNotRevoked ||
		reply.Left == nil || len(reply.Left.Plans) != 1 || reply.Left.Plans[0].Deleted {
		t.Fatalf("a login that was not ended: %s, %v", answer, err)
	}
	answer, err = connections.Leave(shown, true)
	left := &sidecar.ConnectionLeaving{}
	if err != nil || json.Unmarshal([]byte(answer), left) != nil || len(left.Plans) != 1 || !left.Plans[0].Deleted || heard.changed != 2 {
		t.Fatalf("the leave: %s, %v, heard %d", answer, err, heard.changed)
	}
	calls := daemon.taken(sidecar.DaemonMethodConnectionsLeave)
	if len(calls) != 3 {
		t.Fatalf("the leaves sent: %+v", calls)
	}
	for index, call := range calls {
		params := &sidecar.DaemonConnectionLeaveParams{}
		if err := json.Unmarshal(call.params, params); err != nil || !call.confirmed || params.Network != daemon.network() ||
			!slices.Equal(params.RepoIds, []sidecar.Id{connection, login}) || !slices.Equal(params.LinkRepoIds, []sidecar.Id{link}) || params.Anyway != (index == 2) {
			t.Errorf("leave %d sent %s confirmed %v: %v", index, call.params, call.confirmed, err)
		}
	}
}

// The person's answer to an agent's card in an app on a desktop's daemon goes there as their confirmed act; a card that no
// longer waits and an answer the core refuses are errors, and what does not read sends nothing.
func TestSidecarConnectionsAnswerThroughTheDaemon(t *testing.T) {
	refused := func(code string) *sidecar.DaemonConnectionRefusalReply {
		return &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: code}}
	}
	daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodConnectionsAnswer: {
		refused(sidecar.DaemonConnectionCodeNotFound), refused(sidecar.DaemonConnectionCodeInvalid),
		&sidecar.DaemonConnectionAnswered{RequestId: "card-1"},
	}})
	connections := (&Sidecar{remote: daemon}).Connections()
	const connected = `{"answer":"connected","label":"outlook"}`
	for _, unread := range []string{"", `{"answer":"connected","confirmed":true}`} {
		if err := connections.Answer("card-1", unread); !errors.Is(err, errSidecarConnectRequest) {
			t.Errorf("an answer of %q: %v", unread, err)
		}
	}
	if err := connections.Answer("", connected); !errors.Is(err, errSidecarConnectRequest) {
		t.Errorf("an answer to no card: %v", err)
	}
	if err := connections.Answer("card-1", connected); !errors.Is(err, sidecar.ErrConnectionRequestNotFound) {
		t.Errorf("a card that no longer waits: %v", err)
	}
	var refusal *sidecarConnectionsRefusalError
	if err := connections.Answer("card-1", connected); !errors.As(err, &refusal) || refusal.code != sidecar.DaemonConnectionCodeInvalid {
		t.Errorf("an answer the core refuses: %v", err)
	}
	if err := connections.Answer("card-1", connected); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken(sidecar.DaemonMethodConnectionsAnswer)
	if len(calls) != 3 {
		t.Fatalf("the answers sent: %+v", calls)
	}
	for index, call := range calls {
		params := &sidecar.DaemonConnectionAnswerParams{}
		if err := json.Unmarshal(call.params, params); err != nil || !call.confirmed || params.Network != daemon.network() || params.RequestId != "card-1" ||
			params.Answer != (sidecar.ConnectionRequestAnswer{Answer: sidecar.ConnectionRequestConnected, Label: "outlook"}) {
			t.Errorf("answer %d sent %s confirmed %v: %v", index, call.params, call.confirmed, err)
		}
	}
}
