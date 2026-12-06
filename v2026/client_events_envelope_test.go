package sdk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The server's envelope rule (server model.IsEventToken, applied by
// controller normalizeClientEvent): a locale is a token of at most 32
// characters, an app version and a session of at most 64, each of
// [A-Za-z0-9_.:+-]. The server refuses the whole event otherwise, and a
// refusal is final: the queue drops the event and never resends it. Written
// out here, apart from the queue's code, so the tests check the queue against
// the server and not against itself.
func serverAcceptsEnvelopeToken(value string, maxLen int) bool {
	if value == "" {
		// an optional field that is not given
		return true
	}
	if maxLen < len(value) {
		return false
	}
	for _, c := range value {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '_', c == '.', c == ':', c == '+', c == '-':
		default:
			return false
		}
	}
	return true
}

func assertServerAcceptsEnvelope(t *testing.T, event *ClientEvent) {
	t.Helper()
	if !serverAcceptsEnvelopeToken(event.Locale, 32) {
		t.Errorf("the server refuses locale %q", event.Locale)
	}
	if !serverAcceptsEnvelopeToken(event.AppVersion, 64) {
		t.Errorf("the server refuses app_version %q", event.AppVersion)
	}
	if !serverAcceptsEnvelopeToken(event.Session, 64) {
		t.Errorf("the server refuses session %q", event.Session)
	}
}

// The Windows app's root cause: its locale is MRT's Language qualifier, which
// is the user's languages separated by semicolons, not one tag. Every event it
// queued carried the list, the server refused each one for its locale, and no
// Windows event was ever stored. The queue sends the list's first language,
// the one the app's strings resolved with.
func TestClientEventQueueSendsTheFirstLanguageOfAList(t *testing.T) {
	sender := &fakeEventSender{}
	q := newClientEventQueue(
		context.Background(),
		sender.send,
		func() bool { return true },
		nil,
		"",
		EventPlatformWindows,
		"2026.11.28-1111314070",
		"en-US;zh-Hans-CN;fa-IR",
		time.Hour,
	)
	defer q.Close()

	q.Add(NewConnectFirstEvent())
	q.FlushAndWait(5000)
	connect.AssertEqual(t, 1, sender.batchCount())
	first := sender.batches[0][0]
	connect.AssertEqual(t, "en-US", first.Locale)
	assertServerAcceptsEnvelope(t, first)

	// an Accept-Language style list set later, comma-separated with weights
	q.SetLocale("de-DE,de;q=0.9,en;q=0.8")
	q.Add(NewOfferDeclinedEvent(OfferDeclineControlFreePlanLink, 1200))
	q.FlushAndWait(5000)
	connect.AssertEqual(t, 2, sender.batchCount())
	second := sender.batches[1][0]
	connect.AssertEqual(t, "de-DE", second.Locale)
	assertServerAcceptsEnvelope(t, second)
}

// An envelope value the server would refuse is left out, so the event is still
// stored: a locale or app version that is not a token is unknown, not a reason
// to lose the event.
func TestClientEventQueueNeverSendsAnEnvelopeTheServerRefuses(t *testing.T) {
	cases := []struct {
		appVersion string
		locale     string
		// what the queue sends
		expectedAppVersion string
		expectedLocale     string
	}{
		{appVersion: "2026.11.28-1111314070", locale: "pt-BR", expectedAppVersion: "2026.11.28-1111314070", expectedLocale: "pt-BR"},
		{appVersion: "1.0 beta", locale: "English (United States)", expectedAppVersion: "", expectedLocale: ""},
		{appVersion: strings.Repeat("9", 65), locale: strings.Repeat("a", 33), expectedAppVersion: "", expectedLocale: ""},
		{appVersion: " 2026.9.1 ", locale: " sr-Latn-RS ; en-US", expectedAppVersion: "2026.9.1", expectedLocale: "sr-Latn-RS"},
		{appVersion: "2026.9.1", locale: ";en-US", expectedAppVersion: "2026.9.1", expectedLocale: ""},
	}
	for _, c := range cases {
		sender := &fakeEventSender{}
		q := newClientEventQueue(
			context.Background(),
			sender.send,
			func() bool { return true },
			nil,
			"",
			EventPlatformWindows,
			c.appVersion,
			c.locale,
			time.Hour,
		)
		q.Add(NewOnboardingStepShownEvent("welcome", 1, 0))
		q.FlushAndWait(5000)
		q.Close()
		if sender.batchCount() != 1 {
			t.Errorf("%q %q: %d batches sent", c.appVersion, c.locale, sender.batchCount())
			continue
		}
		event := sender.batches[0][0]
		if event.AppVersion != c.expectedAppVersion {
			t.Errorf("%q: app_version %q, expected %q", c.appVersion, event.AppVersion, c.expectedAppVersion)
		}
		if event.Locale != c.expectedLocale {
			t.Errorf("%q: locale %q, expected %q", c.locale, event.Locale, c.expectedLocale)
		}
		assertServerAcceptsEnvelope(t, event)
	}
}

// Events an older sdk queued with the list locale and persisted while signed
// out are sent with the list's first language once loaded, not refused.
func TestClientEventQueueSendsAPersistedListLocaleAsItsFirstLanguage(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), clientEventQueueFile)
	event := NewConnectFirstEvent()
	event.Platform = EventPlatformWindows
	event.AppVersion = "2026.11.19-1110641490"
	event.Locale = "zh-Hans-CN;en-US"
	event.Session = "s_0123456789abcdef"
	data, err := json.Marshal([]*queuedClientEvent{{Event: event}})
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, nil, os.WriteFile(statePath, data, 0600))

	sender := &fakeEventSender{}
	q := newClientEventQueue(
		context.Background(),
		sender.send,
		func() bool { return true },
		nil,
		statePath,
		EventPlatformWindows,
		"2026.11.28-1111314070",
		"zh-Hans-CN",
		time.Hour,
	)
	defer q.Close()
	connect.AssertEqual(t, 1, q.PendingCount())
	q.FlushAndWait(5000)
	connect.AssertEqual(t, 1, sender.batchCount())
	sent := sender.batches[0][0]
	connect.AssertEqual(t, "zh-Hans-CN", sent.Locale)
	assertServerAcceptsEnvelope(t, sent)
}
