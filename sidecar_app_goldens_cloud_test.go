//go:build !ios_extension && !js && !ios && !android

package sdk

// CloudSetup().Clouds's answers the apps decode (testdata/app/cloud; AN-131): the offers of the local wizard over the
// root's own GCP and AWS adapters on an enrolled Sidecar at the default cloud settings, which is what the app's local
// backend answers once cloud-gcp's and cloud-aws's sdk files register those adapters (sidecarCloudAdapterFactories),
// and the empty list it answers while none is registered. android's CloudSetupScreenModel is tested against these
// bytes. Regenerate with -update-app-goldens.

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The offers setup answers, as the callback hears them.
func testAppCloudOffers(t *testing.T, setup *SidecarCloudSetup) string {
	t.Helper()
	callback, answer := testCloudCallback[*SidecarBytes](t)
	setup.Clouds(callback)
	offers, err := answer()
	if err != nil {
		t.Fatalf("Clouds: %v", err)
	}
	if offers == nil || !offers.Ok || offers.Code != "" || offers.Message != "" {
		t.Fatalf("Clouds answered %+v", offers)
	}
	return string(offers.Data)
}

func TestAppCloudCloudsGolden(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	setup := local.CloudSetup()
	if setup == nil {
		t.Fatal("no CloudSetup on a local Sidecar")
	}

	// no adapter registered: an empty list, never null
	if len(sidecarCloudAdapterFactories) != 0 {
		t.Fatalf("the sdk registers %d cloud adapters; clouds-none.json is the answer with none", len(sidecarCloudAdapterFactories))
	}
	checkAppGolden(t, "CloudSetup Clouds with no adapter", "testdata/app/cloud/clouds-none.json", testAppCloudOffers(t, setup))

	// the root's GCP and AWS adapters on this Sidecar, as sidecarCloudLocalWizard makes the wizard over them
	setup.stateLock.Lock()
	setup.wizard = nil
	setup.localWizard = func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
		core := local.Core()
		gcp, err := core.NewCloudGcpAdapterOn(hardware)
		if err != nil {
			return nil, err
		}
		aws, err := core.NewCloudAwsAdapterOn(hardware)
		if err != nil {
			return nil, err
		}
		return core.NewCloudWizardOn(&sidecar.CloudWizardHostArgs{
			Adapters: map[string]sidecar.CloudAdapter{sidecar.CloudGcp: gcp, sidecar.CloudAws: aws}, Hardware: hardware,
		})
	}
	setup.stateLock.Unlock()
	checkAppGolden(t, "CloudSetup Clouds over GCP and AWS", "testdata/app/cloud/clouds.json", testAppCloudOffers(t, setup))
}
