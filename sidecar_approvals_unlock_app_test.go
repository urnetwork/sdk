//go:build !ios_extension && !js && !ios && !android && !sidecar_http && !sdk_mobile_bind

package sdk

// Approving what this computer's own agent asks in the app's own process (sidecar_approvals_unlock_app.go), as a Mac app
// does, over a system that stands in: what each answer of the system comes to, that the key's one prompt shows the
// request, and that what no rule lets the unlock approve opens no prompt.

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Has the app's system prompts be host for the test.
func setTestAppUnlock(t *testing.T, host SidecarPersonUnlock) {
	t.Helper()
	sidecarAppUnlockAsker.set(host)
	t.Cleanup(func() { sidecarAppUnlockAsker.set(nil) })
}

// The prompt shows the core's words with the request's code, an unlock is one, and each other end has the reason that the
// page says.
func TestSidecarAppUnlockReasons(t *testing.T) {
	prompt := &sidecar.PersonUnlockPrompt{Purpose: sidecar.PersonUnlockApprove, Act: "send mail to someone@example.com", Agent: "lead", Code: "K7Q2"}
	reasonOf := func(err error) sidecar.PersonUnlockReason {
		var refusal *sidecar.PersonUnlockRefusal
		if !errors.As(err, &refusal) {
			return ""
		}
		return refusal.Reason
	}
	setTestAppUnlock(t, nil)
	if err := sidecarAppUnlockAsker.Unlock(t.Context(), prompt); reasonOf(err) != sidecar.PersonUnlockUnsupported {
		t.Errorf("an app that sets no prompts: %v", err)
	}
	for name, each := range map[string]struct {
		say  func(answer *SidecarPersonUnlockAnswer)
		want sidecar.PersonUnlockReason
	}{
		"unlocked":           {say: func(answer *SidecarPersonUnlockAnswer) { answer.Unlocked() }},
		"cancelled":          {say: func(answer *SidecarPersonUnlockAnswer) { answer.NotUnlocked(-2) }, want: sidecar.PersonUnlockDeclined},
		"no password set":    {say: func(answer *SidecarPersonUnlockAnswer) { answer.NotUnlocked(-5) }, want: sidecar.PersonUnlockNotSetUp},
		"an unknown code":    {say: func(answer *SidecarPersonUnlockAnswer) { answer.NotUnlocked(-4711) }, want: sidecar.PersonUnlockFailed},
		"the key said no":    {say: func(answer *SidecarPersonUnlockAnswer) { answer.NotSigned(SidecarPresenceKeyRefused) }, want: sidecar.PersonUnlockDeclined},
		"no passcode":        {say: func(answer *SidecarPersonUnlockAnswer) { answer.NotSigned(SidecarPresenceKeyNoPasscode) }, want: sidecar.PersonUnlockNotSetUp},
		"the key is not one": {say: func(answer *SidecarPersonUnlockAnswer) { answer.NotSigned(SidecarPresenceKeyLost) }, want: sidecar.PersonUnlockFailed},
	} {
		host := newTestPersonUnlock()
		sidecarAppUnlockAsker.set(host)
		result := make(chan error, 1)
		go func() { result <- sidecarAppUnlockAsker.Unlock(t.Context(), prompt) }()
		testSecretWait(t, "the prompt", host.asks)
		if host.words != prompt.Words() || !strings.Contains(host.words, "K7Q2") || !strings.Contains(host.words, "someone@example.com") {
			t.Errorf("%s: the prompt says %q", name, host.words)
		}
		each.say(host.answer)
		if err := <-result; reasonOf(err) != each.want || (err == nil) != (each.want == "") {
			t.Errorf("%s: %v, want %q", name, err, each.want)
		}
	}

	// a page that closes takes the prompt off the screen, and what it still says counts for nothing
	ctx, cancel := context.WithCancel(t.Context())
	host := newTestPersonUnlock()
	sidecarAppUnlockAsker.set(host)
	result := make(chan error, 1)
	go func() { result <- sidecarAppUnlockAsker.Unlock(ctx, prompt) }()
	testSecretWait(t, "the prompt", host.asks)
	cancel()
	testSecretWait(t, "its end", host.cancels)
	host.answer.Unlocked()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("a page that closed: %v", err)
	}
}

// The key signs the act's bytes in the one prompt that shows the request, and in no other: a no signs nothing.
func TestSidecarAppKeyShowsTheRequest(t *testing.T) {
	world := newTestPresenceKeyWorld(t)
	register := world.add(t)
	addedCount := len(world.host.asked())
	unlocker := &sidecarAppUnlocker{owner: world.local}
	key, ok := unlocker.key().(sidecar.PresenceWordsProvider)
	if !ok {
		t.Fatal("the core would ask for the unlock and then for the key")
	}
	name := testPresenceInstance + "/" + hex.EncodeToString(register.GetKeyId())
	message, words := []byte("the bytes of one decision"), "approve: share a folder, asked by lead (request K7Q2)"
	digest := sha256.Sum256(message)
	type answer struct {
		evidence *bridge.WebAuthnEvidence
		err      error
	}
	ask := func(say func(host *testPersonUnlock)) (*testPersonUnlock, answer) {
		host, answers := newTestPersonUnlock(), make(chan answer, 1)
		setTestAppUnlock(t, host)
		go func() {
			evidence, err := key.AssertWords(t.Context(), register.GetKeyId(), message, words)
			answers <- answer{evidence, err}
		}()
		testSecretWait(t, "the prompt", host.asks)
		say(host)
		return host, <-answers
	}

	host, signed := ask(func(host *testPersonUnlock) {
		var private *ecdsa.PrivateKey
		world.host.set(func() { private = world.host.keys[host.name] })
		if private == nil {
			t.Errorf("the prompt is for the key %q, want %q", host.name, name)
			host.answer.NotSigned(SidecarPresenceKeyLost)
			return
		}
		signature, err := private.Sign(cryptorand.Reader, digest[:], crypto.SHA256)
		if err != nil {
			t.Error(err)
		}
		host.answer.Signed(signature)
	})
	connect.AssertEqual(t, []string{host.name, host.message, host.words}, []string{name, string(message), words})
	if signed.err != nil {
		t.Fatal(signed.err)
	}
	publicKey, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), register.GetPublicKey())
	if err != nil || !ecdsa.VerifyASN1(publicKey, digest[:], signed.evidence.GetSignature()) || string(signed.evidence.GetKeyId()) != string(register.GetKeyId()) {
		t.Errorf("the evidence: %+v, %v", signed.evidence, err)
	}

	for name, each := range map[string]struct {
		say  func(host *testPersonUnlock)
		want sidecar.PersonUnlockReason
	}{
		"a no":      {say: func(host *testPersonUnlock) { host.answer.NotSigned(SidecarPresenceKeyRefused) }, want: sidecar.PersonUnlockDeclined},
		"an unlock": {say: func(host *testPersonUnlock) { host.answer.Unlocked() }, want: sidecar.PersonUnlockFailed},
	} {
		_, refused := ask(each.say)
		var refusal *sidecar.PersonUnlockRefusal
		if refused.evidence != nil || !errors.As(refused.err, &refusal) || refusal.Reason != each.want {
			t.Errorf("%s: %+v, %v", name, refused.evidence, refused.err)
		}
	}
	if count := len(world.host.asked()); count != addedCount {
		t.Errorf("the chip asked the person %d times more, with words of its own", count-addedCount)
	}
	if (&sidecarAppUnlocker{owner: &Sidecar{}}).key() != nil {
		t.Error("a key on a computer that can hold none")
	}
}

// This computer's own request, whose rule can't be read: the page says so before the press, Approve is not offered and a
// call that tries anyway opens no prompt and signs nothing; Deny needs no prompt either.
func TestSidecarAppOwnRequestWithNoRule(t *testing.T) {
	host := newTestPersonUnlock()
	setTestAppUnlock(t, host)
	local, authority, log := newTestRequestPhone(t, nil)
	core, _ := local.backends()
	local.stateLock.Lock()
	local.approvalsBackend = &sidecarApprovalsCoreBackend{local: core, deviceNames: local.deviceNames,
		unlocker: func() sidecarApprovalUnlocker { return &sidecarAppUnlocker{owner: local} }}
	local.stateLock.Unlock()
	request := log.fileUses(t, authority.ownId, authority.memberId, "198.51.100.7", false, 1)
	approvals := local.GetApprovals()
	id := newId([16]byte(request.ApprovalId()))
	item := testApprovalItem(approvals.GetPending(), id)
	if item == nil || item.AsksUnlock || item.AsksKey || item.UnlockRefusedId != SidecarApprovalUnlockRefusedPolicyUnread ||
		item.Decisions.Contains(SidecarDecisionApprove) || !item.Decisions.Contains(SidecarDecisionDeny) {
		t.Fatalf("the request: %+v", item)
	}
	if result := approvals.decideShown(t.Context(), item, SidecarDecisionApprove, nil); result.Ok {
		t.Errorf("approved with no rule: %+v", result)
	}
	// asked past the page, with a review that the core never gave
	unlocker := &sidecarAppUnlocker{owner: local}
	if err := unlocker.approve(t.Context(), request.ApprovalId(), "a review of something else", nil, nil); err == nil {
		t.Error("the unlock approved what no rule lets it approve")
	}
	select {
	case <-host.asks:
		t.Errorf("the system asked: %q", host.words)
	default:
	}
	if decisions := log.decisions(t); len(decisions) != 0 {
		t.Fatalf("%d decisions", len(decisions))
	}
	if result := approvals.decideShown(t.Context(), item, SidecarDecisionDeny, nil); !result.Ok {
		t.Fatalf("a no: %+v", result)
	}
	// a no to one's own request takes it back
	if decisions := log.decisions(t); len(decisions) != 0 || !slices.Equal(log.canceled, []sidecar.Id{request.ApprovalId()}) {
		t.Errorf("the no: %+v, canceled %v", decisions, log.canceled)
	}
}

// A Mac's app lets in a device in its own process: a yes signs nothing until the person unlocked, by the prompt that names
// the device's number, and says why not; a no asks nothing (owner decision 1489).
func TestSidecarAppLetsInADeviceWithTheUnlock(t *testing.T) {
	setTestAppUnlock(t, nil)
	local, authority, api := newTestApprovalsSidecar(t, nil)
	core, _ := local.backends()
	local.stateLock.Lock()
	local.approvalsBackend = &sidecarApprovalsCoreBackend{local: core, deviceNames: local.deviceNames,
		unlocker: func() sidecarApprovalUnlocker { return &sidecarAppUnlocker{owner: local} }}
	local.stateLock.Unlock()
	// the number is over the genesis of the log that this device follows
	genesis := sha256.Sum256([]byte("fixture unlock genesis"))
	if err := local.Core().TrustFirstUse(genesis[:]); err != nil {
		t.Fatal(err)
	}
	approvals := local.GetApprovals()
	if approvals.decideTimeout(SidecarDecisionApprove) != approvals.approveTimeout() || approvals.decideTimeout(SidecarDecisionDeny) != approvals.settings.CallTimeout {
		t.Error("a yes has no time for the prompt, or a no waits for one")
	}
	approvalId, _ := openTestAdmission(t, local, authority)
	decide := func(decision string, say func(answer *SidecarPersonUnlockAnswer)) (*SidecarResult, *testPersonUnlock) {
		host := newTestPersonUnlock()
		sidecarAppUnlockAsker.set(host)
		results := make(chan *SidecarResult, 1)
		approvals.Decide(approvalId, decision, connect.NewApiCallback[*SidecarResult](func(result *SidecarResult, err error) {
			if err != nil {
				result = &SidecarResult{Message: err.Error()}
			}
			results <- result
		}))
		if say != nil {
			testSecretWait(t, "the prompt", host.asks)
			if posts := api.postCount(); posts != 0 {
				t.Errorf("%d statements while the person is asked", posts)
			}
			say(host.answer)
		}
		return <-results, host
	}
	result, host := decide(SidecarDecisionApprove, func(answer *SidecarPersonUnlockAnswer) { answer.NotUnlocked(-2) })
	item := testApprovalItem(approvals.GetPending(), approvalId)
	if result.Ok || result.Code != SidecarUnlockDeclined || api.postCount() != 0 || item == nil {
		t.Fatalf("a yes without the unlock: %+v, %d statements", result, api.postCount())
	}
	if number := strings.Join(strings.Fields(item.SafetyNumber), ""); len(number) < 10 || !strings.Contains(host.words, number[:5]+" "+number[5:10]) {
		t.Errorf("the prompt for the number %q says %q", item.SafetyNumber, host.words)
	}
	if result, _ = decide(SidecarDecisionApprove, func(answer *SidecarPersonUnlockAnswer) { answer.Unlocked() }); !result.Ok || api.postCount() != 1 {
		t.Fatalf("a yes with the unlock: %+v, %d statements", result, api.postCount())
	}
	approvalId, _ = openTestAdmission(t, local, authority)
	result, host = decide(SidecarDecisionDeny, nil)
	if !result.Ok || host.words != "" || api.postCount() != 1 {
		t.Errorf("a no: %+v, asked %q, %d statements", result, host.words, api.postCount())
	}
}
