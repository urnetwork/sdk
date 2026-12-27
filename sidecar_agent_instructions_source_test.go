//go:build !ios_extension && !js

package sdk

import (
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

const testAgentInstructionsText = `{"text":" first\n","vault":"019f9d17-7f05-e54b-ae37-c0a5e5ac38c0","max_byte_count":8192,
	"parallel":{"hedge":"on","when_busy":"auto"},"deadline":{"default_minutes":60,"proposal_cap_minutes":240,"notify_first_pass":true}}`

func TestSidecarAgentInstructionsSourceReads(t *testing.T) {
	// what other pages show may be of a later version
	for _, textJson := range []string{testAgentInstructionsText, strings.Replace(testAgentInstructionsText, `"on"`, `["twice"]`, 1)} {
		text, err := sidecarAgentInstructionsReadOf(textJson)
		if err != nil || text.text != " first\n" || text.maxByteCount != 8192 || text.vaultId == "" || text.changedMillis != 0 {
			t.Fatalf("%+v %v", text, err)
		}
	}
	// with no vault there is nowhere to keep them
	if text, err := sidecarAgentInstructionsReadOf(strings.Replace(testAgentInstructionsText, "019f9d17-7f05-e54b-ae37-c0a5e5ac38c0", sidecar.Id{}.String(), 1)); err != nil || text.vaultId != "" {
		t.Errorf("%+v %v", text, err)
	}
	for _, refused := range []string{`{}`, `[]`, strings.Replace(testAgentInstructionsText, "8192", "0", 1)} {
		if text, err := sidecarAgentInstructionsReadOf(refused); err == nil {
			t.Errorf("%s: %+v", refused, text)
		}
	}
}

func TestSidecarAgentInstructionsSourceWrites(t *testing.T) {
	daemon := newTestModelsDaemon(map[string][]any{sidecar.HarnessDaemonMethodInstructionsSet: {true}})
	source := newSidecarAgentInstructionsSource(&Sidecar{ctx: t.Context(), remote: daemon})
	if err := source.write(t.Context(), "019f9d17-7f05-e54b-ae37-c0a5e5ac38c0", " first\n", ""); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken(sidecar.HarnessDaemonMethodInstructionsSet)
	if len(calls) != 1 || !calls[0].confirmed || !strings.Contains(string(calls[0].params), `"before":" first\n","text":""`) {
		t.Fatalf("%+v", calls)
	}

	lost := errors.New("the connection closed")
	refused := &sidecarControlError{Code: -32000}
	for _, test := range []struct {
		err     error
		isLocal bool
		reason  string
	}{
		{sidecar.ErrHarnessInstructionsChanged, true, SidecarAgentInstructionsChanged},
		{sidecar.ErrHarnessConfigConflict, false, SidecarAgentInstructionsChanged},
		{lost, true, SidecarAgentInstructionsOther},
		{lost, false, SidecarAgentInstructionsUnsure},
		{refused, false, SidecarAgentInstructionsOther},
		{&sidecarControlError{Code: sidecarControlCodeTimeout}, false, SidecarAgentInstructionsUnsure},
	} {
		if reason := sidecarAgentInstructionsReason(sidecarAgentInstructionsWriteError(test.err, test.isLocal)); reason != test.reason {
			t.Errorf("%v on this device %t: %s", test.err, test.isLocal, reason)
		}
	}
	if err := sidecarAgentInstructionsWriteError(nil, false); err != nil {
		t.Error(err)
	}
}
