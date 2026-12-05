//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A deterministic private test input. It is never a literal or a diagnostic.
func testSidecarRecoveryInput(t *testing.T, badChecksum bool) []byte {
	t.Helper()
	code, err := sidecar.NewRecoveryCode(bytes.NewReader(make([]byte, 16)))
	if err != nil {
		t.Fatal("cannot allocate the test recovery input")
	}
	defer code.Erase()
	words, err := code.Words()
	if err != nil || len(words) != 12 {
		t.Fatal("cannot construct the test recovery input")
	}
	defer clear(words)
	if badChecksum {
		// A zero-entropy code begins with 11 equal words. Replacing its
		// last word by the first keeps the entropy and zeroes its checksum.
		words[len(words)-1] = words[0]
	}
	return []byte(strings.Join(words, " "))
}

func testSidecarRecover(t *testing.T, app *Sidecar, input []byte) *SidecarRecoveryResult {
	t.Helper()
	type answer struct {
		result      *SidecarRecoveryResult
		receivedErr bool
	}
	answers := make(chan answer, 2)
	app.RecoverWithCode(input, connect.NewApiCallback[*SidecarRecoveryResult](func(result *SidecarRecoveryResult, err error) {
		answers <- answer{result, err != nil}
	}))
	clear(input)
	select {
	case got := <-answers:
		if got.receivedErr || got.result == nil {
			t.Fatal("the SDK entry did not return a sanitized recovery result")
		}
		select {
		case <-answers:
			t.Fatal("the SDK entry called its callback twice")
		default:
		}
		return got.result
	case <-time.After(3 * time.Second):
		t.Fatal("the SDK entry did not answer")
		return nil
	}
}

func TestSidecarRecoveryEntryChecksWordsBeforeUsingTheLocalProfile(t *testing.T) {
	// The empty core cannot recover. The bad checksum must be distinguished
	// from this lack of a signed-in profile, not reach the core operation.
	app := &Sidecar{ctx: t.Context(), local: &sidecar.Sidecar{}}
	want := []struct {
		input []byte
		code  string
	}{
		{[]byte("not a recovery entry"), SidecarCodeRecoveryWords},
		{testSidecarRecoveryInput(t, true), SidecarCodeRecoveryChecksum},
		{testSidecarRecoveryInput(t, false), SidecarCodeRecoveryNotReady},
	}
	for _, check := range want {
		reply := testSidecarRecover(t, app, check.input)
		if reply.Ok || reply.Phase != "" || reply.Code != check.code || reply.MemberId != nil || len(reply.StatementId) != 0 {
			t.Fatal("the local preflight did not refuse before any signed recovery action")
		}
	}
}

// The SDK's Close marks the handle closed before listener drain and context
// cancellation. In that interval the old profile cannot parse a new entry.
func TestSidecarRecoveryEntryRefusesClosingProfileBeforeParsing(t *testing.T) {
	app := &Sidecar{ctx: t.Context(), local: &sidecar.Sidecar{}, closed: true}
	if app.ctx.Err() != nil {
		t.Fatal("the test context was already canceled")
	}
	result := testSidecarRecover(t, app, []byte("invalid entry must not be parsed"))
	if result.Ok || result.Phase != "" || result.Code != SidecarCodeRecoveryNotReady {
		t.Fatal("the closing profile accepted input before its context ended")
	}
}

type testSidecarRecoveryRemote struct {
	sidecarBackend
	calls atomic.Int64
}

func (self *testSidecarRecoveryRemote) call(context.Context, string, any, bool, any) error {
	self.calls.Add(1)
	return errors.New("a recovery submission must not reach control mode")
}

func TestSidecarRecoveryEntryNeverUsesRemoteControl(t *testing.T) {
	remote := &testSidecarRecoveryRemote{}
	app := &Sidecar{ctx: t.Context(), remote: remote}
	reply := testSidecarRecover(t, app, testSidecarRecoveryInput(t, false))
	if reply.Ok || reply.Code != SidecarCodeRecoveryLocalOnly || reply.Phase != "" || remote.calls.Load() != 0 {
		t.Fatal("a remote-mode SDK did not refuse recovery without a control call")
	}
}

func TestSidecarRecoveryEntryErasesAndRedactsAPanic(t *testing.T) {
	input := testSidecarRecoveryInput(t, false)
	defer clear(input)
	code, err := sidecar.ParseRecoveryCode(string(input))
	if err != nil {
		t.Fatal("the generated fixture input was not accepted locally")
	}
	reply := runSidecarAppRecovery(t.Context(), code, func(context.Context, *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error) {
		panic(errors.New(string(input)))
	})
	if reply.Ok || reply.Phase != "" || reply.Code != SidecarCodeRecoveryRetry {
		t.Fatal("an internal panic was not converted to a fixed failure")
	}
	if _, err := code.Words(); !errors.Is(err, sidecar.ErrRecoveryCodeErased) {
		t.Fatal("the parsed recovery code survived the operation")
	}
	assertSidecarRecoveryNoPhrase(t, reply, input)
}

func TestSidecarRecoveryEntryReportsOnlyWhitelistedCoreData(t *testing.T) {
	input := testSidecarRecoveryInput(t, false)
	defer clear(input)
	member := sidecar.Id{1}
	publicId := bytes.Repeat([]byte{7}, 32)
	deadline := time.UnixMilli(1893456000000).UTC()
	privateErr := errors.New(string(input))
	recovery := &sidecar.SidecarRecovery{
		Phase: sidecar.SidecarRecoveryPending, MemberId: member, StatementId: publicId, Proposal: true,
		ActivatesAfter: deadline, OfferRotate: true, Waiting: string(input),
		Entry: &bridge.AuthPin{Version: 12, Chain: bytes.Clone(input)},
		Repos: []*sidecar.GkmRecoveryRepo{{Waiting: privateErr}},
	}
	result := sidecarAppRecoveryResult(recovery, nil)
	if result.Ok || result.OfferRotate || result.Phase != SidecarRecoveryPhasePending || !result.Proposal ||
		result.MemberId == nil || result.MemberId.String() != member.String() || result.ActivatesAfterMillis != deadline.UnixMilli() ||
		result.PostedVersion != 12 || !bytes.Equal(result.StatementId, publicId) {
		t.Fatal("pending recovery did not expose exactly the public progress")
	}
	assertSidecarRecoveryNoPhrase(t, result, input)
	recovery.Phase = sidecar.SidecarRecoveryAdmitted
	result = sidecarAppRecoveryResult(recovery, privateErr)
	if result.Ok || result.OfferRotate || result.ActivatesAfterMillis != 0 ||
		result.Phase != SidecarRecoveryPhaseAdmitted || result.Code != SidecarCodeRecoveryRetry {
		t.Fatal("an admitted but unanchored profile was marked recovered")
	}
	assertSidecarRecoveryNoPhrase(t, result, input)
	recovery.Phase = sidecar.SidecarRecoveryAnchored
	result = sidecarAppRecoveryResult(recovery, nil)
	if !result.Ok || !result.OfferRotate || result.Phase != SidecarRecoveryPhaseAnchored || result.Code != "" {
		t.Fatal("the anchored result lost its valid success and rotation offer")
	}
	assertSidecarRecoveryNoPhrase(t, result, input)
	recovery.Phase = sidecar.SidecarRecoveryStopped
	result = sidecarAppRecoveryResult(recovery, privateErr)
	if result.Ok || result.OfferRotate || result.Phase != SidecarRecoveryPhaseStopped || result.Code != SidecarCodeRecoveryStopped {
		t.Fatal("a failed anchor did not produce a fixed stop")
	}
	assertSidecarRecoveryNoPhrase(t, result, input)
	recovery.Phase = sidecar.SidecarRecoveryPhase(input)
	recovery.StatementId = input
	result = sidecarAppRecoveryResult(recovery, privateErr)
	if result.Ok || result.Phase != "" || result.Code != SidecarCodeRecoveryRetry || len(result.StatementId) != 0 {
		t.Fatal("unknown core data escaped the result allowlist")
	}
	assertSidecarRecoveryNoPhrase(t, result, input)
}

func TestSidecarRecoveryEntryDoesNotDiscloseBindingExistence(t *testing.T) {
	for _, err := range []error{sidecar.ErrSidecarRecoveryNoBinding, sidecar.ErrSidecarRecoveryUnbound} {
		result := sidecarAppRecoveryResult(nil, err)
		if result.Ok || result.Phase != "" || result.Code != SidecarCodeRecoveryCodeNotCurrent || result.MemberId != nil {
			t.Fatal("a wrong recovery context exposed binding detail")
		}
	}
}

func assertSidecarRecoveryNoPhrase(t *testing.T, result *SidecarRecoveryResult, input []byte) {
	t.Helper()
	wire, err := json.Marshal(result)
	if err != nil || bytes.Contains(wire, input) || bytes.Contains(wire, []byte(base64.StdEncoding.EncodeToString(input))) {
		t.Fatal("the public result did not keep private recovery text out of its wire encoding")
	}
}

func TestSidecarRecoveryEntryErasesAfterCancellation(t *testing.T) {
	input := testSidecarRecoveryInput(t, false)
	defer clear(input)
	code, err := sidecar.ParseRecoveryCode(string(input))
	if err != nil {
		t.Fatal("could not parse the generated fixture input")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	result := runSidecarAppRecovery(ctx, code, func(context.Context, *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error) {
		called = true
		return nil, nil
	})
	if called || result.Ok || result.Code != SidecarCodeRecoveryRetry {
		t.Fatal("the canceled recovery did not stop before delegation")
	}
	if _, err := code.Words(); !errors.Is(err, sidecar.ErrRecoveryCodeErased) {
		t.Fatal("a canceled recovery retained its parsed input")
	}
}

func TestSidecarRecoveryEntryContainsAHostCallbackException(t *testing.T) {
	input := testSidecarRecoveryInput(t, false)
	defer clear(input)
	answers := 0
	deliverSidecarRecoveryResult(connect.NewApiCallback(func(*SidecarRecoveryResult, error) {
		answers++
		panic(string(input))
	}), &SidecarRecoveryResult{Code: SidecarCodeRecoveryRetry})
	if answers != 1 {
		t.Fatal("an exception changed the one-shot delivery")
	}
}
