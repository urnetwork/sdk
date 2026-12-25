//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A daemon that hosts the network, its two key methods over the relay `ur daemon` answers them with.
type testEnclaveKeyDaemon struct {
	sidecarBackend
	relay *sidecar.EnclaveKeyRelay
	// The path it names in place of the command's.
	path string
}

func (self *testEnclaveKeyDaemon) network() string {
	return "test-lab"
}

func (self *testEnclaveKeyDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	request := &sidecarEnclaveKeyRequest{}
	if err := json.Unmarshal(encoded, request); err != nil {
		return err
	}
	enclaveId, err := sidecar.ParseId(request.EnclaveId)
	if err != nil || !confirmed || request.Network != self.network() {
		return errors.New("not a confirmed call for the network's enclave")
	}
	var answer any
	switch method {
	case "enclave.key_wanted":
		command, err := self.relay.Stand(ctx, enclaveId)
		if err != nil {
			return err
		}
		if self.path != "" {
			command.Path = self.path
		}
		answer = &sidecarEnclaveKeyCommand{Method: command.Method, Path: command.Path, Body: command.Body}
	case "enclave.key":
		if err := self.relay.Answer(enclaveId, request.Key); err != nil {
			return err
		}
		answer = &sidecarEnclaveLaunchResult{EnclaveId: request.EnclaveId}
	default:
		return errors.New("unexpected method " + method)
	}
	data, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

// One launch's world: the app's sign-in, its api's answer, and a launch that asks the relay for its key.
type testEnclaveKeyLaunch struct {
	team   *SidecarTeam
	relay  *sidecar.EnclaveKeyRelay
	daemon *testEnclaveKeyDaemon
	review *sidecar.EnclaveLaunchReview
	answer func() ([]byte, error)
	// called as the launch names its command, nil for nothing
	naming   func()
	sent     []string
	launches int
	key      string
}

func newTestEnclaveKeyLaunch(t *testing.T) *testEnclaveKeyLaunch {
	t.Helper()
	memberJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	api.SetByJwt(memberJwt)
	memberId, err := sidecar.ParseId(teamTestMemberId)
	if err != nil {
		t.Fatal(err)
	}
	relay := sidecar.NewEnclaveKeyRelay(sidecar.DefaultSidecarSettings().Clock, nil)
	test := &testEnclaveKeyLaunch{
		team:   newTestTeam(t, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}),
		relay:  relay,
		daemon: &testEnclaveKeyDaemon{relay: relay},
		review: &sidecar.EnclaveLaunchReview{EnclaveId: sidecar.NewId(), MemberId: memberId, Role: "indexer", NeedsKey: true},
		answer: func() ([]byte, error) { return []byte(`{"auth_key":"a synthetic key"}`), nil },
	}
	test.team.SetApi(api)
	setTeamMemberTestTransport(api, func(method string, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		if byJwt != memberJwt {
			t.Error("the key was asked for with another credential")
		}
		test.sent = append(test.sent, method+" "+strings.TrimPrefix(requestUrl, teamMemberTestApiUrl)+" "+string(body))
		return test.answer()
	})
	return test
}

// Launches as the core and `ur daemon` do: once somebody stands by, the incarnation's key is asked for.
func (self *testEnclaveKeyLaunch) run(ctx context.Context, args *sidecarComputeArgs) error {
	return newSidecarEnclaves(args).launchWithKey(ctx, self.daemon.network(), self.review, func(ctx context.Context) error {
		self.launches += 1
		if !self.review.NeedsKey {
			return nil
		}
		if err := self.relay.AwaitStand(ctx, self.review.EnclaveId); err != nil {
			return err
		}
		command, err := sidecar.EnclaveIndexerKeyCommand(self.review.EnclaveId, nil)
		if err != nil {
			return err
		}
		if self.naming != nil {
			self.naming()
		}
		body, err := self.relay.RunAdminCommand(ctx, command)
		if err != nil {
			return err
		}
		answer := &struct {
			AuthKey string `json:"auth_key"`
		}{}
		err = json.Unmarshal(body, answer)
		self.key = answer.AuthKey
		return err
	})
}

// The app's sign-in makes the indexer's key, whether its own core or `ur daemon` launches the enclave: one command, the
// one it stood by for, sent once.
func TestSidecarEnclaveKeyIsMadeWithTheAppsSignIn(t *testing.T) {
	for name, argsOf := range map[string]func(*testEnclaveKeyLaunch) *sidecarComputeArgs{
		"the app's own core": func(test *testEnclaveKeyLaunch) *sidecarComputeArgs {
			return &sidecarComputeArgs{local: &sidecar.Sidecar{}, enclaveKeys: test.relay}
		},
		"ur daemon": func(test *testEnclaveKeyLaunch) *sidecarComputeArgs {
			return &sidecarComputeArgs{remote: test.daemon}
		},
	} {
		test := newTestEnclaveKeyLaunch(t)
		args := argsOf(test)
		args.team = func() *SidecarTeam { return test.team }
		if err := test.run(t.Context(), args); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		command, err := sidecar.EnclaveIndexerKeyCommand(test.review.EnclaveId, nil)
		if err != nil {
			t.Fatal(err)
		}
		if test.key != "a synthetic key" || len(test.sent) != 1 || test.sent[0] != "POST /network/auth-keys "+string(command.Body) {
			t.Errorf("%s: the launch got %q after %q", name, test.key, test.sent)
		}
		// an agents' enclave's key is its device's own to make
		test.review.Role, test.review.NeedsKey = "agents", false
		if err := test.run(t.Context(), args); err != nil || test.launches != 2 || len(test.sent) != 1 {
			t.Errorf("%s: an agents' enclave: %v after %d launches and %q", name, err, test.launches, test.sent)
		}
	}
}

// Without the sign-in of the device's own member nothing starts, a daemon's other command is never run, and a key api
// refuses ends the launch at once with the reason and none of api's text.
func TestSidecarEnclaveKeyRefusesOtherSignInsAndCommands(t *testing.T) {
	ctx := t.Context()
	test := newTestEnclaveKeyLaunch(t)
	args := &sidecarComputeArgs{remote: test.daemon}
	if err := test.run(ctx, args); !errors.Is(err, errSidecarEnclaveKeySignIn) || test.launches != 0 {
		t.Errorf("no team: %v after %d launches", err, test.launches)
	}
	args.team = func() *SidecarTeam { return test.team }
	member := test.review.MemberId
	test.review.MemberId = sidecar.NewId()
	if err := test.run(ctx, args); !errors.Is(err, errSidecarEnclaveKeySignIn) || test.launches != 0 {
		t.Errorf("another member's sign-in: %v after %d launches", err, test.launches)
	}
	test.review.MemberId = member
	test.daemon.path = "/network/member-remove"
	if err := test.run(ctx, args); err == nil || !strings.Contains(err.Error(), "another command") || len(test.sent) != 0 || test.key != "" {
		t.Errorf("another command: %v, sent %q", err, test.sent)
	}
	test.daemon.path = ""
	test.answer = func() ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte("synthetic server text")}
	}
	if err := test.run(ctx, args); !errors.Is(err, errSidecarEnclaveKeySignIn) || !errors.Is(err, sidecar.ErrEnclaveKeyUnanswered) ||
		strings.Contains(err.Error(), "synthetic server text") || test.key != "" {
		t.Errorf("a refused key: %v", err)
	}
	test.answer = func() ([]byte, error) { return []byte(`{}`), nil }
	if err := test.run(ctx, args); !errors.Is(err, errSidecarEnclaveKeySignIn) || test.key != "" {
		t.Errorf("an answer with no key: %v", err)
	}
}

// A daemon whose word on the wanted key panics.
type testPanickingEnclaveKeyDaemon struct {
	sidecarBackend
	asked chan struct{}
}

func (self *testPanickingEnclaveKeyDaemon) network() string {
	return "test-lab"
}

func (self *testPanickingEnclaveKeyDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	defer close(self.asked)
	panic(errors.New("a synthetic panic"))
}

// A panic while the app stands by for the key is a key that could not be made: the launch ends with its own refusal and
// that reason, and the app goes on.
func TestSidecarEnclaveLaunchOutlivesAPanicInItsKey(t *testing.T) {
	test := newTestEnclaveKeyLaunch(t)
	daemon := &testPanickingEnclaveKeyDaemon{asked: make(chan struct{})}
	args := &sidecarComputeArgs{remote: daemon, team: func() *SidecarTeam { return test.team }}
	err := newSidecarEnclaves(args).launchWithKey(t.Context(), daemon.network(), test.review, func(ctx context.Context) error {
		select {
		case <-daemon.asked:
		case <-time.After(testSidecarTimeout):
			t.Error("nobody stood by for the key")
		}
		return sidecar.ErrEnclaveKeyUnanswered
	})
	if !errors.Is(err, sidecar.ErrEnclaveKeyUnanswered) || !strings.Contains(err.Error(), "a synthetic panic") || len(test.sent) != 0 {
		t.Errorf("the launch answered %v after %q", err, test.sent)
	}
}

// A core that panics as it is asked for its network, once it is told to.
type testPanickingTeamCore struct {
	*testTeamCore
	panics atomic.Bool
}

func (self *testPanickingTeamCore) networkId() (connect.Id, bool) {
	if self.panics.Load() {
		panic(errors.New("a synthetic panic"))
	}
	return self.testTeamCore.networkId()
}

// A panic after the launch named its command is answered as no key too: the launch ends at once with its own refusal and
// that reason, on the app's own core and on ur daemon, and does not wait out the relay's time for an answer. One in the
// api's transport, whose text can hold the request's, ends it as soon, and is told as a failed request.
func TestSidecarEnclaveLaunchHearsOfAPanicInMakingItsKey(t *testing.T) {
	for name, argsOf := range map[string]func(*testEnclaveKeyLaunch) *sidecarComputeArgs{
		"the app's own core": func(test *testEnclaveKeyLaunch) *sidecarComputeArgs {
			return &sidecarComputeArgs{local: &sidecar.Sidecar{}, enclaveKeys: test.relay}
		},
		"ur daemon": func(test *testEnclaveKeyLaunch) *sidecarComputeArgs {
			return &sidecarComputeArgs{remote: test.daemon}
		},
	} {
		for _, inTransport := range []bool{false, true} {
			test := newTestEnclaveKeyLaunch(t)
			sentCount := 0
			if inTransport {
				test.answer = func() ([]byte, error) { panic(errors.New("a synthetic panic")) }
				sentCount = 1
			} else {
				core := &testPanickingTeamCore{testTeamCore: &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}}
				api := test.team.currentApi()
				test.team = newTestTeam(t, core)
				func() {
					// not by SetApi, whose refresh would ask the core as well
					test.team.stateLock.Lock()
					defer test.team.stateLock.Unlock()
					test.team.api = api
				}()
				test.naming = func() { core.panics.Store(true) }
			}
			args := argsOf(test)
			args.team = func() *SidecarTeam { return test.team }
			ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
			err := test.run(ctx, args)
			if ctx.Err() != nil {
				t.Errorf("%s, in the transport %t: the launch waited on after the panic", name, inTransport)
			}
			cancel()
			if !errors.Is(err, sidecar.ErrEnclaveKeyUnanswered) || strings.Contains(err.Error(), "a synthetic panic") == inTransport ||
				errors.Is(err, errSidecarEnclaveKeySignIn) != inTransport || len(test.sent) != sentCount || test.key != "" {
				t.Errorf("%s, in the transport %t: the launch answered %v after %q", name, inTransport, err, test.sent)
			}
		}
	}
}
