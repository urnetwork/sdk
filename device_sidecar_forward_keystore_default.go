//go:build !js && !sidecar_page

package sdk

// The forwarding key store and directory of a VPN component that hands the device none: the tunnel daemon on Linux and
// the tunnel service on Windows, each a process of its own whose network space keeps its files where only it reads
// them. There a device takes both from its network space, so forwarding runs from the first launch and the app has
// nothing to do. An Apple extension and Android's VPN service have a keychain and a keystore of their own, which hold
// the keys away from the files, so there the app hands its store over (SetForwardKeyStore) and this gives none.
//
//	where   <storagePath>/forwarding, the forwarding role's sealed stores in fwd beside the keys in keys
//	item    one file a name, named by the name's hash, 0600 in a 0700 directory, replaced whole and durably
//	Linux   the value as it is: the file is the daemon's own user's, as its device key is
//	Windows the value sealed by DPAPI under the service's account, with the name as entropy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

const (
	deviceForwardDefaultDirectoryName = "forwarding"
	deviceForwardDefaultKeysName      = "keys"
	// the largest item the store reads back, far past a key's or a token's size
	deviceForwardDefaultItemMaxByteCount = 256 * 1024
)

// settings with a forwarding directory and key store of the network space's own, where this platform's VPN component
// hands neither over; settings themselves otherwise.
func deviceForwardDefaultStorage(settings *DeviceLocalSettings, storagePath string) *DeviceLocalSettings {
	if !deviceForwardSealsFiles || settings.forwardKeyStore != nil || settings.ForwardStateDir != "" || !filepath.IsAbs(storagePath) {
		return settings
	}
	stored := *settings
	stored.ForwardStateDir = filepath.Join(storagePath, deviceForwardDefaultDirectoryName)
	stored.forwardKeyStore = &deviceForwardFileKeyStore{directory: filepath.Join(stored.ForwardStateDir, deviceForwardDefaultKeysName)}
	return &stored
}

type deviceForwardFileKeyStore struct {
	directory string
	stateLock sync.Mutex
}

var _ SidecarForwardKeyStore = (*deviceForwardFileKeyStore)(nil)

func (self *deviceForwardFileKeyStore) path(name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(self.directory, hex.EncodeToString(sum[:]))
}

// See SidecarForwardKeyStore.
func (self *deviceForwardFileKeyStore) PutSecret(name string, valueBase64 string) int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	value, err := base64.StdEncoding.DecodeString(valueBase64)
	if err != nil {
		return SidecarForwardKeyStoreFailed
	}
	sealed, err := sealDeviceForwardFile(value, []byte(name))
	if err != nil {
		return SidecarForwardKeyStoreFailed
	}
	if err := self.write(self.path(name), sealed); err != nil {
		return SidecarForwardKeyStoreFailed
	}
	return SidecarForwardKeyStoreOk
}

// Replaces the file whole: a new one is written, synced and renamed over it, and the rename synced.
func (self *deviceForwardFileKeyStore) write(path string, content []byte) error {
	if err := os.MkdirAll(self.directory, LocalStorageDirectoryPermissions); err != nil {
		return err
	}
	file, err := os.CreateTemp(self.directory, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	// CreateTemp makes it 0600
	if _, err := file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	return syncSdkPostureDirectory(self.directory)
}

// See SidecarForwardKeyStore. A file that is there and does not read or open is Failed, never Absent.
func (self *deviceForwardFileKeyStore) GetSecret(name string) *SidecarForwardSecret {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	info, err := os.Lstat(self.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return &SidecarForwardSecret{Status: SidecarForwardSecretAbsent}
	}
	if err != nil || !info.Mode().IsRegular() || deviceForwardDefaultItemMaxByteCount < info.Size() {
		return &SidecarForwardSecret{Status: SidecarForwardSecretFailed}
	}
	sealed, err := os.ReadFile(self.path(name))
	if err != nil {
		return &SidecarForwardSecret{Status: SidecarForwardSecretFailed}
	}
	value, err := openDeviceForwardFile(sealed, []byte(name))
	if err != nil {
		return &SidecarForwardSecret{Status: SidecarForwardSecretFailed}
	}
	return &SidecarForwardSecret{Status: SidecarForwardSecretPresent, ValueBase64: base64.StdEncoding.EncodeToString(value)}
}

// See SidecarForwardKeyStore.
func (self *deviceForwardFileKeyStore) DeleteSecret(name string) int32 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	err := os.Remove(self.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return SidecarForwardKeyStoreOk
	}
	if err != nil {
		return SidecarForwardKeyStoreFailed
	}
	if err := syncSdkPostureDirectory(self.directory); err != nil {
		return SidecarForwardKeyStoreFailed
	}
	return SidecarForwardKeyStoreOk
}
