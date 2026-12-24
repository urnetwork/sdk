//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

// A team is one network of several people: what a daemon of another member's, or one that names nobody, gives an app on
// the same computer, and what happens as the sign-in changes (sidecar_person.go).

package sdk

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The user_id and, in a team, the member_id a token names.
type testingSidecarMember struct {
	userId   *Id
	memberId *Id
}

// The id SidecarEnrollment.MemberId gives this person.
func (self testingSidecarMember) id() string {
	if self.memberId != nil {
		return self.memberId.String()
	}
	return self.userId.String()
}

func testingSidecarPersonToken(t *testing.T, networkId connect.Id, clientId *Id, member testingSidecarMember) string {
	t.Helper()
	claims := gojwt.MapClaims{
		"network_id": networkId.String(),
		"client_id":  clientId.String(),
		"user_id":    member.userId.String(),
	}
	if member.memberId != nil {
		claims["member_id"] = member.memberId.String()
	}
	token, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims).SignedString([]byte("synthetic-network-menu-key"))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// A hold signed in as member on a new client of its daemon's network, whose sidecar is owner's.
func newTestingSidecarTeam(t *testing.T, member testingSidecarMember, owner testingSidecarMember) *testingSidecarDaemon {
	t.Helper()
	api := testingSidecarDaemonApi(t)
	networkId, _ := credentialNetworkId(api.GetByJwt())
	api.SetByJwt(testingSidecarPersonToken(t, networkId, NewId(), member))
	test := newTestingSidecarDaemon(t, api, nil)
	test.daemon.memberId = owner.id()
	test.daemon.answer = testingEmptyEvents
	return test
}

func (self *testingSidecarDaemon) signIn(member testingSidecarMember) {
	self.api.SetByJwt(testingSidecarPersonToken(self.t, connect.Id(self.daemon.networkId), NewId(), member))
}

func (self *testRemoteDaemon) setMember(memberId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.memberId = memberId
}

func newTestingSidecarMember() testingSidecarMember {
	return testingSidecarMember{userId: NewId(), memberId: NewId()}
}

// Another member's daemon attaches nothing in any state, asks it for nothing but whose it is, tells nothing of it, and
// offers no action: a pairing would take that person's sidecar along.
func TestSidecarDaemonOfAnotherMember(t *testing.T) {
	owner := newTestingSidecarMember()
	for _, c := range []struct {
		name, state, reason string
		generation          int64
	}{
		{"online", "online", "", 3},
		{"offline", "offline", "", 3},
		{"its client is gone", "unenrolled", "expired", 3},
		{"its parent is gone", "unenrolled", "parent_lost", 3},
		{"revoked", "revoked", "signed", 3},
		{"locked", "locked", "", 3},
		{"starting over, its new device not enrolled yet", "unenrolled", "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarTeam(t, newTestingSidecarMember(), owner)
			defer test.close()
			test.host.install(nil)
			test.daemon.set(c.state, c.reason, c.generation)
			test.daemon.startsOver = c.generation == 0
			test.daemon.start()
			test.hold.start()
			snapshot := test.untilReason(SidecarDaemonReasonOtherSignIn, "")
			if snapshot.Background != "" || snapshot.Generation != 0 {
				t.Fatalf("something of the other member's: %+v", snapshot)
			}
			test.hold.Pair()
			test.hold.Restart()
			test.hold.SetBackground(true)
			if snapshot := test.hold.GetSnapshot(); snapshot.Busy != "" {
				t.Fatalf("an action nobody was offered runs: %+v", snapshot)
			}
			for _, method := range test.daemon.seenMethods() {
				if method != "status" && method != sidecar.DaemonMethodSidecarEnrollment {
					t.Fatalf("another member's daemon was asked for %s", method)
				}
			}
		})
	}
}

// The sign-in's own daemon attaches, whatever client it was paired under and whichever claim names the person: a
// personal network's owner keeps the user_id as member_id when it becomes a team in place.
func TestSidecarDaemonOfThisPerson(t *testing.T) {
	user := NewId()
	personal, founder, member := testingSidecarMember{userId: user}, testingSidecarMember{userId: user, memberId: user}, newTestingSidecarMember()
	for name, c := range map[string]struct{ signedIn, owner testingSidecarMember }{
		"a personal network": {personal, personal}, "became a team": {founder, personal}, "a sign-in of before the team": {personal, founder},
		"a member": {member, member},
	} {
		t.Run(name, func(t *testing.T) {
			test := newTestingSidecarTeam(t, c.signedIn, c.owner)
			defer test.close()
			test.daemon.set("online", "", 1)
			test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				if request.Method == sidecar.DaemonMethodSidecarEnrollment {
					return &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion, Enrolled: true, Generation: 1,
						ParentClientId: NewId().String(), MemberId: c.owner.id()}, nil, true
				}
				return testingEmptyEvents(request)
			}
			test.daemon.start()
			test.hold.start()
			test.untilState(SidecarDaemonStateReady)
			if test.hold.GetSidecar() == nil {
				t.Fatal("ready without a Sidecar")
			}
		})
	}
}

// A daemon that does not say whose its sidecar is, as an older ur does not, is nobody's: not attached and not paired.
func TestSidecarDaemonOfNobody(t *testing.T) {
	for _, state := range []string{"online", "unenrolled"} {
		t.Run(state, func(t *testing.T) {
			test := newTestingSidecarTeam(t, newTestingSidecarMember(), newTestingSidecarMember())
			defer test.close()
			test.hold.tuning.IdentityTimeout = 20 * time.Millisecond
			test.daemon.setMember("")
			test.daemon.set(state, "", 1)
			test.daemon.start()
			test.hold.start()
			test.untilReason(SidecarDaemonReasonFailed, SidecarDaemonActionRetry)
		})
	}
}

// Signed out and in as the same person, the daemon attaches again with no pairing.
func TestSidecarDaemonSamePersonSignsInAgain(t *testing.T) {
	member := newTestingSidecarMember()
	test := newTestingSidecarTeam(t, member, member)
	defer test.close()
	test.daemon.set("online", "", 1)
	test.daemon.start()
	test.hold.start()
	test.untilState(SidecarDaemonStateReady)
	owner := test.hold.GetSidecar()

	// a new client of the same person keeps the hold
	test.signIn(member)
	if test.hold.GetSidecar() != owner {
		t.Fatal("a new client of the same person ended the hold")
	}
	test.api.SetByJwt("")
	test.untilReason(SidecarDaemonReasonSignedOut, SidecarDaemonActionSignIn)
	test.signIn(member)
	test.untilState(SidecarDaemonStateReady)
	if test.hold.GetSidecar() == nil || len(test.daemon.paired()) != 0 {
		t.Fatal("the same person was not attached again")
	}
}

// Another member signs in while the first one's daemon is attached: the hold ends with the sign-in, not at a next look,
// and its Sidecar closes.
func TestSidecarDaemonEndsWithTheSignIn(t *testing.T) {
	first := newTestingSidecarMember()
	test := newTestingSidecarTeam(t, first, first)
	defer test.close()
	test.hold.tuning.LookTimeout = 4 * testSidecarTimeout
	test.daemon.set("online", "", 1)
	test.host.install(nil)
	test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecarControlMethodBackground {
			return map[string]any{"state": SidecarDaemonBackgroundOn}, nil, true
		}
		return testingEmptyEvents(request)
	}
	test.daemon.start()
	test.hold.start()
	if snapshot := test.untilState(SidecarDaemonStateReady); snapshot.Background != SidecarDaemonBackgroundOn {
		t.Fatalf("attached: %+v", snapshot)
	}
	owner := test.hold.GetSidecar()
	func() {
		// the daemon answers nothing meanwhile, so no look ends: the sign-in alone ends the hold
		test.daemon.stateLock.Lock()
		defer test.daemon.stateLock.Unlock()
		test.signIn(newTestingSidecarMember())
		if test.hold.GetSidecar() != nil {
			t.Fatal("the next person got the first one's Sidecar")
		}
		select {
		case <-owner.ctx.Done():
		case <-time.After(testSidecarTimeout):
			t.Fatal("the first one's Sidecar stayed open")
		}
	}()
	if snapshot := test.untilReason(SidecarDaemonReasonOtherSignIn, ""); snapshot.Background != "" {
		t.Fatalf("the first one's switch stayed: %+v", snapshot)
	}
	// and the first one again
	test.signIn(first)
	if snapshot := test.untilState(SidecarDaemonStateReady); snapshot.Generation != 2 {
		t.Fatalf("the first one again: %+v", snapshot)
	}
}

// With no loop running: the Sidecar goes only to the person it was attached for, and a look that ends after the sign-in
// changed leaves no hold behind.
func TestSidecarDaemonLookCrossesASignIn(t *testing.T) {
	first := newTestingSidecarMember()
	test := newTestingSidecarTeam(t, first, first)
	test.daemon.set("online", "", 1)
	test.daemon.start()
	defer test.hold.Close()
	look := test.hold.look()
	if look.attached == nil {
		t.Fatalf("the look: %+v", look)
	}
	test.hold.apply(look)
	if test.hold.GetSidecar() != look.attached.owner {
		t.Fatal("not handed out")
	}
	test.signIn(newTestingSidecarMember())
	if test.hold.GetSidecar() != nil {
		t.Fatal("handed to the next person")
	}
	if !test.hold.detachOther() || test.hold.detachOther() {
		t.Fatal("the hold did not end once")
	}

	// a look of the first one's, taken after the next one signed in
	test.signIn(first)
	look = test.hold.look()
	if look.attached == nil {
		t.Fatalf("the second look: %+v", look)
	}
	test.signIn(newTestingSidecarMember())
	test.hold.apply(look)
	if test.hold.attached != nil {
		t.Fatal("a look of before the sign-in left a hold")
	}
	select {
	case <-look.attached.owner.ctx.Done():
	case <-time.After(testSidecarTimeout):
		t.Fatal("its Sidecar stayed open")
	}
}

// OpenDesktopSidecar, and the network menu on it, take only this person's daemon, under any client, and a Sidecar they
// handed out ends with the sign-in.
func TestOpenDesktopSidecarOfThisPerson(t *testing.T) {
	member := newTestingSidecarMember()
	test := newTestingSidecarTeam(t, member, member)
	test.daemon.set("online", "", 1)
	test.daemon.start()
	open := func() *Sidecar {
		return test.api.openDesktopSidecar(t.Context(), nil, nil, sidecarRemoteOptions{dial: sidecarDaemonSocketDial(test.daemon.socketPath, testRemoteDaemonVersion)})
	}
	for name, memberId := range map[string]string{"another member's": NewId().String(), "nobody's": ""} {
		test.daemon.setMember(memberId)
		if owner := open(); owner != nil {
			owner.Close()
			t.Fatalf("%s daemon opened", name)
		}
	}
	test.daemon.setMember(member.id())
	test.signIn(member)
	owner := open()
	if owner == nil {
		t.Fatal("this person's daemon did not open")
	}
	defer owner.Close()
	test.signIn(member)
	select {
	case <-owner.ctx.Done():
		t.Fatal("a new client of the same person closed it")
	default:
	}
	test.signIn(newTestingSidecarMember())
	select {
	case <-owner.ctx.Done():
	case <-time.After(testSidecarTimeout):
		t.Fatal("it stayed open for the next person")
	}
}

// Whoever follows the sign-in hears of each change of the api's credential, since one place writes it.
func TestApiCredentialHasOneWriter(t *testing.T) {
	writes := []string{}
	assignment := regexp.MustCompile(`(?m)^\s*(?:self|api)\.byJwt = .*$`)
	// the other types of this package with a byJwt of their own are not in these files
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != "network_space_auth.go" && (!strings.HasPrefix(name, "api") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go")) {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range assignment.FindAllString(string(source), -1) {
			writes = append(writes, name+": "+strings.TrimSpace(line))
		}
	}
	if !slices.Equal(writes, []string{"api.go: self.byJwt = byJwt"}) {
		t.Fatalf("the api's credential is written outside setByJwtWithLock: %v", writes)
	}

	api := newApi(t.Context(), nil, "https://person.example")
	defer api.CloseAndWait(context.Background())
	changed := api.byJwtChanged()
	api.SetByJwt("")
	select {
	case <-changed:
		t.Fatal("no change was told as one")
	default:
	}
	api.SetByJwt("synthetic")
	select {
	case <-changed:
	default:
		t.Fatal("a sign-in was not told")
	}
}
