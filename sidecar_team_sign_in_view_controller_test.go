//go:build !ios_extension

package sdk

// sidecar_team_sign_in_view_controller_test.go -- a Team's identity provider and
// directory sync over a source a test sets: what is known, what may be sent, and
// that no secret stays.

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type testTeamSignInSource struct {
	*testTeamSource
	connected  []string
	connectErr error
	token      []byte
	synced     []string
	syncErr    error
	// each change of the sign-in sent
	changes   []string
	changeErr error
	// what a provider's removal does, and how often that was asked
	effect    *sidecarTeamProviderEffect
	planErr   error
	planCount int
}

func newTestTeamSignInSource() *testTeamSignInSource {
	self := &testTeamSignInSource{testTeamSource: newTestTeamSource(), token: []byte("sync token"), effect: &sidecarTeamProviderEffect{}}
	self.now.signInFacts = sidecarTeamSignInFacts{
		known: true, requiredKnown: true, required: true, syncKnown: true, syncOn: true,
		providers: []SidecarTeamProviderRow{{Id: "one", Issuer: "https://login.example", ClientId: "client", AuthId: SidecarTeamAuthClientSecret}},
	}
	return self
}

func (self *testTeamSignInSource) connectProvider(ctx context.Context, asked *sidecarTeamProviderAsked) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.connected = append(self.connected, strings.Join([]string{asked.issuer, asked.clientId, asked.auth, asked.secret.text()}, " "))
	return self.connectErr
}

func (self *testTeamSignInSource) newSyncToken(ctx context.Context) (*sidecarTeamSecret, string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.synced = append(self.synced, "token")
	if self.syncErr != nil {
		return nil, "", self.syncErr
	}
	return newSidecarTeamSecret(self.token), "https://api.example/scim", nil
}

func (self *testTeamSignInSource) changed(change string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changes = append(self.changes, change)
	return self.changeErr
}

func (self *testTeamSignInSource) renewSecret(ctx context.Context, providerId string, secret *sidecarTeamSecret) error {
	return self.changed("renew " + providerId + " " + secret.text())
}

func (self *testTeamSignInSource) planRemoveProvider(ctx context.Context, providerId string) (*sidecarTeamProviderEffect, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.planCount += 1
	if self.planErr != nil {
		return nil, self.planErr
	}
	return self.effect, nil
}

func (self *testTeamSignInSource) removeProvider(ctx context.Context, providerId string) (*sidecarTeamProviderEffect, error) {
	err := self.changed("remove " + providerId)
	return self.effect, err
}

func (self *testTeamSignInSource) setRequired(ctx context.Context, required bool) error {
	return self.changed("required " + strconv.FormatBool(required))
}

func (self *testTeamSignInSource) readmit(ctx context.Context, memberIds []string) (int, error) {
	return len(memberIds), self.changed("readmit " + strings.Join(memberIds, " "))
}

func (self *testTeamSignInSource) makeKey(ctx context.Context, next bool) error {
	return self.changed("make key, next " + strconv.FormatBool(next))
}

func (self *testTeamSignInSource) useKey(ctx context.Context, keyId string) error {
	return self.changed("use key " + keyId)
}

func (self *testTeamSignInSource) turnSyncOff(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.synced = append(self.synced, "off")
	return self.syncErr
}

type testTeamSignInListener func()

func (self testTeamSignInListener) TeamSignInChanged() {
	self()
}

type testTeamSignInView struct {
	*SidecarTeamSignInViewController
	source *testTeamSignInSource
	app    *sidecarTestApp[SidecarTeamSignInSnapshot]
}

func openTestTeamSignInView(t *testing.T, ownerCtx context.Context, source *testTeamSignInSource) *testTeamSignInView {
	t.Helper()
	self := &testTeamSignInView{source: source}
	self.SidecarTeamSignInViewController = newSidecarTeamSignInViewController(ownerCtx, source, &testTeamMember{}, defaultSidecarTeamSignInSettings())
	self.app = &sidecarTestApp[SidecarTeamSignInSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamSignInSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamSignInListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

// The snapshot once every action before was made.
func (self *testTeamSignInView) settled() *SidecarTeamSignInSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

// An Owner changes it, an Admin reads it, and nobody else sees it.
func TestSidecarTeamSignInForEachRole(t *testing.T) {
	for role, want := range map[string]struct {
		state  string
		reason string
	}{
		SidecarTeamRoleOwner:   {SidecarReadContent, ""},
		SidecarTeamRoleAdmin:   {SidecarReadContent, SidecarTeamNotRole},
		SidecarTeamRoleItAdmin: {SidecarReadNotAllowed, SidecarTeamNotRole},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamSignInSource()
			source.now.standing.role = role
			view := openTestTeamSignInView(t, ownerCtx, source)
			view.OpenConnect()
			view.OpenNewToken()
			snapshot := view.settled()
			if snapshot.Read.State != want.state || snapshot.ChangeReasonId != want.reason || (snapshot.GroupsReasonId == "") != (want.state == SidecarReadContent) {
				t.Fatalf("%s: %+v, %q, %q", role, snapshot.Read, snapshot.ChangeReasonId, snapshot.GroupsReasonId)
			}
			if (snapshot.Providers.Len() == 1) != (want.state == SidecarReadContent) || (snapshot.Form != nil) != (want.reason == "") || (snapshot.Sync != nil) != (want.reason == "") {
				t.Fatalf("%s sees %+v", role, snapshot)
			}
		})
	}
}

// What was not read is not known: it is told neither as off nor as absent.
func TestSidecarTeamSignInUnknownIsNotOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		source.now.signInFacts = sidecarTeamSignInFacts{}
		source.now.unread = map[string]*sidecarTeamError{sidecarTeamViewSettings: {code: SidecarTeamErrorUnavailable}}
		view := openTestTeamSignInView(t, ownerCtx, source)
		snapshot := view.settled()
		if snapshot.Read.State != SidecarReadFailed || snapshot.SyncKnown || snapshot.RequiredKnown {
			t.Fatalf("snapshot %+v, %+v", snapshot, snapshot.Read)
		}
		// a sync that may be on is asked about as one that is
		view.OpenNewToken()
		if sync := view.settled().Sync; sync == nil || !sync.EndsToken {
			t.Fatalf("a new token: %+v", sync)
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.signInFacts = sidecarTeamSignInFacts{known: true, syncKnown: true}
		})
		if snapshot = view.settled(); snapshot.Read.State != SidecarReadEmpty || !snapshot.SyncKnown || snapshot.SyncOn {
			t.Fatalf("none connected: %+v, %+v", snapshot, snapshot.Read)
		}
		view.CloseSync(snapshot.Sync.Id)
		view.OpenTurnOff()
		if sync := view.settled().Sync; sync != nil {
			t.Fatalf("a sync that is off was offered to turn off: %+v", sync)
		}
	})
}

// A provider's address is held to what the server reads.
func TestSidecarTeamProviderAddresses(t *testing.T) {
	settings := defaultSidecarTeamSignInSettings()
	for issuer, want := range map[string]bool{
		"https://login.example":             true,
		"https://login.example/tenant/v2.0": true,
		"https://203.0.113.4":               true,
		"":                                  false,
		"login.example":                     false,
		"http://login.example":              false,
		"https://":                          false,
		"https://user@login.example":        false,
		"https://login.example?a=b":         false,
		"https://login.example#a":           false,
		"https://127.0.0.1":                 false,
		"https://10.0.0.1":                  false,
		"https://[::1]":                     false,
		"https://[fd00::1]":                 false,
		"https://" + strings.Repeat("a", 1024) + ".example": false,
	} {
		if settings.issuerGood(issuer) != want {
			t.Errorf("%q is good: %t", issuer, !want)
		}
	}
}

// A provider is connected once, with a secret no snapshot has and nothing keeps.
func TestSidecarTeamSignInConnects(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		source.connectErr = &sidecarTeamError{code: "refused", message: "Client secrets are not available yet."}
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenConnect()
		id := view.settled().Form.Id
		view.SetIssuer(id, "login.example")
		view.LeaveIssuer(id)
		view.SetClientId(id, "client")
		view.SetClientSecret(id, "typed")
		if form := view.settled().Form; form.IssuerErrorId != SidecarTeamFieldInvalid || form.CanSend || !form.HasSecret || !form.NeedsSecret {
			t.Fatalf("typed: %+v", form)
		}
		view.SetIssuer(id, " https://login.example ")
		if form := view.settled().Form; !form.CanSend || strings.Contains(sidecarTestJson(t, view.GetSnapshot()), "typed") {
			t.Fatalf("filled in: %+v", form)
		}
		view.Connect(id)
		view.Connect(id)
		form := view.settled().Form
		if form.StateId != SidecarTeamStepFailed || form.HasSecret || form.CanSend || form.Issuer != "https://login.example" ||
			!reflect.DeepEqual(source.connected, []string{"https://login.example client client_secret typed"}) {
			t.Fatalf("refused: %+v after %v", form, source.connected)
		}
		source.set(func(*testTeamSource) { source.connectErr = nil })
		source.move(func(facts *sidecarTeamFacts) {
			facts.signInFacts.keys = []SidecarTeamSignInKey{{Id: "key", StateId: SidecarTeamKeyUsed}}
		}, false)
		view.SetAuth(id, "future")
		view.SetAuth(id, SidecarTeamAuthPrivateKeyJwt)
		if form := view.settled().Form; form.NeedsSecret || !form.CanSend {
			t.Fatalf("with a key: %+v", form)
		}
		view.Connect(id)
		if form := view.settled().Form; form.StateId != SidecarTeamStepDone || source.connected[1] != "https://login.example client private_key_jwt " || source.refreshCount != 2 {
			t.Fatalf("connected: %+v after %v", form, source.connected)
		}
	})
}

// The secret that was typed goes with the screen, and the rest of the form stays.
func TestSidecarTeamSignInForgetsWhatIsTyped(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenConnect()
		id := view.settled().Form.Id
		view.SetIssuer(id, "https://login.example")
		view.SetClientSecret(id, "typed")
		sidecarViewSettle()
		secret := view.current().form.asked.secret
		view.Stop()
		if secret.text() != "" {
			t.Fatal("the secret outlived its screen")
		}
		view.Start()
		if form := view.settled().Form; form == nil || form.HasSecret || form.Issuer != "https://login.example" {
			t.Fatalf("after the screen was hidden: %+v", form)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin }, false)
		if form := view.settled().Form; form != nil {
			t.Fatalf("the form outlived the role: %+v", form)
		}
	})
}

// A new token is confirmed, made once and given once, and turning the sync off
// is confirmed as well.
func TestSidecarTeamSignInSync(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenNewToken()
		sync := view.settled().Sync
		if sync.StateId != SidecarTeamStepConfirm || !sync.EndsToken || len(source.synced) != 0 {
			t.Fatalf("asked: %+v after %v", sync, source.synced)
		}
		view.ConfirmSync(sync.Id)
		view.ConfirmSync(sync.Id)
		sync = view.settled().Sync
		if sync.StateId != SidecarTeamStepDone || sync.Secret != "sync token" || sync.Url == "" || len(source.synced) != 1 {
			t.Fatalf("made: %+v after %v", sync, source.synced)
		}
		view.CloseSync(sync.Id)
		if sync := view.settled().Sync; sync != nil || strings.Trim(string(source.token), "\x00") != "" {
			t.Fatalf("the token stayed: %+v, %q", sync, source.token)
		}
		source.set(func(*testTeamSource) { source.syncErr = &sidecarTeamError{code: SidecarTeamErrorUnknown} })
		view.OpenTurnOff()
		view.ConfirmSync(view.settled().Sync.Id)
		sync = view.settled().Sync
		view.ConfirmSync(sync.Id)
		if sync.StateId != SidecarTeamStepFailed || sync.ErrorId != SidecarTeamErrorUnknown || !reflect.DeepEqual(source.synced, []string{"token", "off"}) {
			t.Fatalf("turned off: %+v after %v", sync, source.synced)
		}
	})
}

// A snapshot taken while the screen closes has the whole token or none of it.
func TestSidecarTeamSecretIsWholeOrGone(t *testing.T) {
	for range 200 {
		secret := newSidecarTeamSecret([]byte("made once"))
		done := make(chan string)
		go func() {
			done <- secret.text()
		}()
		secret.clear()
		if text := <-done; text != "" && text != "made once" {
			t.Fatalf("read %q", text)
		}
	}
	if newSidecarTeamSecret(nil).text() != "" {
		t.Fatal("no secret has a text")
	}
}
