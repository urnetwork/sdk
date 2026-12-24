package sdk

// A failure over the device process's response cap, as the device rpc
// carries it to an app's remote (DeviceRemoteHttpResponse): it holds
// connect.ErrHttpResponseBodyTooLarge, as a direct request's failure does, so
// the remote's api can tell an answer too big to read from any other failure.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A failure over the cap crosses the rpc's wire holding the cap's error, with
// its text and kind as before: one that also met its deadline still reads as
// timed out. A failure under the cap holds none, and nor does the answer of a
// device process that predates the field.
func TestRelayedFailureOverTheResponseCapHoldsTheCapsError(t *testing.T) {
	overCap := fmt.Errorf("%w: limit %d", connect.ErrHttpResponseBodyTooLarge, connect.DefaultClientStrategySettings().MaxHttpResponseBodyBytes)
	for _, c := range []struct {
		name     string
		failure  error
		overCap  bool
		timedOut bool
	}{
		{name: "over the cap", failure: overCap, overCap: true},
		{name: "over the cap, then the deadline", failure: errors.Join(overCap, context.DeadlineExceeded), overCap: true, timedOut: true},
		{name: "the deadline", failure: context.DeadlineExceeded, timedOut: true},
		{name: "another failure", failure: errors.New("synthetic failure")},
	} {
		response := gobRoundTrip(t, newDeviceRemoteHttpResponse(connect.NewId(), nil, c.failure))
		err := response.toError()
		if err == nil || err.Error() != c.failure.Error() {
			t.Errorf("%s: crossed as %v, want the text %q", c.name, err, c.failure.Error())
			continue
		}
		if errors.Is(err, connect.ErrHttpResponseBodyTooLarge) != c.overCap {
			t.Errorf("%s: crossed as %v, holding the cap's error %t, want %t", c.name, err, !c.overCap, c.overCap)
		}
		if apiErrorTimedOut(err) != c.timedOut || apiErrorNotSent(err) {
			t.Errorf("%s: crossed timed out %t, not sent %t; want timed out %t", c.name, apiErrorTimedOut(err), apiErrorNotSent(err), c.timedOut)
		}
		if kind := ApiErrorKindFor(err); kind != ApiErrorKindFor(c.failure) {
			t.Errorf("%s: crossed as kind %q, sent as %q", c.name, kind, ApiErrorKindFor(c.failure))
		}

		// a device process that predates the field
		response.Error.OverResponseCap = false
		if old := response.toError(); errors.Is(old, connect.ErrHttpResponseBodyTooLarge) || old.Error() != c.failure.Error() {
			t.Errorf("%s: from an older device process, crossed as %v", c.name, old)
		}
	}
}
