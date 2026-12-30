//go:build !ios_extension && !js

package sdk

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

type testTeamRepairListener func()

func (self testTeamRepairListener) TeamRepairChanged() {
	self()
}

func testTeamRepairAnswer(required bool, done string, open string, refusal string) string {
	requiredText := "false"
	if required {
		requiredText = "true"
	}
	answer := `{"idp":{"connected":true,"sso_required":` + requiredText + `,"access_days":7,"providers":[
		{"idp_id":"` + teamTestIdpId + `","issuer":"https://login.example","client_id":"client","client_auth":"client_secret","used":true}]},"done":[` + done + `],"open":[` + open + `]`
	if refusal != "" {
		answer += `,"error":{"code":"` + refusal + `","message":"x"}`
	}
	return answer + `}`
}

// Opens the repair that a refused sign-in left in the Api.
func openTestTeamRepair(t *testing.T, ownerCtx context.Context, server *testTeamLoginServer) (*TeamRepairViewController, *Api) {
	t.Helper()
	server.t = t
	api := &Api{ctx: ownerCtx, apiUrl: "https://api.example"}
	api.setHttpPostRaw(server.post)
	if api.OpenTeamRepairViewController() != nil {
		t.Fatal("a repair opened that nobody gave")
	}
	api.setTeamRepair(&TeamRepair{NetworkName: "Example Team", ExpireMillis: time.Now().Add(10 * time.Minute).UnixMilli(), token: "repair-word"})
	view := api.OpenTeamRepairViewController()
	if view == nil || api.GetTeamRepair() != nil || api.OpenTeamRepairViewController() != nil {
		t.Fatal("the repair is not one page's alone")
	}
	app := &sidecarTestApp[TeamRepairSnapshot]{t: t, since: view.GetSnapshotSince, versionOf: func(snapshot *TeamRepairSnapshot) int64 { return snapshot.Version }}
	view.AddListener(testTeamRepairListener(app.changed))
	view.Start()
	sidecarViewSettle()
	return view, api
}

func testTeamRepairSettled(view *TeamRepairViewController) *TeamRepairSnapshot {
	time.Sleep(time.Second)
	return view.GetSnapshot()
}

// An Owner alone gives the provider a new secret, ends that everyone must use it,
// and signs in their own way. The word is in the calls' bodies and nowhere else.
func TestTeamRepairGivesANewSecret(t *testing.T) {
	const all = `"secret","remove","not_require"`
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/team-repair": {
			testTeamRepairAnswer(true, ``, all, ""),
			testTeamRepairAnswer(true, `"secret"`, `"remove","not_require"`, ""),
			testTeamRepairAnswer(false, `"secret","not_require"`, `"remove"`, ""),
		}}}
		view, _ := openTestTeamRepair(t, ownerCtx, server)
		snapshot := view.GetSnapshot()
		asked, byJwt, count := server.last()
		if snapshot.StateId != TeamRepairReady || snapshot.NetworkName != "Example Team" || !snapshot.Required || !snapshot.CanRenew || !snapshot.CanRemove || !snapshot.CanNotRequire ||
			snapshot.ReasonId != "" || snapshot.NextId != "" || snapshot.AccessDays != 7 || snapshot.Providers.Len() != 1 || count != 1 || byJwt != "" ||
			!reflect.DeepEqual(asked, map[string]any{"token": "repair-word", "action": "read"}) {
			t.Fatalf("read: %+v after %v", snapshot, asked)
		}
		view.OpenRenew(teamTestIdpId)
		id := testTeamRepairSettled(view).Change.Id
		view.SetNewSecret(id, "typed")
		if snapshot = testTeamRepairSettled(view); !snapshot.Change.CanSend || strings.Contains(sidecarTestJson(t, snapshot), "typed") || strings.Contains(sidecarTestJson(t, snapshot), "repair-word") {
			t.Fatalf("typed: %+v", snapshot.Change)
		}
		view.ConfirmChange(id)
		view.ConfirmChange(id)
		snapshot = testTeamRepairSettled(view)
		asked, _, count = server.last()
		if snapshot.Change.StateId != SidecarTeamStepDone || snapshot.NextId != TeamRepairNextTeam || snapshot.CanRenew || count != 2 ||
			!reflect.DeepEqual(asked, map[string]any{"token": "repair-word", "action": "secret", "idp_id": teamTestIdpId, "client_secret": "typed"}) {
			t.Fatalf("renewed: %+v after %v", snapshot, asked)
		}
		view.OpenRenew(teamTestIdpId)
		if snapshot = testTeamRepairSettled(view); snapshot.Change.StateId != SidecarTeamStepDone {
			t.Fatalf("a second time: %+v", snapshot.Change)
		}
		view.OpenNotRequire()
		view.ConfirmChange(testTeamRepairSettled(view).Change.Id)
		if snapshot = testTeamRepairSettled(view); snapshot.NextId != TeamRepairNextOwn || snapshot.Required || snapshot.ReasonId != "" {
			t.Fatalf("ended: %+v", snapshot)
		}
	})
}

// While another Owner can sign in, only a new secret is open, and one who comes
// meanwhile closes the rest.
func TestTeamRepairLeavesTheRestToAnotherOwner(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/team-repair": {
			testTeamRepairAnswer(true, ``, `"secret","remove","not_require"`, ""),
			testTeamRepairAnswer(true, ``, `"secret"`, TeamRepairErrorOtherOwner),
			testTeamRepairAnswer(true, ``, `"secret"`, ""),
		}}}
		view, _ := openTestTeamRepair(t, ownerCtx, server)
		view.OpenRemove(teamTestIdpId)
		change := testTeamRepairSettled(view).Change
		if !change.EndsRequired || !change.CanSend || change.Effect != nil || !change.EffectUnknown {
			t.Fatalf("asked: %+v", change)
		}
		view.ConfirmChange(change.Id)
		snapshot := testTeamRepairSettled(view)
		if snapshot.Change.StateId != SidecarTeamStepFailed || snapshot.Change.EffectUnknown || snapshot.Change.ErrorId != TeamRepairErrorOtherOwner || snapshot.ReasonId != TeamRepairErrorOtherOwner ||
			snapshot.CanRemove || snapshot.CanNotRequire || !snapshot.CanRenew || snapshot.NextId != "" {
			t.Fatalf("another Owner came: %+v", snapshot)
		}
		view.OpenNotRequire()
		if snapshot = testTeamRepairSettled(view); snapshot.Change.ActId != SidecarTeamSignInRemove {
			t.Fatalf("what is not open was asked for: %+v", snapshot.Change)
		}
	})
}

// While no other Owner can sign in, the provider can be removed from here too (DESIGN 7.6). The repair knows nothing of the
// people, so it says nothing of what that does to their access, before it and after.
func TestTeamRepairRemovesTheProvider(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/team-repair": {
			testTeamRepairAnswer(true, ``, `"secret","remove","not_require"`, ""),
			testTeamRepairAnswer(false, `"remove"`, ``, ""),
		}}}
		view, _ := openTestTeamRepair(t, ownerCtx, server)
		view.OpenRemove(teamTestIdpId)
		change := testTeamRepairSettled(view).Change
		if change.StateId != SidecarTeamStepConfirm || !change.CanSend || change.Effect != nil {
			t.Fatalf("asked: %+v", change)
		}
		view.ConfirmChange(change.Id)
		view.ConfirmChange(change.Id)
		snapshot := testTeamRepairSettled(view)
		asked, _, count := server.last()
		if snapshot.Change.StateId != SidecarTeamStepDone || snapshot.Change.Effect != nil || snapshot.NextId != TeamRepairNextOwn || count != 2 ||
			!reflect.DeepEqual(asked, map[string]any{"token": "repair-word", "action": "remove", "idp_id": teamTestIdpId}) {
			t.Fatalf("removed: %+v after %v", snapshot, asked)
		}
	})
}

// It is over at its end, or when the server says so, and sends nothing after.
func TestTeamRepairEnds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/team-repair": {testTeamRepairAnswer(true, ``, `"secret"`, "")}}}
		view, _ := openTestTeamRepair(t, ownerCtx, server)
		view.OpenRenew(teamTestIdpId)
		id := testTeamRepairSettled(view).Change.Id
		view.SetNewSecret(id, "typed")
		testTeamRepairSettled(view)
		secret := view.current().change.secret
		time.Sleep(10 * time.Minute)
		if snapshot := testTeamRepairSettled(view); snapshot.StateId != TeamRepairEnded || snapshot.ErrorId != TeamRepairErrorExpired || snapshot.Change != nil || snapshot.CanRenew || secret.text() != "" {
			t.Fatalf("after its time: %+v", snapshot)
		}
		view.ConfirmChange(id)
		view.Refresh()
		testTeamRepairSettled(view)
		if len(server.posts) != 1 {
			t.Fatalf("sent %v", server.posts)
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{answers: map[string][]string{"/auth/team-repair": {`{"error":{"code":"refused","message":"x"}}`}}}
		view, _ := openTestTeamRepair(t, ownerCtx, server)
		if snapshot := testTeamRepairSettled(view); snapshot.StateId != TeamRepairEnded || snapshot.ErrorId != TeamRepairErrorRefused {
			t.Fatalf("refused: %+v", snapshot)
		}
		source := view.source.(*teamRepairApiSource)
		view.Close()
		if testTeamRepairSettled(view); source.token.text() != "" {
			t.Fatal("the word outlived its page")
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		server := &testTeamLoginServer{err: context.DeadlineExceeded}
		view, _ := openTestTeamRepair(t, ownerCtx, server)
		if snapshot := testTeamRepairSettled(view); snapshot.StateId != TeamRepairFailed {
			t.Fatalf("not reached: %+v", snapshot)
		}
		server.set(func() {
			server.err, server.answers = nil, map[string][]string{"/auth/team-repair": {testTeamRepairAnswer(true, ``, `"secret"`, "")}}
		})
		view.Refresh()
		if snapshot := testTeamRepairSettled(view); snapshot.StateId != TeamRepairReady || snapshot.ErrorId != "" {
			t.Fatalf("read again: %+v", snapshot)
		}
	})
}
