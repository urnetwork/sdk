//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

// The person's own networks (Networks), read on a device whose own work holds the locks the read checks and whose
// network's signed config moves on meanwhile, as on a phone that its team has just let in. An app shows a refusal as a
// list that failed. The enrollment and its signed config are real, and the server's side is in memory.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

// The enrolled Owner's phone over a server that answers GET /account/networks alone, each answer naming the network by
// the number of its request, once onGet has run.
type testTeamNetworksPhone struct {
	owner *testTeamEnrolledOwner
	api   *Api
	jwt   string
	store *LocalState
	team  *SidecarTeam
	// runs as each request arrives, with its number, counted from 1
	onGet func(request int)
	gets  int
}

func newTestTeamNetworksPhone(t *testing.T, ctx context.Context) *testTeamNetworksPhone {
	t.Helper()
	phone := &testTeamNetworksPhone{owner: newTestTeamEnrolledOwner(t, ctx, nil), onGet: func(int) {}}
	phone.api, phone.jwt, _ = phone.owner.api(t, ctx, nil)
	phone.api.networkRenewer = nil
	phone.store = backTestTeamEnrolledApi(t, phone.api, phone.jwt)
	phone.api.setHttpGetRaw(func(_ context.Context, url string, token string) ([]byte, error) {
		if token != phone.jwt || url != teamMemberTestApiUrl+"/account/networks" {
			t.Error("the list asked another route or carried another sign-in")
			return nil, errors.New("unexpected request")
		}
		phone.gets++
		phone.onGet(phone.gets)
		return json.Marshal(map[string]any{"networks": []map[string]any{{
			"network_id": credentialTestNetworkId, "network_name": testTeamNetworksName(phone.gets), "role": "owner", "tier": "pro",
		}}})
	})
	phone.team = newTeamReadFixture(t, phone.owner.local, phone.api)
	phone.team.settings.CallTimeout = testTeamEnrolledTimeout
	awaitTestTeamInviteScope(t, ctx, phone.owner)
	return phone
}

// The network's name in the answer to one request.
func testTeamNetworksName(request int) string {
	return "answer-" + strings.Repeat("i", request) + "."
}

// Asks for the list. It must come, and from the last request made for it, whose number is past after.
func (self *testTeamNetworksPhone) requireNetworks(t *testing.T, why string, after int) {
	t.Helper()
	encoded, err := self.team.Networks()
	answer := &sidecarTeamNetworksAnswer{}
	if err != nil || json.Unmarshal([]byte(encoded), answer) != nil {
		t.Fatalf("%s: the list did not answer: %v", why, err)
	}
	if !answer.Ok || answer.Networks == nil || len(*answer.Networks) != 1 {
		t.Fatalf("%s: the person's networks were refused, code %q, after %d requests", why, answer.Code, self.gets)
	}
	if self.gets <= after || *(*answer.Networks)[0].NetworkName != testTeamNetworksName(self.gets) {
		t.Fatalf("%s: after %d requests the list was the answer named %q", why, self.gets, *(*answer.Networks)[0].NetworkName)
	}
}

// The signed config moves on while the server answers, which says nothing of the person. What came under the config
// before it is dropped, and the list is read again under the one that stands.
func TestSidecarTeamNetworksOutlastAConfigThatMovesOn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	phone := newTestTeamNetworksPhone(t, ctx)
	moved := false
	phone.onGet = func(int) {
		if !moved {
			moved = true
			advanceTestTeamInviteHead(t, ctx, phone.owner)
		}
	}
	phone.requireNetworks(t, "with the config moved on during the request", 1)
	if !moved {
		t.Fatal("the config never moved")
	}
}

// Each lock the read checks, held by other work as the call begins or as the server answers, and let go once the read
// has met it.
func TestSidecarTeamNetworksOutwaitEachHeldLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	phone := newTestTeamNetworksPhone(t, ctx)
	for _, held := range []struct {
		name string
		lock sync.Locker
		// the call itself waits for the lock as it begins, so only a check with the answer here can meet it
		answerOnly bool
	}{
		{name: "sign-in change", lock: &phone.api.authMutationLock},
		{name: "credential", lock: &phone.api.mutex},
		{name: "sign-in store", lock: &phone.store.authStateLock},
		{name: "sidecar", lock: &phone.owner.local.stateLock},
		{name: "team", lock: &phone.team.stateLock, answerOnly: true},
	} {
		for _, atAnswer := range []bool{false, true} {
			if held.answerOnly && !atAnswer {
				continue
			}
			before, met := phone.gets, 0
			release := func() {}
			take := func() {
				held.lock.Lock()
				release = sync.OnceFunc(held.lock.Unlock)
			}
			phone.team.testingNetworksReadUnsettled = func() {
				met++
				release()
			}
			phone.onGet = func(request int) {
				if atAnswer && request == before+1 {
					take()
				}
			}
			why, after := "with the "+held.name+" lock held as the call began", before
			if atAnswer {
				why, after = "with the "+held.name+" lock held as the server answered", before+1
			} else {
				take()
			}
			func() {
				defer func() { release() }()
				phone.requireNetworks(t, why, after)
			}()
			if met == 0 {
				t.Fatalf("%s: the read never met it", why)
			}
		}
	}
}

// A list that is read again stays the list of the sign-in the call began with: a new sign-in meanwhile, even with the
// same bytes, refuses it, and nothing is asked with the new one.
func TestSidecarTeamNetworksEndWithTheirSignIn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	phone := newTestTeamNetworksPhone(t, ctx)
	release, met := func() {}, 0
	phone.onGet = func(request int) {
		if request == 1 {
			phone.owner.local.stateLock.Lock()
			release = sync.OnceFunc(phone.owner.local.stateLock.Unlock)
		}
	}
	defer func() { release() }()
	phone.team.testingNetworksReadUnsettled = func() {
		release()
		if 0 < phone.gets {
			met++
			if met == 1 {
				phone.api.SetByJwt(phone.jwt)
			}
		}
	}
	answer := teamTestAnswerOf(t)(phone.team.Networks())
	if answer["ok"] != false || answer["code"] != sidecarTeamCodeSessionChanged || answer["networks"] != nil || met != 1 || phone.gets != 1 {
		t.Fatalf("a read made again went on past its sign-in: ok %v, code %v, %d requests, read again %d times", answer["ok"], answer["code"], phone.gets, met)
	}
}
