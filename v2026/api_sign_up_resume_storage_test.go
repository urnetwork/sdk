package sdk

// What a sign-up waiting to resume keeps (api_sign_up_resume.go): only the
// same request resumes, and only within its wait; and storage keeps only a
// seedphrase sign-up, without a request's secrets. The stand-in server and
// the helpers are api_sign_up_resume_test.go's.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A sign-up whose details changed is a new sign-up, with a new key and its own
// request; and a sign-up waits at most its resume timeout from its first
// request, ending before the server's record does.
func TestApiSignUpResumesOnlyTheSameRequestWithinItsWait(t *testing.T) {
	server := newTestingSignUpServer(testingSignUpInProgress, testingSignUpInProgress)
	ctx, api := newTestingSignUpApi(t, server.start(t))
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	api.signUps.now = func() time.Time {
		return now
	}

	referred := testingSeedphraseSignUp("guest-synthetic-1")
	referred.ReferralCode = "SYNTHETIC1"
	if _, err := testingNetworkCreate(t, ctx, api, referred); err == nil {
		t.Fatal("the sign-up in progress succeeded")
	}
	other := testingSeedphraseSignUp("guest-synthetic-2")
	other.ReferralCode = "SYNTHETIC2"
	if _, err := testingNetworkCreate(t, ctx, api, other); err == nil {
		t.Fatal("the other sign-up in progress succeeded")
	}
	// the same sign-up as the other, past its wait
	now = now.Add(time.Duration(DefaultSignUpResumeSettings().ResumeTimeoutMillis) * time.Millisecond)
	again := testingSeedphraseSignUp("guest-synthetic-3")
	again.ReferralCode = "SYNTHETIC2"
	if _, err := testingNetworkCreate(t, ctx, api, again); err != nil {
		t.Fatalf("the sign-up past its wait ended with %v", err)
	}

	requests, _ := server.received()
	if len(requests) != 3 {
		t.Fatalf("%d requests, want 3", len(requests))
	}
	if requests[1].key == requests[0].key || !strings.Contains(requests[1].body, `"guest-synthetic-2"`) {
		t.Errorf("the sign-up with another referral code resumed the first: %q %s", requests[1].key, requests[1].body)
	}
	if requests[2].key == requests[1].key || !strings.Contains(requests[2].body, `"guest-synthetic-3"`) {
		t.Errorf("the sign-up past its wait resumed it: %q %s", requests[2].key, requests[2].body)
	}
}

// Storage keeps only a seedphrase sign-up, and of it only its key, its
// request's hash, its placeholder name and its time: never a request's
// secrets (here a balance code), and never a sign-up with an email, whose
// body holds a password. Its answer adds nothing to it, and the network's
// token removes it.
func TestApiSignUpStorageKeepsNoSecret(t *testing.T) {
	server := newTestingSignUpServer(testingSignUpInProgress, testingSignUpInProgress)
	ctx, api := newTestingSignUpApi(t, server.start(t))
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	api.setSignUpStore(localState)
	path := filepath.Join(localState.localStorageDir, pendingSignUpFileName)

	email := &NetworkCreateArgs{UserAuth: "person@example.com", Password: "synthetic-password", NetworkName: "synthetic", Terms: true}
	if _, err := testingNetworkCreate(t, ctx, api, email); err == nil {
		t.Fatal("the email sign-up in progress succeeded")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("an email sign-up was written to storage (%v)", err)
	}

	seedphrase := testingSeedphraseSignUp("guest-synthetic-1")
	seedphrase.BalanceCode = "SYNTHETICBALANCECODESECRET"
	if _, err := testingNetworkCreate(t, ctx, api, seedphrase); err == nil {
		t.Fatal("the seedphrase sign-up in progress succeeded")
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the seedphrase sign-up was not saved: %v", err)
	}
	requests, _ := server.received()
	if len(requests) != 2 || !strings.Contains(string(saved), requests[1].key) || !strings.Contains(string(saved), `"guest-synthetic-1"`) {
		t.Errorf("saved %s, want the sign-up's key and its placeholder name", saved)
	}
	if strings.Contains(string(saved), seedphrase.BalanceCode) || strings.Contains(string(saved), "synthetic-password") {
		t.Errorf("saved %s, which holds a secret of a request", saved)
	}
	if info, err := os.Stat(path); err != nil {
		t.Errorf("the saved sign-up cannot be read: %v", err)
	} else if info.Mode().Perm() != LocalStorageFilePermissions {
		t.Errorf("the saved sign-up is %v, want %v", info.Mode().Perm(), os.FileMode(LocalStorageFilePermissions))
	}

	result, err := testingNetworkCreate(t, ctx, api, seedphrase)
	if err != nil || result == nil || result.Seedphrase == "" {
		t.Fatalf("the resumed sign-up ended with %+v, %v", result, err)
	}
	if answered, err := os.ReadFile(path); err != nil || string(answered) != string(saved) {
		t.Errorf("the answered sign-up is saved as %s (%v), want it unchanged: %s", answered, err, saved)
	}
	api.SetByJwt(result.Network.ByJwt)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the ended sign-up is still in storage (%v)", err)
	}
}

// A sign-up waits from its first request until its resume timeout, and not
// at all when its first request is later than now (the clock moved back); a
// network and a refusal are definitive answers, and any other end keeps it.
func TestApiSignUpWaitEndsWithItsTimeoutOrADefinitiveAnswer(t *testing.T) {
	signUps := newApiSignUps(DefaultSignUpResumeSettings())
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	waiting := &signUpRecord{Key: "synthetic-key", Fingerprint: "synthetic-fingerprint", StartTimeMillis: start.UnixMilli()}
	for _, c := range []struct {
		at   time.Time
		live bool
	}{
		{at: start, live: true},
		{at: start.Add(signUps.resumeTimeout() - time.Millisecond), live: true},
		{at: start.Add(signUps.resumeTimeout()), live: false},
		{at: start.Add(-time.Second), live: false},
	} {
		if live := signUps.liveAt(waiting, c.at); live != c.live {
			t.Errorf("at %s the sign-up waits %t, want %t", c.at.Sub(start), live, c.live)
		}
	}

	status := func(statusCode int) error {
		return &connect.HttpStatusError{StatusCode: statusCode, Status: fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode))}
	}
	for _, c := range []struct {
		name       string
		err        error
		definitive bool
	}{
		{name: "a network, or a refusal in a result", err: nil, definitive: true},
		{name: "a refusal status", err: status(http.StatusBadRequest), definitive: true},
		{name: "an unknown outcome", err: fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, errors.New("synthetic")), definitive: false},
		{name: "busy", err: status(http.StatusServiceUnavailable), definitive: false},
		{name: "a server error", err: status(http.StatusInternalServerError), definitive: false},
		{name: "no answer", err: errors.New("synthetic"), definitive: false},
	} {
		if definitive := networkCreateAnswerIsDefinitive(c.err); definitive != c.definitive {
			t.Errorf("%s: definitive %t, want %t", c.name, definitive, c.definitive)
		}
	}
}

// The sign-up that waits answers what the person set in it, so an app can
// offer "Finish signing up" with its form held to those values, after a
// restart too for a seedphrase sign-up; a sign-up past its wait, or ended,
// answers none.
func TestApiPendingSignUpAnswersWhatThePersonSet(t *testing.T) {
	server := newTestingSignUpServer(testingSignUpInProgress, testingSignUpInProgress)
	serverUrl := server.start(t)
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	ctx, api := newTestingSignUpApi(t, serverUrl)
	api.setSignUpStore(localState)
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	now := start
	api.signUps.now = func() time.Time {
		return now
	}
	if pending := api.PendingSignUp(true); pending != nil {
		t.Fatalf("before any sign-up, %+v waits", pending)
	}

	seedphrase := testingSeedphraseSignUp("guest-synthetic-1")
	seedphrase.ReferralCode = "SYNTHETIC1"
	seedphrase.ProductUpdatesOptOut = true
	seedphrase.BalanceCode = "SYNTHETICBALANCECODESECRET"
	if _, err := testingNetworkCreate(t, ctx, api, seedphrase); err == nil {
		t.Fatal("the seedphrase sign-up in progress succeeded")
	}
	email := &NetworkCreateArgs{UserAuth: "person@example.com", Password: "synthetic-password", NetworkName: "synthetic", Terms: true}
	if _, err := testingNetworkCreate(t, ctx, api, email); err == nil {
		t.Fatal("the email sign-up in progress succeeded")
	}
	now = start.Add(time.Minute)

	timeout := time.Duration(DefaultSignUpResumeSettings().ResumeTimeoutMillis) * time.Millisecond
	want := PendingSignUp{
		Seedphrase:           true,
		RemainingMillis:      (timeout - time.Minute).Milliseconds(),
		StartTimeMillis:      start.UnixMilli(),
		ProductUpdatesOptOut: true,
		ReferralCode:         "SYNTHETIC1",
		HasBalanceCode:       true,
	}
	if pending := api.PendingSignUp(true); pending == nil || *pending != want {
		t.Errorf("the seedphrase sign-up waits as %+v, want %+v", pending, want)
	}
	wantEmail := PendingSignUp{
		RemainingMillis: (timeout - time.Minute).Milliseconds(),
		StartTimeMillis: start.UnixMilli(),
		UserAuth:        "person@example.com",
		NetworkName:     "synthetic",
	}
	if pending := api.PendingSignUp(false); pending == nil || *pending != wantEmail {
		t.Errorf("the email sign-up waits as %+v, want %+v", pending, wantEmail)
	}

	// after a restart, the seedphrase sign-up still waits
	_, restarted := newTestingSignUpApi(t, serverUrl)
	restarted.setSignUpStore(localState)
	restarted.signUps.now = func() time.Time {
		return now
	}
	if pending := restarted.PendingSignUp(true); pending == nil || *pending != want {
		t.Errorf("after a restart the seedphrase sign-up waits as %+v, want %+v", pending, want)
	}
	if pending := restarted.PendingSignUp(false); pending != nil {
		t.Errorf("after a restart an email sign-up waits as %+v, want none", pending)
	}

	// past its wait, none
	now = start.Add(timeout)
	if pending := api.PendingSignUp(true); pending != nil {
		t.Errorf("past its wait the seedphrase sign-up waits as %+v", pending)
	}
}
