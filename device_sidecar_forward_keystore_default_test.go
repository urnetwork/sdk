//go:build !js && (linux || windows) && !android

package sdk

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

// A tunnel daemon or service that hands the device no key store keeps the forwarding keys in its network space's own
// folder: from the first launch, across a restart, readable by its own account alone.
func TestForwardKeyStoreOfAServiceIsItsOwn(t *testing.T) {
	storagePath := t.TempDir()
	given := DefaultDeviceLocalSettings()
	settings := deviceForwardDefaultStorage(given, storagePath)
	if given.forwardKeyStore != nil || given.ForwardStateDir != "" {
		t.Error("the caller's settings changed")
	}
	if settings.forwardKeyStore == nil || !filepath.IsAbs(settings.ForwardStateDir) {
		t.Fatalf("no store or no directory: %q", settings.ForwardStateDir)
	}
	value := base64.StdEncoding.EncodeToString([]byte("a key"))
	name := "urnetwork-sidecar-v1/forward/key"
	if secret := settings.forwardKeyStore.GetSecret(name); secret.Status != SidecarForwardSecretAbsent {
		t.Errorf("a fresh store answers %d", secret.Status)
	}
	if status := settings.forwardKeyStore.PutSecret(name, value); status != SidecarForwardKeyStoreOk {
		t.Fatalf("put answers %d", status)
	}
	again := deviceForwardDefaultStorage(DefaultDeviceLocalSettings(), storagePath).forwardKeyStore
	if secret := again.GetSecret(name); secret.Status != SidecarForwardSecretPresent || secret.ValueBase64 != value {
		t.Errorf("after a restart: %d", secret.Status)
	}
	path := again.(*deviceForwardFileKeyStore).path(name)
	info, err := os.Stat(path)
	if err != nil || os.PathSeparator == '/' && info.Mode().Perm() != 0600 {
		t.Errorf("the file's mode %v, %v", info, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if secret := again.GetSecret(name); secret.Status != SidecarForwardSecretFailed {
		t.Errorf("an item that does not read answers %d", secret.Status)
	}
	if status := again.DeleteSecret(name); status != SidecarForwardKeyStoreOk || again.GetSecret(name).Status != SidecarForwardSecretAbsent {
		t.Errorf("delete answers %d", status)
	}

	// what an app hands over is taken as it is, and a space with no folder of its own gives none
	own := DefaultDeviceLocalSettings()
	own.SetForwardKeyStore(again)
	if deviceForwardDefaultStorage(own, storagePath) != own || deviceForwardDefaultStorage(given, "") != given {
		t.Error("the default took the place of the app's store, or stands on no folder")
	}
}

// A device whose forwarding directory another still holds, or that does not open, waits with no bridge where no
// forwarding was ever set up, and in pending where it was.
func TestForwardDirectoryUsed(t *testing.T) {
	state := t.TempDir()
	request, err := newDeviceForwardDirectoryRequest(state)
	if err != nil {
		t.Fatal(err)
	}
	if request.used() {
		t.Error("an empty state directory counts as set up")
	}
	directory := filepath.Join(state, deviceForwardDirectoryName)
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if request.used() {
		t.Error("a directory with nothing in it counts as set up")
	}
	if err := os.WriteFile(filepath.Join(directory, "networks"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !request.used() {
		t.Error("a directory with a role in it counts as never set up")
	}
}
