//go:build sidecar_testhooks && !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/sidecar"
)

// The host of a broker that nothing asks in these tests.
type testSidecarInputHost struct{}

// See sidecar.HumanInputHost.
func (self testSidecarInputHost) Prompt(ctx context.Context, request *sidecar.HumanInputRequest) (*sidecar.HumanInputAnswer, error) {
	return nil, sidecar.ErrHumanInputUnavailable
}

// See sidecar.HumanInputHost.
func (self testSidecarInputHost) Verify(ctx context.Context, deviceId sidecar.Id, transcript []byte, proof []byte) error {
	return sidecar.ErrHumanInputUnavailable
}

// What a person gave an agent for its run goes with the device's enrollment and with the app's or the page's own end,
// though the run itself never ended.
func TestSidecarHumanInputEndsWithItsDevice(t *testing.T) {
	// without the app's end, the owner has no enrollment any more, and the first call that asks for its broker ends the last one
	for name, appEnds := range map[string]bool{"the enrollment": false, "the app": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				settings := sidecar.DefaultHumanInputSettings()
				settings.Host, settings.DeviceId = testSidecarInputHost{}, sidecar.NewId()
				broker, err := sidecar.NewHumanInput(settings)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				owner, source := &sidecar.Sidecar{}, newSidecarInputDialogsOf(ctx, nil)
				source.brokerLock.Lock()
				source.keepWithLock(owner, &sidecar.SidecarIdentity{NetworkId: sidecar.NewId(), SidecarId: settings.DeviceId, Generation: 1}, broker)
				source.brokerLock.Unlock()
				runIds := []sidecar.Id{sidecar.NewId(), sidecar.NewId()}
				for _, runId := range runIds {
					if err := broker.KeepForRunForTest(runId, []byte("synthetic-one")); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				for _, runId := range runIds {
					if broker.KeptForRunForTest(runId) != 1 {
						t.Fatal("a value went before its device did")
					}
				}
				if appEnds {
					cancel()
					synctest.Wait()
				}
				if source.inputFor(owner) != nil {
					t.Error("there is a broker for a device that ended")
				}
				for _, runId := range runIds {
					if broker.KeptForRunForTest(runId) != 0 {
						t.Error("a run still has the person's value")
					}
				}
			})
		})
	}
}
