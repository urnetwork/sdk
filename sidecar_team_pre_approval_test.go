//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"strings"
	"testing"
)

// A key lets its devices in only with a role that its maker owns, on a network whose storage others can join. Without
// one of them the switch says why and takes no yes, and it goes off as the role goes.
func TestSidecarTeamKeyLetsDevicesIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		owned := &sidecarTeamKeyRole{key: "tag:db", name: "db", tagId: "00112233445566778899aabbccddeeff", owned: true}
		source.tags = []*sidecarTeamKeyRole{owned, {key: "tag:spare", name: "spare", tagId: "ffeeddccbbaa99887766554433221100"}}
		source.made = func() *sidecarTeamMade {
			return &sidecarTeamMade{secret: newSidecarTeamSecret([]byte("made once")), nameUnsaved: true}
		}
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		is := func(when string, on bool, reasonId string) {
			t.Helper()
			if form := view.form(); form.PreApproved != on || form.PreApprovedReasonId != reasonId {
				t.Fatalf("%s: on %t, reason %q", when, form.PreApproved, form.PreApprovedReasonId)
			}
		}
		view.SetPreApproved(id, true)
		is("without a role", false, SidecarTeamKeyNeedsRole)
		view.SetKeyRole(id, "tag:spare")
		view.SetPreApproved(id, true)
		is("with somebody else's role", false, SidecarTeamNotRole)
		view.SetKeyRole(id, "tag:db")
		view.SetPreApproved(id, true)
		is("with an own role", true, "")
		view.SetKeyRole(id, "tag:spare")
		is("after another role", false, SidecarTeamNotRole)
		view.SetKeyRole(id, "tag:db")
		view.SetPreApproved(id, true)
		view.SetKeyRole(id, "")
		is("after the role went", false, SidecarTeamKeyNeedsRole)

		view.SetKeyRole(id, "tag:db")
		view.SetPreApproved(id, true)
		view.SetKeyName(id, " CI runners ")
		view.Send(id)
		form := view.form()
		if len(source.added) != 1 || !source.added[0].preApproved || source.added[0].keyRole != owned || source.added[0].keyName != "CI runners" ||
			form.StateId != SidecarTeamStepDone || !form.NameUnsaved {
			t.Fatalf("made %+v: %+v", source.added, form)
		}

		// storage that no other device joins, and a code, which has no role
		source.set(func(*testTeamSource) { source.notIn = SidecarTeamKeyNoStorage })
		id = view.open(SidecarTeamWayMdmProfile)
		view.SetKeyRole(id, "tag:db")
		view.SetPreApproved(id, true)
		is("on storage of one device", false, SidecarTeamKeyNoStorage)
		view.open(SidecarTeamWayQrCode)
		is("a code", false, SidecarTeamKeyNeedsRole)
	})
}

// A key's name is one line of at most 64 signs, and an Owner or Admin gives it.
func TestSidecarTeamKeyNames(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		for name, errorId := range map[string]string{
			"": "", "  ": "", "Büro 2": "", strings.Repeat("ü", 64): "", strings.Repeat("a", 65): SidecarTeamRoleNameTooLong,
			"two\nlines": SidecarTeamRoleNameNotAllowed, "turned \u202e around": SidecarTeamRoleNameNotAllowed, "\xff": SidecarTeamRoleNameNotAllowed,
		} {
			view.SetKeyName(id, name)
			if form := view.form(); form.KeyName != name || form.KeyNameErrorId != errorId || form.KeyNameReasonId != "" || form.CanSend != (errorId == "") {
				t.Errorf("%q: error %q, reason %q, can send %t", name, form.KeyNameErrorId, form.KeyNameReasonId, form.CanSend)
			}
		}
		view.CloseForm(id)
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleNetworkAdmin }, false)
		id = view.open(SidecarTeamWayAuthKey)
		view.SetKeyName(id, "mine")
		if form := view.form(); form.KeyName != "" || form.KeyNameReasonId != SidecarTeamNotRole || !form.CanSend {
			t.Errorf("a Network admin names a key: %+v", form)
		}
	})
}

// The list says what each key is called and still lets in, and ending one ends that too, also where the server has the
// key no more. Nobody without such keys of their own sees that one.
func TestSidecarTeamKeyRowsThatLetDevicesIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		role := &sidecarTeamKeyRole{key: "tag:db", name: "db", tagId: "00112233445566778899aabbccddeeff", owned: true}
		source.tags = []*sidecarTeamKeyRole{role}
		source.now.authKeyFacts = []sidecarTeamAuthKeyFact{
			{id: "key", maxUses: 5, uses: 2, tagCount: 1, sidecarTeamKeyLetsIn: sidecarTeamKeyLetsIn{name: "CI\nrunners", tagIds: []string{role.tagId}, delegationId: "d1", admitsUntilMillis: 9000, letInLeft: 3}},
			{id: "gone", sidecarTeamKeyLetsIn: sidecarTeamKeyLetsIn{delegationId: "d2", admitsUntilMillis: 8000, letInLeft: 1, onlyAdmits: true}},
			{id: "plain", maxUses: 1},
		}
		view := openTestTeamAddView(t, ownerCtx, source)
		sidecarViewSettle()
		rows := view.GetSnapshot().AuthKeys.getAll()
		if len(rows) != 3 || strings.Contains(rows[0].Name, "\n") || rows[0].Role == nil || rows[0].Role.Name != "db" || !rows[0].PreApproved ||
			rows[0].AdmitsUntilMillis != 9000 || rows[0].LetInLeft != 3 || rows[0].OnlyAdmits || !rows[1].OnlyAdmits || rows[1].RevokeReasonId != "" ||
			rows[2].PreApproved || rows[2].Role != nil || rows[2].AdmitsUntilMillis != 0 {
			t.Fatalf("rows %+v, %+v, %+v", rows[0], rows[1], rows[2])
		}
		for _, id := range []string{"key", "gone", "plain"} {
			view.OpenEnd(SidecarTeamWayAuthKey, id)
			sidecarViewSettle()
			view.ConfirmEnd(view.GetSnapshot().End.Id)
			sidecarViewSettle()
		}
		if ended := strings.Join(source.ended, " "); ended != "auth_key/key+d1 auth_key/+d2 auth_key/plain" {
			t.Fatalf("ended %s", ended)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
		sidecarViewSettle()
		if rows := view.GetSnapshot().AuthKeys.getAll(); len(rows) != 2 {
			t.Errorf("a Member sees %d keys", len(rows))
		}
	})
}
