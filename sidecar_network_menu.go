//go:build !ios_extension && !js && !sidecar_http

// Desktop menu sources for D1 to D4. A desktop without an existing Sidecar
// opens a session on the local daemon for one menu opening only. No pairing,
// disclosure acknowledgement or program action is issued here.
package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Uses the signed-in network on this app's daemon. Without that network's
// enrollment the menu continues to show the api's devices alone.
func (self *Api) OpenNetworkMenuViewControllerWithDaemon(localState *LocalState) *NetworkMenuViewController {
	return self.openNetworkMenuWithDaemon(localState, nil, sidecarRemoteOptions{})
}

// OpenNetworkMenuViewControllerWithDaemon on the daemon socket settings name. A sandboxed macOS app reaches the daemon
// only in its app-group container (DaemonSocketDir): the default socket is outside its sandbox, and the menu would
// show no daemon section, as if there were no daemon.
func (self *Api) OpenNetworkMenuViewControllerWithDaemonSettings(localState *LocalState, settings *SidecarSettings) *NetworkMenuViewController {
	return self.openNetworkMenuWithDaemon(localState, settings, sidecarRemoteOptions{})
}

// A menu opening owns only a read subscription. App navigation always
// acquires its own session, rechecking the credential and enrollment.
func (self *Api) openNetworkMenuWithDaemon(localState *LocalState, daemonSettings *SidecarSettings, options sidecarRemoteOptions) *NetworkMenuViewController {
	settings := defaultNetworkMenuSettings()
	settings.localState = localState
	settings.openSections = func(ctx context.Context) *networkMenuSections {
		owner := self.openDesktopSidecar(ctx, localState, daemonSettings, options)
		if owner == nil {
			return nil
		}
		context.AfterFunc(ctx, owner.Close)
		return networkMenuSectionsOf(owner)
	}
	return newNetworkMenuViewController(self.ctx, self, nil, nil, settings)
}

// Opens the app's sidecar for the signed-in device. Run off the UI thread.
// The caller closes the handle with the app screen; a sign-out, or a sign-in
// as another person, closes it at once.
// No enrollment or confirmation is performed here. The daemon can require
// presence for a change, in which case a desktop without a signer refuses it.
func (self *Api) OpenDesktopSidecar(localState *LocalState) *Sidecar {
	return self.openDesktopSidecar(self.ctx, localState, nil, sidecarRemoteOptions{})
}

// Install the selection before the first status read. A daemon's default
// network may be a different account.
func (self *Api) openDesktopSidecar(ctx context.Context, localState *LocalState, settings *SidecarSettings, options sidecarRemoteOptions) *Sidecar {
	if settings == nil {
		settings = DefaultSidecarSettings()
	}
	jwt := self.GetByJwt()
	person, knownPerson := sidecarPersonOf(jwt)
	_, knownClient := desktopClientId(jwt, localState)
	if !knownPerson || !knownClient || ctx.Err() != nil {
		return nil
	}
	options.menuNetworkId = newId(person.networkId)
	owner, err := newSidecarRemote(ctx, nil, settings, &options)
	if err != nil {
		return nil
	}
	_, remote := owner.backends()
	backend := remote.(*sidecarRemoteBackend)
	if backend.refresh(ctx) != nil || backend.sidecarId() == nil {
		owner.Close()
		return nil
	}
	state, _ := backend.state()
	if state != sidecarRemoteStateOnline && state != sidecarRemoteStateOffline {
		owner.Close()
		return nil
	}
	// Another member of the team may have left a daemon of theirs here.
	enrollment, read := owner.readEnrollment()
	if !read || !person.owns(&enrollment) || !self.signedInAs(jwt) || ctx.Err() != nil {
		owner.Close()
		return nil
	}
	go connect.HandleError(backend.followEvents)
	go connect.HandleError(func() {
		self.awaitOtherPerson(owner.ctx, person)
		owner.Close()
	})
	return owner
}

// Waits until the sign-in is another person's, or nobody's, or ctx ends.
func (self *Api) awaitOtherPerson(ctx context.Context, person sidecarPerson) {
	for {
		changed := self.byJwtChanged()
		if current, ok := sidecarPersonOf(self.GetByJwt()); !ok || current != person {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// Whether the app is still signed in as it was with jwt. A token renewed meanwhile names the same device on the same
// network, and the opening goes on; any other change of the credential is a session change.
func (self *Api) signedInAs(jwt string) bool {
	current := self.GetByJwt()
	if current == jwt {
		return true
	}
	device, named := parseClientJwtIdentity(jwt)
	renewed, renewedNamed := parseClientJwtIdentity(current)
	return named && renewedNamed && device == renewed && sameNetworkOrUnknown(jwt, current)
}

// The app's Sidecar owns the sources. The menu only subscribes while open.
func networkMenuSectionsOf(owner *Sidecar) *networkMenuSections {
	return &networkMenuSections{
		listeners:     &networkMenuListeners{SidecarListeners: owner.Listeners()},
		programs:      newNetworkMenuPrograms(newSidecarNetworkMenuProgramsSource(owner.Programs())),
		followStorage: owner.followNetworkMenuStorage,
		followThreads: owner.followNetworkMenuThreads,
	}
}

// The existing list and refresh methods are read-only. Disclosure prompts
// belong to the app. A failed subscription still permits an initial list.
type networkMenuListeners struct{ *SidecarListeners }

// Subscribe to list changes for this opening.
func (self *networkMenuListeners) addChangeCallback(changed func()) Sub {
	sub, _ := self.addListener(sidecarListenersWatch{SidecarListenersListener: networkMenuListenersChanged(changed)})
	return sub
}

// A listener never answers a request from the menu.
type networkMenuListenersChanged func()

// Re-read the current badges and disclosure state.
func (self networkMenuListenersChanged) OnListenersChanged() { self() }

// The app owns the acknowledgement.
func (self networkMenuListenersChanged) OnUiRequest(string) {}

// Signals a fresh read of the status and pairings together.
type networkMenuStorageChanged func()

// Coalesce a burst into one read on the opening's worker.
func (self networkMenuStorageChanged) OnStorageChanged() { self() }

// Subscribe before reading. No path, pairing number or pending offer is
// retained in the menu. The Sidecar's close also clears the readout.
func (self *Sidecar) followNetworkMenuStorage(ctx context.Context, publish func(networkMenuStorage)) {
	if ctx.Err() != nil {
		return
	}
	storage := self.Storage()
	if storage == nil {
		return
	}
	wake := make(chan struct{}, 1)
	sub := storage.AddListener(networkMenuStorageChanged(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	storage.Refresh()
	for ctx.Err() == nil {
		publish(networkMenuStorageOf(storage.State()))
		select {
		case <-ctx.Done():
			return
		case <-storage.ctx.Done():
			publish(networkMenuStorage{})
			return
		case <-wake:
		}
	}
}

// A failed part of Storage.State retains its last answer. Never reuse it
// for a pairing or a sync claim. An unavailable pairing list does not hide
// the route to Paired devices on a known island.
func networkMenuStorageOf(stateJson string) networkMenuStorage {
	var state sidecarStorageState
	if json.Unmarshal([]byte(stateJson), &state) != nil || state.Status == nil {
		return networkMenuStorage{}
	}
	readPairings := true
	for _, unavailable := range state.Unavailable {
		if unavailable == nil {
			continue
		}
		switch unavailable.Part {
		case sidecarStoragePartStatus:
			return networkMenuStorage{}
		case sidecarStoragePartPairings:
			readPairings = false
		}
	}
	status := state.Status
	switch status.Mode {
	case SidecarStorageStoreIsland:
		if !status.HolderThis {
			return networkMenuStorage{}
		}
		row := networkMenuStorage{showPair: true}
		if !readPairings || status.PairedCount <= 0 {
			return row
		}
		row.pairedSidecarIds = map[connect.Id]bool{}
		for _, pairing := range state.Pairings {
			if pairing != nil && pairing.PeerId != nil && pairing.State == sidecar.IslandPairingPaired &&
				!pairing.UnpairedByPeer && !pairing.HandOffPending && !pairing.UnpairNeedsConfirmation {
				row.pairedSidecarIds[pairing.PeerId.id] = true
			}
		}
		return row
	case SidecarStorageStoreNetwork:
		if !status.HolderThis && status.Holder != "" && status.QueuedCount >= 0 && (status.holderAway() || status.holderTakes()) {
			return networkMenuStorage{showSync: true, holder: status.Holder,
				offline: status.holderAway(), waitingCount: status.QueuedCount}
		}
	}
	return networkMenuStorage{}
}
