//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_support_device_logs.go -- the logs of the device a message to support is written on (DESIGN-UI.md S2,
// DESIGN-COMPUTE.md 28.7, "Device logs"). The person switches the row on and is shown the whole text, masked already.
// Only what they were shown goes, and only after Add there: the text is made once, kept as the message's file and never
// read again for it. It counts as one of the message's files.

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Where the row stands (SidecarSupportDeviceLogs.StateId).
const (
	SidecarSupportDeviceLogsOff     = "off"
	SidecarSupportDeviceLogsReading = "reading"
	// the text is on screen: AddDeviceLogs or CloseDeviceLogs
	SidecarSupportDeviceLogsShown = "shown"
	SidecarSupportDeviceLogsAdded = "added"
	// they could not be read, or hold what no mask took out: ReadDeviceLogs again
	SidecarSupportDeviceLogsFailed = "failed"
)

const (
	// the text's name in the message, the same in every language
	sidecarSupportDeviceLogsName = "device-logs.txt"
	sidecarSupportDeviceLogsKey  = "device_logs"
	// one part of the text, as a list on screen draws it
	sidecarSupportDeviceLogsPartByteCount = 16 * 1024
	// how long the app may take to write down what its processes still hold
	sidecarSupportDeviceLogsPrepareTimeout = 5 * time.Second
)

// What the app does before its logs are read.
type SidecarDeviceLogsHost interface {
	// Has the app's other processes write down what they still hold, and answers what the sdk can't read itself: the
	// lines a browser's page keeps, "" on every other app. Called on a Go thread, which it may hold.
	PrepareDeviceLogs() string
}

// The row "This device's logs" and its text. Immutable.
type SidecarSupportDeviceLogs struct {
	// a SidecarSupportDeviceLogs* value
	StateId string `json:"state_id"`
	// the text that is shown, or that goes, in parts (DeviceLogsPart)
	PartCount int   `json:"part_count"`
	ByteCount int64 `json:"byte_count"`
	// the message has room for one more file
	CanAdd bool `json:"can_add"`
}

// A source whose device keeps logs.
type sidecarSupportDeviceLogSource interface {
	// the masked logs, with what the app gave
	deviceLogs(ctx context.Context, appText string) (string, error)
	// text as one more file of a message that has fileCount
	deviceLogsFile(root string, text string, fileCount int) (SidecarSupportFile, error)
}

// Never written to once it is in the state.
type sidecarSupportDeviceLogsState struct {
	// a SidecarSupportDeviceLogs* value for what is under way, "" for none
	stateId string
	parts   []string
	// what the message's file holds, once it was added in this controller
	addedParts []string
}

func (self sidecarSupportSelection) hasDeviceLogs() bool {
	return slices.ContainsFunc(self.files, func(file SidecarSupportFile) bool { return file.DeviceLogs })
}

// Whether it has a file the person chose.
func (self sidecarSupportSelection) hasFiles() bool {
	return slices.ContainsFunc(self.files, func(file SidecarSupportFile) bool { return !file.DeviceLogs })
}

// The files that go: the chosen ones by their check, the device's logs while they are there.
func (self sidecarSupportSelection) going() []SidecarSupportFile {
	return slices.DeleteFunc(slices.Clone(self.files), func(file SidecarSupportFile) bool { return !file.DeviceLogs && !self.filesChecked })
}

func (self *sidecarSupportViewState) deviceLogsSnapshot(settings *sidecarSupportViewSettings) *SidecarSupportDeviceLogs {
	logs, added := self.deviceLogs, self.selection.hasDeviceLogs()
	snapshot := &SidecarSupportDeviceLogs{
		StateId: logs.stateId, CanAdd: added || len(self.selection.files)+self.checkingCount < settings.FileMaxCount,
	}
	if snapshot.StateId == "" {
		snapshot.StateId = SidecarSupportDeviceLogsOff
		if added {
			snapshot.StateId = SidecarSupportDeviceLogsAdded
		}
	}
	if added {
		for _, file := range self.selection.files {
			if file.DeviceLogs {
				snapshot.ByteCount = file.ByteCount
			}
		}
	}
	if logs.stateId == SidecarSupportDeviceLogsShown {
		snapshot.PartCount, snapshot.ByteCount = len(logs.parts), 0
		for _, part := range logs.parts {
			snapshot.ByteCount += int64(len(part))
		}
	}
	return snapshot
}

// The text cut at its lines, or inside one that is longer than a part.
func sidecarSupportDeviceLogsParts(text string) []string {
	parts := []string{}
	for sidecarSupportDeviceLogsPartByteCount < len(text) {
		cut := strings.LastIndexByte(text[:sidecarSupportDeviceLogsPartByteCount], '\n') + 1
		if cut == 0 {
			for cut = sidecarSupportDeviceLogsPartByteCount; !utf8.RuneStart(text[cut]); {
				cut -= 1
			}
		}
		parts = append(parts, text[:cut])
		text = text[cut:]
	}
	if text != "" {
		parts = append(parts, text)
	}
	return parts
}

// What the app does before its logs are read, before the first OpenAttach. Without one the row isn't there.
func (self *SidecarSupportViewController) SetDeviceLogsHost(host SidecarDeviceLogsHost) {
	self.do(func() {
		self.deviceLogsHost = host
		_, ok := self.source.(sidecarSupportDeviceLogSource)
		self.change(func(state *sidecarSupportViewState) { state.hasDeviceLogs = ok && host != nil })
	})
}

// The row was switched on, or its Preview or Retry pressed: reads the logs and shows them. What was added already is shown
// as it goes.
func (self *SidecarSupportViewController) ReadDeviceLogs() {
	self.do(func() {
		state := self.current()
		source, ok := self.source.(sidecarSupportDeviceLogSource)
		host := self.deviceLogsHost
		if !ok || host == nil || !state.attachOpen || state.deviceLogs.stateId == SidecarSupportDeviceLogsReading ||
			state.deviceLogs.stateId == SidecarSupportDeviceLogsShown {
			return
		}
		if state.selection.hasDeviceLogs() && state.deviceLogs.addedParts != nil {
			self.change(func(state *sidecarSupportViewState) {
				state.deviceLogs.stateId, state.deviceLogs.parts = SidecarSupportDeviceLogsShown, state.deviceLogs.addedParts
			})
			return
		}
		self.change(func(state *sidecarSupportViewState) {
			state.deviceLogs.stateId, state.deviceLogs.parts = SidecarSupportDeviceLogsReading, nil
		})
		sidecarViewAskOnce(self.sidecarView, &self.deviceLogsAsks, func(ctx context.Context) ([]string, error) {
			text, err := source.deviceLogs(ctx, sidecarSupportPreparedLogs(ctx, host))
			if err != nil {
				return nil, err
			}
			if text == "" {
				return nil, &sidecarReadError{}
			}
			return sidecarSupportDeviceLogsParts(text), nil
		}, func(parts []string, err error) {
			self.change(func(state *sidecarSupportViewState) {
				if err != nil {
					state.deviceLogs.stateId = SidecarSupportDeviceLogsFailed
					return
				}
				state.deviceLogs.stateId, state.deviceLogs.parts = SidecarSupportDeviceLogsShown, parts
			})
		})
	})
}

// What the app answers, "" where it takes too long: then the logs are read as they are on the disk.
func sidecarSupportPreparedLogs(ctx context.Context, host SidecarDeviceLogsHost) string {
	ctx, cancel := context.WithTimeout(ctx, sidecarSupportDeviceLogsPrepareTimeout)
	defer cancel()
	prepared := make(chan string, 1)
	go trace(func() { prepared <- host.PrepareDeviceLogs() })
	select {
	case text := <-prepared:
		return text
	case <-ctx.Done():
		return ""
	}
}

// One part of the text that is shown, from 0 to DeviceLogs.PartCount-1; "" for any other.
func (self *SidecarSupportViewController) DeviceLogsPart(index int) string {
	state, _, _ := self.since(0)
	if index < 0 || len(state.deviceLogs.parts) <= index {
		return ""
	}
	return state.deviceLogs.parts[index]
}

// Add, under the text: it goes with the message, once the sheet's own Add was pressed too.
func (self *SidecarSupportViewController) AddDeviceLogs() {
	self.do(func() {
		state := self.current()
		source, ok := self.source.(sidecarSupportDeviceLogSource)
		if !ok || !state.attachOpen || state.deviceLogs.stateId != SidecarSupportDeviceLogsShown || !state.deviceLogsSnapshot(self.settings).CanAdd {
			return
		}
		parts := state.deviceLogs.parts
		if state.selection.hasDeviceLogs() {
			// it was shown once more, and goes as it is
			self.closeDeviceLogs()
			return
		}
		root, selectionId := self.fileRoot, self.selectionId
		self.change(func(state *sidecarSupportViewState) {
			state.deviceLogs.stateId, state.deviceLogs.parts = "", nil
			state.checkingCount += 1
		})
		sidecarViewSend(self.sidecarView, &self.checks, func(ctx context.Context) (SidecarSupportFile, error) {
			file, err := source.deviceLogsFile(root, strings.Join(parts, ""), len(self.current().selection.files))
			if err != nil || file.held != nil {
				return file, err
			}
			return self.source.checkFile(ctx, root, self.current().selection.files, file)
		}, func(file SidecarSupportFile, err error) {
			if selectionId != self.selectionId {
				return
			}
			self.change(func(state *sidecarSupportViewState) {
				state.checkingCount -= 1
				if err != nil {
					state.deviceLogs.stateId = SidecarSupportDeviceLogsFailed
					return
				}
				state.selection.files = append(slices.Clone(state.selection.files), file)
				state.deviceLogs.addedParts = parts
			})
		})
	})
}

// Cancel, under the text: what goes stays as it was.
func (self *SidecarSupportViewController) CloseDeviceLogs() {
	self.do(self.closeDeviceLogs)
}

func (self *SidecarSupportViewController) closeDeviceLogs() {
	self.deviceLogsAsks.drop()
	self.change(func(state *sidecarSupportViewState) {
		state.deviceLogs.stateId, state.deviceLogs.parts = "", nil
	})
}

// The row was switched off.
func (self *SidecarSupportViewController) RemoveDeviceLogs() {
	self.RemoveFile(sidecarSupportDeviceLogsKey)
	self.CloseDeviceLogs()
}
