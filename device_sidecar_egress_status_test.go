package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The real device role's effective requirement survives the device RPC's gob
// mirror and the public JSON view. Put no reachable exit in the compiled
// fixture rules so this test exercises status without creating an exit link.
func TestDeviceBridgeDefaultEgressRequirementReachesPublicStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		enable bool
	}{
		{name: "egress-enabled", enable: true},
		{name: "egress-disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			role := newTestingDeviceRole(t)
			dev := role.device(t, func(settings *DeviceLocalSettings) {
				settings.setBridgeReleaseGates(true, false, tc.enable)
			})
			server := &DeviceLocalRpc{deviceLocal: dev}
			assertViews := func(pin int64, want bool) {
				t.Helper()
				core, err := dev.bridgeStatus()
				if err != nil || core.DefaultEgressRequired != want || core.EgressExitCount != 0 || int64(core.PinN) != pin {
					t.Fatalf("core status at pin %d: %+v (%v), lock %t expected", pin, core, err, want)
				}
				local := dev.GetBridgeStatus()
				var mirror *DeviceRemoteBridgeStatus
				if err := server.GetBridgeStatus(0, &mirror); err != nil {
					t.Fatal(err)
				}
				if mirror == nil {
					t.Fatal("device RPC returned no status")
				}
				remote := gobRoundTrip(t, mirror).toBridgeStatus()
				for _, view := range []*BridgeStatus{local, remote} {
					if view.DefaultEgressRequired != want || view.PinN != pin {
						t.Fatalf("SDK status at pin %d: %+v, lock %t expected", pin, view, want)
					}
					encoded, err := json.Marshal(view)
					if err != nil {
						t.Fatal(err)
					}
					var got struct {
						DefaultEgressRequired *bool `json:"default_egress_required"`
					}
					if err := json.Unmarshal(encoded, &got); err != nil {
						t.Fatal(err)
					}
					if want && (got.DefaultEgressRequired == nil || !*got.DefaultEgressRequired) ||
						!want && got.DefaultEgressRequired != nil {
						t.Fatalf("SDK JSON at pin %d did not preserve the lock: %s", pin, encoded)
					}
				}
			}
			assertViews(0, false)

			rules := testingBridgeRules()
			rules.Egress = &bridge.BridgeRuleEgress{
				Mode:                 bridge.BridgeEgressMode_BRIDGE_EGRESS_MODE_EXITS,
				RequireDefaultEgress: true,
			}
			role.enforce(t, dev, rules)
			assertViews(3, tc.enable)

			// A later verified view can lift the requirement. No sticky bit
			// should remain in either the local projection or the RPC mirror.
			rules.Egress.RequireDefaultEgress = false
			if err := dev.setBridgeState(role.vectors.state(t, 6, rules), role.vectors.log(4, 6)); err != nil {
				t.Fatal(err)
			}
			assertViews(6, false)
		})
	}
}
