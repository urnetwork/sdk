//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The invited people's joins as the server lists them, and what a member device makes and keeps of an invite (DESIGN
// §7.5): the server is a carrier, and no answer or state holds what it carries.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

func teamTestJoinJson(sidecarId sidecar.Id, mac []byte) string {
	return fmt.Sprintf(`{"sidecar_id":"%s","member_id":"%s","invite_id":"%s","mac":"%s","create_time":"2026-12-01T12:00:00Z"}`,
		sidecarId, teamTestOtherMemberId, teamTestInviteId, base64.StdEncoding.EncodeToString(mac))
}

// An owner's read hands every join to the device, all its pages, and the state shows none of them.
func TestSidecarTeamHandsTheJoinsToTheDevice(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	mac := bytes.Repeat([]byte{0x5a}, 32)
	first, second := sidecar.Id{1}, sidecar.Id{2}
	server.set("GET /network/member-invite-joins", 0, `{"unverified_joins":[null,`+teamTestJoinJson(first, mac)+`,`+teamTestJoinJson(second, mac)+`],"more":true}`)
	core := &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	teamTestRead(t, team)

	routes := []string{}
	for _, request := range server.take() {
		if request.path == "/network/member-invite-joins" {
			routes = append(routes, request.rawQuery)
		}
	}
	// the last page repeats: the read ends there rather than going round
	connect.AssertEqual(t, routes, []string{"", "after=" + second.String()})
	core.stateLock.Lock()
	taken := core.joinsTaken
	core.stateLock.Unlock()
	if len(taken) != 1 || len(taken[0]) != 4 || taken[0][0].SidecarId != first || taken[0][1].SidecarId != second ||
		taken[0][0].MemberId != teamTestSidecarId(t, teamTestOtherMemberId) || taken[0][0].InviteId != teamTestSidecarId(t, teamTestInviteId) ||
		!bytes.Equal(taken[0][0].Mac, mac) {
		t.Fatalf("the device was given %+v", taken)
	}
	if stateJson, _ := team.State(); strings.Contains(stateJson, base64.StdEncoding.EncodeToString(mac)) || strings.Contains(stateJson, first.String()) {
		t.Error("the state holds a join")
	}
}

// Somebody who may not invite reads no join, and a read that failed is a part that is missing, with nothing taken off
// what waits.
func TestSidecarTeamJoinsAreForThoseWhoInvite(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/member-invite-joins", http.StatusServiceUnavailable, "")
	core := &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "auditor"}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	read := func() (joinsRead bool, missing bool) {
		state := teamTestRead(t, team)
		for _, request := range server.take() {
			joinsRead = joinsRead || request.path == "/network/member-invite-joins"
		}
		missing = slices.ContainsFunc(state.Unavailable, func(unavailable *sidecarTeamUnavailable) bool { return unavailable.Part == sidecarTeamPartJoins })
		return joinsRead, missing
	}
	if joinsRead, missing := read(); joinsRead || missing {
		t.Errorf("an auditor's read: %t, %t", joinsRead, missing)
	}
	core.stateLock.Lock()
	core.roles[teamTestSidecarId(t, teamTestMemberId)] = "admin"
	core.stateLock.Unlock()
	if joinsRead, missing := read(); !joinsRead || !missing {
		t.Errorf("an admin's failed read: %t, %t", joinsRead, missing)
	}
	server.set("GET /network/member-invite-joins", 0, `{"unverified_joins":[]}`)
	core.stateLock.Lock()
	connect.AssertEqual(t, len(core.joinsTaken), 0)
	core.takeErr = errSidecarTeamNoInvites
	core.stateLock.Unlock()
	if joinsRead, missing := read(); !joinsRead || !missing {
		t.Errorf("a device that checks none: %t, %t", joinsRead, missing)
	}
}

// A device that lets nobody in makes no invite, and one that could not keep the invite answers no link.
func TestSidecarTeamInviteNeedsADeviceThatKeepsIt(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	bearer := teamTestInviteBearer(t, teamTestInviteId, 0x53)
	server.set("POST /network/member-invite", 0, `{"invite_id":"`+teamTestInviteId+`","invite_bearer":"`+bearer+`","expire_time":"2026-12-07T12:00:00Z"}`)
	core := &testTeamCore{inviterErr: sidecar.ErrSidecarApprovalAuthority}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()
	invite := func() (map[string]any, string) {
		answerJson, err := team.Invite(`{"email":"priya@team-test.example","role":"auditor"}`)
		return teamTestAnswerOf(t)(answerJson, err), answerJson
	}

	for _, each := range []struct {
		err  error
		code string
	}{
		{err: sidecar.ErrSidecarApprovalAuthority, code: sidecarTeamCodeNotInviter},
		{err: sidecar.ErrSidecarNoIdentity, code: sidecarTeamCodeNotInviter},
		{err: &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: sidecar.ErrSidecarApprovalAuthority.Error()}, code: sidecarTeamCodeNotInviter},
		{err: errSidecarTeamNoInvites, code: sidecarTeamCodeUnavailable},
	} {
		core.inviterErr = each.err
		if answer, _ := invite(); answer["ok"] != false || answer["code"] != each.code {
			t.Errorf("%v answered %+v", each.err, answer)
		}
	}
	if requests := server.take(); len(requests) != 0 {
		t.Fatalf("a device that lets nobody in sent %v", teamTestRoutes(requests))
	}

	core.inviterErr, core.keepErr = nil, errors.New("the store is full")
	answer, answerJson := invite()
	if answer["ok"] != false || answer["code"] != sidecarTeamCodeInviteNotKept || strings.Contains(answerJson, "ur-invite-") {
		t.Errorf("an invite that was not kept answered %+v", answer["code"])
	}

	core.keepErr = nil
	answer, _ = invite()
	link, _ := answer["invite"].(string)
	if answer["ok"] != true || len(core.kept) != 1 {
		t.Fatalf("answered %+v, kept %d", answer["code"], len(core.kept))
	}
	kept := core.kept[0]
	if kept.link != link || kept.email != "priya@team-test.example" || kept.role != "auditor" ||
		!kept.expireAt.Equal(time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("kept for %s as %s until %s", kept.email, kept.role, kept.expireAt)
	}
	parsed, err := sidecar.ParseMemberInvite(link, nil)
	if err != nil || parsed.Bearer() != bearer || parsed.Fragment() == nil || !bytes.Equal(parsed.Fragment().GenesisSha256, teamTestInviter().GenesisSha256) {
		t.Fatalf("the link does not read back: %v", err)
	}
	parsed.Erase()
}

// The daemon's methods of invites, their params and what they answer; the person's acts go confirmed, the app's own
// reads do not, and none of what holds a link prints it.
func TestSidecarTeamRemoteInviteMethods(t *testing.T) {
	inviter := teamTestInviter()
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodMembersInviter: &sidecar.DaemonMembersInviterReply{GenesisSha256: inviter.GenesisSha256, PinVersion: inviter.Pin.GetVersion(),
			PinChain: inviter.Pin.GetChain(), SidecarId: inviter.SidecarId, IdentityPublicKey: inviter.IdentityPublicKey},
		sidecarControlMethodMembersInviteKeep:   map[string]any{},
		sidecarControlMethodMembersInviteForget: map[string]any{},
		sidecarControlMethodMembersJoinsTake:    &sidecar.DaemonMembersJoinsTakeReply{},
		sidecarControlMethodMembersJoinAsk:      map[string]any{},
		sidecarControlMethodMembersJoinState:    &sidecar.DaemonMembersJoinStateReply{Waits: true, SafetyNumber: testSafetyNumber},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	ctx := context.Background()
	read, err := core.inviter(ctx)
	if err != nil || !bytes.Equal(read.GenesisSha256, inviter.GenesisSha256) || read.Pin.GetVersion() != inviter.Pin.GetVersion() ||
		!bytes.Equal(read.Pin.GetChain(), inviter.Pin.GetChain()) || read.SidecarId != inviter.SidecarId || !bytes.Equal(read.IdentityPublicKey, inviter.IdentityPublicKey) {
		t.Fatalf("the inviter: %+v, %v", read, err)
	}
	memberId, mac := teamTestSidecarId(t, teamTestMemberId), bytes.Repeat([]byte{7}, 32)
	expireAt := time.UnixMilli(1_798_000_000_000)
	if err := errors.Join(core.keepInvite(ctx, "a-secret-link", "priya@team-test.example", "network_admin", expireAt),
		core.takeJoins(ctx, []*sidecar.SidecarMemberJoin{{SidecarId: sidecar.Id{1}, MemberId: memberId, InviteId: sidecar.Id{2}, Mac: mac}}),
		core.askToJoin(ctx, "a-secret-link", memberId), core.forgetInvite(ctx, sidecar.Id{2})); err != nil {
		t.Fatal(err)
	}
	state, err := core.joinState(ctx)
	if err != nil || !state.Waits || state.LetIn || state.SafetyNumber != testSafetyNumber {
		t.Fatalf("the join's state: %+v, %v", state, err)
	}

	decoded := func(call testAuthFeaturesCall, params any) {
		t.Helper()
		decoder := json.NewDecoder(bytes.NewReader(call.params))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(params); err != nil {
			t.Errorf("%s: %v", call.method, err)
		}
	}
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 6)
	keep, take, ask := &sidecar.DaemonMembersInviteKeepParams{}, &sidecar.DaemonMembersJoinsTakeParams{}, &sidecar.DaemonMembersJoinAskParams{}
	forget := &sidecar.DaemonMembersInviteForgetParams{}
	for i, each := range []struct {
		method    string
		confirmed bool
		params    any
	}{
		{method: sidecar.DaemonMethodMembersInviter, params: &sidecar.DaemonMembersParams{}},
		{method: sidecar.DaemonMethodMembersInviteKeep, confirmed: true, params: keep},
		{method: sidecar.DaemonMethodMembersJoinsTake, params: take},
		{method: sidecar.DaemonMethodMembersJoinAsk, confirmed: true, params: ask},
		{method: sidecar.DaemonMethodMembersInviteForget, confirmed: true, params: forget},
		{method: sidecar.DaemonMethodMembersJoinState, params: &sidecar.DaemonMembersParams{}},
	} {
		if calls[i].method != each.method || calls[i].confirmed != each.confirmed {
			t.Errorf("call %d is %s, confirmed %t", i, calls[i].method, calls[i].confirmed)
		}
		decoded(calls[i], each.params)
	}
	if keep.Link != "a-secret-link" || keep.Email != "priya@team-test.example" || keep.Role != int32(bridge.MemberRole_MEMBER_ROLE_NETWORK_ADMIN) ||
		keep.ExpireAtMs != expireAt.UnixMilli() || keep.Network != "the paired network" {
		t.Errorf("kept as %s for role %d", keep.Email, keep.Role)
	}
	if len(take.Joins) != 1 || take.Joins[0].SidecarId != (sidecar.Id{1}) || take.Joins[0].MemberId != memberId || take.Joins[0].InviteId != (sidecar.Id{2}) || !bytes.Equal(take.Joins[0].Mac, mac) {
		t.Errorf("handed over %+v", take.Joins)
	}
	if forget.InviteId != (sidecar.Id{2}) || forget.Network != "the paired network" {
		t.Errorf("forgot %+v", forget)
	}
	if ask.Link != "a-secret-link" || ask.MemberId != memberId {
		t.Errorf("asked as %s", ask.MemberId)
	}
	for _, params := range []any{&sidecarControlMembersInviteKeepParams{Link: "a-secret-link"}, &sidecarControlMembersJoinAskParams{Link: "a-secret-link"}} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
			if strings.Contains(fmt.Sprintf(format, params), "a-secret-link") {
				t.Errorf("%T prints its link with %s", params, format)
			}
		}
	}

	// refusing a device that waits
	for _, code := range []string{"", sidecar.SidecarRefuseSettled, sidecar.SidecarRefuseGone, sidecar.SidecarRefuseForbidden} {
		reply := &sidecar.DaemonDevicesRefuseReply{}
		if code != "" {
			reply.Refusal = &sidecar.DaemonDeviceRefusal{Code: code}
		}
		daemon.replies = map[string]any{sidecarControlMethodDevicesRefuse: reply}
		err := sidecarTeamRefuseError(core.refuseWaiting(ctx, sidecar.Id{1}))
		if refusal := sidecarTeamErrorOf(err); (err == nil) != (code == "") || err != nil && refusal.code != code {
			t.Errorf("%q: %v", code, err)
		}
		calls, params := daemon.taken(), &sidecar.DaemonDevicesRefuseParams{}
		call := calls[len(calls)-1]
		if call.method != sidecar.DaemonMethodDevicesRefuse || !call.confirmed {
			t.Fatalf("called %+v", call)
		}
		if decoded(call, params); params.SidecarId != (sidecar.Id{1}) || params.Network != "the paired network" {
			t.Errorf("refused %+v", params)
		}
	}

	// a daemon from before them
	daemon.replies = map[string]any{}
	if _, err := core.inviter(ctx); !errors.Is(err, errSidecarTeamNoInvites) {
		t.Errorf("an older daemon: %v", err)
	}
}

// The names of the methods, as the daemon's source has them.
func TestSidecarTeamRemoteInviteMethodsMatchUr(t *testing.T) {
	root := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "daemon_member_invites.go"))
	for own, name := range map[string]string{
		sidecarControlMethodMembersInviter:      "DaemonMethodMembersInviter",
		sidecarControlMethodMembersInviteKeep:   "DaemonMethodMembersInviteKeep",
		sidecarControlMethodMembersInviteForget: "DaemonMethodMembersInviteForget",
		sidecarControlMethodMembersJoinsTake:    "DaemonMethodMembersJoinsTake",
		sidecarControlMethodMembersJoinAsk:      "DaemonMethodMembersJoinAsk",
		sidecarControlMethodMembersJoinState:    "DaemonMethodMembersJoinState",
	} {
		if !strings.Contains(root[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, root[name])
		}
	}
}

// Each reason of the core's has its own here, and a daemon's text gives the same one.
func TestSidecarAdmissionReasonsAreTheCores(t *testing.T) {
	for id, reason := range map[string]string{
		sidecar.SidecarRefusalProof:         SidecarAdmissionProof,
		sidecar.SidecarRefusalNoDevice:      SidecarAdmissionNoDevice,
		sidecar.SidecarRefusalNotKnown:      SidecarAdmissionNotKnown,
		sidecar.SidecarRefusalLater:         SidecarAdmissionLater,
		sidecar.SidecarRefusalInviteUnknown: SidecarAdmissionInviteUnknown,
		sidecar.SidecarRefusalInviteEnded:   SidecarAdmissionInviteEnded,
		sidecar.SidecarRefusalInviteUsed:    SidecarAdmissionInviteUsed,
		sidecar.SidecarRefusalRemoved:       SidecarAdmissionRemoved,
		sidecar.SidecarRefusalAdminRole:     SidecarAdmissionAdminRole,
		sidecar.SidecarRefusalChanged:       SidecarAdmissionChanged,
	} {
		connect.AssertEqual(t, sidecarAdmissionReasonOf(id), reason)
	}
	connect.AssertEqual(t, sidecarAdmissionReasonOf(""), "")
	for _, err := range []error{sidecar.ErrSidecarFirstDeviceProof, sidecar.ErrSidecarMemberNoConsent, sidecar.ErrSidecarApprovalChanged} {
		remote := &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: "approvals.decide: " + err.Error()}
		if code := sidecarApprovalsCodeOf(err); code == "" || !strings.HasPrefix(code, "admission_") || sidecarApprovalsRemoteCodeOf(remote) != code {
			t.Errorf("%v is %q here and %q from a daemon", err, code, sidecarApprovalsRemoteCodeOf(remote))
		}
	}
}
