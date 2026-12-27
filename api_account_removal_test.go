// The native and JS entry points use the same bound requests.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"runtime"
	"strings"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// The legacy request cannot carry a Team target, even when a Team member
// invokes it. Only a complete matching confirmation takes the second path.
func TestAccountAndTeamDeletionSendDistinctTargets(t *testing.T) {
	_, api, _ := newCredentialRecordingApi(t)
	networkJwt := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId,
		"user_id":    credentialTestUserId,
		"member_id":  credentialTestKeyClientId,
	})
	api.SetByJwt(networkJwt)
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, credentialTestNetworkId, "owner"), nil)
	calls := 0
	api.setHttpPostRaw(func(ctx context.Context, url string, body []byte, byJwt string) ([]byte, error) {
		calls++
		if byJwt != networkJwt {
			t.Error("deletion lost the invoking network credential")
		}
		switch {
		case strings.HasSuffix(url, "/auth/network-delete"):
			if len(body) > 0 && string(body) != "null" && string(body) != "{}" {
				t.Errorf("personal deletion carried a target: %s", body)
			}
			return []byte(`{"error":{"code":"last_team_owner","message":"Choose another Owner","team_network_id":"team-id","team_network_name":"handover"}}`), nil
		case strings.HasSuffix(url, "/network/team-delete"):
			fields := map[string]string{}
			if json.Unmarshal(body, &fields) != nil || len(fields) != 3 || fields["network_id"] != credentialTestNetworkId ||
				fields["network_name"] != "confirmed-team" || fields["member_id"] != credentialTestKeyClientId {
				t.Errorf("Team confirmation changed: %s", body)
			}
			return []byte("{}"), nil
		default:
			t.Errorf("unexpected deletion route %s", url)
			return nil, errors.New("unexpected route")
		}
	})
	outcome := make(chan *NetworkDeleteResult, 1)
	api.NetworkDelete(connect.NewApiCallback(func(result *NetworkDeleteResult, err error) {
		if err != nil {
			t.Errorf("self deletion: %v", err)
		}
		outcome <- result
	}))
	select {
	case result := <-outcome:
		if result == nil || result.Error == nil || result.Error.Code != "last_team_owner" ||
			result.Error.TeamNetworkId != "team-id" || result.Error.TeamNetworkName != "handover" {
			t.Fatal("the last Owner remedy was lost")
		}
	case <-t.Context().Done():
		t.Fatal("no self-deletion result")
	}
	for _, request := range []struct{ networkId, name, memberId string }{
		{credentialTestOtherNetworkId, "confirmed-team", credentialTestKeyClientId},
		{credentialTestNetworkId, "", credentialTestKeyClientId},
		{credentialTestNetworkId, "confirmed-team", credentialTestUserId},
	} {
		err := awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) {
			api.TeamDelete(request.networkId, request.name, request.memberId, cb)
		})
		if err == nil || calls != 1 {
			t.Fatal("sent an incomplete or mismatched Team confirmation")
		}
	}
	err := awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) {
		api.TeamDelete(credentialTestNetworkId, "confirmed-team", credentialTestKeyClientId, cb)
	})
	if err != nil || calls != 2 {
		t.Fatalf("confirmed Team deletion failed: %v calls %d", err, calls)
	}
}

// A dispatch following a sign-in change never sends either action on a
// different person's behalf. The same bearer bytes can represent a new login.
func TestAccountDeletionCannotBorrowAReplacementCredential(t *testing.T) {
	_, api, requests := newCredentialRecordingApi(t)
	byJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(byJwt)
	target := api.captureNetworkTarget()
	api.SetByJwt("")
	api.SetByJwt(byJwt)
	for _, confirmation := range []*teamDeletionConfirmation{nil, {NetworkId: credentialTestNetworkId, NetworkName: "confirmed-team", MemberId: credentialTestUserId}} {
		err := awaitApiCall(func(cb connect.ApiCallback[*NetworkDeleteResult]) { api.requestDeletion(target, confirmation, cb) })
		if err == nil {
			t.Fatal("a stale confirmation was accepted")
		}
		if _, sent := takeRecordedRequest(t, requests); sent {
			t.Fatal("a replacement credential reached the transport")
		}
	}
}

// The request reached its original target but a new sign-in arrived before
// its answer. Neither success nor a named Team refusal belongs to that login.
func TestAccountDeletionIgnoresStaleAnswer(t *testing.T) {
	_, api, _ := newCredentialRecordingApi(t)
	byJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(byJwt)
	for _, answer := range []string{"{}", `{"deleted_network_id":"` + credentialTestNetworkId + `"}`, `{"error":{"code":"last_team_owner","message":"Choose another Owner","team_network_name":"private"}}`} {
		calls := 0
		api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
			calls++
			api.SetByJwt("")
			api.SetByJwt(byJwt)
			return []byte(answer), nil
		})
		callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](t.Context())
		api.NetworkDelete(callback)
		select {
		case got := <-results:
			if calls != 1 || got.Result != nil || got.Error == nil {
				t.Fatal("an old sign-in's answer was given to a replacement sign-in")
			}
		case <-t.Context().Done():
			t.Fatal("missing result")
		}
	}
}

// A sign-in that is too old for a deletion is told so, in the words the apps show for a refusal. Any other 403
// stays the failure it was.
func TestAccountDeletionAsksForARecentSignIn(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("ur.io reads the refusal itself")
	}
	_, api, _ := newCredentialRecordingApi(t)
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	for _, answer := range []struct {
		body    string
		message string
	}{
		{body: `{"error":"Sign in again to do this.","code":"sign_in_again"}`, message: "Sign in again to do this."},
		{body: `{"error":"Not for this role.","code":"role"}`},
	} {
		refused := &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte(answer.body)}
		api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) { return nil, refused })
		callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](t.Context())
		api.NetworkDelete(callback)
		select {
		case got := <-results:
			if answer.message == "" {
				if got.Error == nil {
					t.Fatalf("%s: read as an answer", answer.body)
				}
				continue
			}
			if got.Error != nil || got.Result == nil || got.Result.Error == nil || got.Result.DeletedNetworkId != "" ||
				got.Result.Error.Code != "sign_in_again" || got.Result.Error.Message != answer.message {
				t.Fatalf("%s: %+v, %v", answer.body, got.Result, got.Error)
			}
		case <-t.Context().Done():
			t.Fatal("missing result")
		}
	}
}

// A signed-in member can lose their personal network while the Team stays.
// Neither a legacy empty answer nor a refusal identifies a local payout key.
func TestAccountDeletionIdentifiesOnlyACommittedPersonalNetwork(t *testing.T) {
	_, api, _ := newCredentialRecordingApi(t)
	personal := credentialTestNetworkJwt(t, credentialTestNetworkId)
	member := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId,
		"user_id":    credentialTestUserId,
		"member_id":  credentialTestKeyClientId,
	})
	active := `{"deleted_network_id":"` + credentialTestNetworkId + `"}`
	separate := `{"deleted_network_id":"` + credentialTestOtherNetworkId + `"}`
	for _, test := range []struct {
		name     string
		byJwt    string
		answer   string
		team     bool
		refused  bool
		expected string
	}{
		{name: "personal network", byJwt: personal, answer: active, expected: credentialTestNetworkId},
		{name: "surviving Team", byJwt: member, answer: separate, expected: credentialTestOtherNetworkId},
		{name: "pre-conversion sign-in", byJwt: personal, answer: "{}"},
		{name: "legacy answer", byJwt: member, answer: "{}"},
		{name: "cannot remove the Team key", byJwt: member, answer: active},
		{name: "explicit Team action", byJwt: member, team: true, answer: separate},
		{name: "refused", byJwt: personal, refused: true, answer: `{"error":{"message":"retry"},"deleted_network_id":"` + credentialTestNetworkId + `"}`},
		{name: "zero", byJwt: personal, answer: `{"deleted_network_id":"00000000-0000-0000-0000-000000000000"}`},
		{name: "invalid", byJwt: personal, answer: `{"deleted_network_id":"unknown"}`},
		{name: "missing result", byJwt: personal, answer: "null"},
	} {
		api.SetByJwt(test.byJwt)
		api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
			return []byte(test.answer), nil
		})
		callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](t.Context())
		if test.team {
			api.TeamDelete(credentialTestNetworkId, "confirmed-team", credentialTestKeyClientId, callback)
		} else {
			api.NetworkDelete(callback)
		}
		select {
		case got := <-results:
			if test.answer == "null" {
				if got.Error == nil || got.Result != nil {
					t.Fatal("a missing deletion result was accepted as success")
				}
			} else if got.Error != nil || got.Result == nil || got.Result.DeletedNetworkId != test.expected ||
				(got.Result.Error != nil) != test.refused {
				t.Fatalf("%s: %+v %v", test.name, got.Result, got.Error)
			}
		case <-t.Context().Done():
			t.Fatal("missing result")
		}
	}
}
