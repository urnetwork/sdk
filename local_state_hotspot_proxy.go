//go:build !sidecar_page

package sdk

// local_state_hotspot_proxy.go — what the hotspot proxy (sdk/hotspot)
// keeps of a network space: whether its owner turned the proxy on, and the
// credentials the shared devices sign in with; and of its devices
// (PROXY-DEVICES.md), the notify on join setting, the owner's labels, the
// blocked addresses, and the addresses of the devices joined now, so that the
// next proxy after a restart tells their joins as rejoins and does not notify
// for them again. Never a device's usage, a time it was seen, or anything it
// sent, which live in memory only or nowhere. It is
// account state, so a sign-out removes it with the rest (keptAcrossSignOut
// does not keep it) and the proxy is off for the next account; a write while
// the space is signed out is dropped by the sign-in fence
// (local_state_sign_in.go).

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const hotspotProxyFileName = ".hotspot_proxy"

const hotspotProxyDevicesFileName = ".hotspot_proxy_devices"

// The hotspot proxy choice of a network space and its credentials. The proxy
// listens only while Enabled; the credentials are kept while it is off so the
// shared devices keep their settings.
type HotspotProxyPreferences struct {
	Enabled  bool   `json:"enabled"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// The stored preferences. A space that stores none, or whose file cannot be
// read or parsed, is off with no credentials: a damaged file never turns the
// proxy on.
func (self *LocalState) GetHotspotProxyPreferences() *HotspotProxyPreferences {
	preferences := &HotspotProxyPreferences{}
	stateBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, hotspotProxyFileName))
	if err != nil {
		return preferences
	}
	if err := json.Unmarshal(stateBytes, preferences); err != nil {
		return &HotspotProxyPreferences{}
	}
	return preferences
}

// Stores the preferences whole. The document is written to a file beside the
// stored one and renamed over it, so a reader never sees half of it. Dropped
// while the space is signed out.
func (self *LocalState) SetHotspotProxyPreferences(preferences *HotspotProxyPreferences) error {
	if preferences == nil {
		preferences = &HotspotProxyPreferences{}
	}
	stateBytes, err := json.Marshal(preferences)
	if err != nil {
		return err
	}
	return self.writeSignedIn(func() error {
		return writeHotspotProxyFile(filepath.Join(self.localStorageDir, hotspotProxyFileName), stateBytes)
	})
}

// The owner's name for the device at an address.
type HotspotProxyDeviceLabel struct {
	Address string `json:"address"`
	Label   string `json:"label"`
	// unix milliseconds; the least recently set label goes first when there
	// are too many
	UpdateTime int64 `json:"update_time"`
}

type HotspotProxyDeviceLabelList struct {
	exportedList[*HotspotProxyDeviceLabel]
}

func NewHotspotProxyDeviceLabelList() *HotspotProxyDeviceLabelList {
	return &HotspotProxyDeviceLabelList{
		exportedList: *newExportedList[*HotspotProxyDeviceLabel](),
	}
}

// What the hotspot proxy keeps of its devices. The proxy reads it as it
// starts and writes it whole at each change the owner makes, and as the
// joined devices change.
type HotspotProxyDevicePreferences struct {
	// default off
	NotifyOnJoin bool                           `json:"notify_on_join"`
	Labels       *HotspotProxyDeviceLabelList   `json:"labels"`
	Blocked      *HotspotProxyBlockedDeviceList `json:"blocked"`
	// the addresses of the devices joined now, or when the proxy last
	// stopped: addresses only
	JoinedAddresses *StringList `json:"joined_addresses"`
}

func NewHotspotProxyDevicePreferences() *HotspotProxyDevicePreferences {
	return &HotspotProxyDevicePreferences{
		Labels:          NewHotspotProxyDeviceLabelList(),
		Blocked:         NewHotspotProxyBlockedDeviceList(),
		JoinedAddresses: NewStringList(),
	}
}

// The stored device preferences. A space that stores none, or whose file
// cannot be read or parsed, has the setting off, no labels and nothing
// blocked. The lists are never nil.
func (self *LocalState) GetHotspotProxyDevicePreferences() *HotspotProxyDevicePreferences {
	stateBytes, err := os.ReadFile(filepath.Join(self.localStorageDir, hotspotProxyDevicesFileName))
	if err != nil {
		return NewHotspotProxyDevicePreferences()
	}
	preferences := NewHotspotProxyDevicePreferences()
	if err := json.Unmarshal(stateBytes, preferences); err != nil {
		return NewHotspotProxyDevicePreferences()
	}
	if preferences.Labels == nil {
		preferences.Labels = NewHotspotProxyDeviceLabelList()
	}
	if preferences.Blocked == nil {
		preferences.Blocked = NewHotspotProxyBlockedDeviceList()
	}
	if preferences.JoinedAddresses == nil {
		preferences.JoinedAddresses = NewStringList()
	}
	return preferences
}

// Stores the device preferences whole, as SetHotspotProxyPreferences does.
// Dropped while the space is signed out.
func (self *LocalState) SetHotspotProxyDevicePreferences(preferences *HotspotProxyDevicePreferences) error {
	if preferences == nil {
		preferences = NewHotspotProxyDevicePreferences()
	}
	stateBytes, err := json.Marshal(preferences)
	if err != nil {
		return err
	}
	return self.writeSignedIn(func() error {
		return writeHotspotProxyFile(filepath.Join(self.localStorageDir, hotspotProxyDevicesFileName), stateBytes)
	})
}

// Writes the document to a file beside the stored one and renames it over
// the stored one, so a reader never sees half of it.
func writeHotspotProxyFile(path string, stateBytes []byte) error {
	tempPath := path + ".tmp"
	if err := os.WriteFile(tempPath, stateBytes, LocalStorageFilePermissions); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}
