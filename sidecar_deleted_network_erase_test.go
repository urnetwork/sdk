//go:build !ios_extension && !js && !ios && !android && !windows

package sdk

// The erase of a deleted network on a computer, over a scripted ur daemon and over the sdk's own core: whose sidecar it
// may take, what it asks for, and what the page says of it.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// ur daemon as the erase meets it: the networks it hosts, whose each is, and what it was asked.
type testEraseDaemon struct {
	sidecarBackend

	stateLock   sync.Mutex
	hosts       map[string]*sidecar.SidecarEnrollment
	reason      string
	paired      string
	unsavedWork string
	refusal     error
	// each confirmed call, as its method and parameters
	erases []string
	calls  []string
}

func (self *testEraseDaemon) network() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.paired
}

func (self *testEraseDaemon) sidecarId() *Id { return nil }

func (self *testEraseDaemon) state() (state string, reason string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarRemoteStateLocked, self.reason
}

func (self *testEraseDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	encoded, _ := json.Marshal(params)
	call := method + " " + string(encoded)
	var answer any
	switch method {
	case sidecarControlMethodStatus:
		networks := []map[string]any{}
		for networkId := range self.hosts {
			networks = append(networks, map[string]any{"network_id": networkId})
		}
		answer = map[string]any{"state": "locked", "networks": networks}
	case sidecarControlMethodEnrollment:
		var request sidecarControlNetworkParams
		json.Unmarshal(encoded, &request)
		answer = self.hosts[request.Network]
	case sidecarControlMethodNetworkUnsaved:
		if self.unsavedWork == "" {
			return errors.New("not read")
		}
		answer = json.RawMessage(self.unsavedWork)
	case sidecarControlMethodNetworkErase, sidecarControlMethodNetworkEraseUnenrolled:
		if !confirmed {
			return errors.New("not confirmed")
		}
		self.erases = append(self.erases, call)
		return self.refusal
	default:
		return errors.New("no method " + method)
	}
	if confirmed {
		return errors.New("a read was confirmed")
	}
	self.calls = append(self.calls, call)
	encoded, _ = json.Marshal(answer)
	return json.Unmarshal(encoded, result)
}

func (self *testEraseDaemon) asked() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.erases)
}

func testEraseApi(t *testing.T, claims gojwt.MapClaims) *Api {
	t.Helper()
	_, api := newTestApiForURL(t, "http://127.0.0.1:1")
	api.SetByJwt(credentialTestJwt(t, claims))
	return api
}

func testEraseAnswer(t *testing.T, owner *Sidecar, api *Api, networkId string) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	owner.EraseDeletedNetwork(api, networkId, callback)
	return <-results
}

// The person who confirmed has their own sidecar erased on this computer, a colleague's stays, and a sign-in that doesn't
// say who it is erases nothing.
func TestSidecarErasesADeletedNetworkOfThePersonAlone(t *testing.T) {
	owner := testAppMemberClaims(testAppMemberId)
	personal := gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppMemberId}
	member := func(memberId string) *sidecar.SidecarEnrollment {
		return &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion, Enrolled: true, MemberId: memberId}
	}
	// with the sign-in that deleted it, for the daemon to ask the server with
	erase := `network.erase {"network":"` + testAppNetworkId + `","deleted_network_id":"` + testAppNetworkId + `","by_jwt":"SIGN-IN"}`
	unenrolled := func(networkId string) string {
		return `network.erase_unenrolled {"deleted_network_id":"` + networkId + `","by_jwt":"SIGN-IN"}`
	}
	for _, test := range []struct {
		name    string
		claims  gojwt.MapClaims
		deleted string
		hosts   map[string]*sidecar.SidecarEnrollment
		erases  []string
		code    string
		refused bool
	}{
		{name: "their team's", claims: owner, deleted: testAppNetworkId, hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId), testAppOtherNetworkId: member(testAppOtherMemberId)}, erases: []string{erase}},
		{name: "their account's", claims: personal, deleted: testAppNetworkId, hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId)}, erases: []string{erase}},
		{name: "a colleague's", claims: owner, deleted: testAppNetworkId, hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppOtherMemberId)}, code: SidecarErrorOtherMember, refused: true},
		{name: "nobody's by name", claims: owner, deleted: testAppNetworkId, hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member("")}, code: SidecarErrorOtherMember, refused: true},
		{name: "none of the team", claims: owner, deleted: testAppNetworkId, hosts: map[string]*sidecar.SidecarEnrollment{testAppOtherNetworkId: member(testAppMemberId)}},
		{name: "none of the account", claims: personal, deleted: testAppNetworkId, erases: []string{unenrolled(testAppNetworkId)}},
		{name: "a member's own account", claims: gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppUserId, "member_id": testAppMemberId}, deleted: testAppOtherNetworkId,
			hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId)}, erases: []string{unenrolled(testAppOtherNetworkId)}},
		{name: "no network", claims: owner, deleted: "", hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId)}, refused: true},
		{name: "nobody", claims: gojwt.MapClaims{"network_id": testAppNetworkId}, deleted: testAppNetworkId, hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId)}, refused: true},
		{name: "a member that is no id", claims: gojwt.MapClaims{"network_id": testAppNetworkId, "user_id": testAppMemberId, "member_id": nil}, deleted: testAppNetworkId,
			hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId)}, refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			daemon := &testEraseDaemon{hosts: test.hosts}
			api := testEraseApi(t, test.claims)
			result := testEraseAnswer(t, &Sidecar{ctx: t.Context(), remote: daemon}, api, test.deleted)
			if result.Ok == test.refused || result.Code != test.code {
				t.Fatalf("%+v", *result)
			}
			erases := daemon.asked()
			for i := range erases {
				erases[i] = strings.ReplaceAll(erases[i], api.GetByJwt(), "SIGN-IN")
			}
			if !slices.Equal(erases, test.erases) {
				t.Fatalf("asked %v", erases)
			}
		})
	}
	// nobody signed in
	daemon := &testEraseDaemon{hosts: map[string]*sidecar.SidecarEnrollment{testAppNetworkId: member(testAppMemberId)}}
	if result := testEraseAnswer(t, &Sidecar{ctx: t.Context(), remote: daemon}, nil, testAppNetworkId); result.Ok || len(daemon.asked()) != 0 {
		t.Fatalf("%+v", *result)
	}
}

// ur daemon ends the network first, which its state says at once, and answers when all of it is gone. The hold closes the
// app's Sidecar meanwhile, and the person still hears what became of the erase.
func TestSidecarEraseIsAnsweredAfterTheHoldLetGo(t *testing.T) {
	for _, c := range []struct {
		name    string
		refusal *sidecar.DaemonRpcError
	}{
		{name: "erased"},
		{name: "not all", refusal: &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrSidecarErasePending.Error()}},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
			defer test.close()
			daemon := test.daemon
			daemon.set("online", "", 1)
			daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
				if request.Method == sidecarControlMethodNetworkErase {
					return nil, c.refusal, true
				}
				return testingEmptyEvents(request)
			}
			closed := make(chan struct{})
			daemon.beforeAnswer = func(request testRemoteDaemonRequest, _ net.Conn) {
				if request.Method != sidecarControlMethodNetworkErase {
					return
				}
				daemon.set("unenrolled", "", 0)
				test.hold.Retry()
				select {
				case <-closed:
				case <-time.After(testSidecarTimeout):
				}
			}
			daemon.start()
			test.hold.start()
			test.untilState(SidecarDaemonStateReady)
			owner := test.hold.GetSidecar()
			context.AfterFunc(owner.ctx, func() { close(closed) })

			result := testEraseAnswer(t, owner, test.api, daemon.networkId.String())
			select {
			case <-closed:
			default:
				t.Fatal("the hold kept the Sidecar of a network that ended")
			}
			if c.refusal == nil && !result.Ok || c.refusal != nil && (result.Ok || result.Code != SidecarErrorErasePending || result.Message != c.refusal.Message) {
				t.Fatalf("the person hears %+v", *result)
			}
			erases := slices.DeleteFunc(daemon.seen(), func(request testRemoteDaemonRequest) bool { return request.Method != sidecarControlMethodNetworkErase })
			if len(erases) != 1 || !erases[0].UrConfirmed {
				t.Fatalf("asked %d times", len(erases))
			}
		})
	}
}

func testErasePerson(t *testing.T) sidecarDeletionPerson {
	t.Helper()
	networkId, networkErr := sidecar.ParseId(testAppNetworkId)
	memberId, memberErr := sidecar.ParseId(testAppMemberId)
	if err := errors.Join(networkErr, memberErr); err != nil {
		t.Fatal(err)
	}
	return sidecarDeletionPerson{networkId: networkId, memberId: memberId, byJwt: "the-sign-in"}
}

// The daemon asks the server itself. While the server can't be asked the app hears so once, and the same sign-in asks again
// until there is an answer, this Sidecar closes, or the better part of an hour is over.
func TestSidecarAsksAgainWhileTheDeletionIsUnheard(t *testing.T) {
	unheard := &sidecarControlError{Message: "ask later", Reason: SidecarErrorDeletionUnheard}
	for _, test := range []struct {
		name string
		// what becomes of it after the first word
		then func(daemon *testEraseDaemon, closeOwner func())
		// calls in all, whatever the time
		asked int
	}{
		{name: "never heard", then: func(*testEraseDaemon, func()) {}, asked: 9},
		{name: "heard", then: func(daemon *testEraseDaemon, _ func()) {
			daemon.stateLock.Lock()
			defer daemon.stateLock.Unlock()
			daemon.refusal = nil
		}, asked: 2},
		{name: "closed", then: func(_ *testEraseDaemon, closeOwner func()) { closeOwner() }, asked: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				ctx, cancel := context.WithCancel(ownerCtx)
				defer cancel()
				daemon := &testEraseDaemon{refusal: unheard}
				callback, results := testSidecarResultCallback()
				go (&Sidecar{ctx: ctx, remote: daemon}).eraseUntilHeard(testErasePerson(t), callback)
				if result := <-results; result.Ok || result.Code != SidecarErrorDeletionUnheard || result.Message != "ask later" {
					t.Fatalf("%+v", *result)
				}
				test.then(daemon, cancel)
				time.Sleep(3 * time.Hour)
				asked := daemon.asked()
				connect.AssertEqual(t, len(asked), test.asked)
				for _, call := range asked {
					connect.AssertEqual(t, call, `network.erase_unenrolled {"deleted_network_id":"`+testAppNetworkId+`","by_jwt":"the-sign-in"}`)
				}
				select {
				case result := <-results:
					t.Fatalf("a second answer: %+v", *result)
				default:
				}
			})
		})
	}
}

// An app tells the refusals by their codes, and none repeats the sign-in.
func TestSidecarEraseRefusals(t *testing.T) {
	person := testErasePerson(t)
	stillInUse := errors.Join(sidecar.ErrSidecarErasePending, errors.New("a file is still in use"))
	for _, test := range []struct {
		refusal error
		code    string
		message string
	}{
		{refusal: &sidecarControlError{Message: "it stands", Reason: SidecarErrorAccountStands}, code: SidecarErrorAccountStands, message: "it stands"},
		{refusal: &sidecarControlError{Message: "no sign-in", Reason: SidecarErrorDeletionNoSignIn}, code: SidecarErrorDeletionNoSignIn, message: "no sign-in"},
		// it goes on: the daemon's word for it, and that of a core in this process
		{refusal: &sidecarControlError{Message: stillInUse.Error()}, code: SidecarErrorErasePending, message: stillInUse.Error()},
		{refusal: stillInUse, code: SidecarErrorErasePending, message: stillInUse.Error()},
		{refusal: &sidecarControlError{Message: "busy", Reason: "another"}, message: "busy"},
		{refusal: errors.New("params the-sign-in do not decode"), message: errSidecarEraseRefused.Error()},
	} {
		daemon := &testEraseDaemon{refusal: test.refusal}
		callback, results := testSidecarResultCallback()
		(&Sidecar{ctx: t.Context(), remote: daemon}).eraseUntilHeard(person, callback)
		if result := <-results; result.Ok || result.Code != test.code || result.Message != test.message {
			t.Errorf("%v: %+v", test.refusal, *result)
		}
		connect.AssertEqual(t, len(daemon.asked()), 1)
	}
}

// The page of a computer: it shows once ur daemon says that the network is gone, counts, erases that network by name, and
// where the daemon began and left something it says that the next start goes on.
func TestSidecarDeletedNetworkOfAComputer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		daemon := &testEraseDaemon{paired: testAppNetworkId}
		owner := &Sidecar{ctx: ownerCtx, remote: daemon}
		source := &sidecarOwnDeletedSource{owner: owner, kindId: SidecarDeletedNetworkEither, networkName: "atlas", listeners: connect.NewCallbackList[func()]()}
		page, shows := testDeletedPage(t, ownerCtx, source)
		says := func(reason string, change func()) {
			func() {
				daemon.stateLock.Lock()
				defer daemon.stateLock.Unlock()
				daemon.reason = reason
				change()
			}()
			for _, changed := range source.listeners.Get() {
				changed()
			}
			sidecarViewSettle()
		}
		shows(SidecarDeletedNetworkNone, "")
		says("revoked", func() {})
		shows(SidecarDeletedNetworkNone, "")
		says(string(sidecar.SidecarReasonNetworkDeleted), func() { daemon.unsavedWork = `{"session_count":2,"unread_count":1}` })
		shows(SidecarDeletedNetworkOffer, testAppNetworkId)
		snapshot := page.GetSnapshot()
		if snapshot.UnsavedId != SidecarDeletedNetworkUnsavedKnown || snapshot.UnsavedSessionCount != 2 || snapshot.UnreadSessionCount != 1 || snapshot.KindId != SidecarDeletedNetworkEither {
			t.Fatalf("%+v", *snapshot)
		}
		connect.AssertEqual(t, len(daemon.asked()), 0)

		// refused before it began: the same network is still named, and Erase works again
		func() {
			daemon.stateLock.Lock()
			defer daemon.stateLock.Unlock()
			daemon.refusal = errors.New("busy")
		}()
		page.Erase(testAppNetworkId)
		shows(SidecarDeletedNetworkFailed, testAppNetworkId)
		connect.AssertEqual(t, daemon.asked(), []string{`network.erase {"network":"` + testAppNetworkId + `"}`})

		// it began, so the daemon names the network no more
		says("", func() {})
		page.Erase(testAppNetworkId)
		shows(SidecarDeletedNetworkWaits, testAppNetworkId)
		connect.AssertEqual(t, len(daemon.asked()), 2)
		connect.AssertEqual(t, page.GetSnapshot().CanErase, false)
	})
}

// A phone's own files and core: what the person had deleted goes, with its keys, and a colleague's sidecar of the same team
// on the phone stays as it was, for them to find.
func TestSidecarAppHostErasesTheRealState(t *testing.T) {
	phone := newTestAppPhone(t)
	colleague := phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId))
	phone.signOut()
	kept := phone.sealedFiles(testAppOtherMembersInstance)
	first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	asks := phone.signer.asks.Load()

	callback, results := testSidecarResultCallback()
	phone.host.EraseDeletedNetwork(testAppNetworkId, callback)
	if result := <-results; !result.Ok {
		t.Fatalf("%+v", *result)
	}
	phone.until("nothing is open", func(snapshot *SidecarAppHostSnapshot) bool { return snapshot.StateId == SidecarAppHostNotSignedIn })
	world := &testSidecarWorld{stateDir: phone.stateDir(testAppInstance)}
	for name := range world.stateFiles(t) {
		if strings.Contains(name, strings.ReplaceAll(testAppNetworkId, "-", "")) || strings.Contains(name, testAppNetworkId) || strings.Contains(name, "keychain") {
			t.Errorf("%s is left", name)
		}
	}
	connect.AssertEqual(t, phone.enrolledUnder(testAppInstance), "")
	connect.AssertEqual(t, phone.signer.asks.Load(), asks)
	if left := phone.sealedFiles(testAppOtherMembersInstance); !testSameFiles(left, kept) {
		t.Fatal("the colleague's sidecar changed")
	}

	phone.signOut()
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId)), colleague)
	if colleague == first {
		t.Fatal("two people with one sidecar")
	}
}

func testSameFiles(a map[string][]byte, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for name, content := range a {
		if other, ok := b[name]; !ok || string(other) != string(content) {
			return false
		}
	}
	return true
}

// A phone that heard of the deletion alone still has everything, reads no key for the page, and erases by its button.
func TestSidecarAppHostOffersTheRealState(t *testing.T) {
	phone := newTestAppPhone(t)
	phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	kept := phone.sealedFiles(testAppInstance)
	account := phone.sidecarAppPhone.account(phone.signIn(testAppMemberClaims(testAppMemberId)))
	phone.host.networkDeleted(account)
	phone.signOut()
	// the open Sidecar may have written more until it closed, as where its account log stands
	left := phone.sealedFiles(testAppInstance)
	for name := range kept {
		if _, ok := left[name]; !ok {
			t.Errorf("%s is gone", name)
		}
	}
	page := phone.host.OpenDeletedNetworkViewController()
	defer page.Close()
	until := func(what string, ok func(snapshot *SidecarDeletedNetworkSnapshot) bool) *SidecarDeletedNetworkSnapshot {
		t.Helper()
		for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(5 * time.Millisecond) {
			snapshot := page.GetSnapshot()
			if ok(snapshot) {
				return snapshot
			}
			if end.Before(time.Now()) {
				t.Fatalf("%s: %+v", what, *snapshot)
			}
		}
	}
	page.Start()
	snapshot := until("the count", func(snapshot *SidecarDeletedNetworkSnapshot) bool { return snapshot.CanErase })
	if snapshot.UnsavedId != SidecarDeletedNetworkUnsavedKnown || snapshot.UnsavedSessionCount != 0 || snapshot.UnreadSessionCount != 0 {
		t.Fatalf("%+v", *snapshot)
	}
	page.Erase(snapshot.Key)
	until("it is gone", func(snapshot *SidecarDeletedNetworkSnapshot) bool {
		return snapshot.StateId == SidecarDeletedNetworkErased
	})
	if records := phone.deletedNetworks(); len(records) != 1 || !records[0].Erased || records[0].MemberId != "" {
		t.Fatalf("%+v", records)
	}
}

type testUnsavedCallback chan *SidecarUnsavedWork

// See SidecarUnsavedWorkCallback. An error comes as nil.
func (self testUnsavedCallback) Result(unsaved *SidecarUnsavedWork, err error) { self <- unsaved }

// What a page says before the person signs out: the numbers as they are, and no zero for a count that failed.
func TestSidecarReadsUnsavedWork(t *testing.T) {
	daemon := &testEraseDaemon{paired: testAppNetworkId, unsavedWork: `{"session_count":2,"unread_count":1,"change_count":3,"changes_unread":true}`}
	owner := &Sidecar{ctx: t.Context(), remote: daemon}
	results := make(testUnsavedCallback, 1)
	owner.ReadUnsavedWork(results)
	if unsaved := <-results; unsaved == nil || *unsaved != (SidecarUnsavedWork{SessionCount: 2, UnreadCount: 1, ChangeCount: 3, ChangesUnread: true}) {
		t.Fatalf("%+v", unsaved)
	}
	connect.AssertEqual(t, daemon.calls, []string{`network.unsaved_work {"network":"` + testAppNetworkId + `"}`})
	daemon.unsavedWork = ""
	owner.ReadUnsavedWork(results)
	if unsaved := <-results; unsaved != nil {
		t.Fatalf("%+v", *unsaved)
	}
	(&Sidecar{ctx: t.Context()}).ReadUnsavedWork(results)
	if unsaved := <-results; unsaved != nil {
		t.Fatalf("%+v", *unsaved)
	}
}
