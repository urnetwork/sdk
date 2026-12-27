//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// Onboarding shows no card. Burner and Bot come first, in that order, and compute only once one of them is used or both
// are dismissed (COMPUTE §48.16).
func TestSidecarComputeSuggestions(t *testing.T) {
	compute := &SidecarCompute{}
	const third = `{"suggestions":[{"id":"compute","action":"enclave"}]}`
	for _, c := range []struct{ state, want string }{
		{`{"onboarding":true}`, `{"suggestions":[]}`},
		{`{"onboarding":true,"burner_used":true}`, `{"suggestions":[]}`},
		{``, `{"suggestions":[{"id":"burner"},{"id":"bot"}]}`},
		{`{"burner_dismissed":true}`, `{"suggestions":[{"id":"bot"}]}`},
		{`{"bot_dismissed":true}`, `{"suggestions":[{"id":"burner"}]}`},
		{`{"burner_used":true}`, third},
		{`{"bot_used":true}`, third},
		{`{"burner_dismissed":true,"bot_dismissed":true}`, third},
		{`{"burner_used":true,"compute_dismissed":true}`, `{"suggestions":[]}`},
		{`{"bot_used":true,"compute_used":true}`, `{"suggestions":[]}`},
	} {
		got, err := compute.Suggestions(c.state)
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, c.want, got)
	}
	if _, err := compute.Suggestions(`{"burner":true}`); err == nil {
		t.Fatal("a state the app misspelled was taken as nothing done")
	}
}
