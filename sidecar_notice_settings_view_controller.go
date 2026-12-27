//go:build !ios_extension && !js

package sdk

// sidecar_notice_settings_view_controller.go -- Settings > Notifications on a
// phone: which things may reach the person while the app is closed, and the hours
// in which they come without a sound. The choices are this phone's alone, and
// this person's: they go as they sign out. What the OS has turned off shows as
// blocked, and its choice stays for when the OS lets the app show it again.

import (
	"context"
	"slices"
)

// The rows: SidecarNoticeRow.KindId.
const (
	// approvals, mail that is held for the person's word, and the answers to their own requests
	SidecarNoticeRowApproval = "approval"
	// programs and sessions that ended on another device
	SidecarNoticeRowFinish = "finish"
	SidecarNoticeRowMail   = "mail"
	// new devices and recoveries
	SidecarNoticeRowSecurity = "security"
)

// Why a row shows nothing whatever its switch says: SidecarNoticeRow.BlockedId, "" for no reason.
const (
	// the phone's own settings have it off
	SidecarNoticeBlockedOs = "os"
)

// SidecarNoticeSettingsSnapshot.ErrorId, "" for none.
const (
	// the last change couldn't be written down, and was taken back
	SidecarNoticeErrorNotSaved = "not_saved"
)

type SidecarNoticeRow struct {
	// a SidecarNoticeRow* value
	KindId string `json:"kind_id"`
	// what the person chose, blocked or not
	On bool `json:"on"`
	// a SidecarNoticeBlocked* value
	BlockedId string `json:"blocked_id"`
}

type SidecarNoticeRowList struct {
	exportedList[*SidecarNoticeRow]
}

func NewSidecarNoticeRowList() *SidecarNoticeRowList {
	return &SidecarNoticeRowList{exportedList: *newExportedList[*SidecarNoticeRow]()}
}

// What the page draws. Immutable.
type SidecarNoticeSettingsSnapshot struct {
	Version int64                 `json:"version"`
	Rows    *SidecarNoticeRowList `json:"rows"`
	// The hours without a sound, in minutes after midnight on this phone's clock. They may end the next day, and the same
	// minute twice is the whole day.
	QuietOn         bool `json:"quiet_on"`
	QuietFromMinute int  `json:"quiet_from_minute"`
	QuietToMinute   int  `json:"quiet_to_minute"`
	// a SidecarNoticeError* value
	ErrorId string `json:"error_id"`
}

type SidecarNoticeSettingsListener interface {
	NoticeSettingsChanged()
}

// Where the choices are kept. Safe for concurrent use.
type sidecarNoticeSettingsSource interface {
	// the person's choices, and what the OS lets the app show. It may read a file
	settings() (settings sidecarAppNoticeSettings, allowed sidecarAppNotifications)
	// on the disk when it returns nil
	keep(settings sidecarAppNoticeSettings) error
	// calls changed when settings may answer something else
	listen(changed func()) (stop func())
}

// The snapshot's state. Immutable.
type sidecarNoticeSettingsState struct {
	isRead   bool
	settings sidecarAppNoticeSettings
	allowed  sidecarAppNotifications
	errorId  string
}

type SidecarNoticeSettingsViewController struct {
	*sidecarView[sidecarNoticeSettingsState]
	source sidecarNoticeSettingsSource
}

func newSidecarNoticeSettingsViewController(ownerCtx context.Context, source sidecarNoticeSettingsSource) *SidecarNoticeSettingsViewController {
	self := &SidecarNoticeSettingsViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarNoticeSettingsState{}, sidecarViewHooks[sidecarNoticeSettingsState]{
		start: func() {
			self.keep(newSub(source.listen(func() { self.do(self.read) })))
			self.read()
		},
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarNoticeSettingsViewController) AddListener(listener SidecarNoticeSettingsListener) Sub {
	return self.listen(listener.NoticeSettingsChanged)
}

func (self *SidecarNoticeSettingsViewController) GetSnapshot() *SidecarNoticeSettingsSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot. The page is short, so it is whole whatever version the caller has.
func (self *SidecarNoticeSettingsViewController) GetSnapshotSince(version int64) *SidecarNoticeSettingsSnapshot {
	state, nowVersion, _ := self.since(version)
	fromMinute, toMinute := state.settings.quietHours()
	snapshot := &SidecarNoticeSettingsSnapshot{
		Version: nowVersion, Rows: NewSidecarNoticeRowList(), QuietOn: state.settings.QuietOn, QuietFromMinute: fromMinute, QuietToMinute: toMinute,
		ErrorId: state.errorId,
	}
	if !state.isRead {
		return snapshot
	}
	for _, row := range []struct {
		id      string
		allowed bool
	}{
		{SidecarNoticeRowApproval, state.allowed.approvals},
		{SidecarNoticeRowFinish, state.allowed.finishes},
		{SidecarNoticeRowMail, state.allowed.mail},
		{SidecarNoticeRowSecurity, state.allowed.security},
	} {
		shown := &SidecarNoticeRow{KindId: row.id, On: !slices.Contains(state.settings.Off, row.id)}
		if !row.allowed {
			shown.BlockedId = SidecarNoticeBlockedOs
		}
		snapshot.Rows.Add(shown)
	}
	return snapshot
}

func (self *SidecarNoticeSettingsViewController) read() {
	settings, allowed := self.source.settings()
	self.change(func(state *sidecarNoticeSettingsState) {
		state.isRead, state.settings, state.allowed = true, settings, allowed
	})
}

// Turns one row on or off. A kind that isn't a row's changes nothing.
func (self *SidecarNoticeSettingsViewController) SetOn(kindId string, on bool) {
	if !slices.Contains([]string{SidecarNoticeRowApproval, SidecarNoticeRowFinish, SidecarNoticeRowMail, SidecarNoticeRowSecurity}, kindId) {
		return
	}
	self.set(func(settings *sidecarAppNoticeSettings) {
		off := slices.DeleteFunc(slices.Clone(settings.Off), func(id string) bool { return id == kindId })
		if !on {
			off = append(off, kindId)
			slices.Sort(off)
		}
		settings.Off = off
	})
}

// Turns the quiet hours on or off.
func (self *SidecarNoticeSettingsViewController) SetQuiet(on bool) {
	self.set(func(settings *sidecarAppNoticeSettings) { settings.QuietOn = on })
}

// Sets the quiet hours, in minutes after midnight. A minute that no day has changes nothing.
func (self *SidecarNoticeSettingsViewController) SetQuietHours(fromMinute int, toMinute int) {
	if fromMinute < 0 || sidecarNoticeDayMinutes <= fromMinute || toMinute < 0 || sidecarNoticeDayMinutes <= toMinute {
		return
	}
	self.set(func(settings *sidecarAppNoticeSettings) {
		settings.QuietFromMinute, settings.QuietToMinute, settings.QuietSet = fromMinute, toMinute, true
	})
}

// The person has read what ErrorId says.
func (self *SidecarNoticeSettingsViewController) DismissError() {
	self.do(func() { self.change(func(state *sidecarNoticeSettingsState) { state.errorId = "" }) })
}

// Shows a change at once, writes it down, and takes it back where it can't be written.
func (self *SidecarNoticeSettingsViewController) set(change func(settings *sidecarAppNoticeSettings)) {
	self.do(func() {
		before, _ := self.source.settings()
		after := before
		change(&after)
		self.change(func(state *sidecarNoticeSettingsState) { state.settings, state.errorId = after, "" })
		if err := self.source.keep(after); err != nil {
			self.change(func(state *sidecarNoticeSettingsState) {
				state.settings, state.errorId = before, SidecarNoticeErrorNotSaved
			})
		}
	})
}
