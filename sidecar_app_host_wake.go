//go:build !ios_extension && !js

package sdk

// What a phone does when it is woken while its app is closed (DESIGN.md §18.7, owner decision 88): it reads what waits for
// the person, receives what is on its way to this phone, and answers with the notices to show. A vendor's push names
// nothing but a class, so everything a notice leads to is read here, from the member's own storage.
//
//	reads   the approvals and the held mail this device may answer now, the answers to what its person asked their team for,
//	        what ended on their other devices, and the newest mail of the inbox. A wake answers no request, sends no mail and starts no agent and no VPN; its core holds back what a person or this device left to do
//	        (Sidecar.onlyWoken)
//	shows   a notice says that something waits, and nothing of what: SidecarWakeNotice has no name, no address and no text,
//	        and its link is for the tap alone, which opens the app there and decides nothing. Which kinds there are, how many
//	        make one notice, and the person's own switches and quiet hours are sidecar_app_notices.go's
//	once    what the person was shown on this phone, in the open app or by a notice, is on file beside the state, as hashes. It
//	        is no notice again, and one whose request was answered elsewhere is taken away (SidecarWakeResult.EndedKeys)
//	nothing before the phone's first unlock, while the Sidecar is locked, with the app in front, and for a person who isn't
//	        signed in, is signing out, or whose network is gone: then nothing is read, shown or counted as told

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"sync"
	"time"
)

// The classes that are the host's to answer: the t of the vendor's payload. An app's own look, which it makes from its
// background work with no push, is SidecarWakeClassLook. SidecarWakeClassSupport is Support().Wake's.
const (
	SidecarWakeClassMail = "mail"
	SidecarWakeClassCore = "core"
	SidecarWakeClassTeam = "team"
	SidecarWakeClassLook = "look"
)

// How a wake ended: SidecarWakeResult.EndId.
const (
	// it looked, and Notices is what is new
	SidecarWakeEndRead = "read"
	// its time was over before it could look
	SidecarWakeEndLate = "late"
	// the person has the app in front, which shows everything itself
	SidecarWakeEndFront = "front"
	// the phone wasn't unlocked since it started, or the Sidecar is locked
	SidecarWakeEndLocked = "locked"
	// nobody is signed in who has a Sidecar here
	SidecarWakeEndNobody = "nobody"
	// the app closed it
	SidecarWakeEndStopped = "stopped"
	// a class that isn't the host's
	SidecarWakeEndUnknown = "unknown"
)

// What a notice is about: SidecarWakeNotice.KindId, for the app's words and what a tap opens.
const (
	SidecarWakeNoticeApproval = "approval"
	SidecarWakeNoticeMail     = "mail"
	// a request of the person's own, for access to something of their team's, was approved or denied
	SidecarWakeNoticeAnswer = "answer"
)

const (
	// what is left of the budget for the Sidecar to close, and for the app to show what it is given
	sidecarAppWakeCloseTime = 4 * time.Second
	// how long a sign-in may still be on its way in an app that this wake started
	sidecarAppWakeSignInWait = 5 * time.Second
	// A push can come before what it is about is readable here, so what is found unchanged is read again.
	sidecarAppWakeReadAgain = 3 * time.Second
	sidecarAppWakeReadCount = 4
	// the notices of one kind that one wake shows: more are one notice for all of them
	sidecarAppWakeNoticeMax = 3
	// the newest mail that is read, and kept on file as told
	sidecarAppWakeMailMax = 32
	// the approvals kept on file as told
	sidecarAppToldApprovalMax = 64
	// the newest answered requests that are read, and kept on file as told
	sidecarAppWakeAnswerMax = 64
	// the ends on file as told: more than a wake ever reads
	sidecarAppToldFinishMax = 128
	// an end is news for so long
	sidecarAppFinishNewsTime = 24 * time.Hour
)

// One notice for the app to show in its own words. Nothing in it is for the person to read.
type SidecarWakeNotice struct {
	// names the notice to the phone: showing one key again replaces the notice
	Key string `json:"key"`
	// a SidecarWakeNotice* value
	KindId string `json:"kind_id"`
	// the id of the approval or of the person's own request, the message's as SidecarMailInbox.Read takes it, or the
	// program's or the agent's; "" for a notice of many
	TargetId string `json:"target_id"`
	// what a tap opens, for SidecarShellViewController.Land
	Link string `json:"link"`
	// how many things it tells of: more than one are said as a number
	Count int `json:"count"`
	// it comes without a sound and leaves the screen dark: the person's quiet hours
	Quiet bool `json:"quiet"`
	// a finish notice's: a SidecarWakeReason* value, and a SidecarWakePlace* one; "" for a notice of many, and for any other
	ReasonId string `json:"reason_id"`
	PlaceId  string `json:"place_id"`

	members []sidecarAppNoticeMember
}

type SidecarWakeNoticeList struct {
	exportedList[*SidecarWakeNotice]
}

func NewSidecarWakeNoticeList() *SidecarWakeNoticeList {
	return &SidecarWakeNoticeList{
		exportedList: *newExportedList[*SidecarWakeNotice](),
	}
}

type SidecarWakeResult struct {
	// a SidecarWakeEnd* value
	EndId string `json:"end_id"`
	// what to show now
	Notices *SidecarWakeNoticeList `json:"notices"`
	// the notices to take away: their request was answered, or their mail read, elsewhere
	EndedKeys *StringList `json:"ended_keys"`
}

// Hears how one wake ended, once, on a Go thread. By then the phone can be let go to sleep again.
type SidecarWakeCallback interface {
	WakeEnded(result *SidecarWakeResult)
}

// What waits for the person, as the core reads it.
type sidecarAppWaiting struct {
	// the approvals that wait here now. whole: every source of them was read, so one that isn't named waits no more
	approvalIds    []string
	approvalsWhole bool
	// of the same sources: the held mail that waits here now, and what is about a way into the person's account
	heldIds     []string
	securityIds []string
	// this device's own requests that were approved or denied, the newest first, nil where they couldn't be read
	answeredIds []string
	// the inbox's newest mail, the newest first, nil where it couldn't be read
	mail []sidecarAppWaitingMail
	// mail is all there is since then, so what came later and isn't in it has left the inbox
	mailFromMillis int64
	// what ended on the person's other devices, the newest first, nil where it couldn't be read
	ends []sidecarAppWaitingEnd
	// all the news about the network's name, nil where it wasn't read
	nameIds []string
}

type sidecarAppWaitingMail struct {
	id         string
	timeMillis int64
	// no notice is due: it is read, or its address has its notifications off
	quiet bool
	read  bool
}

// What the person was shown on this phone, by its hashes: nothing in the file leads to a request or a message.
type sidecarAppToldRecord struct {
	// the approvals, the held mail and what is about the account's security
	Approvals []string `json:"approvals,omitempty"`
	// what ended elsewhere, and whether that was ever read here
	Finishes      []string `json:"finishes,omitempty"`
	FinishesKnown bool     `json:"finishes_known,omitempty"`
	// the news about the network's name
	Names []string `json:"names,omitempty"`
	// the notices for many that may still stand on the phone, by their keys
	Many map[string]*sidecarAppToldMany `json:"many,omitempty"`
	// the own requests whose answer was shown, and whether they were ever read here
	Answers      []string `json:"answers,omitempty"`
	AnswersKnown bool     `json:"answers_known,omitempty"`
	Mail         []string `json:"mail,omitempty"`
	// the mail whose notice may still stand on the phone, with the time each came: the notice was shown, the app wasn't opened
	// since, and no wake has answered yet that the mail is read or gone
	MailNotices map[string]int64 `json:"mail_notices,omitempty"`
	// whether the inbox was ever read here, and the time before which all of its mail counts as told
	MailKnown      bool  `json:"mail_known,omitempty"`
	MailFromMillis int64 `json:"mail_from_millis,omitempty"`
}

func (self *sidecarAppToldRecord) clone() *sidecarAppToldRecord {
	record := *self
	record.Approvals, record.Mail, record.MailNotices = slices.Clone(self.Approvals), slices.Clone(self.Mail), maps.Clone(self.MailNotices)
	record.Answers, record.Finishes, record.Many = slices.Clone(self.Answers), slices.Clone(self.Finishes), maps.Clone(self.Many)
	record.Names = slices.Clone(self.Names)
	return &record
}

func (self *sidecarAppToldRecord) equal(other *sidecarAppToldRecord) bool {
	return slices.Equal(self.Approvals, other.Approvals) && slices.Equal(self.Mail, other.Mail) && maps.Equal(self.MailNotices, other.MailNotices) &&
		self.MailKnown == other.MailKnown && self.MailFromMillis == other.MailFromMillis &&
		slices.Equal(self.Answers, other.Answers) && self.AnswersKnown == other.AnswersKnown &&
		slices.Equal(self.Finishes, other.Finishes) && self.FinishesKnown == other.FinishesKnown && slices.Equal(self.Names, other.Names) &&
		maps.EqualFunc(self.Many, other.Many, func(a *sidecarAppToldMany, b *sidecarAppToldMany) bool {
			return a != nil && b != nil && a.KindId == b.KindId && slices.Equal(a.Keys, b.Keys)
		})
}

func sidecarAppNoticeKey(kindId string, instance string, targetId string) string {
	sum := sha256.Sum256([]byte(kindId + "\x00" + instance + "\x00" + targetId))
	return kindId + "-" + hex.EncodeToString(sum[:8])
}

// The notice of the mail key, which came at timeMillis, is on the phone. The oldest goes where there are too many.
func (self *sidecarAppToldRecord) noticed(key string, timeMillis int64) {
	if self.MailNotices == nil {
		self.MailNotices = map[string]int64{}
	}
	self.MailNotices[key] = timeMillis
	for sidecarAppWakeMailMax < len(self.MailNotices) {
		oldest := key
		for other, otherMillis := range self.MailNotices {
			if otherMillis < self.MailNotices[oldest] {
				oldest = other
			}
		}
		delete(self.MailNotices, oldest)
	}
}

// The person has the app in front: all that waits is theirs to see there.
func (self *sidecarAppToldRecord) seen(instance string, waiting *sidecarAppWaiting) {
	keys := waiting.approvalKeys(instance)
	if !waiting.approvalsWhole {
		for _, key := range self.Approvals {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	self.Approvals = keys[:min(len(keys), sidecarAppToldApprovalMax)]
	if waiting.answeredIds != nil {
		self.answersTold(instance, waiting.answeredIds, func(id string, key string) bool { return true })
	}
	// an app that opens takes its notices away
	self.MailNotices, self.Many = nil, nil
	if waiting.ends != nil {
		self.finishesTold(instance, waiting.ends, func(end sidecarAppWaitingEnd, key string) bool { return true })
	}
	if waiting.mail != nil {
		self.mailTold(instance, waiting.mail, func(mail sidecarAppWaitingMail, key string) bool { return true })
	}
}

// Keeps on file the answered requests of ids for which told says so. One that is answered stays so, so what isn't in ids any
// more never comes back.
func (self *sidecarAppToldRecord) answersTold(instance string, ids []string, told func(id string, key string) bool) {
	keys := []string{}
	for _, id := range ids {
		if key := sidecarAppNoticeKey(SidecarWakeNoticeAnswer, instance, id); told(id, key) {
			keys = append(keys, key)
		}
	}
	self.Answers, self.AnswersKnown = keys, true
}

// Keeps on file the messages of mail for which told says so. Mail older than a whole page of them is told too, since it can
// come up only as newer mail goes.
func (self *sidecarAppToldRecord) mailTold(instance string, mail []sidecarAppWaitingMail, told func(mail sidecarAppWaitingMail, key string) bool) {
	keys := []string{}
	for _, message := range mail {
		if key := sidecarAppNoticeKey(SidecarWakeNoticeMail, instance, message.id); told(message, key) {
			keys = append(keys, key)
		}
	}
	self.Mail, self.MailKnown = keys, true
	if sidecarAppWakeMailMax <= len(mail) {
		self.MailFromMillis = max(self.MailFromMillis, mail[len(mail)-1].timeMillis)
	}
}

// The keys of what waits in the approvals.
func (self *sidecarAppWaiting) approvalKeys(instance string) []string {
	keys := []string{}
	for _, of := range []struct {
		kindId string
		ids    []string
	}{{SidecarWakeNoticeApproval, self.approvalIds}, {SidecarWakeNoticeHeld, self.heldIds}, {SidecarWakeNoticeSecurity, self.securityIds}} {
		for _, id := range of.ids {
			keys = append(keys, sidecarAppNoticeKey(of.kindId, instance, id))
		}
	}
	return keys
}

// What a wake finds: what to show, what to take away, and the record without what ended, so that each end is found once: told
// mail that is read stays in the inbox, and would otherwise be news to every wake. What it shows is told only once the app
// says so (NoticeShown).
func (self *sidecarAppToldRecord) found(instance string, waiting *sidecarAppWaiting, wanted sidecarAppNotifications, now time.Time) (notices []*SidecarWakeNotice, endedKeys []string, next *sidecarAppToldRecord) {
	next = self.clone()
	if wanted.approvals || wanted.security {
		keys := waiting.approvalKeys(instance)
		waits := func(key string) bool { return slices.Contains(keys, key) }
		for _, of := range []struct {
			wanted bool
			kindId string
			ids    []string
			link   func(id string) string
		}{
			{wanted.security, SidecarWakeNoticeSecurity, waiting.securityIds, func(string) string { return sidecarShellLinkApprovals }},
			{wanted.approvals, SidecarWakeNoticeApproval, waiting.approvalIds, func(id string) string { return sidecarShellLinkApprovalPrefix + id }},
			{wanted.approvals, SidecarWakeNoticeHeld, waiting.heldIds, func(string) string { return sidecarShellLinkNeedsYou }},
		} {
			news := []sidecarAppNews{}
			for _, id := range of.ids {
				if key := sidecarAppNoticeKey(of.kindId, instance, id); of.wanted && !slices.Contains(self.Approvals, key) {
					news = append(news, sidecarAppNews{sidecarAppNoticeMember: sidecarAppNoticeMember{key: key}, targetId: id, link: of.link(id)})
				}
			}
			notices, endedKeys = self.tell(notices, endedKeys, instance, of.kindId, news, waits)
		}
		if waiting.approvalsWhole {
			next.Approvals = slices.DeleteFunc(next.Approvals, func(key string) bool { return !waits(key) })
			for _, key := range self.Approvals {
				if !waits(key) {
					endedKeys = append(endedKeys, key)
				}
			}
			endedKeys = append(endedKeys, self.endMany(next, waits, SidecarWakeNoticeApproval, SidecarWakeNoticeHeld, SidecarWakeNoticeSecurity)...)
		}
	}
	if wanted.security && waiting.nameIds != nil {
		notices, endedKeys = self.namesFound(next, notices, endedKeys, instance, waiting.nameIds)
	}
	if wanted.approvals && waiting.answeredIds != nil {
		count := 0
		next.answersTold(instance, waiting.answeredIds, func(id string, key string) bool {
			if slices.Contains(self.Answers, key) {
				return true
			}
			// of answers that were never looked at here, only the newest can be news
			if most := map[bool]int{true: sidecarAppWakeNoticeMax, false: 1}[self.AnswersKnown]; most <= count {
				return !self.AnswersKnown
			}
			count += 1
			// each names what it answers, so there is no notice for many of them
			notices = append(notices, sidecarAppNoticesOf(instance, SidecarWakeNoticeAnswer, []sidecarAppNews{{
				sidecarAppNoticeMember: sidecarAppNoticeMember{key: key}, targetId: id, link: sidecarShellLinkAnswerPrefix + id,
			}}, nil)...)
			return false
		})
	}
	if wanted.finishes && waiting.ends != nil {
		news := []sidecarAppNews{}
		next.finishesTold(instance, waiting.ends, func(end sidecarAppWaitingEnd, key string) bool {
			if slices.Contains(self.Finishes, key) || sidecarAppFinishNewsTime <= now.Sub(time.UnixMilli(end.timeMillis)) ||
				!self.FinishesKnown && 0 < len(news) {
				return true
			}
			news = append(news, sidecarAppNews{
				sidecarAppNoticeMember: sidecarAppNoticeMember{key: key}, targetId: end.targetId, link: end.link, reasonId: end.reasonId, placeId: end.placeId,
			})
			return false
		})
		// nothing takes the word away that something ended but the person, so the last ones still count
		notices, endedKeys = self.tell(notices, endedKeys, instance, SidecarWakeNoticeFinish, news, func(key string) bool { return true })
	}
	if wanted.mail && waiting.mail != nil {
		news := []sidecarAppNews{}
		there := map[string]bool{}
		next.mailTold(instance, waiting.mail, func(mail sidecarAppWaitingMail, key string) bool {
			told := slices.Contains(self.Mail, key) || mail.timeMillis < self.MailFromMillis
			there[key] = !mail.read
			// of mail that was never looked at here, only the newest can be news
			if told || mail.quiet || !self.MailKnown && 0 < len(news) {
				return true
			}
			news = append(news, sidecarAppNews{
				sidecarAppNoticeMember: sidecarAppNoticeMember{key: key, millis: mail.timeMillis}, targetId: mail.id, link: sidecarShellLinkMailPrefix + mail.id,
			})
			return false
		})
		for _, key := range slices.Sorted(maps.Keys(self.MailNotices)) {
			// read, or deleted or moved elsewhere
			if unread, listed := there[key]; !unread && (listed || waiting.mailFromMillis <= self.MailNotices[key]) {
				endedKeys = append(endedKeys, key)
				delete(next.MailNotices, key)
			}
		}
		stands := func(key string) bool {
			_, ok := next.MailNotices[key]
			return ok
		}
		notices, endedKeys = self.tell(notices, endedKeys, instance, SidecarWakeNoticeMail, news, stands)
		endedKeys = append(endedKeys, self.endMany(next, stands, SidecarWakeNoticeMail)...)
	}
	return
}

// What a notice that a wake offered is about: the state it is of, its kind, and what it tells of.
type sidecarAppOffer struct {
	instance string
	kindId   string
	many     bool
	members  []sidecarAppNoticeMember
}

// One wake, from its push to its answer.
type sidecarAppWakeAsk struct {
	classId  string
	callback SidecarWakeCallback
	account  *sidecarAppAccount
	// when it came, when it has to have looked, and when the phone may stop the app
	at    time.Time
	until time.Time
	limit time.Time

	begun bool
	// ends its reads, nil before the first
	cancel context.CancelFunc
	// the ends of the waits it has asked the phone for
	waits []func()
	// one read is out, or the next one waits; how many have answered, and whether the last one found what this wake is for
	reading   bool
	resting   bool
	readCount int
	found     bool
	// the leases are being held
	holding bool
	held    bool
	overdue bool

	endId string
	// whose state its notices are of
	instance  string
	notices   []*SidecarWakeNotice
	endedKeys []string
	// what one of its reads found about the network's name, nil before
	nameIds []string
}

// The app was woken: classId and version are the payload's t and v, and budgetMillis is how long the phone lets the app run
// for it. The answer comes in that time, once. Closing the answer ends the wake at once, for a phone that takes the time
// back. An app calls it with its sign-in, its shell and its first unlock reported as always, and says what it may show first
// (SetNotificationsAllowed): an app that a push started hasn't yet, and what may not show isn't told.
func (self *SidecarAppHost) Wake(classId string, version string, budgetMillis int64, callback SidecarWakeCallback) Sub {
	budget := time.Duration(budgetMillis) * time.Millisecond
	ask := &sidecarAppWakeAsk{classId: classId, callback: callback}
	self.update(func() {
		now := self.platform.now()
		ask.at, ask.limit = now, now.Add(budget)
		ask.until = now.Add(max(budget-sidecarAppWakeCloseTime, budget/2))
		self.wakeAsks = append(self.wakeAsks, ask)
		switch classId {
		case SidecarWakeClassEvs, SidecarWakeClassMail, SidecarWakeClassCore, SidecarWakeClassTeam, SidecarWakeClassLook:
		default:
			self.endWakeWithLock(ask, SidecarWakeEndUnknown)
			return
		}
		ask.waits = append(ask.waits, self.platform.after(ask.until.Sub(now), func() {
			self.update(func() { ask.overdue = true })
		}))
	})
	return newSub(func() {
		self.update(func() { self.endWakeWithLock(ask, SidecarWakeEndStopped) })
	})
}

// Whether the app may still show the notice key of a wake's answer: not once the person has signed out or opened the app. It
// is asked right before the notice is shown.
func (self *SidecarAppHost) MayShowNotice(key string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	_, ok := self.offered[key]
	return ok && self.wakeEndWithLock(nil) == ""
}

// The app has shown the notice key of a wake's answer: no wake shows it again. It is on the disk when this returns.
func (self *SidecarAppHost) NoticeShown(key string) {
	instance := func() string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		offer, ok := self.offered[key]
		record := self.told[offer.instance]
		if !ok || record == nil {
			return ""
		}
		record.shown(key, offer)
		return offer.instance
	}()
	if instance != "" {
		self.keepTold(instance)
	}
}

// Writes down what instance's person was told, as it is now.
func (self *SidecarAppHost) keepTold(instance string) {
	self.toldLock.Lock()
	defer self.toldLock.Unlock()
	record := func() *sidecarAppToldRecord {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.told[instance] == nil {
			return nil
		}
		return self.told[instance].clone()
	}()
	if record != nil {
		// one that isn't written is told again after the app's next start
		self.platform.keepTold(instance, record)
	}
}

// Reads what instance's person was told and which notices they want, once in this process. Not under stateLock.
func (self *SidecarAppHost) readTold(instance string) {
	known := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		_, read := self.noticeSettings[instance]
		return self.told[instance] != nil && read
	}()
	if known {
		return
	}
	record, settings := self.platform.told(instance), self.platform.noticeSettings(instance)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.told[instance] == nil {
		self.told[instance] = record
	}
	if _, ok := self.noticeSettings[instance]; !ok {
		self.noticeSettings[instance] = settings
	}
}

// Follows what the person can see waiting in the app in front, so that no notice tells them of it later.
func (self *SidecarAppHost) followSeenWithLock(session *sidecarAppSession) {
	if self.keepRunning || !session.shown || session.stopSeen != nil {
		return
	}
	var once sync.Once
	var stop func()
	stopped := false
	stopLock := sync.Mutex{}
	session.stopSeen = func() {
		once.Do(func() {
			self.step(func() {
				stopLock.Lock()
				defer stopLock.Unlock()
				stopped = true
				if stop != nil {
					stop()
				}
			})
		})
	}
	role, instance := session.role, session.instance
	self.step(func() {
		self.readTold(instance)
		end := role.followWaiting(func(waiting *sidecarAppWaiting) {
			changed := func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				record := self.told[instance]
				if record == nil || self.session != session || !self.foreground {
					return false
				}
				before := record.clone()
				record.seen(instance, waiting)
				return !record.equal(before)
			}()
			if changed {
				self.keepTold(instance)
			}
		})
		stopLock.Lock()
		defer stopLock.Unlock()
		if stop = end; stopped {
			stop()
		}
	})
}

func (self *SidecarAppHost) endSeenWithLock(session *sidecarAppSession) {
	if session.stopSeen != nil {
		session.stopSeen()
		session.stopSeen = nil
	}
}

// When the window kindId ends, false where none is open: one that the app reported, or for a wake the asks that haven't
// ended.
func (self *SidecarAppHost) windowWithLock(kindId string) (until time.Time, ok bool) {
	until, ok = self.windows[kindId]
	if kindId == SidecarAppWindowWake {
		for _, ask := range self.wakeAsks {
			if ask.endId == "" && until.Before(ask.until) {
				until, ok = ask.until, true
			}
		}
	}
	return
}

// Lets session run on for a wake that came while another one was under way. The new grant is there before the last one ends, so
// the core doesn't pause between them.
func (self *SidecarAppHost) followWakeGrantWithLock(session *sidecarAppSession) {
	until, open := self.windowWithLock(SidecarAppWindowWake)
	if last := session.grants[SidecarAppWindowWake]; open && last != nil && last.end != nil && last.until.Before(until) {
		self.grantWithLock(session, SidecarAppWindowWake, until)
		self.step(last.end)
	}
}

// Why ask shows nothing, and nothing more of it is read: a SidecarWakeEnd* value, or "" while it may go on. nil asks for any
// wake of the person who is signed in.
func (self *SidecarAppHost) wakeEndWithLock(ask *sidecarAppWakeAsk) string {
	switch {
	case self.closed:
		return SidecarWakeEndNobody
	case self.foreground:
		return SidecarWakeEndFront
	case !self.unlocked:
		return SidecarWakeEndLocked
	case ask != nil && ask.account == nil && (self.account == nil || !self.gateOpen):
		// an app that this wake started may not have read its sign-in yet: goOnWithWakeWithLock waits a while for it
		return ""
	case !self.gateOpen, self.account == nil, self.account.namesNobody(), self.othersAccount.sameSignIn(self.account), self.endedWithLock(),
		self.signOutWithLock() != nil, !self.enrolledHereWithLock(), ask != nil && ask.account != nil && !ask.account.sameSignIn(self.account):
		return SidecarWakeEndNobody
	}
	return ""
}

// Ends each wake whose time is over, or for which nothing may be read any more.
func (self *SidecarAppHost) endWakesWithLock() {
	for _, ask := range self.wakeAsks {
		if ask.endId != "" {
			continue
		}
		if endId := self.wakeEndWithLock(ask); endId != "" {
			self.endWakeWithLock(ask, endId)
		} else if ask.overdue {
			self.endWakeWithLock(ask, map[bool]string{true: SidecarWakeEndRead, false: SidecarWakeEndLate}[0 < ask.readCount])
		}
	}
}

// Goes on with each wake that hasn't ended, and says whether one did now, which changes what is to be open.
func (self *SidecarAppHost) followWakeAsksWithLock() (ended bool) {
	for _, ask := range self.wakeAsks {
		if ask.endId == "" && self.goOnWithWakeWithLock(ask) {
			ended = true
		}
	}
	return
}

func (self *SidecarAppHost) goOnWithWakeWithLock(ask *sidecarAppWakeAsk) (ended bool) {
	end := func(endId string) bool {
		self.endWakeWithLock(ask, endId)
		return true
	}
	if ask.account == nil {
		if self.account == nil || !self.gateOpen {
			if !ask.begun {
				ask.begun = true
				ask.waits = append(ask.waits, self.platform.after(sidecarAppWakeSignInWait, func() {
					self.update(func() {
						if ask.account == nil {
							self.endWakeWithLock(ask, SidecarWakeEndNobody)
						}
					})
				}))
			}
			return false
		}
		ask.account = self.account
	}
	session := self.session
	switch {
	case session == nil:
		// the last one is still closing
		return false
	case session.openRefusal != nil:
		return end(SidecarWakeEndLate)
	case session.unlocking:
		// not locked: a Sidecar that has just opened says so until it has read its keychain, and tells when it has
		return false
	case session.idle, session.core != nil && session.core.stateId == SidecarAppHostLocked:
		// a wake opens no keychain: the person does, or the phone's own first unlock
		return end(SidecarWakeEndLocked)
	case session.core != nil && (session.core.stateId == SidecarAppHostUnenrolled || session.core.stateId == SidecarAppHostRevoked):
		return end(SidecarWakeEndNobody)
	case !self.servesWithLock(SidecarAppWindowWake) || session.core.stateId != SidecarAppHostOnline:
		// what an offline phone holds may be answered long ago
		return false
	}
	if !ask.held && !ask.holding && self.notificationsAllowed != nil {
		ask.holding = true
		role, instance := session.role, session.instance
		self.step(func() {
			self.readTold(instance)
			wanted := func() sidecarAppNotifications {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				wanted, _ := self.wantedNoticesWithLock(instance)
				return wanted
			}()
			role.holdWakes(wanted, func(bool) {
				self.update(func() { ask.holding, ask.held = false, true })
			})
		})
	}
	if ask.reading {
		return false
	}
	if self.wakeReadEnoughWithLock(ask) {
		if ask.holding {
			return false
		}
		return end(SidecarWakeEndRead)
	}
	if !ask.resting {
		self.readForWakeWithLock(ask, session)
	}
	return false
}

// Whether ask has looked for long enough. A wake for mail lasts until the mail is here, since this phone is what receives
// it. One for the core lets it do its own round.
func (self *SidecarAppHost) wakeReadEnoughWithLock(ask *sidecarAppWakeAsk) bool {
	switch ask.classId {
	case SidecarWakeClassMail:
		return ask.found
	case SidecarWakeClassCore, SidecarWakeClassTeam:
		return sidecarAppWakeReadCount <= ask.readCount
	}
	return ask.found || sidecarAppWakeReadCount <= ask.readCount
}

func (self *SidecarAppHost) readForWakeWithLock(ask *sidecarAppWakeAsk, session *sidecarAppSession) {
	if ask.cancel != nil {
		ask.cancel()
	}
	var ctx context.Context
	ctx, ask.cancel = context.WithCancel(self.ctx)
	ask.reading = true
	role, instance := session.role, session.instance
	// the server says with a core hint that there is news about the name, and once is enough for a wake
	asksName := ask.nameIds == nil && (ask.classId == SidecarWakeClassCore || ask.classId == SidecarWakeClassLook)
	self.step(func() {
		self.readTold(instance)
		role.waiting(ctx, asksName, func(waiting *sidecarAppWaiting) {
			changed := false
			self.update(func() {
				ask.reading = false
				if ask.endId != "" || self.session != session {
					// what it was read for has ended: nothing of it is told
					return
				}
				ask.resting = true
				ask.waits = append(ask.waits, self.platform.after(sidecarAppWakeReadAgain, func() {
					self.update(func() { ask.resting = false })
				}))
				if waiting == nil {
					return
				}
				ask.readCount += 1
				if waiting.nameIds == nil {
					waiting.nameIds = ask.nameIds
				}
				ask.nameIds = waiting.nameIds
				wanted, _ := self.wantedNoticesWithLock(instance)
				record := self.told[instance]
				if record == nil {
					return
				}
				ask.instance = instance
				notices, endedKeys, next := record.found(instance, waiting, wanted, self.platform.now())
				// two pushes can come at once, and one of them shows it
				ask.notices = slices.DeleteFunc(notices, func(notice *SidecarWakeNotice) bool {
					return !slices.ContainsFunc(notice.members, func(member sidecarAppNoticeMember) bool { return !self.offeredWithLock(ask, member) })
				})
				for _, key := range endedKeys {
					if !slices.Contains(ask.endedKeys, key) {
						ask.endedKeys = append(ask.endedKeys, key)
					}
				}
				changed = !next.equal(record)
				self.told[instance] = next
				if ask.classId == SidecarWakeClassMail {
					// whether or not its notice is wanted
					ask.found = slices.ContainsFunc(waiting.mail, func(mail sidecarAppWaitingMail) bool { return ask.at.UnixMilli() <= mail.timeMillis })
				} else {
					ask.found = 0 < len(ask.notices) || 0 < len(endedKeys)
				}
				for _, notice := range ask.notices {
					self.offered[notice.Key] = sidecarAppOffer{instance: instance, kindId: notice.KindId, many: 1 < len(notice.members), members: notice.members}
				}
			})
			if changed {
				self.keepTold(instance)
			}
		})
	})
}

// Whether another wake than ask has a notice of member to show.
func (self *SidecarAppHost) offeredWithLock(ask *sidecarAppWakeAsk, member sidecarAppNoticeMember) bool {
	return slices.ContainsFunc(self.wakeAsks, func(other *sidecarAppWakeAsk) bool {
		return other != ask && slices.ContainsFunc(other.notices, func(notice *SidecarWakeNotice) bool {
			return slices.ContainsFunc(notice.members, func(offered sidecarAppNoticeMember) bool { return offered.key == member.key })
		})
	})
}

// Ends ask's part in what is open. Its answer goes out once its Sidecar has closed (answerWakesWithLock).
func (self *SidecarAppHost) endWakeWithLock(ask *sidecarAppWakeAsk, endId string) {
	if ask.endId != "" {
		return
	}
	ask.endId = endId
	for _, end := range ask.waits {
		end()
	}
	ask.waits = nil
	if ask.cancel != nil {
		ask.cancel()
	}
	now := self.platform.now()
	ask.waits = append(ask.waits, self.platform.after(max(0, ask.limit.Sub(now)-time.Second), func() {
		self.update(func() { ask.overdue = true })
	}))
	ask.overdue = false
}

// Answers each ended wake once no Sidecar is still closing, whose leases it ends as it goes, or at the latest a second before
// its budget is over: an app that has its answer lets the phone stop it.
func (self *SidecarAppHost) answerWakesWithLock() {
	self.wakeAsks = slices.DeleteFunc(self.wakeAsks, func(ask *sidecarAppWakeAsk) bool {
		if ask.endId == "" || !ask.overdue && self.session == nil && 0 < self.busy[self.place.instance] {
			return false
		}
		for _, end := range ask.waits {
			end()
		}
		result := &SidecarWakeResult{EndId: ask.endId, Notices: NewSidecarWakeNoticeList(), EndedKeys: NewStringList()}
		if (ask.endId == SidecarWakeEndRead || ask.endId == SidecarWakeEndStopped) && self.wakeEndWithLock(ask) == "" {
			for _, notice := range ask.notices {
				result.Notices.Add(self.noticeNowWithLock(ask.instance, notice))
			}
			result.EndedKeys.addAll(ask.endedKeys...)
		}
		if ask.callback != nil {
			self.step(func() { ask.callback.WakeEnded(result) })
		}
		return true
	})
}
