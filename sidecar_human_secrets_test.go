//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

// Paired method names and arguments agree with the desktop daemon. The
// app receives a typed projection even if a newer daemon adds fields.
package sdk

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Refuse an unbound, incomplete or closed control. Marshal only the
// known metadata across the mobile application bridge.
func TestSidecarRedactionsSavedSecrets(t *testing.T) {
	if _, err := (&Sidecar{}).Redactions().SavedSecrets(); !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatal(err)
	}
	destination := sidecar.HumanDestination{Origin: "https://demo.example:443", ConnectionId: sidecar.NewId()}
	entry := sidecar.HumanSecret{Name: "demo", Kind: "text", Destination: destination, SavedAtMs: 5}
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.HumanSecretsMethodList:   []map[string]any{{"name": entry.Name, "kind": entry.Kind, "destination": destination, "saved_at_ms": entry.SavedAtMs, "unexpected": "synthetic-extra-field"}},
		sidecar.HumanSecretsMethodRemove: struct{}{},
	})
	controller := (&Sidecar{remote: daemon}).Redactions()
	if !errors.Is(controller.EraseSavedSecret(`{"name":"demo"}`), sidecar.ErrHumanInputField) {
		t.Fatal("an incomplete confirmation reached the daemon")
	}
	raw, err := controller.SavedSecrets()
	var listed []sidecar.HumanSecret
	if err != nil || strings.Contains(raw, "synthetic-extra-field") || json.Unmarshal([]byte(raw), &listed) != nil || len(listed) != 1 || listed[0] != entry {
		t.Fatal("wrong metadata view")
	}
	shown, err := json.Marshal(listed[0])
	if err != nil || controller.EraseSavedSecret(string(shown)) != nil {
		t.Fatal("confirmed removal failed")
	}
	calls := daemon.taken()
	var params sidecar.HumanSecretRemoveParams
	if len(calls) != 2 || calls[0].method != sidecar.HumanSecretsMethodList || calls[0].confirmed ||
		calls[1].method != sidecar.HumanSecretsMethodRemove || !calls[1].confirmed ||
		json.Unmarshal(calls[1].params, &params) != nil || params.Network != "the paired network" || params.Shown != entry {
		t.Fatal("the request lost its binding or confirmation")
	}
	controller.close()
	if _, err := controller.SavedSecrets(); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatal("a closed owner could list inputs")
	}
}
