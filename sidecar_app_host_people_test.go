//go:build !ios_extension && !js && !ios && !android

package sdk

// Several people of one network on one phone, over the sdk's own Sidecar, real state directories, the app's key store and
// a stand-in api: each signs in, is enrolled, and finds the state they left and nobody else's.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// One sign-in: its own device client and its own credentials.
type testAppSignIn struct {
	Device
	clientId *Id
	space    *NetworkSpace
	api      *Api
}

func (self *testAppSignIn) GetNetworkSpace() *NetworkSpace { return self.space }
func (self *testAppSignIn) GetClientId() *Id               { return self.clientId }
func (self *testAppSignIn) GetApi() *Api                   { return self.api }

// The server ended none of these.
func (self *testAppSignIn) GetAuthLogoutCause() string { return "" }
func (self *testAppSignIn) AddAuthLogoutListener(listener AuthLogoutListener) Sub {
	return newSub(func() {})
}

type testAppPhone struct {
	*sidecarAppPhone
	t      *testing.T
	world  *testSidecarWorld
	host   *SidecarAppHost
	shell  *testAppShell
	signer *testAppSigner
	apiUrl string

	stateLock sync.Mutex
	owners    []*Sidecar
	// the members whose clients api bound to each sidecar
	bound map[sidecar.Id][]string
	// how many children api minted
	mintCount int
}

// Counts what a Sidecar asks of the person.
type testAppSigner struct {
	asks atomic.Int64
}

func (self *testAppSigner) GetAttestation() string {
	self.asks.Add(1)
	return ""
}

func (self *testAppSigner) SignWithPresence(messageBase64 string) string {
	self.asks.Add(1)
	return ""
}

func newTestAppPhone(t *testing.T) *testAppPhone {
	t.Helper()
	world := newTestSidecarWorld(t)
	self := &testAppPhone{
		sidecarAppPhone: newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: world.stateDir, HostClass: SidecarHostClassAndroid}, world.keyStore, nil),
		t:               t, world: world, shell: &testAppShell{open: true}, signer: &testAppSigner{}, bound: map[sidecar.Id][]string{},
	}
	server := httptest.NewServer(http.HandlerFunc(self.serve))
	t.Cleanup(server.Close)
	self.apiUrl = server.URL
	self.host = newSidecarAppHost(DefaultSidecarAppHostSettings(), self)
	t.Cleanup(self.close)
	self.host.setShell(self.shell)
	self.host.SetUserUnlocked(true)
	self.host.SetForeground(true)
	return self
}

func (self *testAppPhone) close() {
	self.host.Close()
	self.stateLock.Lock()
	owners := slices.Clone(self.owners)
	self.stateLock.Unlock()
	for _, owner := range owners {
		self.world.close(self.t, owner)
	}
}

// Mints each device client a child of the same person, and binds what a child asks for.
func (self *testAppPhone) serve(w http.ResponseWriter, r *http.Request) {
	claims, _ := unverifiedCredentialClaims(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	reply := map[string]any{}
	switch r.URL.Path {
	case "/network/auth-client":
		self.stateLock.Lock()
		self.mintCount += 1
		self.stateLock.Unlock()
		child := maps.Clone(claims)
		child["client_id"], child["strict_exp"] = sidecar.NewId().String(), true
		reply = map[string]any{"by_client_jwt": credentialTestJwt(self.t, child), "client_id": child["client_id"], "admin_refused": true, "strict_exp": true}
	case "/sidecar/bind":
		var args struct {
			Binding []byte `json:"binding"`
		}
		json.NewDecoder(r.Body).Decode(&args)
		binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			break
		}
		memberId, _ := credentialMemberId(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		self.stateLock.Lock()
		self.bound[binding.SidecarId] = append(self.bound[binding.SidecarId], memberId.String())
		self.stateLock.Unlock()
		reply["generation"] = binding.Generation
	default:
		w.WriteHeader(http.StatusNotFound)
	}
	json.NewEncoder(w).Encode(reply)
}

func (self *testAppPhone) mints() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.mintCount
}

func (self *testAppPhone) open(account *sidecarAppAccount, instance string, kindId string) (sidecarAppRole, error) {
	settings := self.sidecarSettings(instance, kindId)
	// the core's part alone, with no component's listener
	settings.Components = NewStringList()
	owner, err := newTestSidecarLocal(context.Background(), self.world.space, self.world.keyStore, self.signer, settings, &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.ApiUrl, settings.PlatformUrl = self.apiUrl, "wss://127.0.0.1:1"
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.owners = append(self.owners, owner)
	return &sidecarAppLocal{owner: owner}, nil
}

// A new sign-in of the person that claims name, each with another device client.
func (self *testAppPhone) signIn(claims gojwt.MapClaims) *testAppSignIn {
	self.t.Helper()
	clientId := NewId()
	state := NewAsyncLocalState(self.t.TempDir())
	self.t.Cleanup(state.Close)
	if err := state.GetLocalState().SetByJwt(credentialTestJwt(self.t, maps.Clone(claims))); err != nil {
		self.t.Fatal(err)
	}
	_, api := newTestApiForURL(self.t, self.apiUrl)
	device := maps.Clone(claims)
	device["client_id"], device["device_id"] = clientId.String(), credentialTestDeviceId
	api.SetByJwt(credentialTestJwt(self.t, device))
	return &testAppSignIn{clientId: clientId, space: &NetworkSpace{asyncLocalState: state}, api: api}
}

func (self *testAppPhone) until(what string, ok func(snapshot *SidecarAppHostSnapshot) bool) {
	self.t.Helper()
	for end := time.Now().Add(testSidecarTimeout); !ok(self.host.GetSnapshot()); time.Sleep(5 * time.Millisecond) {
		if end.Before(time.Now()) {
			self.t.Fatalf("%s: %+v", what, *self.host.GetSnapshot())
		}
	}
}

// Signs in as the person that claims name, and answers the sidecar they have here once it is enrolled under this sign-in.
func (self *testAppPhone) sidecarOf(claims gojwt.MapClaims) string {
	self.t.Helper()
	signedIn := self.signIn(claims)
	self.host.SetDevice(signedIn)
	sidecarId := ""
	self.until("it is enrolled", func(snapshot *SidecarAppHostSnapshot) bool {
		sidecarId = snapshot.SidecarId
		return snapshot.ClientId == signedIn.clientId.String() && sidecarId != "" && self.enrolledUnder(snapshot.Instance) == snapshot.ClientId
	})
	return sidecarId
}

func (self *testAppPhone) signOut() {
	self.t.Helper()
	self.host.SetDevice(nil)
	// what closes has finished
	self.until("everything closed", func(*SidecarAppHostSnapshot) bool {
		self.host.stateLock.Lock()
		defer self.host.stateLock.Unlock()
		return len(self.host.busy) == 0 && !self.host.stepping
	})
}

// Puts the state of whom claims name where an earlier build kept it, by the network alone.
func (self *testAppPhone) keepAsEarlierBuilds(claims gojwt.MapClaims) {
	self.t.Helper()
	account := self.sidecarAppPhone.account(self.signIn(claims))
	own, shared := self.ownPlace(account).instance, sidecar.SidecarInstanceForNetwork(account.networkId)
	if err := os.Rename(self.stateDir(own), self.stateDir(shared)); err != nil {
		self.t.Fatal(err)
	}
	if err := os.Rename(self.enrolledUnderPath(own), self.enrolledUnderPath(shared)); err != nil {
		self.t.Fatal(err)
	}
}

// Every file under the state root of the earlier build's directory.
func (self *testAppPhone) earlierFiles() map[string][]byte {
	self.t.Helper()
	world := &testSidecarWorld{stateDir: self.stateDir(testAppSharedInstance)}
	return world.stateFiles(self.t)
}

// The files of instance that hold somebody's sidecar: its record, its sealed files, and those a start over keeps.
func (self *testAppPhone) sealedFiles(instance string) map[string][]byte {
	self.t.Helper()
	world := &testSidecarWorld{stateDir: self.stateDir(instance)}
	files := world.stateFiles(self.t)
	maps.DeleteFunc(files, func(name string, _ []byte) bool {
		root, _, _ := strings.Cut(filepath.ToSlash(name), "/")
		return root != "sidecar.json" && root != "net" && root != "retained-net"
	})
	if len(files) == 0 {
		self.t.Fatal("nobody's sidecar is there")
	}
	return files
}

// Runs act on the Sidecar of instance that the app of signedIn opens, which is no longer open afterwards.
func (self *testAppPhone) openAs(signedIn *testAppSignIn, instance string, act func(owner *Sidecar)) {
	self.t.Helper()
	self.world.space.asyncLocalState = signedIn.space.asyncLocalState
	role, err := self.open(self.sidecarAppPhone.account(signedIn), instance, sidecarAppSessionApp)
	if err != nil {
		self.t.Fatal(err)
	}
	act(role.sidecar())
	closed := make(chan struct{})
	role.close(func() { close(closed) })
	<-closed
}

func (self *testAppPhone) startOver(owner *Sidecar) *SidecarResult {
	self.t.Helper()
	callback, results := testSidecarResultCallback()
	owner.StartOverAsNewDevice(callback)
	select {
	case result := <-results:
		return result
	case <-time.After(testSidecarTimeout):
		self.t.Fatal("the start over did not answer")
		return nil
	}
}

// api never saw one sidecar under two people.
func (self *testAppPhone) requireOnePersonEach() {
	self.t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for sidecarId, memberIds := range self.bound {
		if members := slices.Compact(slices.Sorted(slices.Values(memberIds))); len(members) != 1 {
			self.t.Errorf("sidecar %v is bound to %v", sidecarId, members)
		}
	}
}

type testAppChanged func()

// See SidecarAppHostListener.
func (self testAppChanged) HostChanged() { self() }

func testAppMemberClaims(memberId string) gojwt.MapClaims {
	return gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": NewId().String(), "member_id": memberId}
}

func TestSidecarAppHostEachPersonFindsTheirOwn(t *testing.T) {
	phone := newTestAppPhone(t)
	first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	phone.signOut()
	second := phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId))
	if first == second {
		t.Fatal("the second person has the first one's sidecar")
	}
	phone.signOut()
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppMemberId)), first)
	phone.signOut()
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId)), second)
	phone.requireOnePersonEach()
}

func TestSidecarAppHostAPausedOneNeverComesBackForAnother(t *testing.T) {
	phone := newTestAppPhone(t)
	first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	owner := phone.host.GetSidecar(phone.host.GetSnapshot().SessionId)
	phone.host.SetForeground(false)
	phone.until("it is paused", func(*SidecarAppHostSnapshot) bool { return owner.GetPaused() })

	signedIn := phone.signIn(testAppMemberClaims(testAppOtherMemberId))
	phone.host.SetDevice(signedIn)
	connect.AssertEqual(t, phone.host.GetSnapshot().SessionId, int64(0))
	phone.host.SetForeground(true)
	phone.until("the second person's is enrolled", func(snapshot *SidecarAppHostSnapshot) bool {
		return snapshot.SidecarId != "" && phone.host.GetSidecar(snapshot.SessionId) != owner
	})
	if phone.host.GetSnapshot().SidecarId == first {
		t.Fatal("the first person's came back for the second")
	}
	phone.requireOnePersonEach()
}

func TestSidecarAppHostTheDirectoryOfAnEarlierBuild(t *testing.T) {
	phone := newTestAppPhone(t)
	first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	phone.signOut()
	phone.keepAsEarlierBuilds(testAppMemberClaims(testAppMemberId))

	// for anybody else it stays closed and as it is
	before := phone.earlierFiles()
	if len(before) == 0 {
		t.Fatal("the earlier build kept nothing")
	}
	second := phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId))
	if first == second {
		t.Fatal("the second person has the first one's sidecar")
	}
	phone.signOut()
	requireSameTestStateFiles(t, before, phone.earlierFiles())

	// its own person goes on in it, and in no other
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppMemberId)), first)
	connect.AssertEqual(t, phone.host.GetSnapshot().Instance, testAppSharedInstance)
	phone.signOut()
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId)), second)
	phone.requireOnePersonEach()
}

// A personal network that becomes a team keeps its id, and its owner's member id is the user id they had: the token names
// it by another claim.
func TestSidecarAppHostAnOwnerKeepsTheirsAsTheNetworkBecomesATeam(t *testing.T) {
	personal := gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppMemberId}
	team := gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppMemberId, "member_id": testAppMemberId}
	for _, earlier := range []bool{false, true} {
		phone := newTestAppPhone(t)
		owners := phone.sidecarOf(personal)
		phone.signOut()
		if earlier {
			phone.keepAsEarlierBuilds(personal)
		}
		connect.AssertEqual(t, phone.sidecarOf(team), owners)
		phone.signOut()
		if invited := phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId)); invited == owners {
			t.Fatal("a member who joined has the owner's sidecar")
		}
		phone.signOut()
		connect.AssertEqual(t, phone.sidecarOf(team), owners)
		phone.requireOnePersonEach()
	}
}

// A state directory that came under another member's name is refused by its own client token, whatever the name says, and
// stays that person's.
func TestSidecarAppHostAnotherMembersStateUnderThisName(t *testing.T) {
	phone := newTestAppPhone(t)
	first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	phone.signOut()
	move := func(from string, to string) {
		if err := os.Rename(phone.stateDir(from), phone.stateDir(to)); err != nil {
			t.Fatal(err)
		}
	}
	move(testAppInstance, testAppOtherMembersInstance)

	given, asks, mints := phone.shell.given(), phone.signer.asks.Load(), phone.mints()
	var shown atomic.Int64
	sub := phone.host.AddListener(testAppChanged(func() {
		if snapshot := phone.host.GetSnapshot(); snapshot.SessionId != 0 || snapshot.SidecarId != "" || snapshot.Runs {
			shown.Add(1)
		}
	}))
	signedIn := phone.signIn(testAppMemberClaims(testAppOtherMemberId))
	phone.host.SetDevice(signedIn)
	phone.until("it is refused", func(snapshot *SidecarAppHostSnapshot) bool { return snapshot.ReasonId == SidecarAppHostOtherSignIn })
	phone.signOut()
	// no screen, shell or prompt had it, no client was made for it, and it is not written down as this person's
	connect.AssertEqual(t, []int64{shown.Load(), phone.signer.asks.Load()}, []int64{0, asks})
	connect.AssertEqual(t, []int{phone.shell.given(), phone.mints()}, []int{given, mints})
	connect.AssertEqual(t, phone.enrolledUnder(testAppOtherMembersInstance), "")
	sub.Close()

	// the core says the same to whoever opens it and asks for an enrollment
	role, err := phone.open(phone.account(signedIn), testAppOtherMembersInstance, sidecarAppSessionApp)
	if err != nil {
		t.Fatal(err)
	}
	unlocked := make(chan *SidecarResult, 1)
	role.unlock(func(result *SidecarResult, err error) { unlocked <- result })
	if result := <-unlocked; result == nil || !result.Ok {
		t.Fatalf("the keychain stays locked: %+v", result)
	}
	awaitTestSidecarStateMoved(t, role.sidecar(), sidecar.SidecarStateLocked)
	if _, err := role.sidecar().enrollWithDeviceApi(t.Context(), signedIn.api); !errors.Is(err, sidecar.ErrSidecarOtherMember) {
		t.Fatalf("another member's enrollment answered %v", err)
	}
	connect.AssertEqual(t, phone.mints(), mints)
	closed := make(chan struct{})
	role.close(func() { close(closed) })
	<-closed

	move(testAppOtherMembersInstance, testAppInstance)
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppMemberId)), first)
	phone.requireOnePersonEach()
}

// Keys that are lost don't make a sidecar anybody's: while its record names another member, neither a recovery code nor a
// start over of the person signed in touches a file of it, and their page has no such way. Nor does their enrollment
// finish a start over that the other one confirmed, which is done by that person as they come back.
func TestSidecarAppHostAnotherMembersLostState(t *testing.T) {
	for _, c := range []struct {
		name string
		lose func(phone *testAppPhone)
		// "" for whatever refuses first
		code string
	}{
		{name: "the whole key store", lose: func(phone *testAppPhone) { phone.world.keyStore.lose() }},
		{name: "the network's keychain", code: SidecarErrorOtherMember, lose: func(phone *testAppPhone) {
			if err := os.Remove(filepath.Join(phone.stateDir(testAppInstance), "net", testAppNetworkId, "keychain.wrap")); err != nil {
				phone.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			phone := newTestAppPhone(t)
			first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
			phone.signOut()
			c.lose(phone)
			move := func(from string, to string) {
				if err := os.Rename(phone.stateDir(from), phone.stateDir(to)); err != nil {
					t.Fatal(err)
				}
			}
			// signs in as the other member, whose own place this now is
			other := func() *testAppSignIn {
				given := phone.shell.given()
				signedIn := phone.signIn(testAppMemberClaims(testAppOtherMemberId))
				phone.host.SetDevice(signedIn)
				phone.until("it is refused", func(snapshot *SidecarAppHostSnapshot) bool { return snapshot.ReasonId == SidecarAppHostOtherSignIn })
				phone.signOut()
				connect.AssertEqual(t, phone.shell.given(), given)
				return signedIn
			}
			move(testAppInstance, testAppOtherMembersInstance)
			before, mints := phone.sealedFiles(testAppOtherMembersInstance), phone.mints()
			phone.openAs(other(), testAppOtherMembersInstance, func(owner *Sidecar) {
				awaitTestSidecarState(t, owner, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
				if result := testSidecarUnlockWithRecoveryCode(t, owner, testSidecarRecoveryInput(t, false)); result.Ok {
					t.Error("a recovery code opened another member's")
				}
				if result := phone.startOver(owner); result.Ok || c.code != "" && result.Code != c.code {
					t.Errorf("the start over of another member's answered %+v", result)
				}
			})
			requireSameTestStateFiles(t, before, phone.sealedFiles(testAppOtherMembersInstance))
			connect.AssertEqual(t, phone.mints(), mints)
			move(testAppOtherMembersInstance, testAppInstance)

			own := phone.signIn(testAppMemberClaims(testAppMemberId))
			phone.host.SetDevice(own)
			phone.until("its own person sees that the keys are lost", func(snapshot *SidecarAppHostSnapshot) bool {
				return snapshot.SessionId != 0 && snapshot.CoreReasonId == SidecarAppHostKeyStoreLost
			})
			phone.signOut()
			if c.code == "" {
				return
			}

			// they start over, and the app closes before the new device is there
			phone.openAs(own, testAppInstance, func(owner *Sidecar) {
				awaitTestSidecarState(t, owner, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
				if result := phone.startOver(owner); !result.Ok || result.Value != first {
					t.Fatalf("their own start over: %+v", result)
				}
			})
			move(testAppInstance, testAppOtherMembersInstance)
			before = phone.sealedFiles(testAppOtherMembersInstance)
			signedIn := other()
			phone.openAs(signedIn, testAppOtherMembersInstance, func(owner *Sidecar) {
				awaitTestSidecarState(t, owner, sidecar.SidecarStateUnenrolled, "")
				if _, err := owner.enrollWithDeviceApi(t.Context(), signedIn.api); !errors.Is(err, sidecar.ErrSidecarOtherMember) {
					t.Errorf("another member's enrollment answered %v", err)
				}
			})
			requireSameTestStateFiles(t, before, phone.sealedFiles(testAppOtherMembersInstance))
			connect.AssertEqual(t, phone.mints(), mints)
			move(testAppOtherMembersInstance, testAppInstance)

			if next := phone.sidecarOf(testAppMemberClaims(testAppMemberId)); next == first {
				t.Error("the new device kept the lost one's name")
			}
			phone.signOut()
			// the lost device's files stay until the network lets the new one in, which nobody did here
			kept := path.Join("retained-net", testAppNetworkId, first) + "/"
			keepsLost := false
			for name := range phone.sealedFiles(testAppInstance) {
				name = filepath.ToSlash(name)
				if strings.HasPrefix(name, kept) {
					keepsLost = true
				} else if strings.HasPrefix(name, "retained-net/") {
					t.Errorf("%s is not the lost device's", name)
				}
			}
			if !keepsLost {
				t.Error("the lost device's files went before anybody let the new one in")
			}
			phone.requireOnePersonEach()
		})
	}
}

// Whom the phone takes the sign-in for.
func TestSidecarAppHostReadsWhoIsSignedIn(t *testing.T) {
	phone := newTestAppPhone(t)
	for _, c := range []struct {
		name     string
		claims   gojwt.MapClaims
		memberId string
		none     bool
	}{
		{name: "a personal network", claims: gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppMemberId}, memberId: testAppMemberId},
		{name: "a null member", claims: gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppMemberId, "member_id": nil}},
		{name: "a team", claims: testAppMemberClaims(testAppOtherMemberId), memberId: testAppOtherMemberId},
		{name: "a member that is no id", claims: testAppMemberClaims("x")},
		{name: "a zero member", claims: testAppMemberClaims((sidecar.Id{}).String())},
		{name: "nobody", claims: gojwt.MapClaims{"network_id": testAppNetworkId}},
		{name: "no network", claims: gojwt.MapClaims{"user_id": testAppMemberId}, none: true},
	} {
		account := phone.sidecarAppPhone.account(phone.signIn(c.claims))
		if c.none || account == nil {
			connect.AssertEqual(t, account == nil, c.none)
			continue
		}
		if account.networkId != testAppId(testAppNetworkId) || account.memberId != testAppId(c.memberId) {
			t.Errorf("%s: %v", c.name, account)
		}
	}
	phone.host.SetDevice(phone.signIn(gojwt.MapClaims{"network_id": testAppNetworkId}))
	connect.AssertEqual(t, phone.host.GetSnapshot().ReasonId, SidecarAppHostPersonUnknown)
}
