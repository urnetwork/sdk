//go:build sidecar_alone

package main

// phone.go -- what only a phone's app does for its Sidecar: the folders that the person gives to their agents, the time that
// its sessions go on in behind another app, and the notices that the phone lets it show. android GivenFolderFiles.kt,
// SidecarWorkWindow.kt, SidecarWorkService.kt and SdkSidecarHost.kt; apple GivenFolderFiles.swift, SidecarWorkTime.swift and
// SidecarWakes.swift. starts_test.go holds the calls here to theirs.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/urnetwork/sdk"
)

// The person lets the app show every kind of its notices.
func allowNotices(host *sdk.SidecarAppHost) {
	host.SetNotificationsAllowed(&sdk.SidecarNotificationsAllowed{Approvals: true, Mail: true, Finishes: true, Security: true})
}

// The phone's own clock, which the quiet hours go by.
func tellTimeZone(host *sdk.SidecarAppHost) {
	name, offsetSeconds := time.Now().Zone()
	host.SetTimeZone(name, offsetSeconds)
}

// The person left the app: with sessions at work it asks its system for time. One that is charged and cool, as this one, has
// six hours, and none for a model of its own.
func goOnBehind(host *sdk.SidecarAppHost) {
	power := sdk.NewSidecarAppPower()
	power.BatteryPercent, power.HeatId = 80, sdk.SidecarAppHeatNormal
	host.SetPower(power)
	if work := host.GetSnapshot().Work; work != nil && work.StateId == sdk.SidecarAppWorkNone && work.MayGoOn {
		host.BeginWork((6 * time.Hour).Milliseconds(), false)
	}
}

// The person's own folders on this phone. A bookmark is a folder's path here, which no other part of the app reads.
type phoneFolders struct{}

func folderError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return sdk.SidecarGivenFolderErrorNoFile
	case errors.Is(err, fs.ErrExist):
		return sdk.SidecarGivenFolderErrorExists
	case errors.Is(err, fs.ErrPermission):
		return sdk.SidecarGivenFolderErrorRight
	}
	return sdk.SidecarGivenFolderErrorFailed
}

func (self phoneFolders) CheckFolder(bookmark []byte) *sdk.SidecarGivenFolderCheck {
	check := sdk.NewSidecarGivenFolderCheck()
	if info, err := os.Stat(string(bookmark)); err != nil || !info.IsDir() {
		check.ErrorId = sdk.SidecarGivenFolderErrorGone
	}
	check.Name = filepath.Base(string(bookmark))
	return check
}

// Does act in the folder, and nothing beside it: no path and no link leads out of an os.Root.
func (self phoneFolders) in(bookmark []byte, act func(folder *os.Root) error) string {
	folder, err := os.OpenRoot(string(bookmark))
	if err != nil {
		return sdk.SidecarGivenFolderErrorGone
	}
	defer folder.Close()
	return folderError(act(folder))
}

func (self phoneFolders) ListFolder(bookmark []byte, directory string) *sdk.SidecarGivenFolderFiles {
	files := sdk.NewSidecarGivenFolderFiles()
	files.ErrorId = self.in(bookmark, func(folder *os.Root) error {
		entries, err := fs.ReadDir(folder.FS(), filepath.ToSlash(filepath.Join(".", directory)))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			info, err := entry.Info()
			switch {
			case err != nil:
			case info.IsDir():
				files.AddFolder(entry.Name())
			case info.Mode().IsRegular():
				files.AddFile(entry.Name(), info.Size(), info.ModTime().UnixMilli())
			}
		}
		return nil
	})
	return files
}

func (self phoneFolders) OpenFile(bookmark []byte, path string) *sdk.SidecarGivenFolderFile {
	opened := sdk.NewSidecarGivenFolderFile()
	opened.ErrorId = self.in(bookmark, func(folder *os.Root) error {
		file, err := folder.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		descriptor, err := syscall.Dup(int(file.Fd()))
		opened.Descriptor = int32(descriptor)
		return err
	})
	return opened
}

func (self phoneFolders) WriteFile(bookmark []byte, path string, data []byte, replaces bool) string {
	return self.in(bookmark, func(folder *os.Root) error {
		if _, err := folder.Lstat(path); replaces && err != nil {
			return err
		} else if !replaces && err == nil {
			return fs.ErrExist
		}
		if err := folder.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		part := path + ".part"
		if err := folder.WriteFile(part, data, 0o600); err != nil {
			return err
		}
		return folder.Rename(part, path)
	})
}

func (self phoneFolders) RemoveFile(bookmark []byte, path string) string {
	return self.in(bookmark, func(folder *os.Root) error {
		if info, err := folder.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return errors.Join(err, fs.ErrNotExist)
		}
		return folder.Remove(path)
	})
}

func (self phoneFolders) DropFolder(bookmark []byte) {}
