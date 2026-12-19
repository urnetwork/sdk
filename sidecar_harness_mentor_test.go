//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A paired account with a named exception and an optional switch in flight.
type testHarnessMentorDaemon struct {
	sidecarBackend
	t        *testing.T
	selected string
	change   bool
	edits    []sidecar.HarnessMentorParams
}

func (self *testHarnessMentorDaemon) network() string { return self.selected }

func (self *testHarnessMentorDaemon) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	self.t.Helper()
	request, ok := params.(*sidecar.HarnessMentorParams)
	if !ok || method != sidecar.HarnessDaemonMethodMentor || !confirmed || request.Network != self.selected || request.Program != "" {
		self.t.Fatal("mentor request lost its confirmation or host")
	}
	if request.Read {
		*reply.(*sidecar.HarnessMentors) = sidecar.HarnessMentors{Default: "reviewer", Agents: map[string]string{"lead": "none"}}
		if self.change {
			self.selected = "another"
		}
	} else {
		self.edits = append(self.edits, *request)
	}
	return nil
}

func TestSidecarHarnessMentorSettings(t *testing.T) {
	daemon := &testHarnessMentorDaemon{t: t, selected: "member"}
	view := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context(), remote: daemon}}
	raw, err := view.Mentors()
	var settings sidecar.HarnessMentors
	if err != nil || json.Unmarshal([]byte(raw), &settings) != nil || settings.Default != "reviewer" || settings.Agents["lead"] != "none" {
		t.Fatalf("read %q: %v", raw, err)
	}
	if !errors.Is(view.SetMentor("lead", "reviewer", true, false), sidecar.ErrHarnessPersonOnly) || !errors.Is(view.SetMentor("", "reviewer", true, true), errSidecarHarnessRequest) || len(daemon.edits) != 0 {
		t.Fatal("unconfirmed setting or cross-label default reached the daemon")
	}
	if err := view.SetMentor("lead", "reviewer", true, true); err != nil {
		t.Fatal(err)
	}
	if err := view.SetMentor("", "none", false, true); err != nil {
		t.Fatal(err)
	}
	if len(daemon.edits) != 2 || daemon.edits[0].Agent != "lead" || daemon.edits[0].Model != "reviewer" || !daemon.edits[0].AcknowledgeLabel || daemon.edits[1].Agent != "" || daemon.edits[1].Model != "none" {
		t.Fatalf("edits %+v", daemon.edits)
	}
	daemon.change = true
	if raw, err := view.Mentors(); raw != "" || !errors.Is(err, errSidecarHarnessSearchNetworkChanged) {
		t.Fatalf("rebound view %q: %v", raw, err)
	}
}
