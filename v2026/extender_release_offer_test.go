package sdk

import (
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A logger that holds the fetcher at the line an account change writes after it
// took the new identity and forgot the gated records the last one was released,
// and before it announces the new identity with an account generation.
type testReleaseHoldingLogger struct {
	held    chan struct{}
	release chan struct{}
}

func (self *testReleaseHoldingLogger) Info(args ...any) {}

func (self *testReleaseHoldingLogger) Infof(format string, args ...any) {
	if strings.Contains(format, "gated records forgotten") {
		self.held <- struct{}{}
		<-self.release
	}
}

func (self *testReleaseHoldingLogger) Warningf(format string, args ...any) {}

func (self *testReleaseHoldingLogger) Errorf(format string, args ...any) {}

func (self *testReleaseHoldingLogger) V(level int32) connect.Verbose {
	return testReleaseQuietVerbose{}
}

type testReleaseQuietVerbose struct{}

func (testReleaseQuietVerbose) Enabled() bool { return false }

func (testReleaseQuietVerbose) Info(args ...any) {}

func (testReleaseQuietVerbose) Infof(format string, args ...any) {}

// An account change takes the new identity, forgets the gated records the last
// identity was released, and then announces the new one with an account
// generation. Until that generation is out, no part of the space is offered the
// new identity's token: a part that looked under the last generation would send
// under the new token what it had counted under the last (the camouflage report).
// Before, the token was offered as soon as the identity was taken.
func TestExtenderReleaseOffersAnIdentityOnlyWithItsAccountGeneration(t *testing.T) {
	logger := &testReleaseHoldingLogger{
		held:    make(chan struct{}),
		release: make(chan struct{}),
	}
	harness := newTestReleaseHarness(t, func(harness *testReleaseHarness) {
		harness.log = logger
	})
	byJwtA := testReleaseByJwt(t, connect.NewId(), connect.NewId())
	harness.setByJwt(byJwtA)
	harness.fetcher.bind(harness.credential)
	harness.nextPost().answer(testReleaseAnswer("ok", 0, harness.gatedRecord(testReleaseExtenderKey(t), harness.clock.Now(), "192.0.2.10")))
	harness.requireParked("identity a's release")
	generationA := harness.fetcher.accountMonitor.Value()
	if byJwt := harness.fetcher.boundByJwt(); byJwt != byJwtA {
		t.Fatal("identity a's token is not offered")
	}

	byJwtB := testReleaseByJwt(t, connect.NewId(), connect.NewId())
	harness.setByJwt(byJwtB)
	changed := make(chan struct{})
	go func() {
		defer close(changed)
		harness.fetcher.credentialChanged()
	}()
	select {
	case <-logger.held:
	case <-time.After(30 * time.Second):
		t.Fatal("the account change forgot no gated record")
	}
	// identity b is taken and identity a's record forgotten; b's generation is not
	// out yet
	if generation := harness.fetcher.accountMonitor.Value(); generation != generationA {
		t.Fatalf("the account generation moved from %d to %d before the change announced it", generationA, generation)
	}
	if byJwt := harness.fetcher.boundByJwt(); byJwt != "" {
		t.Errorf("identity b's token is offered before its account generation is out")
	}
	if _, identity := harness.fetcher.boundCredential(); identity != parseExtenderReleaseIdentity(byJwtA) {
		t.Errorf("another identity is offered before its account generation is out")
	}
	logger.release <- struct{}{}
	<-changed

	if generation := harness.fetcher.accountMonitor.Value(); generation != generationA+1 {
		t.Fatalf("the account generation went from %d to %d", generationA, generation)
	}
	if byJwt := harness.fetcher.boundByJwt(); byJwt != byJwtB {
		t.Fatal("identity b's token is not offered with its account generation")
	}
}
