package sdk

// Release receipts (owner, 2026-12-12; connect net_extender_directory_receipt.go):
// the fetcher keeps the receipts each answer returns, sends them all with the
// next request, keeps them through a refusal or a restart of the same
// identity, and drops them for another identity or once no answer has named
// them for their lifetime.

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// An answer of contract R with receipts.
func testReleaseAnswerWithReceipts(outcome string, receipts []string, records ...string) string {
	answerBytes, _ := json.Marshal(map[string]any{
		"records":   records,
		"epoch":     1,
		"count":     3,
		"probation": false,
		"outcome":   outcome,
		"receipts":  receipts,
	})
	return string(answerBytes)
}

func (self *testReleaseHarness) receipts() []string {
	receipts, _ := self.fetcher.boundReceipts()
	return receipts
}

func TestExtenderReleaseSendsTheReceiptsItKeeps(t *testing.T) {
	harness := newTestReleaseHarness(t, nil)
	harness.setByJwt(testReleaseByJwt(t, connect.NewId(), connect.NewId()))
	unbind := harness.fetcher.bind(harness.credential)

	post := harness.nextPost()
	if !post.args.KeepsReceipts || len(post.args.Receipts) != 0 {
		t.Fatalf("the first request named %+v, want receipts kept and none sent", post.args)
	}
	post.answer(testReleaseAnswerWithReceipts(
		"ok",
		[]string{"receipt-1", "receipt-2"},
		harness.gatedRecord(testReleaseExtenderKey(t), harness.clock.Now(), "192.0.2.10"),
	))
	harness.requireParked("the release")
	if receipts := harness.receipts(); !slices.Equal(receipts, []string{"receipt-1", "receipt-2"}) {
		t.Fatalf("kept %v", receipts)
	}
	if stats := harness.fetcher.statsValue(); stats.ReceiptCount != 2 {
		t.Fatalf("stats %+v", stats)
	}

	// they go with the next request, and a refusal, which names none, keeps them
	harness.fetcher.trigger(extenderReleaseTriggerRequest)
	harness.requireParked("a trigger after the answer")
	harness.advanceToDue()
	post = harness.nextPost()
	if !slices.Equal(post.args.Receipts, []string{"receipt-1", "receipt-2"}) {
		t.Fatalf("the next request sent %v", post.args.Receipts)
	}
	post.answer(testReleaseAnswer("rate_limited", 60))
	harness.requireParked("the refusal")
	if receipts := harness.receipts(); !slices.Equal(receipts, []string{"receipt-1", "receipt-2"}) {
		t.Fatalf("a refusal left %v", receipts)
	}

	// an answer that names receipts replaces them
	harness.fetcher.trigger(extenderReleaseTriggerRequest)
	harness.requireParked("a trigger after the refusal")
	harness.advanceToDue()
	harness.nextPost().answer(testReleaseAnswerWithReceipts("ok", []string{"receipt-3"}))
	harness.requireParked("the replacing answer")
	if receipts := harness.receipts(); !slices.Equal(receipts, []string{"receipt-3"}) {
		t.Fatalf("the answer's receipts did not replace the kept ones: %v", receipts)
	}

	// a restart of the same identity keeps them
	unbind()
	harness.fetcher.Close()
	restarted := newExtenderReleaseFetcher(
		context.Background(),
		harness.directory,
		"https://api."+testReleaseNetworkHost,
		nil,
		nil,
		harness.store,
		harness.settings,
		nil,
	)
	defer restarted.Close()
	harness.fetcher = restarted
	restarted.setEnabled(true)
	restarted.bind(harness.credential)
	harness.requireParked("a restart of the same identity")
	if receipts := harness.receipts(); !slices.Equal(receipts, []string{"receipt-3"}) {
		t.Fatalf("a restart kept %v", receipts)
	}

	// another identity's are not its own
	harness.setByJwt(testReleaseByJwt(t, connect.NewId(), connect.NewId()))
	restarted.credentialChanged()
	if post := harness.nextPost(); len(post.args.Receipts) != 0 {
		t.Fatalf("another identity sent %v", post.args.Receipts)
	}
	if receipts := harness.receipts(); len(receipts) != 0 {
		t.Fatalf("another identity holds %v", receipts)
	}
}

// Receipts no answer has named for their lifetime are past every window, and
// are dropped; an empty list an answer names empties them.
func TestExtenderReleaseReceiptsExpireAndEmpty(t *testing.T) {
	harness := newTestReleaseHarness(t, nil)
	harness.setByJwt(testReleaseByJwt(t, connect.NewId(), connect.NewId()))
	harness.fetcher.bind(harness.credential)
	harness.nextPost().answer(testReleaseAnswerWithReceipts("ok", []string{"receipt-1"}))
	harness.requireParked("the release")

	harness.fetcher.trigger(extenderReleaseTriggerRequest)
	harness.requireParked("a trigger after the answer")
	harness.advanceToDue()
	harness.nextPost().answer(testReleaseAnswerWithReceipts("empty", []string{}))
	harness.requireParked("an empty list")
	if receipts := harness.receipts(); len(receipts) != 0 {
		t.Fatalf("an empty list left %v", receipts)
	}

	harness.fetcher.trigger(extenderReleaseTriggerRequest)
	harness.requireParked("another trigger")
	harness.advanceToDue()
	harness.nextPost().answer(testReleaseAnswerWithReceipts("ok", []string{"receipt-2"}))
	harness.requireParked("the next release")
	harness.clock.advance(extenderReleaseReceiptLifetime - time.Second)
	if receipts := harness.receipts(); !slices.Equal(receipts, []string{"receipt-2"}) {
		t.Fatalf("within their lifetime the receipts were %v", receipts)
	}
	harness.clock.advance(2 * time.Second)
	if receipts := harness.receipts(); len(receipts) != 0 {
		t.Fatalf("past their lifetime the receipts were %v", receipts)
	}
}

// The parser keeps the receipts an answer names, at most the most a request
// carries, and reads a null or malformed list as none named.
func TestExtenderReleaseAnswerReadsReceipts(t *testing.T) {
	settings := defaultExtenderReleaseSettings()
	many := []string{}
	for range connect.ExtenderReleaseReceiptMaxCount + 4 {
		many = append(many, "receipt")
	}
	for _, c := range []struct {
		body     string
		present  bool
		receipts []string
	}{
		{body: `{"records":[],"outcome":"ok"}`},
		{body: `{"records":[],"outcome":"ok","receipts":null}`},
		{body: `{"records":[],"outcome":"ok","receipts":"receipt"}`},
		{body: `{"records":[],"outcome":"ok","receipts":[]}`, present: true, receipts: []string{}},
		{body: testReleaseAnswerWithReceipts("ok", []string{"a", "b"}), present: true, receipts: []string{"a", "b"}},
		{body: testReleaseAnswerWithReceipts("ok", many), present: true, receipts: many[:connect.ExtenderReleaseReceiptMaxCount]},
	} {
		answer, err := parseExtenderReleaseAnswer([]byte(c.body), settings)
		if err != nil {
			t.Fatal(err)
		}
		if answer.receiptsPresent != c.present || !slices.Equal(answer.receipts, c.receipts) {
			t.Fatalf("%s read as %v (named %t)", c.body, answer.receipts, answer.receiptsPresent)
		}
	}
}

// A state file written with receipts reads in a release that predates them,
// and one written without them reads here: the version stays.
func TestExtenderReleaseStateKeepsItsVersionWithReceipts(t *testing.T) {
	state := &extenderReleaseStoredState{
		Version:        extenderReleaseStateVersion,
		IdentityDigest: "digest",
		Receipts:       []string{"receipt-1"},
		ReceiptsTimeMs: 1,
	}
	stateBytes, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	// the fields a release that predates receipts reads
	older := struct {
		Version        int    `json:"version"`
		IdentityDigest string `json:"identity"`
	}{}
	if err := json.Unmarshal(stateBytes, &older); err != nil || older.Version != extenderReleaseStateVersion || older.IdentityDigest != "digest" {
		t.Fatalf("an older release read %+v, %v", older, err)
	}
	withoutReceipts := &extenderReleaseStoredState{}
	if err := json.Unmarshal([]byte(`{"version":1,"identity":"digest"}`), withoutReceipts); err != nil || len(withoutReceipts.Receipts) != 0 {
		t.Fatalf("a file without receipts read %+v, %v", withoutReceipts, err)
	}
}
