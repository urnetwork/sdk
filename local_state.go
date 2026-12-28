//go:build !sidecar_page

package sdk

import (
	"bytes"
	"context"
	"fmt"
	"time"

	// "io"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/urnetwork/connect"
)

const AsyncQueueSize = 32

const LocalStorageDirectoryPermissions = 0700
const LocalStorageFilePermissions = 0600

// Writes data to the local state file at path, unless the file already holds
// exactly data.
//
// The apps mirror the device's settings into their own local state on every
// read and report: each listener report (provide mode, the rating and
// referral flags, the default location, ...), each re-read of a connected
// device's dns settings, each split rule report. Most of these carry the value
// the file already holds, and each rewrite is a disk write for nothing. iOS
// 2026.11.28 wrote 1.1 GB in 24 hours on three iPhones in the app's Go code
// (Apple's DISK_WRITES diagnostics: open, write, close and rename).
func writeLocalStateFile(path string, data []byte) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
		return nil
	}
	return os.WriteFile(path, data, LocalStorageFilePermissions)
}

type ByJwt struct {
	UserId      *Id
	NetworkName string
	NetworkId   *Id
	GuestMode   bool
	Pro         bool
	// The person's membership of a team network, the credential's member_id (DESIGN.md §7.5, TEAM-M6-02): new per
	// join, and nil in a personal network, whose one person is its owner. With it A3's card names the team by
	// NetworkName; the credential carries no role, which Sidecar.Team() reads.
	MemberId *Id
	// The sign-in came through the team's own IdP (§7.6).
	TeamSso bool
}

type LocalState struct {
	ctx    context.Context
	cancel context.CancelFunc

	localStorageDir string
	// What .auth_state keeps and whether it is sealed (local_state_seal.go).
	// Set at construction.
	authSettings  localAuthSettings
	authStateLock sync.Mutex
	// the device-less split rule store (split_rule_store.go), made on first use
	splitRuleStoreLock sync.Mutex
	splitRuleStore     *localStateSplitRuleStore
	// Serializes this process's reads and writes of `.extender_network_keys`
	// (local_state_extender.go), whose write replaces the whole document.
	extenderNetworkKeysLock sync.Mutex
	// In-process publication ownership, guarded by authStateLock. Different
	// LocalState objects still require their external manager to join teardown.
	deviceAuthOwner *deviceAuthPublicationGate
	// Pin publication is independent of JWT ownership: anonymous devices also
	// replace stores, and must never commit a stale snapshot over durable pins.
	// Guarded by authStateLock; the private directory has one LocalState owner.
	peerPinStoreOwner               *boundedPeerClientKeyPinStore
	peerPinStoreGeneration          uint64
	peerPinStorePublishedGeneration uint64
	// Changes on committed auth mutations, including explicit equality no-ops.
	// Unlike durable Generation, logout must not reset this in-process epoch.
	deviceAuthGeneration uint64
	// The effective persisted network credential observed under authStateLock.
	networkCredentialObservation localNetworkCredentialObservation

	// How many of those changes were renewals of the network credential
	// (replaceNetworkByJwt). A renewal continues the sign-in, so a device start
	// that read the sign-in before it goes on (deviceAuthStartup).
	networkRenewalCount uint64
	// The sign-in fence (local_state_sign_in.go), guarded by authStateLock.
	// Every sign-out advances the generation and sets signedOut; a stored
	// credential clears it. Credential renewal changes neither.
	signInGeneration uint64
	signedOut        bool
	// The stored sign-in is from an earlier run and nothing has said yet that its
	// account has a sign-in method, so a session-only store keeps it
	// (persistedAuthState, endStoredNetworkCredential). Guarded by authStateLock.
	signInMethodUnknown bool
	// One read at a time asks for it (Api.settleStoredSignIn).
	storedSignInSettling atomic.Bool
	// The two as one number, for a reader that must not wait for the lock, which
	// is held across file writes (setSignInMarkWithLock).
	signInMark atomic.Uint64
	// Tests hold a non-mutating preparation before final API publication.
	// Installed before constructors start; invoked without either auth lock.
	testingAfterDeviceAuthPrepare func(*deviceAuthPublicationGate)
	// Told the account's always use extenders setting, as saved now, each time
	// a write in this process may have changed it -- its setter, a sign-out --
	// with no lock held (device_local_extender_always.go). The space's strategy
	// and a device running in this process follow it. Never nil once built.
	alwaysUseExtendersListeners *connect.CallbackList[func(bool)]
	// Told of each change of the appearance made in this process
	// (local_state_appearance.go), with no lock held. Never nil once built.
	appearanceListeners *connect.CallbackList[AppearanceChangeListener]
	// Told of each change of the advanced provider settings or their summary
	// made in this process, and of a sign-out (advanced_provider_settings.go),
	// with no lock held. Never nil once built.
	advancedProviderSettingsListeners *connect.CallbackList[AdvancedProviderSettingsChangeListener]
	// Told when another profile was saved (savePerformanceProfile), with no lock
	// held. Never nil once built.
	performanceProfileListeners *connect.CallbackList[func()]
	// Test-only storage barriers, installed before concurrent work. They run
	// under authStateLock; production never installs callbacks here.
	testingAfterAuthSnapshotRead  func()
	testingAfterPairedReset       func()
	testingAfterPairedResetRemove func(string)
	// Runs after a complete location record is staged, before its atomic
	// commit. Used to terminate a child process at the real crash boundary.
	testingBeforeLocationCommit func(string) error
	// The same atomic boundary for the closed non-location preference catalog.
	testingBeforePreferenceCommit func(string) error
	// between the build and the save of SaveConnectOptionsPerformanceProfile
	testingAfterConnectOptionsBuild func()

	// providerPriorsRetention is stamped into every saved provider-priors
	// envelope (see persistedProviderPriors.Retention) and defaults to
	// providerPriorsStaleAfter; 0 means unlimited. Unexported field, not a
	// gomobile boundary -- there is no exported setter for it in this task.
	providerPriorsRetention time.Duration

	// Whether this platform's apps saved the old auto default without a
	// choice, so an unversioned auto reads as never
	// (provideControlModeAutoCarriedOnPlatform). Immutable after construction;
	// a test sets the platform it pins before any use.
	provideControlModeAutoCarried bool

	// The provider extender setting, read from `.provide_extender` once and
	// cached after (EXTENDER.md N4), and whether the space stores one at all.
	// Guarded by provideExtenderLock, which also serializes the file writes so
	// the file and the cache end on one value.
	provideExtenderLock   sync.Mutex
	provideExtenderLoaded bool
	provideExtenderStored bool
	provideExtender       bool

	// The provider extender's router port mapping setting, read from
	// `.provide_extender_port_mapping` once and cached after (connect
	// EXTENDER.md S10), and whether the space stores one at all. Guarded by
	// provideExtenderPortMappingLock as the setting above is.
	provideExtenderPortMappingLock   sync.Mutex
	provideExtenderPortMappingLoaded bool
	provideExtenderPortMappingStored bool
	provideExtenderPortMapping       bool

	// The lag.dev measurements setting, read from `.measurements_enabled` once
	// and cached after (lag.dev/PLAN.md C4), and whether the space stores one
	// at all. Guarded by measurementsEnabledLock as the setting above is.
	measurementsEnabledLock   sync.Mutex
	measurementsEnabledLoaded bool
	measurementsEnabledStored bool
	measurementsEnabled       bool
	// whose purchases are kept no more, since their network was deleted; guarded by
	// authStateLock (local_state_kept_purchases.go)
	keptPurchasesEnded []keptPurchaseOwner
}

// One immutable read generation of the persisted
// authentication envelope. Empty distinguishes genuinely absent auth from an
// incomplete envelope; GetAuthStateSnapshot reports read and decode failures.
type LocalAuthStateSnapshot struct {
	instanceId      *Id
	empty           bool
	localState      *LocalState
	state           persistedLocalAuthState
	localGeneration uint64
	localOwner      *deviceAuthPublicationGate
	networkSpace    *NetworkSpace
	api             *Api
	apiState        localAuthApiSnapshot
	resetEligible   bool
}

// Returns a copy of the stable instance, when present. Id exposes mutable
// bytes and a writable string to mobile callers; neither may alter a snapshot.
func (self *LocalAuthStateSnapshot) GetInstanceId() *Id {
	if self.instanceId == nil {
		return nil
	}
	return newId(self.instanceId.id)
}

// Reports whether every auth field was absent in this generation.
func (self *LocalAuthStateSnapshot) GetEmpty() bool {
	return self.empty
}

// Seeds only the client credential and stable instance in one generation.
// ByJwt is the separately stored admin credential and is never synthesized
// from a client token. Explicit startup may seed empty state; refresh may not.
func (self *LocalState) setByClientJwtForInstance(byJwt string, instanceId *Id) error {
	return self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		if instanceId == nil {
			return false, errors.New("cannot persist JWT without a device instance")
		}
		instanceIdString := instanceId.String()
		if state.ByClientJwt == byJwt &&
			state.InstanceId == instanceIdString {
			return false, nil
		}
		state.ByClientJwt = byJwt
		state.InstanceId = instanceIdString
		return true, nil
	}, func() { self.deviceAuthOwner = nil })
}

// Compares against the live device's client credential, never the separate
// admin credential. Missing client auth means logout; a different client or
// nonempty instance belongs to a newer owner. A missing paired instance is
// repairable only while the expected client credential remains present.
func (self *LocalState) replaceRefreshedByJwt(
	previousByJwt string,
	byJwt string,
	instanceId *Id,
) (bool, error) {
	return self.replaceOwnedClientJwt(previousByJwt, byJwt, instanceId, nil)
}

// The device owner is checked in the same critical section as the durable
// compare-and-swap, including replacement with identical client-token bytes.
func (self *LocalState) replaceOwnedClientJwt(
	previousByJwt string,
	byJwt string,
	instanceId *Id,
	owner *deviceAuthPublicationGate,
) (bool, error) {
	if previousByJwt == "" || byJwt == "" || instanceId == nil {
		return false, nil
	}
	accepted := false
	err := self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		if owner != nil && self.deviceAuthOwner != owner {
			return false, nil
		}
		instanceIdString := instanceId.String()
		if state.ByClientJwt == byJwt &&
			state.InstanceId == instanceIdString {
			accepted = true
			return false, nil
		}
		if state.ByClientJwt != previousByJwt ||
			(state.InstanceId != "" && state.InstanceId != instanceIdString) {
			return false, nil
		}
		state.ByClientJwt = byJwt
		state.InstanceId = instanceIdString
		accepted = true
		return true, nil
	})
	return accepted, err
}

// Atomically seeds a client credential for an already-established instance.
// Unlike SetByJwt, this does not install an admin/login credential. It preserves
// that separate credential and writes only the client JWT and supplied instance.
//
// Callers creating a new device identity must continue to use SetByJwt followed
// by SetByClientJwt so the SDK owns generation of that new instance.
func (self *LocalState) SetByClientJwtForInstance(byJwt string, instanceId *Id) error {
	if byJwt == "" {
		return errors.New("cannot persist an empty JWT for an existing instance")
	}
	return self.setByClientJwtForInstance(byJwt, instanceId)
}

func newLocalState(ctx context.Context, localStorageHome string) *LocalState {
	return newLocalStateWithAuthSettings(ctx, localStorageHome, localAuthSettings{})
}

// A local state whose .auth_state follows authSettings (local_state_seal.go)
// from its first read, which migrates the file.
func newLocalStateWithAuthSettings(ctx context.Context, localStorageHome string, authSettings localAuthSettings) *LocalState {
	// FIXME local storage dir is always a sub dir of the passed dir
	// localStorageHome/.by
	localStorageDir := filepath.Join(localStorageHome, ".by")
	err := os.MkdirAll(localStorageDir, LocalStorageDirectoryPermissions)
	if err != nil {
		panic(err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)

	localState := &LocalState{
		ctx:                     cancelCtx,
		cancel:                  cancel,
		localStorageDir:         localStorageDir,
		authSettings:            authSettings,
		signInMethodUnknown:     authSettings.sessionOnlyNetworkCredential,
		providerPriorsRetention: providerPriorsStaleAfter,

		provideControlModeAutoCarried: provideControlModeAutoCarriedOnPlatform(runtime.GOOS),

		alwaysUseExtendersListeners:       connect.NewCallbackList[func(bool)](),
		appearanceListeners:               connect.NewCallbackList[AppearanceChangeListener](),
		advancedProviderSettingsListeners: connect.NewCallbackList[AdvancedProviderSettingsChangeListener](),
		performanceProfileListeners:       connect.NewCallbackList[func()](),
	}
	// Best-effort eager migration. Reads remain compatible with legacy state if
	// the first write cannot complete (for example, a temporarily read-only
	// filesystem), and the next authenticated mutation retries the migration.
	localState.authStateLock.Lock()
	_, _ = localState.loadAuthStateLocked()
	localState.authStateLock.Unlock()
	return localState
}

// Reads the separately stored admin/login credential, never a provider fallback.
func (self *LocalState) GetByJwt() string {
	state, err := self.loadAuthState()
	if err != nil {
		return ""
	}
	return state.ByJwt
}

// Reads the atomic auth envelope once and preserves any
// error for callers making destructive lifecycle decisions.
func (self *LocalState) GetAuthStateSnapshot() (*LocalAuthStateSnapshot, error) {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.authStateSnapshotWithLock()
}

func (self *LocalState) ParseByJwt() (*ByJwt, error) {
	return parseLocalByJwt(self.GetByJwt())
}

// Installs the admin/login credential and clears paired client auth when the
// admin changes. Even an equality no-op retires the former device owner. A
// sign-in or a sign-out ends the account's sign-in requirement and its notice.
func (self *LocalState) SetByJwt(byJwt string) error {
	return self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		if state.ByJwt == byJwt {
			return false, nil
		}
		if byJwt != "" {
			// a sign-in of now went through a sign-in method
			self.signInMethodUnknown = false
		}
		state.ByJwt = byJwt
		state.ByClientJwt = ""
		state.InstanceId = ""
		state.setAccountSignInRequired(false, "")
		return true, nil
	}, func() { self.deviceAuthOwner = nil })
}

// Records that the user dismissed the account sign-in notice, so that it does
// not show again after a restart. The account's sign-in is still required.
// Not a change of sign-in: the credentials and both generations stay, so a
// device start or a reset that read the state before is not superseded
// (sameAuthState).
func (self *LocalState) dismissAccountSignInNotice() error {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	state, err := self.loadAuthStateLocked()
	if err != nil {
		return err
	}
	required := state.AccountSignInRequired || state.accountSignInOverwritten()
	if !required || state.AccountSignInNoticeDismissed {
		return nil
	}
	state.AccountSignInNoticeDismissed = true
	return self.writeAuthStateLocked(state)
}

// Replaces the stored admin/login credential with its renewal, the
// compare-and-swap of a network token renewal (api_network_credential_renewal.go).
// A renewal continues the same sign-in, so unlike SetByJwt it keeps the paired
// client credential, the instance and the device owner. It applies only while
// the store still holds previousByJwt: a sign-out, a new sign-in, or another
// API's renewal of the same token wins, and storedByJwt reports what the store
// holds instead.
func (self *LocalState) replaceNetworkByJwt(previousByJwt string, byJwt string) (storedByJwt string, accepted bool, returnErr error) {
	if previousByJwt == "" || byJwt == "" {
		return "", false, nil
	}
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	replaced := false
	returnErr = self.updateAuthStateWithLock(func(state *persistedLocalAuthState) (bool, error) {
		storedByJwt = state.ByJwt
		if state.ByJwt == byJwt {
			accepted = true
			return false, nil
		}
		if state.ByJwt != previousByJwt {
			return false, nil
		}
		state.ByJwt = byJwt
		storedByJwt = byJwt
		accepted = true
		replaced = true
		return true, nil
	})
	if returnErr == nil && replaced {
		self.networkRenewalCount += 1
	}
	return
}

// Reads the derived provider client credential without falling back to admin.
func (self *LocalState) GetByClientJwt() string {
	state, err := self.loadAuthState()
	if err != nil {
		return ""
	}
	return state.ByClientJwt
}

// Completes client login, generating a new instance when the client changes or
// its paired instance is absent. Admin auth stays separate; equality still
// retires old device callbacks because this is an explicit login operation.
func (self *LocalState) SetByClientJwt(byClientJwt string) error {
	return self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		// Equality is a no-op only when the paired instance is coherent too. An
		// interrupted/legacy installation can retain the client JWT while losing
		// its instance; treating that as unchanged recreates the reconnect bug on
		// every launch instead of repairing it once.
		if state.ByClientJwt == byClientJwt &&
			((byClientJwt == "" && state.InstanceId == "") ||
				(byClientJwt != "" && state.InstanceId != "")) {
			return false, nil
		}
		state.ByClientJwt = byClientJwt
		if byClientJwt == "" {
			state.InstanceId = ""
		} else {
			state.InstanceId = newId(connect.NewId()).String()
		}
		return true, nil
	}, func() { self.deviceAuthOwner = nil })
}

func (self *LocalState) GetInstanceId() *Id {
	state, err := self.loadAuthState()
	if err != nil || state.InstanceId == "" {
		return nil
	}
	instanceId, err := ParseId(state.InstanceId)
	if err != nil {
		return nil
	}
	return instanceId
}

func (self *LocalState) SetInstanceId(instanceId *Id) error {
	instanceChanged := false
	return self.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
		instanceIdString := ""
		if instanceId != nil {
			instanceIdString = instanceId.String()
		}
		if state.InstanceId == instanceIdString {
			return false, nil
		}
		instanceChanged = true
		state.InstanceId = instanceIdString
		return true, nil
	}, func() {
		if instanceChanged && instanceId != nil {
			self.deviceAuthOwner = nil
		}
	})
}

// auto, always, never
//
// Dropped while the space is signed out (local_state_sign_in.go): a late
// write would become the next sign-in's provide mode.
func (self *LocalState) SetProvideMode(provideMode ProvideMode) error {
	return self.writeSignedIn(func() error {
		return self.setProvideModeWithLock(provideMode)
	})
}

// The record SetProvideMode and a sign-in's own write share.
func (self *LocalState) setProvideModeWithLock(provideMode ProvideMode) error {
	path := filepath.Join(self.localStorageDir, ".provide_mode")
	provideModeBytes := []byte(fmt.Sprintf("%d", provideMode))
	return writeLocalStateFile(path, provideModeBytes)
}

func (self *LocalState) GetProvideMode() ProvideMode {
	path := filepath.Join(self.localStorageDir, ".provide_mode")
	if provideModeBytes, err := os.ReadFile(path); err == nil {
		if value, err := decodeLocalPreference("provide-mode", provideModeBytes); err == nil {
			return ProvideMode(value.(int))
		}
	}
	return ProvideModeNone
}

// wifi, cell, etc
//
// Like the other per-account settings below, dropped while the space is
// signed out (local_state_sign_in.go): a sign-out wipes them, and a late write,
// such as a device listener's mirror, would carry into the next sign-in.
func (self *LocalState) SetProvideNetworkMode(provideNetworkMode ProvideNetworkMode) error {
	path := filepath.Join(self.localStorageDir, ".provide_network_mode")
	provideNetworkModeBytes := []byte(fmt.Sprintf("%s", provideNetworkMode))
	return self.writeSignedIn(func() error {
		return writeLocalStateFile(path, provideNetworkModeBytes)
	})
}

func (self *LocalState) GetProvideNetworkMode() ProvideNetworkMode {
	path := filepath.Join(self.localStorageDir, ".provide_network_mode")
	if provideNetworkModeBytes, err := os.ReadFile(path); err == nil {
		if value, err := decodeLocalPreference("provide-network-mode", provideNetworkModeBytes); err == nil {
			return ProvideNetworkMode(value.(string))
		}
	}
	return ProvideNetworkModeWiFi
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) SetRouteLocal(routeLocal bool) error {
	path := filepath.Join(self.localStorageDir, ".route_local-2")
	routeLocalBytes := []byte(fmt.Sprintf("%t", routeLocal))
	return self.writeSignedIn(func() error {
		return writeLocalStateFile(path, routeLocalBytes)
	})
}

func (self *LocalState) GetRouteLocal() bool {
	routeLocal, _ := self.routeLocalIfSet()
	return routeLocal
}

// GetRouteLocal plus whether one was saved. A DeviceRemote queues only a saved
// kill switch for its device (device_remote_saved_settings.go): the default
// read for a missing record is no instruction to a device that has its own.
func (self *LocalState) routeLocalIfSet() (bool, bool) {
	path := filepath.Join(self.localStorageDir, ".route_local-2")
	if routeLocalBytes, err := os.ReadFile(path); err == nil {
		if value, err := decodeLocalPreference("route-local", routeLocalBytes); err == nil {
			return value.(bool), true
		}
	}
	return true, false
}

// SetLogVerbosity persists the glog verbosity the user chose, so a tunnel
// restart comes back up at it.
//
// Without this the workflow the setting exists for does not survive itself:
// raising the level, reproducing the bug and exporting normally means
// reconnecting, and a restarted tunnel process re-runs initGlog and resets to
// 0 -- silently dropping the session being captured back to writing none of
// the V(1) contract and transport lines.
//
// This is PER PROCESS, and is not a channel between processes. It is stored
// under the network space's local storage, which is the storage path the
// embedder passed, and on ios each process passes its own Documents
// container: the app gets Application/<uuid> and the network extension gets
// PluginKitPlugin/<uuid>. Only the app group container is shared, and this
// repo uses that solely for the exported logs. So the app writes its own copy
// and reads its own copy back, and the extension does the same with its own --
// what carries a newly chosen level ACROSS is the device rpc, not this file.
// See DeviceRemote.SetLogVerbosity.
func (self *LocalState) SetLogVerbosity(level int) error {
	path := filepath.Join(self.localStorageDir, ".log_verbosity")
	levelBytes := []byte(fmt.Sprintf("%d", clampLogVerbosity(level)))
	return writeLocalStateFile(path, levelBytes)
}

// GetLogVerbosity reads back the persisted level. Unset or unreadable (fresh
// install, corrupt file) both read as LogVerbosityDefault, which is the level
// a process starts at anyway -- restoring must never be what raises logging
// nobody asked for.
func (self *LocalState) GetLogVerbosity() int {
	level, _ := self.logVerbosityIfSet()
	return level
}

// logVerbosityIfSet is GetLogVerbosity plus whether a level was ever written.
//
// Restoring at construction needs the difference: a persisted 0 is a level the
// user chose, while nothing persisted is no instruction at all, and applying
// the default for the second case would silently reset an embedder that set
// its own level another way -- a server passing -v on the command line would
// have it cleared by the first device it constructed.
func (self *LocalState) logVerbosityIfSet() (int, bool) {
	path := filepath.Join(self.localStorageDir, ".log_verbosity")
	if levelBytes, err := os.ReadFile(path); err == nil {
		if value, err := decodeLocalPreference("log-verbosity", levelBytes); err == nil {
			return clampLogVerbosity(value.(int)), true
		}
	}
	return LogVerbosityDefault, false
}

// controlIpFamilyPolicyFileName is the persisted control-plane ip family
// policy, named once rather than inlined at each accessor the way its
// neighbors here are.
//
// The neighbors get away with it because a typo in one of them is loud: a
// setting that never comes back is noticed. This one fails silently in the
// worst direction. A user whose ipv6 path is broken forces IPv4, the write
// succeeds, the menu reads it back from the process rather than the file, and
// the next launch is stuck on the same login call -- with no error anywhere to
// say the read went to a different name than the write.
const controlIpFamilyPolicyFileName = ".control_ip_family_policy"

// SetControlIpFamilyPolicy persists the control-plane address family policy
// the user chose, so a relaunch comes back up under it.
//
// PER PROCESS, and not a channel between processes -- the same as
// SetLogVerbosity, and for the same reason: this lives under the network
// space's local storage, and on ios each process passes its own Documents
// container. What carries a newly chosen policy across is the device rpc.
//
// Unlike the log verbosity, this one has to be restored BEFORE any device
// exists: the login api call is made from the app process with no device, and
// for the user this setting exists for that is the call that hangs. See
// applyPersistedControlIpFamilyPolicy, which
// NetworkSpaceManager.restoreControlIpFamilyPolicyOnce calls -- once, from the
// active space, while the manager is still being built.
func (self *LocalState) SetControlIpFamilyPolicy(policy int) error {
	path := filepath.Join(self.localStorageDir, controlIpFamilyPolicyFileName)
	policyBytes := []byte(fmt.Sprintf("%d", clampIpFamilyPolicy(policy)))
	return writeLocalStateFile(path, policyBytes)
}

// GetControlIpFamilyPolicy reads back the persisted policy. Unset or
// unreadable both read as Auto, which is what a process dials under anyway --
// restoring must never be what forces a family nobody asked for.
func (self *LocalState) GetControlIpFamilyPolicy() int {
	policy, _ := self.controlIpFamilyPolicyIfSet()
	return policy
}

// controlIpFamilyPolicyIfSet is GetControlIpFamilyPolicy plus whether a policy
// was ever written.
//
// Restoring at construction needs the difference: a persisted Auto is a policy
// the user chose (they turned a force back off), while nothing persisted is no
// instruction at all. Applying Auto for the second case would clear a policy
// an embedder set some other way.
func (self *LocalState) controlIpFamilyPolicyIfSet() (int, bool) {
	path := filepath.Join(self.localStorageDir, controlIpFamilyPolicyFileName)
	if policyBytes, err := os.ReadFile(path); err == nil {
		if value, err := decodeLocalPreference("control-ip-family-policy", policyBytes); err == nil {
			return clampIpFamilyPolicy(value.(int)), true
		}
	}
	return IpFamilyPolicyAuto, false
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) SetBlockerEnabled(blockerEnabled bool) error {
	path := filepath.Join(self.localStorageDir, ".blocker_enabled")
	blockerEnabledBytes := []byte(fmt.Sprintf("%t", blockerEnabled))
	return self.writeSignedIn(func() error {
		return writeLocalStateFile(path, blockerEnabledBytes)
	})
}

func (self *LocalState) GetBlockerEnabled() bool {
	blockerEnabled, _ := self.blockerEnabledIfSet()
	return blockerEnabled
}

// GetBlockerEnabled plus whether one was saved: a DeviceRemote queues only a
// saved blocker setting for its device (device_remote_saved_settings.go).
func (self *LocalState) blockerEnabledIfSet() (bool, bool) {
	path := filepath.Join(self.localStorageDir, ".blocker_enabled")
	if blockerEnabledBytes, err := os.ReadFile(path); err == nil {
		if value, err := decodeLocalPreference("blocker-enabled", blockerEnabledBytes); err == nil {
			return value.(bool), true
		}
	}
	return false, false
}

// Dropped while the space is signed out (local_state_sign_in.go): a late
// write would reconnect the next sign-in to this location.
func (self *LocalState) SetConnectLocation(connectLocation *ConnectLocation) error {
	return self.writeSignedIn(func() error {
		return self.setLocationWithLock(localConnectLocationFileName, connectLocation)
	})
}

func (self *LocalState) GetConnectLocation() *ConnectLocation {
	path := filepath.Join(self.localStorageDir, ".connect_location")
	if connectLocationBytes, err := os.ReadFile(path); err == nil {
		var connectLocation ConnectLocation
		if err := json.Unmarshal(connectLocationBytes, &connectLocation); err == nil {
			return &connectLocation
		}
	}
	return nil
}

func (self *LocalState) SetBlockActionOverrides(blockActionOverrides *BlockActionOverrideList) error {
	path := filepath.Join(self.localStorageDir, ".block_action_overrides")
	if blockActionOverrides == nil {
		os.Remove(path)
		return nil
	} else {
		blockActionOverridesBytes, err := json.Marshal(blockActionOverrides)
		if err != nil {
			return err
		}
		return writeLocalStateFile(path, blockActionOverridesBytes)
	}
}

func (self *LocalState) GetBlockActionOverrides() *BlockActionOverrideList {
	path := filepath.Join(self.localStorageDir, ".block_action_overrides")
	if blockActionOverridesBytes, err := os.ReadFile(path); err == nil {
		blockActionOverrides := NewBlockActionOverrideList()
		if err := json.Unmarshal(blockActionOverridesBytes, blockActionOverrides); err == nil {
			return blockActionOverrides
		}
	}
	return nil
}

// The persisted dns resolver record carries the fallback opt-in version. The host-network
// fallback ("fast DNS on connect") used to be on by default, and the dns editors save every
// field, so an unversioned record's EnableFallback=true cannot be told apart from the old
// default carried along. An unversioned record therefore loads with the fallback off (dns
// resolves only through the tunnel); a record written at this version keeps the user's choice.
const dnsResolverSettingsFallbackOptInVersion = 1

// The record also carries the version of the default server lists it was written against: 1
// once Google Public DNS left them (2026-11-08, support inbox 8236), 2 once OpenDNS left,
// Cloudflare's second address joined and Quad9's unfiltered 9.9.9.10 took the place of its
// filtering 9.9.9.9, 3 once DNS.SB joined them (2026-11-09) and the old Google-only kz
// recommendation began to load as today's kz pick, 4 once the ir, tr and tm regional
// recommendations changed (connect, 2026-11-11) and a record below it that holds an earlier one
// as Custom began to load as its country's pick. The dns editors save every list, so a
// record written before a version can hold the default lists of its time carried along rather
// than chosen. See migrateDefaultServerLists, dnsResolverSettingsHoldGoogleKzRecommendation and
// dnsResolverSettingsEarlierRegionalRecommendationCountry.
const dnsResolverSettingsDefaultServersVersion = 4

// The record also carries the version of the dns selection (connect ADBLOCK3RD E4): 1 once the
// record holds PresetId and PresetPersonalId, the selection the device derives the lists from
// (dns_presets.go). A record without it was written by an sdk before the presets, where the
// editors saved every list, so the defaults carried along cannot be told apart from a choice by
// its PresetId. See migrateDnsResolverSettingsSelection.
//
// In a record at this version, the lists of a selection are always the derivation of the release
// that wrote it, never an edit: every writer turns lists edited under a selection into custom
// settings first (dnsResolverSettingsAsEdited). So a record's selection loads with the lists it
// derives today, and a selection follows a later release's defaults, presets and regional
// recommendations, through an app's own copy of the settings too.
const dnsResolverSettingsPresetVersion = 1

type dnsResolverSettingsRecord struct {
	DnsResolverSettings
	FallbackOptInVersion  int `json:",omitempty"`
	DefaultServersVersion int `json:",omitempty"`
	PresetVersion         int `json:",omitempty"`
}

func encodeDnsResolverSettingsRecord(dnsResolverSettings *DnsResolverSettings) ([]byte, error) {
	return json.Marshal(&dnsResolverSettingsRecord{
		DnsResolverSettings:   *dnsResolverSettings,
		FallbackOptInVersion:  dnsResolverSettingsFallbackOptInVersion,
		DefaultServersVersion: dnsResolverSettingsDefaultServersVersion,
		PresetVersion:         dnsResolverSettingsPresetVersion,
	})
}

// Applies the fallback opt-in, default server list and selection migrations to records written
// by older sdks, and loads custom settings that name no resolver as URnetwork's default.
func decodeDnsResolverSettingsRecord(data []byte) (*DnsResolverSettings, error) {
	var record dnsResolverSettingsRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, err
	}
	if record.FallbackOptInVersion < dnsResolverSettingsFallbackOptInVersion {
		record.EnableFallback = false
	}
	dnsResolverSettings := record.DnsResolverSettings
	if dnsResolverSettingsHoldGoogleKzRecommendation(&dnsResolverSettings, record.DefaultServersVersion) {
		// the kz recommendation of its time loads as today's kz pick, with the fallback choice and
		// mask it had
		dnsResolverSettings.PresetId = DnsPresetIdRegionalPrefix + "kz"
		dnsResolverSettings.PresetPersonalId = ""
		return ownDnsResolverSettings(&dnsResolverSettings), nil
	}
	if countryCode := dnsResolverSettingsEarlierRegionalRecommendationCountry(&dnsResolverSettings, record.DefaultServersVersion); countryCode != "" {
		// an earlier recommendation, which an sdk before the presets applied as lists and a later
		// one kept as Custom, loads as today's pick of its country, with the fallback choice and
		// mask it had
		dnsResolverSettings.PresetId = DnsPresetIdRegionalPrefix + countryCode
		dnsResolverSettings.PresetPersonalId = ""
		return ownDnsResolverSettings(&dnsResolverSettings), nil
	}
	if record.DefaultServersVersion < dnsResolverSettingsDefaultServersVersion {
		migrateDefaultServerLists(&dnsResolverSettings, record.DefaultServersVersion)
	}
	if record.PresetVersion < dnsResolverSettingsPresetVersion {
		migrateDnsResolverSettingsSelection(&dnsResolverSettings)
	} else if dnsResolverSettings.PresetId != "" {
		// the release that wrote it derived these lists; derive them again
		return ownDnsResolverSettings(&dnsResolverSettings), nil
	}
	// custom settings an editor saved with no resolver load as URnetwork's
	// default (dnsResolverSettingsWithResolver)
	return dnsResolverSettingsWithResolver(&dnsResolverSettings), nil
}

// A record from before the presets selects URnetwork's default (DnsPresetIdDefault) when its
// toggles are the defaults' (remote DoH alone, with any fallback choice) and every list equals
// the current default list, in order, after the default server list migration: an editor saved
// the defaults along, so the device follows later default changes without another list
// migration, and resolves exactly as before. The mask is the user's either way. Every other
// record is custom, its lists as saved.
func migrateDnsResolverSettingsSelection(dnsResolverSettings *DnsResolverSettings) {
	dnsResolverSettings.PresetPersonalId = ""
	if dnsResolverSettingsSelectDefault(dnsResolverSettings) {
		dnsResolverSettings.PresetId = DnsPresetIdDefault
	} else {
		dnsResolverSettings.PresetId = ""
	}
}

// Whether settings resolve exactly as URnetwork's default: the default toggles and all eight
// lists equal to the default lists in order, an absent list the same as an empty one. The
// fallback choice and the mask do not count.
func dnsResolverSettingsSelectDefault(dnsResolverSettings *DnsResolverSettings) bool {
	defaults := defaultDnsResolver()
	if dnsResolverSettings.EnableRemoteDoh != defaults.EnableRemoteDoh ||
		dnsResolverSettings.EnableLocalDoh != defaults.EnableLocalDoh ||
		dnsResolverSettings.EnableRemoteDns != defaults.EnableRemoteDns ||
		dnsResolverSettings.EnableLocalDns != defaults.EnableLocalDns {
		return false
	}
	stringsOf := func(list *StringList) []string {
		if list == nil {
			return nil
		}
		return list.getAll()
	}
	for _, pair := range [][2][]string{
		{stringsOf(dnsResolverSettings.RemoteDohUrlsIpv4), defaults.RemoteDohUrlsIpv4},
		{stringsOf(dnsResolverSettings.RemoteDohUrlsIpv6), defaults.RemoteDohUrlsIpv6},
		{stringsOf(dnsResolverSettings.LocalDohUrlsIpv4), defaults.LocalDohUrlsIpv4},
		{stringsOf(dnsResolverSettings.LocalDohUrlsIpv6), defaults.LocalDohUrlsIpv6},
		{stringsOf(dnsResolverSettings.RemoteDnsIpv4), defaults.RemoteDnsIpv4},
		{stringsOf(dnsResolverSettings.RemoteDnsIpv6), defaults.RemoteDnsIpv6},
		{stringsOf(dnsResolverSettings.LocalDnsIpv4), defaults.LocalDnsIpv4},
		{stringsOf(dnsResolverSettings.LocalDnsIpv6), defaults.LocalDnsIpv6},
	} {
		if !slices.Equal(pair[0], pair[1]) {
			return false
		}
	}
	return true
}

// The default server lists as shipped before each DefaultServersVersion, each with the current
// default list that replaces it. A record written at a version below `before` can hold the list
// as the old default: the lists that named Google Public DNS (connect, 2026-07-02 to
// 2026-11-08) before version 1, the lists that named OpenDNS after it (2026-11-08 until version
// 2) before version 2, and the lists of Cloudflare at both of its addresses and Quad9's
// unfiltered 9.9.9.10 (2026-11-08 until DNS.SB joined at version 3) before version 3. Each
// migrates straight to the current lists. Every release that changes the default lists adds its
// old ones here: the edit rule (dnsResolverSettingsAsEdited) reads a selection's lists of an
// earlier release as that release's derivation by this table.
var dnsResolverSettingsOldDefaultServerLists = []struct {
	before  int
	servers []string
	current func(defaults *connect.DnsResolverSettings) []string
}{
	{
		before: 1,
		servers: []string{
			"https://1.1.1.1/dns-query",
			"https://8.8.8.8/dns-query",
			"https://9.9.9.9/dns-query",
			"https://208.67.222.222/dns-query",
		},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDohUrlsIpv4 },
	},
	{
		before: 1,
		servers: []string{
			"https://[2606:4700:4700::1111]/dns-query",
			"https://[2001:4860:4860::8888]/dns-query",
			"https://[2620:fe::fe]/dns-query",
			"https://[2620:119:35::35]/dns-query",
		},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDohUrlsIpv6 },
	},
	{
		before:  1,
		servers: []string{"1.1.1.1", "9.9.9.9", "8.8.8.8", "208.67.222.222"},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDnsIpv4 },
	},
	{
		before:  1,
		servers: []string{"2606:4700:4700::1111", "2620:fe::fe", "2001:4860:4860::8888", "2620:119:35::35"},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDnsIpv6 },
	},
	{
		before: 2,
		servers: []string{
			"https://1.1.1.1/dns-query",
			"https://9.9.9.9/dns-query",
			"https://208.67.222.222/dns-query",
		},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDohUrlsIpv4 },
	},
	{
		before: 2,
		servers: []string{
			"https://[2606:4700:4700::1111]/dns-query",
			"https://[2620:fe::fe]/dns-query",
			"https://[2620:119:35::35]/dns-query",
		},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDohUrlsIpv6 },
	},
	{
		before:  2,
		servers: []string{"1.1.1.1", "9.9.9.9", "208.67.222.222"},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDnsIpv4 },
	},
	{
		before:  2,
		servers: []string{"2606:4700:4700::1111", "2620:fe::fe", "2620:119:35::35"},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDnsIpv6 },
	},
	{
		before: 3,
		servers: []string{
			"https://1.1.1.1/dns-query",
			"https://9.9.9.10/dns-query",
			"https://1.0.0.1/dns-query",
		},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDohUrlsIpv4 },
	},
	{
		before: 3,
		servers: []string{
			"https://[2606:4700:4700::1111]/dns-query",
			"https://[2620:fe::10]/dns-query",
			"https://[2606:4700:4700::1001]/dns-query",
		},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDohUrlsIpv6 },
	},
	{
		before:  3,
		servers: []string{"1.1.1.1", "9.9.9.10", "1.0.0.1"},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDnsIpv4 },
	},
	{
		before:  3,
		servers: []string{"2606:4700:4700::1111", "2620:fe::10", "2606:4700:4700::1001"},
		current: func(defaults *connect.DnsResolverSettings) []string { return defaults.RemoteDnsIpv6 },
	},
}

// Quad9's filtering address in the old default lists, each with its unfiltered address, which
// takes its place when such a list migrates (DefaultServersVersion 2).
var dnsResolverSettingsReplacedDefaultServers = map[string]string{
	"https://9.9.9.9/dns-query":       "https://9.9.9.10/dns-query",
	"https://[2620:fe::fe]/dns-query": "https://[2620:fe::10]/dns-query",
	"9.9.9.9":                         "9.9.9.10",
	"2620:fe::fe":                     "2620:fe::10",
}

// The ir, tr and tm regional recommendations as earlier releases derived them: remote plain dns
// alone, with these servers (connect net_http_doh_regional.go). An sdk before the presets applied
// one as custom lists, and a preset-aware sdk below version 4 loaded and saved those as Custom.
// From 2026-07-10, when an sdk first saved dns settings, to 2026-11-11 ir named Shecan and
// 403.online's private 10.202.10.10, and tr TTNET and Turkcell Superonline; since then tr has no
// recommendation, as DoH works in Turkey. tm named Turkmentelecom and Google until 2026-11-08,
// from 2026-09-11 with Google's v6 address, then Turkmentelecom alone until 2026-11-11, when tm
// lost its recommendation too. A record whose
// DefaultServersVersion is in [since, before) can hold one as the recommendation; in a record of
// any other version the same lists are the user's own choice.
var dnsResolverSettingsEarlierRegionalRecommendations = []struct {
	countryCode   string
	since         int
	before        int
	remoteDnsIpv4 []string
	remoteDnsIpv6 []string
}{
	{countryCode: "ir", since: 0, before: 4, remoteDnsIpv4: []string{"178.22.122.100", "10.202.10.10"}},
	{countryCode: "tr", since: 0, before: 4, remoteDnsIpv4: []string{"195.175.39.39", "212.252.114.8"}},
	{countryCode: "tm", since: 0, before: 1, remoteDnsIpv4: []string{"217.174.238.141", "8.8.4.4"}},
	{countryCode: "tm", since: 0, before: 1, remoteDnsIpv4: []string{"217.174.238.141", "8.8.4.4"}, remoteDnsIpv6: []string{"2001:4860:4860::8844"}},
	{countryCode: "tm", since: 1, before: 4, remoteDnsIpv4: []string{"217.174.238.141"}},
}

// Whether settings hold a regional recommendation of remoteDnsIpv4 and remoteDnsIpv6 exactly:
// remote plain dns alone, each remote plain list with the recommendation's servers in any order,
// and every other list empty, an absent list the same as an empty one. The selection, the fallback
// choice and the mask do not count.
func dnsResolverSettingsHoldRegionalRecommendation(dnsResolverSettings *DnsResolverSettings, remoteDnsIpv4 []string, remoteDnsIpv6 []string) bool {
	if dnsResolverSettings.EnableRemoteDoh || dnsResolverSettings.EnableLocalDoh ||
		!dnsResolverSettings.EnableRemoteDns || dnsResolverSettings.EnableLocalDns {
		return false
	}
	stringsOf := func(list *StringList) []string {
		if list == nil {
			return nil
		}
		return list.getAll()
	}
	for _, list := range []*StringList{
		dnsResolverSettings.RemoteDohUrlsIpv4,
		dnsResolverSettings.RemoteDohUrlsIpv6,
		dnsResolverSettings.LocalDohUrlsIpv4,
		dnsResolverSettings.LocalDohUrlsIpv6,
		dnsResolverSettings.LocalDnsIpv4,
		dnsResolverSettings.LocalDnsIpv6,
	} {
		if 0 < len(stringsOf(list)) {
			return false
		}
	}
	sameServers := func(saved []string, servers []string) bool {
		if len(saved) != len(servers) {
			return false
		}
		for _, server := range saved {
			if !slices.Contains(servers, server) {
				return false
			}
		}
		for _, server := range servers {
			if !slices.Contains(saved, server) {
				return false
			}
		}
		return true
	}
	return sameServers(stringsOf(dnsResolverSettings.RemoteDnsIpv4), remoteDnsIpv4) &&
		sameServers(stringsOf(dnsResolverSettings.RemoteDnsIpv6), remoteDnsIpv6)
}

// The country of the earlier regional recommendation (dnsResolverSettingsEarlierRegionalRecommendations)
// that custom settings of a record of recordVersion hold exactly, with any fallback choice and
// mask, or "" for none. Such a record loads as today's regional pick of the country, which follows
// the country's recommendation from then on and, where the country no longer has one, applies
// URnetwork's default with the selection's notice (A7); a user who typed exactly that list moves
// too, as the owner accepted for kz (2026-11-09).
func dnsResolverSettingsEarlierRegionalRecommendationCountry(dnsResolverSettings *DnsResolverSettings, recordVersion int) string {
	if dnsResolverSettings.PresetId != "" {
		return ""
	}
	for _, recommendation := range dnsResolverSettingsEarlierRegionalRecommendations {
		if recommendation.since <= recordVersion && recordVersion < recommendation.before &&
			dnsResolverSettingsHoldRegionalRecommendation(dnsResolverSettings, recommendation.remoteDnsIpv4, recommendation.remoteDnsIpv6) {
			return recommendation.countryCode
		}
	}
	return ""
}

// Whether settings hold an earlier release's derivation of the regional pick of countryCode
// (dnsResolverSettingsEarlierRegionalRecommendations), of any version.
func dnsResolverSettingsHoldEarlierRegionalDerivation(dnsResolverSettings *DnsResolverSettings, countryCode string) bool {
	for _, recommendation := range dnsResolverSettingsEarlierRegionalRecommendations {
		if recommendation.countryCode == countryCode &&
			dnsResolverSettingsHoldRegionalRecommendation(dnsResolverSettings, recommendation.remoteDnsIpv4, recommendation.remoteDnsIpv6) {
			return true
		}
	}
	return false
}

// The kz regional recommendation as shipped at version 1 (connect, 2026-11-08, after Google
// Public DNS left it): Cloudflare and Quad9's filtering 9.9.9.9 in the remote plain lists.
var (
	dnsResolverSettingsVersion1KzRemoteDnsIpv4 = []string{"1.1.1.1", "9.9.9.9"}
	dnsResolverSettingsVersion1KzRemoteDnsIpv6 = []string{"2606:4700:4700::1111", "2620:fe::fe"}
)

// The kz regional recommendation while it named Google Public DNS alone, as an sdk applied it
// (connect, from 2026-07-10, when an sdk first saved dns settings, to 2026-11-08): remote plain
// dns alone, Google's 8.8.8.8 in the v4 list, from 2026-09-11 Google's v6 address in the v6
// list, and every other list empty. Until 2026-07-10 the recommendation also turned on local
// plain dns with Cloudflare's 1.1.1.1, but no sdk saved dns settings then, so no record holds it.
var dnsResolverSettingsGoogleKzRecommendations = []struct {
	remoteDnsIpv4 []string
	remoteDnsIpv6 []string
}{
	{remoteDnsIpv4: []string{"8.8.8.8"}},
	{remoteDnsIpv4: []string{"8.8.8.8"}, remoteDnsIpv6: []string{"2001:4860:4860::8888"}},
}

// The DefaultServersVersion from which an sdk loads the Google-only kz recommendation as the kz
// pick, so a record at it holds those lists only as the user's own choice.
const dnsResolverSettingsGoogleKzMigratedVersion = 3

// Whether a record of recordVersion holds a kz recommendation of Google alone
// (dnsResolverSettingsGoogleKzRecommendations) exactly: custom settings with its toggles, remote
// plain dns alone, and every list, an absent list the same as an empty one, with any fallback
// choice and mask. The owner moves these users to today's kz recommendation, which the record
// then selects (owner decision 2026-11-09), and accepts that a user who typed exactly that list
// moves too. Only a record from before dnsResolverSettingsGoogleKzMigratedVersion holds it as the
// recommendation; any other list, with Google or not, loads as saved.
func dnsResolverSettingsHoldGoogleKzRecommendation(dnsResolverSettings *DnsResolverSettings, recordVersion int) bool {
	if dnsResolverSettingsGoogleKzMigratedVersion <= recordVersion || dnsResolverSettings.PresetId != "" {
		return false
	}
	if dnsResolverSettings.EnableRemoteDoh || dnsResolverSettings.EnableLocalDoh ||
		!dnsResolverSettings.EnableRemoteDns || dnsResolverSettings.EnableLocalDns {
		return false
	}
	stringsOf := func(list *StringList) []string {
		if list == nil {
			return nil
		}
		return list.getAll()
	}
	for _, list := range []*StringList{
		dnsResolverSettings.RemoteDohUrlsIpv4,
		dnsResolverSettings.RemoteDohUrlsIpv6,
		dnsResolverSettings.LocalDohUrlsIpv4,
		dnsResolverSettings.LocalDohUrlsIpv6,
		dnsResolverSettings.LocalDnsIpv4,
		dnsResolverSettings.LocalDnsIpv6,
	} {
		if 0 < len(stringsOf(list)) {
			return false
		}
	}
	for _, recommendation := range dnsResolverSettingsGoogleKzRecommendations {
		if slices.Equal(stringsOf(dnsResolverSettings.RemoteDnsIpv4), recommendation.remoteDnsIpv4) &&
			slices.Equal(stringsOf(dnsResolverSettings.RemoteDnsIpv6), recommendation.remoteDnsIpv6) {
			return true
		}
	}
	return false
}

// Replaces each saved list that holds exactly the servers of an old default list (in any order)
// that a record of recordVersion can carry with the current default list, keeping the saved
// order of the servers that remain, with Quad9's unfiltered 9.9.9.10 in the place of its
// filtering 9.9.9.9. Such a list is the old default carried along by an editor, not a choice. A
// list a later version's sdk saved was a choice made with that version's defaults in view, so an
// older version's default list in it is kept.
//
// The version 1 kz recommendation, in a version 1 record, is replaced the same way by the current
// one: remote plain lists of exactly Cloudflare and Quad9's 9.9.9.9 in both families, which load
// as the current kz recommendation with 9.9.9.10 in Quad9's place. Only a version 1 record can
// hold it as the recommendation: before version 1, kz recommended Google alone, and no step turns
// that into it. The same lists in a version 0 record are the user's own choice and load as saved.
//
// Every other list loads as saved, so a user who named Google, OpenDNS or Quad9's 9.9.9.9
// themselves, alone or among other servers, keeps it. The old kz recommendation, Google alone, is
// not a list this replaces: a record that holds it exactly loads as today's kz pick instead
// (dnsResolverSettingsHoldGoogleKzRecommendation), and Google's address in any other settings
// stays as saved. Nor are the earlier ir, tr and tm recommendations, the tm one with Google
// included: a record from before the presets that holds one exactly loads as its country's pick
// (dnsResolverSettingsEarlierRegionalRecommendationCountry), and those servers in any other list
// stay as saved. Until version 4 this replaced a record's Google-era tm pair with the current tm
// list, which tm no longer has.
func migrateDefaultServerLists(dnsResolverSettings *DnsResolverSettings, recordVersion int) {
	defaults := connect.DefaultDnsResolverSettings()
	sameServers := func(saved []string, servers []string) bool {
		if len(saved) != len(servers) {
			return false
		}
		for _, server := range saved {
			if !slices.Contains(servers, server) {
				return false
			}
		}
		for _, server := range servers {
			if !slices.Contains(saved, server) {
				return false
			}
		}
		return true
	}
	// the saved servers that the current list still has, in their saved order and with a replaced
	// server's successor in its place, then the current list's other servers
	migrated := func(saved []string, current []string) *StringList {
		servers := []string{}
		for _, server := range saved {
			if successor, ok := dnsResolverSettingsReplacedDefaultServers[server]; ok && !slices.Contains(current, server) {
				server = successor
			}
			if slices.Contains(current, server) && !slices.Contains(servers, server) {
				servers = append(servers, server)
			}
		}
		for _, server := range current {
			if !slices.Contains(servers, server) {
				servers = append(servers, server)
			}
		}
		migratedList := NewStringList()
		migratedList.addAll(servers...)
		return migratedList
	}

	// a version 0 record predates the version 1 kz recommendation, so these lists there are a choice
	if recordVersion == 1 && dnsResolverSettings.RemoteDnsIpv4 != nil && dnsResolverSettings.RemoteDnsIpv6 != nil {
		savedIpv4 := dnsResolverSettings.RemoteDnsIpv4.getAll()
		savedIpv6 := dnsResolverSettings.RemoteDnsIpv6.getAll()
		if sameServers(savedIpv4, dnsResolverSettingsVersion1KzRemoteDnsIpv4) &&
			sameServers(savedIpv6, dnsResolverSettingsVersion1KzRemoteDnsIpv6) {
			dnsResolverSettings.RemoteDnsIpv4 = migrated(savedIpv4, connect.RegionalDnsServerIps("kz"))
			dnsResolverSettings.RemoteDnsIpv6 = migrated(savedIpv6, connect.RegionalDnsServerIpv6s("kz"))
		}
	}

	for _, list := range []**StringList{
		&dnsResolverSettings.RemoteDohUrlsIpv4,
		&dnsResolverSettings.RemoteDohUrlsIpv6,
		&dnsResolverSettings.LocalDohUrlsIpv4,
		&dnsResolverSettings.LocalDohUrlsIpv6,
		&dnsResolverSettings.RemoteDnsIpv4,
		&dnsResolverSettings.RemoteDnsIpv6,
		&dnsResolverSettings.LocalDnsIpv4,
		&dnsResolverSettings.LocalDnsIpv6,
	} {
		if *list == nil {
			continue
		}
		saved := (*list).getAll()
		for _, oldDefault := range dnsResolverSettingsOldDefaultServerLists {
			if oldDefault.before <= recordVersion || !sameServers(saved, oldDefault.servers) {
				continue
			}
			*list = migrated(saved, oldDefault.current(defaults))
			break
		}
	}
}

// Dropped while the space is signed out, as SetProvideNetworkMode. An app keeps its copy of the
// device's settings here, saved as the device saves them: lists edited under the default or a
// regional selection as custom settings, and a selection with the lists it derives.
func (self *LocalState) SetDnsResolverSettings(dnsResolverSettings *DnsResolverSettings) error {
	path := filepath.Join(self.localStorageDir, ".dns_resolver_settings")
	if dnsResolverSettings == nil {
		return self.writeSignedIn(func() error {
			os.Remove(path)
			return nil
		})
	} else {
		dnsResolverSettings = dnsResolverSettingsAsEdited(dnsResolverSettings)
		if dnsResolverSettings.PresetId != "" {
			dnsResolverSettings = ownDnsResolverSettings(dnsResolverSettings)
		}
		dnsResolverSettingsBytes, err := encodeDnsResolverSettingsRecord(dnsResolverSettings)
		if err != nil {
			return err
		}
		return self.writeSignedIn(func() error {
			return writeLocalStateFile(path, dnsResolverSettingsBytes)
		})
	}
}

func (self *LocalState) setTransportSettings(filename string, settings *TransportSettings, provider bool) error {
	path := filepath.Join(self.localStorageDir, filename)
	if settings == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	settingsBytes, err := json.Marshal(normalizeTransportSettings(settings, provider))
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, settingsBytes)
}

func (self *LocalState) getTransportSettings(filename string, provider bool) *TransportSettings {
	settingsBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, filename))
	if err != nil {
		return nil
	}
	var settings TransportSettings
	if err := json.Unmarshal(settingsBytes, &settings); err != nil {
		return nil
	}
	return normalizeTransportSettings(&settings, provider)
}

// SetTransportSettings persists the client carrier policy for the next process.
func (self *LocalState) SetTransportSettings(settings *TransportSettings) error {
	return self.setTransportSettings(".transport_settings", settings, false)
}

// GetTransportSettings returns nil when no valid client policy is stored.
func (self *LocalState) GetTransportSettings() *TransportSettings {
	return self.getTransportSettings(".transport_settings", false)
}

// SetProviderTransportSettings persists the provider carrier policy separately
// so changing one direction never silently changes the other.
func (self *LocalState) SetProviderTransportSettings(settings *TransportSettings) error {
	return self.setTransportSettings(".provider_transport_settings", settings, true)
}

// GetProviderTransportSettings returns nil when no valid provider policy is stored.
func (self *LocalState) GetProviderTransportSettings() *TransportSettings {
	return self.getTransportSettings(".provider_transport_settings", true)
}

// dohServerScoresStaleAfter discards a persisted DoH server score snapshot older than this:
// server rankings are fairly stable, but a weeks-old snapshot should not bias a fresh session.
const dohServerScoresStaleAfter = 7 * 24 * time.Hour

// persistedDohServerScores is the on-disk form of the per-DoH-server success scores
// (connect.DohSettings.ServerStatsSeed), stamped with the save time for staleness.
type persistedDohServerScores struct {
	SavedAt time.Time          `json:"saved_at"`
	Scores  map[string]float64 `json:"scores"`
}

// GetDohServerScores returns the persisted per-DoH-server success scores from the last
// session (nil if none, unreadable, or stale), used to seed the resolver fan-out order so
// the first lookups after launch pick the known-fastest server. See
// connect.DohSettings.ServerStatsSeed.
func (self *LocalState) getDohServerScores() map[string]float64 {
	path := filepath.Join(self.localStorageDir, ".doh_server_scores")
	scoresBytes, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var persisted persistedDohServerScores
	if err := json.Unmarshal(scoresBytes, &persisted); err != nil {
		return nil
	}
	if persisted.SavedAt.IsZero() || dohServerScoresStaleAfter < time.Since(persisted.SavedAt) {
		return nil
	}
	return persisted.Scores
}

// SetDohServerScores persists the per-DoH-server success scores (nil/empty removes).
func (self *LocalState) setDohServerScores(scores map[string]float64) error {
	path := filepath.Join(self.localStorageDir, ".doh_server_scores")
	if len(scores) == 0 {
		os.Remove(path)
		return nil
	}
	scoresBytes, err := json.Marshal(&persistedDohServerScores{
		SavedAt: time.Now(),
		Scores:  scores,
	})
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, scoresBytes)
}

// providerPriorsStaleAfter discards a persisted provider-priors snapshot
// (connect.ProviderPriors.Snapshot) older than this by default: provider
// identities churn over weeks, and a stale snapshot would bias a fresh
// session's placement toward exits that are no longer representative. The
// owner chose a 90-day default with an "unlimited" opt-out -- see
// persistedProviderPriors.Retention, which is what getProviderPriors
// actually honors (a zero Retention skips the staleness check entirely),
// so a snapshot's own saved retention survives a later change to this
// constant.
const providerPriorsStaleAfter = 90 * 24 * time.Hour

// persistedProviderPriors is the on-disk form of the coarse per-provider
// routing memory (connect.ProviderPriors.Snapshot), stamped with the save
// time and the retention window in force at save time.
type persistedProviderPriors struct {
	SavedAt   time.Time                        `json:"saved_at"`
	Retention time.Duration                    `json:"retention"`
	Priors    map[string]connect.ProviderPrior `json:"priors"`
}

// getProviderPriors returns the persisted provider priors from the last
// session (nil if none, unreadable, malformed, or stale), used to seed
// connect.ProviderPriors so routing bias survives a restart. A zero
// Retention on the saved envelope means unlimited: the staleness check is
// skipped entirely.
func (self *LocalState) getProviderPriors() map[string]connect.ProviderPrior {
	path := filepath.Join(self.localStorageDir, ".provider_priors")
	priorsBytes, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var persisted persistedProviderPriors
	if err := json.Unmarshal(priorsBytes, &persisted); err != nil {
		return nil
	}
	// IsZero is a VALIDITY check on the envelope (was SavedAt even set?),
	// separate from and evaluated before the retention/age comparison below
	// -- it does not conflict with "Retention == 0 skips the staleness
	// check." Without it, syntactically valid but truncated/tampered JSON
	// missing saved_at reads as SavedAt's zero value, and with Retention
	// also 0 (unlimited) the staleness comparison never even runs, so
	// corrupt data would be trusted forever in exactly the configuration
	// meant to keep real data forever. Mirrors getDohServerScores's
	// `persisted.SavedAt.IsZero() || <stale>` guard.
	if persisted.SavedAt.IsZero() {
		return nil
	}
	if persisted.Retention != 0 && persisted.Retention < time.Since(persisted.SavedAt) {
		return nil
	}
	return persisted.Priors
}

// setProviderPriors persists the coarse per-provider routing memory
// (nil/empty removes), stamping the envelope with self.providerPriorsRetention
// (defaults to providerPriorsStaleAfter; 0 means unlimited).
func (self *LocalState) setProviderPriors(priors map[string]connect.ProviderPrior) error {
	path := filepath.Join(self.localStorageDir, ".provider_priors")
	if len(priors) == 0 {
		os.Remove(path)
		return nil
	}
	priorsBytes, err := json.Marshal(&persistedProviderPriors{
		SavedAt:   time.Now(),
		Retention: self.providerPriorsRetention,
		Priors:    priors,
	})
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, priorsBytes)
}

// localStatePriorsStore implements connect.PriorsStore by delegating to the
// provider-priors dot-file above, so a connect.ProviderPriors instance can
// persist across restarts. Mirrors localStateWindowIdentityStore's shape
// (see window_identity_store.go): a thin adapter holding just the LocalState
// it delegates to.
type localStatePriorsStore struct {
	localState *LocalState
}

func newLocalStatePriorsStore(localState *LocalState) *localStatePriorsStore {
	return &localStatePriorsStore{localState: localState}
}

func (self *localStatePriorsStore) Load() map[string]connect.ProviderPrior {
	return self.localState.getProviderPriors()
}

func (self *localStatePriorsStore) Save(priors map[string]connect.ProviderPrior) error {
	return self.localState.setProviderPriors(priors)
}

// var _ connect.PriorsStore = ... is a compile-time assertion that
// localStatePriorsStore satisfies connect.PriorsStore. Nothing in shipped
// code assigns this adapter to the interface yet (its consumer, the multi
// client wiring, lands in a later task), so without this line the compiler
// never checks the signatures line up -- only a manual read confirmed it
// here. Kept even though there is no other precedent for this pattern in
// the package, specifically because this implementation ships ahead of its
// consumer.
var _ connect.PriorsStore = (*localStatePriorsStore)(nil)

func (self *LocalState) GetDnsResolverSettings() *DnsResolverSettings {
	path := filepath.Join(self.localStorageDir, ".dns_resolver_settings")
	if dnsResolverSettingsBytes, err := os.ReadFile(path); err == nil {
		if dnsResolverSettings, err := decodeDnsResolverSettingsRecord(dnsResolverSettingsBytes); err == nil {
			return dnsResolverSettings
		}
	}
	return nil
}

// Dropped while the space is signed out (local_state_sign_in.go): a late
// write would become the next sign-in's default location.
func (self *LocalState) SetDefaultLocation(connectLocation *ConnectLocation) error {
	return self.writeSignedIn(func() error {
		return self.setLocationWithLock(localDefaultLocationFileName, connectLocation)
	})
}

func (self *LocalState) GetDefaultLocation() *ConnectLocation {
	path := filepath.Join(self.localStorageDir, ".default_location")
	if connectLocationBytes, err := os.ReadFile(path); err == nil {
		var connectLocation ConnectLocation
		if err := json.Unmarshal(connectLocationBytes, &connectLocation); err == nil {
			return &connectLocation
		}
	}
	return nil
}

func (self *LocalState) SetProvideSecretKeys(provideSecretKeyList *ProvideSecretKeyList) error {
	path := filepath.Join(self.localStorageDir, ".provide_secret_keys")
	if provideSecretKeyList == nil {
		os.Remove(path)
		return nil
	} else {
		provideSecretKeysBytes, err := json.Marshal(provideSecretKeyList)
		if err != nil {
			return err
		}
		return writeLocalStateFile(path, provideSecretKeysBytes)
	}
}

func (self *LocalState) GetProvideSecretKeys() *ProvideSecretKeyList {
	path := filepath.Join(self.localStorageDir, ".provide_secret_keys")
	if connectLocationBytes, err := os.ReadFile(path); err == nil {
		var provideSecretKeys ProvideSecretKeyList
		if err := json.Unmarshal(connectLocationBytes, &provideSecretKeys); err == nil {
			return &provideSecretKeys
		}
	}
	return nil
}

type deviceLocalKeyMaterialStorage struct {
	ClientKeySeed            []byte `json:"client_key_seed,omitempty"`
	ProvideTlsCertificatePem []byte `json:"provide_tls_certificate_pem,omitempty"`
	ProvideTlsPrivateKeyPem  []byte `json:"provide_tls_private_key_pem,omitempty"`
	// The network the identity was made for. Absent in a record written
	// before it was kept; an older sdk ignores it.
	NetworkId string `json:"network_id,omitempty"`
}

// The identity a stored record describes. A record that names no network
// belongs to the network whose credential this space holds when it is read:
// the identity was saved under that sign-in, and every sign-out since removed
// the record with the credential. `state` is that credential, nil when it
// could not be read, in which case the network stays unknown.
func storedDeviceLocalKeyMaterial(stored deviceLocalKeyMaterialStorage, state *persistedLocalAuthState) *DeviceLocalKeyMaterial {
	material := NewDeviceLocalKeyMaterial(
		stored.ClientKeySeed,
		stored.ProvideTlsCertificatePem,
		stored.ProvideTlsPrivateKeyPem,
	)
	if material.IsEmpty() {
		return nil
	}
	material.networkId = stored.NetworkId
	if material.networkId == "" && state != nil {
		material.networkId = byJwtNetworkId(state.ByClientJwt)
		if material.networkId == "" {
			material.networkId = byJwtNetworkId(state.ByJwt)
		}
	}
	return material
}

func (self *LocalState) SetDeviceLocalKeyMaterial(keyMaterial *DeviceLocalKeyMaterial) error {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.setDeviceLocalKeyMaterialWithLock(keyMaterial)
}

// Shares serialization with paired auth cleanup without recursive locking.
// The existing writer's file format, removal and replacement behavior remain.
func (self *LocalState) setDeviceLocalKeyMaterialWithLock(keyMaterial *DeviceLocalKeyMaterial) error {
	path := filepath.Join(self.localStorageDir, ".device_local_key_material")
	if keyMaterial == nil || keyMaterial.IsEmpty() {
		os.Remove(path)
		return nil
	}

	keyMaterialBytes, err := json.Marshal(deviceLocalKeyMaterialStorage{
		ClientKeySeed:            keyMaterial.GetClientKeySeed(),
		ProvideTlsCertificatePem: keyMaterial.GetProvideTlsCertificatePem(),
		ProvideTlsPrivateKeyPem:  keyMaterial.GetProvideTlsPrivateKeyPem(),
		NetworkId:                keyMaterial.networkId,
	})
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, keyMaterialBytes)
}

func (self *LocalState) GetDeviceLocalKeyMaterial() *DeviceLocalKeyMaterial {
	path := filepath.Join(self.localStorageDir, ".device_local_key_material")
	if keyMaterialBytes, err := os.ReadFile(path); err == nil {
		var keyMaterial deviceLocalKeyMaterialStorage
		if err := json.Unmarshal(keyMaterialBytes, &keyMaterial); err == nil {
			var state *persistedLocalAuthState
			if loaded, err := self.loadAuthState(); err == nil {
				state = &loaded
			}
			return storedDeviceLocalKeyMaterial(keyMaterial, state)
		}
	}
	return nil
}

func (self *LocalState) SetCanShowRatingDialog(canShowRatingDialog bool) error {
	path := filepath.Join(self.localStorageDir, ".can_show_rating_dialog")
	canShowRatingDialogBytes, err := json.Marshal(canShowRatingDialog)
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, canShowRatingDialogBytes)
}

func (self *LocalState) GetCanShowRatingDialog() bool {
	path := filepath.Join(self.localStorageDir, ".can_show_rating_dialog")
	if canShowRatingDialogBytes, err := os.ReadFile(path); err == nil {
		var canShowRatingDialog bool
		if err := json.Unmarshal(canShowRatingDialogBytes, &canShowRatingDialog); err == nil {
			return canShowRatingDialog
		}
	}
	return true
}

func (self *LocalState) SetIntroFunnelLastPrompted() error {

	now := time.Now()

	path := filepath.Join(self.localStorageDir, ".can_prompt_intro_funnel")
	lastPromptedBytes, err := json.Marshal(now)
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, lastPromptedBytes)
}

func (self *LocalState) SetCanPromptIntroFunnel(canPrompt bool) error {
	path := filepath.Join(self.localStorageDir, ".can_prompt_intro_funnel")
	canPromptBytes, err := json.Marshal(canPrompt)
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, canPromptBytes)
}

func (self *LocalState) GetCanPromptIntroFunnel() bool {
	path := filepath.Join(self.localStorageDir, ".can_prompt_intro_funnel")

	if intoFunnelTimeLastPromptedBytes, err := os.ReadFile(path); err == nil {
		var canPrompt bool
		if err := json.Unmarshal(intoFunnelTimeLastPromptedBytes, &canPrompt); err == nil {
			return canPrompt
		}

		var intoFunnelTimeLastPrompted time.Time
		if err := json.Unmarshal(intoFunnelTimeLastPromptedBytes, &intoFunnelTimeLastPrompted); err == nil {

			now := time.Now().UTC()

			timePassed := now.Sub(intoFunnelTimeLastPrompted)

			return timePassed.Hours() > 24*5

		}
	}
	return true
}

func (self *LocalState) SetCanRefer(canRefer bool) error {
	path := filepath.Join(self.localStorageDir, ".can_refer")
	canReferBytes, err := json.Marshal(canRefer)
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, canReferBytes)
}

func (self *LocalState) GetCanRefer() bool {
	path := filepath.Join(self.localStorageDir, ".can_refer")
	if canReferBytes, err := os.ReadFile(path); err == nil {
		var canRefer bool
		if err := json.Unmarshal(canReferBytes, &canRefer); err == nil {
			return canRefer
		}
	}
	return false
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) SetVpnInterfaceWhileOffline(vpnInterfaceWhileOffline bool) error {
	path := filepath.Join(self.localStorageDir, ".vpn_interface_while_offline")
	vpnInterfaceWhileOfflineBytes, err := json.Marshal(vpnInterfaceWhileOffline)
	if err != nil {
		return err
	}
	return self.writeSignedIn(func() error {
		return writeLocalStateFile(path, vpnInterfaceWhileOfflineBytes)
	})
}

func (self *LocalState) GetVpnInterfaceWhileOffline() bool {
	path := filepath.Join(self.localStorageDir, ".vpn_interface_while_offline")
	if vpnInterfaceWhileOfflineBytes, err := os.ReadFile(path); err == nil {
		var vpnInterfaceWhileOffline bool
		if err := json.Unmarshal(vpnInterfaceWhileOfflineBytes, &vpnInterfaceWhileOffline); err == nil {
			return vpnInterfaceWhileOffline
		}
	}
	return false
}

// Dropped while the space is signed out (local_state_sign_in.go): the apps
// save it after the device call, which can hold past a sign-out, and a late
// write would become the next sign-in's provide control mode. The record is
// saved with its default version (provideControlModeDefaultVersion), so the
// choice saved here is kept.
func (self *LocalState) SetProvideControlMode(mode ProvideControlMode) error {
	provideControlModeBytes, err := encodeProvideControlModeRecord(mode)
	if err != nil {
		return err
	}
	return self.writeSignedIn(func() error {
		return saveProvideControlModeRecord(provideControlModeBytes, func(name string, data []byte) error {
			return writeLocalStateFile(filepath.Join(self.localStorageDir, name), data)
		})
	})
}

// On the apple platforms an auto saved before the default version, which may
// be the old default carried along rather than a choice, reads as never
// (provideControlModeDefaultVersion).
func (self *LocalState) GetProvideControlMode() ProvideControlMode {
	path := filepath.Join(self.localStorageDir, provideControlModeFileName)
	if provideControlModeBytes, err := os.ReadFile(path); err == nil {
		var provideControlMode ProvideControlMode
		if err := json.Unmarshal(provideControlModeBytes, &provideControlMode); err == nil {
			return provideControlModeAsSaved(provideControlMode, self.provideControlModeDefaultVersion(), self.provideControlModeAutoCarried)
		}
	}
	// providing is opt-in: a user with no stored choice defaults to never
	return ProvideControlModeNever
}

// Dropped while the space is signed out, as SetProvideNetworkMode. An invalid
// profile is still refused with its error. nil removes the saved profile, so
// the default profile reads back (GetPerformanceProfile). The record carries
// the post-quantum default version (performanceProfileRecord), so the choice
// saved here is kept.
func (self *LocalState) SetPerformanceProfile(profile *PerformanceProfile) error {
	_, err := self.savePerformanceProfile(func() *PerformanceProfile {
		return profile
	})
	return err
}

// Saves the profile buildWithLock returns, called with authStateLock held, and
// returns it. The listeners hear of an actual change, with no lock held.
func (self *LocalState) savePerformanceProfile(buildWithLock func() *PerformanceProfile) (*PerformanceProfile, error) {
	profile, changed, err := func() (*PerformanceProfile, bool, error) {
		self.authStateLock.Lock()
		defer self.authStateLock.Unlock()
		profile := buildWithLock()
		changed, err := self.savePerformanceProfileWithLock(profile)
		return profile, changed, err
	}()
	if changed {
		for _, listener := range self.performanceProfileListeners.Get() {
			connect.HandleError(listener)
		}
	}
	return profile, err
}

// Whether the saved profile changed. The record is replaced whole, as the
// device's own save of it, so a process that ends in the middle leaves the one
// before. The caller holds authStateLock.
func (self *LocalState) savePerformanceProfileWithLock(profile *PerformanceProfile) (bool, error) {
	var profileBytes []byte
	if profile != nil {
		// a profile the device would refuse is not saved; the saved profile
		// stays as it was
		if err := validatePerformanceProfile(profile); err != nil {
			return false, localStorageStageError("invalid performance-profile", err)
		}
		var err error
		profileBytes, err = encodePerformanceProfileRecord(profile)
		if err != nil {
			return false, err
		}
	}
	if self.signedOut {
		return false, nil
	}
	currentBytes, readErr := os.ReadFile(filepath.Join(self.localStorageDir, performanceProfileFileName))
	saved := readErr == nil
	// App view models reconstruct equivalent value objects while
	// resuming. Avoid an identical filesystem write independently of
	// the live-device no-op guards; exact JSON equality preserves the
	// caller's persisted representation while removing needless flash
	// I/O.
	if saved && profile != nil && bytes.Equal(currentBytes, profileBytes) {
		return false, nil
	}
	if err := self.writePreferenceBytesWithLock(performanceProfileFileName, profileBytes); err != nil {
		return false, err
	}
	return saved || profile != nil, nil
}

// The saved profile, an older sdk's with the post-quantum default applied
// (decodePerformanceProfileRecord). With no saved profile, a new install or
// after sign-out, or an unreadable one, the default profile
// (DefaultPerformanceProfile). Never nil.
func (self *LocalState) GetPerformanceProfile() *PerformanceProfile {
	path := filepath.Join(self.localStorageDir, performanceProfileFileName)
	if performanceProfileBytes, err := os.ReadFile(path); err == nil {
		if performanceProfile, err := decodePerformanceProfileRecord(performanceProfileBytes); err == nil {
			return performanceProfile
		}
	}
	return DefaultPerformanceProfile()
}

// SetRoutingTier persists the RoutingTier dial (see routing_tier.go), the
// same shape as SetPerformanceProfile: a plain JSON-encoded value in its own
// dotfile under the local storage dir. Stored as a bare int, matching the
// gomobile-safe type SetRoutingTier takes on DeviceLocal.
func (self *LocalState) SetRoutingTier(tier int) error {
	path := filepath.Join(self.localStorageDir, ".routing_tier")
	tierBytes, err := json.Marshal(tier)
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, tierBytes)
}

// GetRoutingTier reads back the persisted tier. Unset or unreadable (fresh
// install, corrupt file) both read as RoutingTierOff -- the fail-safe
// default that matches RoutingTier's zero value.
func (self *LocalState) GetRoutingTier() int {
	path := filepath.Join(self.localStorageDir, ".routing_tier")
	if tierBytes, err := os.ReadFile(path); err == nil {
		var tier int
		if err := json.Unmarshal(tierBytes, &tier); err == nil {
			return tier
		}
	}
	return int(RoutingTierOff)
}

func (self *LocalState) SetAllowForeground(allowForeground bool) error {
	path := filepath.Join(self.localStorageDir, ".allow_foreground")
	allowForegroundBytes, err := json.Marshal(allowForeground)
	if err != nil {
		return err
	}
	return writeLocalStateFile(path, allowForegroundBytes)
}

func (self *LocalState) GetAllowForeground() bool {
	path := filepath.Join(self.localStorageDir, ".allow_foreground")
	if allowForegroundBytes, err := os.ReadFile(path); err == nil {
		var allowForeground bool
		if err := json.Unmarshal(allowForegroundBytes, &allowForeground); err == nil {
			return allowForeground
		}
	}
	return false
}

// clears all auth tokens
//
// This also wipes .provider_priors (the whole localStorageDir goes but the
// device-level extender files, keptAcrossSignOut), so a logout drops the
// persisted routing memory along with everything else per-space -- no
// separate deletion needed here.
func (self *LocalState) Logout() error {
	err := func() error {
		self.authStateLock.Lock()
		defer self.authStateLock.Unlock()
		return self.logoutWithLock()
	}()
	// the account's settings went with the account
	self.accountSettingsRemoved()
	return err
}

// Tells this process's listeners of the account's settings that a sign-out
// removed them. Called with no lock held, after the removal.
func (self *LocalState) accountSettingsRemoved() {
	self.alwaysUseExtendersStored()
	self.advancedProviderSettingsChanged()
}

// Preserves explicit logout's deliberately destructive whole-store semantics,
// but for the extender state (keptAcrossSignOut).
func (self *LocalState) logoutWithLock() error {
	self.deviceAuthOwner = nil
	self.deviceAuthGeneration += 1
	return self.removeAccountStateWithLock()
}

// The lag.dev measurement key the provider extender role keeps beside the
// extender identity (lag.dev/PLAN.md C4). The name is connect/extender's
// ExtenderMeasurementKeyFileName, spelled out here because this file is in
// every build and the mobile builds carry no connect/extender.
const extenderMeasurementKeyFileName = "extender-measurement-key.pem"

const sidecarLeftFileName = ".sidecar_left"

const sidecarDeletedFileName = ".sidecar_deleted_networks"

// What a sign-out keeps of a space's local state: all of the extender state
// (owner, 2026-10-05: a sign-out leaves extender state alone, including what
// was entered under the old account; local accounts on a device are trusted to
// a degree, and Account > Extenders has its own reset). That is the extender
// directory (.extenders: the operator's signed records and revocations, each
// address's holds and failure history, imported share codes, the operator's
// last country), the gossip role (.extender_gossip_mode), the extender
// identity (.extender_key) and the keys made for the networks it is not
// registered to (.extender_network_keys, EXTENDER.md C2c), so a device that
// goes back to an account presents that account's key again, with its
// history, the provider extender setting (.provide_extender),
// whose in-memory copy therefore stays true, the lag.dev measurements setting
// (.measurements_enabled), likewise, and the lag.dev measurement key
// (extender-measurement-key.pem). The measurement certificate is named by the
// extender's id, which the kept identity keeps, so a new key after a sign-out
// would only have the operator issue the same name again. Manual extender
// hosts and the private extender live in the space's values, which a sign-out
// never touches. The accepted seed bundles and their sequence floors
// (.extender_seeds, extender_seed_store.go) are extender state too.
//
// Also the app's appearance (.appearance, local_state_appearance.go): a
// device-level display preference that identifies nobody, which the sign-in
// screens draw with.
//
// And that this app once held an ur of its own on a Mac (.sidecar_left,
// sidecar_left_data_ur.go), which says neither whose nor of what network: the
// signed-out app asks that ur what is left only where it ever had one.
//
// And the purchases that are under way (.kept_purchase.*,
// local_state_kept_purchases.go): one that may have charged is not sold again
// after the next sign-in. Each is its person's alone.
//
// And which networks were deleted while this computer still has something of
// them (sidecar_desktop_host_deleted.go), whose erase follows the sign-out.
func keptAcrossSignOut(name string) bool {
	if strings.HasPrefix(name, keptPurchaseFilePrefix) {
		return true
	}
	switch name {
	case appearanceFileName,
		extenderStoreFileName,
		extenderSeedStoreFileName,
		extenderGossipModeFileName,
		extenderKeyFileName,
		extenderNetworkKeysFileName,
		provideExtenderFileName,
		measurementsEnabledFileName,
		extenderMeasurementKeyFileName,
		sidecarLeftFileName,
		sidecarDeletedFileName:
		return true
	default:
		return false
	}
}

// Removes every entry of the storage directory but the ones a sign-out keeps,
// and leaves the directory in place. A directory that cannot be listed is
// removed whole, as before, kept files included: they are a cache. This is a
// sign-out, so it first closes the sign-in fence (local_state_sign_in.go). A
// sealed .auth_state's key goes from the app's keystore once the file is gone
// (local_state_seal.go). Called with authStateLock held.
func (self *LocalState) removeAccountStateWithLock() error {
	self.signOutWithLock()
	sealKeyId := self.sealedAuthStateKeyIdLocked()
	defer self.deleteAuthStateSealKeyLocked(sealKeyId)
	entries, err := os.ReadDir(self.localStorageDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(
			os.RemoveAll(self.localStorageDir),
			os.MkdirAll(self.localStorageDir, LocalStorageDirectoryPermissions),
		)
	}
	var removeErr error
	for _, entry := range entries {
		if keptAcrossSignOut(entry.Name()) {
			continue
		}
		removeErr = errors.Join(removeErr, os.RemoveAll(filepath.Join(self.localStorageDir, entry.Name())))
	}
	return errors.Join(removeErr, os.MkdirAll(self.localStorageDir, LocalStorageDirectoryPermissions))
}

func (self *LocalState) Close() {
	self.cancel()
}

type CommitCallback interface {
	Complete(success bool)
}

type singleResultCallback[R any] interface {
	Result(result R, ok bool)
}

type GetByJwtCallback interface {
	singleResultCallback[string]
}

type ParseByJwtCallback interface {
	singleResultCallback[*ByJwt]
}

type GetByClientJwtCallback interface {
	singleResultCallback[string]
}

type GetInstanceIdCallback interface {
	singleResultCallback[*Id]
}

type AsyncLocalState struct {
	ctx    context.Context
	cancel context.CancelFunc

	localState *LocalState

	jobs chan *job
	done chan struct{}

	stateLock  sync.Mutex
	closed     bool
	admissions sync.WaitGroup
	closeOnce  sync.Once
}

func NewAsyncLocalState(localStorageHome string) *AsyncLocalState {
	return newAsyncLocalState(localStorageHome, localAuthSettings{})
}

// An async local state whose .auth_state follows authSettings
// (local_state_seal.go): a network space's, from its values and its manager's
// sealer.
func newAsyncLocalState(localStorageHome string, authSettings localAuthSettings) *AsyncLocalState {
	cancelCtx, cancel := context.WithCancel(context.Background())

	localState := newLocalStateWithAuthSettings(cancelCtx, localStorageHome, authSettings)

	asyncLocalState := &AsyncLocalState{
		ctx:        cancelCtx,
		cancel:     cancel,
		localState: localState,
		jobs:       make(chan *job, AsyncQueueSize),
		done:       make(chan struct{}),
	}
	go connect.HandleError(asyncLocalState.run)

	return asyncLocalState
}

func (self *AsyncLocalState) run() {
	defer func() {
		self.stop()
		self.admissions.Wait()
		for {
			select {
			case job := <-self.jobs:
				completeCommitCallbacks(job.callbacks, false)
			default:
				close(self.done)
				return
			}
		}
	}()
	for {
		select {
		case <-self.ctx.Done():
			return
		case job, ok := <-self.jobs:
			if !ok {
				return
			}
			func() {
				defer func() {
					if err := recover(); err != nil {
						for _, callback := range job.callbacks {
							callback.Complete(false)
						}
					}
				}()
				err := job.work()
				for _, callback := range job.callbacks {
					success := err == nil
					callback.Complete(success)
				}
			}()
		}
	}
}

func (self *AsyncLocalState) serialAsync(work func() error, callbacks ...CommitCallback) {
	job := &job{
		work:      work,
		callbacks: callbacks,
	}
	self.stateLock.Lock()
	if self.closed {
		self.stateLock.Unlock()
		completeCommitCallbacks(callbacks, false)
		return
	}
	self.admissions.Add(1)
	self.stateLock.Unlock()
	defer self.admissions.Done()

	select {
	case <-self.ctx.Done():
		completeCommitCallbacks(callbacks, false)
	case self.jobs <- job:
	}
}

func completeCommitCallbacks(callbacks []CommitCallback, success bool) {
	for _, callback := range callbacks {
		callback.Complete(success)
	}
}

// get the sync local state
func (self *AsyncLocalState) GetLocalState() *LocalState {
	return self.localState
}

func (self *AsyncLocalState) GetByJwt(callback GetByJwtCallback) {
	self.serialAsync(func() error {
		byJwt := self.localState.GetByJwt()
		callback.Result(byJwt, byJwt != "")
		return nil
	})
}

func (self *AsyncLocalState) ParseByJwt(callback ParseByJwtCallback) {
	self.serialAsync(func() error {
		byJwt, err := self.localState.ParseByJwt()
		if err == nil {
			callback.Result(byJwt, true)
		} else {
			callback.Result(nil, false)
		}
		return nil
	})
}

// clears the clientjwt and instanceid if differnet
func (self *AsyncLocalState) SetByJwt(byJwt string, callback CommitCallback) {
	self.serialAsync(func() error {
		return self.localState.SetByJwt(byJwt)
	}, callback)
}

func (self *AsyncLocalState) GetByClientJwt(callback GetByClientJwtCallback) {
	self.serialAsync(func() error {
		byClientJwt := self.localState.GetByClientJwt()
		callback.Result(byClientJwt, byClientJwt != "")
		return nil
	})
}

func (self *AsyncLocalState) SetByClientJwt(byClientJwt string, callback CommitCallback) {
	self.serialAsync(func() error {
		return self.localState.SetByClientJwt(byClientJwt)
	}, callback)
}

func (self *AsyncLocalState) GetInstanceId(callback GetInstanceIdCallback) {
	self.serialAsync(func() error {
		instanceId := self.localState.GetInstanceId()
		callback.Result(instanceId, instanceId != nil)
		return nil
	})
}

func (self *AsyncLocalState) Logout(callback CommitCallback) {
	self.serialAsync(func() error {
		return self.localState.Logout()
	}, callback)
}

func (self *AsyncLocalState) Close() {
	self.stop()
}

func (self *AsyncLocalState) stop() {
	self.closeOnce.Do(func() {
		self.stateLock.Lock()
		self.closed = true
		self.stateLock.Unlock()
		self.cancel()
	})
}

// Joins the local-state worker after rejecting new jobs. Callbacks running on
// that worker must use Close instead so they do not wait for themselves.
//
//gomobile:noexport
func (self *AsyncLocalState) CloseAndWait(ctx context.Context) error {
	self.Close()
	select {
	case <-self.done:
		return nil
	default:
	}
	select {
	case <-self.done:
		return nil
	case <-ctx.Done():
		select {
		case <-self.done:
			return nil
		default:
			return ctx.Err()
		}
	}
}

type job struct {
	work      func() error
	callbacks []CommitCallback
}
