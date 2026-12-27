//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Other devices over devices and plans that stand in, ported from Android's
// OtherDeviceReviewTest, with the revocation it did not have.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testOtherDevicesSource struct {
	stateLock sync.Mutex
	changed   func()
	list      []*SidecarDevice
	err       error
	plan      func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan
	asks      []sidecarRevokeAsk
	result    *SidecarResult
	revoked   []string
	presence  bool
	lost      []*SidecarConnectionReplace
	// what the device left, how often that was read, and what came of keeping it
	left      *sidecarRevokeKeep
	leftErr   error
	leftReads int
	elsewhere bool
	kept      *sidecarRevokeKept
	// our servers refuse to sign the device's app out
	stillSignedIn bool
	reads         int
}

func (self *testOtherDevicesSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testOtherDevicesSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
}

func (self *testOtherDevicesSource) devices(ctx context.Context) (list []*SidecarDevice, err error) {
	self.set(func() {
		self.reads++
		list, err = self.list, self.err
	})
	return
}

func (self *testOtherDevicesSource) preview(ctx context.Context, device *SidecarDevice, ask sidecarRevokeAsk) (plan *SidecarRevokePlan) {
	if sidecarViewWait(ctx, time.Second) != nil {
		return nil
	}
	self.set(func() {
		self.asks = append(self.asks, ask)
		plan = self.plan(device, ask)
	})
	return
}

func (self *testOtherDevicesSource) keep(ctx context.Context, plan *SidecarRevokePlan) (left *sidecarRevokeKeep, err error) {
	self.set(func() {
		self.leftReads++
		left, err = self.left, self.leftErr
	})
	return
}

func (self *testOtherDevicesSource) canKeep() (can bool) {
	self.set(func() { can = !self.elsewhere })
	return
}

func (self *testOtherDevicesSource) revoke(ctx context.Context, plan *SidecarRevokePlan, choice *sidecarRevokeChoice) (result *SidecarResult, outcome *sidecarRevokeOutcome) {
	if sidecarViewWait(ctx, time.Second) != nil {
		return nil, nil
	}
	self.set(func() {
		outcome = &sidecarRevokeOutcome{stillSignedIn: self.stillSignedIn}
		texts := []string{plan.PlanId.String()}
		for _, keyId := range choice.keyIds {
			texts = append(texts, hex.EncodeToString(keyId))
		}
		if choice.lossId != "" {
			texts = append(texts, "loses "+choice.lossId)
		}
		if choice.isKept {
			texts = append(texts, "keep")
			outcome.kept = self.kept
		}
		self.revoked = append(self.revoked, strings.Join(texts, " "))
		result = self.result
	})
	return
}

func (self *testOtherDevicesSource) hasPresence() (presence bool) {
	self.set(func() { presence = self.presence })
	return
}

func (self *testOtherDevicesSource) replaces(ctx context.Context) (replaces []*SidecarConnectionReplace, err error) {
	self.set(func() { replaces = self.lost })
	return
}

// A plan of device for ask, with items besides what the reason always has.
func testRevokePlan(device *SidecarDevice, ask sidecarRevokeAsk, items ...*SidecarRevokeItem) *SidecarRevokePlan {
	plan := &SidecarRevokePlan{
		PlanId: NewId(), SidecarId: device.SidecarId, Name: device.Name, Reason: ask.reason, Items: NewSidecarRevokeItemList(),
		Signatures: 1, Presence: true,
	}
	if ask.reason == SidecarRevokeCompromise {
		plan.SinceN = max(ask.sinceN, 7)
		plan.SinceMillis = ask.heldAtMillis
	}
	plan.Items.addAll(items...)
	return plan
}

func testRevokeKey(id byte) *SidecarRevokeItem {
	return &SidecarRevokeItem{Effect: SidecarRevokeEffectKey, Kind: "key", Name: fmt.Sprintf("key %d", id), Id: []byte{id, 0xab}, Position: int64(id)}
}

type testOtherDevices struct {
	*SidecarOtherDevicesViewController
	source  *testOtherDevicesSource
	member  *testShownMember
	app     *sidecarTestApp[SidecarOtherDevicesSnapshot]
	devices sidecarTestHolder[SidecarOtherDeviceRow]
	plan    sidecarTestHolder[SidecarRevokeRow]
	// the device the tests take away
	key string
}

func (self *testOtherDevices) OtherDevicesViewChanged() {
	self.app.changed()
}

func (self *testOtherDevices) settled() *SidecarOtherDevicesSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

// The plan of the one device for ask, as it is shown.
func (self *testOtherDevices) planned(reasonId string, heldAtMillis int64) *SidecarDeviceRevocation {
	self.Choose(self.key)
	self.ask(reasonId, heldAtMillis, 0)
	return self.settled().Revocation
}

// The person's answers and the plan for them.
func (self *testOtherDevices) ask(reasonId string, heldAtMillis int64, sinceN int64) {
	self.Answer(reasonId)
	self.SetHeldAt(heldAtMillis)
	self.Preview(sinceN)
}

func testOtherDevicesShown(t *testing.T, test func(t *testing.T, page *testOtherDevices)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		device := &SidecarDevice{SidecarId: NewId(), Name: "Old phone", State: SidecarDeviceLive, AdmittedMillis: 5}
		page := &testOtherDevices{
			source: &testOtherDevicesSource{
				list:     []*SidecarDevice{{SidecarId: NewId(), Name: "This one", This: true, State: SidecarDeviceLive}, device},
				result:   &SidecarResult{Ok: true, Value: "12"},
				presence: true,
				plan: func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
					return testRevokePlan(device, ask, testRevokeKey(1), testRevokeKey(2))
				},
			},
			member: &testShownMember{},
			key:    device.SidecarId.String(),
		}
		page.SidecarOtherDevicesViewController = newSidecarOtherDevicesViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		page.app = &sidecarTestApp[SidecarOtherDevicesSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarOtherDevicesSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarOtherDevicesSnapshot) {
				page.devices.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
				if snapshot.Revocation == nil {
					page.plan = sidecarTestHolder[SidecarRevokeRow]{}
				} else {
					page.plan.apply(t, snapshot.Revocation.List, snapshot.Revocation.Rows.getAll(), nil)
				}
			},
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

// Only the others are offered, and only from an answer with this device in it
// once.
func TestSidecarOtherDevicesRows(t *testing.T) {
	this := &SidecarDevice{SidecarId: NewId(), This: true, State: SidecarDeviceLive}
	other := &SidecarDevice{SidecarId: NewId(), Name: "a\u202e b", State: SidecarDeviceRevoked}
	rows, others, err := sidecarOtherDeviceRowsOf([]*SidecarDevice{other, this})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(rows), 1)
	connect.AssertEqual(t, rows[0].Name, "a b")
	connect.AssertEqual(t, rows[0].CanRevoke, false)
	connect.AssertEqual(t, others.thisId, this.SidecarId.String())
	for reason, canReport := range map[string]bool{
		SidecarRevokeLost: true, sidecarRevokedRemoved: true, SidecarRevokeCompromise: false, "unpaired": false, "reaped": false, "": false,
	} {
		rows, _, err := sidecarOtherDeviceRowsOf([]*SidecarDevice{this, {SidecarId: NewId(), State: SidecarDeviceRevoked, RevokeReason: reason}})
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, rows[0].CanRevoke, canReport)
	}
	// the order is the day they were added: a key change says nothing
	first := &SidecarOtherDeviceRow{Key: "first", StateId: SidecarDeviceLive, AdmittedAtMillis: 1}
	second := &SidecarOtherDeviceRow{Key: "second", StateId: SidecarDeviceStale, AdmittedAtMillis: 2}
	gone := &SidecarOtherDeviceRow{Key: "gone", StateId: SidecarDeviceRevoked, AdmittedAtMillis: 3}
	connect.AssertEqual(t, compareSidecarOtherDeviceRows(first, second) < 0, true)
	connect.AssertEqual(t, compareSidecarOtherDeviceRows(gone, first) < 0, true)
	for name, devices := range map[string][]*SidecarDevice{
		"without this device":       {other},
		"nothing":                   {},
		"with two of this device":   {this, {SidecarId: NewId(), This: true}},
		"with a device twice":       {this, other, other},
		"with this device as other": {this, {SidecarId: this.SidecarId}},
		"with this device again":    {{SidecarId: this.SidecarId}, this},
		"with one of no id":         {this, {}},
	} {
		if _, _, err := sidecarOtherDeviceRowsOf(devices); err == nil {
			t.Errorf("an answer %s was shown", name)
		}
	}
}

// Whether the person still has the device is their answer: no app can remove one
// without it, and none finds an answer already given.
func TestSidecarOtherDevicesNothingGoesWithoutAnAnswer(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		nothing := func(reasonId string) {
			t.Helper()
			page.Preview(0)
			page.PreviewAgain()
			asked := page.settled().Revocation
			page.Revoke(asked.Version)
			asked = page.settled().Revocation
			connect.AssertEqual(t, asked.StepId, SidecarRevokeStepReason)
			connect.AssertEqual(t, asked.ReasonId, reasonId)
			connect.AssertEqual(t, asked.CanPreview, false)
			connect.AssertEqual(t, asked.CanRevoke, false)
			connect.AssertEqual(t, len(page.source.asks), 0)
			connect.AssertEqual(t, len(page.source.revoked), 0)
		}
		page.Choose(page.key)
		nothing("")
		// a time is no answer, and neither is a word that isn't one
		page.SetHeldAt(1000)
		page.Answer("")
		page.Answer("removed")
		nothing("")
		page.Back()

		// lost or stolen needs to know since when
		page.Choose(page.key)
		page.Answer(SidecarRevokeCompromise)
		page.SetHeldAt(0)
		page.SetHeldAt(-1)
		nothing(SidecarRevokeCompromise)

		// the answer can be changed until there is a plan, and the plan is the last one's
		page.SetHeldAt(1000)
		page.Answer(SidecarRevokeLost)
		connect.AssertEqual(t, page.settled().Revocation.CanPreview, true)
		page.Preview(3)
		plan := page.settled().Revocation
		connect.AssertEqual(t, plan.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, page.source.asks[0], sidecarRevokeAsk{reason: SidecarRevokeLost})
		page.Answer(SidecarRevokeCompromise)
		page.SetHeldAt(1000)
		connect.AssertEqual(t, page.settled().Revocation.ReasonId, SidecarRevokeLost)

		// one device's answer is not the next one's
		page.Back()
		connect.AssertEqual(t, page.settled().Revocation.ReasonId, SidecarRevokeLost)
		page.Back()
		page.Choose(page.key)
		connect.AssertEqual(t, page.settled().Revocation.ReasonId, "")
	})
}

// The keys of a shared inbox and what the device moved into a project, which may
// go with it for good, are lines of the review. Confirming it confirms them.
func TestSidecarOtherDevicesShowsWhatGoesWithTheDevice(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() {
			page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
				return testRevokePlan(device, ask, testRevokeKey(1),
					&SidecarRevokeItem{Effect: "lose", Kind: "inbox", Id: []byte{4}, Name: "group nobody"},
					&SidecarRevokeItem{Effect: "lose", Kind: "moved", Id: []byte{5}, Name: "waiting docs site"},
				)
			}
		})
		revocation := page.planned(SidecarRevokeLost, 0)
		connect.AssertEqual(t, revocation.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, []int64{revocation.LoseCount, revocation.StandsCount, revocation.KeyCount}, []int64{2, 0, 1})
		lines := []string{}
		for _, row := range page.plan.rows {
			lines = append(lines, strings.Join([]string{row.EffectId, row.KindId, row.InboxId, row.KeysId, row.Name}, "|"))
		}
		slices.Sort(lines)
		connect.AssertEqual(t, lines, []string{"key|key|||key 1", "lose|inbox|group|nobody|", "lose|moved|moved|waiting|docs site"})
		connect.AssertEqual(t, revocation.CanRevoke, true)
		page.Revoke(revocation.Version)
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarRevokeOutcomeDone)
	})
}

// A device that went the ordinary way can still be reported as lost or stolen,
// and as nothing else.
func TestSidecarOtherDevicesReportsARemovedDevice(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() {
			removed := *page.source.list[1]
			removed.State, removed.RevokeReason = SidecarDeviceRevoked, SidecarRevokeLost
			page.source.list = []*SidecarDevice{page.source.list[0], &removed}
		})
		page.Refresh()
		page.settled()
		connect.AssertEqual(t, page.devices.rows[0].CanRevoke, true)

		page.Choose(page.key)
		page.Answer(SidecarRevokeLost)
		page.Preview(0)
		asked := page.settled().Revocation
		connect.AssertEqual(t, asked.Removed, true)
		connect.AssertEqual(t, asked.ReasonId, SidecarRevokeCompromise)
		connect.AssertEqual(t, asked.StepId, SidecarRevokeStepReason)
		connect.AssertEqual(t, len(page.source.asks), 0)

		page.SetHeldAt(1000)
		page.Preview(0)
		plan := page.settled().Revocation
		connect.AssertEqual(t, plan.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, plan.Removed, true)
		page.Revoke(plan.Version)
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarRevokeOutcomeDone)

		// reported once, there is nothing more to say of it
		page.source.set(func() {
			reported := *page.source.list[1]
			reported.RevokeReason = SidecarRevokeCompromise
			page.source.list = []*SidecarDevice{page.source.list[0], &reported}
		})
		page.Refresh()
		page.settled()
		connect.AssertEqual(t, page.devices.rows[0].CanRevoke, false)
		page.Choose(page.key)
		connect.AssertEqual(t, page.settled().Revocation == nil, true)
	})
}

// Where the plan would hold this device back, the page names another device as
// a way only where there is one that can.
func TestSidecarOtherDevicesNamesAnotherDeviceOnlyWhereOneCan(t *testing.T) {
	for _, test := range []struct {
		name  string
		third *SidecarDevice
		can   bool
	}{
		{"none", nil, false},
		{"one that can", &SidecarDevice{State: SidecarDeviceLive, CanApprove: true}, true},
		{"one that can't approve", &SidecarDevice{State: SidecarDeviceLive}, false},
		{"one that is paused", &SidecarDevice{State: SidecarDeviceParked, CanApprove: true}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
				page.source.set(func() {
					target := *page.source.list[1]
					target.CanApprove = true
					page.source.list = []*SidecarDevice{page.source.list[0], &target}
					if test.third != nil {
						test.third.SidecarId = NewId()
						page.source.list = append(page.source.list, test.third)
					}
					page.source.plan = func(*SidecarDevice, sidecarRevokeAsk) *SidecarRevokePlan {
						return &SidecarRevokePlan{Code: SidecarCodeRevokeParksSelf}
					}
				})
				page.Refresh()
				page.settled()
				refused := page.planned(SidecarRevokeCompromise, 1000)
				connect.AssertEqual(t, refused.RefusalId, SidecarCodeRevokeParksSelf)
				connect.AssertEqual(t, refused.AnotherCanRevoke, test.can)
			})
		})
	}
}

func TestSidecarOtherDevicesRevokes(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		connect.AssertEqual(t, len(page.devices.rows), 1)
		// nothing goes without a plan
		page.Revoke(0)
		page.Choose(page.key)
		connect.AssertEqual(t, page.settled().Revocation.StepId, SidecarRevokeStepReason)
		page.Revoke(page.settled().Revocation.Version)
		page.settled()
		connect.AssertEqual(t, len(page.source.revoked), 0)

		page.ask(SidecarRevokeLost, 0, 0)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Revocation.StepId, SidecarRevokeStepReading)
		plan := page.settled().Revocation
		connect.AssertEqual(t, plan.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, plan.KeyCount, int64(2))
		connect.AssertEqual(t, plan.KeyOnCount, int64(2))
		connect.AssertEqual(t, len(page.plan.rows), 2)

		// the key the person keeps is not removed
		page.SetKeyOn(page.plan.rows[0].Key, false)
		next := page.settled().Revocation
		connect.AssertEqual(t, next.KeyOnCount, int64(1))
		connect.AssertEqual(t, page.plan.rows[0].On, false)
		page.Revoke(plan.Version)
		page.settled()
		connect.AssertEqual(t, len(page.source.revoked), 0)

		page.Revoke(next.Version)
		page.Revoke(next.Version)
		page.Back()
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Revocation.StepId, SidecarRevokeStepRevoking)
		snapshot := page.settled()
		connect.AssertEqual(t, len(page.source.revoked), 1)
		connect.AssertEqual(t, strings.HasSuffix(page.source.revoked[0], " 02ab"), true)
		connect.AssertEqual(t, snapshot.Revocation == nil, true)
		connect.AssertEqual(t, snapshot.OutcomeId, SidecarRevokeOutcomeDone)
		connect.AssertEqual(t, snapshot.OutcomeName, "Old phone")
	})
}

// Once a device is gone, what it could still sign in to is listed, also where the
// core learns of it after the removal.
func TestSidecarOtherDevicesListsWhatToReplace(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		snapshot := page.app.read()
		connect.AssertEqual(t, snapshot.ReplacesRead.State, SidecarReadEmpty)
		var changed func()
		page.source.set(func() {
			page.source.lost = []*SidecarConnectionReplace{{Key: "mail", KindId: SidecarReplaceConnection, Label: "Mail"}}
			changed = page.source.changed
		})
		sidecarOtherDevicesHears(changed).SidecarEventReceived(&SidecarEvent{Kind: "agent_exited"})
		connect.AssertEqual(t, page.settled().Replaces.Len(), 0)
		for _, kind := range []string{"connection_replace", "calendar_link_replace"} {
			if !slices.Contains(sidecarReplaceEventKinds, kind) {
				t.Errorf("%s is not heard", kind)
			}
		}
		sidecarOtherDevicesHears(changed).SidecarEventReceived(&SidecarEvent{Kind: "connection_replace"})
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.ReplacesRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Replaces.Get(0).Label, "Mail")
	})
}

func TestSidecarOtherDevicesOutcomes(t *testing.T) {
	for _, test := range []struct {
		name      string
		result    *SidecarResult
		outcomeId string
		stepId    string
		refusalId string
	}{
		{"other admins must sign", &SidecarResult{Ok: true, Value: "authority_pending:ab"}, SidecarRevokeOutcomeCosign, "", ""},
		{"still being sent", &SidecarResult{Ok: true}, SidecarRevokeOutcomeSending, "", ""},
		{"no answer", nil, SidecarRevokeOutcomeUnknown, "", ""},
		{"the connection went", &SidecarResult{Code: SidecarCodeUnavailable}, SidecarRevokeOutcomeUnknown, "", ""},
		{"the person did not confirm", &SidecarResult{Code: SidecarCodeRevokeCancelled}, "", SidecarRevokeStepPlan, SidecarCodeRevokeCancelled},
		{"the plan is old", &SidecarResult{Code: SidecarCodeRevokeStale, Message: "why"}, "", SidecarRevokeStepRefused, SidecarCodeRevokeStale},
	} {
		t.Run(test.name, func(t *testing.T) {
			testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
				page.source.result = test.result
				page.Revoke(page.planned(SidecarRevokeLost, 0).Version)
				snapshot := page.settled()
				connect.AssertEqual(t, snapshot.OutcomeId, test.outcomeId)
				connect.AssertEqual(t, len(page.source.revoked), 1)
				if test.stepId == "" {
					connect.AssertEqual(t, snapshot.Revocation == nil, true)
					return
				}
				connect.AssertEqual(t, snapshot.Revocation.StepId, test.stepId)
				connect.AssertEqual(t, snapshot.Revocation.RefusalId, test.refusalId)
				if test.stepId == SidecarRevokeStepRefused {
					// a plan that was refused is not signed: another is made
					page.Revoke(snapshot.Revocation.Version)
					page.PreviewAgain()
					connect.AssertEqual(t, page.settled().Revocation.StepId, SidecarRevokeStepPlan)
				} else {
					page.Revoke(snapshot.Revocation.Version)
					page.settled()
					connect.AssertEqual(t, len(page.source.revoked), 2)
				}
			})
		})
	}
}

// Lost or stolen asks when it was last held, and can start earlier than
// the plan proposes.
func TestSidecarOtherDevicesCompromise(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		connect.AssertEqual(t, page.planned(SidecarRevokeCompromise, 1000).SinceN, int64(7))
		page.Back()
		reason := page.settled().Revocation
		connect.AssertEqual(t, reason.StepId, SidecarRevokeStepReason)
		connect.AssertEqual(t, reason.HeldAtMillis, int64(1000))
		connect.AssertEqual(t, reason.CanPreview, true)
		page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
			plan := testRevokePlan(device, ask)
			plan.SinceN = ask.sinceN
			return plan
		}
		page.Preview(3)
		connect.AssertEqual(t, page.settled().Revocation.SinceN, int64(3))
		page.Back()
		page.Back()
		connect.AssertEqual(t, page.settled().Revocation == nil, true)
	})
}

// A plan after which files no longer open says how many and from when on it
// keeps them, and is signed only with its own loss id.
func TestSidecarOtherDevicesPlanThatLosesFiles(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() {
			for _, device := range page.source.list {
				if !device.This {
					device.KeepsFilesFromMillis = 5000
				}
			}
		})
		page.Refresh()
		page.settled()
		page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
			plan := testRevokePlan(device, ask)
			if ask.heldAtMillis < 6000 {
				plan.LostProjectCount, plan.LostVaultCount, plan.LostOtherCount = 3, 1, 2
				plan.LossId, plan.KeepsFromN, plan.KeepsFromMillis = "ab12", plan.SinceN+1, 6000
			}
			return plan
		}
		planned := page.planned(SidecarRevokeCompromise, 1000)
		connect.AssertEqual(t, []int64{planned.LostProjectCount, planned.LostVaultCount, planned.LostOtherCount, planned.KeepsFromMillis}, []int64{3, 1, 2, 6000})
		connect.AssertEqual(t, planned.LossId, "ab12")
		connect.AssertEqual(t, planned.LossHintId, SidecarRevokeLossHintLater)
		connect.AssertEqual(t, planned.CanRevoke, true)

		// an app that knows nothing of it: the core refuses, and the page says why
		page.source.set(func() {
			page.source.result = &SidecarResult{Code: SidecarCodeRevokeLosesFiles, Message: SidecarCodeRevokeLosesFiles}
		})
		page.Revoke(planned.Version)
		refused := page.settled().Revocation
		connect.AssertEqual(t, refused.StepId, SidecarRevokeStepRefused)
		connect.AssertEqual(t, refused.RefusalId, SidecarCodeRevokeLosesFiles)
		connect.AssertEqual(t, refused.LossId, "")
		connect.AssertEqual(t, strings.Contains(page.source.revoked[0], "loses"), false)

		page.Back()
		connect.AssertEqual(t, page.settled().Revocation.KeepsFromMillis, int64(6000))
		page.PreviewAgain()
		planned = page.settled().Revocation
		page.source.set(func() { page.source.result = &SidecarResult{Ok: true, Value: "9"} })
		page.RevokeLosing(planned.Version, planned.LossId)
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarRevokeOutcomeDone)
		connect.AssertEqual(t, strings.HasSuffix(page.source.revoked[1], "loses ab12"), true)

		// a later time keeps them, and the question says from when
		planned = page.planned(SidecarRevokeCompromise, 6000)
		connect.AssertEqual(t, planned.LossId, "")
		connect.AssertEqual(t, planned.LossHintId, SidecarRevokeLossHintNone)
		page.Back()
		page.Back()
		page.Choose(page.key)
		connect.AssertEqual(t, page.settled().Revocation.KeepsFromMillis, int64(5000))
	})
}

// An alarm's answer opens at its plan with nothing asked: it names no later
// time, says whose files these are, and back from it are the devices. The plan is
// of the alarm's own device, whichever one the page names, and it stands though
// the devices, which are read apart from it, don't have that one: whether it is
// the person's own is for the core to say, which refuses any other.
func TestSidecarOtherDevicesAnswersAnAlarm(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		alarmId := NewId()
		page.source.set(func() {
			page.source.list[1].KeepsFilesFromMillis = 6000
			alarmed := page.source.list[1]
			page.source.plan = func(_ *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
				if ask.alarmId == nil || ask.alarmId.String() != alarmId.String() {
					return &SidecarRevokePlan{Code: SidecarCodeInvalidArgument}
				}
				plan := testRevokePlan(alarmed, ask, testRevokeKey(1))
				plan.LostVaultCount, plan.LossId, plan.KeepsFromN, plan.KeepsFromMillis = 1, "ab12", plan.SinceN+1, 6000
				return plan
			}
		})
		page.ChooseAlarm("no id", page.key)
		connect.AssertEqual(t, page.settled().Revocation == nil, true)
		page.ChooseAlarm(alarmId.String(), page.key)
		planned := page.settled().Revocation
		connect.AssertEqual(t, planned.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, planned.DeviceName, "Old phone")
		connect.AssertEqual(t, planned.LossHintId, SidecarRevokeLossHintForeign)
		connect.AssertEqual(t, planned.KeepsFromMillis, int64(0))
		page.Back()
		connect.AssertEqual(t, page.settled().Revocation == nil, true)

		page.ChooseAlarm(alarmId.String(), page.key)
		planned = page.settled().Revocation
		page.RevokeLosing(planned.Version, planned.LossId)
		connect.AssertEqual(t, page.settled().OutcomeId, SidecarRevokeOutcomeDone)
		connect.AssertEqual(t, len(page.source.revoked), 1)
		connect.AssertEqual(t, strings.HasSuffix(page.source.revoked[0], "loses ab12"), true)

		// another device than the alarm's
		page.ChooseAlarm(alarmId.String(), NewId().String())
		refused := page.settled().Revocation
		connect.AssertEqual(t, refused.StepId, SidecarRevokeStepRefused)
		connect.AssertEqual(t, refused.RefusalId, SidecarCodeRevokeStale)
		page.Back()

		page.source.set(func() { page.source.list = slices.Delete(slices.Clone(page.source.list), 1, 2) })
		page.ChooseAlarm(alarmId.String(), page.key)
		gone := page.settled().Revocation
		connect.AssertEqual(t, gone.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, gone.DeviceName, "Old phone")
		connect.AssertEqual(t, gone.LossHintId, SidecarRevokeLossHintForeign)
		page.Back()

		page.source.set(func() {
			page.source.plan = func(*SidecarDevice, sidecarRevokeAsk) *SidecarRevokePlan {
				return &SidecarRevokePlan{Code: SidecarCodeRevokeNotOwn}
			}
		})
		page.ChooseAlarm(alarmId.String(), page.key)
		notOwn := page.settled().Revocation
		connect.AssertEqual(t, notOwn.StepId, SidecarRevokeStepRefused)
		connect.AssertEqual(t, notOwn.RefusalId, SidecarCodeRevokeNotOwn)
		connect.AssertEqual(t, len(page.source.revoked), 1)
	})
}

// Whether to keep the notes and settings is asked of an ordinary removal alone,
// and what is lost is named for a lost or stolen device alone: never both.
func TestSidecarOtherDevicesNeverAsksToKeepWhatItLoses(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() {
			page.source.left = newSidecarRevokeKeep(30, 40)
			page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
				plan := testRevokePlan(device, ask)
				plan.LostProjectCount, plan.LossId, plan.KeepsFromN = 1, "ab12", plan.SinceN+1
				return plan
			}
		})
		stolen := page.planned(SidecarRevokeCompromise, 1000)
		connect.AssertEqual(t, stolen.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, stolen.LossId, "ab12")
		connect.AssertEqual(t, stolen.AsksKeep, false)
		connect.AssertEqual(t, page.source.leftReads, 0)
		page.SetKeep(SidecarRevokeKeepAll)
		page.RevokeLosing(page.settled().Revocation.Version, "ab12")
		page.settled()
		connect.AssertEqual(t, strings.Contains(page.source.revoked[0], "keep"), false)

		// a plan of an ordinary removal that names a loss is not one of the core's
		connect.AssertEqual(t, page.planned(SidecarRevokeLost, 0).StepId, SidecarRevokeStepRefused)
		page.Back()
		page.Back()
		page.source.set(func() {
			page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
				return testRevokePlan(device, ask)
			}
		})
		ordinary := page.planned(SidecarRevokeLost, 0)
		connect.AssertEqual(t, ordinary.AsksKeep, true)
		connect.AssertEqual(t, ordinary.LossId, "")
	})
}

// A plan that is not the one asked for never enters the review.
func TestSidecarRevokePlanFits(t *testing.T) {
	this := NewId()
	device := &SidecarDevice{SidecarId: NewId(), Name: "Old phone"}
	lost := sidecarRevokeAsk{reason: SidecarRevokeLost}
	compromise := sidecarRevokeAsk{reason: SidecarRevokeCompromise, heldAtMillis: 1000}
	stands := &SidecarRevokeItem{Effect: "stands", Kind: "revocation", Id: device.SidecarId.Bytes()}
	void := &SidecarRevokeItem{Effect: "void", Kind: "grant", Id: []byte{9}}
	fits := func(plan *SidecarRevokePlan, ask sidecarRevokeAsk) bool {
		return sidecarRevokePlanFits(plan, device, this.String(), ask)
	}
	connect.AssertEqual(t, fits(testRevokePlan(device, lost, testRevokeKey(1), stands), lost), true)
	connect.AssertEqual(t, fits(testRevokePlan(device, compromise, testRevokeKey(1), void), compromise), true)
	// cloud access that is still open, and an inbox's keys that may go with the device, are said of a lost one too
	for _, item := range []*SidecarRevokeItem{
		{Effect: "stands", Kind: "cloud_access", Id: device.SidecarId.Bytes(), Name: "Cloud access open"},
		{Effect: "stands", Kind: "cloud_sign_in", Id: device.SidecarId.Bytes()},
		{Effect: "lose", Kind: "inbox", Id: []byte{4}, Name: "group nobody"},
		{Effect: "lose", Kind: "moved", Id: []byte{5}, Name: "unread"},
	} {
		connect.AssertEqual(t, fits(testRevokePlan(device, lost, item), lost), true)
		connect.AssertEqual(t, fits(testRevokePlan(device, compromise, item), compromise), true)
	}
	for name, test := range map[string]struct {
		ask  sidecarRevokeAsk
		plan func(plan *SidecarRevokePlan)
	}{
		"no plan id":        {lost, func(plan *SidecarRevokePlan) { plan.PlanId = nil }},
		"another device":    {lost, func(plan *SidecarRevokePlan) { plan.SidecarId = NewId() }},
		"another name":      {lost, func(plan *SidecarRevokePlan) { plan.Name = "Laptop" }},
		"another reason":    {lost, func(plan *SidecarRevokePlan) { plan.Reason = SidecarRevokeCompromise }},
		"no signature":      {lost, func(plan *SidecarRevokePlan) { plan.Signatures = 0 }},
		"lost ends more":    {lost, func(plan *SidecarRevokePlan) { plan.Items.Add(void) }},
		"lost with a start": {lost, func(plan *SidecarRevokePlan) { plan.SinceN = 4 }},
		"no start":          {compromise, func(plan *SidecarRevokePlan) { plan.SinceN = 0 }},
		"a loss of nothing": {compromise, func(plan *SidecarRevokePlan) { plan.LossId, plan.KeepsFromN = "ab", 9 }},
		"a loss without its id": {compromise, func(plan *SidecarRevokePlan) {
			plan.LostVaultCount, plan.KeepsFromN = 1, 9
		}},
		"an effect no one knows": {compromise, func(plan *SidecarRevokePlan) {
			plan.Items.Add(&SidecarRevokeItem{Effect: "erase", Kind: "grant", Id: []byte{1}})
		}},
		"a line of nothing": {compromise, func(plan *SidecarRevokePlan) { plan.Items.Add(&SidecarRevokeItem{Effect: "void", Kind: "grant"}) }},
		"a key twice":       {compromise, func(plan *SidecarRevokePlan) { plan.Items.addAll(testRevokeKey(3), testRevokeKey(3)) }},
		"it holds this one back": {compromise, func(plan *SidecarRevokePlan) {
			plan.Items.Add(&SidecarRevokeItem{Effect: "park", Kind: "device", Id: this.Bytes()})
		}},
		"it keeps a key it voids": {compromise, func(plan *SidecarRevokePlan) {
			plan.Items.addAll(testRevokeKey(3), &SidecarRevokeItem{Effect: "void", Kind: "key", Id: testRevokeKey(3).Id})
		}},
	} {
		plan := testRevokePlan(device, test.ask)
		test.plan(plan)
		if fits(plan, test.ask) {
			t.Errorf("%s: it was shown", name)
		}
	}
	moved := compromise
	moved.sinceN = 3
	plan := testRevokePlan(device, moved)
	connect.AssertEqual(t, fits(plan, moved), false)
}

// Without a key on this device the plan is read, and cannot be signed. A plan
// that takes no presence offers no key.
func TestSidecarOtherDevicesPresence(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.presence = false
		plan := page.planned(SidecarRevokeLost, 0)
		connect.AssertEqual(t, plan.NoPresence, true)
		connect.AssertEqual(t, plan.CanRevoke, false)
		page.Revoke(plan.Version)
		page.settled()
		connect.AssertEqual(t, len(page.source.revoked), 0)

		page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
			plan := testRevokePlan(device, ask, testRevokeKey(1))
			plan.Presence = false
			return plan
		}
		plan = page.planned(SidecarRevokeLost, 0)
		connect.AssertEqual(t, plan.CanRevoke, true)
		connect.AssertEqual(t, plan.KeyOnCount, int64(0))
		page.SetKeyOn("0", true)
		connect.AssertEqual(t, page.settled().Revocation.KeyOnCount, int64(0))
	})
}

// The page says with the plan what the removal does to the device's app, as the
// plan says it, and nothing before the person answered; and afterwards that it is
// still signed in, where our servers refused.
func TestSidecarOtherDevicesSaysThatTheAppIsSignedOut(t *testing.T) {
	for _, one := range []struct {
		hintId        string
		stillSignedIn bool
	}{{SidecarSignOutHintEnds, false}, {SidecarSignOutHintUnless, true}, {SidecarSignOutHintNone, false}} {
		testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
			page.source.set(func() {
				page.source.stillSignedIn = one.stillSignedIn
				plan := page.source.plan
				page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
					planned := plan(device, ask)
					planned.SignOutHintId = one.hintId
					return planned
				}
			})
			page.Refresh()
			page.settled()
			page.Choose(page.key)
			asked := page.settled().Revocation
			connect.AssertEqual(t, asked.StepId, SidecarRevokeStepReason)
			connect.AssertEqual(t, asked.SignOutHintId, SidecarSignOutHintNone)
			for _, reasonId := range []string{SidecarRevokeLost, SidecarRevokeCompromise} {
				page.ask(reasonId, 5000, 0)
				planned := page.settled().Revocation
				connect.AssertEqual(t, planned.StepId, SidecarRevokeStepPlan)
				connect.AssertEqual(t, planned.SignOutHintId, one.hintId)
				if reasonId == SidecarRevokeLost {
					page.Back()
					page.settled()
				}
			}
			page.Revoke(page.settled().Revocation.Version)
			snapshot := page.settled()
			connect.AssertEqual(t, snapshot.OutcomeId, SidecarRevokeOutcomeDone)
			connect.AssertEqual(t, snapshot.OutcomeStillSignedIn, one.stillSignedIn)
			page.DismissOutcome()
			connect.AssertEqual(t, page.settled().OutcomeStillSignedIn, false)
		})
	}
}

// What the device wrote last is asked for with nothing chosen, and the removal
// waits for the answer: kept only where the person said so.
func TestSidecarOtherDevicesAsksWhatToKeep(t *testing.T) {
	for _, test := range []struct {
		name   string
		keepId string
		end    string
		kept   *sidecarRevokeKept
		keptId string
		again  []string
	}{
		{"kept", SidecarRevokeKeepAll, " keep", &sidecarRevokeKept{hasNotes: true, hasSettings: true, setAgain: []string{SidecarSettingModelsTiers}}, SidecarRevokeKeptAll, []string{SidecarSettingModelsTiers}},
		{"still being saved", SidecarRevokeKeepAll, " keep", &sidecarRevokeKept{hasNotes: true, isSaving: true}, SidecarRevokeKeptSaving, nil},
		{"another removal was first", SidecarRevokeKeepAll, " keep", &sidecarRevokeKept{}, SidecarRevokeKeptNot, nil},
		{"left", SidecarRevokeKeepLeave, "", &sidecarRevokeKept{hasNotes: true, hasSettings: true}, SidecarRevokeKeptNone, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
				page.source.set(func() {
					page.source.left = &sidecarRevokeKeep{notesAtMillis: 30, settingsAtMillis: 40}
					page.source.kept = test.kept
				})
				plan := page.planned(SidecarRevokeLost, 0)
				connect.AssertEqual(t, plan.AsksKeep, true)
				connect.AssertEqual(t, plan.KeepId, SidecarRevokeKeepNone)
				connect.AssertEqual(t, plan.NotesAtMillis, int64(30))
				connect.AssertEqual(t, plan.SettingsAtMillis, int64(40))
				connect.AssertEqual(t, plan.KeepAtMillis, int64(40))
				connect.AssertEqual(t, plan.CanRevoke, false)
				page.Revoke(plan.Version)
				page.SetKeep("yes")
				plan = page.settled().Revocation
				connect.AssertEqual(t, plan.KeepId, SidecarRevokeKeepNone)
				connect.AssertEqual(t, len(page.source.revoked), 0)

				page.SetKeep(test.keepId)
				answered := page.settled().Revocation
				connect.AssertEqual(t, answered.KeepId, test.keepId)
				connect.AssertEqual(t, answered.CanRevoke, true)
				// the plan as it was before the answer removes nothing
				page.Revoke(plan.Version)
				page.settled()
				connect.AssertEqual(t, len(page.source.revoked), 0)

				page.Revoke(answered.Version)
				snapshot := page.settled()
				connect.AssertEqual(t, len(page.source.revoked), 1)
				connect.AssertEqual(t, strings.HasSuffix(page.source.revoked[0], " keep"), test.end != "")
				connect.AssertEqual(t, snapshot.OutcomeId, SidecarRevokeOutcomeDone)
				connect.AssertEqual(t, snapshot.OutcomeKeptId, test.keptId)
				connect.AssertEqual(t, snapshot.OutcomeSetAgain.Len(), len(test.again))
				for i, name := range test.again {
					connect.AssertEqual(t, snapshot.OutcomeSetAgain.Get(i), name)
				}
				page.DismissOutcome()
				connect.AssertEqual(t, page.settled().OutcomeKeptId, SidecarRevokeKeptNone)
			})
		})
	}
}

// Nothing of a device that is lost or stolen is kept: nobody is asked, and it
// isn't read. A browser, which can't keep it, says where that can be done.
func TestSidecarOtherDevicesKeepsNothingOfAStolenOne(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() { page.source.left = &sidecarRevokeKeep{notesAtMillis: 30} })
		plan := page.planned(SidecarRevokeCompromise, 1_000)
		connect.AssertEqual(t, plan.StepId, SidecarRevokeStepPlan)
		connect.AssertEqual(t, plan.AsksKeep, false)
		connect.AssertEqual(t, plan.KeepElsewhere, false)
		connect.AssertEqual(t, plan.CanRevoke, true)
		connect.AssertEqual(t, page.source.leftReads, 0)
		page.SetKeep(SidecarRevokeKeepAll)
		connect.AssertEqual(t, page.settled().Revocation.KeepId, SidecarRevokeKeepNone)
		page.Revoke(plan.Version)
		page.settled()
		connect.AssertEqual(t, len(page.source.revoked), 1)
		connect.AssertEqual(t, strings.HasSuffix(page.source.revoked[0], " keep"), false)
	})
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() { page.source.elsewhere = true })
		plan := page.planned(SidecarRevokeLost, 0)
		connect.AssertEqual(t, plan.AsksKeep, false)
		connect.AssertEqual(t, plan.KeepElsewhere, true)
		connect.AssertEqual(t, plan.CanRevoke, true)
		connect.AssertEqual(t, page.source.leftReads, 0)
	})
}

// Where what the device wrote can't be read it can't be kept, and the person says
// that it is left, or reads again.
func TestSidecarOtherDevicesKeepUnread(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() { page.source.leftErr = errors.New("no answer") })
		plan := page.planned(SidecarRevokeLost, 0)
		connect.AssertEqual(t, plan.AsksKeep, true)
		connect.AssertEqual(t, plan.KeepUnread, true)
		connect.AssertEqual(t, plan.CanRevoke, false)
		page.SetKeep(SidecarRevokeKeepAll)
		connect.AssertEqual(t, page.settled().Revocation.KeepId, SidecarRevokeKeepNone)
		page.SetKeep(SidecarRevokeKeepLeave)
		connect.AssertEqual(t, page.settled().Revocation.CanRevoke, true)
	})
}

// The devices are read again while something is being saved, and no more after.
func TestSidecarOtherDevicesFollowsASave(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		mark := func(isSaving bool, notKept bool) {
			page.source.set(func() {
				list := []*SidecarDevice{}
				for _, device := range page.source.list {
					next := *device
					if !next.This {
						next.State, next.KeepSaving, next.NotKept = SidecarDeviceRevoked, isSaving, notKept
					}
					list = append(list, &next)
				}
				page.source.list = list
			})
		}
		reads := func() (count int) {
			page.source.set(func() { count = page.source.reads })
			return
		}
		mark(true, false)
		page.Refresh()
		page.settled()
		connect.AssertEqual(t, page.devices.rows[0].KeepSaving, true)
		before := reads()
		time.Sleep(3 * sidecarRevokeSavingWait)
		connect.AssertEqual(t, before < reads(), true)
		mark(false, true)
		time.Sleep(2 * sidecarRevokeSavingWait)
		page.settled()
		connect.AssertEqual(t, page.devices.rows[0].KeepSaving, false)
		connect.AssertEqual(t, page.devices.rows[0].NotKept, true)
		before = reads()
		time.Sleep(3 * sidecarRevokeSavingWait)
		connect.AssertEqual(t, reads(), before)
	})
}

// A plan asked for as the page went, or by a person who left, is not shown.
func TestSidecarOtherDevicesLateAnswers(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.Choose(page.key)
		page.ask(SidecarRevokeLost, 0, 0)
		synctest.Wait()
		page.Stop()
		page.Start()
		connect.AssertEqual(t, page.settled().Revocation == nil, true)

		page.Choose(page.key)
		page.ask(SidecarRevokeLost, 0, 0)
		page.Back()
		connect.AssertEqual(t, page.settled().Revocation.StepId, SidecarRevokeStepReason)

		version := page.planned(SidecarRevokeLost, 0).Version
		page.member.left.Store(true)
		page.Revoke(version)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Revocation == nil, true)
		connect.AssertEqual(t, len(page.source.revoked), 0)
	})
}

func TestSidecarOtherDevicesAFailedReadIsNotEmpty(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		page.source.set(func() { page.source.err = errors.New("no answer") })
		page.Refresh()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, len(page.devices.rows), 1)
	})
}

// A plan of 5,000 lines is given a window at a time, and a key's switch as one
// row.
func TestSidecarOtherDevicesViewPerf(t *testing.T) {
	testOtherDevicesShown(t, func(t *testing.T, page *testOtherDevices) {
		const lineCount = 5000
		page.source.plan = func(device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan {
			plan := testRevokePlan(device, ask, testRevokeKey(1))
			for i := range lineCount {
				plan.Items.Add(&SidecarRevokeItem{Effect: SidecarRevokeEffectVoid, Kind: "grant", Id: []byte{byte(i >> 8), byte(i)}})
			}
			return plan
		}
		plan := page.planned(SidecarRevokeCompromise, 1000)
		pageRowCount := defaultSidecarListSettings().PageRowCount
		connect.AssertEqual(t, plan.VoidCount, int64(lineCount))
		connect.AssertEqual(t, len(page.plan.rows), pageRowCount)
		page.LoadMorePlan()
		page.settled()
		connect.AssertEqual(t, len(page.plan.rows), 2*pageRowCount)
		connect.AssertEqual(t, page.plan.rows[pageRowCount].Key, fmt.Sprint(pageRowCount))

		rowCount := page.plan.addedRowCount
		for i := range 40 {
			page.SetKeyOn(fmt.Sprint(lineCount), i%2 != 0)
			page.settled()
		}
		if added := page.plan.addedRowCount - rowCount; 40 < added {
			t.Errorf("40 switches gave %d rows", added)
		}
	})
}
