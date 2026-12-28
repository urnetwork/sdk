//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// A service connected through `ur daemon`, on a daemon's own socket: the page the
// app opens and only that, who the app says it is, and each end of a sign-in by an
// id a page has words for. The daemon's own half is oauth_daemon_connect_test.go's in
// sidecar.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// connections.connect as a test's daemon serves it.
type testConnectDaemon struct {
	stateLock sync.Mutex
	serve     func(ctx context.Context, call *sidecar.DaemonCall) (any, error)
	asked     []*sidecar.DaemonConnectionConnectParams
	confirmed []bool
}

func (self *testConnectDaemon) set(serve func(ctx context.Context, call *sidecar.DaemonCall) (any, error)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.serve, self.asked, self.confirmed = serve, nil, nil
}

func (self *testConnectDaemon) taken() ([]*sidecar.DaemonConnectionConnectParams, []bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.asked), slices.Clone(self.confirmed)
}

func (self *testConnectDaemon) method() *sidecar.DaemonMethod {
	return &sidecar.DaemonMethod{Name: sidecar.DaemonMethodConnectionsConnect, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		params := &sidecar.DaemonConnectionConnectParams{}
		if err := json.Unmarshal(call.Params, params); err != nil {
			return nil, err
		}
		self.stateLock.Lock()
		self.asked, self.confirmed = append(self.asked, params), append(self.confirmed, call.Confirmed)
		serve := self.serve
		self.stateLock.Unlock()
		return serve(ctx, call)
	}}
}

func testConnectPage(pageUrl string) *sidecar.DaemonConnectionBrowser {
	return &sidecar.DaemonConnectionBrowser{Url: pageUrl, RedirectUri: "http://127.0.0.1:1/cb/google", ExpiresAtMs: 1}
}

// The app's launcher: what it was given, and whether it could open it.
type testPageOpener struct {
	stateLock sync.Mutex
	opened    []string
	fails     bool
}

func (self *testPageOpener) OpenPage(pageUrl string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.opened = append(self.opened, pageUrl)
	return !self.fails
}

func (self *testPageOpener) taken() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.opened)
}

const testConnectPageUrl = "https://accounts.sdktest.example/auth?state=synthetic"

func TestSidecarConnectionsSignInOverADaemon(t *testing.T) {
	daemon := &testConnectDaemon{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), []*sidecar.DaemonMethod{daemon.method()})
	source := &sidecarConnectionsCoreSource{owner: owner, memberId: sidecar.NewId()}
	repoId := sidecar.NewId()
	pages, opens := 0, []bool{}
	var openAgain func() bool
	paged := func(open func() bool, opened bool) {
		pages += 1
		opens = append(opens, opened)
		openAgain = open
	}
	newAsk := func() *sidecarSignInAsk {
		return &sidecarSignInAsk{actId: SidecarConnectionActConnect, serviceId: "google", featureIds: []string{"calendar"}, paged: paged}
	}
	connectedReply := &sidecar.DaemonConnectionConnected{Connection: &sidecar.ConnectionView{RepoId: repoId}, FeaturesOff: []string{"gmail"}}

	// with nothing to open a page there is no sign-in, and none is asked of the daemon
	daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) { return connectedReply, nil })
	connect.AssertEqual(t, source.connects(), false)
	ended, err := source.signIn(t.Context(), newAsk())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, ended.refusalId, SidecarConnectionErrorNoBrowser)
	if asked, _ := daemon.taken(); len(asked) != 0 {
		t.Fatalf("the daemon was asked %v", asked)
	}

	opener := &testPageOpener{}
	owner.SetPageOpener(opener)
	connect.AssertEqual(t, source.connects(), true)

	// the page is opened while the daemon waits, and the same one again when the person asks
	daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		if err := call.Notify(sidecar.DaemonNotifyConnectionsConnectBrowser, testConnectPage(testConnectPageUrl)); err != nil {
			return nil, err
		}
		return connectedReply, nil
	})
	ended, err = source.signIn(t.Context(), newAsk())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, *ended, sidecarConnectionEnd{featuresOff: true})
	connect.AssertEqual(t, opens, []bool{true})
	connect.AssertEqual(t, openAgain(), true)
	connect.AssertEqual(t, opener.taken(), []string{testConnectPageUrl, testConnectPageUrl})
	asked, confirmed := daemon.taken()
	connect.AssertEqual(t, confirmed, []bool{true})
	connect.AssertEqual(t, len(asked), 1)
	connect.AssertEqual(t, *asked[0].ExpectedMemberId, source.memberId)
	connect.AssertEqual(t, asked[0].Purpose, sidecar.ConnectPurposeNew)
	connect.AssertEqual(t, asked[0].Service, "google")
	connect.AssertEqual(t, asked[0].Features, []string{"calendar"})
	connect.AssertEqual(t, asked[0].Network, sidecarBackendNetwork(owner.remote))

	// one made on another device, a feature added and a sign-in again name the connection, never its label
	for actId, purpose := range map[string]sidecar.ConnectPurpose{
		SidecarConnectionActUseHere:    sidecar.ConnectPurposeUseHere,
		SidecarConnectionActAddFeature: sidecar.ConnectPurposeAddFeature,
		SidecarConnectionActReconnect:  sidecar.ConnectPurposeReconnect,
		SidecarConnectionActReplace:    sidecar.ConnectPurposeReplace,
	} {
		ask := newAsk()
		ask.actId, ask.key, ask.serviceId = actId, repoId.String(), ""
		if ended, err := source.signIn(t.Context(), ask); err != nil || ended.oldEnded {
			t.Fatalf("%s: %+v, %v", actId, ended, err)
		}
		asked, _ := daemon.taken()
		last := asked[len(asked)-1]
		if last.Purpose != purpose || last.RepoId == nil || *last.RepoId != repoId || last.Label != "" || last.Service != "" {
			t.Fatalf("%s asked %+v", actId, last)
		}
	}

	// a launcher that opens nothing is told apart, and the sign-in still waits
	opener.fails, opens = true, nil
	if _, err := source.signIn(t.Context(), newAsk()); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, opens, []bool{false})
	opener.fails = false

	// an address that is no provider's page is never opened, and ends the sign-in
	given := len(opener.taken())
	for _, address := range []string{"http://accounts.sdktest.example/auth", "file:///etc/hosts", "https://", "https://sam@accounts.sdktest.example/", "javascript:alert(1)", ""} {
		left := make(chan struct{})
		daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			call.Notify(sidecar.DaemonNotifyConnectionsConnectBrowser, testConnectPage(address))
			<-call.SessionDone
			close(left)
			return nil, errors.New("its caller left")
		})
		ended, err := source.signIn(t.Context(), newAsk())
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, ended.refusalId, sidecar.DaemonConnectionCodeRefused)
		<-left
	}
	connect.AssertEqual(t, len(opener.taken()), given)

	// nobody signed in to this app is nobody to connect a service for
	daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) { return connectedReply, nil })
	ended, err = (&sidecarConnectionsCoreSource{owner: owner}).signIn(t.Context(), newAsk())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, ended.refusalId, SidecarErrorOtherMember)
	if asked, _ := daemon.taken(); len(asked) != 0 {
		t.Fatalf("the daemon was asked %v", asked)
	}
}

// A plan's page is opened by the same launcher, and the daemon takes the company's answer: the app has nothing to give.
func TestSidecarPersonalPlansSignInOverADaemon(t *testing.T) {
	var stateLock sync.Mutex
	var asked []*sidecar.DaemonPlanParams
	serve := func(call *sidecar.DaemonCall) error { return nil }
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), []*sidecar.DaemonMethod{{Name: sidecar.DaemonMethodPlanConnect, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		params := &sidecar.DaemonPlanParams{}
		if err := json.Unmarshal(call.Params, params); err != nil {
			return nil, err
		}
		stateLock.Lock()
		asked = append(asked, params)
		run := serve
		stateLock.Unlock()
		return struct{}{}, sidecar.PlanControlError(run(call))
	}}})
	set := func(next func(call *sidecar.DaemonCall) error) {
		stateLock.Lock()
		defer stateLock.Unlock()
		serve = next
	}
	source := &sidecarPersonalPlansCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, nil), login: owner.Plans(), memberId: sidecar.NewId()}
	var pages []*sidecarPersonalPlanPage
	signIn := func(plan string) error {
		pages = nil
		return source.signIn(t.Context(), plan, false, func(ctx context.Context, page *sidecarPersonalPlanPage) (bool, error) {
			pages = append(pages, page)
			return true, nil
		})
	}
	page := &sidecar.PlanPresentation{Id: sidecar.PlanIdChatGpt, Url: testConnectPageUrl, RedirectUri: "http://127.0.0.1:1/cb/chatgpt", ExpiresAtMs: 1}
	notify := func(call *sidecar.DaemonCall) error { return call.Notify(sidecar.DaemonNotifyPlanSignin, page) }

	// nothing here opens a page
	set(notify)
	connect.AssertEqual(t, source.login.canReturn(), false)
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(signIn(SidecarPersonalPlanChatGpt)), SidecarPersonalPlanErrorNoReturn)

	opener := &testPageOpener{}
	owner.SetPageOpener(opener)
	connect.AssertEqual(t, source.login.canReturn(), true)
	if err := signIn(SidecarPersonalPlanChatGpt); err != nil || len(pages) != 1 || pages[0].openAgain == nil {
		t.Fatalf("%d pages: %v", len(pages), err)
	}
	connect.AssertEqual(t, []bool{pages[0].openAgain(), pages[0].openAgain()}, []bool{true, true})
	connect.AssertEqual(t, opener.taken(), []string{testConnectPageUrl, testConnectPageUrl})
	last := asked[len(asked)-1]
	connect.AssertEqual(t, *last.ExpectedMemberId, source.memberId)
	connect.AssertEqual(t, last.Id, sidecar.PlanIdChatGpt)

	// no address but the company's page
	page.Url = "http://accounts.sdktest.example/auth"
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(signIn(SidecarPersonalPlanChatGpt)), SidecarPersonalPlanErrorRefused)
	connect.AssertEqual(t, len(pages), 0)

	for err, id := range map[error]string{
		sidecar.ErrConnectReplaced:    SidecarPersonalPlanErrorReplaced,
		sidecar.ErrSidecarOtherMember: SidecarPersonalPlanErrorOtherMember,
		sidecar.ErrPlanSigninExpired:  SidecarPersonalPlanErrorExpired,
		sidecar.ErrConnectDeclined:    SidecarPersonalPlanErrorClosed,
		sidecar.ErrPlanSigninRefused:  SidecarPersonalPlanErrorRefused,
		sidecar.ErrPlanNotRevoked:     SidecarPersonalPlanErrorNotEnded,
	} {
		set(func(call *sidecar.DaemonCall) error { return err })
		connect.AssertEqual(t, sidecarPersonalPlanErrorOf(signIn(SidecarPersonalPlanChatGpt)), id)
	}
}

func TestSidecarConnectionsSignInEndsOverADaemon(t *testing.T) {
	daemon := &testConnectDaemon{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), []*sidecar.DaemonMethod{daemon.method()})
	owner.SetPageOpener(&testPageOpener{})
	source := &sidecarConnectionsCoreSource{owner: owner, memberId: sidecar.NewId()}
	ask := &sidecarSignInAsk{actId: SidecarConnectionActConnect, serviceId: "google", featureIds: []string{"calendar"}, paged: func(open func() bool, opened bool) {}}

	refusalOf := func(code string) any {
		return &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: code}}
	}
	disclosure := &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: sidecar.ComputeDisclosureCodeRequired, Disclosure: "connect:google"}}
	for _, c := range []struct {
		name  string
		reply any
		err   error
		want  sidecarConnectionEnd
	}{
		{name: "declined", reply: refusalOf(sidecar.DaemonConnectionCodeDeclined), want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined}},
		{name: "expired", reply: refusalOf(sidecar.DaemonConnectionCodeExpired), want: sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeExpired}},
		{name: "replaced", reply: refusalOf(sidecar.DaemonConnectionCodeReplaced), want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorReplaced}},
		{name: "another member's", reply: refusalOf(sidecar.DaemonConnectionCodeOtherMember), want: sidecarConnectionEnd{refusalId: SidecarErrorOtherMember}},
		{name: "a disclosure", reply: disclosure, want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorDisclosure, disclosureId: "connect:google"}},
		{name: "an older ur's params", err: errors.New(`json: unknown field "expected_member_id"`), want: sidecarConnectionEnd{refusalId: SidecarErrorUnsupported}},
		{name: "a refused call", err: errors.New("a person confirms this"), want: sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeRefused}},
	} {
		daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) { return c.reply, c.err })
		ended, err := source.signIn(t.Context(), ask)
		if err != nil || *ended != c.want {
			t.Fatalf("%s ended %+v %v", c.name, ended, err)
		}
	}
	older, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), nil)
	older.SetPageOpener(&testPageOpener{})
	if ended, err := (&sidecarConnectionsCoreSource{owner: older, memberId: source.memberId}).signIn(t.Context(), ask); err != nil || ended.refusalId != SidecarErrorUnsupported {
		t.Fatalf("an older ur ended %+v %v", ended, err)
	}

	// Cancel ends the session the daemon's sign-in lives on
	paged, left := make(chan struct{}), make(chan struct{})
	daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		call.Notify(sidecar.DaemonNotifyConnectionsConnectBrowser, testConnectPage(testConnectPageUrl))
		<-call.SessionDone
		close(left)
		return nil, errors.New("its caller left")
	})
	ctx, cancel := context.WithCancel(t.Context())
	waiting := &sidecarSignInAsk{actId: ask.actId, serviceId: ask.serviceId, featureIds: ask.featureIds, paged: func(open func() bool, opened bool) { close(paged) }}
	ends := make(chan error, 1)
	go func() {
		_, err := source.signIn(ctx, waiting)
		ends <- err
	}()
	<-paged
	// the app's own calls go on while the person is in the browser
	if err := owner.remote.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-left:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the daemon's sign-in outlived Cancel")
	}
	if err := <-ends; err == nil || strings.Contains(err.Error(), testConnectPageUrl) {
		t.Fatalf("a sign-in that was left ended %v", err)
	}
}

// A replacement over the daemon says that the old sign-ins ended as soon as the page or the answer does, however it goes
// on: signed in, declined, failed or cut off. One that ur was asked for and nothing came back about isn't known.
func TestSidecarConnectionsReplaceOverADaemonTellsWhatEnded(t *testing.T) {
	daemon := &testConnectDaemon{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), []*sidecar.DaemonMethod{daemon.method()})
	owner.SetPageOpener(&testPageOpener{})
	source := &sidecarConnectionsCoreSource{owner: owner, memberId: sidecar.NewId()}
	repoId := sidecar.NewId()
	connected := &sidecar.DaemonConnectionConnected{Connection: &sidecar.ConnectionView{RepoId: repoId}}
	refusal := func(code string, oldEnded bool) any {
		return &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: code}, OldEnded: oldEnded}
	}
	const cut = "cut"
	for _, c := range []struct {
		name     string
		keepsOld bool
		// the page's word, "" for no page
		page  string
		reply any
		want  sidecarConnectionEnd
		known bool
	}{
		{name: "signed in again", page: "ended", reply: connected, want: sidecarConnectionEnd{oldEnded: true}, known: true},
		{name: "declined on the page", page: "ended", reply: refusal(sidecar.DaemonConnectionCodeDeclined, true),
			want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined, oldEnded: true}, known: true},
		{name: "cut off at the page", page: "ended", reply: cut, want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable, oldEnded: true}, known: true},
		{name: "failed before the page", reply: refusal(sidecar.DaemonConnectionCodeUnavailable, true),
			want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable, oldEnded: true}, known: true},
		{name: "one not ended", reply: refusal(sidecar.DaemonConnectionCodeNotRevoked, false), want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorNotRevoked}, known: true},
		{name: "cut off before the page", reply: cut},
		{name: "a service that keeps them", keepsOld: true, page: "kept", reply: connected, want: sidecarConnectionEnd{}, known: true},
		{name: "one cut off before its page", keepsOld: true, reply: cut, want: sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable}, known: true},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		daemon.set(func(callCtx context.Context, call *sidecar.DaemonCall) (any, error) {
			if c.page != "" {
				page := testConnectPage(testConnectPageUrl)
				page.OldEnded = c.page == "ended"
				if err := call.Notify(sidecar.DaemonNotifyConnectionsConnectBrowser, page); err != nil {
					return nil, err
				}
			}
			if c.reply == cut {
				if c.page == "" {
					cancel()
				}
				<-call.SessionDone
				return nil, errors.New("its caller left")
			}
			return c.reply, nil
		})
		ask := &sidecarSignInAsk{actId: SidecarConnectionActReplace, key: repoId.String(), keepsOld: c.keepsOld, paged: func(open func() bool, opened bool) {
			if c.reply == cut {
				cancel()
			}
		}}
		ended, err := source.signIn(ctx, ask)
		cancel()
		if c.known != (err == nil) || c.known && *ended != c.want {
			t.Fatalf("%s: %+v, %v", c.name, ended, err)
		}
	}
}
