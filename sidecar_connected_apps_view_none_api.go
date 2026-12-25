//go:build !ios_extension && sidecar_http && !js

package sdk

// sidecar_connected_apps_view_none_api.go -- the Connected apps page of an Api alone,
// in a build that has no sites.

import (
	"context"
)

func newSidecarConnectedAppsApiSource(ctx context.Context, api *Api) (source sidecarConnectedAppsSource, member sidecarViewMember, end func()) {
	return &sidecarConnectedAppsNoSource{}, newSidecarViewPersonMember(nil, api), func() {}
}
