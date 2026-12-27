//go:build !ios_extension && !js

package sdk

// sidecar_support_device_logs_app.go -- the device's logs for a message to support, where the app has a disk
// (sidecar_support_device_logs.go).

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/urnetwork/connect"
)

// The device whose process keeps its logs where the app can't read them: the service of Windows and Linux, which answers
// with its own. Before the first OpenAttach.
func (self *SidecarSupportViewController) SetDeviceLogsDevice(device Device) {
	if source, ok := self.source.(*sidecarSupportCoreSource); ok {
		source.setLogDevice(device)
	}
}

func (self *sidecarSupportCoreSource) setLogDevice(device Device) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.logDevice, _ = device.(deviceLogTexter)
}

// See sidecarSupportDeviceLogSource. The app's own come first, and a service that doesn't answer leaves them as they are.
func (self *sidecarSupportCoreSource) deviceLogs(ctx context.Context, appText string) (string, error) {
	log := connect.DefaultLogger()
	text, err := deviceLogText(deviceLogTextMaxByteCount/2, log)
	if err != nil {
		return "", err
	}
	self.stateLock.Lock()
	device := self.logDevice
	self.stateLock.Unlock()
	if device == nil || runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		return text, nil
	}
	answered := make(chan string, 1)
	go trace(func() {
		serviceText, err := device.deviceLogText(deviceLogTextMaxByteCount / 2)
		if err != nil {
			log.Infof("[log]the service gave no logs for support: %v", err)
		}
		answered <- serviceText
	})
	select {
	case serviceText := <-answered:
		return strings.ToValidUTF8(text+serviceText, "\uFFFD"), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// See sidecarSupportDeviceLogSource. The copy is the app's to delete, as every file's under its root.
func (self *sidecarSupportCoreSource) deviceLogsFile(root string, text string, fileCount int) (SidecarSupportFile, error) {
	root, err := self.support.checkedFileRoot(root)
	if err != nil {
		return SidecarSupportFile{}, err
	}
	file, err := os.CreateTemp(root, "device-logs-*.txt")
	if err != nil {
		return SidecarSupportFile{}, err
	}
	_, err = file.WriteString(text)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(file.Name())
		return SidecarSupportFile{}, err
	}
	return SidecarSupportFile{Name: sidecarSupportDeviceLogsName, Key: sidecarSupportDeviceLogsKey, Path: filepath.Base(file.Name()), DeviceLogs: true}, nil
}
