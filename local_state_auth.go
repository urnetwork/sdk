//go:build !sidecar_page

package sdk

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/urnetwork/connect"
)

const (
	localAuthStateVersion   = 1
	localAuthStateFileName  = ".auth_state"
	localAuthStateMaxBytes  = 1024 * 1024
	legacyByJwtFileName     = ".by_jwt"
	legacyClientJwtFileName = ".by_client_jwt"
	legacyInstanceFileName  = ".instance_id"
)

// persistedLocalAuthState is the one authoritative transaction for the three
// values that define a restartable authenticated device. Generation is local
// monotonic metadata: readers do not infer freshness from file mtimes, and a
// future cross-process store can compare records without changing this shape.
type persistedLocalAuthState struct {
	Version    int    `json:"version"`
	Generation uint64 `json:"generation"`
	// ByJwt is the admin/login credential; ByClientJwt is the separately
	// derived provider client credential. Client refresh must never merge them.
	// Under SessionOnlyNetworkCredential ByJwt is kept only until a device
	// client exists (local_state_seal.go); the key stays either way.
	ByJwt       string `json:"by_jwt"`
	ByClientJwt string `json:"by_client_jwt"`
	InstanceId  string `json:"instance_id"`
	// The account's sign-in the server rejected while this device stayed
	// signed in on its client (REVOKE-FINAL §10, AccountSignInRequired), with
	// its trusted cause (an AuthLogoutCause or ""), until the next
	// sign-in or sign-out. After a restart the device starts on its client
	// (LocalAuthStateSnapshot.GetAccountSignInRequired), the Sessions screen
	// needs a sign-in, and the apps show the account sign-in notice again
	// unless it was dismissed (AccountSignInNoticeDismissed,
	// Api.DismissAccountSignInNotice). Plain values, so states still compare
	// with ==. An sdk before the fields reads the file without them.
	AccountSignInRequired        bool   `json:"account_sign_in_required,omitempty"`
	AccountSignInRequiredCause   string `json:"account_sign_in_required_cause,omitempty"`
	AccountSignInNoticeDismissed bool   `json:"account_sign_in_notice_dismissed,omitempty"`
}

// Sets, or with required false ends, the account's sign-in requirement; its
// notice is to be shown anew.
func (state *persistedLocalAuthState) setAccountSignInRequired(required bool, cause string) {
	state.AccountSignInRequired = required
	state.AccountSignInRequiredCause = ""
	state.AccountSignInNoticeDismissed = false
	if required {
		state.AccountSignInRequiredCause = cause
	}
}

// Whether the state is a device signed in on its client while its account's
// sign-in is required: a client credential, and no account credential, because
// the server rejected it (AccountSignInRequired) or because a client token was
// stored over it (accountSignInOverwritten).
func (state persistedLocalAuthState) accountSignInRequired() bool {
	if state.ByClientJwt == "" {
		return false
	}
	return state.AccountSignInRequired && state.ByJwt == "" || state.accountSignInOverwritten()
}

// Whether a client token is stored in the account credential's place. An sdk
// before replaceRefreshedByJwt stored each refreshed client token as by_jwt
// too, over the account's sign-in token. That token cannot be recovered from a
// client token, and an API never takes a client token for the account's
// (keepNetworkByJwtForDeviceWithLock), so only a sign-in brings it back. A
// network extension's own LocalState has always stored its client token there:
// it reads the same, and nothing in an extension shows the notice.
func (state persistedLocalAuthState) accountSignInOverwritten() bool {
	return credentialNamesClient(state.ByJwt)
}

// Whether two states are the same sign-in: equal but for the dismissal of the
// account sign-in notice, which changes no credential and no generation
// (LocalState.dismissAccountSignInNotice). A device start, or a reset, that
// read one is not superseded by a dismissal.
func sameAuthState(a persistedLocalAuthState, b persistedLocalAuthState) bool {
	a.AccountSignInNoticeDismissed = false
	b.AccountSignInNoticeDismissed = false
	return a == b
}

func emptyPersistedLocalAuthState() persistedLocalAuthState {
	return persistedLocalAuthState{Version: localAuthStateVersion}
}

func (state persistedLocalAuthState) validate() error {
	if state.Version != localAuthStateVersion {
		return fmt.Errorf("unsupported auth state version %d", state.Version)
	}
	if state.InstanceId != "" {
		if _, err := ParseId(state.InstanceId); err != nil {
			return fmt.Errorf("invalid auth state instance_id: %w", err)
		}
	}
	return nil
}

func (self *LocalState) authStatePath() string {
	return filepath.Join(self.localStorageDir, localAuthStateFileName)
}

func (self *LocalState) loadAuthState() (persistedLocalAuthState, error) {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.loadAuthStateLocked()
}

// A digest of the effective credential from the existing loader or atomic writer.
type localNetworkCredentialObservation struct {
	digest   [sha256.Size]byte
	revision uint64
	known    bool
}

// The in-process store ownership and credential observed for a scoped API call.
type localNetworkCredentialStamp struct {
	observation localNetworkCredentialObservation
	device      uint64
	signIn      uint64
	signedOut   bool
}

// Keeps a monotone observation across credential replacement and failed loads.
// The caller holds authStateLock.
func (self *LocalState) observeNetworkCredentialWithLock(byJwt string, known bool) {
	observed := &self.networkCredentialObservation
	var digest [sha256.Size]byte
	if known {
		digest = sha256.Sum256([]byte(byJwt))
	}
	if observed.known != known || observed.digest != digest {
		observed.revision++
		observed.digest = digest
		observed.known = known
	}
}

// Samples the credential observation and both store epochs under authStateLock.
func (self *LocalState) networkCredentialStampWithLock() localNetworkCredentialStamp {
	return localNetworkCredentialStamp{
		observation: self.networkCredentialObservation,
		device:      self.deviceAuthGeneration,
		signIn:      self.signInGeneration,
		signedOut:   self.signedOut,
	}
}

// Checks the store's lifetime and exact captured state under authStateLock.
func (self *LocalState) networkCredentialStampCurrentWithLock(stamp localNetworkCredentialStamp) bool {
	return self.ctx != nil && self.ctx.Err() == nil && self.networkCredentialStampWithLock() == stamp
}

// Updates the observation after the established durable loader returns.
func (self *LocalState) loadAuthStateLocked() (persistedLocalAuthState, error) {
	state, err := self.readAuthStateLocked()
	self.observeNetworkCredentialWithLock(self.persistedAuthState(state).ByJwt, err == nil)
	return state, err
}

// The durable loader prefers the atomic envelope. Legacy files are consulted
// only when the envelope is genuinely absent; a corrupt/unknown envelope must
// never fall back to older credentials that may describe a different device,
// and neither may a sealed one this local state cannot open
// (local_state_seal.go). An envelope that this local state's credential rules
// would keep otherwise, one holding a network credential beside a device
// client under SessionOnlyNetworkCredential or a plaintext one with a sealer
// installed, is rewritten as they keep it, best effort, and what this returns
// is what the file holds. Caller holds authStateLock.
func (self *LocalState) readAuthStateLocked() (persistedLocalAuthState, error) {
	path := self.authStatePath()
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > localAuthStateMaxBytes {
			return persistedLocalAuthState{}, errors.New("auth state is not a bounded regular file")
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return persistedLocalAuthState{}, readErr
		}
		sealed := isSealedLocalAuthState(data)
		if sealed {
			// a locked or failed sealer, or none, leaves the file as it is
			data, readErr = self.unsealAuthStateLocked(data)
			if errors.Is(readErr, errLocalAuthStateSealKeyAbsent) {
				// the key never leaves its device, and this file came without it, as
				// in a move to a new computer: nobody is signed in here. The file
				// stays until the next sign-in replaces it
				return emptyPersistedLocalAuthState(), nil
			}
			if readErr != nil {
				return persistedLocalAuthState{}, readErr
			}
		}
		var state persistedLocalAuthState
		if decodeErr := json.Unmarshal(data, &state); decodeErr != nil {
			return persistedLocalAuthState{}, fmt.Errorf("decode auth state: %w", decodeErr)
		}
		if validateErr := state.validate(); validateErr != nil {
			return persistedLocalAuthState{}, validateErr
		}
		// Older builds used 0700 for every local-state file. Tighten an existing
		// envelope opportunistically; failure is reported because this file holds
		// bearer credentials.
		if chmodErr := os.Chmod(path, LocalStorageFilePermissions); chmodErr != nil {
			return persistedLocalAuthState{}, chmodErr
		}
		self.cleanupAuthStateTempsLocked()
		// The credential rules' migration. It is not a sign-in or a sign-out:
		// the fence stays as it is (local_state_sign_in.go). A failed rewrite,
		// such as a locked sealer's, keeps the file, and the next read tries
		// again.
		persisted := self.persistedAuthState(state)
		if persisted != state {
			persisted.Generation += 1
		}
		if persisted != state || (self.authSettings.sealer != nil && !sealed) {
			if writeErr := self.writeAuthStateFileLocked(persisted); writeErr == nil {
				return persisted, nil
			}
		}
		return state, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return persistedLocalAuthState{}, err
	}

	legacy, found, legacyErr := self.loadLegacyAuthStateLocked()
	if legacyErr != nil {
		return persistedLocalAuthState{}, legacyErr
	}
	if !found {
		return emptyPersistedLocalAuthState(), nil
	}

	// A temporarily read-only filesystem must not turn a valid legacy login
	// into a logout. Return the coherent legacy snapshot and retry migration on
	// the next mutation/read; once the envelope commits, legacy files are erased
	// and what it holds, under the credential rules, is the state.
	if writeErr := self.writeAuthStateLocked(legacy); writeErr != nil {
		return legacy, nil
	}
	return self.persistedAuthState(legacy), nil
}

// loadLegacyAuthStateLocked snapshots the three files written by pre-envelope
// SDKs. It intentionally mirrors their tolerant read behavior: an invalid
// instance is treated as missing while usable JWTs remain available so the app
// can repair or log out the partial installation.
func (self *LocalState) loadLegacyAuthStateLocked() (persistedLocalAuthState, bool, error) {
	state := emptyPersistedLocalAuthState()
	state.Generation = 1
	found := false

	readLegacy := func(name string) ([]byte, error) {
		path := filepath.Join(self.localStorageDir, name)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		found = true
		return data, nil
	}

	byJwt, err := readLegacy(legacyByJwtFileName)
	if err != nil {
		return persistedLocalAuthState{}, false, err
	}
	state.ByJwt = string(byJwt)
	clientJwt, err := readLegacy(legacyClientJwtFileName)
	if err != nil {
		return persistedLocalAuthState{}, false, err
	}
	state.ByClientJwt = string(clientJwt)
	instanceBytes, err := readLegacy(legacyInstanceFileName)
	if err != nil {
		return persistedLocalAuthState{}, false, err
	}
	if len(instanceBytes) != 0 {
		if instanceId, parseErr := connect.IdFromBytes(instanceBytes); parseErr == nil {
			state.InstanceId = newId(instanceId).String()
		}
	}
	return state, found, nil
}

func (self *LocalState) updateAuthState(
	mutate func(state *persistedLocalAuthState) (bool, error),
	commitOwnership ...func(),
) error {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.updateAuthStateWithLock(mutate, commitOwnership...)
}

// Caller holds authStateLock through any paired API publication as well as
// this durable update. No observer callbacks run in the transaction.
func (self *LocalState) updateAuthStateWithLock(
	mutate func(state *persistedLocalAuthState) (bool, error),
	commitOwnership ...func(),
) error {
	state, err := self.loadAuthStateLocked()
	if err != nil {
		return err
	}
	storedCredential := state.ByJwt != "" || state.ByClientJwt != ""
	changed, err := mutate(&state)
	if err != nil {
		return err
	}
	if changed {
		state.Version = localAuthStateVersion
		state.Generation += 1
		if err := self.writeAuthStateLocked(state); err != nil {
			return err
		}
		if storedCredential && state.ByJwt == "" && state.ByClientJwt == "" {
			// The last stored credential is gone without a logout (a failed
			// sign-in's rollback, a rejected network credential): nothing is
			// signed in, so the sign-in fence closes (local_state_sign_in.go).
			self.signOutWithLock()
		}
	} else {
		// An unchanged credential is still a confirmed sign-in, as after a
		// sign-out that could not remove it.
		self.signInStoredWithLock(state)
	}
	if changed || 0 < len(commitOwnership) {
		self.deviceAuthGeneration += 1
	}
	// In-memory ownership is committed only after durable state succeeds.
	// These closures mutate this LocalState only; they must not call out.
	for _, commit := range commitOwnership {
		commit()
	}
	return nil
}

// writeAuthStateLocked commits state as the credential rules keep it
// (persistedAuthState): with the network credential kept for the session
// only, never a by_jwt beside a device client, whatever the caller's state
// holds. A stored credential signs the space in. Caller holds authStateLock.
func (self *LocalState) writeAuthStateLocked(state persistedLocalAuthState) error {
	state = self.persistedAuthState(state)
	if err := self.writeAuthStateFileLocked(state); err != nil {
		return err
	}
	// A stored credential signs the space in again (local_state_sign_in.go).
	self.signInStoredWithLock(state)
	return nil
}

// writeAuthStateFileLocked performs the complete durable transaction: seal
// the envelope when a sealer is installed, which fails before anything is
// written while it is locked, create in the destination directory, restrict
// permissions before writing secrets, fsync the bytes, atomically replace the
// authoritative name, then fsync the directory where supported. It writes
// state as given. Caller holds authStateLock.
func (self *LocalState) writeAuthStateFileLocked(state persistedLocalAuthState) (returnErr error) {
	if err := state.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if self.authSettings.sealer != nil {
		if data, err = self.sealAuthStateLocked(data); err != nil {
			return err
		}
	}
	if len(data) == 0 || localAuthStateMaxBytes < len(data) {
		return errors.New("auth state exceeds size limit")
	}

	temp, err := os.CreateTemp(self.localStorageDir, localAuthStateFileName+".tmp-")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() {
		_ = temp.Close()
		if returnErr != nil {
			_ = os.Remove(tempPath)
		}
	}()
	if err = temp.Chmod(LocalStorageFilePermissions); err != nil {
		return err
	}
	if _, err = temp.Write(data); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tempPath, self.authStatePath()); err != nil {
		return err
	}

	// Windows' directory handles do not support File.Sync. MoveFileEx with
	// REPLACE_EXISTING is still the atomic replacement primitive there. On Unix
	// and Apple platforms, make a best-effort directory sync. The rename has
	// already committed at this point, so reporting a later directory-sync error
	// would tell the caller the transaction failed even though every subsequent
	// reader observes the new generation.
	if runtime.GOOS != "windows" {
		dir, openErr := os.Open(self.localStorageDir)
		if openErr == nil {
			_ = dir.Sync()
			_ = dir.Close()
		}
	}

	self.removeLegacyAuthStateLocked()
	self.cleanupAuthStateTempsLocked()
	self.observeNetworkCredentialWithLock(self.persistedAuthState(state).ByJwt, true)
	return nil
}

func (self *LocalState) removeLegacyAuthStateLocked() {
	for _, name := range []string{
		legacyByJwtFileName,
		legacyClientJwtFileName,
		legacyInstanceFileName,
	} {
		_ = os.Remove(filepath.Join(self.localStorageDir, name))
	}
}

func (self *LocalState) cleanupAuthStateTempsLocked() {
	matches, _ := filepath.Glob(filepath.Join(self.localStorageDir, localAuthStateFileName+".tmp-*"))
	staleBefore := time.Now().Add(-time.Hour)
	for _, match := range matches {
		info, err := os.Lstat(match)
		if err == nil && info.Mode().IsRegular() && info.ModTime().Before(staleBefore) {
			_ = os.Remove(match)
		}
	}
}
