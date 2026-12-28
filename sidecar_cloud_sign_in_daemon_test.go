//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// A sign-in to the person's own cloud through `ur daemon`, on a daemon's own socket:
// the page the app opens and only that, the session a pick belongs to, and each end
// by an id a page has words for. The daemon's own half is
// cloud_gcp_daemon_sign_in_test.go's in sidecar.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// cloud.sign_in and cloud.sign_in_end as a test's daemon serves them.
type testCloudSignInDaemon struct {
	stateLock sync.Mutex
	serve     func(ctx context.Context, call *sidecar.DaemonCall) (any, error)
	last      testCloudSignInCall
	picks     []<-chan struct{}
}

// The last call of cloud.sign_in.
type testCloudSignInCall struct {
	params    *sidecar.DaemonCloudSignInParams
	confirmed bool
	session   <-chan struct{}
}

func (self *testCloudSignInDaemon) set(serve func(ctx context.Context, call *sidecar.DaemonCall) (any, error)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.serve = serve
}

func (self *testCloudSignInDaemon) lastCall() testCloudSignInCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.last
}

func (self *testCloudSignInDaemon) pickSessions() []<-chan struct{} {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.picks)
}

func (self *testCloudSignInDaemon) methods() []*sidecar.DaemonMethod {
	return []*sidecar.DaemonMethod{
		{Name: sidecar.DaemonMethodCloudSignIn, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			params := &sidecar.DaemonCloudSignInParams{}
			if err := json.Unmarshal(call.Params, params); err != nil {
				return nil, err
			}
			self.stateLock.Lock()
			self.last = testCloudSignInCall{params: params, confirmed: call.Confirmed, session: call.SessionDone}
			serve := self.serve
			self.stateLock.Unlock()
			return serve(ctx, call)
		}},
		{Name: sidecar.DaemonMethodCloudSignInEnd, Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			params := &sidecar.DaemonCloudSignInEndParams{}
			if err := json.Unmarshal(call.Params, params); err != nil {
				return nil, err
			}
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.picks = append(self.picks, call.SessionDone)
			return &sidecar.CloudCredential{Cloud: sidecar.CloudGcp, Account: "sam-home"}, nil
		}},
	}
}

const testCloudPageUrl = "https://accounts.sdktest.example/o/oauth2?state=synthetic"

// What the app sends and reads is the daemon's.
func TestSidecarCloudSignInWireMatchesTheDaemon(t *testing.T) {
	connect.AssertEqual(t, sidecarControlMethodCloudSignIn, sidecar.DaemonMethodCloudSignIn)
	connect.AssertEqual(t, sidecarControlNotifyCloudSignInPage, sidecar.DaemonNotifyCloudSignInPage)
	connect.AssertEqual(t, SidecarCloudErrorReplaced, sidecar.CloudCodeReplaced)
	connect.AssertEqual(t, SidecarCloudErrorOtherMember, sidecar.CloudCodeOtherMember)
	strict := func(from any, into any) {
		t.Helper()
		data, err := json.Marshal(from)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Errorf("%s: %v", data, err)
		}
	}
	id := sidecar.NewId()
	params := &sidecar.DaemonCloudSignInParams{}
	strict(&sidecarControlCloudSignInParams{Network: "n", Cloud: "gcp", StackId: id, ExpectedMemberId: &id}, params)
	if params.Network != "n" || params.Cloud != "gcp" || params.StackId != id || params.ExpectedMemberId == nil || *params.ExpectedMemberId != id {
		t.Errorf("the params read %+v", params)
	}
	page := &sidecarControlCloudSignInPage{}
	strict(&sidecar.DaemonCloudSignInPage{Url: testCloudPageUrl}, page)
	connect.AssertEqual(t, page.Url, testCloudPageUrl)
	answer := &sidecarControlCloudSignedIn{}
	strict(&sidecar.DaemonCloudSignedIn{Account: "a", SignInId: id, ExpiresMs: 7, Projects: []*sidecar.CloudProject{{Id: "p"}}}, answer)
	if answer.Account != "a" || answer.SignInId != id || answer.ExpiresMs != 7 || len(answer.Projects) != 1 {
		t.Errorf("the answer reads %+v", answer)
	}
}

func TestSidecarCloudSignInOverADaemon(t *testing.T) {
	daemon := &testCloudSignInDaemon{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), daemon.methods())
	source := &sidecarCloudCoreSource{owner: owner, memberId: sidecar.NewId()}
	connect.AssertEqual(t, len(source.signInCloudIds()), 0)
	opener := &testPageOpener{}
	owner.SetPageOpener(opener)
	// the app takes the link of Amazon's console itself, and the daemon runs Google's sign-in
	connect.AssertEqual(t, source.signInCloudIds(), []string{SidecarCloudAmazon, SidecarCloudGoogle})

	signInId, enabled := sidecar.NewId(), false
	page := func(call *sidecar.DaemonCall) error {
		return call.Notify(sidecar.DaemonNotifyCloudSignInPage, &sidecar.DaemonCloudSignInPage{Url: testCloudPageUrl})
	}
	serve := func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		if err := page(call); err != nil {
			return nil, err
		}
		return &sidecar.DaemonCloudSignedIn{SignInId: signInId, ExpiresMs: 7, Projects: []*sidecar.CloudProject{
			{Id: "sam-home", Name: "Home"}, {Id: "sam-work", Name: "Work", BillingEnabled: &enabled},
		}}, nil
	}
	daemon.set(serve)
	var openAgain func() bool
	paged := func(open func() bool, opened bool) {
		openAgain = open
		connect.AssertEqual(t, opened, true)
	}
	// the wait's context ends with the wait, as the page's does
	signIn := func() *sidecarCloudSignIn {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		signIn, err := source.signIn(ctx, paged)
		if err != nil {
			t.Fatal(err)
		}
		return signIn
	}
	first := signIn()
	connect.AssertEqual(t, first.id, signInId.String())
	connect.AssertEqual(t, len(first.projects), 2)
	connect.AssertEqual(t, first.projects[1].BillingOff, true)
	connect.AssertEqual(t, openAgain(), true)
	connect.AssertEqual(t, opener.taken(), []string{testCloudPageUrl, testCloudPageUrl})
	asked := daemon.lastCall()
	connect.AssertEqual(t, asked.confirmed, true)
	connect.AssertEqual(t, *asked.params.ExpectedMemberId, source.memberId)
	connect.AssertEqual(t, asked.params.Cloud, sidecar.CloudGcp)

	// the pick goes over the session that signed in, which stood until then
	account, err := source.pickProject(t.Context(), first.id, "sam-home")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, account, "sam-home")
	if picks := daemon.pickSessions(); len(picks) != 1 || picks[0] != asked.session {
		t.Fatalf("%d picks, or one over another session", len(picks))
	}
	awaitEnd := func(session <-chan struct{}) {
		t.Helper()
		select {
		case <-session:
		case <-time.After(testSidecarTimeout):
			t.Fatal("the session of a sign-in that ended stands")
		}
	}
	awaitEnd(asked.session)

	// one that is left ends with its session, as the one before another does
	signIn()
	before := daemon.lastCall().session
	second := signIn()
	awaitEnd(before)
	source.leaveSignIn(second.id)
	awaitEnd(daemon.lastCall().session)

	// a machine that stands is named by its stack, and leaves nothing open
	stackId := sidecar.NewId()
	daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		return &sidecar.DaemonCloudSignedIn{Account: "sam-home"}, page(call)
	})
	if err := source.signInTo(t.Context(), stackId.String(), paged); err != nil {
		t.Fatal(err)
	}
	asked = daemon.lastCall()
	if asked.params.StackId != stackId || asked.params.Cloud != "" {
		t.Fatalf("a machine's sign-in asked %+v", asked.params)
	}
	awaitEnd(asked.session)
}

// Each way a sign-in ends has its own id, and what is no page of a cloud's is never opened.
func TestSidecarCloudSignInEndsOverADaemon(t *testing.T) {
	daemon := &testCloudSignInDaemon{}
	owner, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), daemon.methods())
	opener := &testPageOpener{}
	owner.SetPageOpener(opener)
	source := &sidecarCloudCoreSource{owner: owner, memberId: sidecar.NewId()}
	refused := func(name string, source *sidecarCloudCoreSource, want string) {
		t.Helper()
		_, err := source.signIn(t.Context(), func(open func() bool, opened bool) {})
		var refusal *sidecarCloudRefusal
		if !errors.As(err, &refusal) || refusal.id != want {
			t.Errorf("%s ended %v, want %s", name, err, want)
		}
	}
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{name: "declined", err: &sidecar.CloudError{Code: sidecar.CloudCodeSignIn, Reason: "declined"}, want: SidecarCloudErrorSignIn},
		{name: "replaced", err: &sidecar.CloudError{Code: sidecar.CloudCodeReplaced, Reason: "another"}, want: SidecarCloudErrorReplaced},
		{name: "another member's", err: &sidecar.CloudError{Code: sidecar.CloudCodeOtherMember, Reason: "another member"}, want: SidecarCloudErrorOtherMember},
		{name: "a refused call", err: sidecar.ErrDaemonCloudSignInPersonOnly, want: SidecarCloudErrorRefused},
	} {
		daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) { return nil, c.err })
		refused(c.name, source, c.want)
	}
	refused("nobody signed in", &sidecarCloudCoreSource{owner: owner}, SidecarCloudErrorOtherMember)
	older, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), nil)
	older.SetPageOpener(&testPageOpener{})
	refused("an older ur", &sidecarCloudCoreSource{owner: older, memberId: source.memberId}, SidecarErrorUnsupported)
	for _, address := range []string{"http://accounts.sdktest.example/", "https://sam@accounts.sdktest.example/", "file:///etc/hosts", ""} {
		daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			call.Notify(sidecar.DaemonNotifyCloudSignInPage, &sidecar.DaemonCloudSignInPage{Url: address})
			<-call.SessionDone
			return nil, errors.New("its caller left")
		})
		refused(address, source, SidecarCloudErrorRefused)
	}
	if opened := opener.taken(); len(opened) != 0 {
		t.Fatalf("opened %v", opened)
	}

	// Cancel ends the session the daemon's sign-in lives on
	left := make(chan struct{})
	daemon.set(func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
		call.Notify(sidecar.DaemonNotifyCloudSignInPage, &sidecar.DaemonCloudSignInPage{Url: testCloudPageUrl})
		<-call.SessionDone
		close(left)
		return nil, errors.New("its caller left")
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := source.signIn(ctx, func(open func() bool, opened bool) { cancel() })
	if err != errSidecarCloudLeft {
		t.Errorf("a sign-in that was left ended %v", err)
	}
	select {
	case <-left:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the daemon's sign-in outlived Cancel")
	}
	if !slices.Equal(opener.taken(), []string{testCloudPageUrl}) {
		t.Errorf("opened %v", opener.taken())
	}
}
