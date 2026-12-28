//go:build !js

// The identity an install's connect client presents, as one document that
// moves between the two processes that take turns running that client on
// macOS: the app's provider while the VPN is off and the packet tunnel while
// it is on (docs/MACOS-APP-PROVIDER.md). Each process keeps its own local
// state, so without this each would present its own keys under the one client
// id, and peers and the platform would see the identity change at every
// handoff.
//
// The document carries what the client presents and peers pin: the client key
// seed and the provide tls certificate and key (DeviceLocalKeyMaterial), the
// extender identity seed, the per-network extender keys, and the lag.dev
// measurement key. Settings are not identity: they reach whichever device runs
// through the device rpc, as before.
//
// Import overwrites every part the document carries and leaves the parts it
// does not carry as they are. Errors name the stage and never the bytes.
package sdk

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/urnetwork/connect/v2026"
)

const clientIdentityDocumentVersion = 1

// The most a measurement key file may hold. A pem private key is far smaller;
// the bound keeps a corrupt file from being read whole into a document.
const clientIdentityMeasurementKeyMaxBytes = 16 * 1024

type clientIdentityDocument struct {
	Version   int    `json:"version"`
	NetworkId string `json:"network_id,omitempty"`

	ClientKeySeed            []byte `json:"client_key_seed,omitempty"`
	ProvideTlsCertificatePem []byte `json:"provide_tls_certificate_pem,omitempty"`
	ProvideTlsPrivateKeyPem  []byte `json:"provide_tls_private_key_pem,omitempty"`

	ExtenderKeySeedHex        string                              `json:"extender_key_seed_hex,omitempty"`
	ExtenderNetworkKeys       map[string]*extenderNetworkKeyState `json:"extender_network_keys,omitempty"`
	ExtenderMeasurementKeyPem []byte                              `json:"extender_measurement_key_pem,omitempty"`
}

// The device key material the document carries, nil when it carries none.
func (self *clientIdentityDocument) keyMaterial() *DeviceLocalKeyMaterial {
	keyMaterial := NewDeviceLocalKeyMaterial(
		self.ClientKeySeed,
		self.ProvideTlsCertificatePem,
		self.ProvideTlsPrivateKeyPem,
	)
	if keyMaterial.IsEmpty() {
		return nil
	}
	keyMaterial.networkId = self.NetworkId
	return keyMaterial
}

// Whether two documents present the same identity.
func (self *clientIdentityDocument) equal(other *clientIdentityDocument) bool {
	if self == nil || other == nil {
		return self == other
	}
	a, err := json.Marshal(self)
	if err != nil {
		return false
	}
	b, err := json.Marshal(other)
	if err != nil {
		return false
	}
	return string(a) == string(b)
}

func (self *clientIdentityDocument) validate() error {
	if self.Version != clientIdentityDocumentVersion {
		return errors.New("client identity has an unsupported version")
	}
	if self.NetworkId != "" {
		if _, err := ParseId(self.NetworkId); err != nil {
			return errors.New("client identity has an invalid network")
		}
	}
	if len(self.ClientKeySeed) != ed25519.SeedSize {
		// the client key is what the identity is: a document without one is
		// not an identity to hand over
		return errors.New("client identity has no valid client key")
	}
	if (len(self.ProvideTlsCertificatePem) == 0) != (len(self.ProvideTlsPrivateKeyPem) == 0) {
		return errors.New("client identity has half of its provide tls key")
	}
	if self.ExtenderKeySeedHex != "" {
		if _, err := connect.ParseExtenderKeySeedHex(self.ExtenderKeySeedHex); err != nil {
			return errors.New("client identity has an invalid extender key")
		}
	}
	for networkId, keyState := range self.ExtenderNetworkKeys {
		if _, err := ParseId(networkId); err != nil {
			return errors.New("client identity has an invalid extender network")
		}
		if keyState == nil {
			return errors.New("client identity has an empty extender network key")
		}
		if _, err := connect.ParseExtenderKeySeedHex(keyState.SeedHex); err != nil {
			return errors.New("client identity has an invalid extender network key")
		}
	}
	if clientIdentityMeasurementKeyMaxBytes < len(self.ExtenderMeasurementKeyPem) {
		return errors.New("client identity has an oversized measurement key")
	}
	return nil
}

// Parses and validates a document. The errors never carry the document's
// bytes: some decoder errors would quote them.
func parseClientIdentityJson(clientIdentityJson string) (*clientIdentityDocument, error) {
	document := &clientIdentityDocument{}
	if err := json.Unmarshal([]byte(clientIdentityJson), document); err != nil {
		return nil, errors.New("decode client identity")
	}
	if err := document.validate(); err != nil {
		return nil, err
	}
	return document, nil
}

func (self *clientIdentityDocument) toJson() (string, error) {
	documentBytes, err := json.Marshal(self)
	if err != nil {
		return "", errors.New("encode client identity")
	}
	return string(documentBytes), nil
}

// The identity this local state keeps. `keyMaterial` is the running device's
// material, which is what its client presents; nil reads the stored material.
// nil when the state keeps no client key.
func (self *LocalState) exportClientIdentity(keyMaterial *DeviceLocalKeyMaterial) (*clientIdentityDocument, error) {
	if keyMaterial == nil || keyMaterial.IsEmpty() {
		stored, err := self.LoadDeviceLocalKeyMaterial()
		if err != nil {
			return nil, err
		}
		keyMaterial = stored
	}
	if keyMaterial == nil || len(keyMaterial.GetClientKeySeed()) == 0 {
		return nil, nil
	}

	document := &clientIdentityDocument{
		Version:                  clientIdentityDocumentVersion,
		NetworkId:                keyMaterial.networkId,
		ClientKeySeed:            keyMaterial.GetClientKeySeed(),
		ProvideTlsCertificatePem: keyMaterial.GetProvideTlsCertificatePem(),
		ProvideTlsPrivateKeyPem:  keyMaterial.GetProvideTlsPrivateKeyPem(),
	}

	// read only: an absent or unreadable extender key is left out rather than
	// made here, so exporting never changes the state it reads
	if stateBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, extenderKeyFileName)); err == nil {
		keyState := &extenderKeyState{}
		if err := json.Unmarshal(stateBytes, keyState); err == nil {
			if _, err := connect.ParseExtenderKeySeedHex(keyState.SeedHex); err == nil {
				document.ExtenderKeySeedHex = keyState.SeedHex
			}
		}
	}
	func() {
		self.extenderNetworkKeysLock.Lock()
		defer self.extenderNetworkKeysLock.Unlock()
		keysState := self.extenderNetworkKeysWithLock()
		for networkId, keyState := range keysState.Networks {
			if keyState == nil {
				continue
			}
			if _, err := connect.ParseExtenderKeySeedHex(keyState.SeedHex); err != nil {
				continue
			}
			if document.ExtenderNetworkKeys == nil {
				document.ExtenderNetworkKeys = map[string]*extenderNetworkKeyState{}
			}
			document.ExtenderNetworkKeys[networkId] = &extenderNetworkKeyState{
				SeedHex:    keyState.SeedHex,
				CreateTime: keyState.CreateTime,
			}
		}
	}()
	measurementKeyPath := filepath.Join(self.localStorageDir, extenderMeasurementKeyFileName)
	if info, err := os.Stat(measurementKeyPath); err == nil && info.Mode().IsRegular() &&
		info.Size() <= clientIdentityMeasurementKeyMaxBytes {
		if measurementKeyPem, err := os.ReadFile(measurementKeyPath); err == nil && 0 < len(measurementKeyPem) {
			document.ExtenderMeasurementKeyPem = measurementKeyPem
		}
	}
	return document, nil
}

// Writes every part of `document` into this local state, before a device is
// built on it. `byClientJwt` is the credential that device will run: a
// document of another network is refused, so one network's identity never
// runs under another's client (DeviceLocalKeyMaterial). The device key
// material to build the device with, as written.
func (self *LocalState) importClientIdentity(document *clientIdentityDocument, byClientJwt string) (*DeviceLocalKeyMaterial, error) {
	if err := document.validate(); err != nil {
		return nil, err
	}
	credentialNetworkId := byJwtNetworkId(byClientJwt)
	if document.NetworkId != "" && credentialNetworkId != "" && document.NetworkId != credentialNetworkId {
		return nil, errors.New("client identity belongs to another network")
	}
	keyMaterial := document.keyMaterial()
	if keyMaterial.networkId == "" {
		keyMaterial.networkId = credentialNetworkId
	}

	writeAtomic := func(name string, data []byte) error {
		path := filepath.Join(self.localStorageDir, name)
		tempPath := path + ".tmp"
		if err := os.WriteFile(tempPath, data, LocalStorageFilePermissions); err != nil {
			os.Remove(tempPath)
			return err
		}
		return os.Rename(tempPath, path)
	}

	err := func() error {
		self.authStateLock.Lock()
		defer self.authStateLock.Unlock()
		return self.setDeviceLocalKeyMaterialWithLock(keyMaterial)
	}()
	if err != nil {
		return nil, errors.New("save client identity key material")
	}
	if document.ExtenderKeySeedHex != "" {
		stateBytes, err := json.Marshal(&extenderKeyState{SeedHex: document.ExtenderKeySeedHex})
		if err != nil {
			return nil, errors.New("encode client identity extender key")
		}
		if err := writeAtomic(extenderKeyFileName, stateBytes); err != nil {
			return nil, errors.New("save client identity extender key")
		}
	}
	if document.ExtenderNetworkKeys != nil {
		err := func() error {
			self.extenderNetworkKeysLock.Lock()
			defer self.extenderNetworkKeysLock.Unlock()
			keysState := &extenderNetworkKeysState{Networks: map[string]*extenderNetworkKeyState{}}
			for networkId, keyState := range document.ExtenderNetworkKeys {
				keysState.Networks[networkId] = &extenderNetworkKeyState{
					SeedHex:    keyState.SeedHex,
					CreateTime: keyState.CreateTime.UTC(),
				}
			}
			stateBytes, err := json.Marshal(keysState)
			if err != nil {
				return err
			}
			return writeAtomic(extenderNetworkKeysFileName, stateBytes)
		}()
		if err != nil {
			return nil, errors.New("save client identity extender network keys")
		}
	}
	if 0 < len(document.ExtenderMeasurementKeyPem) {
		if err := writeAtomic(extenderMeasurementKeyFileName, document.ExtenderMeasurementKeyPem); err != nil {
			return nil, errors.New("save client identity measurement key")
		}
	}
	return keyMaterial, nil
}

// The identity `device` presents, as a document to hand to the process that
// runs the client next. The tunnel answers the app with it, so the app can
// adopt an identity the tunnel made before the app kept one. Empty when the
// device has no client key yet.
func ExportClientIdentityJson(device *DeviceLocal) (string, error) {
	if device == nil {
		return "", errors.New("client identity export needs a device")
	}
	keyMaterial := device.GetKeyMaterial()
	var localState *LocalState
	if device.networkSpace != nil && device.networkSpace.asyncLocalState != nil {
		localState = device.networkSpace.asyncLocalState.localState
	}
	var document *clientIdentityDocument
	if localState != nil {
		exported, err := localState.exportClientIdentity(keyMaterial)
		if err != nil {
			return "", err
		}
		document = exported
	} else if len(keyMaterial.GetClientKeySeed()) == ed25519.SeedSize {
		document = &clientIdentityDocument{
			Version:                  clientIdentityDocumentVersion,
			NetworkId:                keyMaterial.networkId,
			ClientKeySeed:            keyMaterial.GetClientKeySeed(),
			ProvideTlsCertificatePem: keyMaterial.GetProvideTlsCertificatePem(),
			ProvideTlsPrivateKeyPem:  keyMaterial.GetProvideTlsPrivateKeyPem(),
			ExtenderKeySeedHex:       extenderKeySeedHexOrEmpty(keyMaterial.GetExtenderKeySeed()),
		}
	}
	if document == nil {
		return "", nil
	}
	return document.toJson()
}

// Writes a handed over identity into `localState` before the device that will
// present it is built, and returns the key material to build that device with.
// `byClientJwt` is the credential the device will run; an identity of another
// network is refused. The tunnel calls this with the identity the app placed in
// its profile.
func ImportClientIdentityJson(localState *LocalState, clientIdentityJson string, byClientJwt string) (*DeviceLocalKeyMaterial, error) {
	if localState == nil {
		return nil, errors.New("client identity import needs a local state")
	}
	document, err := parseClientIdentityJson(clientIdentityJson)
	if err != nil {
		return nil, err
	}
	return localState.importClientIdentity(document, byClientJwt)
}

func extenderKeySeedHexOrEmpty(seed []byte) string {
	if len(seed) == 0 {
		return ""
	}
	if _, err := connect.ExtenderPublicKeyFromSeed(seed); err != nil {
		return ""
	}
	return connect.ExtenderKeySeedHex(seed)
}
