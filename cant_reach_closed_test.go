package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Without a connection the app stays in use and reads its balance every minute,
// so the prompt was back over the saved mail 48 s after the person had closed
// it (seen on Android 15, 2026-12-23). A Close now holds until URnetwork
// answers or the person signs in.
func TestCantReachRuleStaysClosed(t *testing.T) {
	const (
		fail = iota
		failName
		failCertificate
		failAppleHost
		answer
		closePrompt
		signIn
	)
	messages := map[int]string{
		fail:            cantReachTestTimeout,
		failName:        "dial tcp: lookup api.example: no such host",
		failCertificate: "tls: failed to verify certificate: x509: certificate signed by unknown authority",
		failAppleHost:   "NSURLErrorDomain -1003",
	}
	type step struct {
		at     time.Duration
		act    int
		raised bool
	}
	minutes := func(act int, first int, last int) []step {
		steps := []step{}
		for minute := first; minute <= last; minute += 1 {
			steps = append(steps, step{at: time.Duration(minute) * time.Minute, act: act})
		}
		return steps
	}
	outage := []step{{at: 0, act: fail}, {at: 25 * time.Second, act: fail, raised: true}}
	for _, c := range []struct {
		name  string
		steps []step
	}{
		{"not closed, the prompt is raised each time", append(outage,
			step{at: 45 * time.Second, act: fail, raised: true},
			step{at: 65 * time.Second, act: fail, raised: true})},
		{"closed, failures that last raise nothing", append(outage,
			step{at: 30 * time.Second, act: closePrompt},
			step{at: 45 * time.Second, act: fail},
			step{at: 65 * time.Second, act: fail},
			step{at: 90 * time.Second, act: fail})},
		{"closed, an hour of the app's own reads raises nothing", append([]step{{at: 30 * time.Second, act: closePrompt}},
			minutes(fail, 1, 60)...)},
		{"closed, a name that doesn't exist raises nothing", append([]step{
			{at: 0, act: failName, raised: true}, {at: time.Second, act: closePrompt}}, minutes(failName, 1, 5)...)},
		{"closed, a certificate that isn't URnetwork's raises nothing", append([]step{
			{at: 0, act: failCertificate, raised: true}, {at: time.Second, act: closePrompt}}, minutes(failCertificate, 1, 5)...)},
		{"closed, Apple's unknown host raises nothing", append([]step{
			{at: 0, act: failAppleHost, raised: true}, {at: time.Second, act: closePrompt}}, minutes(failAppleHost, 1, 5)...)},
		{"an answer ends the Close, and the next outage has the whole hold before it", append(outage,
			step{at: 30 * time.Second, act: closePrompt},
			step{at: 40 * time.Second, act: answer},
			step{at: 50 * time.Second, act: fail},
			step{at: 69 * time.Second, act: fail},
			step{at: 70 * time.Second, act: fail, raised: true})},
		{"an answer ends the Close for a text that settles it alone", append(outage,
			step{at: 30 * time.Second, act: closePrompt},
			step{at: 40 * time.Second, act: answer},
			step{at: 50 * time.Second, act: failName, raised: true})},
		{"a sign-in that fails raises it, and the failures while closed count", append(outage,
			step{at: 30 * time.Second, act: closePrompt},
			step{at: 40 * time.Second, act: fail},
			step{at: 50 * time.Second, act: signIn},
			step{at: 61 * time.Second, act: fail, raised: true})},
		{"a sign-in's one blip is still not an outage", []step{
			{at: 0, act: closePrompt},
			{at: 5 * time.Minute, act: signIn},
			{at: 5*time.Minute + time.Second, act: fail},
			{at: 5*time.Minute + 21*time.Second, act: fail, raised: true}}},
		{"closed again after a failed sign-in", append(outage,
			step{at: 30 * time.Second, act: closePrompt},
			step{at: 31 * time.Second, act: signIn},
			step{at: 32 * time.Second, act: fail, raised: true},
			step{at: 33 * time.Second, act: closePrompt},
			step{at: 50 * time.Second, act: fail})},
		{"closing it twice is closing it once", append(outage,
			step{at: 30 * time.Second, act: closePrompt},
			step{at: 31 * time.Second, act: closePrompt},
			step{at: 32 * time.Second, act: answer},
			step{at: 33 * time.Second, act: failName, raised: true})},
	} {
		t.Run(c.name, func(t *testing.T) {
			rule := newCantReachRule(defaultCantReachSettings())
			t0 := time.Unix(1_000_000, 0)
			for i, s := range c.steps {
				switch s.act {
				case answer:
					rule.apiAnswer()
				case closePrompt:
					rule.promptClosed()
				case signIn:
					rule.signInStarted()
				default:
					if raised := rule.apiFailure(messages[s.act], t0.Add(s.at)); raised != s.raised {
						t.Fatalf("step %d at %s: raised=%v, want %v", i, s.at, raised, s.raised)
					}
				}
			}
		})
	}
}

// The signed-in connect's signal is the person's own Connect speaking, so a
// Close leaves it as it is.
func TestCantReachOnStallIsNotClosed(t *testing.T) {
	processCantReach.apiAnswer()
	defer processCantReach.apiAnswer()
	NoteCantReachClosed()
	if !CantReachOnStall(connect.WindowStallEvaluating, connect.WindowStallPlatformUnreachable) {
		t.Fatal("a Close silenced a connect that found the platform unreachable")
	}
}

// Through the functions the apps call and the calls of Api: every sign-in call
// ends the Close as the person starts it, and the app's own reads don't.
func TestCantReachClosedUntilASignInCall(t *testing.T) {
	processCantReach.apiAnswer()
	defer processCantReach.apiAnswer()
	const unknownName = "dial tcp: lookup api.example: no such host"
	failed := errors.New(unknownName)
	newTestingApi := func() (*Api, func(int)) {
		requests := make(chan struct{}, 16)
		request := func() ([]byte, error) {
			requests <- struct{}{}
			return nil, failed
		}
		api := newApi(t.Context(), nil, "https://api.example")
		api.httpPostRaw = func(context.Context, string, []byte, string) ([]byte, error) { return request() }
		api.httpGetRaw = func(context.Context, string, string) ([]byte, error) { return request() }
		return api, func(count int) {
			t.Helper()
			for range count {
				select {
				case <-requests:
				case <-time.After(30 * time.Second):
					t.Fatal("the call sent no request")
				}
			}
		}
	}
	for _, c := range []struct {
		name   string
		call   func(*Api)
		signIn bool
	}{
		{"AuthLogin", func(api *Api) { api.AuthLogin(&AuthLoginArgs{}, connect.NewNoopApiCallback[*AuthLoginResult]()) }, true},
		{"AuthLoginWithPassword", func(api *Api) {
			api.AuthLoginWithPassword(&AuthLoginWithPasswordArgs{}, connect.NewNoopApiCallback[*AuthLoginWithPasswordResult]())
		}, true},
		{"AuthVerify", func(api *Api) { api.AuthVerify(&AuthVerifyArgs{}, connect.NewNoopApiCallback[*AuthVerifyResult]()) }, true},
		{"AuthVerifySend", func(api *Api) {
			api.AuthVerifySend(&AuthVerifySendArgs{}, connect.NewNoopApiCallback[*AuthVerifySendResult]())
		}, true},
		{"AuthPasswordReset", func(api *Api) {
			api.AuthPasswordReset(&AuthPasswordResetArgs{}, connect.NewNoopApiCallback[*AuthPasswordResetResult]())
		}, true},
		{"AuthWalletChallenge", func(api *Api) {
			api.AuthWalletChallenge(&AuthWalletChallengeArgs{}, connect.NewNoopApiCallback[*AuthWalletChallengeResult]())
		}, true},
		{"AuthCodeLogin", func(api *Api) {
			api.AuthCodeLogin(&AuthCodeLoginArgs{}, connect.NewNoopApiCallback[*AuthCodeLoginResult]())
		}, true},
		{"NetworkCreate", func(api *Api) {
			api.NetworkCreate(&NetworkCreateArgs{}, connect.NewNoopApiCallback[*NetworkCreateResult]())
		}, true},
		{"SubscriptionBalance", func(api *Api) { api.SubscriptionBalance(connect.NewNoopApiCallback[*SubscriptionBalanceResult]()) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			processCantReach.apiAnswer()
			if !IsCantReachError(unknownName) {
				t.Fatal("the failure doesn't raise the prompt before it is closed")
			}
			NoteCantReachClosed()
			if IsCantReachError(unknownName) {
				t.Fatal("raised again after the Close")
			}
			api, sent := newTestingApi()
			c.call(api)
			sent(1)
			if raised := IsCantReachError(unknownName); raised != c.signIn {
				t.Fatalf("after the call failed: raised=%v, want %v", raised, c.signIn)
			}
		})
	}
}
