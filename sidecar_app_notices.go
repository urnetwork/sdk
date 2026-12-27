//go:build !ios_extension && !js

package sdk

// What the notices of a closed phone are about, which of them its person wants, and when they are quiet (DESIGN.md §18.7).
// What a wake finds, and what of it was told, is sidecar_app_host_wake.go's.
//
//	kinds    approval, held, security, finish, mail and answer: SidecarWakeNotice.KindId
//	wanted   what the OS lets the app show (SetNotificationsAllowed), less what the person turned off on the app's own page
//	         (sidecar_notice_settings_view_controller.go). What isn't wanted wakes nobody, and isn't told
//	many     more than sidecarAppWakeNoticeMax new things of one kind are one notice with their number, in place of the last
//	         such one. It goes once none of them waits any more
//	quiet    in the person's quiet hours a notice comes without a sound (SidecarWakeNotice.Quiet), and none waits for the
//	         morning. One about their account's security always sounds

import (
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What a notice is about, beside sidecar_app_host_wake.go's: SidecarWakeNotice.KindId.
const (
	// a mail that one of the person's agents made is held for their word
	SidecarWakeNoticeHeld = "held"
	// a device or a recovery asks for a way into their account, or got in
	SidecarWakeNoticeSecurity = "security"
	// a program or a session of theirs ended on another of their devices
	SidecarWakeNoticeFinish = "finish"
)

// Why it ended: a finish notice's ReasonId.
const (
	SidecarWakeReasonGoalDone       = "goal_done"
	SidecarWakeReasonStopped        = "stopped"
	SidecarWakeReasonFailed         = "failed"
	SidecarWakeReasonScheduleFailed = "schedule_failed"
	SidecarWakeReasonSchedulePaused = "schedule_paused"
	// a session has its answer, or a question
	SidecarWakeReasonAnswered = "answered"
)

// What ended: a finish notice's PlaceId.
const (
	SidecarWakePlaceProgram = "program"
	SidecarWakePlaceSession = "session"
)

// What the OS lets the app show, each as its own switch says where it has one for each.
type SidecarNotificationsAllowed struct {
	// approvals, held mail, and the answers to the person's own requests
	Approvals bool `json:"approvals"`
	Mail      bool `json:"mail"`
	Finishes  bool `json:"finishes"`
	Security  bool `json:"security"`
}

func NewSidecarNotificationsAllowed() *SidecarNotificationsAllowed {
	return &SidecarNotificationsAllowed{}
}

// The notices that are wanted.
type sidecarAppNotifications struct {
	approvals bool
	mail      bool
	finishes  bool
	security  bool
}

// What the person set on this phone, on file beside the state. The zero value is every notice, with no quiet hours.
type sidecarAppNoticeSettings struct {
	// the SidecarNoticeRow* that are off
	Off []string `json:"off,omitempty"`
	// Minutes after midnight, the phone's own time, from the one up to the other, which may be the next day's. The same
	// minute twice is the whole day.
	QuietOn         bool `json:"quiet_on,omitempty"`
	QuietFromMinute int  `json:"quiet_from_minute,omitempty"`
	QuietToMinute   int  `json:"quiet_to_minute,omitempty"`
	// the two times were chosen
	QuietSet bool `json:"quiet_set,omitempty"`
}

const (
	sidecarAppNoticesSuffix = ".notices"
	sidecarNoticeDayMinutes = 24 * 60
	// quiet hours until the person chooses others
	sidecarNoticeQuietFromMinute = 22 * 60
	sidecarNoticeQuietToMinute   = 7 * 60
)

func (self sidecarAppNoticeSettings) quietHours() (fromMinute int, toMinute int) {
	isMinute := func(minute int) bool { return 0 <= minute && minute < sidecarNoticeDayMinutes }
	if self.QuietSet && isMinute(self.QuietFromMinute) && isMinute(self.QuietToMinute) {
		return self.QuietFromMinute, self.QuietToMinute
	}
	return sidecarNoticeQuietFromMinute, sidecarNoticeQuietToMinute
}

func (self sidecarAppNoticeSettings) quietAt(minute int) bool {
	fromMinute, toMinute := self.quietHours()
	if fromMinute < toMinute {
		return self.QuietOn && fromMinute <= minute && minute < toMinute
	}
	return self.QuietOn && (fromMinute <= minute || minute < toMinute)
}

// What of allowed the person wants.
func (self sidecarAppNoticeSettings) wanted(allowed sidecarAppNotifications) sidecarAppNotifications {
	on := func(rowId string) bool { return !slices.Contains(self.Off, rowId) }
	return sidecarAppNotifications{
		approvals: allowed.approvals && on(SidecarNoticeRowApproval),
		mail:      allowed.mail && on(SidecarNoticeRowMail),
		finishes:  allowed.finishes && on(SidecarNoticeRowFinish),
		security:  allowed.security && on(SidecarNoticeRowSecurity),
	}
}

func (self *sidecarAppPhone) noticeSettings(instance string) sidecarAppNoticeSettings {
	return readSidecarAppFiles[sidecarAppNoticeSettings](self, sidecarAppNoticesSuffix)[instance]
}

func (self *sidecarAppPhone) keepNoticeSettings(instance string, settings sidecarAppNoticeSettings) error {
	return self.keepFileBeside(instance, sidecarAppNoticesSuffix, &settings)
}

// Whether the OS lets the app show its notices on this phone. The app reports it as it starts, each time it comes to the
// front, and in each wake. What it may not show doesn't wake the closed app. The member's own switches, one for each
// address, are the core's to read.
func (self *SidecarAppHost) SetNotificationsAllowed(allowed *SidecarNotificationsAllowed) {
	if allowed == nil {
		allowed = &SidecarNotificationsAllowed{}
	}
	now := sidecarAppNotifications{approvals: allowed.Approvals, mail: allowed.Mail, finishes: allowed.Finishes, security: allowed.Security}
	self.update(func() {
		if self.notificationsAllowed != nil && *self.notificationsAllowed == now {
			return
		}
		self.notificationsAllowed = &now
		self.noticesChangedWithLock()
	})
}

// The phone's own clock, for the quiet hours: an IANA name, and the offset from UTC now for a name that isn't known here. The
// app gives it at each start, each time the phone's changes, and before a Wake.
func (self *SidecarAppHost) SetTimeZone(name string, offsetSeconds int) {
	zone := sidecarZoneOf(name, offsetSeconds)
	self.update(func() { self.zone = zone })
}

// Holds what wakes the phone anew, and tells the page.
func (self *SidecarAppHost) noticesChangedWithLock() {
	if session := self.session; session != nil {
		session.wakes.endWait()
		session.wakes.againIn = 0
	}
	self.step(func() {
		for _, changed := range self.noticeListeners.Get() {
			trace(changed)
		}
	})
}

// What is wanted of instance's person. known is false until their file was read (readTold).
func (self *SidecarAppHost) wantedNoticesWithLock(instance string) (wanted sidecarAppNotifications, known bool) {
	settings, ok := self.noticeSettings[instance]
	if !ok || self.notificationsAllowed == nil {
		return sidecarAppNotifications{}, false
	}
	return settings.wanted(*self.notificationsAllowed), true
}

// notice as it is given to the app now, for instance's person.
func (self *SidecarAppHost) noticeNowWithLock(instance string, notice *SidecarWakeNotice) *SidecarWakeNotice {
	now := self.zone.at(self.platform.now().UnixMilli())
	shown := *notice
	shown.Quiet = notice.KindId != SidecarWakeNoticeSecurity && self.noticeSettings[instance].quietAt(60*now.Hour()+now.Minute())
	return &shown
}

// See sidecarNoticeSettingsSource.
type sidecarAppNoticeSource struct {
	host *SidecarAppHost
}

func (self *sidecarAppNoticeSource) settings() (settings sidecarAppNoticeSettings, allowed sidecarAppNotifications) {
	instance := self.host.noticeInstance()
	if instance != "" {
		self.host.readTold(instance)
	}
	self.host.stateLock.Lock()
	defer self.host.stateLock.Unlock()
	if self.host.notificationsAllowed != nil {
		allowed = *self.host.notificationsAllowed
	}
	return self.host.noticeSettings[instance], allowed
}

func (self *sidecarAppNoticeSource) keep(settings sidecarAppNoticeSettings) error {
	instance := self.host.noticeInstance()
	if instance == "" {
		return sidecar.ErrSidecarActNoAuthority
	}
	if err := self.host.platform.keepNoticeSettings(instance, settings); err != nil {
		return err
	}
	self.host.update(func() {
		self.host.noticeSettings[instance] = settings
		self.host.noticesChangedWithLock()
	})
	return nil
}

func (self *sidecarAppNoticeSource) listen(changed func()) (stop func()) {
	id := self.host.noticeListeners.Add(changed)
	return func() { self.host.noticeListeners.Remove(id) }
}

// The place of the person signed in, "" for nobody.
func (self *SidecarAppHost) noticeInstance() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.account == nil {
		return ""
	}
	return self.place.instance
}

// Settings > Notifications on a phone: which notices the person signed in wants on it. It ends with its Close.
func (self *SidecarAppHost) OpenNoticeSettingsViewController() *SidecarNoticeSettingsViewController {
	return newSidecarNoticeSettingsViewController(self.ctx, &sidecarAppNoticeSource{host: self})
}

// --- what waits, by its kind ---

// One thing that a notice tells of: its key on file, and when its mail came, 0 for another.
type sidecarAppNoticeMember struct {
	key    string
	millis int64
}

// A notice for many, as it stands on the phone.
type sidecarAppToldMany struct {
	KindId string   `json:"kind_id"`
	Keys   []string `json:"keys"`
}

// One thing that is new.
type sidecarAppNews struct {
	sidecarAppNoticeMember
	targetId string
	link     string
	reasonId string
	placeId  string
}

// Where a tap on the notice of many of kindId leads.
func sidecarAppManyLink(kindId string) string {
	switch kindId {
	case SidecarWakeNoticeHeld:
		return sidecarShellLinkNeedsYou
	case SidecarWakeNoticeFinish:
		return sidecarShellLinkBot
	case SidecarWakeNoticeMail:
		return sidecarShellLinkInbox
	case sidecarAppNoticeNetworkName:
		return sidecarShellLinkNetworkName
	}
	return sidecarShellLinkApprovals
}

// The notices of news of one kind: one each, or one for all of them and for standing, which the last such notice told of.
func sidecarAppNoticesOf(instance string, kindId string, news []sidecarAppNews, standing []sidecarAppNoticeMember) []*SidecarWakeNotice {
	if len(news) <= sidecarAppNoticeMax(kindId) {
		notices := []*SidecarWakeNotice{}
		for _, one := range news {
			notices = append(notices, &SidecarWakeNotice{
				Key: one.key, KindId: kindId, TargetId: one.targetId, Link: one.link, Count: 1, ReasonId: one.reasonId, PlaceId: one.placeId,
				members: []sidecarAppNoticeMember{one.sidecarAppNoticeMember},
			})
		}
		return notices
	}
	members := []sidecarAppNoticeMember{}
	for _, one := range news {
		members = append(members, one.sidecarAppNoticeMember)
	}
	members = append(members, standing...)
	keys := []string{}
	for _, member := range members {
		keys = append(keys, member.key)
	}
	slices.Sort(keys)
	count := len(members)
	if kindId == sidecarAppNoticeNetworkName {
		// it says the same of any number
		count = 1
	}
	return []*SidecarWakeNotice{{
		Key: sidecarAppNoticeKey(kindId, instance, "many\x00"+strings.Join(keys, "\x00")), KindId: kindId, Link: sidecarAppManyLink(kindId),
		Count: count, members: members,
	}}
}

// The members of the last notice for many of kindId that still wait, and its key for a next one to take its place.
func (self *sidecarAppToldRecord) standing(kindId string, waits func(key string) bool) (members []sidecarAppNoticeMember, keys []string) {
	for key, many := range self.Many {
		if many == nil || many.KindId != kindId {
			continue
		}
		keys = append(keys, key)
		for _, member := range many.Keys {
			if waits(member) && !slices.ContainsFunc(members, func(other sidecarAppNoticeMember) bool { return other.key == member }) {
				members = append(members, sidecarAppNoticeMember{key: member, millis: self.MailNotices[member]})
			}
		}
	}
	slices.Sort(keys)
	return
}

// Adds what is new of one kind to notices, and to endedKeys the notice for many whose place one of them takes.
func (self *sidecarAppToldRecord) tell(
	notices []*SidecarWakeNotice, endedKeys []string, instance string, kindId string, news []sidecarAppNews, waits func(key string) bool,
) ([]*SidecarWakeNotice, []string) {
	standing, lastKeys := self.standing(kindId, waits)
	if sidecarAppNoticeMax(kindId) < len(news) {
		endedKeys = append(endedKeys, lastKeys...)
	}
	return append(notices, sidecarAppNoticesOf(instance, kindId, news, standing)...), endedKeys
}

// Ends each notice for many of kindIds of which nothing waits any more, in next.
func (self *sidecarAppToldRecord) endMany(next *sidecarAppToldRecord, waits func(key string) bool, kindIds ...string) (endedKeys []string) {
	for key, many := range self.Many {
		if many != nil && slices.Contains(kindIds, many.KindId) && !slices.ContainsFunc(many.Keys, waits) {
			endedKeys = append(endedKeys, key)
			delete(next.Many, key)
		}
	}
	slices.Sort(endedKeys)
	return
}

// Counts what offer tells of as told, once its notice key stands on the phone.
func (self *sidecarAppToldRecord) shown(key string, offer sidecarAppOffer) {
	add := func(keys []string, member string, maxCount int) []string {
		if slices.Contains(keys, member) {
			return keys
		}
		keys = append(slices.Clone(keys), member)
		return keys[max(0, len(keys)-maxCount):]
	}
	for _, member := range offer.members {
		switch offer.kindId {
		case SidecarWakeNoticeApproval, SidecarWakeNoticeHeld, SidecarWakeNoticeSecurity:
			self.Approvals = add(self.Approvals, member.key, sidecarAppToldApprovalMax)
		case sidecarAppNoticeNetworkName:
			self.Names = add(self.Names, member.key, 2*sidecarAppWakeNameMax)
		case SidecarWakeNoticeAnswer:
			self.Answers = add(self.Answers, member.key, sidecarAppWakeAnswerMax)
		case SidecarWakeNoticeFinish:
			self.Finishes = add(self.Finishes, member.key, sidecarAppToldFinishMax)
		case SidecarWakeNoticeMail:
			self.Mail = add(self.Mail, member.key, 2*sidecarAppWakeMailMax)
			self.noticed(member.key, member.millis)
		}
	}
	if offer.many {
		many := map[string]*sidecarAppToldMany{}
		for other, told := range self.Many {
			if told != nil && told.KindId != offer.kindId {
				many[other] = told
			}
		}
		told := &sidecarAppToldMany{KindId: offer.kindId}
		for _, member := range offer.members[:min(len(offer.members), sidecarAppToldApprovalMax)] {
			told.Keys = append(told.Keys, member.key)
		}
		many[key] = told
		self.Many = many
	}
}

// One end on another device (sidecar.WakeEnd).
type sidecarAppWaitingEnd struct {
	id         string
	timeMillis int64
	targetId   string
	link       string
	reasonId   string
	placeId    string
}

func sidecarAppWaitingEndsOf(ends []*sidecar.WakeEnd) []sidecarAppWaitingEnd {
	waiting := []sidecarAppWaitingEnd{}
	for _, end := range ends {
		one := sidecarAppWaitingEnd{
			id: end.SidecarId.String() + "\x00" + end.Key(), timeMillis: end.TimeMs, targetId: end.TargetId.String(), reasonId: end.Reason,
			placeId: SidecarWakePlaceProgram, link: sidecarShellLinkProgramPrefix + end.TargetId.String(),
		}
		if end.Kind == sidecar.WakeEndSession {
			one.placeId = SidecarWakePlaceSession
			one.link = sidecarShellLinkSessionPrefix + end.SidecarId.String() + "/" + end.TargetId.String() + "/" + end.RunId.String()
		}
		waiting = append(waiting, one)
	}
	return waiting
}

// Keeps on file the ends for which told says so, and those told before: one that a device's file couldn't be read for now
// isn't news when it can.
func (self *sidecarAppToldRecord) finishesTold(instance string, ends []sidecarAppWaitingEnd, told func(end sidecarAppWaitingEnd, key string) bool) {
	keys := []string{}
	for _, end := range ends {
		if key := sidecarAppNoticeKey(SidecarWakeNoticeFinish, instance, end.id); told(end, key) {
			keys = append(keys, key)
		}
	}
	for _, key := range self.Finishes {
		if !slices.Contains(keys, key) && !slices.ContainsFunc(ends, func(end sidecarAppWaitingEnd) bool {
			return sidecarAppNoticeKey(SidecarWakeNoticeFinish, instance, end.id) == key
		}) {
			keys = append(keys, key)
		}
	}
	self.Finishes, self.FinishesKnown = keys[:min(len(keys), sidecarAppToldFinishMax)], true
}

// Which notice an item of the approvals makes on this phone, and what names it: "" for one that makes none, since nobody can
// answer it here. What asks for a way into the person's account is told of all the same, whoever may answer it.
func sidecarAppNoticeKindOf(item *SidecarApprovalItem) (kindId string, targetId string) {
	if item.ApprovalId != nil {
		targetId = item.ApprovalId.String()
	}
	canDecide := item.Decisions != nil && 0 < item.Decisions.Len()
	switch item.Kind {
	case SidecarApprovalKindAdmissionAlarm, SidecarApprovalKindRecoveryWindow, SidecarApprovalKindRecoveryRebind, SidecarApprovalKindRecoveryUnseen:
		if targetId != "" {
			return SidecarWakeNoticeSecurity, targetId
		}
		return "", ""
	case SidecarApprovalKindAdmission:
		if canDecide && targetId != "" {
			return SidecarWakeNoticeSecurity, targetId
		}
		return "", ""
	}
	switch {
	case !canDecide || targetId == "":
		return "", ""
	case item.Action == sidecarDeliveryReview:
		return SidecarWakeNoticeHeld, targetId
	}
	return SidecarWakeNoticeApproval, targetId
}
