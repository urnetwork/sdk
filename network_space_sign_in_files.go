//go:build !sidecar_page

package sdk

// The sign-ins an earlier app left in folders no space of the manager uses (§18.7, D-SDK-11; owner decision 1304): a
// removed space keeps its folder, and the storage folder itself held one before spaces had their own. Programs of the
// same user can read them, and nobody can sign out of them any more, so an app that keeps no readable sign-in ends
// them at its start. A space the manager uses goes by its own values (persistedAuthState).

import (
	"os"
	"path/filepath"

	"github.com/urnetwork/glog"
)

// Takes the network credential out of every auth state under this manager's storage that no space of it uses, best
// effort. A device's client beside one stays, as in a space in use. Nothing while the manager knows no space, as when
// its list was unreadable: each folder may then be one in use.
func (self *NetworkSpaceManager) endUnusedSignIns() {
	if self.storagePath == "" {
		return
	}
	used := map[string]bool{}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for key := range self.networkSpaces {
			used[self.envStoragePathFor(&key)] = true
		}
	}()
	if len(used) == 0 {
		return
	}
	homes := []string{self.storagePath}
	for _, host := range childDirectories(filepath.Join(self.storagePath, "network_spaces")) {
		// a space's folder was the host's before each host had its environments
		homes = append(homes, host)
		homes = append(homes, childDirectories(host)...)
	}
	for _, home := range homes {
		if used[home] || !holdsAuthState(home) {
			continue
		}
		localState := newLocalStateWithAuthSettings(self.ctx, home, newLocalAuthSettings(true, self.localStateSealer))
		if err := localState.endUnusedSignIn(); err != nil {
			glog.Infof("[nsm]an unused sign-in was not removed: %s\n", err)
		}
		localState.Close()
	}
}

// Whether home holds an auth state, of this build's form or the one before it.
func holdsAuthState(home string) bool {
	for _, name := range []string{localAuthStateFileName, legacyByJwtFileName} {
		if _, err := os.Lstat(filepath.Join(home, ".by", name)); err == nil {
			return true
		}
	}
	return false
}

// The folders in directory, without a local state's own, and none when it can't be listed.
func childDirectories(directory string) []string {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	children := []string{}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != ".by" {
			children = append(children, filepath.Join(directory, entry.Name()))
		}
	}
	return children
}

// Removes the network credential of a store that no space uses, whether a client is beside it or not.
func (self *LocalState) endUnusedSignIn() error {
	return self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		if state.ByJwt == "" {
			return false, nil
		}
		self.signInMethodUnknown = false
		state.ByJwt = ""
		return true, nil
	})
}
