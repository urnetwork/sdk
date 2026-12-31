package sdk

// The rule that gives a grid's window the status the connect screen shows
// (connection_status.go). It builds in every binding, so its test runs in the
// iOS network extension's build (ios_extension) too.

import (
	"testing"
)

func TestGridConnectionStatus(t *testing.T) {
	cases := []struct {
		name                  string
		minSatisfied          bool
		failed                bool
		activeProviderCount   int
		locationProviderCount int32
		expected              ConnectionStatus
	}{
		{"min satisfied", true, false, 4, 0, Connected},
		{"forming, no location count", false, false, 2, 0, Connecting},
		{"forming, more providers in the location", false, false, 2, 10, Connecting},
		{"every provider of a one provider location active", false, false, 1, 1, Connected},
		{"every provider of a three provider location active", false, false, 3, 3, Connected},
		{"more active than the location count", false, false, 2, 1, Connected},
		{"no active provider", false, false, 0, 1, Connecting},
		{"failed", false, true, 0, 1, ConnectFailed},
		{"satisfied wins over failed", true, true, 1, 0, Connected},
	}
	for _, c := range cases {
		status := gridConnectionStatus(c.minSatisfied, c.failed, c.activeProviderCount, c.locationProviderCount)
		if status != c.expected {
			t.Fatalf("%s: status %s, expected %s", c.name, status, c.expected)
		}
	}
}
