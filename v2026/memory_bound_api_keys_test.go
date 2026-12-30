package sdk

// What the api keeps by idempotency key, as calls churn: the sign-ups waiting
// to resume (api_sign_up_resume.go), at most one of each kind beside one file,
// and the completed versioned registrations (api_client_registration.go), at
// most CompletedResultCount, with no request entry left once its request
// ends. The keyed operations themselves (connect api_idempotency.go) hold one
// key per call and keep nothing after it. The cgo error registry, the abi's
// other record of api error kinds, has its own bound test in the cgo module
// (cgo/memory_bound_errors_test.go).
//
// TestApiSignUpResumesOnlyTheSameRequestWithinItsWait and
// TestApiSignUpStorageKeepsNoSecret pin which sign-up resumes and what the file
// holds; these tests drive many sign-ups and registrations and hold the
// records to their fixed counts.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Sign-ups of both kinds, each a new request (a new referral code, or a new
// email), 16, 256 and 1024 of them, some ended by a definitive answer and the
// rest left waiting: the api keeps at most one waiting seedphrase sign-up, in
// its one file, and one other in memory, whatever the number of sign-ups.
func TestMemoryBoundApiSignUpKeepsOnePerKindAndOneFile(t *testing.T) {
	signUps := newApiSignUps(DefaultSignUpResumeSettings())
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	signUps.now = func() time.Time {
		return now
	}
	state := newLocalState(t.Context(), t.TempDir())
	t.Cleanup(state.Close)
	signUps.setStore(state)

	// the api's sign-up records: at most one of each kind waiting, in memory
	// one other and no seedphrase one while the file keeps it, and in the
	// directory at most the one file with no staged copy left
	check := func(started int) {
		t.Helper()
		dir := state.localStorageDir
		signUps.stateLock.Lock()
		inMemorySeedphrase := signUps.seedphrase
		signUps.stateLock.Unlock()
		if inMemorySeedphrase != nil {
			t.Fatalf("after %d sign-ups a seedphrase one waits in memory beside its file", started)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		files := 0
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), pendingSignUpFileName) {
				continue
			}
			if entry.Name() != pendingSignUpFileName {
				t.Fatalf("after %d sign-ups a staged copy %q is left", started, entry.Name())
			}
			files += 1
		}
		if 1 < files {
			t.Fatalf("after %d sign-ups %d sign-up files", started, files)
		}
		if info, err := os.Stat(filepath.Join(dir, pendingSignUpFileName)); err == nil && 4*1024 < info.Size() {
			t.Fatalf("after %d sign-ups the sign-up file is %d bytes", started, info.Size())
		}
	}

	started := 0
	for _, count := range []int{16, 256, 1024} {
		for started < count {
			seedphrase := started%2 == 0
			args := testingSeedphraseSignUp(fmt.Sprintf("guest-synthetic-%d", started))
			args.ReferralCode = fmt.Sprintf("SYNTHETIC%d", started)
			if !seedphrase {
				args.UserAuth = fmt.Sprintf("person-%d@signup.example", started)
				args.Password = "synthetic-password"
				args.NetworkName = fmt.Sprintf("synthetic-network-%d", started)
			}
			signUp, _, err := signUps.begin(args, fmt.Sprintf("synthetic-key-%d", started), "")
			if err != nil {
				t.Fatalf("sign-up %d: %v", started, err)
			}
			// a third end definitively, the rest wait (an unknown outcome)
			end := errors.New("synthetic unknown outcome")
			if started%3 == 0 {
				end = nil
			}
			if err := signUps.end(signUp, nil, end); err != nil {
				t.Fatalf("sign-up %d ended: %v", started, err)
			}
			started += 1
			now = now.Add(time.Second)
		}
		check(started)
		// the newest of each kind is the one waiting, if it did not end
		if pending := signUps.pending(false); pending != nil && pending.UserAuth != fmt.Sprintf("person-%d@signup.example", started-1) &&
			pending.UserAuth != fmt.Sprintf("person-%d@signup.example", started-2) {
			t.Fatalf("after %d sign-ups the waiting one is %q, not one of the newest", started, pending.UserAuth)
		}
	}

	// past the wait, a new sign-up of each kind takes the slot, and its
	// definitive end empties it
	now = now.Add(time.Duration(DefaultSignUpResumeSettings().ResumeTimeoutMillis) * time.Millisecond)
	for _, seedphrase := range []bool{true, false} {
		args := testingSeedphraseSignUp("guest-synthetic-last")
		if !seedphrase {
			args.UserAuth = "person-last@signup.example"
		}
		signUp, _, err := signUps.begin(args, fmt.Sprintf("synthetic-key-last-%t", seedphrase), "")
		if err != nil {
			t.Fatal(err)
		}
		if err := signUps.end(signUp, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	check(started + 2)
	if signUps.pending(true) != nil || signUps.pending(false) != nil {
		t.Fatal("sign-ups that ended still wait")
	}
	if _, err := os.Stat(filepath.Join(state.localStorageDir, pendingSignUpFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the ended seedphrase sign-up's file is still there: %v", err)
	}
}

// Registrations of distinct clients through one api, 16, 256 and 1024 of them,
// with every third request ending without a result and every completed one
// kept: the api keeps at most CompletedResultCount results, the newest, and no
// request entry once its request ends. A caller waiting on a request out that
// gives up leaves nothing behind either.
func TestMemoryBoundApiClientRegistrationsKeepTheNewestResults(t *testing.T) {
	settings := defaultApiClientRegistrationSettings()
	registrations := newApiClientRegistrations(settings)
	ctx := context.Background()

	check := func(registered int) {
		t.Helper()
		registrations.stateLock.Lock()
		defer registrations.stateLock.Unlock()
		if settings.CompletedResultCount < len(registrations.keyResults) || len(registrations.keyResults) != len(registrations.resultKeys) {
			t.Fatalf("after %d registrations the api keeps %d results under %d keys, want at most %d",
				registered, len(registrations.keyResults), len(registrations.resultKeys), settings.CompletedResultCount)
		}
		if len(registrations.keyRequests) != 0 {
			t.Fatalf("after %d registrations %d request entries are left", registered, len(registrations.keyRequests))
		}
		if 4*settings.CompletedResultCount < cap(registrations.resultKeys) {
			t.Fatalf("after %d registrations the result keys hold a %d-key array", registered, cap(registrations.resultKeys))
		}
	}

	key := func(i int) apiClientRegistrationKey {
		return newApiClientRegistrationKey("https://api.example/network/auth-client", "synthetic-jwt", []byte(fmt.Sprintf("registration-%d", i)))
	}
	registered := 0
	for _, count := range []int{16, 256, 1024} {
		for registered < count {
			completed, end, err := registrations.begin(ctx, key(registered))
			if err != nil || completed != nil {
				t.Fatalf("registration %d: completed %v, err %v", registered, completed, err)
			}
			var result *RegisterNetworkClientResult
			if registered%3 != 0 {
				// no expiry in the synthetic token, so only the count bounds it
				result = &RegisterNetworkClientResult{ByClientJwt: fmt.Sprintf("synthetic-client-jwt-%d", registered)}
			}
			end(result)
			registered += 1
		}
		check(registered)
	}

	// the newest result answers its repeat; the oldest is long gone
	newest := registered - 1
	if newest%3 == 0 {
		newest -= 1
	}
	if completed, _, err := registrations.begin(ctx, key(newest)); err != nil || completed == nil {
		t.Fatalf("the newest registration's repeat: completed %v, err %v", completed, err)
	}
	_, end, err := registrations.begin(ctx, key(1))
	if err != nil || end == nil {
		t.Fatalf("the oldest registration's repeat: end %v, err %v", end != nil, err)
	}

	// a caller that waits on that request out, and gives up, leaves nothing
	waitCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := registrations.begin(waitCtx, key(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("a waiter that gave up ended with %v", err)
	}
	end(nil)
	check(registered)
}
