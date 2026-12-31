package sdk

// A seedphrase sign-up answered with its network waits until the app hands
// over the network's token (api_sign_up_resume.go): a call for the same
// sign-up until then is answered with the same network and phrase. The
// stand-in server and the helpers are api_sign_up_resume_test.go's.

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Makes a seedphrase sign-up's call with the placeholder name, and checks the
// phrase and the token it got.
func testingSeedphraseNetwork(t *testing.T, ctx context.Context, api *Api, placeholder string, phrase string, byJwt string) {
	t.Helper()
	result, err := testingNetworkCreate(t, ctx, api, testingSeedphraseSignUp(placeholder))
	if err != nil || result == nil || result.Error != nil || result.Network == nil {
		t.Fatalf("the sign-up %s ended with %+v, %v", placeholder, result, err)
	}
	if result.Seedphrase != phrase || result.Network.ByJwt != byJwt {
		t.Errorf("the sign-up %s got phrase %q and token %q, want %q and %q", placeholder, result.Seedphrase, result.Network.ByJwt, phrase, byJwt)
	}
}

// Two calls of one seedphrase sign-up, the second after the first was
// answered, make one network with one phrase. Once the app hands over the
// network's token, a call is a new sign-up.
func TestApiSeedphraseSignUpAnsweredTwiceMakesOneNetwork(t *testing.T) {
	server := newTestingSignUpServer()
	ctx, api := newTestingSignUpApi(t, server.start(t))

	testingSeedphraseNetwork(t, ctx, api, "guest-synthetic-1", "synthetic phrase 1", "synthetic-jwt-1")
	if pending := api.PendingSignUp(true); pending == nil || !pending.Seedphrase {
		t.Errorf("before the app hands over the token, %+v waits, want the sign-up", pending)
	}
	testingSeedphraseNetwork(t, ctx, api, "guest-synthetic-2", "synthetic phrase 1", "synthetic-jwt-1")
	requests, networkCount := server.received()
	if networkCount != 1 {
		t.Errorf("%d networks made, want one", networkCount)
	}
	testingSignUpResent(t, requests, 0, 1)

	api.SetByJwt("synthetic-jwt-1")
	if pending := api.PendingSignUp(true); pending != nil {
		t.Errorf("after the app handed over the token, %+v waits", pending)
	}
	testingSeedphraseNetwork(t, ctx, api, "guest-synthetic-3", "synthetic phrase 2", "synthetic-jwt-2")
	requests, networkCount = server.received()
	if networkCount != 2 || len(requests) != 3 || requests[2].key == requests[0].key {
		t.Errorf("%d networks from %d requests, want a new sign-up with a new key", networkCount, len(requests))
	}
}

// The same after a restart between the answer and the token.
func TestApiSeedphraseSignUpAnsweredBeforeARestartMakesOneNetwork(t *testing.T) {
	server := newTestingSignUpServer()
	serverUrl := server.start(t)
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)

	ctx, api := newTestingSignUpApi(t, serverUrl)
	api.setSignUpStore(localState)
	testingSeedphraseNetwork(t, ctx, api, "guest-synthetic-1", "synthetic phrase 1", "synthetic-jwt-1")
	api.Close()

	restartedCtx, restarted := newTestingSignUpApi(t, serverUrl)
	restarted.setSignUpStore(localState)
	testingSeedphraseNetwork(t, restartedCtx, restarted, "guest-synthetic-2", "synthetic phrase 1", "synthetic-jwt-1")
	requests, networkCount := server.received()
	if networkCount != 1 {
		t.Errorf("%d networks made, want one", networkCount)
	}
	testingSignUpResent(t, requests, 0, 1)

	restarted.SetByJwt("synthetic-jwt-1")
	if pending := localState.readPendingSignUp(); pending != nil {
		t.Errorf("after the app handed over the token, storage keeps %+v", pending)
	}
}

// A seedphrase sign-up sent with an account's token still resumes after a
// restart, although the app then hands over that account's own token first, the
// same one or a refreshed one. The new network's token ends it.
func TestApiSeedphraseSignUpWaitsOverTheTokenOfTheAccountItWasSentFrom(t *testing.T) {
	const sentNetworkId = "01941f29-7c00-7000-8000-000000000001"
	sentByJwt := testingNetworkAdminJwt(sentNetworkId)
	refreshedByJwt := testingNetworkClientJwt(connect.NewId(), sentNetworkId)
	if sentByJwt == refreshedByJwt || byJwtNetworkId(sentByJwt) != byJwtNetworkId(refreshedByJwt) || byJwtNetworkId(sentByJwt) == "" {
		t.Fatal("the test needs two tokens of one network")
	}
	for _, c := range []struct {
		name  string
		byJwt string
	}{
		{name: "the same token", byJwt: sentByJwt},
		{name: "a refreshed token", byJwt: refreshedByJwt},
	} {
		func() {
			server := newTestingSignUpServer()
			serverUrl := server.start(t)
			localState := newLocalState(context.Background(), t.TempDir())
			defer localState.Close()

			ctx, api := newTestingSignUpApi(t, serverUrl)
			api.setSignUpStore(localState)
			api.SetByJwt(sentByJwt)
			testingSeedphraseNetwork(t, ctx, api, "guest-synthetic-1", "synthetic phrase 1", "synthetic-jwt-1")
			api.Close()

			restartedCtx, restarted := newTestingSignUpApi(t, serverUrl)
			restarted.setSignUpStore(localState)
			restarted.SetByJwt(c.byJwt)
			if restarted.PendingSignUp(true) == nil {
				t.Errorf("%s ended the sign-up it was sent with", c.name)
			}
			testingSeedphraseNetwork(t, restartedCtx, restarted, "guest-synthetic-2", "synthetic phrase 1", "synthetic-jwt-1")
			if _, networkCount := server.received(); networkCount != 1 {
				t.Errorf("%s: %d networks made, want one", c.name, networkCount)
			}

			restarted.SetByJwt(testingNetworkAdminJwt("01941f29-7c00-7000-8000-000000000002"))
			if pending := restarted.PendingSignUp(true); pending != nil {
				t.Errorf("%s: after another network's token, %+v waits", c.name, pending)
			}
		}()
	}
}

// What ends an answered seedphrase sign-up's wait: a token, a sign-out and
// its time. Clearing the token does not.
func TestApiAnsweredSeedphraseSignUpWaitsUntilATokenASignOutOrItsTime(t *testing.T) {
	start := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	network := &NetworkCreateResult{Network: &NetworkCreateResultNetwork{ByJwt: "synthetic-jwt"}, Seedphrase: "synthetic phrase"}
	for _, c := range []struct {
		name  string
		then  func(api *Api, localState *LocalState, now *time.Time) error
		waits bool
	}{
		{name: "nothing", then: func(api *Api, localState *LocalState, now *time.Time) error { return nil }, waits: true},
		{name: "a cleared token", then: func(api *Api, localState *LocalState, now *time.Time) error { api.SetByJwt(""); return nil }, waits: true},
		{name: "a token", then: func(api *Api, localState *LocalState, now *time.Time) error {
			api.SetByJwt("synthetic-jwt")
			return nil
		}},
		{name: "a sign-out", then: func(api *Api, localState *LocalState, now *time.Time) error { return localState.Logout() }},
		{name: "just before its time", then: func(api *Api, localState *LocalState, now *time.Time) error {
			*now = start.Add(api.signUps.resumeTimeout() - time.Millisecond)
			return nil
		}, waits: true},
		{name: "its time", then: func(api *Api, localState *LocalState, now *time.Time) error {
			*now = start.Add(api.signUps.resumeTimeout())
			return nil
		}},
	} {
		for _, stored := range []bool{true, false} {
			if c.name == "a sign-out" && !stored {
				// a sign-out clears the storage
				continue
			}
			func() {
				_, api := newTestingSignUpApi(t, newTestingSignUpServer().start(t))
				localState := newLocalState(context.Background(), t.TempDir())
				defer localState.Close()
				if stored {
					api.setSignUpStore(localState)
				}
				now := start
				api.signUps.now = func() time.Time {
					return now
				}
				signUp, _, err := api.signUps.begin(testingSeedphraseSignUp("guest-synthetic-1"), "synthetic-key", "")
				if err != nil {
					t.Fatal(err)
				}
				if err := api.signUps.end(signUp, network, nil); err != nil {
					t.Fatal(err)
				}
				if err := c.then(api, localState, &now); err != nil {
					t.Fatal(err)
				}
				if pending := api.PendingSignUp(true); (pending != nil) != c.waits {
					t.Errorf("%s, stored %t: %+v waits, want waiting %t", c.name, stored, pending, c.waits)
				}
			}()
		}
	}
}

// A refusal ends a seedphrase sign-up at once, as a result and as a status;
// any other sign-up ends with its network, and a token leaves one that waits
// for its answer.
func TestApiSignUpEndsAtOnceUnlessItMadeASeedphraseNetwork(t *testing.T) {
	network := &NetworkCreateResult{Network: &NetworkCreateResultNetwork{ByJwt: "synthetic-jwt"}}
	refusal := &NetworkCreateResult{Error: &NetworkCreateResultError{Message: "synthetic"}}
	for _, c := range []struct {
		name       string
		seedphrase bool
		result     *NetworkCreateResult
		waits      bool
	}{
		{name: "a seedphrase network", seedphrase: true, result: network, waits: true},
		{name: "a seedphrase refusal", seedphrase: true, result: refusal},
		{name: "a seedphrase answer without a network", seedphrase: true, result: &NetworkCreateResult{}},
		{name: "another network", result: network},
		{name: "another refusal", result: refusal},
	} {
		signUps := newApiSignUps(DefaultSignUpResumeSettings())
		args := testingSeedphraseSignUp("guest-synthetic-1")
		if !c.seedphrase {
			args.UserAuth = "person@example.com"
		}
		signUp, _, err := signUps.begin(args, "synthetic-key", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := signUps.end(signUp, c.result, nil); err != nil {
			t.Fatal(err)
		}
		if waits := signUps.pending(c.seedphrase) != nil; waits != c.waits {
			t.Errorf("%s: waits %t, want %t", c.name, waits, c.waits)
		}
	}

	signUps := newApiSignUps(DefaultSignUpResumeSettings())
	if _, _, err := signUps.begin(&NetworkCreateArgs{UserAuth: "person@example.com", Terms: true}, "synthetic-key", ""); err != nil {
		t.Fatal(err)
	}
	if err := signUps.signedIn("synthetic-jwt"); err != nil {
		t.Fatal(err)
	}
	if signUps.pending(false) == nil {
		t.Error("a token ended the sign-up that waits for its answer")
	}
}
