//go:build !sidecar_page

package sdk

// The blocker's network updates (connect issue 80; connect ip_blocker_update.go
// and blocker/README.md, "Network updates"). An app device runs one
// connect.BlockerUpdater over its blocker: while the user has the blocker on,
// it checks the signed list the nightly publishes about once a day, verifies
// it against the key compiled into connect, caches it in the space's local
// storage directory and swaps it in. The built-in list stays the fallback,
// and the app UI is unchanged.
//
// A hosted device embeds many devices in one process and keeps the built-in
// list of its release. A space without local state has nowhere to keep the
// list or the schedule. Until connect has the production key no updater is
// built at all, so nothing is fetched or read.

import (
	"context"
	"fmt"

	"github.com/urnetwork/connect"
)

// Builds the updater for an app device with local state. It runs until ctx,
// the device's own, ends; the device's lifecycle join waits for it, so nothing
// writes the storage directory after the device closes.
func (self *DeviceLocal) startBlockerUpdater(
	ctx context.Context,
	settings *DeviceLocalSettings,
	localState *LocalState,
	log connect.Logger,
) {
	if settings.HostedIncompatible || localState == nil {
		return
	}
	var updateSettings *connect.BlockerUpdateSettings
	if settings.blockerUpdateSettings != nil {
		copied := *settings.blockerUpdateSettings
		updateSettings = &copied
	} else {
		updateSettings = connect.DefaultBlockerUpdateSettings()
	}
	updateSettings.Log = log
	blockerUpdater := connect.NewBlockerUpdater(
		ctx,
		self.blocker,
		self.fetchBlockerUpdate,
		localState.localStorageDir,
		updateSettings,
	)
	if blockerUpdater == nil {
		return
	}
	self.blockerUpdater = blockerUpdater
	self.lifecycleWorkers.Add(1)
	go func() {
		defer self.lifecycleWorkers.Done()
		<-blockerUpdater.Done()
	}()
}

// Gets the published signed list through the transport every api call of this
// device uses, with no credential: the file is public and the same for every
// device, so the request names no account and no host. currentVersion lets the
// api answer 304 when it has nothing newer.
func (self *DeviceLocal) fetchBlockerUpdate(ctx context.Context, currentVersion int64) ([]byte, error) {
	api := self.api
	ctx = api.clientInfoContext(ctx)
	requestUrl := fmt.Sprintf("%s/blocker/update?version=%d", api.apiUrl, currentVersion)
	return api.transportHttpGetRaw()(ctx, requestUrl, "")
}
