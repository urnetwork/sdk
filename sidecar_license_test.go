//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Our api hands the release's models to the apps, so an app's list names each
// one under its license, by the page its file comes from.
func TestLicensesNameTheModels(t *testing.T) {
	models := map[string]string{} // the file's url, and the license the manifest gives the model
	local, err := sidecar.InferReleaseManifest(sidecar.DefaultInferSettings())
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range local.Models {
		for _, file := range model.Files {
			models[file.Url] = model.License
		}
	}
	guards, err := sidecar.SafetyReleaseManifest(sidecar.DefaultSafetySettings())
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range guards.Models {
		models[model.Model.Url] = model.License
	}
	if len(local.Models) == 0 || len(guards.Models) == 0 {
		t.Fatal("a manifest of the release has no model")
	}
	for url, spdx := range models {
		named := slices.ContainsFunc(GetLicenses("").getAll(), func(license *LicenseInfo) bool {
			return license.Url != "" && strings.HasPrefix(url, license.Url+"/") && license.Spdx == spdx && license.Text != ""
		})
		if !named {
			t.Errorf("no license entry names the model of %s under %s: add it to licenses/extra.yml", url, spdx)
		}
	}
}
