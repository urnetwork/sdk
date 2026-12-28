package sdk

// The sign-ins left in folders that no space uses (network_space_sign_in_files.go).

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSignInsOfUnusedFoldersEnd(t *testing.T) {
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	write := func(home string, client bool) {
		t.Helper()
		localState := newTestSealedLocalState(t, home, nil, false)
		if err := localState.SetByJwt(networkJwt); err != nil {
			t.Fatal(err)
		}
		if client {
			if err := localState.SetByClientJwt(clientJwt); err != nil {
				t.Fatal(err)
			}
		}
	}
	legacy := func(home string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(home, ".by"), LocalStorageDirectoryPermissions); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".by", legacyByJwtFileName), []byte(networkJwt), LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
	}
	values := func(sessionOnly bool) *NetworkSpaceValues {
		return &NetworkSpaceValues{ApiUrl: "http://127.0.0.1:1", PlatformUrl: "ws://127.0.0.1:1", SessionOnlyNetworkCredential: sessionOnly}
	}

	storagePath := t.TempDir()
	key := NewNetworkSpaceKey("in-use.test", "main")
	manager := NewNetworkSpaceManager(storagePath)
	manager.UpdateNetworkSpaceValues(key, values(false))
	inUse := manager.envStoragePathFor(key)
	removed := filepath.Join(storagePath, "network_spaces", "removed.test", "main")
	unfinished := filepath.Join(storagePath, "network_spaces", "unfinished.test", "main")
	beforeHosts := filepath.Join(storagePath, "network_spaces", "old")
	write(inUse, true)
	write(removed, true)
	write(unfinished, false)
	legacy(beforeHosts)
	legacy(storagePath)

	// an app that keeps today's rule changes nothing
	manager.Close()
	manager = NewNetworkSpaceManager(storagePath)
	manager.UpdateNetworkSpaceValues(key, values(false))
	requireSecret := func(path string, held bool) {
		t.Helper()
		data, err := os.ReadFile(path)
		if held && err != nil {
			t.Fatal(err)
		}
		if held != (len(data) != 0 && bytes.Contains(data, []byte(networkJwt))) {
			t.Errorf("%s holds the sign-in: %t, want %t", path, !held, held)
		}
	}
	file := func(home string, name string) string { return filepath.Join(home, ".by", name) }
	requireSecret(file(removed, localAuthStateFileName), true)
	requireSecret(file(storagePath, legacyByJwtFileName), true)

	// one that turns the rule on ends every unused one, and keeps a device's client
	manager.UpdateNetworkSpaceValues(key, values(true))
	for _, home := range []string{removed, unfinished, beforeHosts, storagePath} {
		requireSecret(file(home, localAuthStateFileName), false)
		requireSecret(file(home, legacyByJwtFileName), false)
	}
	kept := newTestSealedLocalState(t, removed, nil, false)
	if kept.GetByJwt() != "" || kept.GetByClientJwt() != clientJwt {
		t.Error("an unused folder's device lost its client")
	}
	// the space in use goes by its own rule: its sign-in waits for the server's word (settleStoredSignIn)
	requireSecret(file(inUse, localAuthStateFileName), true)
	manager.Close()
}

// A manager whose list can't be read knows no folder's use, and ends nothing.
func TestSignInsStayWhileNoSpaceIsKnown(t *testing.T) {
	storagePath := t.TempDir()
	home := filepath.Join(storagePath, "network_spaces", "some.test", "main")
	networkJwt := credentialTestNetworkJwt(t, credentialTestNetworkId)
	if err := newTestSealedLocalState(t, home, nil, false).SetByJwt(networkJwt); err != nil {
		t.Fatal(err)
	}
	manager := NewNetworkSpaceManager(storagePath)
	defer manager.Close()
	manager.endUnusedSignIns()
	if got := newTestSealedLocalState(t, home, nil, false).GetByJwt(); got != networkJwt {
		t.Error("a sign-in ended while no space was known")
	}
}
