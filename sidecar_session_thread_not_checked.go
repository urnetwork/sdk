//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_not_checked.go -- what a thread holds that nobody checked (DESIGN.md owner decision 1125,
// DESIGN-UI.md D-UI-73): entries of a device that was removed before any device of the person had read them. The thread
// says it once for each such device, and shows, copies and searches them as any other.

import (
	"cmp"
	"context"
	"maps"
	"slices"
)

// One removed device's entries in a thread that nobody checked.
type SidecarThreadNotChecked struct {
	DeviceId string `json:"device_id"`
	// its name, or the start of its id where it has none
	DeviceName string `json:"device_name"`
	EntryCount int    `json:"entry_count"`
}

type SidecarThreadNotCheckedList struct {
	exportedList[*SidecarThreadNotChecked]
}

func NewSidecarThreadNotCheckedList() *SidecarThreadNotCheckedList {
	return &SidecarThreadNotCheckedList{
		exportedList: *newExportedList[*SidecarThreadNotChecked](),
	}
}

// What a page says of its whole run.
type sidecarThreadUncheckedRun struct {
	deviceId   string
	entryCount int
}

// Keeps what a page of a run says of it. A run that a device took in since is checked.
func (self *sidecarThreadPages) noteUnchecked(runId string, page *sidecarThreadRecordPage) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if page.uncheckedFromId == "" {
		delete(self.uncheckedRuns, runId)
		return
	}
	if self.uncheckedRuns == nil {
		self.uncheckedRuns = map[string]sidecarThreadUncheckedRun{}
	}
	self.uncheckedRuns[runId] = sidecarThreadUncheckedRun{deviceId: page.uncheckedFromId, entryCount: page.uncheckedCount}
}

// What nobody checked in the runs read so far, a row for each device in the order of their ids, and the names of those
// whose erasure hides one of rows.
func (self *sidecarThreadPages) nameNotChecked(ctx context.Context, rows []*SidecarThreadRow) []*SidecarThreadNotChecked {
	counts := func() map[string]int {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		counts := map[string]int{}
		for _, run := range self.uncheckedRuns {
			counts[run.deviceId] += run.entryCount
		}
		return counts
	}()
	hides := slices.ContainsFunc(rows, func(row *SidecarThreadRow) bool { return row.goneDeviceId != "" })
	if len(counts) == 0 && !hides {
		return nil
	}
	names := self.namesOfDevices(ctx)
	nameOf := func(deviceId string) string {
		return cmp.Or(names[deviceId], sidecarSessionIdStart(deviceId))
	}
	for _, row := range rows {
		if row.goneDeviceId != "" {
			row.GoneDevice = nameOf(row.goneDeviceId)
		}
	}
	notChecked := []*SidecarThreadNotChecked{}
	for _, deviceId := range slices.Sorted(maps.Keys(counts)) {
		notChecked = append(notChecked, &SidecarThreadNotChecked{DeviceId: deviceId, DeviceName: nameOf(deviceId), EntryCount: counts[deviceId]})
	}
	return notChecked
}

// The names of the person's devices, removed ones too, read once. Nil while they can't be read.
func (self *sidecarThreadPages) namesOfDevices(ctx context.Context) map[string]string {
	held := func() map[string]string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.deviceNames
	}()
	source, ok := self.source.(sidecarThreadDevices)
	if held != nil || !ok {
		return held
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarThreadNamesWait)
	defer cancel()
	read, err := source.deviceNames(ctx)
	if err != nil {
		return nil
	}
	names := map[string]string{}
	for id, name := range read {
		names[id.String()] = name
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.deviceNames = names
	return names
}
