//go:build !ios_extension

package sdk

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Drives a referral code field with no clock and no network: the check delay
// is an action the test fires, and every check waits for the test's answer.
type referralCodeEntryTest struct {
	stateLock sync.Mutex
	delays    []time.Duration
	actions   []func()
	cancelled int
	codes     []string
	answers   []func(valid bool, capped bool, ok bool)
}

func newReferralCodeEntryTest(t *testing.T) (*ReferralCodeEntry, *referralCodeEntryTest) {
	t.Helper()
	test := &referralCodeEntryTest{}
	settings := defaultReferralCodeEntrySettings()
	settings.afterFunc = func(timeout time.Duration, action func()) func() {
		test.stateLock.Lock()
		defer test.stateLock.Unlock()
		test.delays = append(test.delays, timeout)
		test.actions = append(test.actions, action)
		return func() {
			test.stateLock.Lock()
			defer test.stateLock.Unlock()
			test.cancelled += 1
		}
	}
	check := func(code string, done func(valid bool, capped bool, ok bool)) {
		test.stateLock.Lock()
		defer test.stateLock.Unlock()
		test.codes = append(test.codes, code)
		test.answers = append(test.answers, done)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	entry := newReferralCodeEntry(ctx, settings, check)
	t.Cleanup(entry.Close)
	return entry, test
}

// Fires the latest check delay.
func (self *referralCodeEntryTest) fireDelay(t *testing.T) {
	t.Helper()
	self.stateLock.Lock()
	if len(self.actions) == 0 {
		self.stateLock.Unlock()
		t.Fatal("no check delay is armed")
	}
	action := self.actions[len(self.actions)-1]
	self.stateLock.Unlock()
	action()
}

// Answers the oldest check out.
func (self *referralCodeEntryTest) answer(t *testing.T, valid bool, capped bool, ok bool) string {
	t.Helper()
	self.stateLock.Lock()
	if len(self.answers) == 0 {
		self.stateLock.Unlock()
		t.Fatal("no check is out")
	}
	code, done := self.codes[0], self.answers[0]
	self.codes, self.answers = self.codes[1:], self.answers[1:]
	self.stateLock.Unlock()
	done(valid, capped, ok)
	return code
}

func (self *referralCodeEntryTest) checksOut() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.answers)
}

// The root cause on Windows: the sign-up sent the code with network create
// only once its check had passed, so a code pasted and submitted within the
// check delay, or one whose check failed, created a network with no referrer.
// Every typed code goes with create unless its check refused it.
func TestReferralCodeEntrySendsCodeNotYetChecked(t *testing.T) {
	entry, test := newReferralCodeEntryTest(t)

	entry.SetCode(" abc123 ")
	snapshot := entry.GetSnapshot()
	if snapshot.Code != "ABC123" || snapshot.Verdict != ReferralCodeVerdictUnchecked {
		t.Fatalf("within the check delay: %+v", snapshot)
	}
	if snapshot.CreateCode != "ABC123" {
		t.Fatalf("a code within the check delay must go with create: %+v", snapshot)
	}

	// the check is out
	test.fireDelay(t)
	if snapshot := entry.GetSnapshot(); snapshot.Verdict != ReferralCodeVerdictChecking || snapshot.CreateCode != "ABC123" {
		t.Fatalf("while the check is out: %+v", snapshot)
	}
	// the check did not answer: the server checks the code again on create
	if code := test.answer(t, false, false, false); code != "ABC123" {
		t.Fatalf("checked %q", code)
	}
	if snapshot := entry.GetSnapshot(); snapshot.Verdict != ReferralCodeVerdictCheckFailed || snapshot.CreateCode != "ABC123" {
		t.Fatalf("a failed check must still send the code: %+v", snapshot)
	}
}

// The check waits out 400 ms of no edits, and the server's verdict decides:
// a valid code goes with create, an invalid or capped one does not.
func TestReferralCodeEntryVerdicts(t *testing.T) {
	cases := []struct {
		valid      bool
		capped     bool
		verdict    string
		createCode string
	}{
		{true, false, ReferralCodeVerdictValid, "ABC123"},
		{false, false, ReferralCodeVerdictInvalid, ""},
		{true, true, ReferralCodeVerdictCapped, ""},
	}
	for _, c := range cases {
		entry, test := newReferralCodeEntryTest(t)
		entry.SetCode("abc123")
		test.stateLock.Lock()
		delay := test.delays[len(test.delays)-1]
		test.stateLock.Unlock()
		if delay != 400*time.Millisecond {
			t.Errorf("check delay %s", delay)
		}
		test.fireDelay(t)
		test.answer(t, c.valid, c.capped, true)
		snapshot := entry.GetSnapshot()
		if snapshot.Verdict != c.verdict || snapshot.CreateCode != c.createCode {
			t.Errorf("valid %v capped %v: %+v", c.valid, c.capped, snapshot)
		}
	}
}

// An edit drops the pending check, and an answer about an older code does
// nothing; the same code after normalizing is no edit.
func TestReferralCodeEntryStaleAnswerIsDropped(t *testing.T) {
	entry, test := newReferralCodeEntryTest(t)
	entry.SetCode("abc123")
	test.fireDelay(t)

	entry.SetCode("xyz789")
	// the invalid answer about ABC123 lands after the edit
	test.answer(t, false, false, true)
	snapshot := entry.GetSnapshot()
	if snapshot.Code != "XYZ789" || snapshot.Verdict != ReferralCodeVerdictUnchecked || snapshot.CreateCode != "XYZ789" {
		t.Fatalf("a stale answer was applied: %+v", snapshot)
	}

	test.fireDelay(t)
	test.answer(t, true, false, true)
	// the same code, typed differently, keeps its verdict and asks nothing
	entry.SetCode(" Xyz789")
	if snapshot := entry.GetSnapshot(); snapshot.Verdict != ReferralCodeVerdictValid || test.checksOut() != 0 {
		t.Fatalf("an unchanged code: %+v, checks out %d", snapshot, test.checksOut())
	}

	// clearing the field sends no code
	entry.SetCode("")
	if snapshot := entry.GetSnapshot(); snapshot.Code != "" || snapshot.CreateCode != "" {
		t.Fatalf("an empty field: %+v", snapshot)
	}
}

// Done on the keyboard checks now; it asks again after a failed check, and
// not while a check is out.
func TestReferralCodeEntryCheckNow(t *testing.T) {
	entry, test := newReferralCodeEntryTest(t)
	entry.CheckNow()
	if test.checksOut() != 0 {
		t.Fatal("an empty field was checked")
	}

	entry.SetCode("abc123")
	entry.CheckNow()
	entry.CheckNow()
	if test.checksOut() != 1 {
		t.Fatalf("checks out %d", test.checksOut())
	}
	// the check delay that was armed does nothing now
	test.fireDelay(t)
	if test.checksOut() != 1 {
		t.Fatalf("the check delay checked again: %d", test.checksOut())
	}
	test.answer(t, false, false, false)
	entry.CheckNow()
	if test.checksOut() != 1 {
		t.Fatalf("a failed check was not asked again: %d", test.checksOut())
	}
	test.answer(t, true, false, true)
	if snapshot := entry.GetSnapshot(); snapshot.Verdict != ReferralCodeVerdictValid {
		t.Fatalf("after the retry: %+v", snapshot)
	}
}
