//go:build (!darwin || (ios && !macos)) && !ios_extension && !js

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// A phone's or a page's Sidecar does neither, and elsewhere the daemon does (sidecar_local_mac.go).
func installSidecarMacFolders(local *sidecar.Sidecar, hostClass *sidecarHostClass) {}

func hostSidecarMacSchedules(local *sidecar.Sidecar, hostClass *sidecarHostClass) {}
