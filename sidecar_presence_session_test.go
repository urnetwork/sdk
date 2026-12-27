//go:build !ios_extension && !js && !ios && !android

package sdk

// An act that may stop for the person's presence check has the person's time (DESIGN §5.8, §18.5): over ur daemon it goes
// on a session of its own, under no bound of the app's other calls, both calls of a two-call act on the one session; and
// the Storage, Team and Mail screens give the signature a time past the 60 s the daemon's own prompt waits.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One call a test's daemon session took: which session it was, counted from the first dialed, and the method.
type testPresenceCall struct {
	session int
	method  string
}

// Dials a real control session for each ask and keeps which session took which call.
type testPresenceDialer struct {
	dial sidecarControlDial

	stateLock sync.Mutex
	sessions  int
	open      int
	calls     []testPresenceCall
}

func (self *testPresenceDialer) dialSession(ctx context.Context) (sidecarControlChannel, error) {
	channel, err := self.dial(ctx)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sessions++
	self.open++
	return &testPresenceChannel{sidecarControlChannel: channel, dialer: self, session: self.sessions}, nil
}

// The calls taken since the last ask, and the sessions still open.
func (self *testPresenceDialer) take() ([]testPresenceCall, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := self.calls
	self.calls = nil
	return calls, self.open
}

type testPresenceChannel struct {
	sidecarControlChannel
	dialer    *testPresenceDialer
	session   int
	closeOnce sync.Once
}

func (self *testPresenceChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	func() {
		self.dialer.stateLock.Lock()
		defer self.dialer.stateLock.Unlock()
		self.dialer.calls = append(self.dialer.calls, testPresenceCall{session: self.session, method: method})
	}()
	return self.sidecarControlChannel.call(ctx, method, params, confirmed, result)
}

func (self *testPresenceChannel) close() {
	self.closeOnce.Do(func() {
		self.dialer.stateLock.Lock()
		defer self.dialer.stateLock.Unlock()
		self.dialer.open--
	})
	self.sidecarControlChannel.close()
}

// A remote backend on a fake daemon that answers every method answers names, whose every call on the shared session is past
// its bound at once.
func openTestPresenceRemote(t *testing.T, answers map[string]any) (sidecarBackend, *testPresenceDialer) {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	fake.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		reply, ok := answers[request.Method]
		if !ok {
			return nil, nil, false
		}
		if !request.UrConfirmed {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
		}
		return reply, nil, true
	}
	fake.start()
	dialer := &testPresenceDialer{dial: sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion)}
	remoteSettings := defaultSidecarRemoteSettings()
	remoteSettings.CallTimeout = time.Nanosecond
	remote, err := newSidecarRemote(context.Background(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial: dialer.dialSession, remoteSettings: remoteSettings, noStatusPoll: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	return remote.remote, dialer
}

// Each act that ur daemon may stop at its own presence prompt goes confirmed on a session of its own, which ends with it,
// under none of the bound of the app's other calls: here every one of those passes its bound at once.
func TestSidecarRemoteSigningActsHaveASessionOfTheirOwn(t *testing.T) {
	memberId, deviceId := teamTestSidecarId(t, teamTestOtherMemberId), newId([16]byte(sidecar.NewId()))
	remote, dialer := openTestPresenceRemote(t, map[string]any{
		sidecarControlMethodStorageDesignate:      map[string]any{"storage": map[string]any{}},
		sidecarControlMethodAdminMemberHold:       map[string]any{"hold_id": "held", "statement": []byte("signed")},
		sidecarControlMethodAdminMemberAct:        map[string]any{"entry_version": 9},
		sidecarControlMethodAdminMemberStatement:  map[string]any{"statement": []byte("signed")},
		sidecarControlMethodAdminDelegationRevoke: map[string]any{},
		"mail.enable":                     map[string]any{"enabled_time_ms": 1},
		sidecarControlMethodMailDisable:   map[string]any{"permission_stands": false},
		sidecarControlMethodIdGroupCreate: map[string]any{"repo_id": deviceId},
		sidecarControlMethodIdGroupAdd:    map[string]any{},
		sidecarControlMethodIdGroupRemove: map[string]any{},
		sidecarControlMethodIdAdminCreate: map[string]any{"address": map[string]any{"address": "admin@synthetic.example", "kind": "admin"}},
	})
	storage := &sidecarStorageRemoteBackend{remote: remote, after: testStorageNow}
	team := &sidecarTeamRemoteCore{remote: remote}
	mail := &sidecarMailRemoteBackend{remote: remote}
	if _, err := storage.status(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a call under the bound: %v", err)
	}
	dialer.take()
	seen := map[int]bool{}
	for _, act := range []struct {
		method string
		run    func(ctx context.Context) error
	}{
		{sidecarControlMethodStorageDesignate, func(ctx context.Context) error {
			_, err := storage.setStoreIndexer(ctx, deviceId, nil, nil)
			return err
		}},
		{sidecarControlMethodAdminMemberHold, func(ctx context.Context) error {
			_, err := team.holdMemberRemoval(ctx, memberId, "", false)
			return err
		}},
		{sidecarControlMethodAdminMemberAct, func(ctx context.Context) error {
			_, err := team.fileMemberRemoval(ctx, &sidecarControlMemberRevokeParams{HoldId: "held"})
			return err
		}},
		{sidecarControlMethodAdminMemberStatement, func(ctx context.Context) error {
			_, err := team.signMemberAct(ctx, sidecarTeamActSuspend, memberId, nil)
			return err
		}},
		{sidecarControlMethodAdminDelegationRevoke, func(ctx context.Context) error {
			_, err := team.endPreApproval(ctx, teamTestDelegationId(1))
			return err
		}},
		{"mail.enable", func(ctx context.Context) error {
			return mail.enableNetworkMail(ctx, "")
		}},
		{sidecarControlMethodMailDisable, mail.turnOffMail},
		{sidecarControlMethodIdGroupCreate, func(ctx context.Context) error {
			_, err := mail.createGroup(ctx, "crew", "Crew", false)
			return err
		}},
		{sidecarControlMethodIdGroupAdd, func(ctx context.Context) error {
			return mail.addGroupMember(ctx, "crew", sidecar.Id(deviceId.id), memberId)
		}},
		{sidecarControlMethodIdGroupRemove, func(ctx context.Context) error {
			return mail.removeGroupMember(ctx, "crew", sidecar.Id(deviceId.id), memberId)
		}},
		{sidecarControlMethodIdAdminCreate, func(ctx context.Context) error {
			_, err := mail.createAdminInbox(ctx)
			return err
		}},
	} {
		if err := act.run(t.Context()); err != nil {
			t.Errorf("%s: %v", act.method, err)
			continue
		}
		calls, open := dialer.take()
		if len(calls) != 1 || calls[0].method != act.method || seen[calls[0].session] || open != 0 {
			t.Errorf("%s went as %v with %d sessions open after it", act.method, calls, open)
			continue
		}
		seen[calls[0].session] = true
	}
}

// The two calls of an act the app's own key signs are on one session, which the daemon holds the act to, and which is
// neither the app's shared one nor under its bound while the person reaches for the key.
func TestSidecarRemotePresenceActKeepsOneSessionOfItsOwn(t *testing.T) {
	actId := newId([16]byte(sidecar.NewId()))
	begin, finish := "synthetic.begin", "synthetic.finish"
	remote, dialer := openTestPresenceRemote(t, map[string]any{
		begin:  map[string]any{"act_id": actId, "countersigned": []byte("synthetic bytes")},
		finish: map[string]any{"position": 42},
	})
	signer := newTestPresenceSigner(t)
	result := &struct {
		Position int64 `json:"position"`
	}{}
	refusal, err := sidecarRemotePresenceAct(t.Context(), remote, "", begin, map[string]any{}, finish, signer, result)
	if err != nil || refusal != nil || result.Position != 42 {
		t.Fatalf("the act: %+v, %v, %d", refusal, err, result.Position)
	}
	calls, open := dialer.take()
	if len(calls) != 2 || calls[0].method != begin || calls[1].method != finish || calls[0].session != calls[1].session || open != 0 {
		t.Fatalf("the two calls went as %v with %d sessions open after them", calls, open)
	}
	// a check the person refused sends no second call, and its session ends
	signer.mode = testPresenceRefuse
	if _, err := sidecarRemotePresenceAct(t.Context(), remote, "", begin, map[string]any{}, finish, signer, result); err == nil {
		t.Fatal("a refused check signed")
	}
	if calls, open := dialer.take(); len(calls) != 1 || calls[0].method != begin || open != 0 {
		t.Fatalf("a refused check left %v and %d sessions", calls, open)
	}
}

// A change of a role and the signature on another admin's change each go as their two calls, confirmed, on one session of
// their own, which ends with them.
func TestSidecarRemoteRoleSignaturesHaveASessionOfTheirOwn(t *testing.T) {
	begun := map[string]any{"act_id": newId([16]byte(sidecar.NewId()))}
	remote, dialer := openTestPresenceRemote(t, map[string]any{
		sidecarControlMethodTeamRolesChangeBegin: begun, sidecarControlMethodTeamRolesChangeFinish: map[string]any{"position": 9},
		sidecarControlMethodTeamChangesSignBegin: begun, sidecarControlMethodTeamChangesSignFinish: map[string]any{"position": 9},
	})
	team := &sidecarTeamRemoteCore{remote: remote}
	seen := map[int]bool{}
	for _, act := range []struct {
		begin  string
		finish string
		run    func() (*sidecarControlTeamRoleReply, error)
	}{
		{sidecarControlMethodTeamRolesChangeBegin, sidecarControlMethodTeamRolesChangeFinish, func() (*sidecarControlTeamRoleReply, error) {
			return team.signRole(t.Context(), teamTestSidecarId(t, teamTestOtherMemberId), SidecarTeamRoleAdmin, "", "a plan", false)
		}},
		{sidecarControlMethodTeamChangesSignBegin, sidecarControlMethodTeamChangesSignFinish, func() (*sidecarControlTeamRoleReply, error) {
			return team.signTeamChange(t.Context(), "ab", SidecarTeamChangeRoles, nil, "what it says")
		}},
	} {
		if reply, err := act.run(); err != nil || reply.Position != 9 {
			t.Errorf("%s: %+v, %v", act.finish, reply, err)
			continue
		}
		calls, open := dialer.take()
		if len(calls) != 2 || calls[0].method != act.begin || calls[1].method != act.finish || calls[0].session != calls[1].session || seen[calls[0].session] || open != 0 {
			t.Errorf("%s went as %v with %d sessions open after it", act.finish, calls, open)
			continue
		}
		seen[calls[0].session] = true
	}
}

// What a call's context leaves of its time, by the call's name.
type testPresenceBounds struct {
	stateLock sync.Mutex
	left      map[string]time.Duration
}

func (self *testPresenceBounds) note(ctx context.Context, name string) {
	deadline, ok := ctx.Deadline()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if ok {
		self.left[name] = time.Until(deadline)
	}
}

// Fails unless each of signed had more than a call's own time left, and each of plain no more than it.
func (self *testPresenceBounds) check(t *testing.T, callTimeout time.Duration, signed []string, plain []string) {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, name := range signed {
		if left, ok := self.left[name]; !ok || left <= callTimeout {
			t.Errorf("%s had %v (asked with a bound: %t), a call's own time is %v", name, left, ok, callTimeout)
		}
	}
	for _, name := range plain {
		if left, ok := self.left[name]; !ok || callTimeout < left {
			t.Errorf("%s had %v (asked with a bound: %t), a call's own time is %v", name, left, ok, callTimeout)
		}
	}
}

type testPresenceStorage struct {
	*testMailStoreSetup
	bounds *testPresenceBounds
}

func (self *testPresenceStorage) setBackup(ctx context.Context, enabled bool) (*SidecarStorageStatus, error) {
	self.bounds.note(ctx, "backup")
	return self.testMailStoreSetup.setBackup(ctx, enabled)
}

func (self *testPresenceStorage) setStoreIndexer(ctx context.Context, sidecarId *Id, enclaveId *Id, signer SidecarPresenceSigner) (*SidecarStorageStatus, error) {
	self.bounds.note(ctx, "designate")
	return self.testMailStoreSetup.setStoreIndexer(ctx, sidecarId, enclaveId, signer)
}

func (self *testPresenceStorage) confirmPairing(ctx context.Context, peerId *Id, matches bool, signer SidecarPresenceSigner) (*SidecarPairing, error) {
	self.bounds.note(ctx, "confirm")
	return self.testMailStoreSetup.confirmPairing(ctx, peerId, matches, signer)
}

func (self *testPresenceStorage) unpair(ctx context.Context, peerId *Id, signer SidecarPresenceSigner) error {
	self.bounds.note(ctx, "unpair")
	return self.testMailStoreSetup.unpair(ctx, peerId, signer)
}

func (self *testPresenceStorage) designateMailStoreReceiver(ctx context.Context, expected sidecar.Id, signer SidecarPresenceSigner) error {
	self.bounds.note(ctx, "mail store")
	return self.testMailStoreSetup.designateMailStoreReceiver(ctx, expected, signer)
}

// The Storage screen's acts that sign leave the person's time for the check beside the call's; a switch does not.
func TestSidecarStorageSigningActsWaitForThePerson(t *testing.T) {
	if settings := defaultSidecarStorageSettings(); settings.PresenceTimeout <= 60*time.Second {
		t.Fatalf("the daemon's prompt alone waits 60 s, the screen %v", settings.PresenceTimeout)
	}
	pairingId, peerId := newId([16]byte(sidecar.NewId())), newId([16]byte(sidecar.NewId()))
	setup := &testMailStoreSetup{testStorageBackend: newTestStorageBackend(), owner: true, current: sidecar.Id(peerId.id)}
	setup.pairingsValue.pairings = []*SidecarPairing{{PairingId: pairingId, PeerId: peerId, State: "confirming"}}
	backend := &testPresenceStorage{testMailStoreSetup: setup, bounds: &testPresenceBounds{left: map[string]time.Duration{}}}
	storage := newTestStorage(t, backend, nil)
	for name, act := range map[string]func(callback SidecarResultCallback){
		"designate":  func(callback SidecarResultCallback) { storage.SetStoreIndexer(peerId, nil, callback) },
		"confirm":    func(callback SidecarResultCallback) { storage.Pairings().Confirm(pairingId, true, callback) },
		"unpair":     func(callback SidecarResultCallback) { storage.Pairings().Unpair(peerId, callback) },
		"mail store": func(callback SidecarResultCallback) { storage.SetMailStoreReceiver(peerId, callback) },
		"backup":     func(callback SidecarResultCallback) { storage.SetBackup(true, callback) },
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		act(callback)
		if result, err := callback.await(t); err != nil || result == nil || !result.Ok {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
	}
	backend.bounds.check(t, testStorageSettings().CallTimeout, []string{"designate", "confirm", "unpair", "mail store"}, []string{"backup"})
}

type testPresenceTeamCore struct {
	*testTeamCore
	bounds *testPresenceBounds
}

func (self *testPresenceTeamCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	self.bounds.note(ctx, "plan")
	return self.testTeamCore.planMemberRevoke(ctx, memberId)
}

func (self *testPresenceTeamCore) holdMemberRemoval(ctx context.Context, memberId sidecar.Id, planId string, loseInboxes bool) (*sidecarTeamHeldRemoval, error) {
	self.bounds.note(ctx, "remove")
	return self.testTeamCore.holdMemberRemoval(ctx, memberId, planId, loseInboxes)
}

func (self *testPresenceTeamCore) signMemberAct(ctx context.Context, act string, memberId sidecar.Id, clientIds []sidecar.Id) ([]byte, error) {
	self.bounds.note(ctx, act)
	return self.testTeamCore.signMemberAct(ctx, act, memberId, clientIds)
}

func (self *testPresenceTeamCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	self.bounds.note(ctx, "delegation")
	return self.testTeamCore.endPreApproval(ctx, delegationId)
}

// The Team screen's signatures leave the person's time for the check beside the call's; a plan, which asks nobody, does
// not.
func TestSidecarTeamSignaturesWaitForThePerson(t *testing.T) {
	settings := teamTestSettings()
	if settings.PresenceTimeout <= 60*time.Second {
		t.Fatalf("the daemon's prompt alone waits 60 s, the screen %v", settings.PresenceTimeout)
	}
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","signature_owed":true}`)
	server.set("POST /network/member-suspend", 0, `{"member_id":"`+teamTestOtherMemberId+`","suspended":true}`)
	core := &testPresenceTeamCore{
		testTeamCore: &testTeamCore{revocation: &sidecarTeamRevocation{EntryVersion: 42}},
		bounds:       &testPresenceBounds{left: map[string]time.Duration{}},
	}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	first := hex.EncodeToString(teamTestDelegationId(1))
	answerOf := teamTestAnswerOf(t)
	for name, answer := range map[string]map[string]any{
		"remove":     answerOf(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`)),
		"delegation": answerOf(team.RevokeAuthKey(`{"delegation_id":"` + first + `"}`)),
		"suspend":    answerOf(team.SuspendMember(`{"member_id":"` + teamTestOtherMemberId + `"}`)),
	} {
		if answer["ok"] != true {
			t.Errorf("%s: %v", name, answer)
		}
	}
	core.bounds.check(t, settings.CallTimeout, []string{"remove", "delegation", "suspend"}, []string{"plan"})

	// the People page's own two
	roles := &testTeamRoleCore{bounds: core.bounds, reply: &sidecarControlTeamRoleReply{Position: 42}}
	source, _ := newTestTeamRoleSource(t, roles)
	if _, err := source.changeRole(t.Context(), testTeamRoleAsked(), "a plan", false); err != nil {
		t.Errorf("role: %v", err)
	}
	if _, err := source.signChange(t.Context(), &sidecarTeamAccessProposal{id: "ab", change: SidecarTeamChangeRoles, digest: "cd"}, map[string]string{}); err != nil {
		t.Errorf("cosign: %v", err)
	}
	core.bounds.check(t, settings.CallTimeout, []string{"role", "cosign"}, nil)
}

type testPresenceMail struct {
	*testMailBackend
	bounds *testPresenceBounds
}

func (self *testPresenceMail) networkMail(ctx context.Context) (*sidecarNetworkMail, error) {
	self.bounds.note(ctx, "state")
	return &sidecarNetworkMail{state: SidecarNetworkMailOff}, nil
}

func (self *testPresenceMail) enableNetworkMail(ctx context.Context, over string) error {
	self.bounds.note(ctx, "enable")
	return nil
}

func (self *testPresenceMail) receiveMailHere(ctx context.Context) error {
	self.bounds.note(ctx, "receive")
	return nil
}

func (self *testPresenceMail) createGroup(ctx context.Context, localPart string, displayName string, private bool) (sidecar.Id, error) {
	self.bounds.note(ctx, "group")
	return self.testMailBackend.createGroup(ctx, localPart, displayName, private)
}

func (self *testPresenceMail) addGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	self.bounds.note(ctx, "add")
	return self.testMailBackend.addGroupMember(ctx, group, expectedRepoId, memberId)
}

func (self *testPresenceMail) removeGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	self.bounds.note(ctx, "out")
	return self.testMailBackend.removeGroupMember(ctx, group, expectedRepoId, memberId)
}

func (self *testPresenceMail) deleteAddress(ctx context.Context, localPart string, expectedRepoId sidecar.Id) error {
	self.bounds.note(ctx, "delete")
	return self.testMailBackend.deleteAddress(ctx, localPart, expectedRepoId)
}

func (self *testPresenceMail) adminInbox(ctx context.Context) (*sidecarMailBookAdminInbox, error) {
	return &sidecarMailBookAdminInbox{}, nil
}

func (self *testPresenceMail) createAdminInbox(ctx context.Context) (*SidecarAlias, error) {
	self.bounds.note(ctx, "admin inbox")
	return &SidecarAlias{Address: "admin@synthetic.example", Kind: "admin"}, nil
}

// Turning mail on, taking its receiving over and every change of a group sign statements, and each leaves the person's
// time for the check beside the call's, a group's every member theirs; a read and an address's removal, which sign none,
// do not.
func TestSidecarMailSignaturesWaitForThePerson(t *testing.T) {
	if settings := defaultSidecarMailSettings(); settings.PresenceTimeout <= 60*time.Second {
		t.Fatalf("the daemon's prompt alone waits 60 s, the app's mail %v", settings.PresenceTimeout)
	}
	repoId, memberId := sidecar.NewId(), sidecar.NewId()
	backend := &testPresenceMail{
		testMailBackend: &testMailBackend{createdGroupRepoId: repoId},
		bounds:          &testPresenceBounds{left: map[string]time.Duration{}},
	}
	mail := newTestSidecarMail(t, backend)
	callTimeout := mail.settings.CallTimeout
	for name, act := range map[string]func(callback SidecarResultCallback){
		"enable": mail.EnableNetworkMail, "receive": mail.ReceiveNetworkMailHere, "state": mail.GetNetworkMailState,
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		act(callback)
		if result, err := callback.await(t); err != nil || result == nil || !result.Ok {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
	}
	book := mail.Book()
	member := `"member_id":"` + memberId.String() + `"`
	group := `"group":"crew","expected_repo_id":"` + repoId.String() + `"`
	members := `"member_ids":["` + memberId.String() + `","` + sidecar.NewId().String() + `","` + sidecar.NewId().String() + `"]`
	for name, act := range map[string]func() (string, error){
		"group":       func() (string, error) { return book.CreateGroup(`{"local_part":"crew"}`) },
		"add":         func() (string, error) { return book.AddGroupMembers(`{` + group + `,` + members + `}`) },
		"out":         func() (string, error) { return book.RemoveGroupMember(`{` + group + `,` + member + `}`) },
		"admin inbox": book.CreateAdminInbox,
		"delete":      func() (string, error) { return book.DeleteAddress(`{"local_part":"synthetic"}`) },
	} {
		answerJson, err := act()
		answer := &sidecarMailBookAnswer{}
		if err != nil || json.Unmarshal([]byte(answerJson), answer) != nil || !answer.Ok {
			t.Errorf("%s: %s, %v", name, answerJson, err)
		}
	}
	backend.bounds.check(t, callTimeout, []string{"enable", "receive", "group", "add", "out", "admin inbox"}, []string{"state", "delete"})
	backend.bounds.check(t, 3*(callTimeout+mail.settings.PresenceTimeout)-callTimeout, []string{"add"}, nil)
}
