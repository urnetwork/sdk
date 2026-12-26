//go:build !ios_extension && !js && !ios && !android

package sdk

// CloudSetup().Clouds's answers the apps decode (testdata/app/cloud; AN-131): the offers of the local wizard over the
// root's own GCP and AWS adapters on an enrolled Sidecar whose build names what a plain machine needs in both clouds,
// and the empty list a build that names nothing answers, as one with no adapters does. Android's CloudSetupScreenModel is tested against these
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

// The settings of a build that names what a plain machine needs in both clouds, its values synthetic. An enclave needs
// the release's own check besides, which no setting stands for.
func testCloudBuildSettings(settings *sidecar.SidecarSettings) {
	settings.Cloud.Gcp.OauthClientId = "synthetic.apps.example"
	settings.Cloud.Gcp.KindImages = map[string]string{sidecar.CloudKindIndexer: "projects/synthetic/global/images/family/ur-indexer"}
	settings.Cloud.Aws.TemplateUrl = "https://templates.example/ur-cloud/v1/cloud_aws_stack.json"
}

func TestAppCloudCloudsGolden(t *testing.T) {
	local := newTestSidecarWorld(t).enrolled(t, testCloudBuildSettings)
	setup := local.CloudSetup()
	if setup == nil {
		t.Fatal("no CloudSetup on a local Sidecar")
	}

	// The default local wizard uses this device's adapters.
	checkAppGolden(t, "CloudSetup Clouds over GCP and AWS", "testdata/app/cloud/clouds.json", testAppCloudOffers(t, setup))

	// A build that names nothing yet offers nothing.
	unnamed := newTestEnrolledSidecar(t).CloudSetup()
	checkAppGolden(t, "CloudSetup Clouds of a build that names nothing", "testdata/app/cloud/clouds-none.json", testAppCloudOffers(t, unnamed))

	// An empty adapter set still gives an empty list, never null.
	setup.stateLock.Lock()
	setup.wizard = nil
	setup.localWizard = func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
		return local.Core().NewCloudWizardOn(&sidecar.CloudWizardHostArgs{Hardware: hardware})
	}
	setup.stateLock.Unlock()
	checkAppGolden(t, "CloudSetup Clouds with no adapter", "testdata/app/cloud/clouds-none.json", testAppCloudOffers(t, setup))
}
