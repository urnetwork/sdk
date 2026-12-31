//go:build !ios_extension && !js && !ios && !android

package sdk

// What a woken phone reads, shows and counts as told, around a scripted Sidecar (sidecar_app_host_wake.go).

import (
	"math"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const testAppWakeBudgetMillis = 25_000

// Wakes the app as a push does, and answers what it hears: at most one result.
func (self *testAppHost) wake(classId string) (results chan *SidecarWakeResult, sub Sub) {
	results = make(chan *SidecarWakeResult, 2)
	return results, self.Wake(classId, "7", testAppWakeBudgetMillis, testAppWakeCallback(results))
}

type testAppWakeCallback chan *SidecarWakeResult

// See SidecarWakeCallback.
func (self testAppWakeCallback) WakeEnded(result *SidecarWakeResult) {
	self <- result
}

// The one result of a wake that has ended, nil while it hasn't.
func testAppWakeResult(t *testing.T, results chan *SidecarWakeResult) *SidecarWakeResult {
	t.Helper()
	synctest.Wait()
	switch len(results) {
	case 0:
		return nil
	case 1:
		return <-results
	}
	t.Fatal("a wake was answered twice")
	return nil
}

// Answers the last read, and says how many there were.
func (self *testAppRole) waits(waiting *sidecarAppWaiting) int {
	var answer func(waiting *sidecarAppWaiting)
	count := 0
	self.platform.settledSet(func() { count = len(self.reads); answer = self.reads[count-1] })
	answer(waiting)
	synctest.Wait()
	return count
}

func testAppApprovals(ids ...string) *sidecarAppWaiting {
	return &sidecarAppWaiting{approvalIds: ids, approvalsWhole: true, mail: []sidecarAppWaitingMail{}}
}

// Wakes the closed app for a change in the storage, has it read waiting, and answers the result. With unshown the app
// didn't get to show it.
func (self *testAppHost) wokenTo(waiting *sidecarAppWaiting, unshown bool) *SidecarWakeResult {
	self.t.Helper()
	return self.wokenToWith(waiting, unshown, "hold-wakes")
}

// wokenTo of an app that has its wakes held as holds says it (testAppRole.holdWakes).
func (self *testAppHost) wokenToWith(waiting *sidecarAppWaiting, unshown bool, holds string) *SidecarWakeResult {
	self.t.Helper()
	results, _ := self.wake(SidecarWakeClassEvs)
	role := self.opened("online", "")
	connect.AssertEqual(self.t, role.called(), "wake:21s "+holds+" read")
	role.held(true)
	for range sidecarAppWakeReadCount {
		role.waits(waiting)
		if role.isClosed() {
			break
		}
		testAppAfter(sidecarAppWakeReadAgain)
	}
	if result := testAppWakeResult(self.t, results); result != nil {
		self.t.Fatalf("answered with %+v before its Sidecar had closed", *result)
	}
	role.finishClose()
	result := testAppWakeResult(self.t, results)
	if result == nil {
		self.t.Fatal("the wake wasn't answered")
	}
	for _, notice := range result.Notices.getAll() {
		connect.AssertEqual(self.t, self.MayShowNotice(notice.Key), true)
		if !unshown {
			self.NoticeShown(notice.Key)
		}
	}
	return result
}

func testAppNoticeTargets(result *SidecarWakeResult) []string {
	targets := []string{}
	for _, notice := range result.Notices.getAll() {
		targets = append(targets, notice.KindId+" "+notice.TargetId)
	}
	return targets
}

// One request makes one notice, however many pushes come for it and though the app starts anew for each, and the notice
// goes once somebody has answered elsewhere.
func TestSidecarAppHostTellsOfAnApprovalOnce(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		result := host.wokenTo(testAppApprovals("one"), true)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{"approval one"})
		connect.AssertEqual(t, result.EndId, SidecarWakeEndRead)
		connect.AssertEqual(t, result.EndedKeys.Len(), 0)
		key := result.Notices.Get(0).Key

		// what the app didn't show is told again, as the same notice
		result = host.wokenTo(testAppApprovals("one"), false)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{"approval one"})
		connect.AssertEqual(t, result.Notices.Get(0).Key, key)
		connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(testAppApprovals("one"), false)), []string{})

		// another start of the app reads it from its file
		host.SidecarAppHost.told = map[string]*sidecarAppToldRecord{}
		result = host.wokenTo(testAppApprovals("two", "one"), false)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{"approval two"})

		result = host.wokenTo(testAppApprovals("two"), false)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{})
		connect.AssertEqual(t, result.EndedKeys.getAll(), []string{key})
		// a read that didn't reach every request says nothing of the others
		result = host.wokenTo(&sidecarAppWaiting{mail: []sidecarAppWaitingMail{}}, false)
		connect.AssertEqual(t, result.EndedKeys.Len(), 0)
	})
}

// What the person saw in the open app is no news as it closes, and what came since is.
func TestSidecarAppHostTellsNothingThatTheOpenAppShowed(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		role := host.front("online", "")
		role.held(true)
		var seen func(waiting *sidecarAppWaiting)
		host.platform.settledSet(func() { seen = role.seen })
		seen(&sidecarAppWaiting{approvalIds: []string{"one"}, approvalsWhole: true})
		seen(&sidecarAppWaiting{mail: []sidecarAppWaitingMail{{id: "old", timeMillis: 5}}})
		host.SetForeground(false)
		host.platform.settledSet(func() { connect.AssertEqual(t, role.seen == nil, true) })
		// too late to be seen
		seen(&sidecarAppWaiting{approvalIds: []string{"one", "two"}, approvalsWhole: true})
		role.called()

		results, _ := host.wake(SidecarWakeClassEvs)
		connect.AssertEqual(t, role.called(), "wake:21s hold-wakes read")
		role.held(true)
		role.waits(&sidecarAppWaiting{
			approvalIds: []string{"one", "two"}, approvalsWhole: true,
			mail: []sidecarAppWaitingMail{{id: "new", timeMillis: 9}, {id: "old", timeMillis: 5}},
		})
		connect.AssertEqual(t, testAppNoticeTargets(testAppWakeResult(t, results)), []string{"approval two", "mail new"})
		// the paused Sidecar goes on waiting for the person
		connect.AssertEqual(t, role.called(), "end-wake")
	})
}

// Nothing is read, shown or counted as told where nobody may see it.
func TestSidecarAppHostShowsNothingWhereNobodyMaySeeIt(t *testing.T) {
	for name, c := range map[string]struct {
		classId string
		before  func(host *testAppHost)
		endId   string
	}{
		"not unlocked since it started": {before: func(host *testAppHost) { host.SetUserUnlocked(false) }, endId: SidecarWakeEndLocked},
		"no gate":                       {before: func(host *testAppHost) { host.shell.setOpen(false) }, endId: SidecarWakeEndNobody},
		"signed out":                    {before: func(host *testAppHost) { host.SetDevice(nil) }, endId: SidecarWakeEndNobody},
		"another person":                {before: func(host *testAppHost) { host.SetDevice(newTestAppOtherMembersDevice()) }, endId: SidecarWakeEndNobody},
		"a support reply":               {classId: SidecarWakeClassSupport, before: func(host *testAppHost) {}, endId: SidecarWakeEndUnknown},
		"closed":                        {before: func(host *testAppHost) { host.SidecarAppHost.Close() }, endId: SidecarWakeEndNobody},
	} {
		t.Run(name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetNotificationsAllowed(testAppAllowed(true, true))
				c.before(host)
				classId := c.classId
				if classId == "" {
					classId = SidecarWakeClassEvs
				}
				results, _ := host.wake(classId)
				// a sign-in may still be on its way
				testAppAfter(sidecarAppWakeSignInWait)
				result := testAppWakeResult(t, results)
				connect.AssertEqual(t, result != nil && result.EndId == c.endId && result.Notices.Len() == 0, true)
				connect.AssertEqual(t, host.openCount(), 0)
			})
		})
	}
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.called()
		results, _ := host.wake(SidecarWakeClassEvs)
		connect.AssertEqual(t, testAppWakeResult(t, results).EndId, SidecarWakeEndFront)
		connect.AssertEqual(t, role.called(), "")
	})
	// a wake opens no keychain
	for _, stateId := range []string{SidecarAppHostLocked, SidecarAppHostRevoked} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.SetNotificationsAllowed(testAppAllowed(true, true))
			results, _ := host.wake(SidecarWakeClassEvs)
			role := host.opened(stateId, "")
			role.finishClose()
			result := testAppWakeResult(t, results)
			connect.AssertEqual(t, result.EndId, map[string]string{SidecarAppHostLocked: SidecarWakeEndLocked, SidecarAppHostRevoked: SidecarWakeEndNobody}[stateId])
			connect.AssertEqual(t, result.Notices.Len(), 0)
		})
	}
}

// A Sidecar that has just opened says that it is locked until it has read its keychain. A wake that came then ended there,
// and what waited for the person made no notice.
func TestSidecarAppHostWakeWaitsForTheKeychainThatIsBeingRead(t *testing.T) {
	opening := func(idle bool) sidecarAppCore {
		core := newTestAppCore(testAppMemberId, SidecarAppHostLocked, "")
		core.opening, core.idle = true, idle
		return core
	}
	woken := func(t *testing.T, host *testAppHost) (*testAppRole, chan *SidecarWakeResult) {
		t.Helper()
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		results, _ := host.wake(SidecarWakeClassEvs)
		role := host.openedWith(opening(false))
		connect.AssertEqual(t, role.isClosed(), false)
		connect.AssertEqual(t, testAppWakeResult(t, results) == nil, true)
		return role, results
	}
	tells := func(t *testing.T, role *testAppRole, results chan *SidecarWakeResult) {
		t.Helper()
		role.says("online", "")
		role.held(true)
		role.waits(testAppApprovals("one"))
		if role.isClosed() {
			role.finishClose()
		}
		result := testAppWakeResult(t, results)
		connect.AssertEqual(t, result != nil && result.EndId == SidecarWakeEndRead, true)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{"approval one"})
	}
	t.Run("it opens", func(t *testing.T) {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			role, results := woken(t, host)
			tells(t, role, results)
		})
	})
	t.Run("the idle time had closed it, and the person used it as they left", func(t *testing.T) {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.SetNotificationsAllowed(testAppAllowed(true, true))
			role := host.front("online", "")
			role.held(true)
			role.idles()
			host.SetForeground(false)
			role.saysAll(opening(true))
			results, _ := host.wake(SidecarWakeClassEvs)
			connect.AssertEqual(t, testAppWakeResult(t, results) == nil, true)
			tells(t, role, results)
		})
	})
	t.Run("its keychain fails", func(t *testing.T) {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			role, results := woken(t, host)
			role.says(SidecarAppHostLocked, "")
			role.finishClose()
			result := testAppWakeResult(t, results)
			connect.AssertEqual(t, result != nil && result.EndId == SidecarWakeEndLocked && result.Notices.Len() == 0, true)
		})
	})
	t.Run("it never says more, and never closes", func(t *testing.T) {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			role, results := woken(t, host)
			// the phone may stop the app at the end of the budget
			testAppAfter(testAppWakeBudgetMillis*time.Millisecond - time.Second)
			connect.AssertEqual(t, role.isClosed(), true)
			result := testAppWakeResult(t, results)
			connect.AssertEqual(t, result != nil && result.EndId == SidecarWakeEndLate && result.Notices.Len() == 0, true)
			role.finishClose()
		})
	})
}

// What a wake has read is dropped where the person signs out, is taken out of the network, or opens the app, though the
// answer was on its way.
func TestSidecarAppHostDropsWhatAWakeFoundAsThePersonLeaves(t *testing.T) {
	for name, leave := range map[string]func(host *testAppHost, role *testAppRole){
		"signed out":       func(host *testAppHost, role *testAppRole) { host.SetDevice(nil) },
		"another signs in": func(host *testAppHost, role *testAppRole) { host.SetDevice(newTestAppOtherMembersDevice()) },
		"the app opens":    func(host *testAppHost, role *testAppRole) { host.SetForeground(true) },
		"the gate closes":  func(host *testAppHost, role *testAppRole) { host.shell.setOpen(false) },
	} {
		// before the read answers, and while the Sidecar that was read closes
		for _, read := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
					host.SetNotificationsAllowed(testAppAllowed(true, true))
					results, _ := host.wake(SidecarWakeClassEvs)
					role := host.opened("online", "")
					role.held(true)
					if !read {
						leave(host, role)
					}
					role.waits(testAppApprovals("one"))
					if read {
						leave(host, role)
					}
					role.finishClose()
					connect.AssertEqual(t, testAppNoticeTargets(testAppWakeResult(t, results)), []string{})
					key := sidecarAppNoticeKey(SidecarWakeNoticeApproval, testAppInstance, "one")
					connect.AssertEqual(t, host.MayShowNotice(key), false)
				})
			})
		}
	}
	// a sign-out that is still under way as the app closes
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		role.held(true)
		host.signsOut(false, false)
		host.SetForeground(false)
		role.called()
		results, _ := host.wake(SidecarWakeClassEvs)
		connect.AssertEqual(t, testAppWakeResult(t, results).EndId, SidecarWakeEndNobody)
		connect.AssertEqual(t, role.called(), "")
	})
	// the notice was on its way to the screen
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		key := host.wokenTo(testAppApprovals("one"), true).Notices.Get(0).Key
		host.SetDevice(nil)
		connect.AssertEqual(t, host.MayShowNotice(key), false)
	})
}

// A phone that gets no connection, or a core that never answers, gives the time back a second before it is over at the
// latest, and one that the phone takes back at once.
func TestSidecarAppHostEndsAWakeInItsTime(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		results, _ := host.wake(SidecarWakeClassEvs)
		role := host.opened("offline", "")
		connect.AssertEqual(t, role.called(), "wake:21s")
		testAppAfter(21*time.Second - time.Millisecond)
		connect.AssertEqual(t, role.isClosed(), false)
		testAppAfter(time.Millisecond)
		connect.AssertEqual(t, role.called(), "close")
		connect.AssertEqual(t, testAppWakeResult(t, results) == nil, true)
		// and its close takes too long
		testAppAfter(3 * time.Second)
		connect.AssertEqual(t, testAppWakeResult(t, results).EndId, SidecarWakeEndLate)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		results, sub := host.wake(SidecarWakeClassEvs)
		role := host.opened("online", "")
		sub.Close()
		role.finishClose()
		connect.AssertEqual(t, testAppWakeResult(t, results).EndId, SidecarWakeEndStopped)
		sub.Close()
		connect.AssertEqual(t, testAppWakeResult(t, results) == nil, true)
	})
	// the app that this wake started reads its sign-in a moment later
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(nil)
		results, _ := host.wake(SidecarWakeClassEvs)
		testAppAfter(sidecarAppWakeSignInWait - time.Second)
		host.SetDevice(host.device)
		connect.AssertEqual(t, host.lastOpen().kindId, SidecarAppWindowWake)
		testAppAfter(time.Minute)
		connect.AssertEqual(t, testAppWakeResult(t, results).EndId, SidecarWakeEndLate)
	})
}

// A read that finds nothing new is made again, since a push can come before what it is about.
func TestSidecarAppHostReadsAgainForAWake(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		results, _ := host.wake(SidecarWakeClassEvs)
		role := host.opened("online", "")
		role.held(true)
		role.called()
		connect.AssertEqual(t, role.waits(nil), 1)
		connect.AssertEqual(t, role.called(), "")
		testAppAfter(sidecarAppWakeReadAgain)
		connect.AssertEqual(t, role.called(), "read")
		role.waits(testAppApprovals())
		testAppAfter(sidecarAppWakeReadAgain)
		connect.AssertEqual(t, role.waits(testAppApprovals("one")), 3)
		role.finishClose()
		connect.AssertEqual(t, testAppNoticeTargets(testAppWakeResult(t, results)), []string{"approval one"})
	})
}

// Mail that was told and read stays in the inbox. It is no news, so the wake reads again for what its push was about, and its
// notice is taken away once.
func TestSidecarAppHostReadsAgainPastMailThatWasToldAndRead(t *testing.T) {
	old := func(read bool) sidecarAppWaitingMail {
		return sidecarAppWaitingMail{id: "old", timeMillis: 5, quiet: read, read: read}
	}
	inbox := func(mail ...sidecarAppWaitingMail) *sidecarAppWaiting {
		return &sidecarAppWaiting{approvalsWhole: true, mail: mail}
	}
	approval := inbox(old(true))
	approval.approvalIds = []string{"one"}
	for want, second := range map[string]*sidecarAppWaiting{
		"approval one": approval,
		"mail new":     inbox(sidecarAppWaitingMail{id: "new", timeMillis: 9}, old(true)),
	} {
		t.Run(want, func(t *testing.T) {
			// the open app showed the mail, or a notice did
			for _, noticed := range []bool{false, true} {
				testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
					key := sidecarAppNoticeKey(SidecarWakeNoticeMail, testAppInstance, "old")
					host.platform.keepTold(testAppInstance, &sidecarAppToldRecord{MailKnown: true, Mail: map[bool][]string{false: {key}}[noticed]})
					host.SetNotificationsAllowed(testAppAllowed(true, true))
					if noticed {
						connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(inbox(old(false)), false)), []string{"mail old"})
						// still unread: the notice stands
						connect.AssertEqual(t, host.wokenTo(inbox(old(false)), false).EndedKeys.Len(), 0)
						connect.AssertEqual(t, host.wokenTo(inbox(old(true)), false).EndedKeys.getAll(), []string{key})
						// another start of the app reads from its file that this was said
						host.SidecarAppHost.told = map[string]*sidecarAppToldRecord{}
					}

					results, _ := host.wake(SidecarWakeClassEvs)
					role := host.opened("online", "")
					role.held(true)
					connect.AssertEqual(t, role.waits(inbox(old(true))), 1)
					connect.AssertEqual(t, role.isClosed(), false)
					testAppAfter(sidecarAppWakeReadAgain)
					connect.AssertEqual(t, role.waits(second), 2)
					role.finishClose()
					result := testAppWakeResult(t, results)
					connect.AssertEqual(t, testAppNoticeTargets(result), []string{want})
					connect.AssertEqual(t, result.EndedKeys.Len(), 0)
				})
			}
		})
	}
}

// The notice of a mail that was deleted elsewhere is taken away once, and not where the mail is only out of what was read.
func TestSidecarAppHostTakesTheNoticeOfADeletedMailAway(t *testing.T) {
	key := sidecarAppNoticeKey(SidecarWakeNoticeMail, testAppInstance, "one")
	one, other := sidecarAppWaitingMail{id: "one", timeMillis: 5}, sidecarAppWaitingMail{id: "other", timeMillis: 7, quiet: true}
	for _, test := range []struct {
		name string
		// what the next wake reads, once the mail isn't in it
		fromMillis int64
		ends       bool
	}{
		{"the whole inbox", 0, true},
		{"as far back as the mail", 5, true},
		{"newer mail alone", 7, false},
		{"mail that can't be read", math.MaxInt64, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
				host.SetNotificationsAllowed(testAppAllowed(true, true))
				connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(&sidecarAppWaiting{approvalsWhole: true, mail: []sidecarAppWaitingMail{one}}, false)), []string{"mail one"})
				without := &sidecarAppWaiting{approvalsWhole: true, mail: []sidecarAppWaitingMail{other}, mailFromMillis: test.fromMillis}
				want := map[bool][]string{true: {key}, false: {}}[test.ends]
				connect.AssertEqual(t, slices.Equal(host.wokenTo(without, false).EndedKeys.getAll(), want), true)
				connect.AssertEqual(t, host.wokenTo(without, false).EndedKeys.Len(), 0)
			})
		})
	}
}

func TestSidecarAppMailFromMillis(t *testing.T) {
	messages := []*sidecar.MailInboxMessage{{TimeMillis: 9}, {TimeMillis: 5}}
	for _, test := range []struct {
		page       sidecar.MailInboxPage
		fromMillis int64
	}{
		{sidecar.MailInboxPage{Messages: messages}, 0},
		{sidecar.MailInboxPage{}, 0},
		{sidecar.MailInboxPage{Messages: messages, NextCursor: "next"}, 6},
		{sidecar.MailInboxPage{NextCursor: "next"}, math.MaxInt64},
		{sidecar.MailInboxPage{Messages: messages, Unreadable: 1}, math.MaxInt64},
	} {
		connect.AssertEqual(t, sidecarAppMailFromMillis(&test.page), test.fromMillis)
	}
}

// This phone receives the mail itself, so the wake lasts until the mail is here, whether or not its notice is wanted.
func TestSidecarAppHostAWakeForMailLastsUntilItIsHere(t *testing.T) {
	for _, wanted := range []bool{true, false} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.SetNotificationsAllowed(testAppAllowed(true, wanted))
			host.platform.keepTold(testAppInstance, &sidecarAppToldRecord{MailKnown: true})
			results, _ := host.wake(SidecarWakeClassMail)
			role := host.opened("online", "")
			role.held(true)
			before := sidecarAppWaitingMail{id: "before", timeMillis: time.Now().Add(-time.Minute).UnixMilli(), quiet: true, read: true}
			for range 5 {
				role.waits(&sidecarAppWaiting{approvalsWhole: true, mail: []sidecarAppWaitingMail{before}})
				testAppAfter(sidecarAppWakeReadAgain)
			}
			connect.AssertEqual(t, role.isClosed(), false)
			came := sidecarAppWaitingMail{id: "came", timeMillis: time.Now().UnixMilli()}
			role.waits(&sidecarAppWaiting{approvalsWhole: true, mail: []sidecarAppWaitingMail{came, before}})
			role.finishClose()
			want := map[bool][]string{true: {"mail came"}, false: {}}[wanted]
			connect.AssertEqual(t, testAppNoticeTargets(testAppWakeResult(t, results)), want)
		})
	}
}

// Two pushes at once are two answers, and one notice.
func TestSidecarAppHostTwoWakesAtOnceShowOneNotice(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		first, _ := host.wake(SidecarWakeClassEvs)
		role := host.opened("online", "")
		connect.AssertEqual(t, role.called(), "wake:21s hold-wakes read")
		testAppAfter(time.Second)
		second, _ := host.wake(SidecarWakeClassEvs)
		// it runs on for the second one, whose grant is there before the first one's ends
		connect.AssertEqual(t, slices.Contains([]string{"wake:21s end-wake hold-wakes read", "hold-wakes read wake:21s end-wake"}, role.called()), true)
		var reads []func(waiting *sidecarAppWaiting)
		var holds []func(whole bool)
		host.platform.settledSet(func() { reads, holds = slices.Clone(role.reads), slices.Clone(role.holds) })
		for _, held := range holds {
			held(true)
		}
		reads[0](testAppApprovals("one"))
		synctest.Wait()
		result := testAppWakeResult(t, first)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{"approval one"})
		host.NoticeShown(result.Notices.Get(0).Key)
		reads[1](testAppApprovals("one"))
		for range sidecarAppWakeReadCount - 1 {
			testAppAfter(sidecarAppWakeReadAgain)
			role.waits(testAppApprovals("one"))
		}
		role.finishClose()
		connect.AssertEqual(t, testAppNoticeTargets(testAppWakeResult(t, second)), []string{})
	})
}

// An address without notifications, mail that was read, and mail that is older than all that was told of make no notice.
func TestSidecarAppToldRecordOfMail(t *testing.T) {
	messages := []*sidecar.MailInboxMessage{
		{Id: "new", Address: "a@x.example", TimeMillis: 9},
		{Id: "muted", Address: "B@x.example", TimeMillis: 8},
		{Id: "read", Address: "a@x.example", TimeMillis: 7, Seen: true},
	}
	mail := sidecarAppWaitingMailOf(messages, map[string]*sidecar.MailInboxPreference{"b@x.example": {}})
	all := sidecarAppNotifications{approvals: true, mail: true}
	targets := func(notices []*SidecarWakeNotice) []string {
		targets := []string{}
		for _, notice := range notices {
			targets = append(targets, notice.TargetId)
		}
		return targets
	}
	known := &sidecarAppToldRecord{MailKnown: true}
	notices, _, next := known.found(testAppInstance, &sidecarAppWaiting{mail: mail}, all, time.Now())
	connect.AssertEqual(t, targets(notices), []string{"new"})
	// it is told once it is shown
	connect.AssertEqual(t, slices.Contains(next.Mail, notices[0].Key), false)
	connect.AssertEqual(t, len(next.Mail), 2)
	// the phone's own switch is off, so nothing is counted either
	notices, _, next = known.found(testAppInstance, &sidecarAppWaiting{mail: mail}, sidecarAppNotifications{approvals: true}, time.Now())
	connect.AssertEqual(t, targets(notices), []string{})
	connect.AssertEqual(t, next.equal(known), true)

	page := []sidecarAppWaitingMail{}
	for index := range sidecarAppWakeMailMax {
		page = append(page, sidecarAppWaitingMail{id: string(rune('a' + index)), timeMillis: int64(100 - index)})
	}
	// of an inbox that was never read here, the newest alone
	notices, _, _ = (&sidecarAppToldRecord{}).found(testAppInstance, &sidecarAppWaiting{mail: page}, all, time.Now())
	connect.AssertEqual(t, targets(notices), []string{"a"})
	notices, _, next = known.found(testAppInstance, &sidecarAppWaiting{mail: page}, all, time.Now())
	// more than a few are one notice
	connect.AssertEqual(t, targets(notices), []string{""})
	connect.AssertEqual(t, notices[0].Count, sidecarAppWakeMailMax)
	next.shown(notices[0].Key, sidecarAppOffer{kindId: SidecarWakeNoticeMail, many: true, members: notices[0].members})
	// the page's newest went, and an older one came up in its place
	page = append(page[1:], sidecarAppWaitingMail{id: "older", timeMillis: 1})
	notices, _, _ = next.found(testAppInstance, &sidecarAppWaiting{mail: page}, all, time.Now())
	connect.AssertEqual(t, targets(notices), []string{})
}

// A person is told once that their own request for access was answered, however many wakes find it, and not at all of one that
// was answered with the app in front. It goes by the word for approvals.
func TestSidecarAppHostTellsOfAnAnswerOnce(t *testing.T) {
	answered := func(ids ...string) *sidecarAppWaiting {
		waiting := testAppApprovals()
		waiting.answeredIds = append([]string{}, ids...)
		return waiting
	}
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		host.wokenTo(answered(), false)
		connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(answered("one"), true)), []string{"answer one"})
		// the phone took the app's time before it showed it
		connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(answered("one"), false)), []string{"answer one"})
		result := host.wokenTo(answered("one"), false)
		connect.AssertEqual(t, testAppNoticeTargets(result), []string{})
		connect.AssertEqual(t, result.EndedKeys.Len(), 0)
		connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(answered("two", "one"), false)), []string{"answer two"})
		// a read that failed forgets nothing
		connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(testAppApprovals(), false)), []string{})
		connect.AssertEqual(t, testAppNoticeTargets(host.wokenTo(answered("two", "one"), false)), []string{})
	})

	record := &sidecarAppToldRecord{}
	all := sidecarAppNotifications{approvals: true, mail: true}
	// never looked at here: the newest alone
	notices, _, next := record.found(testAppInstance, answered("c", "b", "a"), all, time.Now())
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, notices[0].TargetId, "c")
	connect.AssertEqual(t, len(next.Answers), 2)
	notices, _, next = record.found(testAppInstance, answered("c"), sidecarAppNotifications{mail: true}, time.Now())
	connect.AssertEqual(t, len(notices), 0)
	connect.AssertEqual(t, next.AnswersKnown, false)
	// the open app showed them, and what it reads of the rest leaves them
	record.seen(testAppInstance, answered("c", "b", "a"))
	record.seen(testAppInstance, testAppApprovals("one"))
	notices, _, next = record.found(testAppInstance, answered("d", "c", "b", "a"), all, time.Now())
	connect.AssertEqual(t, len(notices), 1)
	connect.AssertEqual(t, notices[0].TargetId, "d")
	connect.AssertEqual(t, len(next.Answers), 3)
}

func TestSidecarAppAnsweredOfIsTheNewestFirst(t *testing.T) {
	asked := []*sidecarDirectoryAsked{nil, {}}
	for index := range sidecarAppWakeAnswerMax + 1 {
		asked = append(asked, &sidecarDirectoryAsked{Stub: &sidecar.DirectoryRequestStub{RequestId: string(rune('a' + index))}})
	}
	ids := sidecarAppAnsweredOf(asked)
	connect.AssertEqual(t, len(ids), sidecarAppWakeAnswerMax)
	connect.AssertEqual(t, ids[0], string(rune('a'+sidecarAppWakeAnswerMax)))
	// none is an answer too: it was read
	connect.AssertEqual(t, sidecarAppAnsweredOf(nil) != nil, true)
}

// Each thing that waits is one kind of notice. Nobody is woken for a request that this phone can't answer, but for one that
// is about a way into their account.
func TestSidecarAppWaitingOfLeavesOutWhatThisPhoneCantAnswer(t *testing.T) {
	item := func(actionId string, decisions ...string) *SidecarApprovalItem {
		return &SidecarApprovalItem{ApprovalId: newId([16]byte(sidecar.NewId())), Action: actionId, Decisions: sidecarStringListOf(decisions)}
	}
	answers := item("alias_create", SidecarDecisionApprove, SidecarDecisionDeny)
	list := NewSidecarApprovalList()
	held := item(sidecarDeliveryReview, SidecarDecisionApprove)
	alarm, admission, signed := item(""), item("", SidecarDecisionApprove), item("")
	alarm.Kind, admission.Kind, signed.Kind = SidecarApprovalKindAdmissionAlarm, SidecarApprovalKindAdmission, SidecarApprovalKindAdmission
	list.addAll(answers, held, item(sidecarDeliveryReview), item("alias_create"), &SidecarApprovalItem{Decisions: NewStringList()}, alarm, admission, signed)
	waiting := sidecarAppWaitingOf(list)
	connect.AssertEqual(t, waiting.approvalIds, []string{answers.ApprovalId.String()})
	connect.AssertEqual(t, waiting.heldIds, []string{held.ApprovalId.String()})
	connect.AssertEqual(t, waiting.securityIds, []string{alarm.ApprovalId.String(), admission.ApprovalId.String()})
	connect.AssertEqual(t, waiting.approvalsWhole, true)
	connect.AssertEqual(t, sidecarAppWaitingOf(nil).approvalsWhole, false)
}

// The file names no request and no message, and goes with the sign-out.
func TestSidecarAppPhoneKeepsWhatWasToldWithoutNamingIt(t *testing.T) {
	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: t.TempDir()}, nil, nil)
	connect.AssertEqual(t, phone.told(testAppInstance).equal(&sidecarAppToldRecord{}), true)
	record := &sidecarAppToldRecord{MailKnown: true, MailFromMillis: 7}
	for index := range sidecarAppToldApprovalMax {
		record.Approvals = append(record.Approvals, sidecarAppNoticeKey(SidecarWakeNoticeApproval, testAppInstance, string(rune('a'+index))))
	}
	for index := range sidecarAppWakeMailMax {
		record.Mail = append(record.Mail, sidecarAppNoticeKey(SidecarWakeNoticeMail, testAppInstance, string(rune('a'+index))))
	}
	for _, key := range record.Mail {
		record.noticed(key, time.Now().UnixMilli())
	}
	// one notice more than are kept
	record.noticed("mail-0123456789abcdef", 1)
	connect.AssertEqual(t, len(record.MailNotices), sidecarAppWakeMailMax)
	connect.AssertEqual(t, record.MailNotices["mail-0123456789abcdef"], int64(0))
	// the largest one still reads
	if err := phone.keepTold(testAppInstance, record); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, phone.told(testAppInstance).equal(record), true)
	if ended, err := phone.finishSignOut(testAppSignOutRecord()); err != nil || !ended {
		t.Fatalf("the sign-out ended %t, %v", ended, err)
	}
	connect.AssertEqual(t, phone.told(testAppInstance).equal(&sidecarAppToldRecord{}), true)
}
