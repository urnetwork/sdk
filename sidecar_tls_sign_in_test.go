//go:build !ios_extension && !js && !ios && !android

package sdk

// The public names' sign-in controller (sidecar_tls_sign_in.go): it reads the network's names and keeps them for the
// network they were read for, sends the rules the person confirmed for a name that read lists to that network alone,
// answers each refusal with its code and the sdk's own message, re-files this device's own publish through SetSignIn and
// ends an Off cutover's charges at api, reads ur daemon's tls methods as daemon_tls.go names them, and ends with its
// Sidecar.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// One rules write the core took.
type testTlsSignInWrite struct {
	network string
	name    string
	routes  []sidecar.TlsSignInRoute
	invites []string
}

// One re-file the core took.
type testTlsSignInRefileCall struct {
	network     string
	name        string
	audience    string
	visitorPays string
	openRoutes  bool
}

// A core answering reads and writes with the test's functions, recording each call.
type testTlsSignInCore struct {
	stateLock    sync.Mutex
	readNetworks []string
	writes       []testTlsSignInWrite
	refiles      []testTlsSignInRefileCall
	ended        []string
	read         func(ctx context.Context, network string) (*sidecar.TlsSignInState, error)
	write        func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error)
	refile       func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error)
}

func (self *testTlsSignInCore) setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error) {
	call := testTlsSignInRefileCall{network: network, name: endpoint.Name, audience: audience, visitorPays: visitorPays, openRoutes: openRoutes}
	self.stateLock.Lock()
	self.refiles = append(self.refiles, call)
	refile := self.refile
	self.stateLock.Unlock()
	if refile == nil {
		return nil, errors.New("this core takes no re-file")
	}
	return refile(call)
}

func (self *testTlsSignInCore) chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.ended = append(self.ended, grantId)
	return nil
}

// The re-files taken so far, and the grants whose charges were recorded ended.
func (self *testTlsSignInCore) refilesTaken() ([]testTlsSignInRefileCall, []string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.refiles), slices.Clone(self.ended)
}

func (self *testTlsSignInCore) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	self.stateLock.Lock()
	self.readNetworks = append(self.readNetworks, network)
	read := self.read
	self.stateLock.Unlock()
	return read(ctx, network)
}

func (self *testTlsSignInCore) setRoutes(ctx context.Context, network string, name string, routes []sidecar.TlsSignInRoute) (*sidecar.TlsSignInRulesResult, error) {
	return self.take(ctx, testTlsSignInWrite{network: network, name: name, routes: routes})
}

func (self *testTlsSignInCore) setInvites(ctx context.Context, network string, name string, invites []string) (*sidecar.TlsSignInRulesResult, error) {
	return self.take(ctx, testTlsSignInWrite{network: network, name: name, invites: invites})
}

func (self *testTlsSignInCore) take(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
	self.stateLock.Lock()
	self.writes = append(self.writes, write)
	answer := self.write
	self.stateLock.Unlock()
	if answer == nil {
		return nil, errors.New("this core takes no write")
	}
	return answer(ctx, write)
}

// The writes taken so far.
func (self *testTlsSignInCore) taken() []testTlsSignInWrite {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.writes)
}

// The networks the reads named so far.
func (self *testTlsSignInCore) readsOf() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.readNetworks)
}

// A screen's listener, which reads the state each time it hears a change.
type testTlsSignInListener struct {
	signIn *SidecarTlsSignIn
	states chan string
}

func (self *testTlsSignInListener) OnTlsSignInChanged() {
	state, _ := self.signIn.State()
	self.states <- state
}

// A network the test moves, its revision moving with it.
type testTlsSignInNetwork struct {
	stateLock sync.Mutex
	networkId string
	revision  uint64
}

func newTestTlsSignInNetwork(networkId string) *testTlsSignInNetwork {
	return &testTlsSignInNetwork{networkId: networkId, revision: 1}
}

func (self *testTlsSignInNetwork) current() (string, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.networkId, self.revision
}

func (self *testTlsSignInNetwork) move(networkId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.networkId = networkId
	self.revision++
}

// A controller over core with no cadence, and a listener's states.
func testTlsSignIn(t *testing.T, core sidecarTlsSignInCore, network func() (string, uint64)) (*SidecarTlsSignIn, <-chan string) {
	t.Helper()
	settings := defaultSidecarTlsSignInSettings()
	settings.RefreshInterval = 0
	signIn := newSidecarTlsSignIn(t.Context(), nil, core, network, settings)
	t.Cleanup(signIn.close)
	listener := &testTlsSignInListener{signIn: signIn, states: make(chan string, 32)}
	sub := signIn.AddListener(listener)
	t.Cleanup(sub.Close)
	return signIn, listener.states
}

// Waits for a published state match takes.
func testAwaitTlsSignIn(t *testing.T, states <-chan string, match func(state *sidecarTlsSignInState) bool) *sidecarTlsSignInState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	for {
		select {
		case text := <-states:
			state := &sidecarTlsSignInState{}
			if err := json.Unmarshal([]byte(text), state); err != nil {
				t.Fatalf("the state is no JSON: %v", err)
			}
			if match(state) {
				return state
			}
		case <-ctx.Done():
			t.Fatal("the expected sign-in state was not published")
		}
	}
}

// Whether state lists exactly names, in order.
func testTlsSignInNames(state *sidecarTlsSignInState, names ...string) bool {
	listed := []string{}
	for _, endpoint := range state.Endpoints {
		listed = append(listed, endpoint.Name)
	}
	return slices.Equal(listed, names)
}

// An action's answer, which must be ok or carry code.
func testTlsSignInAnswerOf(t *testing.T, text string, err error, wantOk bool, wantCode string) *sidecarTlsSignInAnswer {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	answer := &sidecarTlsSignInAnswer{}
	if err := json.Unmarshal([]byte(text), answer); err != nil || answer.Ok != wantOk || answer.Code != wantCode {
		t.Fatalf("the action answered %s, want ok=%t code=%q (decode error %v)", text, wantOk, wantCode, err)
	}
	if !answer.Ok && answer.Message == "" {
		t.Fatalf("the refusal %s carries no message", text)
	}
	return answer
}

// An http endpoint the network's grant names, signing members in, its routes and invites as the read gives them.
func testTlsSignInEndpoint(host string, port int, published bool) *sidecar.TlsSignInEndpoint {
	return &sidecar.TlsSignInEndpoint{
		Name: "tls/" + strconv.Itoa(port) + "/" + host, Host: host, Port: port, Published: published,
		Granted: true, Agreed: true, Audience: sidecar.TlsPublishAudienceMembers, AppMode: sidecar.TlsPublishAppModeHttp,
		VisitorPays: sidecar.TlsPublishVisitorPaysOff,
		Routes:      []sidecar.TlsSignInRoute{{Prefix: "/", Mode: "required"}},
	}
}

// A read that always answers state.
func testTlsSignInRead(state *sidecar.TlsSignInState) func(context.Context, string) (*sidecar.TlsSignInState, error) {
	return func(context.Context, string) (*sidecar.TlsSignInState, error) {
		return state, nil
	}
}

// The read lists each name with its grant, the device's publish and its rules, absent route and invite lists as empty
// ones, and names the network the scope read.
func TestSidecarTlsSignInReadsTheNetworksNames(t *testing.T) {
	published := testTlsSignInEndpoint("app.example", 443, true)
	published.Url = "https://app.example"
	published.Invites = []string{"visitor@mail.example"}
	other := testTlsSignInEndpoint("docs.example", 8443, false)
	other.Routes = nil
	core := &testTlsSignInCore{read: testTlsSignInRead(&sidecar.TlsSignInState{
		MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{published, other},
	})}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	state := testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return 0 < len(state.Endpoints) })
	if !state.MayEditRules || state.Unavailable != nil || !testTlsSignInNames(state, published.Name, other.Name) {
		t.Fatalf("the state is %+v", state)
	}
	if read := state.Endpoints[0]; !read.Published || read.Url != published.Url || read.Audience != sidecar.TlsPublishAudienceMembers ||
		read.AppMode != sidecar.TlsPublishAppModeHttp || read.VisitorPays != sidecar.TlsPublishVisitorPaysOff ||
		!slices.Equal(read.Routes, published.Routes) || !slices.Equal(read.Invites, published.Invites) {
		t.Errorf("the published name reads %+v", read)
	}
	text, err := signIn.State()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"may_edit_rules":true`, `"routes":[]`, `"invites":[]`, `"name":"tls/8443/docs.example"`} {
		if !strings.Contains(text, want) {
			t.Errorf("the state %s lacks %s", text, want)
		}
	}
	if strings.Contains(text, "null") || strings.Contains(text, "unavailable") {
		t.Errorf("the state %s carries a null or an unavailable", text)
	}
	if reads := core.readsOf(); len(reads) == 0 || reads[0] != "network-a" {
		t.Errorf("the reads named %v", reads)
	}
}

// A read that fails, or answers what the wire does not promise, lists no names and says the names are unavailable.
func TestSidecarTlsSignInRefusesUnreadableNames(t *testing.T) {
	misnamed := testTlsSignInEndpoint("app.example", 443, true)
	misnamed.Name = "tls/443/other.example"
	for _, read := range []func(context.Context, string) (*sidecar.TlsSignInState, error){
		testTlsSignInRead(&sidecar.TlsSignInState{MayEditRules: true}),
		testTlsSignInRead(&sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{nil}}),
		testTlsSignInRead(&sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{misnamed}}),
		testTlsSignInRead(nil),
		func(context.Context, string) (*sidecar.TlsSignInState, error) {
			return nil, fmt.Errorf("%w: no verified config for 192.0.2.7", sidecar.ErrTlsPublishUnavailable)
		},
	} {
		_, states := testTlsSignIn(t, &testTlsSignInCore{read: read}, newTestTlsSignInNetwork("network-a").current)
		state := testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return state.Unavailable != nil })
		if state.MayEditRules || len(state.Endpoints) != 0 || state.Unavailable.Code != sidecarTlsSignInCodeUnavailable ||
			strings.Contains(state.Unavailable.Message, "192.0.2.7") {
			t.Errorf("an unreadable read published %+v, %+v", state, state.Unavailable)
		}
	}
}

// SetRoutes and SetInvites send the whole table or list the person confirmed, for the name, to the network it was read
// for; the answer is the save's, with grant_needed where the routes need open_routes; and the names are read again.
func TestSidecarTlsSignInSavesTheConfirmedRules(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	var saved atomic.Bool
	core := &testTlsSignInCore{
		read: func(context.Context, string) (*sidecar.TlsSignInState, error) {
			read := testTlsSignInEndpoint("app.example", 443, true)
			if saved.Load() {
				read.Routes = append(read.Routes, sidecar.TlsSignInRoute{Prefix: "/docs", Mode: "public"})
			}
			return &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{read}}, nil
		},
		write: func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
			if write.routes != nil {
				saved.Store(true)
				return &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesSaved, GrantNeeded: true}, nil
			}
			return &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesUnchanged}, nil
		},
	}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, endpoint.Name) })

	text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/","mode":"required"},{"prefix":"/docs","mode":"public"}]`)
	answer := testTlsSignInAnswerOf(t, text, err, true, "")
	if answer.Rules != sidecar.TlsSignInRulesSaved || !answer.GrantNeeded {
		t.Errorf("the routes answered %s", text)
	}
	state := testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool {
		return len(state.Endpoints) == 1 && len(state.Endpoints[0].Routes) == 2
	})
	if route := state.Endpoints[0].Routes[1]; route.Prefix != "/docs" || route.Mode != "public" {
		t.Errorf("the read after the save lists %+v", route)
	}

	text, err = signIn.SetInvites(endpoint.Name, `["visitor@mail.example"]`)
	answer = testTlsSignInAnswerOf(t, text, err, true, "")
	if answer.Rules != sidecar.TlsSignInRulesUnchanged || answer.GrantNeeded || strings.Contains(text, "grant_needed") {
		t.Errorf("the invites answered %s", text)
	}
	text, err = signIn.SetInvites(endpoint.Name, `[]`)
	testTlsSignInAnswerOf(t, text, err, true, "")

	writes := core.taken()
	if len(writes) != 3 {
		t.Fatalf("the core took %d writes", len(writes))
	}
	wantRoutes := []sidecar.TlsSignInRoute{{Prefix: "/", Mode: "required"}, {Prefix: "/docs", Mode: "public"}}
	if write := writes[0]; write.network != "network-a" || write.name != endpoint.Name || !slices.Equal(write.routes, wantRoutes) || write.invites != nil {
		t.Errorf("the routes write was %+v", write)
	}
	if write := writes[1]; write.network != "network-a" || write.name != endpoint.Name || !slices.Equal(write.invites, []string{"visitor@mail.example"}) || write.routes != nil {
		t.Errorf("the invites write was %+v", write)
	}
	if write := writes[2]; write.invites == nil || len(write.invites) != 0 {
		t.Errorf("clearing the invites sent %+v", write)
	}
}

// What the core refuses reaches the screen as its code with the sdk's message, never the error's text: a device that is
// no config writer, rules the tls block refuses, no verified config, any other failure, and an answer that does not
// parse.
func TestSidecarTlsSignInRefusesWhatTheCoreRefuses(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	answers := []struct {
		result *sidecar.TlsSignInRulesResult
		err    error
		code   string
	}{
		{result: &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesNotConfigWriter}, code: sidecarTlsSignInCodeNotConfigWriter},
		{result: &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesNotConfigWriter, RoleRefused: true}, code: sidecarTlsSignInCodeRole},
		{err: fmt.Errorf("%w: /secret-path is no prefix", sidecar.ErrTlsSignInRulesInvalid), code: sidecarTlsSignInCodeInvalid},
		{err: fmt.Errorf("%w: no verified config", sidecar.ErrTlsPublishUnavailable), code: sidecarTlsSignInCodeUnavailable},
		{err: sidecar.ErrTlsSignInWrongNetwork, code: sidecarTlsSignInCodeWrongNetwork},
		{err: errors.New("dial 192.0.2.7: refused"), code: sidecarTlsSignInCodeUnavailable},
		{err: errSidecarRemoteClosed, code: sidecarTlsSignInCodeClosed},
		{code: sidecarTlsSignInCodeUnavailable},
		{result: &sidecar.TlsSignInRulesResult{Rules: "approved"}, code: sidecarTlsSignInCodeUnavailable},
	}
	var next atomic.Int32
	core := &testTlsSignInCore{
		read: testTlsSignInRead(&sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{endpoint}}),
		write: func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
			answer := answers[next.Add(1)-1]
			return answer.result, answer.err
		},
	}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, endpoint.Name) })
	for _, want := range answers {
		text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/secret-path","mode":"public"}]`)
		testTlsSignInAnswerOf(t, text, err, false, want.code)
		if strings.Contains(text, "secret-path") || strings.Contains(text, "192.0.2.7") {
			t.Errorf("the refusal %s carries the error's text", text)
		}
	}
}

// An action needs a read of the current network's names that lists its name: before any read stood it answers stale,
// a name the read does not list answers unknown_name, and arguments that do not parse answer request, each sending
// nothing.
func TestSidecarTlsSignInAdmitsOnlyANameTheReadLists(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	var readable atomic.Bool
	core := &testTlsSignInCore{
		read: func(context.Context, string) (*sidecar.TlsSignInState, error) {
			if !readable.Load() {
				return nil, errors.New("no state yet")
			}
			return &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{endpoint}}, nil
		},
		write: func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
			return &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesSaved}, nil
		},
	}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return state.Unavailable != nil })
	text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/","mode":"required"}]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeStale)
	text, err = signIn.SetInvites(endpoint.Name, `["visitor@mail.example"]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeStale)

	readable.Store(true)
	signIn.Refresh()
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, endpoint.Name) })
	text, err = signIn.SetRoutes("tls/443/elsewhere.example", `[{"prefix":"/","mode":"required"}]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeUnknownName)
	text, err = signIn.SetRoutes("", `[{"prefix":"/","mode":"required"}]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeRequest)
	for _, routes := range []string{
		`null`, `{"prefix":"/","mode":"required"}`, `[{"prefix":"/","mode":"required","open":true}]`,
		`[{"prefix":"/","mode":"required"}] []`, `[`, ``,
	} {
		text, err = signIn.SetRoutes(endpoint.Name, routes)
		testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeRequest)
	}
	for _, invites := range []string{`null`, `"visitor@mail.example"`, `[1]`} {
		text, err = signIn.SetInvites(endpoint.Name, invites)
		testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeRequest)
	}
	if writes := core.taken(); len(writes) != 0 {
		t.Errorf("a refused action reached the core: %+v", writes)
	}
}

// A change of network clears the former network's names before anything reads them: the state answers none at once, an
// action on a former name answers stale and then unknown_name once the new network's names are read, and nothing is
// sent.
func TestSidecarTlsSignInClearsAFormerNetwork(t *testing.T) {
	former := testTlsSignInEndpoint("former.example", 443, true)
	current := testTlsSignInEndpoint("current.example", 443, true)
	network := newTestTlsSignInNetwork("network-a")
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	core := &testTlsSignInCore{read: func(ctx context.Context, networkId string) (*sidecar.TlsSignInState, error) {
		if networkId == "network-a" {
			return &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{former}}, nil
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{current}}, nil
	}}
	signIn, states := testTlsSignIn(t, core, network.current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, former.Name) })

	network.move("network-b")
	if text, err := signIn.State(); err != nil || text != sidecarTlsSignInEmptyStateJson {
		t.Fatalf("the moved network answered %q, %v", text, err)
	}
	text, err := signIn.SetRoutes(former.Name, `[{"prefix":"/","mode":"public"}]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeStale)
	unblock()
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, current.Name) })
	text, err = signIn.SetRoutes(former.Name, `[{"prefix":"/","mode":"public"}]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeUnknownName)
	if writes := core.taken(); len(writes) != 0 {
		t.Errorf("a former network's name reached the core: %+v", writes)
	}
	if reads := core.readsOf(); !slices.Contains(reads, "network-b") {
		t.Errorf("the new network was never read: %v", reads)
	}
}

// A write whose network moved while it ran answers wrong_network, the write having named the network it was admitted
// for.
func TestSidecarTlsSignInAnswersWrongNetworkAfterAMove(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	network := newTestTlsSignInNetwork("network-a")
	core := &testTlsSignInCore{
		read: testTlsSignInRead(&sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{endpoint}}),
		write: func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
			network.move("network-b")
			return &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesSaved}, nil
		},
	}
	signIn, states := testTlsSignIn(t, core, network.current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, endpoint.Name) })
	text, err := signIn.SetInvites(endpoint.Name, `["visitor@mail.example"]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeWrongNetwork)
	if writes := core.taken(); len(writes) != 1 || writes[0].network != "network-a" {
		t.Errorf("the write named %+v", writes)
	}
}

// A write the core refuses because its network moved before the save, the core's ErrTlsSignInWrongNetwork, answers
// wrong_network saying nothing was saved, the write having named the network it was admitted for.
func TestSidecarTlsSignInAnswersWrongNetworkBeforeTheSave(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	network := newTestTlsSignInNetwork("network-a")
	core := &testTlsSignInCore{
		read: testTlsSignInRead(&sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{endpoint}}),
		write: func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
			// the core enrolled elsewhere before its save, which it refuses
			network.move("network-b")
			return nil, sidecar.ErrTlsSignInWrongNetwork
		},
	}
	signIn, states := testTlsSignIn(t, core, network.current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, endpoint.Name) })
	text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/","mode":"public"}]`)
	if answer := testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeWrongNetwork); !strings.Contains(answer.Message, "nothing was saved") {
		t.Errorf("the refusal %s does not say nothing was saved", text)
	}
	if writes := core.taken(); len(writes) != 1 || writes[0].network != "network-a" {
		t.Errorf("the write named %+v", writes)
	}
}

// The local backend's writes name the network the scope read, which the core saves in alone: a scope that read no
// network, or a network the core is not enrolled in, is refused with the core's ErrTlsSignInWrongNetwork, nothing saved.
func TestSidecarTlsSignInLocalWritesNameTheNetworkRead(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	core := &sidecarTlsSignInLocalCore{local: local.local}
	routes := []sidecar.TlsSignInRoute{{Prefix: "/", Mode: "required"}}
	// none read, one that is no id, and one this unenrolled core is not in
	for _, network := range []string{"", "network-a", sidecar.NewId().String()} {
		if _, err := core.setRoutes(t.Context(), network, "tls/443/app.example", routes); !errors.Is(err, sidecar.ErrTlsSignInWrongNetwork) {
			t.Errorf("routes in %q: %v", network, err)
		}
		if _, err := core.setInvites(t.Context(), network, "tls/443/app.example", []string{"visitor@mail.example"}); !errors.Is(err, sidecar.ErrTlsSignInWrongNetwork) {
			t.Errorf("invites in %q: %v", network, err)
		}
	}
}

// A read in flight across a write publishes nothing: the names read before the write stay until the read after it
// answers.
func TestSidecarTlsSignInDiscardsAReadThatCrossedAWrite(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	stateOf := func(prefix string) *sidecar.TlsSignInState {
		read := testTlsSignInEndpoint("app.example", 443, true)
		read.Routes = []sidecar.TlsSignInRoute{{Prefix: prefix, Mode: "required"}}
		return &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{read}}
	}
	secondReading, releaseSecond := make(chan struct{}), make(chan struct{})
	thirdReading, releaseThird := make(chan struct{}), make(chan struct{})
	unblockSecond := sync.OnceFunc(func() { close(releaseSecond) })
	unblockThird := sync.OnceFunc(func() { close(releaseThird) })
	defer unblockSecond()
	defer unblockThird()
	var reads atomic.Int32
	core := &testTlsSignInCore{
		read: func(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
			switch reads.Add(1) {
			case 1:
				return stateOf("/first"), nil
			case 2:
				// another device's change, read before the write below
				before := stateOf("/crossed")
				close(secondReading)
				<-releaseSecond
				return before, nil
			case 3:
				close(thirdReading)
				<-releaseThird
			}
			return stateOf("/after"), nil
		},
		write: func(ctx context.Context, write testTlsSignInWrite) (*sidecar.TlsSignInRulesResult, error) {
			return &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesSaved}, nil
		},
	}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return 0 < len(state.Endpoints) })
	first, err := signIn.State()
	if err != nil {
		t.Fatal(err)
	}

	signIn.Refresh()
	awaitTestSidecarCloseValue(t, secondReading)
	text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/after","mode":"required"}]`)
	testTlsSignInAnswerOf(t, text, err, true, "")
	unblockSecond()
	awaitTestSidecarCloseValue(t, thirdReading)
	if text, err := signIn.State(); err != nil || text != first {
		t.Fatalf("the read that crossed the write was published: %s, %v", text, err)
	}
	unblockThird()
	state := testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool {
		return len(state.Endpoints) == 1 && state.Endpoints[0].Routes[0].Prefix == "/after"
	})
	if !state.MayEditRules {
		t.Errorf("the read after the write is %+v", state)
	}
}

// A person saves the routes and turns the switch before the screen's names are read again: SetSignIn files the grant by
// the table that stands, not by the one the screen still shows, and with the names unreadable it files nothing.
func TestSidecarTlsSignInReFilesByTheRoutesJustSaved(t *testing.T) {
	stateOf := func(mode string) *sidecar.TlsSignInState {
		read := testTlsSignInEndpoint("app.example", 443, true)
		read.Routes = []sidecar.TlsSignInRoute{{Prefix: "/", Mode: mode}}
		return &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{read}}
	}
	var stands atomic.Pointer[sidecar.TlsSignInState]
	stands.Store(stateOf("required"))
	core := &testTlsSignInCore{
		read: func(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
			if state := stands.Load(); state != nil {
				return state, nil
			}
			return nil, sidecar.ErrTlsPublishUnavailable
		},
		refile: func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) {
			return &sidecarTlsSignInRefile{approvalId: "approval-1"}, nil
		},
	}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return len(state.Endpoints) == 1 })

	// nothing tells the screen of the new table
	stands.Store(stateOf("optional"))
	name := "tls/443/app.example"
	text, err := signIn.SetSignIn(name, sidecar.TlsPublishAudienceAccounts, sidecar.TlsPublishVisitorPaysRequired)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeApprovalPending)
	refiles, _ := core.refilesTaken()
	if len(refiles) != 1 || !refiles[0].openRoutes {
		t.Fatalf("the re-file by the routes just saved: %+v", refiles)
	}
	stands.Store(nil)
	text, err = signIn.SetSignIn(name, sidecar.TlsPublishAudienceAccounts, sidecar.TlsPublishVisitorPaysRequired)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeUnavailable)
	if refiles, _ = core.refilesTaken(); len(refiles) != 1 {
		t.Errorf("with the names unreadable SetSignIn re-filed %+v", refiles)
	}
}

// SetSignIn checks its words and answers not_publisher for a name another device publishes, re-filing nothing; on this
// device's own it re-files in the network the scope read, opening routes where the name's table opens one under an
// audience that signs visitors in: approval_pending with the approval id while the approval waits, then saved; and the
// core's refusals reach the screen as codes.
func TestSidecarTlsSignInReFilesThisDevicesPublish(t *testing.T) {
	published := testTlsSignInEndpoint("app.example", 443, true)
	published.Routes = []sidecar.TlsSignInRoute{{Prefix: "/", Mode: "required"}, {Prefix: "/maybe", Mode: "optional"}}
	elsewhere := testTlsSignInEndpoint("docs.example", 443, false)
	core := &testTlsSignInCore{read: testTlsSignInRead(&sidecar.TlsSignInState{
		MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{published, elsewhere},
	})}
	signIn, states := testTlsSignIn(t, core, newTestTlsSignInNetwork("network-a").current)
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return len(state.Endpoints) == 2 })
	for _, call := range []struct {
		name        string
		audience    string
		visitorsPay string
		code        string
	}{
		{name: elsewhere.Name, audience: sidecar.TlsPublishAudienceAccounts, visitorsPay: sidecar.TlsPublishVisitorPaysRequired, code: sidecarTlsSignInCodeNotPublisher},
		{name: "tls/443/none.example", audience: sidecar.TlsPublishAudienceMembers, visitorsPay: sidecar.TlsPublishVisitorPaysOff, code: sidecarTlsSignInCodeUnknownName},
		{name: published.Name, audience: "everyone", visitorsPay: sidecar.TlsPublishVisitorPaysOff, code: sidecarTlsSignInCodeRequest},
		{name: published.Name, audience: sidecar.TlsPublishAudienceMembers, visitorsPay: "sometimes", code: sidecarTlsSignInCodeRequest},
		{name: "", audience: sidecar.TlsPublishAudienceMembers, visitorsPay: sidecar.TlsPublishVisitorPaysOff, code: sidecarTlsSignInCodeRequest},
	} {
		text, err := signIn.SetSignIn(call.name, call.audience, call.visitorsPay)
		testTlsSignInAnswerOf(t, text, err, false, call.code)
	}
	if refiles, _ := core.refilesTaken(); len(refiles) != 0 {
		t.Fatalf("SetSignIn re-filed %+v", refiles)
	}

	approved := false
	core.stateLock.Lock()
	core.refile = func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) {
		if !approved {
			return &sidecarTlsSignInRefile{approvalId: "approval-1"}, nil
		}
		return &sidecarTlsSignInRefile{grantId: "ab12", serverNames: []string{"app.example"}, port: 443}, nil
	}
	core.stateLock.Unlock()
	text, err := signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceInvited, sidecar.TlsPublishVisitorPaysAsk)
	if answer := testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeApprovalPending); answer.ApprovalId != "approval-1" {
		t.Errorf("the pending answer %s", text)
	}
	approved = true
	text, err = signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceInvited, sidecar.TlsPublishVisitorPaysAsk)
	if answer := testTlsSignInAnswerOf(t, text, err, true, ""); answer.SignIn != sidecarTlsSignInSaved || answer.ChargesEnded {
		t.Errorf("the saved answer %s", text)
	}
	// public opens no routes, whatever the table says
	text, err = signIn.SetSignIn(published.Name, sidecar.TlsPublishAudiencePublic, sidecar.TlsPublishVisitorPaysOff)
	testTlsSignInAnswerOf(t, text, err, true, "")
	refiles, ended := core.refilesTaken()
	want := []testTlsSignInRefileCall{
		{network: "network-a", name: published.Name, audience: sidecar.TlsPublishAudienceInvited, visitorPays: sidecar.TlsPublishVisitorPaysAsk, openRoutes: true},
		{network: "network-a", name: published.Name, audience: sidecar.TlsPublishAudienceInvited, visitorPays: sidecar.TlsPublishVisitorPaysAsk, openRoutes: true},
		{network: "network-a", name: published.Name, audience: sidecar.TlsPublishAudiencePublic, visitorPays: sidecar.TlsPublishVisitorPaysOff},
	}
	if !slices.Equal(refiles, want) || len(ended) != 0 {
		t.Errorf("the re-files %+v, ended %v", refiles, ended)
	}

	for err, code := range map[error]string{
		fmt.Errorf("%w: a standing grant", sidecar.ErrTlsRefileRefused): sidecarTlsSignInCodeRefused,
		sidecar.ErrTlsPublishAbsent:                                     sidecarTlsSignInCodeNotPublisher,
		fmt.Errorf("%w: no state", sidecar.ErrTlsPublishUnavailable):    sidecarTlsSignInCodeUnavailable,
	} {
		core.stateLock.Lock()
		core.refile = func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) { return nil, err }
		core.stateLock.Unlock()
		text, callErr := signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
		if answer := testTlsSignInAnswerOf(t, text, callErr, false, code); strings.Contains(answer.Message, "standing") {
			t.Errorf("the refusal carries the error's text: %s", text)
		}
	}
	if writes := core.taken(); len(writes) != 0 {
		t.Errorf("SetSignIn wrote rules %+v", writes)
	}
}

// Turning visitors' paying off ends every visitor's charge at the endpoint at api, POST /oauth/endpoint-charges-end for
// each server name under the person's network sign-in that Connected apps holds, and records it ended in the core
// under the successor's grant, answering charges_ended; with no sign-in, one of another network, or api failing, it
// answers charges_pending and records nothing.
func TestSidecarTlsSignInOffEndsTheChargesAtApi(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	token := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(token)
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(`{"sites":[]}`), nil })
	var failing atomic.Bool
	posts := make(chan apiEndpointChargesEndArgs, 8)
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, credential string) ([]byte, error) {
		if requestUrl != api.apiUrl+apiEndpointChargesEndPath || credential != token {
			t.Error("the end used the wrong route or credential")
		}
		if failing.Load() {
			return nil, errors.New("api is away")
		}
		var args apiEndpointChargesEndArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		posts <- args
		return []byte(`{"grant_ids":[]}`), nil
	})
	apps, _ := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)

	published := testTlsSignInEndpoint("app.example", 443, true)
	published.VisitorPays = sidecar.TlsPublishVisitorPaysAsk
	core := &testTlsSignInCore{
		read: testTlsSignInRead(&sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{published}}),
		refile: func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) {
			return &sidecarTlsSignInRefile{grantId: "ab12", serverNames: []string{"app.example", "app.net.example"}, port: 443, chargesToEnd: true}, nil
		},
	}
	owner := &Sidecar{}
	network := newTestTlsSignInNetwork(credentialTestNetworkId)
	settings := defaultSidecarTlsSignInSettings()
	settings.RefreshInterval = 0
	signIn := newSidecarTlsSignIn(t.Context(), owner, core, network.current, settings)
	t.Cleanup(signIn.close)
	listener := &testTlsSignInListener{signIn: signIn, states: make(chan string, 32)}
	t.Cleanup(signIn.AddListener(listener).Close)
	testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool { return len(state.Endpoints) == 1 })

	// no sign-in under Connected apps
	text, err := signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeChargesPending)

	owner.stateLock.Lock()
	owner.connectedApps = apps
	owner.stateLock.Unlock()
	failing.Store(true)
	text, err = signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeChargesPending)
	if _, ended := core.refilesTaken(); len(ended) != 0 {
		t.Fatalf("recorded ended before api answered: %v", ended)
	}

	failing.Store(false)
	text, err = signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
	if answer := testTlsSignInAnswerOf(t, text, err, true, ""); answer.SignIn != sidecarTlsSignInSaved || !answer.ChargesEnded {
		t.Errorf("the off answer %s", text)
	}
	hosts := []string{}
	for range 2 {
		select {
		case args := <-posts:
			if args.Port != 443 {
				t.Errorf("the end named port %d", args.Port)
			}
			hosts = append(hosts, args.Host)
		case <-time.After(testSidecarTimeout):
			t.Fatal("api was not asked to end the charges")
		}
	}
	if slices.Sort(hosts); !slices.Equal(hosts, []string{"app.example", "app.net.example"}) {
		t.Errorf("the ends named %v", hosts)
	}
	if _, ended := core.refilesTaken(); !slices.Equal(ended, []string{"ab12"}) {
		t.Errorf("recorded ended %v", ended)
	}

	// a sign-in of another network ends nothing. The Sidecar's state event tells the controller of the change, since the
	// read that the last write asked for may have run before it
	network.move("00000000-0000-0000-0000-00000000b002")
	signIn.refreshScope(false)
	testAwaitTlsSignIn(t, listener.states, func(*sidecarTlsSignInState) bool {
		// a state sent before the move is the former network's
		text, _ := signIn.State()
		state := &sidecarTlsSignInState{}
		return json.Unmarshal([]byte(text), state) == nil && len(state.Endpoints) == 1 && strings.Contains(text, published.Name)
	})
	text, err = signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeChargesPending)
	select {
	case args := <-posts:
		t.Errorf("another network's sign-in ended %+v", args)
	default:
	}
}

// api's copy of the network's settings can still ask visitors to pay a moment after this device's change to off, and
// api then answers 409. SetSignIn asks again by itself and answers charges_ended once api has. Where api goes on asking
// past the wait, it answers charges_pending and records nothing, and an answer other than 409 is not asked again.
func TestSidecarTlsSignInOffWaitsForApisCopy(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(`{"sites":[]}`), nil })
	// how many of the next answers refuse, and with what status
	var refusals, refusalStatus, asked atomic.Int64
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		asked.Add(1)
		if 0 <= refusals.Add(-1) {
			return nil, &connect.HttpStatusError{StatusCode: int(refusalStatus.Load())}
		}
		return []byte(`{"grant_ids":[]}`), nil
	})
	apps, _ := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)

	published := testTlsSignInEndpoint("app.example", 443, true)
	published.VisitorPays = sidecar.TlsPublishVisitorPaysAsk
	core := &testTlsSignInCore{
		read: testTlsSignInRead(&sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{published}}),
		refile: func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) {
			return &sidecarTlsSignInRefile{grantId: "ab12", serverNames: []string{"app.example"}, port: 443, chargesToEnd: true}, nil
		},
	}
	owner := &Sidecar{connectedApps: apps}
	open := func(wait time.Duration) *SidecarTlsSignIn {
		settings := defaultSidecarTlsSignInSettings()
		settings.RefreshInterval = 0
		settings.ChargesEndWait = wait
		settings.ChargesEndInterval = time.Millisecond
		signIn := newSidecarTlsSignIn(t.Context(), owner, core, newTestTlsSignInNetwork(credentialTestNetworkId).current, settings)
		t.Cleanup(signIn.close)
		listener := &testTlsSignInListener{signIn: signIn, states: make(chan string, 32)}
		t.Cleanup(signIn.AddListener(listener).Close)
		testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool { return len(state.Endpoints) == 1 })
		return signIn
	}
	turnOff := func(signIn *SidecarTlsSignIn, refusalCount int64, status int64) (string, error) {
		asked.Store(0)
		refusals.Store(refusalCount)
		refusalStatus.Store(status)
		return signIn.SetSignIn(published.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
	}

	// api asks visitors for good
	text, err := turnOff(open(50*time.Millisecond), 1<<40, http.StatusConflict)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeChargesPending)
	if asked.Load() < 2 {
		t.Errorf("api was asked %d times, want it asked again", asked.Load())
	}
	// an answer that says nothing of the settings is not asked again
	patient := open(testSidecarTimeout)
	text, err = turnOff(patient, 1, http.StatusServiceUnavailable)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeChargesPending)
	if asked.Load() != 1 {
		t.Errorf("api was asked %d times after 503, want once", asked.Load())
	}
	if _, ended := core.refilesTaken(); len(ended) != 0 {
		t.Fatalf("recorded ended before api answered: %v", ended)
	}
	// its copy comes with the third call
	text, err = turnOff(patient, 2, http.StatusConflict)
	if answer := testTlsSignInAnswerOf(t, text, err, true, ""); !answer.ChargesEnded || asked.Load() != 3 {
		t.Errorf("the off answer after %d calls: %s", asked.Load(), text)
	}
	if _, ended := core.refilesTaken(); !slices.Equal(ended, []string{"ab12"}) {
		t.Errorf("recorded ended %v", ended)
	}
}

// Charges that api did not end while SetSignIn waited are ended in the background with the sign-in the change was made
// with, also once Connected apps let go of it, and the state says until then that they are pending. A name whose charges
// ended elsewhere, or whose visitors are asked to pay again, is left alone.
func TestSidecarTlsSignInOffEndsPendingChargesByItself(t *testing.T) {
	for _, each := range []struct {
		name string
		// what the core says of the name before api answers
		change func(endpoint *sidecar.TlsSignInEndpoint)
		ends   bool
	}{
		{name: "api answers later", change: func(endpoint *sidecar.TlsSignInEndpoint) {}, ends: true},
		{name: "ended elsewhere", change: func(endpoint *sidecar.TlsSignInEndpoint) { endpoint.ChargesPending = false }},
		{name: "asked to pay again", change: func(endpoint *sidecar.TlsSignInEndpoint) {
			endpoint.VisitorPays, endpoint.ChargesPending = sidecar.TlsPublishVisitorPaysAsk, false
		}},
	} {
		t.Run(each.name, func(t *testing.T) {
			ctx, api := newTestApi(t, http.NotFoundHandler())
			api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
			api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(`{"sites":[]}`), nil })
			var asked atomic.Int64
			var answers atomic.Bool
			api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
				answered := answers.Load()
				asked.Add(1)
				if !answered {
					return nil, &connect.HttpStatusError{StatusCode: http.StatusConflict}
				}
				return []byte(`{"grant_ids":[]}`), nil
			})
			apps, _ := testConnectedApps(t, ctx, credentialTestNetworkId)
			release := apps.holdApi(api)

			// the name as the core has it, which its calls change
			var stateLock sync.Mutex
			endpoint := *testTlsSignInEndpoint("app.example", 443, true)
			endpoint.VisitorPays = sidecar.TlsPublishVisitorPaysAsk
			change := func(change func(endpoint *sidecar.TlsSignInEndpoint)) {
				stateLock.Lock()
				defer stateLock.Unlock()
				change(&endpoint)
			}
			core := &testTlsSignInCore{
				read: func(context.Context, string) (*sidecar.TlsSignInState, error) {
					stateLock.Lock()
					defer stateLock.Unlock()
					read := endpoint
					return &sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{&read}}, nil
				},
				refile: func(call testTlsSignInRefileCall) (*sidecarTlsSignInRefile, error) {
					change(func(endpoint *sidecar.TlsSignInEndpoint) {
						endpoint.VisitorPays, endpoint.ChargesPending = sidecar.TlsPublishVisitorPaysOff, true
					})
					return &sidecarTlsSignInRefile{grantId: "ab12", serverNames: []string{"app.example"}, port: 443, chargesToEnd: true}, nil
				},
			}
			settings := defaultSidecarTlsSignInSettings()
			settings.RefreshInterval = 0
			settings.ChargesEndWait = 0
			// each background try waits for the test
			tries := make(chan time.Time)
			after := func(time.Duration) <-chan time.Time { return tries }
			signIn := newSidecarTlsSignInWith(t.Context(), &Sidecar{connectedApps: apps}, core, newTestTlsSignInNetwork(credentialTestNetworkId).current, settings, after)
			t.Cleanup(signIn.close)
			listener := &testTlsSignInListener{signIn: signIn, states: make(chan string, 32)}
			t.Cleanup(signIn.AddListener(listener).Close)
			testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool { return len(state.Endpoints) == 1 })

			text, err := signIn.SetSignIn(endpoint.Name, sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
			release()
			testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeChargesPending)
			testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool {
				return len(state.Endpoints) == 1 && state.Endpoints[0].ChargesPending
			})
			try := func() {
				t.Helper()
				select {
				case tries <- time.Time{}:
				case <-time.After(testSidecarTimeout):
					t.Fatal("nothing asks again")
				}
			}
			// refused once more, it goes on
			try()
			testAwaitTlsSignInCondition(t, func() bool { return asked.Load() == 2 })
			change(each.change)
			answers.Store(true)
			try()
			if each.ends {
				testAwaitTlsSignInCondition(t, func() bool {
					_, ended := core.refilesTaken()
					return slices.Equal(ended, []string{"ab12"})
				})
				change(func(endpoint *sidecar.TlsSignInEndpoint) { endpoint.ChargesPending = false })
				signIn.Refresh()
			}
			testAwaitTlsSignIn(t, listener.states, func(state *sidecarTlsSignInState) bool {
				return len(state.Endpoints) == 1 && !state.Endpoints[0].ChargesPending
			})
			testAwaitTlsSignInCondition(t, func() bool {
				signIn.stateLock.Lock()
				defer signIn.stateLock.Unlock()
				return len(signIn.chargesLeft) == 0
			})
			want := int64(2)
			if each.ends {
				want = 3
			}
			if _, ended := core.refilesTaken(); asked.Load() != want || !each.ends && len(ended) != 0 {
				t.Errorf("api was asked %d times, want %d, and %v recorded ended", asked.Load(), want, ended)
			}
		})
	}
}

// Waits until condition holds.
func testAwaitTlsSignInCondition(t *testing.T, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(testSidecarTimeout); !condition(); time.Sleep(time.Millisecond) {
		if deadline.Before(time.Now()) {
			t.Fatal("the condition did not come to hold")
		}
	}
}

// A listener with its own lifetime: it counts its changes and hears its retirement.
type testTlsSignInOwnedListener struct {
	changed  atomic.Int32
	detached atomic.Int32
}

func (self *testTlsSignInOwnedListener) OnTlsSignInChanged() {
	self.changed.Add(1)
}

func (self *testTlsSignInOwnedListener) TlsSignInListenerDetached() {
	self.detached.Add(1)
}

// The cadence reads while a screen holds a listener and stops after the last one closes; each subscription retires
// once, whether it closes itself or the controller closes, and a refused one retires at once.
func TestSidecarTlsSignInStopsCadenceAfterLastListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads atomic.Int32
		core := &testTlsSignInCore{read: func(context.Context, string) (*sidecar.TlsSignInState, error) {
			reads.Add(1)
			return &sidecar.TlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{}}, nil
		}}
		clock := newTestingForwardClock(time.Now())
		settings := defaultSidecarTlsSignInSettings()
		signIn := newSidecarTlsSignInWith(t.Context(), nil, core, newTestTlsSignInNetwork("network-a").current, settings, clock.After)
		defer signIn.close()
		synctest.Wait()
		if reads.Load() != 0 {
			t.Fatalf("the controller read %d times before anything asked", reads.Load())
		}
		listener := &testTlsSignInOwnedListener{}
		sub := signIn.AddListener(listener)
		synctest.Wait()
		clock.Advance(settings.RefreshInterval)
		synctest.Wait()
		before := reads.Load()
		if before != 2 {
			t.Fatalf("the listener's cadence ran %d reads, want 2", before)
		}
		sub.Close()
		sub.Close()
		if listener.detached.Load() != 1 {
			t.Errorf("the closed subscription retired %d times", listener.detached.Load())
		}
		signIn.AddListener(nil).Close()
		clock.Advance(settings.RefreshInterval)
		synctest.Wait()
		if reads.Load() != before {
			t.Fatal("the controller read after its last subscription closed")
		}

		held := &testTlsSignInOwnedListener{}
		signIn.AddListener(held)
		synctest.Wait()
		signIn.close()
		late := &testTlsSignInOwnedListener{}
		signIn.AddListener(late)
		if held.detached.Load() != 1 || late.detached.Load() != 1 || late.changed.Load() != 0 {
			t.Errorf("the close retired the held listener %d times and the late one %d times, which heard %d changes",
				held.detached.Load(), late.detached.Load(), late.changed.Load())
		}
	})
}

// The local Sidecar's controller reads the core, which has no verified config before an enrollment, and is one handle
// that its Sidecar's close ends: no names, every action closed, and a new listener retired at once.
func TestSidecarTlsSignInEndsWithItsSidecar(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	signIn := local.TlsSignIn()
	if signIn == nil || local.TlsSignIn() != signIn {
		t.Fatal("the Sidecar did not keep one controller")
	}
	states := make(chan string, 16)
	sub := signIn.AddListener(&testTlsSignInListener{signIn: signIn, states: states})
	defer sub.Close()
	state := testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return state.Unavailable != nil })
	if state.Unavailable.Code != sidecarTlsSignInCodeUnavailable || len(state.Endpoints) != 0 {
		t.Errorf("the unenrolled core answered %+v", state.Unavailable)
	}

	local.Close()
	if signIn.ctx.Err() == nil {
		t.Error("the Sidecar's close left the controller running")
	}
	if text, err := signIn.State(); err != nil || text != sidecarTlsSignInEmptyStateJson {
		t.Errorf("the closed controller answered %q, %v", text, err)
	}
	text, err := signIn.SetRoutes("tls/443/app.example", `[{"prefix":"/","mode":"required"}]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeClosed)
	text, err = signIn.SetSignIn("tls/443/app.example", sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishVisitorPaysOff)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeClosed)
	late := &testTlsSignInOwnedListener{}
	signIn.AddListener(late)
	if late.detached.Load() != 1 {
		t.Error("the closed controller admitted a new listener")
	}
	if local.TlsSignIn() != signIn {
		t.Error("the closed Sidecar made another controller")
	}
}

// One call the daemon took.
type testTlsSignInDaemonCall struct {
	method    string
	confirmed bool
	params    string
}

// A daemon answering the tls methods with replies or a refusal, recording each call.
type testTlsSignInDaemon struct {
	stateLock sync.Mutex
	calls     []testTlsSignInDaemonCall
	replies   map[string]any
	refusals  map[string]error
}

func (self *testTlsSignInDaemon) sidecarId() *Id {
	return nil
}

func (self *testTlsSignInDaemon) state() (string, string) {
	return "online", ""
}

func (self *testTlsSignInDaemon) generation() int64 {
	return 1
}

func (self *testTlsSignInDaemon) refresh(ctx context.Context) error {
	return nil
}

func (self *testTlsSignInDaemon) pair(ctx context.Context, childJwt string) (*sidecarControlPairReply, error) {
	return nil, errors.New("this daemon pairs nothing")
}

func (self *testTlsSignInDaemon) network() string {
	return "the paired network"
}

func (self *testTlsSignInDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, testTlsSignInDaemonCall{method: method, confirmed: confirmed, params: string(paramsJson)})
	if refusal := self.refusals[method]; refusal != nil {
		return refusal
	}
	reply, ok := self.replies[method]
	if !ok {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	replyJson, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(replyJson, result)
}

func (self *testTlsSignInDaemon) close() {
}

// The calls taken so far.
func (self *testTlsSignInDaemon) taken() []testTlsSignInDaemonCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.calls)
}

// Sets method's refusal.
func (self *testTlsSignInDaemon) refuse(method string, refusal error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refusals[method] = refusal
}

// On the remote backend the read is tls.sign_in_state, unconfirmed, and the writes the Confirm methods tls.set_routes and
// tls.set_invites sent confirmed, each naming the paired network; the daemon's refusals reach the screen as codes.
func TestSidecarTlsSignInReadsTheDaemonAndWritesConfirmed(t *testing.T) {
	endpoint := testTlsSignInEndpoint("app.example", 443, true)
	daemon := &testTlsSignInDaemon{
		replies: map[string]any{
			sidecarControlMethodTlsSignInState: &sidecar.TlsSignInState{MayEditRules: true, Endpoints: []*sidecar.TlsSignInEndpoint{endpoint}},
			sidecarControlMethodTlsSetRoutes:   &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesSaved, GrantNeeded: true},
			sidecarControlMethodTlsSetInvites:  &sidecar.TlsSignInRulesResult{Rules: sidecar.TlsSignInRulesNotConfigWriter},
		},
		refusals: map[string]error{},
	}
	remote := &Sidecar{ctx: t.Context(), remote: daemon}
	signIn := remote.TlsSignIn()
	defer signIn.close()
	states := make(chan string, 16)
	sub := signIn.AddListener(&testTlsSignInListener{signIn: signIn, states: states})
	defer sub.Close()
	testAwaitTlsSignIn(t, states, func(state *sidecarTlsSignInState) bool { return testTlsSignInNames(state, endpoint.Name) })

	text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/","mode":"optional"}]`)
	if answer := testTlsSignInAnswerOf(t, text, err, true, ""); answer.Rules != sidecar.TlsSignInRulesSaved || !answer.GrantNeeded {
		t.Errorf("the daemon's save answered %s", text)
	}
	text, err = signIn.SetInvites(endpoint.Name, `["visitor@mail.example"]`)
	testTlsSignInAnswerOf(t, text, err, false, sidecarTlsSignInCodeNotConfigWriter)

	calls := daemon.taken()
	byMethod := map[string]testTlsSignInDaemonCall{}
	for _, call := range calls {
		byMethod[call.method] = call
	}
	for method, want := range map[string]testTlsSignInDaemonCall{
		sidecarControlMethodTlsSignInState: {confirmed: false, params: `{"network":"the paired network"}`},
		sidecarControlMethodTlsSetRoutes: {confirmed: true,
			params: `{"network":"the paired network","name":"tls/443/app.example","routes":[{"prefix":"/","mode":"optional"}]}`},
		sidecarControlMethodTlsSetInvites: {confirmed: true,
			params: `{"network":"the paired network","name":"tls/443/app.example","invites":["visitor@mail.example"]}`},
	} {
		call, ok := byMethod[method]
		if !ok || call.confirmed != want.confirmed || call.params != want.params {
			t.Errorf("%s was sent as %+v, want %+v", method, call, want)
		}
	}

	for _, refusal := range []struct {
		err  error
		code string
	}{
		{err: &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}, code: sidecarTlsSignInCodeUnsupported},
		{err: &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: "unknown network"}, code: sidecarTlsSignInCodeWrongNetwork},
		{err: &sidecarControlError{Code: sidecarControlCodeInvalidParams, Message: "invalid params"}, code: sidecarTlsSignInCodeRequest},
		{err: &sidecarControlError{Code: sidecarControlCodeFailed, Message: sidecar.ErrTlsSignInRulesInvalid.Error() + ": /secret-path is no prefix"},
			code: sidecarTlsSignInCodeInvalid},
		{err: &sidecarControlError{Code: sidecarControlCodeFailed, Message: sidecar.ErrTlsPublishUnavailable.Error() + ": /secret-path"},
			code: sidecarTlsSignInCodeUnavailable},
		{err: &sidecarControlError{Code: sidecarControlCodeConfirmationRequired, Message: "confirmation required"}, code: sidecarTlsSignInCodeUnavailable},
		{err: errors.Join(errSidecarRemoteOffline, errors.New("dial /secret-path")), code: sidecarTlsSignInCodeUnavailable},
	} {
		daemon.refuse(sidecarControlMethodTlsSetRoutes, refusal.err)
		text, err := signIn.SetRoutes(endpoint.Name, `[{"prefix":"/","mode":"required"}]`)
		testTlsSignInAnswerOf(t, text, err, false, refusal.code)
		if strings.Contains(text, "secret-path") {
			t.Errorf("the refusal %s carries the daemon's text", text)
		}
	}
}

// The sdk's copies of the names, codes and params of daemon_tls.go and tls_names_sign_in.go, which build on the desktop
// legs alone, are the daemon's.
func TestSidecarTlsSignInRemoteMethodsMatchTheDaemon(t *testing.T) {
	root := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "daemon_tls.go"), filepath.Join("..", "sidecar", "tls_names_sign_in.go"),
		filepath.Join("..", "sidecar", "daemon_client.go"))
	for own, name := range map[string]string{
		sidecarControlMethodTlsSignInState:  "DaemonMethodTlsSignInState",
		sidecarControlMethodTlsSetRoutes:    "DaemonMethodTlsSetRoutes",
		sidecarControlMethodTlsSetInvites:   "DaemonMethodTlsSetInvites",
		sidecarControlMethodTlsSetSignIn:    "DaemonMethodTlsSetSignIn",
		sidecarControlMethodTlsChargesEnded: "DaemonMethodTlsChargesEnded",
	} {
		if !strings.Contains(root[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, root[name])
		}
	}
	if want := "= " + strconv.Itoa(sidecarControlCodeFailed); !strings.HasSuffix(root["DaemonRpcFailed"], want) {
		t.Errorf("DaemonRpcFailed is not %d: %s", sidecarControlCodeFailed, root["DaemonRpcFailed"])
	}
	for declaration, fields := range map[string][]string{
		"DaemonTlsSignInStateParams": {`json:"network,omitempty"`},
		"DaemonTlsSetRoutesParams":   {`json:"network,omitempty"`, `json:"name"`, `json:"routes"`},
		"DaemonTlsSetInvitesParams":  {`json:"network,omitempty"`, `json:"name"`, `json:"invites"`},
		"DaemonTlsSetSignInParams": {`json:"network,omitempty"`, `json:"name"`, `json:"audience"`, `json:"visitor_pays,omitempty"`,
			`json:"open_routes,omitempty"`},
		"DaemonTlsChargesEndedParams": {`json:"network,omitempty"`, `json:"name"`, `json:"grant_id"`},
		"DaemonTlsSetSignInReply": {`json:"approval_id,omitempty"`, `json:"publish,omitempty"`, `json:"port,omitempty"`,
			`json:"charges_to_end,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(root[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
		if count := strings.Count(root[declaration], "json:"); count != len(fields) {
			t.Errorf("%s has %d fields, the sdk sends %d", declaration, count, len(fields))
		}
	}
}
