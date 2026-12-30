//go:build !sidecar_page

package sdk

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// local_state_extender.go — the persisted extender state (EXTENDER.md E1, D5,
// E7, F3).
//
// Five dot files, all following the shape of the other local-state files: the
// directory envelope, written by connect through the store adapter below, the
// latest reset the directory has applied, the gossip mode the user chose, the
// identity key, and the provider extender setting the user chose.
//
// The directory is a cache. Every read failure -- missing, unreadable, corrupt
// -- reads as no directory at all, and the client rediscovers, so nothing here
// can keep a launch from succeeding.

// The serialized extender directory (E1).
const extenderStoreFileName = ".extenders"

// The persisted gossip role override (D5).
const extenderGossipModeFileName = ".extender_gossip_mode"

// The latest reset the directory above has applied (E7).
const extenderResetIdFileName = ".extender_reset_id"

// The id of the latest reset the stored directory has applied, empty when it
// has applied none or the file cannot be read: a reset the values bring is
// then applied again, which costs a rediscovery and nothing else.
func (self *LocalState) getExtenderResetId() string {
	path := filepath.Join(self.localStorageDir, extenderResetIdFileName)
	resetIdBytes, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(resetIdBytes))
}

// Records the latest reset the stored directory has applied. Never written by
// a process whose extender store is read-only (K5), for the reason the store
// is not: the file sits beside the directory it describes, and only the
// process that writes the directory may say what it has applied.
func (self *LocalState) setExtenderResetId(resetId string) error {
	if GetExtenderStoreReadOnly() {
		return nil
	}
	path := filepath.Join(self.localStorageDir, extenderResetIdFileName)
	return os.WriteFile(path, []byte(resetId), LocalStorageFilePermissions)
}

// The stored directory envelope, or nil when there is none.
func (self *LocalState) getExtenders() ([]byte, error) {
	path := filepath.Join(self.localStorageDir, extenderStoreFileName)
	stateBytes, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return stateBytes, nil
}

// Replaces the stored directory envelope. Empty removes the file, so a cleared
// directory does not leave stale entries behind for the next launch.
func (self *LocalState) setExtenders(stateBytes []byte) error {
	path := filepath.Join(self.localStorageDir, extenderStoreFileName)
	if len(stateBytes) == 0 {
		os.Remove(path)
		return nil
	}
	return os.WriteFile(path, stateBytes, LocalStorageFilePermissions)
}

// The prefix of the temporary file a streamed write of the directory envelope
// goes to before it replaces `.extenders` (setExtendersStream).
const extenderStoreTempFilePrefix = extenderStoreFileName + ".tmp-"

// Replaces the stored directory envelope with what `write` writes, atomically:
// `write` writes a temporary file beside it, private to this user, which is
// synced and renamed over `.extenders` only once `write` has returned nil. A
// write that fails, or a process killed mid-write -- the iOS packet tunnel
// extension under jetsam -- leaves the previous envelope whole, where
// os.WriteFile had already truncated it. A failed write removes its temporary
// file; one a killed write left behind is removed by a later write once it is
// older than `staleTempTimeout`, which no write in flight ever is. An envelope
// of no bytes removes the file, as setExtenders does.
func (self *LocalState) setExtendersStream(write func(io.Writer) error, staleTempTimeout time.Duration) error {
	path := filepath.Join(self.localStorageDir, extenderStoreFileName)
	if matches, err := filepath.Glob(filepath.Join(self.localStorageDir, extenderStoreTempFilePrefix+"*")); err == nil {
		staleBefore := time.Now().Add(-staleTempTimeout)
		for _, match := range matches {
			if info, err := os.Lstat(match); err == nil && info.Mode().IsRegular() && info.ModTime().Before(staleBefore) {
				os.Remove(match)
			}
		}
	}
	temp, err := os.CreateTemp(self.localStorageDir, extenderStoreTempFilePrefix+"*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	renamed := false
	defer func() {
		temp.Close()
		if !renamed {
			os.Remove(tempPath)
		}
	}()
	if err := temp.Chmod(LocalStorageFilePermissions); err != nil {
		return err
	}
	if err := write(temp); err != nil {
		return err
	}
	info, err := temp.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		os.Remove(path)
		return nil
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	renamed = true
	// the directory sync makes the rename itself durable; a directory handle
	// cannot be synced on Windows, and the rename has committed either way, so
	// it is best effort (writeAuthStateLocked)
	if runtime.GOOS != "windows" {
		if directory, err := os.Open(self.localStorageDir); err == nil {
			directory.Sync()
			directory.Close()
		}
	}
	return nil
}

// The persisted gossip mode. Unset, unreadable or unknown all read as auto,
// which is the mode that lets the platform rule decide (D5).
//
// Deprecated: the sdk chooses by itself from the next module path on, which
// removes this.
func (self *LocalState) GetExtenderGossipMode() string {
	path := filepath.Join(self.localStorageDir, extenderGossipModeFileName)
	modeBytes, err := os.ReadFile(path)
	if err != nil {
		return ExtenderGossipModeAuto
	}
	return NormalExtenderGossipMode(string(modeBytes))
}

// Persists the gossip mode. An unknown value is stored as auto rather than
// refused, so a newer app's mode degrades to the platform rule here instead of
// leaving the previous mode in force.
//
// Deprecated: the sdk chooses by itself from the next module path on, which
// removes this.
func (self *LocalState) SetExtenderGossipMode(mode string) error {
	path := filepath.Join(self.localStorageDir, extenderGossipModeFileName)
	return os.WriteFile(
		path,
		[]byte(NormalExtenderGossipMode(mode)),
		LocalStorageFilePermissions,
	)
}

// The provider extender setting (F3, G1). A file that is not there is a
// provider that has never been asked, and the device default applies
// (DeviceLocalSettings.DefaultProvideExtender, on unless the embedder turned
// it off).
const provideExtenderFileName = ".provide_extender"

// The persisted provider extender setting. A space that stores none reads as
// on, the sdk default of F3. A device reads the stored value itself instead,
// so that its own default applies where there is none, which is what
// DeviceLocal.GetProvideExtender answers.
func (self *LocalState) GetProvideExtender() bool {
	if provideExtender, stored := self.getStoredProvideExtender(); stored {
		return provideExtender
	}
	return true
}

// The stored provider extender setting, and whether the space stores one at
// all.
//
// Read from its file once and cached after. There is one LocalState per space
// and every writer goes through SetProvideExtender, so the cache is the setting
// for the life of the process, shared by every device on the space (the miner
// swarm runs many), and the status, which reads it on every derivation, never
// touches the disk (N4).
func (self *LocalState) getStoredProvideExtender() (provideExtender bool, stored bool) {
	self.provideExtenderLock.Lock()
	defer self.provideExtenderLock.Unlock()
	if !self.provideExtenderLoaded {
		self.provideExtender, self.provideExtenderStored = self.readProvideExtender()
		self.provideExtenderLoaded = true
	}
	return self.provideExtender, self.provideExtenderStored
}

// Only an explicit true or false is a stored value. A missing, unreadable or
// corrupt file stores none, so the device default applies rather than a value
// nobody chose: a corrupt file never silently opts a provider out of a default
// that is on, nor in where the embedder's default is off.
func (self *LocalState) readProvideExtender() (provideExtender bool, stored bool) {
	path := filepath.Join(self.localStorageDir, provideExtenderFileName)
	stateBytes, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(string(stateBytes)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// Persists the provider extender setting. The cache takes the value whether or
// not the write succeeds, so the setting applies for the session either way,
// and the write error is returned for the caller to log, as the device does.
func (self *LocalState) SetProvideExtender(provideExtender bool) error {
	self.provideExtenderLock.Lock()
	defer self.provideExtenderLock.Unlock()
	self.provideExtender = provideExtender
	self.provideExtenderStored = true
	self.provideExtenderLoaded = true

	path := filepath.Join(self.localStorageDir, provideExtenderFileName)
	value := "false"
	if provideExtender {
		value = "true"
	}
	return os.WriteFile(path, []byte(value), LocalStorageFilePermissions)
}

// The provider extender's router port mapping setting (connect EXTENDER.md S10):
// whether the role asks the router to forward its ports to this device. A file
// that is not there is a user who never set it, and the device default applies
// (DeviceLocalSettings.DefaultProvideExtenderPortMapping, off on every app and
// on in the sn miner).
const provideExtenderPortMappingFileName = ".provide_extender_port_mapping"

// The stored port mapping setting, and whether the space stores one at all.
// Read from its file once and cached after, as the provider extender setting
// is: every writer goes through setProvideExtenderPortMapping. Only an explicit
// true or false is a stored value, so a missing, unreadable or corrupt file
// never opens a port on the router that nobody chose to.
func (self *LocalState) getStoredProvideExtenderPortMapping() (portMapping bool, stored bool) {
	self.provideExtenderPortMappingLock.Lock()
	defer self.provideExtenderPortMappingLock.Unlock()
	if !self.provideExtenderPortMappingLoaded {
		self.provideExtenderPortMapping, self.provideExtenderPortMappingStored = func() (bool, bool) {
			stateBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, provideExtenderPortMappingFileName))
			if err != nil {
				return false, false
			}
			switch strings.TrimSpace(string(stateBytes)) {
			case "true":
				return true, true
			case "false":
				return false, true
			default:
				return false, false
			}
		}()
		self.provideExtenderPortMappingLoaded = true
	}
	return self.provideExtenderPortMapping, self.provideExtenderPortMappingStored
}

// Persists the port mapping setting. The cache takes the value whether or not
// the write succeeds, so the setting applies for the session either way, and
// the write error is returned for the caller to log.
func (self *LocalState) setProvideExtenderPortMapping(portMapping bool) error {
	self.provideExtenderPortMappingLock.Lock()
	defer self.provideExtenderPortMappingLock.Unlock()
	self.provideExtenderPortMapping = portMapping
	self.provideExtenderPortMappingStored = true
	self.provideExtenderPortMappingLoaded = true

	path := filepath.Join(self.localStorageDir, provideExtenderPortMappingFileName)
	value := "false"
	if portMapping {
		value = "true"
	}
	return os.WriteFile(path, []byte(value), LocalStorageFilePermissions)
}

// The persisted router port mapping setting: the stored value, else off, which
// is every app's default. A device reads the stored value itself instead
// (DeviceLocal.GetProvideExtenderPortMapping), so that its own default -- on in
// the sn miner -- applies where there is none. This is what a host's service
// reads while no device runs on the space, as the windows and linux services
// read the measurements setting.
func (self *LocalState) GetProvideExtenderPortMapping() bool {
	if portMapping, stored := self.getStoredProvideExtenderPortMapping(); stored {
		return portMapping
	}
	return false
}

// Persists the router port mapping setting for the space, which a device on it
// reads as its role starts (DeviceLocal.GetProvideExtenderPortMapping): what a
// host's service writes while no device runs, so the user's choice is never
// dropped. A running device takes a change through its own setter instead,
// which also replaces its role. The cache takes the value whether or not the
// write succeeds, and the write error is returned for the caller to log.
func (self *LocalState) SetProvideExtenderPortMapping(portMapping bool) error {
	return self.setProvideExtenderPortMapping(portMapping)
}

// The lag.dev measurements setting (lag.dev/PLAN.md C4, decision 18): whether
// the provider extender role serves the measurement API. A file that is not
// there is an owner that never opted out, and measurement is on.
const measurementsEnabledFileName = ".measurements_enabled"

// The persisted measurements setting: on unless the owner opted out.
func (self *LocalState) GetMeasurementsEnabled() bool {
	if measurementsEnabled, stored := self.getStoredMeasurementsEnabled(); stored {
		return measurementsEnabled
	}
	return true
}

// The stored measurements setting, and whether the space stores one at all.
// Read from its file once and cached after, as the provider extender setting
// is: every writer goes through SetMeasurementsEnabled.
func (self *LocalState) getStoredMeasurementsEnabled() (measurementsEnabled bool, stored bool) {
	self.measurementsEnabledLock.Lock()
	defer self.measurementsEnabledLock.Unlock()
	if !self.measurementsEnabledLoaded {
		self.measurementsEnabled, self.measurementsEnabledStored = self.readMeasurementsEnabled()
		self.measurementsEnabledLoaded = true
	}
	return self.measurementsEnabled, self.measurementsEnabledStored
}

// Only an explicit true or false is a stored value. A missing, unreadable or
// corrupt file stores none, so measurement stays on rather than off by an
// accident nobody chose.
func (self *LocalState) readMeasurementsEnabled() (measurementsEnabled bool, stored bool) {
	path := filepath.Join(self.localStorageDir, measurementsEnabledFileName)
	stateBytes, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	switch strings.TrimSpace(string(stateBytes)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// When the measurements setting was last set, by its file's modification
// time: SetMeasurementsEnabled is the file's only writer. False when there is
// no file to tell by.
func (self *LocalState) measurementsEnabledChangeTime() (time.Time, bool) {
	info, err := os.Stat(filepath.Join(self.localStorageDir, measurementsEnabledFileName))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// Persists the measurements setting. The cache takes the value whether or not
// the write succeeds, so the setting applies for the session either way, and
// the write error is returned for the caller to log.
func (self *LocalState) SetMeasurementsEnabled(measurementsEnabled bool) error {
	self.measurementsEnabledLock.Lock()
	defer self.measurementsEnabledLock.Unlock()
	self.measurementsEnabled = measurementsEnabled
	self.measurementsEnabledStored = true
	self.measurementsEnabledLoaded = true

	path := filepath.Join(self.localStorageDir, measurementsEnabledFileName)
	value := "false"
	if measurementsEnabled {
		value = "true"
	}
	return os.WriteFile(path, []byte(value), LocalStorageFilePermissions)
}

// NormalExtenderGossipMode maps any input to one of the three modes (D5).
//
// Deprecated: removed with the next module path.
func NormalExtenderGossipMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ExtenderGossipModeFeed:
		return ExtenderGossipModeFeed
	case ExtenderGossipModeMember:
		return ExtenderGossipModeMember
	default:
		return ExtenderGossipModeAuto
	}
}

// extenderStoreReadOnly is the process-wide read-only switch of K5. Two
// processes on ios share one app group directory and therefore one
// `.extenders` file: the packet tunnel extension, whose directory carries the
// dials that matter, and the app, which keeps its own directory for api dials.
// Both loading it is right -- the app starts warm -- but both writing it means
// two coalescing save loops overwriting each other's state, so the app process
// sets this and only the extension writes.
//
// Process-wide rather than per space or per manager because it is a property
// of the process, not of a space: the app builds its manager from the shared
// path and every space under it is the same read-only case. The default is
// read-write, so every other platform, and the extension itself, is unchanged.
var extenderStoreReadOnly atomic.Bool

// SetExtenderStoreReadOnly makes this process load the shared extender
// directory file but never write it (K5). The ios app process sets it before
// building its NetworkSpaceManager; nothing else should.
func SetExtenderStoreReadOnly(readOnly bool) {
	extenderStoreReadOnly.Store(readOnly)
}

// GetExtenderStoreReadOnly reports the switch above.
func GetExtenderStoreReadOnly() bool {
	return extenderStoreReadOnly.Load()
}

// localStateExtenderStore implements connect.ExtenderDirectoryStreamStore over
// the dot file above, so a connect.ExtenderDirectory persists across restarts.
// A directory writes it through SaveStream, which holds no copy of the
// envelope and replaces the file atomically; Save stays for a caller that has
// the bytes. Mirrors localStatePriorsStore's shape.
type localStateExtenderStore struct {
	localState *LocalState
	settings   *localStateExtenderStoreSettings
}

type localStateExtenderStoreSettings struct {
	// A temporary file of a streamed write older than this is one a write that
	// never finished left behind -- a process killed mid-write -- and the next
	// write removes it (setExtendersStream). A write in flight lasts at most
	// seconds; the default, an hour, is the age at which the auth state's
	// temporary files are judged stale too (cleanupAuthStateTempsLocked).
	// <= 0 removes every temporary file the next write finds.
	StaleTempTimeout time.Duration
}

func defaultLocalStateExtenderStoreSettings() *localStateExtenderStoreSettings {
	return &localStateExtenderStoreSettings{
		StaleTempTimeout: time.Hour,
	}
}

func newLocalStateExtenderStore(localState *LocalState) *localStateExtenderStore {
	return &localStateExtenderStore{
		localState: localState,
		settings:   defaultLocalStateExtenderStoreSettings(),
	}
}

// The directory writes the store as a stream when it can (connect's
// ExtenderDirectoryStreamStore), so this checks the signature where nothing
// else would.
var _ connect.ExtenderDirectoryStreamStore = (*localStateExtenderStore)(nil)

func (self *localStateExtenderStore) Load() ([]byte, error) {
	return self.localState.getExtenders()
}

// The switch is read at each save rather than captured at construction, so a
// process that sets it after building a space still never writes -- and so a
// test can put it back without rebuilding anything.
func (self *localStateExtenderStore) Save(stateBytes []byte) error {
	if GetExtenderStoreReadOnly() {
		return nil
	}
	return self.localState.setExtenders(stateBytes)
}

// What the directory writes each save through: the envelope streamed into a
// temporary file that replaces `.extenders` only whole (setExtendersStream).
// A read-only process writes nothing and calls nothing, as Save.
func (self *localStateExtenderStore) SaveStream(write func(io.Writer) error) error {
	if GetExtenderStoreReadOnly() {
		return nil
	}
	return self.localState.setExtendersStream(write, self.settings.StaleTempTimeout)
}

// The persisted extender identity key (B1). Phase 6 reuses the same file as
// the provider's extender identity, so a provider that becomes an extender
// keeps the mesh peer id it already had.
const extenderKeyFileName = ".extender_key"

// The provider extender role's saved activations (NetworkSpace.extenderActivationsFile).
const extenderActivationsFileName = ".extender_activations"

// The stored key document.
type extenderKeyState struct {
	SeedHex string `json:"seed_hex"`
}

// GetOrCreateExtenderKeySeed returns the persisted ed25519 seed, creating it on
// first use (B1). A file that is missing, unreadable or not a seed is replaced
// rather than failing: the identity is a convenience, and an install that
// cannot read its own key is better off with a new one than with none.
func (self *LocalState) GetOrCreateExtenderKeySeed() ([]byte, error) {
	path := filepath.Join(self.localStorageDir, extenderKeyFileName)
	if stateBytes, err := os.ReadFile(path); err == nil {
		keyState := &extenderKeyState{}
		if err := json.Unmarshal(stateBytes, keyState); err == nil {
			if seed, err := connect.ParseExtenderKeySeedHex(keyState.SeedHex); err == nil {
				return seed, nil
			}
		}
	}
	seed, err := connect.NewExtenderKeySeed()
	if err != nil {
		return nil, err
	}
	stateBytes, err := json.Marshal(&extenderKeyState{
		SeedHex: connect.ExtenderKeySeedHex(seed),
	})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, stateBytes, LocalStorageFilePermissions); err != nil {
		return nil, err
	}
	return seed, nil
}

// The extender identity keys this installation made for a network that
// `.extender_key` is registered to another network for (EXTENDER.md C2c, B1):
// at most one per network, made when the operator refused the key the network
// ran under as another network's. `.extender_key` stays as it was, so a device
// that goes back to the account that holds it presents it again, with its
// history; a network with no key here runs under `.extender_key`. Kept across a
// sign-out with `.extender_key` (keptAcrossSignOut).
const extenderNetworkKeysFileName = ".extender_network_keys"

// The stored document of the network keys, by network id.
type extenderNetworkKeysState struct {
	Networks map[string]*extenderNetworkKeyState `json:"networks"`
}

type extenderNetworkKeyState struct {
	SeedHex string `json:"seed_hex"`
	// when the key was made, which is how often a network's key is replaced
	// is bounded (NetworkSpace.renewExtenderKeyForNetwork)
	CreateTime time.Time `json:"create_time"`
}

// The key this installation made for a network, and when, ok false when it
// made none or the file cannot be read: the network then runs under
// `.extender_key`, as it did before it had a key of its own.
func (self *LocalState) getExtenderNetworkKeySeed(networkId connect.Id) (seed []byte, createTime time.Time, ok bool) {
	self.extenderNetworkKeysLock.Lock()
	defer self.extenderNetworkKeysLock.Unlock()
	keyState := self.extenderNetworkKeysWithLock().Networks[networkId.String()]
	if keyState == nil {
		return nil, time.Time{}, false
	}
	seed, err := connect.ParseExtenderKeySeedHex(keyState.SeedHex)
	if err != nil {
		return nil, time.Time{}, false
	}
	return seed, keyState.CreateTime, true
}

// Stores the key made for a network in place of any it had. The document is
// written whole to a file beside it and renamed over it, so a read in another
// process never sees half of it.
func (self *LocalState) setExtenderNetworkKeySeed(networkId connect.Id, seed []byte, createTime time.Time) error {
	if _, err := connect.ExtenderPublicKeyFromSeed(seed); err != nil {
		return err
	}
	self.extenderNetworkKeysLock.Lock()
	defer self.extenderNetworkKeysLock.Unlock()
	keysState := self.extenderNetworkKeysWithLock()
	keysState.Networks[networkId.String()] = &extenderNetworkKeyState{
		SeedHex:    connect.ExtenderKeySeedHex(seed),
		CreateTime: createTime.UTC(),
	}
	stateBytes, err := json.Marshal(keysState)
	if err != nil {
		return err
	}
	path := filepath.Join(self.localStorageDir, extenderNetworkKeysFileName)
	tempPath := path + ".tmp"
	if err := os.WriteFile(tempPath, stateBytes, LocalStorageFilePermissions); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

// The stored network keys, none when the file is missing or unreadable.
// Called with extenderNetworkKeysLock held.
func (self *LocalState) extenderNetworkKeysWithLock() *extenderNetworkKeysState {
	keysState := &extenderNetworkKeysState{}
	path := filepath.Join(self.localStorageDir, extenderNetworkKeysFileName)
	if stateBytes, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(stateBytes, keysState); err != nil {
			keysState = &extenderNetworkKeysState{}
		}
	}
	if keysState.Networks == nil {
		keysState.Networks = map[string]*extenderNetworkKeyState{}
	}
	return keysState
}
