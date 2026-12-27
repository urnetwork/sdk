//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A Team's provider and the server's part of a sign-in through it, over the Api's
// own calls. Its codes are good once.
type testTeamLoginServer struct {
	t         *testing.T
	stateLock sync.Mutex
	posts     []string
	// what each route answers next, in order; the last one stays
	answers map[string][]string
	err     error
	seen    []map[string]any
	byJwts  []string
}

func (self *testTeamLoginServer) post(_ context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	path := strings.TrimPrefix(requestUrl, "https://api.example")
	fields := map[string]any{}
	if err := json.Unmarshal(body, &fields); err != nil {
		self.t.Errorf("%s: %v", path, err)
	}
	self.posts, self.seen, self.byJwts = append(self.posts, path), append(self.seen, fields), append(self.byJwts, byJwt)
	if self.err != nil {
		return nil, self.err
	}
	answers := self.answers[path]
	if len(answers) == 0 {
		self.t.Errorf("%s was not expected", path)
		return []byte(`{}`), nil
	}
	if 1 < len(answers) {
		self.answers[path] = answers[1:]
	}
	return []byte(answers[0]), nil
}

func (self *testTeamLoginServer) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// The last post, and how many there were.
func (self *testTeamLoginServer) last() (fields map[string]any, byJwt string, count int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.seen[len(self.seen)-1], self.byJwts[len(self.byJwts)-1], len(self.posts)
}

type testTeamLoginView struct {
	*TeamLoginViewController
	app *sidecarTestApp[TeamLoginSnapshot]
}

func openTestTeamLogin(t *testing.T, ownerCtx context.Context, server *testTeamLoginServer) *testTeamLoginView {
	t.Helper()
	server.t = t
	api := &Api{ctx: ownerCtx, apiUrl: "https://api.example"}
	api.setHttpPostRaw(server.post)
	view := &testTeamLoginView{TeamLoginViewController: api.OpenTeamLoginViewController(OAuthPlatformLinux)}
	view.app = &sidecarTestApp[TeamLoginSnapshot]{t: t, since: view.GetSnapshotSince, versionOf: func(snapshot *TeamLoginSnapshot) int64 { return snapshot.Version }}
	view.AddListener(testTeamLoginListener(view.app.changed))
	view.Start()
	return view
}

type testTeamLoginListener func()

func (self testTeamLoginListener) TeamLoginChanged() {
	self()
}

func (self *testTeamLoginView) settled() *TeamLoginSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

// The return of the attempt that is open, with values beside its state.
func (self *testTeamLoginView) returnUrl(key string, value string) string {
	return "urnetwork://oauth/sso?" + url.Values{"state": {self.current().attempt.state}, key: {value}}.Encode()
}

const testTeamLoginFound = `{"authorization_url":"https://login.example/authorize?state=flow"}`

// A sign-in of the Team, looked up, opened once and redeemed once with what only
// this app has.
func TestTeamLoginSignsIn(t *testing.T) {
	jwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{
			"/auth/sso-discover": {testTeamLoginFound},
			"/auth/sso-sign-in":  {`{"by_jwt":"` + jwt + `","network_name":"Example Team"}`},
		}}
		view := openTestTeamLogin(t, ownerCtx, server)
		view.Open()
		view.Look("+15551234")
		if snapshot := view.settled(); snapshot.StateId != TeamLoginNone || len(server.posts) != 0 {
			t.Fatalf("a phone number: %+v after %v", snapshot, server.posts)
		}
		view.Look(" kim@team.example ")
		view.Look("kim@team.example")
		snapshot := view.settled()
		asked, byJwt, count := server.last()
		if snapshot.StateId != TeamLoginOffered || snapshot.Url != "" || count != 1 || byJwt != "" || asked["email"] != "kim@team.example" || asked["state"] != view.current().attempt.state {
			t.Fatalf("looked up: %+v after %v", snapshot, asked)
		}
		view.Open()
		snapshot = view.settled()
		if snapshot.StateId != TeamLoginBrowser || snapshot.OpenId != 1 || snapshot.Url != "https://login.example/authorize?state=flow" || len(server.posts) != 1 {
			t.Fatalf("opened: %+v", snapshot)
		}
		verifier := view.current().attempt.verifier()
		if strings.Contains(sidecarTestJson(t, asked), verifier) || strings.Contains(sidecarTestJson(t, snapshot), verifier) {
			t.Fatal("the verifier left the app before the code was redeemed")
		}

		// what is not this attempt's return changes nothing
		for _, stray := range []string{
			"urnetwork://oauth/sso?state=other&code=stolen", "urnetwork://oauth/x?state=" + view.current().attempt.state + "&code=x", "https://example.com/", "",
		} {
			view.Return(stray)
		}
		if snapshot = view.settled(); snapshot.StateId != TeamLoginBrowser || len(server.posts) != 1 {
			t.Fatalf("after stray returns: %+v", snapshot)
		}
		returnUrl := view.returnUrl("code", "one-time")
		view.Return(returnUrl)
		view.Return(returnUrl)
		snapshot = view.settled()
		redeemed, byJwt, count := server.last()
		if snapshot.StateId != TeamLoginDone || snapshot.NetworkName != "Example Team" || count != 2 || byJwt != "" || redeemed["code"] != "one-time" || redeemed["code_verifier"] != verifier || redeemed["link"] != nil {
			t.Fatalf("redeemed: %+v after %v", snapshot, redeemed)
		}
		if strings.Contains(sidecarTestJson(t, snapshot), jwt) || view.TakeByJwt() != jwt || view.TakeByJwt() != "" {
			t.Fatal("the credential was given in a snapshot, twice, or not at all")
		}
	})
}

// A person whose provider account belongs to nobody yet signs in to their own
// account once, and waits for an admin where the Team has to let them in.
func TestTeamLoginLinksThePersonsAccount(t *testing.T) {
	own := teamTestNetworkJwt(t, credentialTestOtherNetworkId, "")
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{
			"/auth/sso-discover": {testTeamLoginFound},
			"/auth/sso-sign-in":  {`{"network_name":"Example Team","link_required":true,"link_code":"link-code"}`, `{"network_name":"Example Team","linked":true,"pending":true}`},
		}}
		view := openTestTeamLogin(t, ownerCtx, server)
		view.Look("kim@team.example")
		sidecarViewSettle()
		view.Open()
		sidecarViewSettle()

		// the process ends while the browser is open, and a new one goes on
		encoded := view.Encode()
		view.Close()
		view = openTestTeamLogin(t, ownerCtx, server)
		view.Restore("not json")
		view.Restore(encoded)
		if snapshot := view.settled(); snapshot.StateId != TeamLoginBrowser || snapshot.OpenId != 0 || snapshot.Email != "kim@team.example" {
			t.Fatalf("restored: %+v", snapshot)
		}
		verifier := view.current().attempt.verifier()
		view.Return(view.returnUrl("code", "one-time"))
		if snapshot := view.settled(); snapshot.StateId != TeamLoginLink || snapshot.NetworkName != "Example Team" || view.TakeByJwt() != "" {
			t.Fatalf("to link: %+v", snapshot)
		}
		// and again while the person makes an account
		encoded = view.Encode()
		view.Close()
		view = openTestTeamLogin(t, ownerCtx, server)
		view.Restore(encoded)
		view.Link(own)
		snapshot := view.settled()
		linked, byJwt, _ := server.last()
		if snapshot.StateId != TeamLoginPending || snapshot.NetworkName != "Example Team" || byJwt != own ||
			linked["code"] != "link-code" || linked["code_verifier"] != verifier || linked["link"] != true {
			t.Fatalf("linked: %+v after %v", snapshot, linked)
		}
		if view.Encode() != "" {
			t.Fatal("a sign-in that is over was kept")
		}

		// let in meanwhile: the same button signs in, and asks for no account again
		server.set(func() { server.answers["/auth/sso-sign-in"] = []string{`{"by_jwt":"` + own + `"}`} })
		view.Open()
		if snapshot := view.settled(); snapshot.StateId != TeamLoginBrowser || snapshot.OpenId != 1 {
			t.Fatalf("tried again: %+v", snapshot)
		}
		view.Return(view.returnUrl("code", "second"))
		if snapshot := view.settled(); snapshot.StateId != TeamLoginDone {
			t.Fatalf("signed in: %+v", snapshot)
		}
	})
}

// The person's own sign-in belongs to the address it was given for: the account of
// a provider that comes back for another address, or after the person left, is
// linked to nobody unasked.
func TestTeamLoginOwnSignInEndsWithItsAddress(t *testing.T) {
	own := teamTestNetworkJwt(t, credentialTestOtherNetworkId, "")
	other := teamTestNetworkJwt(t, credentialTestNetworkId, "")
	const toLink = `{"network_name":"Example Team","link_required":true,"link_code":"link-code"}`
	const pending = `{"network_name":"Example Team","linked":true,"pending":true}`
	for name, each := range map[string]struct {
		// what the last answer to the first person's link is
		answer string
		// from there to the next offer
		next func(view *testTeamLoginView)
		// whether the first person's sign-in may still go with the next redeem
		keeps bool
	}{
		"another address after pending": {pending, func(view *testTeamLoginView) { view.Look("lee@team.example") }, false},
		"another address after a failure": {
			`{"error":{"code":"other_account","message":"x"}}`, func(view *testTeamLoginView) { view.Look("lee@team.example") }, false,
		},
		"another address and back": {pending, func(view *testTeamLoginView) {
			view.Look("lee@team.example")
			sidecarViewSettle()
			view.Look("kim@team.example")
		}, false},
		"no address and back": {pending, func(view *testTeamLoginView) {
			view.Look("")
			view.Look("kim@team.example")
		}, false},
		"cancelled":        {pending, func(view *testTeamLoginView) { view.Cancel() }, false},
		"the same address": {pending, func(view *testTeamLoginView) { view.Look("kim@team.example") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				server := &testTeamLoginServer{answers: map[string][]string{
					"/auth/sso-discover": {testTeamLoginFound}, "/auth/sso-sign-in": {toLink, each.answer, toLink},
				}}
				view := openTestTeamLogin(t, ownerCtx, server)
				view.Look("kim@team.example")
				sidecarViewSettle()
				view.Open()
				sidecarViewSettle()
				view.Return(view.returnUrl("code", "first"))
				sidecarViewSettle()
				view.Link(own)
				sidecarViewSettle()
				if _, byJwt, _ := server.last(); byJwt != own {
					t.Fatal("the first person's own sign-in did not go with their link")
				}

				each.next(view)
				sidecarViewSettle()
				view.Open()
				sidecarViewSettle()
				view.Return(view.returnUrl("code", "second"))
				snapshot := view.settled()
				redeemed, byJwt, _ := server.last()
				if redeemed["code"] != "second" {
					t.Fatalf("not redeemed: %+v after %v", snapshot, redeemed)
				}
				if each.keeps {
					if byJwt != own || redeemed["link"] != true {
						t.Fatalf("the same address asked for the account again: %v", redeemed)
					}
					return
				}
				if byJwt != "" || redeemed["link"] != nil || snapshot.StateId != TeamLoginLink {
					t.Fatalf("somebody's sign-in went with another's: %+v after %v", snapshot, redeemed)
				}
				view.Link(other)
				sidecarViewSettle()
				if _, byJwt, _ := server.last(); byJwt != other {
					t.Fatal("the link did not go with the person who was asked")
				}
			})
		})
	}
}

// A sign-in that nobody asked for is not kept for a later link.
func TestTeamLoginTakesNoSignInUnasked(t *testing.T) {
	own := teamTestNetworkJwt(t, credentialTestOtherNetworkId, "")
	jwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{
			"/auth/sso-discover": {testTeamLoginFound},
			"/auth/sso-sign-in": {
				`{"network_name":"Example Team","link_required":true,"link_code":"link-code"}`, `{"error":{"code":"own_sign_in","message":"x"}}`,
				`{"by_jwt":"` + jwt + `","network_name":"Example Team"}`,
			},
		}}
		view := openTestTeamLogin(t, ownerCtx, server)
		view.Link(own)
		view.Look("kim@team.example")
		sidecarViewSettle()
		view.Link(own)
		view.Open()
		sidecarViewSettle()
		view.Link(own)
		view.Return(view.returnUrl("code", "first"))
		snapshot := view.settled()
		if redeemed, byJwt, _ := server.last(); snapshot.StateId != TeamLoginLink || byJwt != "" || redeemed["link"] != nil {
			t.Fatalf("linked unasked: %+v after %v", snapshot, redeemed)
		}

		// asked for, and no sign-in any more: the person gives another
		view.Link(own)
		if snapshot = view.settled(); snapshot.StateId != TeamLoginFailed || snapshot.ErrorId != TeamLoginErrorOwnSignIn {
			t.Fatalf("an ended sign-in: %+v", snapshot)
		}
		view.Link(own)
		view.Open()
		sidecarViewSettle()
		view.Return(view.returnUrl("code", "second"))
		snapshot = view.settled()
		if _, byJwt, _ := server.last(); snapshot.StateId != TeamLoginDone || byJwt != own {
			t.Fatalf("given again: %+v", snapshot)
		}
		kept := make(chan bool, 1)
		view.do(func() { kept <- view.own != nil })
		if <-kept {
			t.Fatal("the person's own sign-in was kept once the Team's was done")
		}
	})
}

// Every refusal has its id, and the way to try again that fits it.
func TestTeamLoginTellsWhy(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/sso-discover": {`{}`}}}
		view := openTestTeamLogin(t, ownerCtx, server)
		view.Look("kim@home.example")
		if snapshot := view.settled(); snapshot.StateId != TeamLoginNone || snapshot.ErrorId != "" {
			t.Fatalf("an address of no Team: %+v", snapshot)
		}
		server.set(func() { server.err = &connect.HttpStatusError{StatusCode: http.StatusTooManyRequests} })
		view.Look("kim@team.example")
		if snapshot := view.settled(); snapshot.StateId != TeamLoginNone || snapshot.ErrorId != TeamLoginErrorBusy {
			t.Fatalf("too many: %+v", snapshot)
		}
		server.set(func() {
			server.err = nil
			server.answers["/auth/sso-discover"] = []string{`{"error":{"code":"provider_unavailable","message":"x"}}`, testTeamLoginFound}
		})
		view.Look("kim@team.example")
		if snapshot := view.settled(); snapshot.StateId != TeamLoginFailed || snapshot.ErrorId != TeamLoginErrorProviderUnavailable {
			t.Fatalf("a provider that doesn't answer: %+v", snapshot)
		}
		for i, serverError := range []string{
			TeamLoginErrorCancelled, TeamLoginErrorProviderUnavailable, TeamLoginErrorNotVerified, TeamLoginErrorExpired, "a later server's",
		} {
			view.Open()
			if snapshot := view.settled(); snapshot.StateId != TeamLoginBrowser || snapshot.OpenId != int64(i+1) {
				t.Fatalf("before %s: %+v", serverError, snapshot)
			}
			want := serverError
			if serverError == "a later server's" {
				want = TeamLoginErrorFailed
			}
			view.Return(view.returnUrl("error", serverError))
			if snapshot := view.settled(); snapshot.StateId != TeamLoginFailed || snapshot.ErrorId != want {
				t.Fatalf("%s: %+v", serverError, snapshot)
			}
		}

		// the return came, and the network did not: the same code goes again
		view.Open()
		sidecarViewSettle()
		server.set(func() { server.err = context.DeadlineExceeded })
		view.Return(view.returnUrl("code", "kept"))
		if snapshot := view.settled(); snapshot.StateId != TeamLoginFailed || snapshot.ErrorId != TeamLoginErrorUnreachable {
			t.Fatalf("not reached: %+v", snapshot)
		}
		server.set(func() {
			server.err = nil
			server.answers["/auth/sso-sign-in"] = []string{`{"error":{"code":"other_address","message":"x"}}`}
		})
		view.Open()
		snapshot := view.settled()
		if redeemed, _, _ := server.last(); snapshot.ErrorId != TeamLoginErrorOtherAddress || redeemed["code"] != "kept" {
			t.Fatalf("sent again: %+v after %v", snapshot, redeemed)
		}

		// a page that is not https is never opened
		server.set(func() { server.answers["/auth/sso-discover"] = []string{`{"authorization_url":"file:///x"}`} })
		view.Open()
		if snapshot := view.settled(); snapshot.StateId != TeamLoginFailed || snapshot.ErrorId != TeamLoginErrorFailed || snapshot.Url != "" {
			t.Fatalf("another scheme: %+v", snapshot)
		}
	})
}

// A return after the person left, or too late, signs nobody in; and a page that
// lay open for long is looked up anew.
func TestTeamLoginEndsWhatWasLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/sso-discover": {testTeamLoginFound}}}
		view := openTestTeamLogin(t, ownerCtx, server)
		view.Look("kim@team.example")
		sidecarViewSettle()
		time.Sleep(5 * time.Minute)
		old := view.current().attempt
		view.Open()
		if snapshot := view.settled(); snapshot.StateId != TeamLoginBrowser || view.current().attempt == old {
			t.Fatalf("an old page was opened: %+v", snapshot)
		}
		returnUrl := view.returnUrl("code", "left")
		view.Cancel()
		view.Return(returnUrl)
		if snapshot := view.settled(); snapshot.StateId != TeamLoginOffered {
			t.Fatalf("after the person left: %+v", snapshot)
		}
		view.Open()
		sidecarViewSettle()
		returnUrl = view.returnUrl("code", "late")
		time.Sleep(11 * time.Minute)
		view.Return(returnUrl)
		if snapshot := view.settled(); snapshot.StateId != TeamLoginFailed || snapshot.ErrorId != TeamLoginErrorExpired {
			t.Fatalf("a late return: %+v", snapshot)
		}
		if posts := server.posts; !reflect.DeepEqual(posts, []string{"/auth/sso-discover", "/auth/sso-discover", "/auth/sso-discover"}) {
			t.Fatalf("sent %v", posts)
		}
	})
}

// The attempt's verifier is one of PKCE, and its challenge the S256 of it.
func TestTeamSignInAttemptChallenge(t *testing.T) {
	attempt, err := newTeamSignInAttempt(OAuthPlatformAndroid, defaultTeamSignInAttemptSettings(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	// RFC 7636, appendix B
	attempt.nonce = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	if attempt.challenge() != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("the challenge is %q", attempt.challenge())
	}
	if digest, err := base64.RawURLEncoding.DecodeString(attempt.challenge()); err != nil || len(digest) != 32 {
		t.Fatalf("%d bytes, %v", len(digest), err)
	}
	if !IsTeamSignInReturnUrl("ur://oauth/sso?state=a&code=b") || !IsTeamSignInReturnUrl("urnetwork://oauth/sso?error=expired") || IsTeamSignInReturnUrl("ur://oauth/x?state=a") {
		t.Fatal("a return was taken for another's")
	}
}
