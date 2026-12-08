//go:build !ios_extension

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

// Holds every request the referral controller makes, so a test answers each
// one when it chooses: nothing answers by itself, and nothing waits on a clock.
type referralTestApi struct {
	stateLock        sync.Mutex
	codeCallbacks    []GetNetworkReferralCodeCallback
	networkCallbacks []GetReferralNetworkCallback
	setCodes         []string
	setCallbacks     []SetNetworkReferralCallback
	unlinkCallbacks  []UnlinkReferralNetworkCallback
	// the poll's armed timer actions, and how many were cancelled
	pollActions   []func()
	pollCancelled int
}

func (self *referralTestApi) takeCode(t *testing.T) GetNetworkReferralCodeCallback {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.codeCallbacks) == 0 {
		t.Fatal("no referral code read is out")
	}
	callback := self.codeCallbacks[0]
	self.codeCallbacks = self.codeCallbacks[1:]
	return callback
}

func (self *referralTestApi) takeNetwork(t *testing.T) GetReferralNetworkCallback {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.networkCallbacks) == 0 {
		t.Fatal("no referral network lookup is out")
	}
	callback := self.networkCallbacks[0]
	self.networkCallbacks = self.networkCallbacks[1:]
	return callback
}

func (self *referralTestApi) takeSet(t *testing.T) (string, SetNetworkReferralCallback) {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.setCallbacks) == 0 {
		t.Fatal("no set referral request is out")
	}
	code, callback := self.setCodes[0], self.setCallbacks[0]
	self.setCodes, self.setCallbacks = self.setCodes[1:], self.setCallbacks[1:]
	return code, callback
}

func (self *referralTestApi) takeUnlink(t *testing.T) UnlinkReferralNetworkCallback {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.unlinkCallbacks) == 0 {
		t.Fatal("no unlink request is out")
	}
	callback := self.unlinkCallbacks[0]
	self.unlinkCallbacks = self.unlinkCallbacks[1:]
	return callback
}

func (self *referralTestApi) counts() (code int, network int, set int, unlink int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.codeCallbacks), len(self.networkCallbacks), len(self.setCallbacks), len(self.unlinkCallbacks)
}

func newReferralTest(t *testing.T) (*ReferralCodeViewController, *referralTestApi) {
	t.Helper()
	testApi := &referralTestApi{}
	settings := defaultReferralSettings()
	settings.afterFunc = func(timeout time.Duration, action func()) func() {
		testApi.stateLock.Lock()
		defer testApi.stateLock.Unlock()
		testApi.pollActions = append(testApi.pollActions, action)
		return func() {
			testApi.stateLock.Lock()
			defer testApi.stateLock.Unlock()
			testApi.pollCancelled += 1
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newReferralCodeViewControllerWithSettings(ctx, nil, settings)
	t.Cleanup(vc.Close)
	vc.referralCodeRequest = func(callback GetNetworkReferralCodeCallback) {
		testApi.stateLock.Lock()
		defer testApi.stateLock.Unlock()
		testApi.codeCallbacks = append(testApi.codeCallbacks, callback)
	}
	vc.referralNetworkRequest = func(callback GetReferralNetworkCallback) {
		testApi.stateLock.Lock()
		defer testApi.stateLock.Unlock()
		testApi.networkCallbacks = append(testApi.networkCallbacks, callback)
	}
	vc.setNetworkReferralRequest = func(args *SetNetworkReferralArgs, callback SetNetworkReferralCallback) {
		testApi.stateLock.Lock()
		defer testApi.stateLock.Unlock()
		testApi.setCodes = append(testApi.setCodes, args.ReferralCode)
		testApi.setCallbacks = append(testApi.setCallbacks, callback)
	}
	vc.unlinkReferralNetworkRequest = func(callback UnlinkReferralNetworkCallback) {
		testApi.stateLock.Lock()
		defer testApi.stateLock.Unlock()
		testApi.unlinkCallbacks = append(testApi.unlinkCallbacks, callback)
	}
	return vc, testApi
}

// Records the outcomes of links and unlinks.
type referralOutcomeRecorder struct {
	outcomes []string
}

func (self *referralOutcomeRecorder) ReferralNetworkUpdated(outcome string) {
	self.outcomes = append(self.outcomes, outcome)
}

// The root cause of Apple's "0" and "0/20": the card had no load state, so a
// count that had not been read, or whose read failed, drew as zero referrals.
// The snapshot says loading until a read answers, failed when the reads fail
// with nothing shown, and keeps the shown values through a failed poll.
func TestReferralLoadKeepsShownValuesOnFailedPoll(t *testing.T) {
	vc, testApi := newReferralTest(t)

	if snapshot := vc.GetSnapshot(); snapshot.LoadState != ReferralLoadLoading || snapshot.ReferralCode != "" {
		t.Fatalf("before any read: %+v", snapshot)
	}

	vc.Start()
	testApi.takeCode(t).Result(nil, errors.New("503 Service Unavailable"))
	if snapshot := vc.GetSnapshot(); snapshot.LoadState != ReferralLoadFailed {
		t.Fatalf("a failed first read must be failed, not zero referrals: %+v", snapshot)
	}

	// Try again shows loading while its read is out
	vc.Retry()
	if snapshot := vc.GetSnapshot(); snapshot.LoadState != ReferralLoadLoading {
		t.Fatalf("Retry must show loading: %+v", snapshot)
	}
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{ReferralCode: "ABC123", TotalReferrals: 4}, nil)
	snapshot := vc.GetSnapshot()
	if snapshot.LoadState != ReferralLoadLoaded || snapshot.ReferralCode != "ABC123" || snapshot.TotalReferrals != 4 {
		t.Fatalf("after the read: %+v", snapshot)
	}

	// a failed poll keeps what is shown
	vc.Retry()
	testApi.takeCode(t).Result(nil, errors.New("timeout"))
	snapshot = vc.GetSnapshot()
	if snapshot.LoadState != ReferralLoadLoaded || snapshot.ReferralCode != "ABC123" || snapshot.TotalReferrals != 4 {
		t.Fatalf("a failed poll must keep the shown values: %+v", snapshot)
	}

	// an answer without a code is a failed read too
	vc2, testApi2 := newReferralTest(t)
	vc2.Start()
	testApi2.takeCode(t).Result(&GetNetworkReferralCodeResult{}, nil)
	if snapshot := vc2.GetSnapshot(); snapshot.LoadState != ReferralLoadFailed {
		t.Fatalf("an answer without a code: %+v", snapshot)
	}
}

// The terms keep the display defaults (a cap of 20, +3 GiB/day each way) for
// any value the server reports as zero, and the counts follow the terms.
func TestReferralTermsDefaultsAndCounts(t *testing.T) {
	vc, testApi := newReferralTest(t)
	vc.Start()
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{ReferralCode: "ABC123", TotalReferrals: 25}, nil)
	snapshot := vc.GetSnapshot()
	if snapshot.MaxReferrals != 20 || snapshot.BonusGibPerDay != 3 || snapshot.ReferredBonusGibPerDay != 3 {
		t.Fatalf("default terms: %+v", snapshot)
	}
	if snapshot.PaidReferrals != 20 || snapshot.EarnedGibPerDay != 60 || !snapshot.Capped {
		t.Fatalf("counts at the default cap: %+v", snapshot)
	}

	gib := int64(1024 * 1024 * 1024)
	vc.Retry()
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{
		ReferralCode:          "ABC123",
		TotalReferrals:        2,
		MaxReferrals:          10,
		BonusPerReferralBytes: 5 * gib,
		ReferredBonusBytes:    4 * gib,
		BonusPeriodSeconds:    24 * 60 * 60,
		HasReferralNetwork:    true,
	}, nil)
	snapshot = vc.GetSnapshot()
	if snapshot.MaxReferrals != 10 || snapshot.BonusGibPerDay != 5 || snapshot.ReferredBonusGibPerDay != 4 {
		t.Fatalf("server terms: %+v", snapshot)
	}
	if snapshot.PaidReferrals != 2 || snapshot.EarnedGibPerDay != 10 || snapshot.Capped || !snapshot.HasReferralNetwork {
		t.Fatalf("counts under the server cap: %+v", snapshot)
	}
}

// The root cause on Android and Apple: a lookup that failed in transport left
// the referral network unset, which read as "no referral network" and offered
// Add referral code. Only an answer says none; a failed lookup is failed.
func TestReferralNetworkFailedLookupIsNotNone(t *testing.T) {
	vc, testApi := newReferralTest(t)

	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkState != ReferralNetworkStateLoading {
		t.Fatalf("before the lookup: %+v", snapshot)
	}
	vc.RefreshReferralNetwork()
	// a lookup already out answers a second refresh
	vc.RefreshReferralNetwork()
	if _, network, _, _ := testApi.counts(); network != 1 {
		t.Fatalf("lookups out: %d", network)
	}
	testApi.takeNetwork(t).Result(nil, errors.New("dial tcp: no route to host"))
	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkState != ReferralNetworkStateFailed {
		t.Fatalf("a failed lookup must be failed, not none: %+v", snapshot)
	}

	// Try again shows loading, then the server's "none" answer
	vc.RefreshReferralNetwork()
	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkState != ReferralNetworkStateLoading {
		t.Fatalf("Try again: %+v", snapshot)
	}
	testApi.takeNetwork(t).Result(&GetReferralNetworkResult{
		Error: &GetReferralNetworkError{Message: "No referral network found"},
	}, nil)
	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkState != ReferralNetworkStateNone {
		t.Fatalf("the server's answer of none: %+v", snapshot)
	}

	vc.RefreshReferralNetwork()
	testApi.takeNetwork(t).Result(&GetReferralNetworkResult{
		Network: &ReferralNetwork{Name: "parent-network"},
	}, nil)
	snapshot := vc.GetSnapshot()
	if snapshot.ReferralNetworkState != ReferralNetworkStateLinked || snapshot.ReferralNetworkName != "parent-network" {
		t.Fatalf("linked: %+v", snapshot)
	}

	// a failed refresh keeps the answer shown
	vc.RefreshReferralNetwork()
	testApi.takeNetwork(t).Result(nil, errors.New("timeout"))
	snapshot = vc.GetSnapshot()
	if snapshot.ReferralNetworkState != ReferralNetworkStateLinked || snapshot.ReferralNetworkName != "parent-network" {
		t.Fatalf("a failed refresh must keep the shown answer: %+v", snapshot)
	}
}

// The root cause on Windows and Linux: every failed set, a transport failure
// included, read as "Invalid referral code". The outcome is a kind, and only
// the server's refusal of the code is invalid.
func TestReferralNetworkUpdateOutcomeKinds(t *testing.T) {
	cases := []struct {
		result  *SetNetworkReferralResult
		err     error
		outcome string
	}{
		{nil, errors.New("Post \"https://api.example/account/set-referral\": dial tcp: i/o timeout"), ReferralNetworkUpdateOutcomeFailed},
		{nil, nil, ReferralNetworkUpdateOutcomeFailed},
		{&SetNetworkReferralResult{}, nil, ReferralNetworkUpdateOutcomeLinked},
		{&SetNetworkReferralResult{Error: &SetNetworkReferralError{Message: "Invalid referral code"}}, nil, ReferralNetworkUpdateOutcomeInvalid},
		{&SetNetworkReferralResult{Error: &SetNetworkReferralError{Message: "Cannot set the same referral code as the current network"}}, nil, ReferralNetworkUpdateOutcomeInvalid},
		{&SetNetworkReferralResult{Error: &SetNetworkReferralError{Message: "Referral code has reached maximum number of referrals"}}, nil, ReferralNetworkUpdateOutcomeCapped},
		{&SetNetworkReferralResult{Error: &SetNetworkReferralError{Message: "Failed to create network referral"}}, nil, ReferralNetworkUpdateOutcomeFailed},
		{&SetNetworkReferralResult{Error: &SetNetworkReferralError{Message: "No referral code found for the current network"}}, nil, ReferralNetworkUpdateOutcomeFailed},
	}
	for _, c := range cases {
		if outcome := referralNetworkUpdateOutcomeFor(c.result, c.err); outcome != c.outcome {
			t.Errorf("result %+v err %v: outcome %q, want %q", c.result, c.err, outcome, c.outcome)
		}
	}

	// through the controller: a transport failure is failed, never invalid
	vc, testApi := newReferralTest(t)
	recorder := &referralOutcomeRecorder{}
	if !vc.UpdateReferralNetwork("abc123", recorder) {
		t.Fatal("a complete code was refused")
	}
	if snapshot := vc.GetSnapshot(); !snapshot.ReferralNetworkUpdating {
		t.Fatalf("a link in flight: %+v", snapshot)
	}
	_, callback := testApi.takeSet(t)
	callback.Result(nil, errors.New("dial tcp: connection refused"))
	if len(recorder.outcomes) != 1 || recorder.outcomes[0] != ReferralNetworkUpdateOutcomeFailed {
		t.Fatalf("outcomes %v", recorder.outcomes)
	}
	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkUpdating {
		t.Fatalf("the link ended: %+v", snapshot)
	}
}

// The update sheet's gate differed per app (exactly 6 untrimmed, 6 or more
// untrimmed, 6 or more trimmed), so "abc123 " could not be sent on Android,
// was refused on Apple and linked on Windows and Linux. The code is trimmed
// and upper-cased, and complete at exactly 6 characters.
func TestReferralCodeCompleteNormalizes(t *testing.T) {
	cases := []struct {
		code       string
		normalized string
		complete   bool
	}{
		{"abc123", "ABC123", true},
		{"abc123 ", "ABC123", true},
		{"\t abc123\n", "ABC123", true},
		{"abc12", "ABC12", false},
		{"abc1234", "ABC1234", false},
		{"", "", false},
		{"      ", "", false},
	}
	for _, c := range cases {
		if normalized := NormalizeReferralCode(c.code); normalized != c.normalized {
			t.Errorf("NormalizeReferralCode(%q) = %q, want %q", c.code, normalized, c.normalized)
		}
		if complete := ReferralCodeComplete(c.code); complete != c.complete {
			t.Errorf("ReferralCodeComplete(%q) = %v, want %v", c.code, complete, c.complete)
		}
	}

	vc, testApi := newReferralTest(t)
	recorder := &referralOutcomeRecorder{}
	if vc.UpdateReferralNetwork("abc12", recorder) {
		t.Fatal("an incomplete code was sent")
	}
	if !vc.UpdateReferralNetwork(" abc123 ", recorder) {
		t.Fatal("a complete code with spaces was refused")
	}
	// one link at a time
	if vc.UpdateReferralNetwork("XYZ789", recorder) {
		t.Fatal("a second link went out while one was in flight")
	}
	code, callback := testApi.takeSet(t)
	if code != "ABC123" {
		t.Fatalf("sent %q, want the normalized code", code)
	}
	callback.Result(&SetNetworkReferralResult{}, nil)
	if len(recorder.outcomes) != 1 || recorder.outcomes[0] != ReferralNetworkUpdateOutcomeLinked {
		t.Fatalf("outcomes %v", recorder.outcomes)
	}
	// a link reads the referral network and the code's counts again
	snapshot := vc.GetSnapshot()
	if snapshot.ReferralNetworkState != ReferralNetworkStateLoading {
		t.Fatalf("after a link the network is read again: %+v", snapshot)
	}
	if codeReads, networkReads, _, _ := testApi.counts(); codeReads != 1 || networkReads != 1 {
		t.Fatalf("reads after a link: code %d network %d", codeReads, networkReads)
	}
}

// A lookup asked before a link must not paint "none" over the link when it
// lands after it; the lookup after the link answers.
func TestReferralStaleLookupAfterLinkIsDropped(t *testing.T) {
	vc, testApi := newReferralTest(t)
	vc.RefreshReferralNetwork()
	staleLookup := testApi.takeNetwork(t)

	recorder := &referralOutcomeRecorder{}
	vc.UpdateReferralNetwork("ABC123", recorder)
	_, callback := testApi.takeSet(t)
	callback.Result(&SetNetworkReferralResult{}, nil)

	staleLookup.Result(&GetReferralNetworkResult{
		Error: &GetReferralNetworkError{Message: "No referral network found"},
	}, nil)
	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkState != ReferralNetworkStateLoading {
		t.Fatalf("a lookup from before the link was applied: %+v", snapshot)
	}
	testApi.takeNetwork(t).Result(&GetReferralNetworkResult{
		Network: &ReferralNetwork{Name: "parent-network"},
	}, nil)
	snapshot := vc.GetSnapshot()
	if snapshot.ReferralNetworkState != ReferralNetworkStateLinked || snapshot.ReferralNetworkName != "parent-network" {
		t.Fatalf("after the link: %+v", snapshot)
	}
}

// Unlink only acts on a linked referral network: a failed lookup is never
// unlinked (a destructive act on a guess), and an unlink ends at none.
func TestReferralUnlinkOnlyWhenLinked(t *testing.T) {
	vc, testApi := newReferralTest(t)
	recorder := &referralOutcomeRecorder{}

	vc.RefreshReferralNetwork()
	testApi.takeNetwork(t).Result(nil, errors.New("timeout"))
	if vc.UnlinkReferralNetwork(recorder) {
		t.Fatal("unlinked after a failed lookup")
	}

	vc.RefreshReferralNetwork()
	testApi.takeNetwork(t).Result(&GetReferralNetworkResult{Network: &ReferralNetwork{Name: "parent-network"}}, nil)
	if !vc.UnlinkReferralNetwork(recorder) {
		t.Fatal("unlink refused while linked")
	}
	testApi.takeUnlink(t).Result(nil, errors.New("timeout"))
	if len(recorder.outcomes) != 1 || recorder.outcomes[0] != ReferralNetworkUpdateOutcomeFailed {
		t.Fatalf("outcomes %v", recorder.outcomes)
	}
	if snapshot := vc.GetSnapshot(); snapshot.ReferralNetworkState != ReferralNetworkStateLinked {
		t.Fatalf("a failed unlink keeps the link: %+v", snapshot)
	}

	vc.UnlinkReferralNetwork(recorder)
	testApi.takeUnlink(t).Result(&UnlinkReferralNetworkResult{}, nil)
	if len(recorder.outcomes) != 2 || recorder.outcomes[1] != ReferralNetworkUpdateOutcomeUnlinked {
		t.Fatalf("outcomes %v", recorder.outcomes)
	}
	snapshot := vc.GetSnapshot()
	if snapshot.ReferralNetworkState != ReferralNetworkStateNone || snapshot.ReferralNetworkName != "" {
		t.Fatalf("after the unlink: %+v", snapshot)
	}
}

func (self *referralTestApi) polls() (armed []func(), cancelled int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]func(){}, self.pollActions...), self.pollCancelled
}

// The poll reads now on Start and again each interval until Stop; a Start
// while polling reads now and arms no second poll.
func TestReferralPollReadsEveryInterval(t *testing.T) {
	vc, testApi := newReferralTest(t)
	vc.Start()
	armed, _ := testApi.polls()
	if codeReads, _, _, _ := testApi.counts(); codeReads != 1 || len(armed) != 1 {
		t.Fatalf("Start: reads %d polls %d", codeReads, len(armed))
	}
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{ReferralCode: "ABC123"}, nil)

	vc.Start()
	armed, _ = testApi.polls()
	if codeReads, _, _, _ := testApi.counts(); codeReads != 1 || len(armed) != 1 {
		t.Fatalf("Start while polling: reads %d polls %d", codeReads, len(armed))
	}
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{ReferralCode: "ABC123"}, nil)

	// the interval passes: a read, and the next poll armed
	armed[0]()
	armed, _ = testApi.polls()
	if codeReads, _, _, _ := testApi.counts(); codeReads != 1 || len(armed) != 2 {
		t.Fatalf("a poll: reads %d polls %d", codeReads, len(armed))
	}
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{ReferralCode: "ABC123"}, nil)

	_, cancelledBefore := testApi.polls()
	vc.Stop()
	if _, cancelled := testApi.polls(); cancelled != cancelledBefore+1 {
		t.Fatalf("Stop left the poll armed: cancelled %d, before %d", cancelled, cancelledBefore)
	}
}

// Snapshot listeners hear a change.
type referralSnapshotRecorder struct {
	snapshots chan *ReferralSnapshot
}

func (self *referralSnapshotRecorder) ReferralSnapshotChanged(snapshot *ReferralSnapshot) {
	self.snapshots <- snapshot
}

func TestReferralSnapshotListenerHearsChanges(t *testing.T) {
	vc, testApi := newReferralTest(t)
	recorder := &referralSnapshotRecorder{snapshots: make(chan *ReferralSnapshot, 16)}
	sub := vc.AddSnapshotListener(recorder)
	defer sub.Close()

	vc.Start()
	testApi.takeCode(t).Result(&GetNetworkReferralCodeResult{ReferralCode: "ABC123", TotalReferrals: 1}, nil)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case snapshot := <-recorder.snapshots:
			if snapshot.LoadState == ReferralLoadLoaded && snapshot.ReferralCode == "ABC123" {
				return
			}
		case <-deadline:
			t.Fatal("the listener never heard the loaded snapshot")
		}
	}
}

// An app with no device while disconnected opens the controller on its api;
// the reads go through that api.
func TestReferralApiOpenerReadsThroughTheApi(t *testing.T) {
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/account/referral-code":
			json.NewEncoder(w).Encode(map[string]any{"referral_code": "ABC123", "total_referrals": 2})
		case "/account/referral-network":
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "No referral network found"}})
		default:
			http.NotFound(w, r)
		}
	}))
	vc := api.OpenReferralCodeViewController()
	defer vc.Close()
	recorder := &referralSnapshotRecorder{snapshots: make(chan *ReferralSnapshot, 16)}
	sub := vc.AddSnapshotListener(recorder)
	defer sub.Close()

	vc.Start()
	vc.RefreshReferralNetwork()
	deadline := time.After(5 * time.Second)
	for {
		snapshot := vc.GetSnapshot()
		if snapshot.LoadState == ReferralLoadLoaded && snapshot.ReferralNetworkState == ReferralNetworkStateNone {
			if snapshot.ReferralCode != "ABC123" || snapshot.TotalReferrals != 2 {
				t.Fatalf("read through the api: %+v", snapshot)
			}
			return
		}
		select {
		case <-recorder.snapshots:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatalf("the reads never landed: %+v", vc.GetSnapshot())
		}
	}
}

// A screen with no controller (signed out, or a preview) drew a zero value,
// "0 GiB/day" and "0 / 0", on Linux. The default snapshot is the one a
// controller starts with: loading, with the default terms.
func TestDefaultReferralSnapshotHasTheDefaultTerms(t *testing.T) {
	snapshot := DefaultReferralSnapshot()
	if snapshot.LoadState != ReferralLoadLoading || snapshot.ReferralNetworkState != ReferralNetworkStateLoading {
		t.Fatalf("states: %+v", snapshot)
	}
	if snapshot.MaxReferrals != 20 || snapshot.BonusGibPerDay != 3 || snapshot.ReferredBonusGibPerDay != 3 {
		t.Fatalf("terms: %+v", snapshot)
	}
	if snapshot.ReferralCode != "" || snapshot.TotalReferrals != 0 || snapshot.PaidReferrals != 0 ||
		snapshot.EarnedGibPerDay != 0 || snapshot.Capped {
		t.Fatalf("counts: %+v", snapshot)
	}

	vc, _ := newReferralTest(t)
	if *snapshot != *vc.GetSnapshot() {
		t.Fatalf("default %+v, a new controller's %+v", snapshot, vc.GetSnapshot())
	}
}
