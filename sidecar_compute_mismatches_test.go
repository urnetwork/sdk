//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A desktop app reads the mismatches its daemon kept, as the daemon wrote them, by a read that asks for no
// confirmation. A core that keeps no watch answers an error, never an empty list that would read as every charge
// agreeing.
func TestSidecarComputeChargeMismatches(t *testing.T) {
	requestId := sidecar.NewId()
	view := &sidecar.InferChargeMismatchesView{Mismatches: []*sidecar.InferChargeMismatchView{{RequestId: requestId, Name: "testmodel-off", Provider: "engy",
		Charged: sidecar.InferChargeUsageView{InputTokens: 4200}, Device: sidecar.InferChargeUsageView{InputTokens: 4000}, DisputeError: "dispute_limit"}}}
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeMismatches: view})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	answer, err := compute.ChargeMismatches()
	if err != nil {
		t.Fatal(err)
	}
	read := &sidecar.InferChargeMismatchesView{}
	if err := json.Unmarshal([]byte(answer), read); err != nil || len(read.Mismatches) != 1 {
		t.Fatalf("the daemon's answer reads %s, %v", answer, err)
	}
	if got := read.Mismatches[0]; got.RequestId != requestId || got.Charged.InputTokens != 4200 || got.Device.InputTokens != 4000 || got.Disputed || got.DisputeError != "dispute_limit" {
		t.Fatalf("the mismatch reads %+v", got)
	}
	if calls := daemon.taken(); len(calls) != 1 || calls[0].method != "compute.mismatches" || calls[0].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}

	if answer, err := newSidecarCompute(&sidecarComputeArgs{local: &sidecar.Sidecar{}}).ChargeMismatches(); !errors.Is(err, sidecar.ErrComputeComponentUnavailable) || answer != "" {
		t.Fatalf("a core with no charge watch answers %q, %v", answer, err)
	}
	if _, err := newSidecarCompute(&sidecarComputeArgs{}).ChargeMismatches(); err == nil {
		t.Fatal("a closed Sidecar answered")
	}
}
