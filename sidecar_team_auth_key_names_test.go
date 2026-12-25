//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind

package sdk

// The auth keys' names of an app that follows ur daemon (TM4; QD-1763): the daemon files and lists them, and the server
// is sent none.

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Over ur daemon a new key's name is filed by the daemon's Confirm method, sent confirmed for the network the Team page
// shows, the state names the key by the daemon's list, and a revoke takes the name back. A daemon from before the names
// makes no named key, whose secret is shown once, and an unnamed one as ever.
func TestSidecarTeamNamesAuthKeysOverADaemon(t *testing.T) {
	const keyName = "CI runners"
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/auth-keys", 0, `{"auth_keys":[{"auth_key_id":"`+teamTestAuthKeyId+`","tags":[],"create_time":"2026-12-01T12:00:00Z","expire_time":"2026-12-30T12:00:00Z","uses":0,"max_uses":1}]}`)
	server.set("POST /network/auth-keys", 0, `{"auth_key_id":"`+teamTestAuthKeyId+`","auth_key":"ur-authkey-testbearer"}`)
	server.set("POST /network/auth-key-revoke", 0, `{"bundle_still_admits":false}`)
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecar.DaemonMethodAuthKeyNames: &sidecar.DaemonAuthKeyNamesReply{Names: []*sidecar.DaemonAuthKeyName{
			{AuthKeyId: teamTestSidecarId(t, teamTestAuthKeyId), Name: keyName}, {AuthKeyId: teamTestSidecarId(t, teamTestOtherMemberId), Name: "another key's"},
		}},
		sidecar.DaemonMethodAuthKeyName: nil,
	}}
	core := &sidecarTeamRemoteCore{remote: &testTeamPairedDaemon{testAuthFeaturesDaemon: daemon}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answerOf := teamTestAnswerOf(t)

	connect.AssertEqual(t, teamTestRead(t, team).AuthKeys[0].Name, keyName)
	created := answerOf(team.CreateAuthKey(`{"name":" ` + keyName + ` ","duration_seconds":3600,"max_uses":1}`))
	if created["ok"] != true || created["auth_key"] != "ur-authkey-testbearer" || created["name_unsaved"] != nil {
		t.Errorf("a named key answers %v", created)
	}
	connect.AssertEqual(t, answerOf(team.RevokeAuthKey(`{"auth_key_id":"` + teamTestAuthKeyId + `"}`))["ok"], true)
	filed := []string{}
	for _, call := range daemon.taken() {
		// as the daemon reads them, which refuses a field it does not know
		var params any
		switch call.method {
		case sidecar.DaemonMethodAuthKeyNames:
			params = &sidecar.DaemonAuthKeyNamesParams{}
		case sidecar.DaemonMethodAuthKeyName:
			params = &sidecar.DaemonAuthKeyNameParams{}
		default:
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(call.params))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(params); err != nil || call.confirmed != (call.method == sidecar.DaemonMethodAuthKeyName) {
			t.Errorf("%s of %s, confirmed %t: %v", call.method, call.params, call.confirmed, err)
		}
		network := ""
		switch params := params.(type) {
		case *sidecar.DaemonAuthKeyNamesParams:
			network = params.Network
		case *sidecar.DaemonAuthKeyNameParams:
			network = params.Network
			connect.AssertEqual(t, params.AuthKeyId.String(), teamTestAuthKeyId)
			filed = append(filed, params.Name)
		}
		connect.AssertEqual(t, network, credentialTestNetworkId)
	}
	if !slices.Equal(filed, []string{keyName, ""}) {
		t.Errorf("the daemon was asked to file %q", filed)
	}
	for _, request := range server.take() {
		if strings.Contains(request.body, keyName) {
			t.Errorf("the server was sent the name: %s %s", request.method, request.path)
		}
	}

	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		daemon.replies = map[string]any{}
	}()
	refused := answerOf(team.CreateAuthKey(`{"name":"` + keyName + `","duration_seconds":3600,"max_uses":1}`))
	if refused["ok"] != false || refused["code"] != sidecarTeamCodeNotBuilt || refused["auth_key"] != nil {
		t.Errorf("a named key over an older daemon answers %v", refused)
	}
	for _, request := range server.take() {
		if request.method == "POST" {
			t.Errorf("a refused name sent %s %s", request.method, request.path)
		}
	}
	connect.AssertEqual(t, answerOf(team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1}`))["ok"], true)
}
