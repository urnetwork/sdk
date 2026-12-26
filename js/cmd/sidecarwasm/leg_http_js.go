//go:build js && wasm && sidecar_http

// The main on the sidecar_http leg, the extension's Worker's (§18.10, D-SDK-19): this leg's NewSidecar, which takes no
// components and links no connect package, as the page Worker built before ur.io's sidecar_page leg (owner decision
// 794).

package main

import (
	"context"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The leg this main was built for, as the boot test reads it.
const pageLegName = "sidecar_http"

// This leg's settings: the root's defaults, whose pass cost is already §5.9's wasm cost (settings_http.go).
func newPageSettings() *sidecar.SidecarSettings {
	return sidecar.DefaultSidecarSettings()
}

// Nothing: this leg runs no compute (the root's sidecar_compute_leg.go), so it reaches no broker.
func applyPageComputeUrl(settings *sidecar.SidecarSettings, computeUrl string) {
}

// This leg sets up nothing in a cloud.
func applyPageCloud(settings *sidecar.SidecarSettings, database *indexedDb) {
}

// Nothing: this leg runs no storage service, so its device holds no store.
func applyPageStore(settings *sidecar.SidecarSettings, instance string, memberDevice bool) {
}

// This program moves no storage.
func setPageMetered(*sidecar.Sidecar, bool) {}

// Nothing: there is none to remove.
func removePageStores(instance string) error {
	return nil
}

// The network's Sidecar on host, this leg's, behind no TLS group gate: ur.io's page Worker reads the browser's TLS
// group on the sidecar_page leg (leg_page_js.go), and the extension's Worker, Later, reads none yet.
func newPageSidecar(ctx context.Context, host sidecar.SidecarHost, settings *sidecar.SidecarSettings) (*sidecar.Sidecar, *sidecarworker.TlsGroupGate, error) {
	local, err := sidecar.NewSidecar(ctx, host, settings)
	return local, nil, err
}
