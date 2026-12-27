//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_sign_in_keys_test.go -- the key a Team signs in to its provider
// with: who may change it, that the first is made at once and a later one in two
// steps, and that a form with the key's method waits for one.

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"
)

func testTeamKeyIds(keys *SidecarTeamSignInKeys) []string {
	ids := []string{}
	for _, key := range keys.Keys.getAll() {
		ids = append(ids, key.StateId+" "+key.Id)
	}
	return ids
}

func (self *testTeamSignInSource) setKeys(keys ...SidecarTeamSignInKey) {
	self.move(func(facts *sidecarTeamFacts) {
		facts.signInFacts.keys = keys
		facts.signInFacts.keyUrl = "https://api.example/auth/sso/keys/team"
	}, false)
}

// The first key is made by one tap, which asks nothing, and a form with the
// key's method can be sent from then on. A refusal stays to be read.
func TestSidecarTeamSignInMakesTheFirstKey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		view := openTestTeamSignInView(t, ownerCtx, source)
		if keys := view.settled().Keys; keys.Shown || !keys.CanMake || keys.CanNew || keys.Url != "" || keys.ReasonId != "" {
			t.Fatalf("without a key: %+v", keys)
		}
		view.OpenConnect()
		id := view.settled().Form.Id
		view.SetIssuer(id, "https://login.example")
		view.SetClientId(id, "client")
		view.SetAuth(id, SidecarTeamAuthPrivateKeyJwt)
		if form := view.settled().Form; !form.NeedsKey || form.NeedsSecret || form.CanSend {
			t.Fatalf("the form without a key: %+v", form)
		}
		view.Connect(id)
		if view.settled(); len(source.connected) != 0 {
			t.Fatal("a provider was connected that the Team can't sign in to")
		}

		source.set(func(*testTeamSource) {
			source.changeErr = &sidecarTeamError{code: "key_unavailable", message: "This server makes no sign-in keys."}
		})
		view.MakeKey()
		if change := view.settled().Change; change == nil || change.ActId != SidecarTeamSignInMakeKey || change.StateId != SidecarTeamStepFailed || change.ErrorMessage == "" {
			t.Fatalf("a refused key: %+v", change)
		}
		view.CloseChange(view.settled().Change.Id)
		source.set(func(*testTeamSource) { source.changeErr = nil })
		view.MakeKey()
		if change := view.settled().Change; change != nil {
			t.Fatalf("a made key leaves something to close: %+v", change)
		}
		if want := []string{"make key, next false", "make key, next false"}; !slices.Equal(source.changes, want) {
			t.Fatalf("sent %q", source.changes)
		}

		source.setKeys(SidecarTeamSignInKey{Id: "a", StateId: SidecarTeamKeyUsed, Pem: "public"})
		snapshot := view.settled()
		if keys := snapshot.Keys; !keys.Shown || keys.CanMake || !keys.CanNew || keys.Url == "" || !snapshot.Form.CanSend {
			t.Fatalf("with a key: %+v, form %+v", keys, snapshot.Form)
		}
		// a second first key is never asked for
		view.MakeKey()
		if view.settled(); len(source.changes) != 2 {
			t.Fatalf("sent %q", source.changes)
		}
		view.Connect(id)
		if form := view.settled().Form; form.StateId != SidecarTeamStepDone || !slices.Equal(source.connected, []string{"https://login.example client private_key_jwt "}) {
			t.Fatalf("connected: %+v after %q", form, source.connected)
		}
	})
}

// A new key is asked for and made beside the used one, and the switch to it is
// asked for alone, with a warning while the key is new.
func TestSidecarTeamSignInRenewsTheKeyInTwoSteps(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInSource()
		used := SidecarTeamSignInKey{Id: "a", StateId: SidecarTeamKeyUsed}
		next := SidecarTeamSignInKey{Id: "b", StateId: SidecarTeamKeyNext, MadeMillis: time.Now().Add(-time.Hour).UnixMilli()}
		past := SidecarTeamSignInKey{Id: "z", StateId: SidecarTeamKeyPast, EndMillis: time.Now().Add(time.Hour).UnixMilli()}
		source.setKeys(used, past)
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenUseKey("a")
		view.OpenUseKey("z")
		if change := view.settled().Change; change != nil {
			t.Fatalf("a key that doesn't wait is used: %+v", change)
		}
		view.OpenNewKey()
		change := view.settled().Change
		if change == nil || change.ActId != SidecarTeamSignInNewKey || change.StateId != SidecarTeamStepConfirm || len(source.changes) != 0 {
			t.Fatalf("a new key: %+v after %q", change, source.changes)
		}
		view.ConfirmChange(change.Id)
		view.CloseChange(view.settled().Change.Id)

		source.setKeys(used, next, past)
		keys := view.settled().Keys
		if keys.CanNew || !reflect.DeepEqual(testTeamKeyIds(keys), []string{"used a", "next b", "past z"}) {
			t.Fatalf("beside each other: %q, %+v", testTeamKeyIds(keys), keys)
		}
		for _, key := range keys.Keys.getAll() {
			if key.CanUse != (key.Id == "b") {
				t.Errorf("%s can be used: %t", key.Id, key.CanUse)
			}
		}
		view.OpenNewKey()
		if change := view.settled().Change; change != nil {
			t.Fatalf("a second new key: %+v", change)
		}
		view.OpenUseKey("b")
		if change = view.settled().Change; change == nil || !change.KeyFresh {
			t.Fatalf("a key of an hour: %+v", change)
		}
		view.CloseChange(change.Id)
		next.MadeMillis = time.Now().Add(-25 * time.Hour).UnixMilli()
		source.setKeys(used, next)
		view.settled()
		view.OpenUseKey("b")
		if change = view.settled().Change; change == nil || change.KeyFresh {
			t.Fatalf("a key of a day: %+v", change)
		}
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepDone {
			t.Fatalf("used: %+v", change)
		}
		if want := []string{"make key, next true", "use key b"}; !slices.Equal(source.changes, want) {
			t.Fatalf("sent %q", source.changes)
		}
	})
}

// An Admin reads the keys and changes none, and nobody else sees them.
func TestSidecarTeamSignInKeysForEachRole(t *testing.T) {
	for role, want := range map[string]struct {
		count  int
		reason string
	}{
		SidecarTeamRoleOwner:   {2, ""},
		SidecarTeamRoleAdmin:   {2, SidecarTeamNotRole},
		SidecarTeamRoleItAdmin: {0, SidecarTeamNotRole},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamSignInSource()
			source.setKeys(SidecarTeamSignInKey{Id: "a", StateId: SidecarTeamKeyUsed}, SidecarTeamSignInKey{Id: "b", StateId: SidecarTeamKeyNext})
			source.move(func(facts *sidecarTeamFacts) { facts.standing.role = role }, false)
			view := openTestTeamSignInView(t, ownerCtx, source)
			keys := view.settled().Keys
			if keys.Keys.Len() != want.count || keys.ReasonId != want.reason {
				t.Errorf("%s: %+v", role, keys)
			}
			if role == SidecarTeamRoleOwner {
				return
			}
			view.MakeKey()
			view.OpenNewKey()
			view.OpenUseKey("b")
			snapshot := view.settled()
			if snapshot.Change != nil || len(source.changes) != 0 || snapshot.Keys.CanMake || snapshot.Keys.CanNew ||
				slices.ContainsFunc(snapshot.Keys.Keys.getAll(), func(key *SidecarTeamSignInKey) bool { return key.CanUse }) {
				t.Errorf("%s changes the keys: %+v after %q", role, snapshot.Keys, source.changes)
			}
		})
	}
}

// The keys of a settings read are taken whole or not at all, and an address
// that isn't https is no address for a provider.
func TestSidecarTeamIdpReadsItsKeys(t *testing.T) {
	made, end := time.UnixMilli(1_800_000_000_000), time.UnixMilli(1_800_000_100_000)
	key := func(state string, madeAfter time.Duration) *sidecarTeamIdpKey {
		at := made.Add(madeAfter)
		return &sidecarTeamIdpKey{KeyId: NewId(), State: state, CreateTime: &at, Pem: "public " + state}
	}
	used, next, older, newer, unknown := key("used", time.Hour), key("next", 2*time.Hour), key("past", 0), key("past", time.Minute), key("future", 0)
	older.EndTime = &end
	url := "https://api.example/auth/sso/keys/team"
	idp := &sidecarTeamIdp{}
	if !idp.readKeys([]*sidecarTeamIdpKey{older, next, unknown, used, newer}, url) || idp.KeyUrl != url {
		t.Fatal("the keys were not read")
	}
	rows := sidecarTeamKeyFactsOf(idp.Keys)
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, row.Id)
	}
	if want := []string{used.KeyId.String(), next.KeyId.String(), newer.KeyId.String(), older.KeyId.String()}; !slices.Equal(ids, want) {
		t.Fatalf("the order: %q, want %q", ids, want)
	}
	if rows[3].EndMillis != end.UnixMilli() || rows[0].EndMillis != 0 || rows[0].Pem != "public used" {
		t.Fatalf("the rows: %+v", rows)
	}
	noPem, noTime := key("used", 0), key("used", 0)
	noPem.Pem, noTime.CreateTime = "", nil
	for name, c := range map[string]struct {
		keys []*sidecarTeamIdpKey
		url  string
	}{
		"twice":      {[]*sidecarTeamIdpKey{used, used}, url},
		"no text":    {[]*sidecarTeamIdpKey{noPem}, url},
		"no time":    {[]*sidecarTeamIdpKey{noTime}, url},
		"no key":     {[]*sidecarTeamIdpKey{nil}, url},
		"no address": {[]*sidecarTeamIdpKey{used}, ""},
		"http":       {[]*sidecarTeamIdpKey{used}, "http://api.example/auth/sso/keys/team"},
	} {
		if (&sidecarTeamIdp{}).readKeys(c.keys, c.url) {
			t.Errorf("%s: read", name)
		}
	}
	if !(&sidecarTeamIdp{}).readKeys(nil, "") {
		t.Error("a team without keys is refused")
	}
}
