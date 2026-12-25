//go:build darwin && (!ios || macos) && !ios_extension && !js

// What the Sidecar of a Mac app does beyond a phone's (§18.4; owner decisions 1227, 1231 and 1238): it hears at once what
// changed in the folders the person added, and starts the scheduled programs that name this computer. In ur daemon, which
// Windows' and Linux's apps run in their process, the daemon does both. A Mac's sandbox keeps the app from that daemon, so
// the app's own Sidecar does.

package sdk

import (
	"github.com/urnetwork/glog"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/macfolders"
)

// Before the core opens its state, since it watches the folders it knows as soon as it has. A folder whose stream can't be
// opened is scanned again from time to time, and its row says so.
func installSidecarMacFolders(local *sidecar.Sidecar, hostClass *sidecarHostClass) {
	if !hostClass.foregroundOnly {
		local.SetFileFolderWatch(nil, macfolders.Events)
	}
}

// Once the core follows the network's config, which a schedule is read from. Only the first of several calls hosts
// them: the core takes one host, which ends with the Sidecar.
func hostSidecarMacSchedules(local *sidecar.Sidecar, hostClass *sidecarHostClass) {
	if !hostClass.foregroundOnly && !local.RunsProgramSchedules() {
		if _, err := local.HostLocalProgramSchedules(); err != nil && !local.RunsProgramSchedules() {
			glog.Infof("[sidecar]this computer's scheduled programs don't start: %s", err)
		}
	}
}
