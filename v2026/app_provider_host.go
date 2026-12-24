//go:build !js && !ios_extension

// The storage and devices of the macOS app's provider (app_provider.go).
//
// The host keeps one network space manager on a directory that only the app's
// provider uses, imports the app's network space into it, and builds each
// provider-only device there the way the packet tunnel extension builds its
// device (PacketTunnelProvider.startTunnel): the stored client is checked
// against the configured one and stale state is reset, the client credential
// is selected for the instance, the stored identity is loaded, and the
// device's preferences are loaded and saved before its rpc server opens. The
// device has no tunnel and no destination: it only provides.
//
// Called only from the provider's run loop, so it needs no lock of its own.
package sdk

import (
	"errors"

	"github.com/urnetwork/connect/v2026"
)

type appProviderSpaceHost struct {
	storagePath           string
	clientInfo            *ClientInfo
	deviceDescription     string
	deviceSpec            string
	appVersion            string
	memoryTargetByteCount int64
	log                   connect.Logger

	networkSpaceManager *NetworkSpaceManager
}

var _ appProviderHost = (*appProviderSpaceHost)(nil)

// The space of `identity` in this host's storage, imported from the app's.
func (self *appProviderSpaceHost) space(identity appProviderIdentity) (*NetworkSpace, *LocalState, error) {
	if self.networkSpaceManager == nil {
		self.networkSpaceManager = NewNetworkSpaceManager(self.storagePath)
	}
	space, err := self.networkSpaceManager.ImportNetworkSpaceFromJson(identity.networkSpaceJson)
	if err != nil {
		return nil, nil, errors.New("import the network space")
	}
	if space == nil {
		return nil, nil, errors.New("the network space did not import")
	}
	if self.clientInfo != nil {
		if api := space.GetApi(); api != nil {
			api.SetClientInfo(self.clientInfo)
		}
	}
	asyncLocalState := space.GetAsyncLocalState()
	if asyncLocalState == nil || asyncLocalState.GetLocalState() == nil {
		return nil, nil, errors.New("the network space has no local state")
	}
	return space, asyncLocalState.GetLocalState(), nil
}

// The tunnel's reset rule (tunnelLocalStateRequiresReset): state stored for
// another instance, or for another client under this one, is reset, and the
// stored identity goes too unless both name the same network, so one
// network's identity never runs under another's client. Whether the stored
// preferences are this client's to load: the stored auth was this client's, or
// a completed reset left them empty (the tunnel's loadOwnedPreferences).
func appProviderResetStaleState(space *NetworkSpace, localState *LocalState, identity appProviderIdentity) (loadOwnedPreferences bool, err error) {
	snapshot, err := space.GetAuthStateSnapshot()
	if err != nil {
		return false, err
	}
	if snapshot.GetEmpty() {
		return false, nil
	}
	storedInstanceId := snapshot.GetInstanceId()
	if storedInstanceId == nil {
		return false, errors.New("stored client auth has no instance")
	}
	reset := storedInstanceId.String() != identity.instanceId
	storedClientJwt := snapshot.GetByClientJwt()
	if !reset && storedClientJwt != "" {
		stored, storedErr := parseStartupClientJwt(storedClientJwt)
		configured, configuredErr := parseStartupClientJwt(identity.byClientJwt)
		reset = storedErr != nil || configuredErr != nil || !configured.compatibleIdentity(stored)
	}
	if !reset {
		return true, nil
	}
	storedNetworkId := byJwtNetworkId(storedClientJwt)
	sameNetwork := storedNetworkId != "" && storedNetworkId == byJwtNetworkId(identity.byClientJwt)
	result, err := space.ResetLocalStateIfCurrent(snapshot)
	if err != nil {
		return false, err
	}
	if !result.GetReset() {
		return false, errors.New("stored client auth changed during its reset")
	}
	if !sameNetwork {
		if err := localState.Logout(); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (self *appProviderSpaceHost) startDevice(identity appProviderIdentity, rpc appProviderRpc, providePaused bool) (appProviderDevice, error) {
	space, localState, err := self.space(identity)
	if err != nil {
		return nil, err
	}
	instanceId, err := ParseId(identity.instanceId)
	if err != nil {
		return nil, errors.New("invalid instance")
	}
	loadOwnedPreferences, err := appProviderResetStaleState(space, localState, identity)
	if err != nil {
		return nil, err
	}
	byClientJwt, err := localState.SelectClientJwtForInstance(identity.byClientJwt, instanceId)
	if err != nil {
		return nil, err
	}
	keyMaterialResult, err := localState.ReadDeviceLocalKeyMaterial()
	if err != nil {
		// a failed read is not a missing identity: never start on a new one
		return nil, err
	}
	keyMaterial := keyMaterialResult.GetKeyMaterial()

	device, err := NewDeviceLocalWithMemoryTarget(
		space,
		byClientJwt,
		self.deviceDescription,
		self.deviceSpec,
		self.appVersion,
		instanceId,
		false,
		keyMaterial,
		self.memoryTargetByteCount,
	)
	if err != nil {
		if device != nil {
			device.Close()
		}
		return nil, err
	}
	failStart := func(err error) (appProviderDevice, error) {
		device.Close()
		<-device.lifecycleDone
		return nil, err
	}

	// the app's device only provides: a destination saved while the app's
	// remote connected through it, in the moment before the tunnel took the
	// client, is dropped rather than restored as a consumer (the tunnel's
	// persistDisconnect for an explicit disconnect)
	snapshot, err := space.GetAuthStateSnapshot()
	if err != nil {
		return failStart(err)
	}
	if err := snapshot.SetConnectLocation(nil); err != nil {
		return failStart(err)
	}
	// as the tunnel: owned preferences load and autosave is on before the
	// rpc opens, so the app's first sync cannot predate autosave
	if loadOwnedPreferences {
		loaded, err := device.Load()
		if err != nil {
			return failStart(err)
		}
		if !loaded.GetLoaded() {
			return failStart(errors.New("the device preferences did not load"))
		}
	}
	if err := device.SetAutoSave(true); err != nil {
		return failStart(err)
	}
	device.SetTunnelStarted(false)
	device.SetProvidePaused(providePaused)
	// a new identity must survive this run even when nothing else saves it
	if err := device.SaveKeyMaterial(); err != nil {
		self.log.Infof("[appprovider]save key material err = %s\n", err)
	}
	appDevice := &appProviderLocalDevice{device: device, localState: localState}
	if err := appDevice.setRpc(rpc); err != nil {
		return failStart(err)
	}
	return appDevice, nil
}

func (self *appProviderSpaceHost) storedClientIdentity(identity appProviderIdentity) (*clientIdentityDocument, error) {
	_, localState, err := self.space(identity)
	if err != nil {
		return nil, err
	}
	return localState.exportClientIdentity(nil)
}

func (self *appProviderSpaceHost) adoptClientIdentity(identity appProviderIdentity, document *clientIdentityDocument) error {
	space, localState, err := self.space(identity)
	if err != nil {
		return err
	}
	if _, err := appProviderResetStaleState(space, localState, identity); err != nil {
		return err
	}
	_, err = localState.importClientIdentity(document, identity.byClientJwt)
	return err
}

func (self *appProviderSpaceHost) signOut(identity appProviderIdentity) error {
	_, localState, err := self.space(identity)
	if err != nil {
		return err
	}
	return localState.Logout()
}

func (self *appProviderSpaceHost) close() {
	if self.networkSpaceManager != nil {
		self.networkSpaceManager.Close()
		self.networkSpaceManager = nil
	}
}

// A provider-only DeviceLocal.
type appProviderLocalDevice struct {
	device     *DeviceLocal
	localState *LocalState
}

func (self *appProviderLocalDevice) setProvidePaused(providePaused bool) {
	self.device.SetProvidePaused(providePaused)
}

func (self *appProviderLocalDevice) setRpc(rpc appProviderRpc) error {
	if !rpc.present() {
		self.device.CloseRpcServer()
		return nil
	}
	return self.device.SetRpcServer(rpc.serverPem, rpc.clientCertPem, rpc.hostPort)
}

func (self *appProviderLocalDevice) clientIdentity() (*clientIdentityDocument, error) {
	return self.localState.exportClientIdentity(self.device.GetKeyMaterial())
}

func (self *appProviderLocalDevice) close() {
	self.device.Close()
}

func (self *appProviderLocalDevice) done() <-chan struct{} {
	return self.device.lifecycleDone
}
