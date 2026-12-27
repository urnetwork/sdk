//go:build !sidecar_page

// The saved provide control mode record, which the app's local state
// (LocalState.SetProvideControlMode) and the device's preference catalog
// ("provide-control-mode") both write as `.provide_control_mode`, and the
// default version saved beside it.
package sdk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The default version of a saved provide control mode.
//
// Auto was the default until 2026-07 (sdk ae4012de, apple 81815d74), and the
// apple apps of that time saved the mode the device reported at every start,
// so an apple store with a record saved before this version holds auto
// whether or not its user chose it. The apps do not provide by default
// (owner, 2026-12-10): on the apple platforms an unversioned auto therefore
// reads as the default, never, and a record saved at this version keeps the
// user's choice, auto included. The rule the post-quantum default took on
// 2026-11-24 (performanceProfileRecord).
//
// Always and network were never a default, so an unversioned one is the
// user's choice and is kept, as is never. The android, windows and linux apps
// save a mode only when the user picks one, so an auto they saved is a choice
// too and is kept (provideControlModeAutoCarriedOnPlatform).
//
// The version is a file of its own rather than a field of the record. The
// record stays the JSON string an older sdk reads, so a downgrade still loads
// it: a record an older sdk cannot decode fails the device's Load.
const provideControlModeDefaultVersion = 1

const provideControlModeFileName = ".provide_control_mode"

// Holds the decimal default version the record beside it was saved at. A
// sign-out removes it with the record.
const provideControlModeDefaultVersionFileName = ".provide_control_mode_default_version"

// Whether the apps of a platform (a GOOS) saved the old auto default without
// a choice. The apple apps, ios and darwin, did at every start from 2025-07
// (apple f4511e58) to 2026-07 (apple 81815d74). The android app saved a mode
// only from its setter, and the windows and linux apps start after the
// default became never, so their saved auto is the user's.
func provideControlModeAutoCarriedOnPlatform(goos string) bool {
	return goos == "ios" || goos == "darwin"
}

// The mode a saved record means. Reading never writes: an unversioned record
// reads with the default until the next save stamps the version, and from
// then on the saved choice is kept, so the migration happens once.
func provideControlModeAsSaved(provideControlMode ProvideControlMode, defaultVersion int, autoCarried bool) ProvideControlMode {
	if autoCarried && defaultVersion < provideControlModeDefaultVersion && provideControlMode == ProvideControlModeAuto {
		return ProvideControlModeNever
	}
	return provideControlMode
}

// An absent, unreadable or malformed version is no version: its auto reads as
// never on the apple platforms, the side a failed save also lands on
// (saveProvideControlModeRecord).
func decodeProvideControlModeDefaultVersion(data []byte, present bool) int {
	if !present {
		return 0
	}
	defaultVersion, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || defaultVersion < 0 {
		return 0
	}
	return defaultVersion
}

func encodeProvideControlModeDefaultVersion() []byte {
	return []byte(strconv.Itoa(provideControlModeDefaultVersion))
}

// The record's bytes, the JSON string every sdk reads.
func encodeProvideControlModeRecord(provideControlMode ProvideControlMode) ([]byte, error) {
	return json.Marshal(provideControlMode)
}

// The default version the record in this store was saved at.
func (self *LocalState) provideControlModeDefaultVersion() int {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, provideControlModeDefaultVersionFileName))
	return decodeProvideControlModeDefaultVersion(data, err == nil)
}

// Saves the record, then its default version, with write. The order keeps a
// failure between the two on the safe side: a record saved without its
// version reads auto as never. Called with authStateLock held.
func saveProvideControlModeRecord(data []byte, write func(name string, data []byte) error) error {
	if err := write(provideControlModeFileName, data); err != nil {
		return err
	}
	return write(provideControlModeDefaultVersionFileName, encodeProvideControlModeDefaultVersion())
}
