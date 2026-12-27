//go:build darwin && (!ios || macos) && !ios_extension && !js

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/glog"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tlsacme"
)

// A Mac's app opens its computer's names and links itself (sidecar_names_own.go).
const sidecarOpensToOthersHere = true

var errSidecarNamesNoStorage = errors.New("the network's storage isn't there yet")

// Gives publish what a name needs to have an address on a domain of the person's own: the certificate authority's
// client, which no phone's build and no page has. The domain's certificate account is made after the person agreed to the
// authority's terms for that very name (the core's DESIGN.md, 13.10), and its key is in their secret repo. The names'
// component runs it and ends it.
func addSidecarOwnDomains(local *sidecar.Sidecar, publish *sidecar.TlsPublishArgs) {
	settings := tlsacme.Settings()
	own, err := tlsacme.NewOwn(&tlsacme.OwnArgs{Running: local, Settings: settings, Wait: settings.IdlePollInterval, Evs: func() (*sidecar.EvsClient, error) {
		if evs := local.EvsClient(); evs != nil {
			return evs, nil
		}
		return nil, errSidecarNamesNoStorage
	}})
	if err != nil {
		glog.Infof("[sidecar]no page gets an address on an own domain: %s", err)
		return
	}
	if own.ReadsRecords() {
		publish.Own = own
	}
	publish.RunOwn = func(ctx context.Context) {
		defer own.Close()
		own.Run(ctx)
	}
}
