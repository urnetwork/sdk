//go:build !ios_extension && !js

package sdk

// The small files a phone keeps beside a person's state directory, each named by it: words that have to outlast the
// Sidecar, and the app's own end (sidecar_app_host_deleted.go, sidecar_app_host_sign_out.go).

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The most such a file may hold: more is none of ours.
const sidecarAppFileMaxByteCount = 32 * 1024

func (self *sidecarAppPhone) pathBeside(instance string, suffix string) string {
	return filepath.Join(self.settings.StateRoot, instance+suffix)
}

// Every file of suffix, decoded, by its instance. One that doesn't read is left out.
func readSidecarAppFiles[T any](self *sidecarAppPhone, suffix string) map[string]T {
	records := map[string]T{}
	entries, _ := os.ReadDir(self.settings.StateRoot)
	for _, entry := range entries {
		instance, ok := strings.CutSuffix(entry.Name(), suffix)
		if !ok || instance == "" {
			continue
		}
		encoded, err := readCrashReportFile(self.pathBeside(instance, suffix), sidecarAppFileMaxByteCount)
		if err != nil {
			continue
		}
		var record T
		if err := json.Unmarshal(encoded, &record); err != nil {
			continue
		}
		records[instance] = record
	}
	return records
}

// Whole and on the disk when it returns nil.
func (self *sidecarAppPhone) keepFileBeside(instance string, suffix string, record any) error {
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(self.settings.StateRoot, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(self.settings.StateRoot, instance+".*.tmp")
	if err != nil {
		return err
	}
	_, err = file.Write(encoded)
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), self.pathBeside(instance, suffix))
	}
	if err != nil {
		os.Remove(file.Name())
		return err
	}
	if directory, err := os.Open(self.settings.StateRoot); err == nil {
		// not every file system can: the rename stands anyway unless the phone's power goes now
		directory.Sync()
		directory.Close()
	}
	return nil
}

func (self *sidecarAppPhone) removeFileBeside(instance string, suffix string) error {
	if err := os.Remove(self.pathBeside(instance, suffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
