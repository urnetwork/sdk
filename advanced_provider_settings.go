//go:build !sidecar_page

package sdk

// The user's advanced provider settings (owner, 2026-12-07): the Advanced row
// of the connect drawer and its editor. One record in the account's local
// state is the source of truth every app reads and writes through these
// methods, so the rules below live here and not in each app:
//
//   - Providers. The fewest and the most providers Web and Streaming keep
//     connected, 2 to 4 when the user chose none, as every app hard-coded them
//     before. Auto uses only the most, and only once the user chose one: with
//     none, Auto sizes its windows as it always has. The two are stored apart
//     for that reason, 0 meaning "the default", and a choice of the default
//     fewest is stored as none, since it behaves the same in every mode. The
//     fewest is at least 1 and the most at least 2: only Fixed IP makes a
//     window of exactly one exit (connect stickyExitProfile). Both are at most
//     the platform's bound (advancedProviderSettingsSettings), and the device
//     holds a window to its memory policy again when it applies the profile.
//     Raising the fewest above the most raises the most with it; lowering the
//     most below the fewest lowers the fewest with it.
//   - Residential exits only and unique IP, both Pro: the server refuses an
//     account without Pro.
//   - Carrier: any, or one carrier by its id, with the name the carrier list
//     showed for it. A request filter only: no app shows an exit's carrier.
//   - Fixed IP backup: none, or the exit or place Fixed IP falls back to when
//     its own exit goes offline.
//   - Nearby locations, on by default (owner, 2026-12-29): while the chosen city
//     or region has no provider available, connect through one in the same
//     region, then the same country. The record keeps the opt-out, so one saved
//     before the option, and no record at all, read as on.
//   - Post-quantum encryption, on by default. It is kept where it always was,
//     in the saved performance profile, and not in this record: the getter and
//     the setter below read and write that one field.
//
// The excluded exit locations are their own list (exit_location_preferences.go);
// the summary only counts them.
//
// The settings reach the connection through the performance profile: every app
// builds and saves the profile it sets on its device with
// SaveConnectOptionsPerformanceProfile from the connect drawer's options, and
// again when the listener fires. A sign-out removes the record with the
// account's other settings, and a write while signed out is dropped, as the
// profile's is (writeSignedIn).

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/urnetwork/connect"
)

const advancedProviderSettingsFileName = ".advanced_provider_settings"

const (
	// the fewest providers a non-fixed window may keep
	advancedMinProvidersLowerBound = 1
	// the most providers a non-fixed window may keep: a window of one exit is
	// Fixed IP's alone
	advancedMaxProvidersLowerBound = 2
	// the Fixed IP window: exactly one exit (connect stickyExitProfile)
	fixedIpWindowSize = 1
)

// fires on each change of the advanced provider settings, post-quantum
// encryption with them (SetPostQuantumEncryption), and of the excluded exit
// locations their summary counts, made in this process, and when a sign-out
// removes them. Signal only: re-read the getters and the summary. Called with
// no lock held.
type AdvancedProviderSettingsChangeListener interface {
	AdvancedProviderSettingsChanged()
}

type advancedProviderSettingsSettings struct {
	// The fewest providers Web and Streaming keep when the user chose none.
	// 2, what every app hard-coded before the setting existed.
	DefaultMinProviders int
	// The most providers Web and Streaming keep when the user chose none. 4,
	// what every app hard-coded before the setting existed. Auto has no
	// default: with none chosen it keeps its own window sizes.
	DefaultMaxProviders int
	// The most providers the user can choose. 10, the largest window the
	// mobile memory policy gives (Android's 64 MiB device target). On iOS it is
	// the window the packet tunnel's device holds a Web or Streaming profile to
	// at its own target (boundPerformanceProfileWindow), 5 at 32 MiB, so the
	// device never cuts a most the app offered. Not below
	// advancedMaxProvidersLowerBound.
	MaxProvidersUpperBound int
}

func defaultAdvancedProviderSettingsSettings() *advancedProviderSettingsSettings {
	return advancedProviderSettingsSettingsForPlatform(runtime.GOOS)
}

func advancedProviderSettingsSettingsForPlatform(goos string) *advancedProviderSettingsSettings {
	settings := &advancedProviderSettingsSettings{
		DefaultMinProviders:    2,
		DefaultMaxProviders:    4,
		MaxProvidersUpperBound: 10,
	}
	if goos == "ios" {
		// The packet tunnel's device runs the low-memory profile at the target
		// the extension passes NewDeviceLocalWithMemoryTarget
		// (iosPacketTunnelMemoryTargetByteCount, 32 MiB since owner
		// 2026-12-17). The app's process never holds that device, so this must
		// move with the extension's target.
		settings.MaxProvidersUpperBound = min(
			settings.MaxProvidersUpperBound,
			mobileTargetScaledCount(mobileQualityWindowSize, iosPacketTunnelMemoryTargetByteCount),
		)
	}
	settings.MaxProvidersUpperBound = max(settings.MaxProvidersUpperBound, advancedMaxProvidersLowerBound)
	return settings
}

// The stored record. Zero values are the defaults; MinProviders and
// MaxProviders 0 are "none chosen".
type advancedProviderSettings struct {
	MinProviders    int              `json:"min_providers,omitempty"`
	MaxProviders    int              `json:"max_providers,omitempty"`
	ResidentialOnly bool             `json:"residential_only,omitempty"`
	UniqueIp        bool             `json:"unique_ip,omitempty"`
	CarrierId       string           `json:"carrier_id,omitempty"`
	CarrierName     string           `json:"carrier_name,omitempty"`
	FixedIpBackup   *ConnectLocation `json:"fixed_ip_backup,omitempty"`
	// the opt-out of nearby locations (GetUseNearbyLocations)
	NearbyLocationsOff bool `json:"nearby_locations_off,omitempty"`
}

// Brings a record inside the bounds: a chosen count outside them is moved to
// the nearest bound, a count equal to its default is none, and a backup that
// cannot be one is dropped. A most back at its default is none as the fewest
// is (owner, 2026-12-08: the chip must clear when the values return to their
// defaults), so it limits Auto no more than the default does, and a record an
// earlier sdk saved with it reads as none.
func (self advancedProviderSettings) normal(settings *advancedProviderSettingsSettings) advancedProviderSettings {
	if self.MinProviders != 0 {
		self.MinProviders = min(max(self.MinProviders, advancedMinProvidersLowerBound), settings.MaxProvidersUpperBound)
	}
	if self.MaxProviders != 0 {
		self.MaxProviders = min(max(self.MaxProviders, advancedMaxProvidersLowerBound), settings.MaxProvidersUpperBound)
		if self.MaxProviders < self.MinProviders {
			self.MinProviders = self.MaxProviders
		}
	}
	if self.MinProviders == settings.DefaultMinProviders {
		self.MinProviders = 0
	}
	if self.MaxProviders == settings.DefaultMaxProviders {
		// none reads as the same most (maxProviders): the fewest is at most it
		self.MaxProviders = 0
	}
	if self.CarrierId == "" {
		self.CarrierName = ""
	}
	if self.FixedIpBackup != nil {
		if CanBeFixedIpBackup(self.FixedIpBackup) {
			self.FixedIpBackup = storedFixedIpBackup(self.FixedIpBackup)
		} else {
			self.FixedIpBackup = nil
		}
	}
	return self
}

// The backup as the record keeps it: what identifies and describes it, without
// a connection's exclusions or a list's live counts, as a favorite is kept
// (storedLocation, which the packet tunnel's build leaves out).
func storedFixedIpBackup(location *ConnectLocation) *ConnectLocation {
	stored := cloneConnectLocation(location)
	stored.ExcludeLocationIds = nil
	stored.ProviderCount = 0
	stored.MatchDistance = 0
	return stored
}

// The fewest providers Web and Streaming keep: the chosen fewest, else the
// default.
func (self advancedProviderSettings) minProviders(settings *advancedProviderSettingsSettings) int {
	if self.MinProviders != 0 {
		return self.MinProviders
	}
	return settings.DefaultMinProviders
}

// The most providers Web and Streaming keep: the chosen most, else the
// default, and never fewer than the fewest.
func (self advancedProviderSettings) maxProviders(settings *advancedProviderSettingsSettings) int {
	maxProviders := settings.DefaultMaxProviders
	if self.MaxProviders != 0 {
		maxProviders = self.MaxProviders
	}
	return max(maxProviders, self.minProviders(settings))
}

// Whether the user chose either count.
func (self advancedProviderSettings) providersChosen() bool {
	return self.MinProviders != 0 || self.MaxProviders != 0
}

// CanBeFixedIpBackup reports whether a location can be Fixed IP's backup: an
// exit (a location with a client id), or a place or collection. Best available
// cannot.
func CanBeFixedIpBackup(location *ConnectLocation) bool {
	if location == nil || location.ConnectLocationId == nil {
		return false
	}
	id := location.ConnectLocationId
	return !id.BestAvailable && (id.ClientId != nil || id.LocationId != nil || id.LocationGroupId != nil)
}

// The stored record, normal; a missing, unreadable or malformed record reads
// as the defaults. The caller holds authStateLock.
func (self *LocalState) loadAdvancedProviderSettingsWithLock() advancedProviderSettings {
	settings := defaultAdvancedProviderSettingsSettings()
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, advancedProviderSettingsFileName))
	if err != nil {
		return advancedProviderSettings{}
	}
	var stored advancedProviderSettings
	if err := json.Unmarshal(data, &stored); err != nil {
		return advancedProviderSettings{}
	}
	return stored.normal(settings)
}

func (self *LocalState) loadAdvancedProviderSettings() advancedProviderSettings {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.loadAdvancedProviderSettingsWithLock()
}

// Runs changeWithLock while signed in. The listeners hear of an actual change,
// with no lock held.
func (self *LocalState) changeAdvanced(changeWithLock func() (bool, error)) error {
	changed := false
	err := self.writeSignedIn(func() error {
		var err error
		changed, err = changeWithLock()
		return err
	})
	if changed {
		self.advancedProviderSettingsChanged()
	}
	return err
}

// Applies change to the stored record and saves it, while signed in.
func (self *LocalState) changeAdvancedProviderSettings(change func(*advancedProviderSettings)) error {
	return self.changeAdvanced(func() (bool, error) {
		return self.changeAdvancedProviderSettingsWithLock(change)
	})
}

// Whether the change changed the record. All defaults remove the record. The
// caller holds authStateLock.
func (self *LocalState) changeAdvancedProviderSettingsWithLock(change func(*advancedProviderSettings)) (bool, error) {
	current := self.loadAdvancedProviderSettingsWithLock()
	next := current
	change(&next)
	next = next.normal(defaultAdvancedProviderSettingsSettings())
	currentBytes, err := json.Marshal(current)
	if err != nil {
		return false, err
	}
	nextBytes, err := json.Marshal(next)
	if err != nil {
		return false, err
	}
	if bytes.Equal(currentBytes, nextBytes) {
		return false, nil
	}
	var data []byte
	if !bytes.Equal(nextBytes, []byte("{}")) {
		data = nextBytes
	}
	if err := self.writePreferenceBytesWithLock(advancedProviderSettingsFileName, data); err != nil {
		return false, err
	}
	return true, nil
}

// The fewest providers Web and Streaming keep: the user's choice, else the
// default, 2.
func (self *LocalState) GetMinProviders() int {
	return self.loadAdvancedProviderSettings().minProviders(defaultAdvancedProviderSettingsSettings())
}

// The most providers Web and Streaming keep: the user's choice, else the
// default, 4. Auto applies it only once the user chose one other than 4: a
// most back at its default is no choice (normal).
func (self *LocalState) GetMaxProviders() int {
	return self.loadAdvancedProviderSettings().maxProviders(defaultAdvancedProviderSettingsSettings())
}

// The bounds of the fewest providers' stepper.
func (self *LocalState) GetMinProvidersLowerBound() int {
	return advancedMinProvidersLowerBound
}

func (self *LocalState) GetMinProvidersUpperBound() int {
	return defaultAdvancedProviderSettingsSettings().MaxProvidersUpperBound
}

// The bounds of the most providers' stepper.
func (self *LocalState) GetMaxProvidersLowerBound() int {
	return advancedMaxProvidersLowerBound
}

func (self *LocalState) GetMaxProvidersUpperBound() int {
	return defaultAdvancedProviderSettingsSettings().MaxProvidersUpperBound
}

// Chooses the fewest providers, moved inside its bounds. A fewest above the
// most raises the most with it.
func (self *LocalState) SetMinProviders(minProviders int) error {
	settings := defaultAdvancedProviderSettingsSettings()
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		minProviders = min(max(minProviders, advancedMinProvidersLowerBound), settings.MaxProvidersUpperBound)
		advanced.MinProviders = minProviders
		// a most left at none follows the fewest by itself (maxProviders),
		// and stays none for Auto
		if advanced.MaxProviders != 0 && advanced.MaxProviders < minProviders {
			advanced.MaxProviders = minProviders
		}
	})
}

// Chooses the most providers, moved inside its bounds. A most below the
// fewest lowers the fewest with it.
func (self *LocalState) SetMaxProviders(maxProviders int) error {
	settings := defaultAdvancedProviderSettingsSettings()
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		maxProviders = min(max(maxProviders, advancedMaxProvidersLowerBound), settings.MaxProvidersUpperBound)
		advanced.MaxProviders = maxProviders
		if maxProviders < advanced.minProviders(settings) {
			advanced.MinProviders = maxProviders
		}
	})
}

// Whether every exit must be a home internet connection (Pro).
func (self *LocalState) GetResidentialOnly() bool {
	return self.loadAdvancedProviderSettings().ResidentialOnly
}

func (self *LocalState) SetResidentialOnly(residentialOnly bool) error {
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		advanced.ResidentialOnly = residentialOnly
	})
}

// Whether the exit must be one no other device in the network uses (Pro).
func (self *LocalState) GetUniqueIp() bool {
	return self.loadAdvancedProviderSettings().UniqueIp
}

func (self *LocalState) SetUniqueIp(uniqueIp bool) error {
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		advanced.UniqueIp = uniqueIp
	})
}

// The chosen carrier's id, "" for any carrier.
func (self *LocalState) GetCarrierId() string {
	return self.loadAdvancedProviderSettings().CarrierId
}

// The chosen carrier's name as the carrier list showed it, "" for any carrier.
func (self *LocalState) GetCarrierName() string {
	return self.loadAdvancedProviderSettings().CarrierName
}

// Chooses one carrier by its id, with its name for the summary and the editor.
// An empty id is any carrier.
func (self *LocalState) SetCarrier(carrierId string, carrierName string) error {
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		advanced.CarrierId = carrierId
		advanced.CarrierName = carrierName
	})
}

// Fixed IP's backup exit or place, nil for none.
func (self *LocalState) GetFixedIpBackup() *ConnectLocation {
	backup := self.loadAdvancedProviderSettings().FixedIpBackup
	if backup == nil {
		return nil
	}
	return cloneConnectLocation(backup)
}

// Chooses Fixed IP's backup (CanBeFixedIpBackup), nil for none. A location that
// cannot be one is refused and changes nothing.
func (self *LocalState) SetFixedIpBackup(location *ConnectLocation) error {
	if location != nil && !CanBeFixedIpBackup(location) {
		return errors.New("best available cannot be a fixed ip backup")
	}
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		advanced.FixedIpBackup = location
	})
}

// Whether the connection may use a provider in the same region, then the same
// country, while the chosen city or region has none available. On until the user
// turns it off.
func (self *LocalState) GetUseNearbyLocations() bool {
	return !self.loadAdvancedProviderSettings().NearbyLocationsOff
}

func (self *LocalState) SetUseNearbyLocations(useNearbyLocations bool) error {
	return self.changeAdvancedProviderSettings(func(advanced *advancedProviderSettings) {
		advanced.NearbyLocationsOff = !useNearbyLocations
	})
}

// Whether connections require post-quantum encryption, as the saved performance
// profile has it (GetPerformanceProfile). On by default.
func (self *LocalState) GetPostQuantumEncryption() bool {
	self.authStateLock.Lock()
	defer self.authStateLock.Unlock()
	return self.GetPerformanceProfile().PostQuantumEncryption
}

// Changes post-quantum encryption in the saved performance profile and leaves
// the rest of the profile as it is.
func (self *LocalState) SetPostQuantumEncryption(postQuantumEncryption bool) error {
	return self.changeAdvanced(func() (bool, error) {
		return self.setPostQuantumEncryptionWithLock(postQuantumEncryption)
	})
}

// Whether the saved profile changed. The caller holds authStateLock.
func (self *LocalState) setPostQuantumEncryptionWithLock(postQuantumEncryption bool) (bool, error) {
	performanceProfile := self.GetPerformanceProfile()
	if performanceProfile.PostQuantumEncryption == postQuantumEncryption {
		return false, nil
	}
	performanceProfile.PostQuantumEncryption = postQuantumEncryption
	data, err := encodePerformanceProfileRecord(performanceProfile)
	if err != nil {
		return false, err
	}
	if err := self.writePreferenceBytesWithLock(performanceProfileFileName, data); err != nil {
		return false, err
	}
	return true, nil
}

// Puts every advanced provider setting back to its default, post-quantum
// encryption with them, in one change. The excluded exit locations are their
// own list and stay, and so do the profile's other options.
func (self *LocalState) ResetAdvancedToDefaults() error {
	return self.changeAdvanced(func() (bool, error) {
		advancedChanged, advancedErr := self.changeAdvancedProviderSettingsWithLock(func(advanced *advancedProviderSettings) {
			*advanced = advancedProviderSettings{}
		})
		postQuantumChanged, postQuantumErr := self.setPostQuantumEncryptionWithLock(DefaultPostQuantumEncryption)
		return advancedChanged || postQuantumChanged, errors.Join(advancedErr, postQuantumErr)
	})
}

func (self *LocalState) AddAdvancedProviderSettingsChangeListener(listener AdvancedProviderSettingsChangeListener) Sub {
	if self.advancedProviderSettingsListeners == nil {
		return newSub(func() {})
	}
	callbackId := self.advancedProviderSettingsListeners.Add(listener)
	return newSub(func() {
		self.advancedProviderSettingsListeners.Remove(callbackId)
	})
}

// Called with no lock held.
func (self *LocalState) advancedProviderSettingsChanged() {
	if self.advancedProviderSettingsListeners == nil {
		return
	}
	for _, listener := range self.advancedProviderSettingsListeners.Get() {
		connect.HandleError(listener.AdvancedProviderSettingsChanged)
	}
}

// The profile of the connect drawer's options with the advanced provider
// settings, which every app sets on its device and saves in place of building
// its own, and builds again when the settings change:
//
//   - Auto (or an unset window type): no fixed window, and a chosen most, one
//     other than the default 4, is Auto's window size limit
//     (AutoWindowSizeLimit). With Fixed IP (owner,
//     2026-12-08: "Allow it in Auto") a window of exactly one exit, which
//     carries its backup (FixedIpBackup); the profile stays Auto for the
//     drawer, and the device runs the exit as Auto would choose it
//     (toConnectPerformanceProfile).
//   - Web (WindowTypeQuality) and Streaming (WindowTypeSpeed): a window of the
//     fewest to the most providers, or of exactly one exit with Fixed IP, which
//     carries its backup (FixedIpBackup).
//   - Any other window type is Auto without Fixed IP (CanUseFixedIp).
//   - Residential exits only and the carrier, in every mode.
//   - The opt-out of nearby locations, in every mode
//     (PerformanceProfile.StrictLocation).
//   - Unique IP, in every mode (PerformanceProfile.UniqueIp): the device
//     exits through its unique exit, and Fixed IP's backup does not apply.
//
// Allow direct and post-quantum encryption apply in every mode. With no
// advanced settings chosen this is exactly the profile the apps built before.
func (self *LocalState) BuildPerformanceProfile(windowType string, fixedIp bool, allowDirect bool, postQuantumEncryption bool) *PerformanceProfile {
	return buildPerformanceProfile(
		windowType, fixedIp, allowDirect, postQuantumEncryption,
		self.loadAdvancedProviderSettings(), defaultAdvancedProviderSettingsSettings(),
	)
}

// Builds the profile of the options the connect drawer itself has, with the
// saved post-quantum encryption (GetPostQuantumEncryption) and the other
// Advanced settings, saves it, and returns it for the device. Every app writes
// its options with this one. The build reads and the save writes under one hold
// of the lock, so a change of the Advanced settings is in the profile or comes
// after it, never undone by it. An app that shares the device's local state
// applies it with DeviceLocal.LoadPerformanceProfile. The save is dropped while
// signed out, as SetPerformanceProfile's.
func (self *LocalState) SaveConnectOptionsPerformanceProfile(windowType string, fixedIp bool, allowDirect bool) (*PerformanceProfile, error) {
	return self.savePerformanceProfile(func() *PerformanceProfile {
		performanceProfile := buildPerformanceProfile(
			windowType, fixedIp, allowDirect, self.GetPerformanceProfile().PostQuantumEncryption,
			self.loadAdvancedProviderSettingsWithLock(), defaultAdvancedProviderSettingsSettings(),
		)
		if self.testingAfterConnectOptionsBuild != nil {
			self.testingAfterConnectOptionsBuild()
		}
		return performanceProfile
	})
}

func buildPerformanceProfile(
	windowType string,
	fixedIp bool,
	allowDirect bool,
	postQuantumEncryption bool,
	advanced advancedProviderSettings,
	settings *advancedProviderSettingsSettings,
) *PerformanceProfile {
	performanceProfile := &PerformanceProfile{
		WindowType:            WindowTypeAuto,
		AllowDirect:           allowDirect,
		PostQuantumEncryption: postQuantumEncryption,
		ResidentialOnly:       advanced.ResidentialOnly,
		CarrierId:             advanced.CarrierId,
		UniqueIp:              advanced.UniqueIp,
		StrictLocation:        advanced.NearbyLocationsOff,
	}
	switch windowType {
	case WindowTypeQuality, WindowTypeSpeed:
		performanceProfile.WindowType = windowType
		if fixedIp {
			performanceProfile.WindowSize = &WindowSizeSettings{
				WindowSizeMin: fixedIpWindowSize,
				WindowSizeMax: fixedIpWindowSize,
			}
			performanceProfile.FixedIpBackup = fixedIpBackupSpec(advanced.FixedIpBackup)
		} else {
			performanceProfile.WindowSize = &WindowSizeSettings{
				WindowSizeMin: advanced.minProviders(settings),
				WindowSizeMax: advanced.maxProviders(settings),
			}
		}
	default:
		if fixedIp && CanUseFixedIp(windowType) {
			// Auto's one exit; Auto's window size limit does not apply to it
			performanceProfile.WindowSize = &WindowSizeSettings{
				WindowSizeMin: fixedIpWindowSize,
				WindowSizeMax: fixedIpWindowSize,
			}
			performanceProfile.FixedIpBackup = fixedIpBackupSpec(advanced.FixedIpBackup)
		} else {
			// only a most the user chose limits Auto
			performanceProfile.AutoWindowSizeLimit = advanced.MaxProviders
		}
	}
	return performanceProfile
}

// CanUseFixedIp reports whether the connect drawer's Fixed IP switch applies
// in a mode (a window type): Auto, Web and Streaming alike (owner, 2026-12-08:
// "Allow it in Auto"). An unset window type is Auto. Every app enables its
// switch from this.
func CanUseFixedIp(windowType string) bool {
	switch windowType {
	case WindowTypeAuto, WindowTypeQuality, WindowTypeSpeed, "":
		return true
	default:
		return false
	}
}

// The backup as the profile carries it: its exit, else its place, else its
// collection. nil for none.
func fixedIpBackupSpec(location *ConnectLocation) *FixedIpBackupSpec {
	if location == nil || location.ConnectLocationId == nil {
		return nil
	}
	id := location.ConnectLocationId
	switch {
	case id.ClientId != nil:
		return &FixedIpBackupSpec{ClientId: id.ClientId.String()}
	case id.LocationId != nil:
		return &FixedIpBackupSpec{LocationId: id.LocationId.String()}
	case id.LocationGroupId != nil:
		return &FixedIpBackupSpec{LocationGroupId: id.LocationGroupId.String()}
	default:
		return nil
	}
}

// IsFixedIpPerformanceProfile reports whether a profile is the drawer's Fixed
// IP: Auto (or an unset window type), Web or Streaming with a window of
// exactly one exit. Every app shows its Fixed IP switch from this.
func IsFixedIpPerformanceProfile(performanceProfile *PerformanceProfile) bool {
	if performanceProfile == nil || performanceProfile.WindowSize == nil {
		return false
	}
	switch performanceProfile.WindowType {
	case WindowTypeAuto, WindowTypeQuality, WindowTypeSpeed, "":
		return performanceProfile.WindowSize.WindowSizeMin == fixedIpWindowSize &&
			performanceProfile.WindowSize.WindowSizeMax == fixedIpWindowSize
	default:
		return false
	}
}
