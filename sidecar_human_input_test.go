//go:build !ios_extension && !sidecar_http && !js

// The app may issue the same stand-in command over a paired control
// session. It never pretends that sending that call constitutes consent.
package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Refuse without a runner and forward the unchanged command on a pair.
func TestSidecarHumanBash(t *testing.T) {
	command := "read < ⟦ask:password:Demo⟧"
	if _, err := (&Sidecar{}).EnclaveBash("", command); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatal(err)
	}
	daemon := newTestComputeDaemon(map[string]any{sidecar.HumanBashMethod: &sidecar.HumanBashResult{Stdout: "[REDACTED:demo]"}})
	data, err := (&Sidecar{remote: daemon}).EnclaveBash("demo", command)
	if err != nil {
		t.Fatal(err)
	}
	var result sidecar.HumanBashResult
	if json.Unmarshal([]byte(data), &result) != nil || result.Stdout != "[REDACTED:demo]" {
		t.Fatal("wrong result")
	}
	calls := daemon.taken()
	var params sidecar.HumanBashParams
	if len(calls) != 1 || calls[0].confirmed || json.Unmarshal(calls[0].params, &params) != nil || params.Network != "the paired network" || params.Command != command || params.Enclave != "demo" {
		t.Fatal("command changed, unpaired or auto-approved")
	}
}
