//go:build !ios_extension && !js

// Native SDK coverage of the existing Programs JSON surface. There is no new callback,
// transport or authority for remote waits.
package sdk

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An offline run can still need the member. Only Show carries its optional kind and UTC time.
func TestProgramsRemoteWaits(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Weekly report", "entry")
	card := world.card("entry", program.Id, sidecar.NewId(), "desktop", sidecar.AgentStateOffline, "")
	card.WorkWaits = &sidecar.AgentStatusWaits{NeedsYou: 2, Oldest: &sidecar.AgentStatusWait{Kind: sidecar.AgentWorkAttentionQuestion, At: world.now.Add(-time.Hour).UTC()}}
	programs := world.wrapper()
	row, err := programs.Status(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	var status sidecar.ProgramStatus
	if json.Unmarshal([]byte(row), &status) != nil || status.V != 1 || status.NeedsYou != 2 || status.Busy != sidecar.AgentStateOffline || strings.Contains(row, "oldest") {
		t.Fatal("invalid v1 status", row)
	}
	detail, err := programs.Show(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	var page sidecar.ProgramPage
	if json.Unmarshal([]byte(detail), &page) != nil || page.Work != nil || page.Status == nil || page.Status.NeedsYou != 2 ||
		len(page.Runs) != 1 || page.Runs[0].Oldest == nil || *page.Runs[0].Oldest != *card.WorkWaits.Oldest || page.Runs[0].NeedsYou != 2 {
		t.Fatal("missing oldest wait", detail)
	}
	card.WorkWaits = nil
	detail, err = programs.Show(program.Id.String())
	if err != nil || strings.Contains(detail, "oldest") || !strings.Contains(detail, `"needs_you":0`) {
		t.Fatal("cleared wait survived", detail, err)
	}
}
