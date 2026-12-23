//go:build !sidecar_page

package sdk

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// In-app re-engagement (mmm/reengagement/PLAN.md "IN THE APP" 2 to 4; the
// owner's go of 2026-11-30): a local reminder after 14 and 30 days without a
// connection, a welcome-back sheet on the first start after 30 quiet days, and
// the offer of the platform's auto-connect after a successful connection. Every
// rule lives here, the same on every app; an app supplies the words, the
// notifications and the screens.
//
// Everything is decided on the device from what the device knows: when it was
// last connected, the Settings switch, the arm of the reminder test the plan
// response assigns (ExperimentSurfaceReengageReminder), and the dated "what
// changed" items the plan response carries (ReengageHighlight, the same facts
// the lapsed emails use). There is no push and no server-side targeting.
//
// The reminder. One pending notification per reminder day, both computed from
// the last connection and replaced on every connection, so a reminder fires
// only after a real quiet stretch: first at day 14, then at day 30, then
// nothing until the next connection. GetReminderPlan returns the complete
// pending set (LocalNotificationPlan) for the platform's scheduler; an app
// that runs code when a notification is due (the Android worker, a desktop
// timer) asks TakeDueReminder at that moment, which re-checks every rule and
// names the change known by then. Nothing is scheduled with the switch off,
// in the test's holdout arm, or without notification permission (the apps
// never ask for permission for this). Both arms report the schedule
// (reengage.reminder.scheduled, at most once per connection day) so the test
// reads reactivation within 7 days of the scheduled reminder on the same clock.
//
// The welcome-back sheet and the auto-connect offer are outside the test:
// every arm gets them. Auto-connect is offered, never turned on without the
// user's tap, and nothing here ever disconnects.
//
// The state is a small json file in the network space's local state dir, so a
// sign-out clears it with the rest of the space's settings. Each call reads
// the file, applies its change and writes it back under stateLock, so an app
// and its tunnel process sharing the dir lose no update to a stale copy. Safe
// for concurrent use.

// The plan response's surface for the reminder test, and the variant that
// means no reminders (ExperimentVariantHoldout). Any other variant, and no
// assignment at all (no test running), means reminders.
const ExperimentSurfaceReengageReminder = "reengagement.reminder"

// The "what changed" items the apps have words for, in the order they show
// (the server's reengagement.TemplateHighlights). Other ids are ignored.
const (
	ReengageHighlightConnectionFixes  = "connection_fixes"
	ReengageHighlightConnectionRegion = "connection_region"
	ReengageHighlightPostQuantum      = "post_quantum"
)

var reengageHighlightOrder = []string{
	ReengageHighlightConnectionFixes,
	ReengageHighlightConnectionRegion,
	ReengageHighlightPostQuantum,
}

// The "why did you stop" answers, the R2 email's five buttons in their order.
// The server records them as it records R2's one-tap answers.
const (
	ReengageReasonStopped   = "stopped"
	ReengageReasonSlow      = "slow"
	ReengageReasonNotNeeded = "not_needed"
	ReengageReasonSwitched  = "switched"
	ReengageReasonOther     = "other"
)

var reengageReasons = []string{
	ReengageReasonStopped,
	ReengageReasonSlow,
	ReengageReasonNotNeeded,
	ReengageReasonSwitched,
	ReengageReasonOther,
}

// ReengageReasons lists the answers in button order.
func ReengageReasons() *StringList {
	list := NewStringList()
	list.addAll(reengageReasons...)
	return list
}

// The auto-connect each platform offers.
const (
	// Apple: Connect On Demand (an NEOnDemandRuleConnect rule)
	ReengageAutoConnectOnDemand = "on_demand"
	// Android: the system's always-on VPN setting
	ReengageAutoConnectAlwaysOn = "always_on"
	// Windows and Linux: launch at sign-in, which restores the last connection
	ReengageAutoConnectLaunchAtStartup = "launch_at_startup"
)

// LocalNotificationKindReengageReminder marks a re-engagement reminder.
const LocalNotificationKindReengageReminder = "reengage.reminder"

const reengageStateFileName = ".reengage_in_app"

// The settings of the in-app re-engagement rules.
type reengageInAppSettings struct {
	// the quiet stretch before each reminder, in firing order; one pending
	// notification per entry, keyed by its whole days
	ReminderQuiets []time.Duration
	// reminders fire inside [ReminderWindowStart, ReminderWindowEnd) of the
	// local day; one due outside it moves to the window's next start
	ReminderWindowStart time.Duration
	ReminderWindowEnd   time.Duration
	// how early a due reminder may arrive and still count as due (scheduler
	// and clock jitter)
	ReminderEarlySlack time.Duration
	// the quiet stretch after which a start shows the welcome-back sheet
	WelcomeBackQuiet time.Duration
	// the least time between two welcome-back sheets
	WelcomeBackRepeat time.Duration
	// the most "what changed" items the sheet lists
	WelcomeBackMaxHighlights int
	// the product-updates email prompt comes after successful connections on
	// this many distinct local days: the first good week
	ProductUpdatesPromptConnectedDays int
}

func defaultReengageInAppSettings() *reengageInAppSettings {
	return &reengageInAppSettings{
		ReminderQuiets:                    []time.Duration{14 * 24 * time.Hour, 30 * 24 * time.Hour},
		ReminderWindowStart:               9 * time.Hour,
		ReminderWindowEnd:                 21 * time.Hour,
		ReminderEarlySlack:                5 * time.Minute,
		WelcomeBackQuiet:                  30 * 24 * time.Hour,
		WelcomeBackRepeat:                 90 * 24 * time.Hour,
		WelcomeBackMaxHighlights:          3,
		ProductUpdatesPromptConnectedDays: 7,
	}
}

// ReengageHighlight is one dated "what changed" item as the plan response
// carries it (`reengage_highlights`), one entry per platform the change
// reached: the server's highlight config (reengagement.yml `highlights`)
// with its `released` dates flattened.
type ReengageHighlight struct {
	Id string `json:"id"`
	// the platform the change reached (an EventPlatform* value), or "*" for
	// every platform without its own entry
	Platform string `json:"platform"`
	// RFC 3339; the day the change reached the platform's installable build
	ReleasedAt string `json:"released_at"`
	// ISO country codes the item is for; empty for every country
	Countries *StringList `json:"countries,omitempty"`
	// RFC 3339; the item is news only to a last connection in [from, to);
	// empty for no bound
	LastConnectFrom string `json:"last_connect_from,omitempty"`
	LastConnectTo   string `json:"last_connect_to,omitempty"`
}

type ReengageHighlightList struct {
	exportedList[*ReengageHighlight]
}

func NewReengageHighlightList() *ReengageHighlightList {
	return &ReengageHighlightList{
		exportedList: *newExportedList[*ReengageHighlight](),
	}
}

// LocalNotification is one notification an app keeps pending with the
// platform's scheduler. The key is the platform identifier: scheduling a key
// again replaces what is pending under it.
type LocalNotification struct {
	Key string `json:"key"`
	// what the notification is (LocalNotificationKind*); the app maps it, and
	// Highlight, to its words
	Kind string `json:"kind"`
	// unix milliseconds
	FireAtUnixMillis int64 `json:"fire_at_unix_millis"`
	// a reminder: the quiet days it marks
	Day int `json:"day"`
	// a reminder: the change it names (ReengageHighlight*), "" for the
	// neutral line
	Highlight string `json:"highlight"`
	// a trial reminder (LocalNotificationKindTrialReminder,
	// subscription_state.go): the trial it reminds of, for the date and the
	// price, and the localizations keys of its title ({date}) and body
	// ({price} when it names one); nil and "" for every other kind
	Trial    *TrialStatus `json:"trial,omitempty"`
	TitleKey string       `json:"title_key,omitempty"`
	BodyKey  string       `json:"body_key,omitempty"`
}

type LocalNotificationList struct {
	exportedList[*LocalNotification]
}

func NewLocalNotificationList() *LocalNotificationList {
	return &LocalNotificationList{
		exportedList: *newExportedList[*LocalNotification](),
	}
}

// LocalNotificationPlan is the complete pending set of one family of local
// notifications. The app cancels every key in Keys, then schedules each of
// Notifications under its key. Another feature's notifications are another
// family with their own keys, so one platform scheduler serves every family.
type LocalNotificationPlan struct {
	Keys          *StringList            `json:"keys"`
	Notifications *LocalNotificationList `json:"notifications"`
}

// ReengageWelcomeBack is the welcome-back sheet to show now.
type ReengageWelcomeBack struct {
	// whole days since the last connection
	QuietDays int `json:"quiet_days"`
	// the changes since the last connection that apply to this device, at
	// most three, in the order to show (ReengageHighlight*)
	Highlights *StringList `json:"highlights"`
}

// The persisted state. Times are unix milliseconds, 0 for none.
type reengageState struct {
	// the last moment this device was seen connected
	LastConnectedAt int64 `json:"last_connected_at,omitempty"`
	// the Settings switch, which defaults on
	RemindersOff bool `json:"reminders_off,omitempty"`
	// the reminder test's assignment from the last plan response; empty when
	// no test assigns the surface
	ReminderExperimentId string `json:"reminder_experiment_id,omitempty"`
	ReminderVariant      string `json:"reminder_variant,omitempty"`
	// the plan response's items; nil until a server sends them
	Highlights []*ReengageHighlight `json:"highlights,omitempty"`
	// the device's region setting (ISO country code), for country-scoped items
	Region string `json:"region,omitempty"`
	// the stretch (its LastConnectedAt) whose schedule was last reported
	ReportedConnectedAt int64 `json:"reported_connected_at,omitempty"`
	// the stretch (its LastConnectedAt) and days of the reminders handed out
	// by TakeDueReminder
	DeliveredConnectedAt int64 `json:"delivered_connected_at,omitempty"`
	DeliveredDays        []int `json:"delivered_days,omitempty"`
	WelcomeBackShownAt   int64 `json:"welcome_back_shown_at,omitempty"`
	// the quiet days the last sheet showed for, for its follow-up events
	WelcomeBackQuietDays int `json:"welcome_back_quiet_days,omitempty"`
	// when the auto-connect offer was shown, or found not needed
	AutoConnectOfferedAt int64 `json:"auto_connect_offered_at,omitempty"`
	// the distinct local days this device was seen connected, counted up to
	// the product-updates prompt's need, and the last day counted (the
	// device's date then, 2006-01-02)
	ConnectedDays    int    `json:"connected_days,omitempty"`
	LastConnectedDay string `json:"last_connected_day,omitempty"`
	// when the product-updates email prompt was shown, or found not needed
	// (the network has an email login or an address on file); it never
	// shows after either
	ProductUpdatesPromptSettledAt int64 `json:"product_updates_prompt_settled_at,omitempty"`
}

// ReengageInApp holds one network space's in-app re-engagement state.
type ReengageInApp struct {
	stateLock sync.Mutex

	settings  *reengageInAppSettings
	statePath string
	platform  string
	now       func() time.Time
	emit      func(*ClientEvent)
	// whether this instance reports the schedule; one without an event queue
	// leaves the report to an instance that can send it
	reports bool

	// the state when there is no local state dir
	memoryState *reengageState
}

// NewReengageInApp opens the state of a network space. platform is the app's
// EventPlatform* value; eventQueue receives the program's events (nil sends
// none).
func NewReengageInApp(networkSpace *NetworkSpace, platform string, eventQueue *ClientEventQueue) *ReengageInApp {
	statePath := ""
	if networkSpace != nil {
		if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
			if localState := asyncLocalState.GetLocalState(); localState != nil {
				statePath = filepath.Join(localState.localStorageDir, reengageStateFileName)
			}
		}
	}
	return newReengageInAppWithQueue(statePath, platform, eventQueue)
}

// NewReengageInAppInDir opens the state in stateDir instead of the network
// space's local state dir, for an app whose tunnel runs in a process with its
// own space dir: the apple app and its packet tunnel both open one dir in
// their app group, so a connection the tunnel keeps while the app is closed
// (Connect On Demand) restarts the quiet stretch too, and no reminder fires
// during it. A sign-out does not clear such a dir, so the app calls Reset at
// sign-out. eventQueue may be nil (the tunnel has none): such an instance
// never reports the schedule, and the app's reports it when it next runs.
func NewReengageInAppInDir(stateDir string, platform string, eventQueue *ClientEventQueue) *ReengageInApp {
	statePath := ""
	if stateDir = strings.TrimSpace(stateDir); stateDir != "" {
		os.MkdirAll(stateDir, LocalStorageDirectoryPermissions)
		statePath = filepath.Join(stateDir, reengageStateFileName)
	}
	return newReengageInAppWithQueue(statePath, platform, eventQueue)
}

func newReengageInAppWithQueue(statePath string, platform string, eventQueue *ClientEventQueue) *ReengageInApp {
	if eventQueue == nil {
		return newReengageInApp(defaultReengageInAppSettings(), statePath, platform, time.Now, func(event *ClientEvent) {}, false)
	}
	return newReengageInApp(defaultReengageInAppSettings(), statePath, platform, time.Now, eventQueue.Add, true)
}

func newReengageInApp(
	settings *reengageInAppSettings,
	statePath string,
	platform string,
	now func() time.Time,
	emit func(*ClientEvent),
	reports bool,
) *ReengageInApp {
	return &ReengageInApp{
		settings:    settings,
		statePath:   statePath,
		platform:    strings.ToLower(strings.TrimSpace(platform)),
		now:         now,
		emit:        emit,
		reports:     reports,
		memoryState: &reengageState{},
	}
}

// Reset clears the state, as a sign-out clears the network space's dir: call
// it at sign-out for an instance opened with NewReengageInAppInDir, then
// cancel ReengageReminderKeys.
func (self *ReengageInApp) Reset() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.statePath != "" {
		os.Remove(self.statePath)
	}
	self.memoryState = &reengageState{}
}

// update applies change to the state read now and writes it back when change
// reports a change. The events change returns are sent after the lock.
func (self *ReengageInApp) update(change func(state *reengageState, now time.Time) (changed bool, events []*ClientEvent)) {
	var events []*ClientEvent
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		state := self.loadLocked()
		changed := false
		changed, events = change(state, self.now())
		if changed {
			self.saveLocked(state)
		}
	}()
	for _, event := range events {
		if event != nil {
			self.emit(event)
		}
	}
}

// read runs read on the state read now.
func (self *ReengageInApp) read(read func(state *reengageState, now time.Time)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	read(self.loadLocked(), self.now())
}

// loadLocked reads the state file; a missing or corrupt file is the empty
// state (everything off but the switch, which defaults on).
func (self *ReengageInApp) loadLocked() *reengageState {
	if self.statePath == "" {
		state := *self.memoryState
		state.DeliveredDays = append([]int(nil), self.memoryState.DeliveredDays...)
		state.Highlights = append([]*ReengageHighlight(nil), self.memoryState.Highlights...)
		return &state
	}
	state := &reengageState{}
	if data, err := os.ReadFile(self.statePath); err == nil {
		if err := json.Unmarshal(data, state); err != nil {
			return &reengageState{}
		}
	}
	return state
}

// saveLocked writes the state through a temporary file and a rename, so a
// reader never sees half a file.
func (self *ReengageInApp) saveLocked(state *reengageState) {
	if self.statePath == "" {
		self.memoryState = state
		return
	}
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	tempPath := fmt.Sprintf("%s.%s.tmp", self.statePath, strings.ReplaceAll(NewId().String(), "-", ""))
	if err := os.WriteFile(tempPath, data, LocalStorageFilePermissions); err != nil {
		os.Remove(tempPath)
		return
	}
	if err := os.Rename(tempPath, self.statePath); err != nil {
		os.Remove(tempPath)
	}
}

// RecordConnected marks the device connected now, which restarts the quiet
// stretch, and returns the reminders to keep pending from now
// (GetReminderPlan). Call it when the tunnel connects, at each start or
// foreground while it is connected, and when it stops after being connected,
// and reschedule from the plan it returns. A connection on a new local day
// (utcOffsetSeconds) also counts toward the product-updates prompt.
func (self *ReengageInApp) RecordConnected(notificationsPermitted bool, utcOffsetSeconds int) *LocalNotificationPlan {
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		nowMillis := now.UnixMilli()
		if nowMillis <= state.LastConnectedAt {
			return false, nil
		}
		state.LastConnectedAt = nowMillis
		// a connection on a later local day counts toward the product-updates
		// prompt, up to the days it needs (dates in this form sort as
		// strings, so a zone change back a day counts nothing twice)
		day := now.In(time.FixedZone("", utcOffsetSeconds)).Format("2006-01-02")
		if state.LastConnectedDay < day && state.ConnectedDays < self.settings.ProductUpdatesPromptConnectedDays {
			state.ConnectedDays += 1
			state.LastConnectedDay = day
		}
		return true, nil
	})
	return self.GetReminderPlan(notificationsPermitted, utcOffsetSeconds)
}

// GetQuietDays is the whole days since the device was last connected, -1 when
// it has never been seen connected.
func (self *ReengageInApp) GetQuietDays() int {
	quietDays := -1
	self.read(func(state *reengageState, now time.Time) {
		if state.LastConnectedAt != 0 {
			quietDays = quietDaysSince(state.LastConnectedAt, now)
		}
	})
	return quietDays
}

func quietDaysSince(lastConnectedAt int64, now time.Time) int {
	quiet := now.Sub(time.UnixMilli(lastConnectedAt))
	if quiet < 0 {
		return 0
	}
	return int(quiet / (24 * time.Hour))
}

// GetRemindersEnabled is the Settings switch, on unless the user turned it off.
func (self *ReengageInApp) GetRemindersEnabled() bool {
	enabled := true
	self.read(func(state *reengageState, now time.Time) {
		enabled = !state.RemindersOff
	})
	return enabled
}

// SetRemindersEnabled sets the Settings switch; reschedule from
// GetReminderPlan after.
func (self *ReengageInApp) SetRemindersEnabled(enabled bool) {
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if state.RemindersOff == !enabled {
			return false, nil
		}
		state.RemindersOff = !enabled
		return true, []*ClientEvent{newReengageReminderSettingChangedEvent(enabled)}
	})
}

// SetPlan takes a plan response (SubscriptionBalanceResult): the reminder
// test's assignment, cleared when no test assigns the surface, and the dated
// "what changed" items when the response carries them. Call it with every
// plan response the app reads.
func (self *ReengageInApp) SetPlan(result *SubscriptionBalanceResult) {
	if result == nil {
		return
	}
	experimentId, variant := "", ""
	if result.Experiments != nil {
		if assignment := result.Experiments.ForSurface(ExperimentSurfaceReengageReminder); assignment != nil {
			experimentId, variant = assignment.ExperimentId, assignment.Variant
		}
	}
	var highlights []*ReengageHighlight
	if result.ReengageHighlights != nil {
		highlights = []*ReengageHighlight{}
		for _, highlight := range result.ReengageHighlights.getAll() {
			if highlight != nil && highlight.Id != "" {
				highlights = append(highlights, highlight)
			}
		}
	}
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		changed := state.ReminderExperimentId != experimentId || state.ReminderVariant != variant
		state.ReminderExperimentId, state.ReminderVariant = experimentId, variant
		// an older server sends no list: keep the last one. The plan response
		// is polled, so an unchanged list writes nothing.
		if highlights != nil && !reengageHighlightsEqual(state.Highlights, highlights) {
			state.Highlights = highlights
			changed = true
		}
		return changed, nil
	})
}

func reengageHighlightsEqual(a []*ReengageHighlight, b []*ReengageHighlight) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	aJson, aErr := json.Marshal(a)
	bJson, bErr := json.Marshal(b)
	return aErr == nil && bErr == nil && string(aJson) == string(bJson)
}

// SetDeviceRegion sets the device's region setting (an ISO country code, never
// from the network), which country-scoped items read.
func (self *ReengageInApp) SetDeviceRegion(region string) {
	region = strings.ToUpper(strings.TrimSpace(region))
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if state.Region == region {
			return false, nil
		}
		state.Region = region
		return true, nil
	})
}

// reminderDays are the whole days of the reminders, in firing order.
func (self *ReengageInApp) reminderDays() []int {
	days := make([]int, 0, len(self.settings.ReminderQuiets))
	for _, quiet := range self.settings.ReminderQuiets {
		days = append(days, int(quiet/(24*time.Hour)))
	}
	return days
}

func reengageReminderKey(day int) string {
	return fmt.Sprintf("%s.%d", LocalNotificationKindReengageReminder, day)
}

// ReengageReminderKeys lists every reminder key, for an app that cancels them
// without a plan.
func ReengageReminderKeys() *StringList {
	keys := NewStringList()
	for _, quiet := range defaultReengageInAppSettings().ReminderQuiets {
		keys.Add(reengageReminderKey(int(quiet / (24 * time.Hour))))
	}
	return keys
}

// reminderFireAt is when a reminder after quiet fires: the moment the stretch
// completes, moved into the local daytime window. utcOffsetSeconds is the
// device's current offset from UTC.
func (self *ReengageInApp) reminderFireAt(lastConnectedAt int64, quiet time.Duration, utcOffsetSeconds int) time.Time {
	zone := time.FixedZone("", utcOffsetSeconds)
	fireAt := time.UnixMilli(lastConnectedAt).Add(quiet).In(zone)
	day := time.Date(fireAt.Year(), fireAt.Month(), fireAt.Day(), 0, 0, 0, 0, zone)
	windowStart := day.Add(self.settings.ReminderWindowStart)
	windowEnd := day.Add(self.settings.ReminderWindowEnd)
	if fireAt.Before(windowStart) {
		fireAt = windowStart
	} else if !fireAt.Before(windowEnd) {
		fireAt = time.Date(fireAt.Year(), fireAt.Month(), fireAt.Day()+1, 0, 0, 0, 0, zone).Add(self.settings.ReminderWindowStart)
	}
	return fireAt.UTC()
}

// remindersDeliverable reports whether reminders may notify at all: the switch
// is on, the test does not hold the device out, and the app may notify.
func remindersDeliverable(state *reengageState, notificationsPermitted bool) bool {
	return !state.RemindersOff && state.ReminderVariant != ExperimentVariantHoldout && notificationsPermitted
}

// GetReminderPlan is the reminders to keep pending now: cancel every key in
// the plan, then schedule its notifications. notificationsPermitted is whether
// the platform lets the app notify (never asked for this); utcOffsetSeconds is
// the device's current offset from UTC. A device never seen connected, the
// switch off, the holdout arm or no permission schedules nothing. On the first
// plan of each connection day it reports the schedule, in both arms.
func (self *ReengageInApp) GetReminderPlan(notificationsPermitted bool, utcOffsetSeconds int) *LocalNotificationPlan {
	plan := &LocalNotificationPlan{
		Keys:          NewStringList(),
		Notifications: NewLocalNotificationList(),
	}
	days := self.reminderDays()
	for _, day := range days {
		plan.Keys.Add(reengageReminderKey(day))
	}
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if state.LastConnectedAt == 0 {
			return false, nil
		}
		highlight := ""
		if highlights := self.highlightsLocked(state, state.LastConnectedAt, now, 1); 0 < len(highlights) {
			highlight = highlights[0]
		}
		deliverable := remindersDeliverable(state, notificationsPermitted)
		var events []*ClientEvent
		changed := false
		reported := false
		for i, quiet := range self.settings.ReminderQuiets {
			fireAt := self.reminderFireAt(state.LastConnectedAt, quiet, utcOffsetSeconds)
			if !now.Before(fireAt) {
				// fired, or would have
				continue
			}
			// the schedule report names the first reminder still ahead
			if !reported {
				reported = true
				if self.reports && !sameUtcDay(state.ReportedConnectedAt, state.LastConnectedAt) {
					state.ReportedConnectedAt = state.LastConnectedAt
					changed = true
					events = append(events, newReengageReminderScheduledEvent(
						state.ReminderExperimentId,
						state.ReminderVariant,
						days[i],
						int64(fireAt.Sub(now)/time.Second),
						notificationsPermitted,
						!state.RemindersOff,
						highlight,
					))
				}
			}
			if !deliverable {
				continue
			}
			plan.Notifications.Add(&LocalNotification{
				Key:              reengageReminderKey(days[i]),
				Kind:             LocalNotificationKindReengageReminder,
				FireAtUnixMillis: fireAt.UnixMilli(),
				Day:              days[i],
				Highlight:        highlight,
			})
		}
		return changed, events
	})
	return plan
}

func sameUtcDay(aMillis int64, bMillis int64) bool {
	if aMillis == 0 || bMillis == 0 {
		return false
	}
	a := time.UnixMilli(aMillis).UTC()
	b := time.UnixMilli(bMillis).UTC()
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

// TakeDueReminder is the reminder for day to post now, or nil: for an app
// that runs code when a reminder comes due (the Android worker, a desktop
// timer). It re-checks every rule at that moment: the device has been quiet
// for the whole stretch (no connection moved it), the switch, the arm, the
// permission, and the later reminder not already due; and it names the change
// known now. A reminder is handed out once per stretch.
func (self *ReengageInApp) TakeDueReminder(day int, notificationsPermitted bool) *LocalNotification {
	var reminder *LocalNotification
	days := self.reminderDays()
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if state.LastConnectedAt == 0 || !remindersDeliverable(state, notificationsPermitted) {
			return false, nil
		}
		index := -1
		for i, d := range days {
			if d == day {
				index = i
				break
			}
		}
		if index < 0 {
			return false, nil
		}
		lastConnectedAt := time.UnixMilli(state.LastConnectedAt)
		if now.Add(self.settings.ReminderEarlySlack).Before(lastConnectedAt.Add(self.settings.ReminderQuiets[index])) {
			// connected since it was scheduled
			return false, nil
		}
		if index+1 < len(days) && !now.Before(lastConnectedAt.Add(self.settings.ReminderQuiets[index+1])) {
			// the later reminder is due: one notification, never two
			return false, nil
		}
		if state.DeliveredConnectedAt == state.LastConnectedAt {
			for _, d := range state.DeliveredDays {
				if d == day {
					return false, nil
				}
			}
		} else {
			state.DeliveredConnectedAt = state.LastConnectedAt
			state.DeliveredDays = nil
		}
		state.DeliveredDays = append(state.DeliveredDays, day)
		highlight := ""
		if highlights := self.highlightsLocked(state, state.LastConnectedAt, now, 1); 0 < len(highlights) {
			highlight = highlights[0]
		}
		reminder = &LocalNotification{
			Key:              reengageReminderKey(day),
			Kind:             LocalNotificationKindReengageReminder,
			FireAtUnixMillis: now.UnixMilli(),
			Day:              day,
			Highlight:        highlight,
		}
		return true, nil
	})
	return reminder
}

// RecordReminderOpened records that the user opened the app from a reminder
// (its Day and Highlight).
func (self *ReengageInApp) RecordReminderOpened(day int, highlight string) {
	self.emit(newReengageReminderOpenedEvent(day, highlight))
}

// GetWelcomeBack is the welcome-back sheet to show at this start, or nil: the
// device was last seen connected at least 30 days ago (never on a fresh
// install, which has no connection on record) and no sheet showed in the last
// 90 days. Ask it at each start; call WelcomeBackShown when the sheet shows.
func (self *ReengageInApp) GetWelcomeBack() *ReengageWelcomeBack {
	var welcomeBack *ReengageWelcomeBack
	self.read(func(state *reengageState, now time.Time) {
		welcomeBack = self.welcomeBackLocked(state, now)
	})
	return welcomeBack
}

func (self *ReengageInApp) welcomeBackLocked(state *reengageState, now time.Time) *ReengageWelcomeBack {
	if state.LastConnectedAt == 0 {
		return nil
	}
	if now.Before(time.UnixMilli(state.LastConnectedAt).Add(self.settings.WelcomeBackQuiet)) {
		return nil
	}
	if state.WelcomeBackShownAt != 0 && now.Before(time.UnixMilli(state.WelcomeBackShownAt).Add(self.settings.WelcomeBackRepeat)) {
		return nil
	}
	highlights := NewStringList()
	highlights.addAll(self.highlightsLocked(state, state.LastConnectedAt, now, self.settings.WelcomeBackMaxHighlights)...)
	return &ReengageWelcomeBack{
		QuietDays:  quietDaysSince(state.LastConnectedAt, now),
		Highlights: highlights,
	}
}

// WelcomeBackShown records that the sheet showed, which starts its 90 days.
func (self *ReengageInApp) WelcomeBackShown() {
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		welcomeBack := self.welcomeBackLocked(state, now)
		if welcomeBack == nil {
			return false, nil
		}
		state.WelcomeBackShownAt = now.UnixMilli()
		state.WelcomeBackQuietDays = welcomeBack.QuietDays
		return true, []*ClientEvent{newReengageWelcomeBackShownEvent(welcomeBack.QuietDays, welcomeBack.Highlights.Len())}
	})
}

// WelcomeBackConnect records the sheet's Connect tap; the app then connects.
func (self *ReengageInApp) WelcomeBackConnect() {
	self.emit(newReengageWelcomeBackEvent(EventReengageWelcomeBackConnect, self.welcomeBackQuietDays()))
}

// WelcomeBackDismissed records that the sheet closed without a connection.
func (self *ReengageInApp) WelcomeBackDismissed() {
	self.emit(newReengageWelcomeBackEvent(EventReengageWelcomeBackDismissed, self.welcomeBackQuietDays()))
}

func (self *ReengageInApp) welcomeBackQuietDays() int {
	quietDays := 0
	self.read(func(state *reengageState, now time.Time) {
		quietDays = state.WelcomeBackQuietDays
	})
	return quietDays
}

// SubmitStopReason sends a "why did you stop" answer (ReengageReason*) from
// the welcome-back sheet; false for an answer outside the five. The server
// routes it as an R2 answer. For ReengageReasonOther the app also opens its
// feedback screen.
func (self *ReengageInApp) SubmitStopReason(reason string) bool {
	reason = strings.TrimSpace(reason)
	for _, r := range reengageReasons {
		if r == reason {
			self.emit(newReengageReasonSubmittedEvent(reason, reengageReasonSurfaceWelcomeBack))
			return true
		}
	}
	return false
}

// ShouldOfferAutoConnect reports, right after a successful connection, whether
// to offer the platform's auto-connect now: once per device, never before a
// connection, not where the platform has none to offer (available false), and
// not when it is already on, which settles the offer for good.
func (self *ReengageInApp) ShouldOfferAutoConnect(available bool, alreadyOn bool) bool {
	offer := false
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if state.AutoConnectOfferedAt != 0 || state.LastConnectedAt == 0 || !available {
			return false, nil
		}
		if alreadyOn {
			state.AutoConnectOfferedAt = now.UnixMilli()
			return true, nil
		}
		offer = true
		return false, nil
	})
	return offer
}

// AutoConnectOfferShown records that the offer of kind
// (ReengageAutoConnect*) showed; it is not offered again.
func (self *ReengageInApp) AutoConnectOfferShown(kind string) {
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		changed := false
		if state.AutoConnectOfferedAt == 0 {
			state.AutoConnectOfferedAt = now.UnixMilli()
			changed = true
		}
		return changed, []*ClientEvent{newReengageAutoConnectEvent(EventReengageAutoConnectShown, kind)}
	})
}

// AutoConnectOfferAccepted records the offer's "turn on" tap (for always-on,
// the tap that opens the system's VPN settings).
func (self *ReengageInApp) AutoConnectOfferAccepted(kind string) {
	self.emit(newReengageAutoConnectEvent(EventReengageAutoConnectAccepted, kind))
}

// AutoConnectOfferDismissed records that the offer closed without the tap.
func (self *ReengageInApp) AutoConnectOfferDismissed(kind string) {
	self.emit(newReengageAutoConnectEvent(EventReengageAutoConnectDismissed, kind))
}

// The product-updates email prompt (product_updates_email.go): one gentle
// prompt after the first good week, successful connections on 7 distinct
// local days, for a network with nowhere to send product updates. It only
// points to the account Settings row (the tick and its email field); it
// collects nothing itself. It shows once per device and never again, whatever
// the answer. RecordConnected counts the days, including the connections an
// iOS tunnel records while the app is closed.

// ProductUpdatesPromptDue reports, from this device alone, whether the prompt
// may be due: the days are reached and it has neither shown nor been found
// not needed. Ask it at a start or foreground on the main screen, when no
// other sheet shows (the welcome-back sheet goes first); only when it is true
// does the app read the preferences for ShouldShowProductUpdatesPrompt.
func (self *ReengageInApp) ProductUpdatesPromptDue() bool {
	due := false
	self.read(func(state *reengageState, now time.Time) {
		due = self.productUpdatesPromptDueLocked(state)
	})
	return due
}

func (self *ReengageInApp) productUpdatesPromptDueLocked(state *reengageState) bool {
	return state.ProductUpdatesPromptSettledAt == 0 &&
		self.settings.ProductUpdatesPromptConnectedDays <= state.ConnectedDays
}

// ShouldShowProductUpdatesPrompt reports whether to show the prompt now: it is
// due (ProductUpdatesPromptDue) and the network is eligible
// (ProductUpdatesView.PromptEligible: no email login and no address on file).
// A network that is not eligible settles the prompt for good, so it is not
// asked again. Call ProductUpdatesPromptShown when it shows.
func (self *ReengageInApp) ShouldShowProductUpdatesPrompt(eligible bool) bool {
	show := false
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if !self.productUpdatesPromptDueLocked(state) {
			return false, nil
		}
		if !eligible {
			state.ProductUpdatesPromptSettledAt = now.UnixMilli()
			return true, nil
		}
		show = true
		return false, nil
	})
	return show
}

// ProductUpdatesPromptShown records that the prompt showed: it never shows
// again, whether it is answered, dismissed or left.
func (self *ReengageInApp) ProductUpdatesPromptShown() {
	self.update(func(state *reengageState, now time.Time) (bool, []*ClientEvent) {
		if state.ProductUpdatesPromptSettledAt != 0 {
			return false, nil
		}
		state.ProductUpdatesPromptSettledAt = now.UnixMilli()
		return true, []*ClientEvent{newProductUpdatesPromptEvent(EventProductUpdatesPromptShown, state.ConnectedDays)}
	})
}

// ProductUpdatesPromptOpened records the prompt's "Open Settings" tap; the app
// then opens account Settings at the product-updates row, and a tick turned on
// there records ProductUpdatesSurfacePrompt.
func (self *ReengageInApp) ProductUpdatesPromptOpened() {
	self.emit(newProductUpdatesPromptEvent(EventProductUpdatesPromptOpened, self.connectedDays()))
}

// ProductUpdatesPromptDismissed records that the prompt closed without the tap.
func (self *ReengageInApp) ProductUpdatesPromptDismissed() {
	self.emit(newProductUpdatesPromptEvent(EventProductUpdatesPromptDismissed, self.connectedDays()))
}

func (self *ReengageInApp) connectedDays() int {
	connectedDays := 0
	self.read(func(state *reengageState, now time.Time) {
		connectedDays = state.ConnectedDays
	})
	return connectedDays
}

// highlightsLocked are the items news to this device as of now, at most limit,
// in order: released for the platform (its own entry, else "*") in the
// device's region, after since (the last connection) and no later than now,
// and inside the item's last-connection bounds. The server's rule
// (reengagement Highlight.applies) on the device's own facts.
func (self *ReengageInApp) highlightsLocked(state *reengageState, since int64, now time.Time, limit int) []string {
	out := []string{}
	sinceTime := time.UnixMilli(since)
	for _, id := range reengageHighlightOrder {
		if limit <= len(out) {
			break
		}
		var entry *ReengageHighlight
		for _, highlight := range state.Highlights {
			if highlight == nil || highlight.Id != id {
				continue
			}
			platform := strings.ToLower(strings.TrimSpace(highlight.Platform))
			if platform == self.platform {
				entry = highlight
				break
			}
			if platform == "*" && entry == nil {
				entry = highlight
			}
		}
		if entry == nil {
			continue
		}
		if entry.Countries != nil && 0 < entry.Countries.Len() {
			inRegion := false
			for _, country := range entry.Countries.getAll() {
				if state.Region != "" && strings.EqualFold(strings.TrimSpace(country), state.Region) {
					inRegion = true
					break
				}
			}
			if !inRegion {
				continue
			}
		}
		releasedAt, ok := parseReengageTime(entry.ReleasedAt)
		if !ok || releasedAt.After(now) || !releasedAt.After(sinceTime) {
			continue
		}
		if from, ok := parseReengageTime(entry.LastConnectFrom); ok && sinceTime.Before(from) {
			continue
		}
		if to, ok := parseReengageTime(entry.LastConnectTo); ok && !sinceTime.Before(to) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// parseReengageTime reads an RFC 3339 time or a plain date (UTC midnight).
func parseReengageTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, true
	}
	if t, err := time.Parse("2006-01-02", value); err == nil {
		return t, true
	}
	return time.Time{}, false
}
