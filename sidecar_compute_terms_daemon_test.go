//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's terms wire against ur daemon's own (the root's compute_daemon_terms.go, which builds on desktop
// legs alone, as this file does): the method names are the daemon's, AcceptTerms' params decode whole into the
// daemon's, which it reads strictly, and the acceptance is the daemon's Confirm method while reading the terms is not.

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestComputeTermsControlWireMatchesTheDaemon(t *testing.T) {
	if sidecarControlMethodComputeTerms != sidecar.DaemonMethodComputeTerms || sidecarControlMethodComputeTermsAccept != sidecar.DaemonMethodComputeTermsAccept {
		t.Errorf("the sdk calls %s and %s", sidecarControlMethodComputeTerms, sidecarControlMethodComputeTermsAccept)
	}
	confirms := map[string]bool{}
	for _, method := range sidecar.DaemonComputeTermsMethods(nil) {
		confirms[method.Name] = method.Confirm
	}
	if !confirms[sidecarControlMethodComputeTermsAccept] || confirms[sidecarControlMethodComputeTerms] || len(confirms) != 2 {
		t.Errorf("the daemon's Confirm methods are %v", confirms)
	}
	data, err := json.Marshal(&sidecarControlComputeTermsAcceptParams{Network: "n", Version: 3})
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	params := &sidecar.DaemonComputeTermsAcceptParams{}
	if err := decoder.Decode(params); err != nil || params.Version != 3 || params.Network != "n" {
		t.Errorf("the params %s read %+v, %v", data, params, err)
	}
}
