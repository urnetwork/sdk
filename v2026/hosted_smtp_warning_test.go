package sdk

// hosted_smtp_warning_test.go -- the notice of a network's smtp warning
// (hosted_smtp_warning.go), read from the proxies list as the server answers
// it.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The server's answer, as it encodes it: RFC 3339 times.
const testingHostedSmtpWarningBody = `{
	"clients": [],
	"plan": {"pro": true, "pro_features_enforced": false},
	"smtp_warning": {
		"warn_time": "2026-03-02T10:00:00Z",
		"repeat_ban_start_time": "2026-03-03T10:00:00Z",
		"repeat_ban_end_time": "2026-04-01T10:00:00Z"
	}
}`

func testingHostedSmtpWarningResult(t *testing.T, body string) *NetworkClientsResult {
	t.Helper()
	result := &NetworkClientsResult{}
	if err := json.Unmarshal([]byte(body), result); err != nil {
		t.Fatal(err)
	}
	return result
}

// A live warning shows, with its three times, from the warning itself until
// just before its repeat_ban_end_time.
func TestHostedSmtpWarningShownWhileLive(t *testing.T) {
	result := testingHostedSmtpWarningResult(t, testingHostedSmtpWarningBody)
	warnTime := time.Date(2026, time.March, 2, 10, 0, 0, 0, time.UTC)
	endTime := time.Date(2026, time.April, 1, 10, 0, 0, 0, time.UTC)
	want := HostedSmtpWarning{
		Show:               true,
		WarnTime:           warnTime.UnixMilli(),
		RepeatBanStartTime: time.Date(2026, time.March, 3, 10, 0, 0, 0, time.UTC).UnixMilli(),
		RepeatBanEndTime:   endTime.UnixMilli(),
	}
	for _, now := range []time.Time{
		warnTime,
		warnTime.Add(time.Hour),
		warnTime.Add(2 * 24 * time.Hour),
		endTime.Add(-time.Millisecond),
	} {
		if got := *hostedSmtpWarningFor(result, now); got != want {
			t.Errorf("at %s: %+v, want %+v", now, got, want)
		}
	}
}

// No list, no warning, a warning missing a time, and a lapsed warning show
// nothing, with no times.
func TestHostedSmtpWarningNotShownWhenAbsentOrLapsed(t *testing.T) {
	now := time.Date(2026, time.March, 10, 0, 0, 0, 0, time.UTC)
	endTime := time.Date(2026, time.April, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		result *NetworkClientsResult
		now    time.Time
	}{
		{name: "no list", result: nil, now: now},
		{name: "a server before the warning", result: testingHostedSmtpWarningResult(t, `{"clients": [], "plan": {"pro": false, "pro_features_enforced": false}}`), now: now},
		{name: "no live warning", result: testingHostedSmtpWarningResult(t, `{"clients": []}`), now: now},
		{name: "no end time", result: testingHostedSmtpWarningResult(t, `{"clients": [], "smtp_warning": {"warn_time": "2026-03-02T10:00:00Z", "repeat_ban_start_time": "2026-03-03T10:00:00Z"}}`), now: now},
		{name: "no start time", result: testingHostedSmtpWarningResult(t, `{"clients": [], "smtp_warning": {"warn_time": "2026-03-02T10:00:00Z", "repeat_ban_end_time": "2026-04-01T10:00:00Z"}}`), now: now},
		{name: "no warn time", result: testingHostedSmtpWarningResult(t, `{"clients": [], "smtp_warning": {"repeat_ban_start_time": "2026-03-03T10:00:00Z", "repeat_ban_end_time": "2026-04-01T10:00:00Z"}}`), now: now},
		{name: "lapsed at its end", result: testingHostedSmtpWarningResult(t, testingHostedSmtpWarningBody), now: endTime},
		{name: "lapsed after its end", result: testingHostedSmtpWarningResult(t, testingHostedSmtpWarningBody), now: endTime.Add(24 * time.Hour)},
	}
	for _, c := range cases {
		warning := hostedSmtpWarningFor(c.result, c.now)
		if warning == nil {
			t.Fatalf("%s: nil", c.name)
		}
		if *warning != (HostedSmtpWarning{}) {
			t.Errorf("%s: %+v, want none", c.name, *warning)
		}
	}
}

// The snapshot's copy is its own: a reader changing it changes nothing the
// controller keeps, and a nil warning reads as none.
func TestHostedSmtpWarningCloneIsACopy(t *testing.T) {
	warning := &HostedSmtpWarning{Show: true, WarnTime: 1, RepeatBanStartTime: 2, RepeatBanEndTime: 3}
	copied := cloneHostedSmtpWarning(warning)
	copied.Show = false
	connect.AssertEqual(t, warning.Show, true)
	connect.AssertEqual(t, *cloneHostedSmtpWarning(nil), HostedSmtpWarning{})
}
