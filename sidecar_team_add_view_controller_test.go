//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_team_add_view_controller_test.go -- the ways into the Team over a
// source a test sets: what each role is offered, what a form may send, that it is
// sent once, and that what it made is given once and does not outlive its screen.

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type testTeamAddSource struct {
	*testTeamSource
	added   []sidecarTeamAsked
	made    func() *sidecarTeamMade
	addErr  error
	ended   []string
	endErr  error
	stillIn bool

	tags     []*sidecarTeamKeyRole
	tagsErr  error
	tagReads int
	notIn    string
}

func (self *testTeamAddSource) letsInReason(ctx context.Context) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.notIn
}

func (self *testTeamAddSource) keyRoles(ctx context.Context) ([]*sidecarTeamKeyRole, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.tagReads += 1
	return self.tags, self.tagsErr
}

func newTestTeamAddSource() *testTeamAddSource {
	self := &testTeamAddSource{
		testTeamSource: newTestTeamSource(),
		made: func() *sidecarTeamMade {
			return &sidecarTeamMade{secret: newSidecarTeamSecret([]byte("made once")), expireMillis: 5000}
		},
	}
	self.now.authKeyFacts = []sidecarTeamAuthKeyFact{
		{id: "own", mine: true, uses: 1, maxUses: 10, expireMillis: 9000},
		{id: "other", uses: 0, maxUses: 1, ephemeral: true, tagCount: 2},
	}
	self.now.oauthClientFacts = []sidecarTeamOauthClientFact{{id: "ci", clientId: "client", scopes: []string{SidecarTeamScopeDevices}}}
	return self
}

func (self *testTeamAddSource) add(ctx context.Context, asked *sidecarTeamAsked) (*sidecarTeamMade, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.added = append(self.added, *asked)
	if self.addErr != nil {
		return nil, self.addErr
	}
	return self.made(), nil
}

func (self *testTeamAddSource) end(ctx context.Context, way string, id string, delegationId string) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if delegationId != "" {
		id += "+" + delegationId
	}
	self.ended = append(self.ended, way+"/"+id)
	return self.stillIn, self.endErr
}

type testTeamAddListener func()

func (self testTeamAddListener) TeamAddChanged() {
	self()
}

type testTeamAddView struct {
	*SidecarTeamAddViewController
	t      *testing.T
	source *testTeamAddSource
	member *testTeamMember
	app    *sidecarTestApp[SidecarTeamAddSnapshot]
}

func openTestTeamAddView(t *testing.T, ownerCtx context.Context, source *testTeamAddSource) *testTeamAddView {
	t.Helper()
	self := &testTeamAddView{t: t, source: source, member: &testTeamMember{}}
	self.SidecarTeamAddViewController = newSidecarTeamAddViewController(ownerCtx, source, self.member, defaultSidecarTeamAddSettings())
	self.app = &sidecarTestApp[SidecarTeamAddSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamAddSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamAddListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testTeamAddView) ways() string {
	ways := []string{}
	for _, way := range self.GetSnapshot().Ways.getAll() {
		if way.ReasonId == "" {
			ways = append(ways, way.Id)
		} else {
			ways = append(ways, way.Id+":"+way.ReasonId)
		}
	}
	return strings.Join(ways, " ")
}

// The form as it is once every action before was made.
func (self *testTeamAddView) form() *SidecarTeamAddForm {
	self.t.Helper()
	sidecarViewSettle()
	return self.GetSnapshot().Form
}

func (self *testTeamAddView) open(way string) int64 {
	self.t.Helper()
	self.OpenForm(way)
	form := self.form()
	if form == nil || form.WayId != way || form.StateId != SidecarTeamStepEdit {
		self.t.Fatalf("%s opened as %+v", way, form)
	}
	return form.Id
}

// Each role is offered its own ways, and sees its own lists.
func TestSidecarTeamAddOffersWhatTheRoleHas(t *testing.T) {
	keys := "qr_code auth_key mdm_profile"
	for role, ways := range map[string]string{
		SidecarTeamRoleOwner:   "invite " + keys + " oauth_client identity_provider waiting",
		SidecarTeamRoleAdmin:   "invite " + keys + " oauth_client identity_provider waiting",
		SidecarTeamRoleItAdmin: keys + " waiting",
		SidecarTeamRoleMember:  keys + " waiting",
	} {
		t.Run(role, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamAddSource()
				source.now.standing.role = role
				view := openTestTeamAddView(t, ownerCtx, source)
				if view.ways() != ways {
					t.Fatalf("offers %s, want %s", view.ways(), ways)
				}
				manages := role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin
				snapshot := view.GetSnapshot()
				if (snapshot.OauthClients.Len() == 1) != manages || (snapshot.OauthClientsRead.State == SidecarReadNotAllowed) == manages {
					t.Fatalf("%d clients, %+v", snapshot.OauthClients.Len(), snapshot.OauthClientsRead)
				}
				own, other := snapshot.AuthKeys.getAll()[0], snapshot.AuthKeys.getAll()[1]
				if own.RevokeReasonId != "" || (other.RevokeReasonId == "") != manages {
					t.Fatalf("ends own %q, another's %q", own.RevokeReasonId, other.RevokeReasonId)
				}
				if !manages {
					view.OpenForm(SidecarTeamWayInvite)
					view.OpenEnd(SidecarTeamWayAuthKey, "other")
					if view.form() != nil || view.GetSnapshot().End != nil {
						t.Fatal("a form opened for a role that has it not")
					}
				}
			})
		})
	}
}

// An invitation is sent as the server takes it, to an address that can be one,
// and its text is given once.
func TestSidecarTeamAddInvites(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayInvite)
		if form := view.form(); form.RoleId != SidecarTeamRoleMember || form.ExpireDays != 7 || form.Roles.Len() != 7 || form.CanSend || form.EmailErrorId != "" {
			t.Fatalf("begins as %+v", form)
		}
		for _, email := range []string{"", "someone", "@example.invalid", "someone@", "some one@example.invalid", strings.Repeat("a", 250) + "@b.invalid"} {
			view.SetEmail(id, email)
			view.Send(id)
			if form := view.form(); form.CanSend || form.EmailErrorId != "" || len(source.added) != 0 {
				t.Fatalf("%q: %+v", email, form)
			}
		}
		// what is wrong is said once the person left the field
		view.LeaveEmail(id)
		if form := view.form(); form.EmailErrorId != SidecarTeamFieldInvalid {
			t.Fatalf("after the field was left: %+v", form)
		}
		view.SetEmail(id, " Someone@Example.invalid ")
		view.SetRole(id, SidecarTeamRoleAuditor)
		view.SetRole(id, "future_role")
		view.SetExpireDays(id, 90)
		if form := view.form(); !form.CanSend || form.ExpireDays != 30 || form.RoleId != SidecarTeamRoleAuditor || form.EmailErrorId != "" {
			t.Fatalf("filled in: %+v", form)
		}
		view.Send(id)
		view.Send(id)
		form := view.form()
		want := []sidecarTeamAsked{{way: SidecarTeamWayInvite, email: "someone@example.invalid", role: SidecarTeamRoleAuditor, expireDays: 30}}
		if !reflect.DeepEqual(source.added, want) || form.StateId != SidecarTeamStepDone || form.Secret != "made once" || form.ExpireMillis != 5000 {
			t.Fatalf("sent %+v: %+v", source.added, form)
		}
		if source.refreshCount != 1 {
			t.Fatalf("%d reads of the lists", source.refreshCount)
		}
		view.Send(id)
		view.SetEmail(id, "another@example.invalid")
		if form := view.form(); len(source.added) != 1 || form.StateId != SidecarTeamStepDone {
			t.Fatalf("a form that is done was sent again: %+v", form)
		}
	})
}

// A key asks for uses in the server's range, a code is for one device, and what
// cannot be made yet says so.
func TestSidecarTeamAddKeys(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		for uses, errorId := range map[int64]string{0: SidecarTeamFieldEmpty, -1: SidecarTeamFieldInvalid, 1000001: SidecarTeamFieldInvalid, 1000000: "", 1: ""} {
			view.SetUses(id, uses)
			if form := view.form(); form.UsesErrorId != errorId || form.CanSend != (errorId == "") {
				t.Fatalf("%d uses: %+v", uses, form)
			}
		}
		view.SetUses(id, 10)
		view.SetExpireSeconds(id, 1)
		if form := view.form(); form.ExpireSeconds != 300 || form.MaxExpireSeconds != 90*24*60*60 || form.PreApproved || form.PreApprovedReasonId != SidecarTeamKeyNeedsRole {
			t.Fatalf("the shortest: %+v", form)
		}
		view.SetExpireSeconds(id, 1<<40)
		view.SetEphemeral(id, true)
		view.Send(id)
		view.form()
		code := view.open(SidecarTeamWayQrCode)
		view.SetUses(code, 10)
		view.Send(code)
		view.form()
		want := []sidecarTeamAsked{
			{way: SidecarTeamWayAuthKey, uses: 10, expireSeconds: 90 * 24 * 60 * 60, ephemeral: true},
			{way: SidecarTeamWayQrCode, uses: 1, expireSeconds: 24 * 60 * 60},
		}
		if !reflect.DeepEqual(source.added, want) {
			t.Fatalf("sent %+v", source.added)
		}
	})
}

// A person who closed the prompt of a key that lets devices in is back in the form as
// they filled it in. Any other reason is said by its id, and an edit ends it.
func TestSidecarTeamAddKeyWithoutTheUnlock(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		view.SetUses(id, 7)
		for _, refused := range []struct {
			err     *sidecarTeamError
			stateId string
			errorId string
		}{
			{err: &sidecarTeamError{code: sidecarTeamViewNotUnlocked}, stateId: SidecarTeamStepEdit},
			{err: &sidecarTeamError{code: SidecarUnlockNoDisplay}, stateId: SidecarTeamStepFailed, errorId: SidecarUnlockNoDisplay},
			{err: &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNoPasscode}, stateId: SidecarTeamStepFailed, errorId: SidecarTeamErrorPresence},
		} {
			source.stateLock.Lock()
			source.addErr = refused.err
			source.stateLock.Unlock()
			view.Send(id)
			if form := view.form(); form.Id != id || form.StateId != refused.stateId || form.ErrorId != refused.errorId || form.PresenceId != refused.err.presenceId || form.Uses != 7 {
				t.Fatalf("%s: %+v", refused.err.code, form)
			}
		}
		view.SetUses(id, 8)
		if form := view.form(); form.StateId != SidecarTeamStepEdit || form.ErrorId != "" || form.PresenceId != "" || !form.CanSend {
			t.Fatalf("after an edit: %+v", form)
		}
	})
}

// Who may tag a key chooses among the roles that are theirs to give, and anyone
// else's key is for their own devices.
func TestSidecarTeamAddGivesAKeyARole(t *testing.T) {
	database := &sidecarTeamKeyRole{key: "tag:db", name: "db", tagId: "00112233445566778899aabbccddeeff", owned: true}
	spare := &sidecarTeamKeyRole{key: "tag:spare", name: "spare", tagId: "ffeeddccbbaa99887766554433221100"}
	for role, offered := range map[string][]string{
		SidecarTeamRoleOwner: {"tag:db", "tag:spare"}, SidecarTeamRoleNetworkAdmin: {"tag:db"}, SidecarTeamRoleMember: {},
	} {
		t.Run(role, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamAddSource()
				source.now.standing.role = role
				source.tags = []*sidecarTeamKeyRole{database, spare}
				view := openTestTeamAddView(t, ownerCtx, source)
				id := view.open(SidecarTeamWayAuthKey)
				form, keys := view.form(), []string{}
				for _, choice := range form.KeyRoles.getAll() {
					keys = append(keys, choice.Key)
				}
				none := len(offered) == 0
				if !slices.Equal(keys, offered) || form.KeyRole != nil || (form.KeyRoleReasonId == SidecarTeamNotRole) != none || (source.tagReads == 0) != none {
					t.Fatalf("offers %q, reason %q, after %d reads", keys, form.KeyRoleReasonId, source.tagReads)
				}
				// a role that is not offered is not taken
				view.SetKeyRole(id, "tag:none")
				if len(offered) < 2 {
					view.SetKeyRole(id, "tag:spare")
				}
				if form := view.form(); form.KeyRole != nil {
					t.Fatalf("took %+v", form.KeyRole)
				}
				view.SetKeyRole(id, "tag:db")
				view.Send(id)
				sidecarViewSettle()
				if len(source.added) != 1 || (source.added[0].keyRole == database) == none || none && source.added[0].keyRole != nil {
					t.Fatalf("made %+v", source.added)
				}
			})
		})
	}
}

// A policy that can't be told offers no role and says why, and the person's own key
// can be made; a code has no role at all.
func TestSidecarTeamAddKeyRolesUntold(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		source.tagsErr = &sidecarTeamError{code: SidecarTeamAccessNotHeld}
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		if form := view.form(); form.KeyRoleReasonId != SidecarTeamAccessNotHeld || form.KeyRoles.Len() != 0 || !form.CanSend {
			t.Fatalf("offers %d, reason %q, can send %t", form.KeyRoles.Len(), form.KeyRoleReasonId, form.CanSend)
		}
		view.CloseForm(id)
		view.open(SidecarTeamWayQrCode)
		if form := view.form(); form.KeyRoles.Len() != 0 || form.KeyRoleReasonId != "" || source.tagReads != 1 {
			t.Fatalf("a code offers %d roles, reason %q, after %d reads", form.KeyRoles.Len(), form.KeyRoleReasonId, source.tagReads)
		}
	})
}

// A client has at least one scope, and all of them stands alone.
func TestSidecarTeamAddOauthClient(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayOauthClient)
		chosen := func() string {
			return strings.Join(view.form().ChosenScopes.getAll(), " ")
		}
		if view.form().CanSend {
			t.Fatal("a client with no scope can be made")
		}
		view.SetScope(id, SidecarTeamScopeLogs, true)
		view.SetScope(id, SidecarTeamScopeDevices, true)
		view.SetScope(id, "future", true)
		if chosen() != "devices:core logs:read" {
			t.Fatalf("chose %q", chosen())
		}
		view.SetScope(id, SidecarTeamScopeAll, true)
		if chosen() != "all" {
			t.Fatalf("chose %q", chosen())
		}
		view.SetScope(id, SidecarTeamScopePolicy, true)
		if chosen() != "policy:read" {
			t.Fatalf("chose %q", chosen())
		}
		view.SetScope(id, SidecarTeamScopePolicy, false)
		if chosen() != "" || view.form().CanSend {
			t.Fatalf("chose %q", chosen())
		}
	})
}

// A refusal keeps what was typed and can be sent again, and an answer that was
// lost cannot.
func TestSidecarTeamAddIsSentOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		source.addErr = &sidecarTeamError{code: SidecarTeamErrorLimited, retryAfterMillis: 1500}
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayInvite)
		view.SetEmail(id, "someone@example.invalid")
		view.Send(id)
		if form := view.form(); form.StateId != SidecarTeamStepFailed || form.ErrorId != SidecarTeamErrorLimited || form.RetryAfterSeconds != 2 ||
			form.Email != "someone@example.invalid" || !form.CanSend {
			t.Fatalf("after a refusal: %+v", form)
		}
		source.set(func(*testTeamSource) { source.addErr = &sidecarTeamError{code: SidecarTeamErrorUnknown} })
		view.Send(id)
		if form := view.form(); form.ErrorId != SidecarTeamErrorUnknown || form.CanSend {
			t.Fatalf("after an answer that was lost: %+v", form)
		}
		view.SetEmail(id, "other@example.invalid")
		view.Send(id)
		if form := view.form(); len(source.added) != 2 || form.Email != "someone@example.invalid" || source.refreshCount != 2 {
			t.Fatalf("%d sent: %+v", len(source.added), form)
		}
	})
}

// Without a connection what is typed stays, and nothing is sent.
func TestSidecarTeamAddKeepsWhatIsTypedOffline(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		source.now.seatsUsed = 10
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayInvite)
		view.SetEmail(id, "someone@example.invalid")
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		view.Send(id)
		if form := view.form(); len(source.added) != 0 || form == nil || form.Email == "" || form.CanSend || form.SendReasonId != SidecarTeamNotOffline || !form.SeatsFull {
			t.Fatalf("offline: %+v", form)
		}
		view.Stop()
		view.Start()
		if form := view.form(); form == nil || form.Email != "someone@example.invalid" {
			t.Fatalf("what was typed did not stay: %+v", form)
		}
		source.move(func(facts *sidecarTeamFacts) {
			facts.standing.offline, facts.standing.role = false, SidecarTeamRoleMember
		}, false)
		if form := view.form(); form != nil {
			t.Fatalf("the form outlived the role: %+v", form)
		}
	})
}

// What was made goes with the form and with the screen, bytes and all, and an
// answer that comes while the screen is hidden is there when it is back.
func TestSidecarTeamAddForgetsWhatItMade(t *testing.T) {
	for name, leave := range map[string]func(view *testTeamAddView, id int64){
		"closed": func(view *testTeamAddView, id int64) { view.CloseForm(id) },
		"hidden": func(view *testTeamAddView, id int64) { view.Stop() },
		"gone":   func(view *testTeamAddView, id int64) { view.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamAddSource()
				secret := []byte("made once")
				source.made = func() *sidecarTeamMade { return &sidecarTeamMade{secret: newSidecarTeamSecret(secret)} }
				view := openTestTeamAddView(t, ownerCtx, source)
				id := view.open(SidecarTeamWayAuthKey)
				view.Send(id)
				if view.form().Secret != "made once" {
					t.Fatal("it was not given")
				}
				leave(view, id)
				sidecarViewSettle()
				if view.GetSnapshot().Form != nil || strings.Trim(string(secret), "\x00") != "" {
					t.Fatalf("the secret stayed: %q", secret)
				}
			})
		})
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.Send(id)
		view.CloseForm(id)
		sidecarViewSettle()
		view.Stop()
		close(hold)
		sidecarViewSettle()
		view.Start()
		if form := view.form(); form == nil || form.Secret != "made once" || len(source.added) != 1 {
			t.Fatalf("made while the screen was hidden: %+v", form)
		}
	})
}

// A key is ended once it was confirmed, and says when a copy still admits.
func TestSidecarTeamAddEndsAKey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		source.stillIn = true
		view := openTestTeamAddView(t, ownerCtx, source)
		view.OpenEnd(SidecarTeamWayAuthKey, "unknown")
		sidecarViewSettle()
		if view.GetSnapshot().End != nil {
			t.Fatal("a key that is not listed was offered")
		}
		view.OpenEnd(SidecarTeamWayAuthKey, "own")
		sidecarViewSettle()
		first := view.GetSnapshot().End
		view.CancelEnd(first.Id)
		view.ConfirmEnd(first.Id)
		view.OpenEnd(SidecarTeamWayAuthKey, "other")
		sidecarViewSettle()
		end := view.GetSnapshot().End
		if len(source.ended) != 0 || end.StateId != SidecarTeamStepConfirm || end.TargetId != "other" {
			t.Fatalf("ended %v: %+v", source.ended, end)
		}
		view.ConfirmEnd(end.Id)
		view.ConfirmEnd(end.Id)
		sidecarViewSettle()
		end = view.GetSnapshot().End
		if !reflect.DeepEqual(source.ended, []string{"auth_key/other"}) || end.StateId != SidecarTeamStepDone || !end.KeyStillAdmits {
			t.Fatalf("ended %v: %+v", source.ended, end)
		}
	})
}

// A list that could not be read says so by itself, and keeps what it held.
func TestSidecarTeamAddListsFailApart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		source.read(func(facts *sidecarTeamFacts) {
			facts.authKeys, facts.authKeyFacts = sidecarTeamCount{}, nil
			facts.unread = map[string]*sidecarTeamError{sidecarTeamViewAuthKeys: {code: SidecarTeamErrorFailed}}
		})
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.AuthKeysRead.State != SidecarReadContent || snapshot.AuthKeysRead.Stale == SidecarStaleNone || snapshot.AuthKeys.Len() != 2 ||
			snapshot.OauthClientsRead.Stale != SidecarStaleNone || snapshot.Read.Stale != SidecarStaleNone {
			t.Fatalf("keys %+v, clients %+v", snapshot.AuthKeysRead, snapshot.OauthClientsRead)
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.authKeys, facts.authKeyFacts = sidecarTeamCount{known: true}, nil
		})
		sidecarViewSettle()
		if read := view.GetSnapshot().AuthKeysRead; read.State != SidecarReadEmpty {
			t.Fatalf("no keys: %+v", read)
		}
	})
}
