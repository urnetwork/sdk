//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// Carry the selected hedge mode through the SDK request.

package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Carry the selected hedge mode through the SDK request.
func TestSidecarHarnessHedge(t *testing.T) {
	for _, mode := range []sidecar.HarnessHedge{sidecar.HarnessHedgeAuto, sidecar.HarnessHedgeOn, sidecar.HarnessHedgeOff, "invalid"} {
		world := newSidecarHarnessTestWorld(t, nil, true)
		data, err := json.Marshal(&sidecarHarnessAgentSpec{Model: sidecarHarnessTestModel, Hedge: mode})
		if err != nil {
			t.Fatal(err)
		}
		id, err := world.view.NewAgent(string(data))
		if mode == "invalid" {
			if err == nil {
				t.Error("accepted unknown hedge policy")
			}
			continue
		}
		if err != nil || id == "" {
			t.Fatalf("hedge %s: %v", mode, err)
		}
		remote, err := json.Marshal(&sidecarControlHarnessAgentParams{Model: sidecarHarnessTestModel, Hedge: mode})
		if err != nil {
			t.Fatal(err)
		}
		var params sidecar.HarnessAgentParams
		if err := json.Unmarshal(remote, &params); err != nil || params.Hedge != mode {
			t.Fatalf("lost remote choice %s: %v", remote, err)
		}
	}
}
