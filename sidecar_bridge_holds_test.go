//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_holds_test.go -- what Bridge shows of what is on each device, New
// enclave in one tap (DESIGN-THIRD-PASS.md's BR-ENC-1), and Stop, over a source that a
// test sets.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The parts of testBridgeSource beside its lists. Safe for concurrent use.
type testBridgeHolds struct {
	holdsLock sync.Mutex
	parts     sidecarBridgeHoldings
	// by the part's name
	partErrs  map[string]error
	partReads map[string]int
	heardId   int
	heard     map[string]map[int]func()

	makes      bool
	offer      sidecarBridgeOffer
	offerErr   error
	offerReads int
	// the origins of the offers that were tapped
	taps []string
	// what comes of a tap, which has filed its request where files says so
	files   bool
	tapEnds func(ctx context.Context) (*sidecarBridgeMade, error)
	waits   func(ctx context.Context) (*sidecarBridgeMade, error)
	tiers   func(ctx context.Context) (bool, error)

	takenBack []string
	stops     []string
	stopErr   error
	deletes   []string
	// what the person's answer to a deletion comes to
	deleteEnds func(ctx context.Context) (bool, error)

	testBridgeKeys
	testBridgeInternet
}

func newTestBridgeHolds() *testBridgeHolds {
	return &testBridgeHolds{partErrs: map[string]error{}, partReads: map[string]int{}, heard: map[string]map[int]func(){}}
}

// Changes what is on the devices, and tells of the part, "" for none.
func (self *testBridgeHolds) hold(part string, change func(holds *testBridgeHolds)) {
	told := func() []func() {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		change(self)
		told := []func(){}
		for _, changed := range self.heard[part] {
			told = append(told, changed)
		}
		return told
	}()
	for _, changed := range told {
		changed()
	}
}

func testBridgePart[T any](self *testBridgeHolds, part string, of func(parts *sidecarBridgeHoldings) []T) ([]T, error) {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	self.partReads[part] += 1
	return slices.Clone(of(&self.parts)), self.partErrs[part]
}

func (self *testBridgeHolds) harnesses(ctx context.Context) ([]sidecarBridgeHarness, error) {
	return testBridgePart(self, "harnesses", func(parts *sidecarBridgeHoldings) []sidecarBridgeHarness { return parts.harnesses })
}

func (self *testBridgeHolds) attached(ctx context.Context) ([]sidecarBridgeHarness, error) {
	return testBridgePart(self, "attached", func(parts *sidecarBridgeHoldings) []sidecarBridgeHarness { return parts.attached })
}

func (self *testBridgeHolds) goApps(ctx context.Context) ([]sidecarBridgeGoApp, error) {
	return testBridgePart(self, "go_apps", func(parts *sidecarBridgeHoldings) []sidecarBridgeGoApp { return parts.goApps })
}

func (self *testBridgeHolds) cards(ctx context.Context) ([]sidecarBridgeCard, error) {
	return testBridgePart(self, "cards", func(parts *sidecarBridgeHoldings) []sidecarBridgeCard { return parts.cards })
}

func (self *testBridgeHolds) hearPart(part string, changed func()) Sub {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	self.heardId += 1
	id := self.heardId
	if self.heard[part] == nil {
		self.heard[part] = map[int]func(){}
	}
	self.heard[part][id] = changed
	return newSub(func() {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		delete(self.heard[part], id)
	})
}

func (self *testBridgeHolds) watchHarnesses(changed func()) Sub {
	return self.hearPart("harnesses", changed)
}

func (self *testBridgeHolds) watchAttached(changed func()) Sub {
	return self.hearPart("attached", changed)
}

func (self *testBridgeHolds) watchGoApps(changed func()) Sub {
	return self.hearPart("go_apps", changed)
}

func (self *testBridgeHolds) makesEnclaves(ctx context.Context) (bool, error) {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	return self.makes, nil
}

func (self *testBridgeHolds) enclaveOffer(ctx context.Context) (*sidecarBridgeOffer, error) {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	self.offerReads += 1
	offer := self.offer
	return &offer, self.offerErr
}

func (self *testBridgeHolds) makeEnclave(ctx context.Context, offer *sidecarBridgeOffer, filed func(enclaveId string)) (*sidecarBridgeMade, error) {
	id, files, ends := func() (string, bool, func(ctx context.Context) (*sidecarBridgeMade, error)) {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		self.taps = append(self.taps, offer.origin)
		id := fmt.Sprintf("made-%d", len(self.taps))
		if self.files {
			self.parts.cards = append(slices.Clone(self.parts.cards), sidecarBridgeCard{
				id: id, incarnation: 1, name: offer.name, stateId: SidecarBridgeEnclaveStarting, machine: offer.machine,
				providerId: offer.providerId, tierId: offer.tierId, hourNanoUsd: offer.hourNanoUsd,
			})
		}
		return id, self.files, self.tapEnds
	}()
	if files {
		filed(id)
	}
	made, err := ends(ctx)
	if made != nil && files {
		made.enclaveId = id
	}
	return made, err
}

func (self *testBridgeHolds) waitEnclave(ctx context.Context, enclaveId string) (*sidecarBridgeMade, error) {
	waits := func() func(ctx context.Context) (*sidecarBridgeMade, error) {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		return self.waits
	}()
	return waits(ctx)
}

func (self *testBridgeHolds) takeBackEnclave(ctx context.Context, enclaveId string) error {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	self.takenBack = append(self.takenBack, enclaveId)
	return nil
}

func (self *testBridgeHolds) waitModelTiers(ctx context.Context) (bool, error) {
	tiers := func() func(ctx context.Context) (bool, error) {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		return self.tiers
	}()
	return tiers(ctx)
}

func (self *testBridgeHolds) stopEnclave(ctx context.Context, enclaveId string, incarnation int64) error {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	self.stops = append(self.stops, fmt.Sprintf("%s/%d", enclaveId, incarnation))
	return self.stopErr
}

func (self *testBridgeHolds) deleteEnclave(ctx context.Context, enclaveId string, incarnation int64) (bool, error) {
	ends := func() func(ctx context.Context) (bool, error) {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		self.deletes = append(self.deletes, fmt.Sprintf("%s/%d", enclaveId, incarnation))
		return self.deleteEnds
	}()
	return ends(ctx)
}

// How many taps reached the core, how many were taken back, and how many reads the
// part had.
func (self *testBridgeHolds) counts(part string) (taps int, takenBack int, reads int) {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	return len(self.taps), len(self.takenBack), self.partReads[part]
}

// What comes of a tap once end has it.
func testBridgeEnds(end chan *sidecarBridgeMade) func(ctx context.Context) (*sidecarBridgeMade, error) {
	return func(ctx context.Context) (*sidecarBridgeMade, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case made := <-end:
			if made == nil {
				return nil, errors.New("the launch failed")
			}
			return made, nil
		}
	}
}

// What a row says beside its device's name: what is on it, the rest as a number, and
// its Go apps.
func testBridgeRowText(row *SidecarBridgeDeviceRow) string {
	texts := []string{}
	for _, hold := range row.Holds.getAll() {
		texts = append(texts, hold.KindId+"="+hold.Text)
	}
	return fmt.Sprintf("%s+%d|%s+%d|%s", strings.Join(texts, ","), row.HoldsMoreCount, strings.Join(row.GoApps.getAll(), ","), row.GoAppsMoreCount, row.EnclaveStateId)
}

func (self *testBridgeView) deviceTexts() []string {
	texts := []string{}
	for _, row := range self.devices.rows {
		texts = append(texts, row.Key+" "+testBridgeRowText(row))
	}
	return texts
}

func testBridgeTls(name string) string {
	return testBridgeEntry("tls", 443, `,"badge":"reachable","name":"`+name+`"`)
}

func testBridgeOther(id string, whose string, entries ...string) string {
	return fmt.Sprintf(`{"sidecar":%q,"name":%q,"whose":%q,"online":true,"entries":[%s]}`, id, id, whose, strings.Join(entries, ","))
}

func testBridgeCards(cards ...sidecarBridgeCard) func(holds *testBridgeHolds) {
	return func(holds *testBridgeHolds) { holds.parts.cards = cards }
}

// A row names what is on the device, the most used first, and counts the rest. A Go
// app that runs is a line of its own.
func TestSidecarBridgeRowsNameWhatIsOnTheDevices(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn(""), testBridgeOther("home", "own", testBridgeTls("home.example"), testBridgeTls("home.example"))))
		source.parts = sidecarBridgeHoldings{
			harnesses: []sidecarBridgeHarness{
				{deviceKey: testBridgeDeviceId, key: "own", statusId: SidecarHarnessReady, agentCount: 2},
				// it has no agent, so its row says nothing of it
				{deviceKey: "home", key: "own", statusId: SidecarHarnessReady},
			},
			attached: []sidecarBridgeHarness{
				{deviceKey: testBridgeDeviceId, key: "a", name: "Codex", statusId: SidecarHarnessReady, usedMillis: 5},
				{deviceKey: testBridgeDeviceId, key: "b", name: "Claude Code", statusId: SidecarHarnessReady, usedMillis: 9},
				{deviceKey: testBridgeDeviceId, key: "c", name: "Codex", statusId: SidecarHarnessWorking, usedMillis: 1},
				{deviceKey: "gone", key: "a", name: "Codex", statusId: SidecarHarnessReady},
			},
			goApps: []sidecarBridgeGoApp{{deviceId: testBridgeDeviceId, name: "notes"}, {deviceId: testBridgeDeviceId, name: "photos"}, {deviceId: testBridgeDeviceId, name: "radio"}},
		}
		view := openTestBridgeView(t, ownerCtx, source)
		want := []string{testBridgeDeviceId + " harness=Codex,harness=Claude Code+1|notes,photos+1|", "home name=home.example+0|+0|"}
		if texts := view.deviceTexts(); !slices.Equal(texts, want) {
			t.Fatalf("shown as %q", texts)
		}
		snapshot := view.GetSnapshot()
		if snapshot.NewEnclave != nil || snapshot.Harnesses.Len() != 0 || snapshot.Enclave != nil {
			t.Fatalf("a device that makes no enclave: %+v", snapshot)
		}

		// its page has a row for each harness, the one that works first, and the sessions of one that has several in its row
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		names := []string{}
		for _, harness := range view.GetSnapshot().Harnesses.getAll() {
			sessions := ""
			for _, session := range harness.Sessions.getAll() {
				sessions += " " + session.Key + "/" + session.StatusId
			}
			names = append(names, fmt.Sprintf("%s/%s %d%s", cmp.Or(harness.Name, "own"), harness.StatusId, harness.AgentCount, sessions))
		}
		if !slices.Equal(names, []string{"Codex/working 2 c/working a/ready", "Claude Code/ready 1", "own/ready 2"}) {
			t.Fatalf("on its page %q", names)
		}
		view.app.checkGiven()
	})
}

// A part that can't be read takes nothing away, and a burst of news is a few reads.
func TestSidecarBridgeKeepsWhatItCouldNotReadAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn(""), testBridgeOther("home", "own")))
		source.parts.attached = []sidecarBridgeHarness{
			{deviceKey: testBridgeDeviceId, key: "a", name: "Codex", statusId: SidecarHarnessReady},
			{deviceKey: "home", key: "a", name: "Codex", statusId: SidecarHarnessReady},
		}
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		before := view.GetSnapshot()
		_, _, reads := source.counts("attached")
		for range 200 {
			source.hold("attached", func(holds *testBridgeHolds) { holds.partErrs["attached"] = errors.New("offline") })
		}
		sidecarViewSettle()
		if _, _, now := source.counts("attached"); now == reads || reads+3 < now {
			t.Fatalf("%d reads for a burst of news", now-reads)
		}
		after := view.GetSnapshot()
		if after.Harnesses.Len() != 1 || after.Harnesses.Get(0).Version != before.Harnesses.Get(0).Version || view.devices.rows[1].Holds.Len() != 1 {
			t.Fatalf("a read that failed took it away: %+v", after.Harnesses.getAll())
		}

		// one harness that changed is one row, and the other device's stays as it was
		home := view.devices.rows[1].Version
		source.hold("attached", func(holds *testBridgeHolds) {
			delete(holds.partErrs, "attached")
			holds.parts.attached = []sidecarBridgeHarness{
				{deviceKey: testBridgeDeviceId, key: "a", name: "Codex", statusId: SidecarBridgeHarnessWaiting},
				{deviceKey: "home", key: "a", name: "Codex", statusId: SidecarHarnessReady},
			}
		})
		sidecarViewSettle()
		harness := view.GetSnapshot().Harnesses.Get(0)
		if harness.StatusId != SidecarBridgeHarnessWaiting || harness.Version <= after.Harnesses.Get(0).Version || view.devices.rows[1].Version != home {
			t.Fatalf("a harness that asks: %+v, the other device at %d after %d", harness, view.devices.rows[1].Version, home)
		}
	})
}

// The row of a connected harness is one from its first session to its last. It opens the only one, and shows several.
func TestSidecarBridgeHarnessRowFollowsItsSessions(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		session := func(key string, status string, change func(harness *sidecarBridgeHarness)) sidecarBridgeHarness {
			harness := sidecarBridgeHarness{deviceKey: testBridgeDeviceId, key: key, name: "Codex", text: "project " + key, statusId: status,
				tierId: "not_private", openId: SidecarBridgeOpenAttached, attachedRunId: "run " + key}
			if change != nil {
				change(&harness)
			}
			return harness
		}
		first, second := session("a", SidecarHarnessNotAnswering, nil), session("b", SidecarHarnessReady, nil)
		source.parts.attached = []sidecarBridgeHarness{first}
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		row := func(attached ...sidecarBridgeHarness) *SidecarBridgeHarness {
			t.Helper()
			source.hold("attached", func(holds *testBridgeHolds) { holds.parts.attached = attached })
			sidecarViewSettle()
			rows := view.GetSnapshot().Harnesses.getAll()
			if len(rows) != 1 || rows[0].Name != "Codex" || rows[0].AgentCount != len(attached) {
				t.Fatalf("%d sessions are the rows %+v", len(attached), rows)
			}
			return rows[0]
		}
		one := row(first)
		if one.Text != "project a" || one.OpenId != SidecarBridgeOpenAttached || one.AttachedRunId != "run a" || one.Sessions.Len() != 0 {
			t.Fatalf("one session: %+v", one)
		}
		two := row(first, second)
		if two.Key != one.Key || two.Version <= one.Version || two.Text != "" || two.OpenId != SidecarBridgeOpenSessions || two.AttachedRunId != "" ||
			two.StatusId != SidecarHarnessReady || two.TierId != "not_private" || two.Sessions.Len() != 2 {
			t.Fatalf("two sessions: %+v", two)
		}
		if session := two.Sessions.Get(0); session.OpenId != SidecarBridgeOpenAttached || session.Text == "" || session.AttachedRunId == "" {
			t.Fatalf("a session's own row: %+v", session)
		}
		if again := row(second, first); again.Version != two.Version {
			t.Fatalf("the same sessions in another order are another row: %d after %d", again.Version, two.Version)
		}
		other := row(first, session("b", SidecarHarnessReady, func(harness *sidecarBridgeHarness) { harness.tierId = "" }))
		if other.Version <= two.Version || other.TierId != "" {
			t.Fatalf("sessions of two tiers: %+v", other)
		}
		if left := row(first); left.Key != one.Key || left.Version <= other.Version || left.OpenId != SidecarBridgeOpenAttached {
			t.Fatalf("one of two went: %+v", left)
		}
		view.app.checkGiven()
	})
}

// An enclave has one row from the tap on: before the network lists it, and as the
// device that it became. It comes after the person's own devices.
func TestSidecarBridgeEnclaveKeepsItsRow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		own, member := testBridgeOwn(""), testBridgeOther("colleague", "member")
		source := newTestBridgeSource(testBridgeList(own, member))
		starting := sidecarBridgeCard{id: "e1", incarnation: 1, name: "build-box", stateId: SidecarBridgeEnclaveStarting, tierId: "light", machine: "cpu-1"}
		source.parts.cards = []sidecarBridgeCard{starting}
		view := openTestBridgeView(t, ownerCtx, source)
		if view.shownDevices() == "" || !slices.Equal(view.deviceTexts(), []string{testBridgeDeviceId + " +0|+0|", "enclave:e1 enclave=+0|+0|starting", "colleague +0|+0|"}) {
			t.Fatalf("as it starts %q", view.deviceTexts())
		}
		if row := view.devices.rows[1]; row.Name != "build-box" || row.Address != "" || row.TierId != "light" {
			t.Fatalf("as it starts %+v", row)
		}
		view.OpenDevice("enclave:e1")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Enclave == nil || snapshot.Enclave.CanStop || snapshot.EndpointsDeviceId != "enclave:e1" {
			t.Fatalf("its page %+v", snapshot)
		}

		// the network lists it first as a device of a tag, then its card says that it runs
		source.set(true, func(source *testBridgeSource) {
			source.listJson = testBridgeList(own, member, testBridgeOther("box", "tagged"))
		})
		source.hold("", testBridgeCards(sidecarBridgeCard{
			id: "e1", sidecarId: "box", incarnation: 1, name: "build-box", stateId: SidecarBridgeEnclaveRunning, tierId: "light", machine: "cpu-1", canStop: true,
		}))
		sidecarViewSettle()
		if !slices.Equal(view.deviceTexts(), []string{testBridgeDeviceId + " +0|+0|", "enclave:e1 enclave=+0|+0|running", "colleague +0|+0|"}) {
			t.Fatalf("as it runs %q", view.deviceTexts())
		}
		if snapshot := view.GetSnapshot(); snapshot.Enclave == nil || !snapshot.Enclave.CanStop || snapshot.EndpointsDeviceId != "enclave:e1" || snapshot.DeviceCount != 3 {
			t.Fatalf("its page as it runs %+v", snapshot)
		}
		// its sidecar's id opens the same page
		view.CloseEndpoints()
		view.OpenDevice("box")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.EndpointsDeviceId != "enclave:e1" {
			t.Fatalf("by its id %q", snapshot.EndpointsDeviceId)
		}
		// nothing moves, so nothing is asked again
		_, _, reads := source.counts("cards")
		sidecarViewSettle()
		if _, _, now := source.counts("cards"); now != reads {
			t.Fatalf("%d reads of enclaves that all run", now-reads)
		}
		view.app.checkGiven()
	})
}

// The network can list an enclave's device before it has a name for it. The row then has the name that its person gave it,
// and the network's own once there is one.
func TestSidecarBridgeEnclaveThatTheNetworkHasNoNameFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		own := testBridgeOwn("")
		source := newTestBridgeSource(testBridgeList(own, `{"sidecar":"box","name":"","whose":"tagged","online":true,"entries":[]}`))
		source.parts.cards = []sidecarBridgeCard{{id: "e1", sidecarId: "box", incarnation: 1, name: "build-box", stateId: SidecarBridgeEnclaveRunning}}
		view := openTestBridgeView(t, ownerCtx, source)
		if row := view.devices.rows[1]; row.Key != "enclave:e1" || row.Name != "build-box" {
			t.Fatalf("without a name in the network %+v", row)
		}
		source.set(true, func(source *testBridgeSource) {
			source.listJson = testBridgeList(own, testBridgeOther("box", "tagged"))
		})
		sidecarViewSettle()
		view.shownDevices()
		if row := view.devices.rows[1]; row.Key != "enclave:e1" || row.Name != "box" {
			t.Fatalf("with a name in the network %+v", row)
		}
		view.app.checkGiven()
	})
}

var testBridgeOffer = sidecarBridgeOffer{
	name: "build-box-2", machine: "cpu-1", providerId: "cathedral", tierId: "light", hourNanoUsd: 6_000_000, monthNanoUsd: 4_320_000_000, origin: "as shown",
}

// A page with a device that makes enclaves, and what ends the first tap.
func openTestBridgeEnclaves(t *testing.T, ownerCtx context.Context) (*testBridgeView, chan *sidecarBridgeMade) {
	t.Helper()
	source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
	end := make(chan *sidecarBridgeMade)
	source.makes, source.offer, source.files = true, testBridgeOffer, true
	source.tapEnds, source.waits = testBridgeEnds(end), testBridgeEnds(end)
	return openTestBridgeView(t, ownerCtx, source), end
}

// BR-ENC-1: one tap makes the next one on what stood beside the button. A second tap
// while it is under way makes nothing more.
func TestSidecarBridgeMakesAnEnclaveInOneTap(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, end := openTestBridgeEnclaves(t, ownerCtx)
		shown := view.GetSnapshot().NewEnclave
		if !shown.OneTap || shown.Name != "build-box-2" || shown.Machine != "cpu-1" || shown.SellerName != "Cathedral" || shown.HolderId != "cathedral" ||
			shown.TierId != "light" || shown.HourNanoUsd != 6_000_000 || shown.MonthNanoUsd != 4_320_000_000 || shown.StateId != "" {
			t.Fatalf("beside the button %+v", shown)
		}
		view.MakeEnclave(shown.Version)
		view.MakeEnclave(shown.Version)
		sidecarViewSettle()
		asked := view.GetSnapshot().NewEnclave
		if asked.StateId != SidecarBridgeMakeConfirming || asked.MadeKey != "enclave:made-1" || asked.OpenForm != 0 {
			t.Fatalf("as the person is asked %+v", asked)
		}
		view.MakeEnclave(asked.Version)
		sidecarViewSettle()
		if taps, _, _ := view.source.counts(""); taps != 1 || view.source.taps[0] != "as shown" {
			t.Fatalf("%d taps, %q", taps, view.source.taps)
		}
		if texts := view.deviceTexts(); len(texts) != 2 || !strings.HasSuffix(texts[1], "|starting") {
			t.Fatalf("its row %q", texts)
		}
		end <- &sidecarBridgeMade{step: sidecarBridgeMadeApproved}
		sidecarViewSettle()
		if made := view.GetSnapshot().NewEnclave; made.StateId != "" || made.MadeKey != "enclave:made-1" || made.ErrorId != "" || made.OpenForm != 0 {
			t.Fatalf("once it was approved %+v", made)
		}
	})
}

// BR-ENC-1: a price that moved under the finger, or anything else, makes nothing.
func TestSidecarBridgeMakesNothingOnOtherTerms(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, _ := openTestBridgeEnclaves(t, ownerCtx)
		shown := view.GetSnapshot().NewEnclave
		view.source.hold("", func(holds *testBridgeHolds) { holds.offer.hourNanoUsd += 1 })
		view.Refresh()
		sidecarViewSettle()
		now := view.GetSnapshot().NewEnclave
		if now.Version <= shown.Version || now.HourNanoUsd != 6_000_001 {
			t.Fatalf("another price %+v after %+v", now, shown)
		}
		view.MakeEnclave(shown.Version)
		sidecarViewSettle()
		if taps, _, _ := view.source.counts(""); taps != 0 {
			t.Fatal("a tap on the price that stood there before made one")
		}
		if still := view.GetSnapshot().NewEnclave; still.OpenForm != 0 || still.StateId != "" {
			t.Fatalf("after it %+v", still)
		}
	})
}

// BR-ENC-1: the first one, a higher price, a changed disclosure, a missing machine, a
// low balance, a tier that is off and terms that can't be read open the form, and
// nothing is made. So does the core's own answer to the tap.
func TestSidecarBridgeOpensTheForm(t *testing.T) {
	for _, formId := range []string{
		SidecarBridgeFormFirst, SidecarBridgeFormPrice, SidecarBridgeFormDisclosure, SidecarBridgeFormNoMachine, SidecarBridgeFormBalance, SidecarBridgeFormTier,
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view, end := openTestBridgeEnclaves(t, ownerCtx)
			view.MakeEnclave(view.GetSnapshot().NewEnclave.Version)
			sidecarViewSettle()
			view.source.hold("", func(holds *testBridgeHolds) {
				holds.parts.cards = nil
				holds.offer = sidecarBridgeOffer{formId: formId}
			})
			end <- &sidecarBridgeMade{step: sidecarBridgeMadeForm, formId: formId}
			sidecarViewSettle()
			first := view.GetSnapshot().NewEnclave
			if first.OneTap || first.OpenForm != 1 || first.WhyFormId != formId || first.StateId != "" || first.HourNanoUsd != 0 || len(view.devices.rows) != 1 {
				t.Fatalf("%s: the core's answer %+v", formId, first)
			}
			view.MakeEnclave(first.Version)
			sidecarViewSettle()
			if second := view.GetSnapshot().NewEnclave; second.OpenForm != 2 || second.WhyFormId != formId {
				t.Fatalf("%s: the next tap %+v", formId, second)
			}
			if taps, _, _ := view.source.counts(""); taps != 1 {
				t.Fatalf("%s: %d taps reached the core", formId, taps)
			}
		})
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, _ := openTestBridgeEnclaves(t, ownerCtx)
		view.source.hold("", func(holds *testBridgeHolds) { holds.offerErr = errors.New("offline") })
		view.Refresh()
		sidecarViewSettle()
		unread := view.GetSnapshot().NewEnclave
		view.MakeEnclave(unread.Version)
		sidecarViewSettle()
		if after := view.GetSnapshot().NewEnclave; unread.OneTap || after.OpenForm != 1 || after.WhyFormId != SidecarBridgeFormUnread {
			t.Fatalf("terms that can't be read: %+v, then %+v", unread, after)
		}
	})
}

// The page of the privacy tiers comes first. The tap goes on by itself once it is
// accepted, on the terms that were tapped alone, and Not now ends it.
func TestSidecarBridgeWaitsForTheTiersPage(t *testing.T) {
	for _, test := range []struct {
		name   string
		accept bool
		change func(offer *sidecarBridgeOffer)
		taps   int
		forms  int64
	}{
		{name: "accepted", accept: true, change: func(offer *sidecarBridgeOffer) {}, taps: 1},
		{name: "another price meanwhile", accept: true, change: func(offer *sidecarBridgeOffer) { offer.hourNanoUsd += 1 }},
		{name: "a form meanwhile", accept: true, change: func(offer *sidecarBridgeOffer) { *offer = sidecarBridgeOffer{formId: SidecarBridgeFormBalance} }, forms: 1},
		{name: "not now", change: func(offer *sidecarBridgeOffer) {}},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				view, _ := openTestBridgeEnclaves(t, ownerCtx)
				accepted := make(chan bool)
				view.source.hold("", func(holds *testBridgeHolds) {
					holds.offer.needsTiers, holds.offer.origin = true, "before the page"
					holds.tiers = func(ctx context.Context) (bool, error) {
						select {
						case <-ctx.Done():
							return false, ctx.Err()
						case <-accepted:
							return true, nil
						}
					}
				})
				view.Refresh()
				sidecarViewSettle()
				view.MakeEnclave(view.GetSnapshot().NewEnclave.Version)
				sidecarViewSettle()
				if waits := view.GetSnapshot().NewEnclave; !waits.NeedsTiers || !waits.OneTap || waits.HourNanoUsd != 6_000_000 {
					t.Fatalf("before the page %+v", waits)
				}
				if taps, _, _ := view.source.counts(""); taps != 0 {
					t.Fatal("the core was asked before the page was accepted")
				}
				view.source.hold("", func(holds *testBridgeHolds) {
					holds.offer = testBridgeOffer
					test.change(&holds.offer)
				})
				if test.accept {
					accepted <- true
				} else {
					view.CancelEnclave()
				}
				sidecarViewSettle()
				after := view.GetSnapshot().NewEnclave
				if taps, _, _ := view.source.counts(""); taps != test.taps || after.NeedsTiers || after.OpenForm != test.forms {
					t.Fatalf("%d taps, %+v", taps, after)
				}
			})
		})
	}
}

// This device can't approve it, so it waits for another one, and can be taken back.
// The wait goes on when the page is shown again.
func TestSidecarBridgeWaitsForAnotherDevice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, end := openTestBridgeEnclaves(t, ownerCtx)
		view.MakeEnclave(view.GetSnapshot().NewEnclave.Version)
		sidecarViewSettle()
		end <- &sidecarBridgeMade{step: sidecarBridgeMadeElsewhere}
		sidecarViewSettle()
		if waits := view.GetSnapshot().NewEnclave; waits.StateId != SidecarBridgeMakeWaiting {
			t.Fatalf("it waits as %+v", waits)
		}
		view.Stop()
		view.Start()
		sidecarViewSettle()
		view.CancelEnclave()
		sidecarViewSettle()
		if _, takenBack, _ := view.source.counts(""); takenBack != 1 || view.source.takenBack[0] != "made-1" {
			t.Fatalf("taken back: %q", view.source.takenBack)
		}
		view.source.hold("", testBridgeCards())
		end <- &sidecarBridgeMade{step: sidecarBridgeMadeRefused}
		sidecarViewSettle()
		if after := view.GetSnapshot().NewEnclave; after.StateId != "" || after.MadeKey != "" || after.ErrorId != "" || len(view.devices.rows) != 1 {
			t.Fatalf("once it was taken back %+v, %q", after, view.deviceTexts())
		}
	})
}

// A launch that failed says so until the person goes on.
func TestSidecarBridgeSaysThatALaunchFailed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, end := openTestBridgeEnclaves(t, ownerCtx)
		view.MakeEnclave(view.GetSnapshot().NewEnclave.Version)
		sidecarViewSettle()
		end <- nil
		sidecarViewSettle()
		failed := view.GetSnapshot().NewEnclave
		if failed.StateId != SidecarBridgeMakeFailed || failed.ErrorId != SidecarComputeErrorFailed || !failed.OneTap {
			t.Fatalf("a launch that failed %+v", failed)
		}
		view.MakeEnclave(failed.Version)
		sidecarViewSettle()
		if again := view.GetSnapshot().NewEnclave; again.StateId != SidecarBridgeMakeConfirming || again.ErrorId != "" {
			t.Fatalf("the next tap %+v", again)
		}
	})
}

// Stop asks first, stops the machine that was shown and no later one, and its failure
// stays on the page.
func TestSidecarBridgeStopsTheEnclaveThatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		running := sidecarBridgeCard{id: "e1", incarnation: 3, name: "build-box", stateId: SidecarBridgeEnclaveRunning, providerId: "cathedral", hourNanoUsd: 6_000_000, canStop: true}
		source.parts.cards = []sidecarBridgeCard{running}
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice("enclave:e1")
		sidecarViewSettle()
		shown := view.GetSnapshot().Enclave
		if shown == nil || !shown.CanStop || shown.SellerName != "Cathedral" || shown.HourNanoUsd != 6_000_000 {
			t.Fatalf("its page %+v", shown)
		}
		// nothing is stopped that was not asked about
		view.ConfirmStopEnclave("e1")
		view.StopEnclave("e1", shown.Version+1)
		view.StopEnclave("e2", shown.Version)
		sidecarViewSettle()
		if still := view.GetSnapshot().Enclave; still.StopStepId != "" || len(source.stops) != 0 {
			t.Fatalf("not asked %+v, %q", still, source.stops)
		}
		view.StopEnclave("e1", shown.Version)
		sidecarViewSettle()
		asked := view.GetSnapshot().Enclave
		if asked.StopStepId != SidecarBridgeStepConfirm || asked.Version <= shown.Version {
			t.Fatalf("asked %+v", asked)
		}
		view.CancelStopEnclave("e1")
		sidecarViewSettle()
		closed := view.GetSnapshot().Enclave
		if closed.StopStepId != "" || closed.Version <= asked.Version || len(source.stops) != 0 {
			t.Fatalf("not stopped %+v", closed)
		}
		source.hold("", func(holds *testBridgeHolds) { holds.stopErr = errors.New("nobody answers") })
		view.StopEnclave("e1", closed.Version)
		view.ConfirmStopEnclave("e1")
		sidecarViewSettle()
		if failed := view.GetSnapshot().Enclave; failed.StopStepId != SidecarBridgeStepFailed || failed.ErrorId == "" || !slices.Equal(source.stops, []string{"e1/3"}) {
			t.Fatalf("a stop that failed %+v, %q", failed, source.stops)
		}
		stopping := running
		stopping.stateId, stopping.canStop = SidecarBridgeEnclaveStopping, false
		source.hold("", func(holds *testBridgeHolds) { holds.stopErr, holds.parts.cards = nil, []sidecarBridgeCard{stopping} })
		view.StopEnclave("e1", view.GetSnapshot().Enclave.Version)
		view.ConfirmStopEnclave("e1")
		sidecarViewSettle()
		if after := view.GetSnapshot().Enclave; after.StateId != SidecarBridgeEnclaveStopping || after.StopStepId != "" || after.CanStop {
			t.Fatalf("as it stops %+v", after)
		}
		// it is read until it has stopped
		stopped := stopping
		stopped.stateId = SidecarBridgeEnclaveStopped
		source.hold("", testBridgeCards(stopped))
		sidecarViewSettle()
		if after := view.GetSnapshot().Enclave; after.StateId != SidecarBridgeEnclaveStopped {
			t.Fatalf("once it stopped %+v", after)
		}
	})
}

// Each harness is the one of its own screen, and its row opens what that has.
func TestSidecarBridgeHarnessesOfTheirScreens(t *testing.T) {
	row := func(kind string, target string, status string, agents ...*SidecarHarnessAgentRow) *SidecarHarnessRow {
		row := &SidecarHarnessRow{Key: kind + ":" + target, Kind: kind, Status: status, Agents: NewSidecarHarnessAgentRowList()}
		for _, agent := range agents {
			row.Agents.Add(agent)
		}
		return row
	}
	harnesses := sidecarBridgeHarnessesOf([]*SidecarHarnessRow{
		row(SidecarHarnessDevice, "home", SidecarHarnessReady, &SidecarHarnessAgentRow{AgentId: "a1", RunId: "r1", Status: SidecarHarnessAgentWaiting}),
		row(SidecarHarnessDevice, "office", SidecarHarnessWorking, &SidecarHarnessAgentRow{AgentId: "a1", RunId: "r1"}, &SidecarHarnessAgentRow{AgentId: "a2", RunId: "r2"}),
		row(SidecarHarnessDevice, "old", SidecarHarnessUnknown),
		row(SidecarHarnessEnclave, "build-box", SidecarHarnessReady),
		row(SidecarHarnessEnclave, "nobody's", SidecarHarnessReady),
	}, map[string]string{"build-box": "e1"})
	want := []sidecarBridgeHarness{
		{deviceKey: "home", key: "own", statusId: SidecarBridgeHarnessWaiting, agentCount: 1, openId: SidecarBridgeOpenRun, harnessKey: "device:home", agentId: "a1", runId: "r1"},
		{deviceKey: "office", key: "own", statusId: SidecarHarnessWorking, agentCount: 2, openId: SidecarBridgeOpenAgents, harnessKey: "device:office"},
		{deviceKey: "enclave:e1", key: "own", statusId: SidecarHarnessReady, openId: SidecarBridgeOpenAgents, harnessKey: "enclave:build-box"},
	}
	if !slices.Equal(harnesses, want) {
		t.Fatalf("read as %+v", harnesses)
	}

	offer := func(session string, model string, updatedMillis int64) *sidecarAttachedOffer {
		return &sidecarAttachedOffer{deviceId: "home", device: "home server", session: session, binary: "codex", harness: "Codex", model: model, tierId: "not_private", updatedMillis: updatedMillis}
	}
	named, closed := offer("s1", "a", 3), offer("s3", "a", 1)
	named.project, closed.closed = "site", true
	run := func(id string, session string, state string) *sidecarAttachedRunRead {
		return &sidecarAttachedRunRead{id: id, device: "home server", session: session, harness: "Codex", state: state}
	}
	attached := sidecarBridgeAttachedOf([]*sidecarAttachedOffer{named, offer("s1", "b", 7), offer("s2", "a", 2), closed}, []*sidecarAttachedRunRead{
		run("1", "s1", SidecarAttachedWaiting), run("2", "s1", SidecarAttachedFinished), run("3", "s2", SidecarAttachedWorking), run("4", "s2", SidecarAttachedQueued), run("5", "s4", SidecarAttachedWaiting),
	})
	want = []sidecarBridgeHarness{
		{deviceKey: "home", key: "attached:codex/s1", name: "Codex", text: "site", tierId: "not_private", statusId: SidecarBridgeHarnessWaiting, openId: SidecarBridgeOpenAttached, attachedRunId: "1", usedMillis: 7},
		{deviceKey: "home", key: "attached:codex/s2", name: "Codex", text: "s2", tierId: "not_private", statusId: SidecarHarnessWorking, openId: SidecarBridgeOpenAttachedRuns, usedMillis: 2},
		{deviceKey: "home", key: "attached:codex/s3", name: "Codex", text: "s3", tierId: "not_private", statusId: SidecarHarnessNotAnswering, openId: SidecarBridgeOpenAttachedRuns, usedMillis: 1},
	}
	if !slices.Equal(attached, want) {
		t.Fatalf("connected ones read as %+v", attached)
	}

	goApps := sidecarBridgeGoAppsOf([]*sidecarGoApp{
		{name: "notes", runs: []*sidecarGoAppRun{{deviceId: "home", stateId: SidecarGoAppStateRunning, startedAtMillis: 4}, {deviceId: "office", stateId: SidecarGoAppStateStopped}}},
		{name: "radio", runs: []*sidecarGoAppRun{{deviceId: "office", stateId: SidecarGoAppStateWaiting}}},
	})
	if !slices.Equal(goApps, []sidecarBridgeGoApp{{deviceId: "home", name: "notes", usedMillis: 4}, {deviceId: "office", name: "radio"}}) {
		t.Fatalf("Go apps read as %+v", goApps)
	}
}

// Delete asks first, and says what is lost with the one that was shown: a machine's
// work, or its name and settings alone. It waits for the person's approval, nothing
// changes where they deny it, and its page closes with it.
func TestSidecarBridgeDeletesTheEnclaveThatWasShown(t *testing.T) {
	for _, test := range []struct {
		name string
		card sidecarBridgeCard
		// what its agents haven't sent elsewhere is lost
		losesWork bool
	}{
		{name: "running", losesWork: true, card: sidecarBridgeCard{sidecarId: "box", stateId: SidecarBridgeEnclaveRunning, canStop: true}},
		{name: "doesn't answer", losesWork: true, card: sidecarBridgeCard{sidecarId: "box", stateId: SidecarBridgeEnclaveUnknown, canStop: true}},
		{name: "stopped", card: sidecarBridgeCard{sidecarId: "box", stateId: SidecarBridgeEnclaveStopped}},
		{name: "failed later", losesWork: true, card: sidecarBridgeCard{sidecarId: "box", stateId: SidecarBridgeEnclaveFailed}},
		{name: "never started", card: sidecarBridgeCard{stateId: SidecarBridgeEnclaveFailed}},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
			card := test.card
			card.id, card.incarnation, card.name, card.canDelete = "e1", 3, "build-box", true
			source.parts.cards = []sidecarBridgeCard{card}
			view := openTestBridgeView(t, ownerCtx, source)
			view.OpenDevice("enclave:e1")
			sidecarViewSettle()
			shown := view.GetSnapshot().Enclave
			if shown == nil || !shown.CanDelete || shown.DeleteLosesWork != test.losesWork || shown.DeleteStepId != "" {
				t.Fatalf("%s: its page %+v", test.name, shown)
			}
			// nothing is deleted that was not asked about, and one question is no answer to the other
			view.ConfirmDeleteEnclave("e1")
			view.DeleteEnclave("e1", shown.Version+1)
			view.ConfirmDeleteEnclave("e1")
			view.DeleteEnclave("e1", shown.Version)
			view.ConfirmStopEnclave("e1")
			view.CancelStopEnclave("e1")
			sidecarViewSettle()
			asked := view.GetSnapshot().Enclave
			if asked.DeleteStepId != SidecarBridgeStepConfirm || asked.StopStepId != "" || len(source.deletes)+len(source.stops) != 0 {
				t.Fatalf("%s: asked %+v, %q, %q", test.name, asked, source.deletes, source.stops)
			}
			view.CancelDeleteEnclave("e1")
			sidecarViewSettle()
			closed := view.GetSnapshot().Enclave
			if closed.DeleteStepId != "" || closed.Version <= asked.Version {
				t.Fatalf("%s: closed %+v", test.name, closed)
			}

			answer := make(chan error, 1)
			source.hold("", func(holds *testBridgeHolds) {
				holds.deleteEnds = func(ctx context.Context) (bool, error) {
					select {
					case err := <-answer:
						return false, err
					case <-ctx.Done():
						return false, ctx.Err()
					}
				}
			})
			tap := func() {
				view.DeleteEnclave("e1", view.GetSnapshot().Enclave.Version)
				view.ConfirmDeleteEnclave("e1")
				sidecarViewSettle()
			}
			tap()
			waits := view.GetSnapshot().Enclave
			if waits.DeleteStepId != SidecarBridgeStepWorking || waits.CanDelete || waits.CanStop || !slices.Equal(source.deletes, []string{"e1/3"}) {
				t.Fatalf("%s: as it waits %+v, %q", test.name, waits, source.deletes)
			}
			view.DeleteEnclave("e1", waits.Version)
			view.ConfirmDeleteEnclave("e1")
			view.CancelDeleteEnclave("e1")
			// denied
			answer <- nil
			sidecarViewSettle()
			if denied := view.GetSnapshot().Enclave; denied == nil || denied.DeleteStepId != "" || denied.ErrorId != "" || !denied.CanDelete || len(source.deletes) != 1 {
				t.Fatalf("%s: denied %+v, %q", test.name, denied, source.deletes)
			}
			answer <- errors.New("nobody answers")
			tap()
			if failed := view.GetSnapshot().Enclave; failed.DeleteStepId != SidecarBridgeStepFailed || failed.StopStepId != "" || failed.ErrorId == "" || !failed.CanDelete {
				t.Fatalf("%s: failed %+v", test.name, failed)
			}
			source.hold("", func(holds *testBridgeHolds) {
				holds.deleteEnds = func(ctx context.Context) (bool, error) { return true, nil }
				holds.parts.cards = nil
			})
			tap()
			if after := view.GetSnapshot(); after.Enclave != nil || after.EndpointsDeviceId != "" || !slices.Equal(source.deletes, []string{"e1/3", "e1/3", "e1/3"}) {
				t.Fatalf("%s: deleted, the page of %q with %+v, %q", test.name, after.EndpointsDeviceId, after.Enclave, source.deletes)
			}
		})
	}
}

// Every state of the core's is one that an app has a word for, and an enclave that is
// gone is in no list.
func TestSidecarBridgeCardsOfTheCore(t *testing.T) {
	device := sidecar.Id{15: 7}
	for state, want := range map[string]string{
		"requested": SidecarBridgeEnclaveStarting, "creating": SidecarBridgeEnclaveStarting, "made": SidecarBridgeEnclaveStarting, "attesting": SidecarBridgeEnclaveStarting,
		"provisioned": SidecarBridgeEnclaveStarting, "joining": SidecarBridgeEnclaveStarting, "running": SidecarBridgeEnclaveRunning, "stopping": SidecarBridgeEnclaveStopping,
		"stopped": SidecarBridgeEnclaveStopped, "failed": SidecarBridgeEnclaveFailed, "unavailable": SidecarBridgeEnclaveUnknown, "a new word": SidecarBridgeEnclaveUnknown,
		"deleting": "", "deleted": "", "refused": "",
	} {
		summary := &sidecar.EnclaveSummary{
			EnclaveId: sidecar.Id{15: 1}, Name: "build-box", Incarnation: 2, State: state, SidecarId: &device, Shape: "cpu-1", Provider: "cathedral",
			HourNanoUsd: 6_000_000, Tier: sidecar.ModelTierLight, TierOff: true, Address: "100.64.0.9",
		}
		cards := sidecarBridgeCardsOf([]*sidecar.EnclaveSummary{summary, nil}, true)
		if want == "" {
			if len(cards) != 0 {
				t.Errorf("%s is listed: %+v", state, cards)
			}
			continue
		}
		if len(cards) != 1 || cards[0].stateId != want || cards[0].tierId != SidecarModelTierLight || !cards[0].tierOff || cards[0].sidecarId != device.String() || cards[0].incarnation != 2 ||
			cards[0].canStop != (want == SidecarBridgeEnclaveRunning || want == SidecarBridgeEnclaveStarting) {
			t.Errorf("%s reads as %+v", state, cards)
		}
		summary.Role = "agents"
		moves := want == SidecarBridgeEnclaveStarting || want == SidecarBridgeEnclaveStopping
		if agents := sidecarBridgeCardsOf([]*sidecar.EnclaveSummary{summary}, true); agents[0].canDelete == moves || cards[0].canDelete {
			t.Errorf("%s: can be deleted %t, and the mail's %t", state, agents[0].canDelete, cards[0].canDelete)
		}
		if page := sidecarBridgeCardsOf([]*sidecar.EnclaveSummary{summary}, false); page[0].canStop || page[0].canDelete {
			t.Errorf("%s: a page ends it", state)
		}
	}
	// a hold is told as what it is, by the core's own word
	for cause, want := range map[string]string{string(sidecar.EnclaveStopPerson): SidecarBridgeStopPerson, string(sidecar.EnclaveStopRun): SidecarBridgeStopRun,
		string(sidecar.EnclaveStopBalance): SidecarBridgeStopBalance, string(sidecar.EnclaveStopLoss): SidecarBridgeStopLoss, "hold": SidecarBridgeStopHold, "": ""} {
		cards := sidecarBridgeCardsOf([]*sidecar.EnclaveSummary{{EnclaveId: sidecar.Id{15: 1}, State: "stopped", StopCause: cause}}, true)
		if len(cards) != 1 || cards[0].stopCause != want {
			t.Errorf("stopped by %q reads as %+v", cause, cards)
		}
	}
	// the machine is still there, and is still paid for
	silent := sidecarBridgeCardsOf([]*sidecar.EnclaveSummary{{EnclaveId: sidecar.Id{15: 1}, State: "running", Unreachable: true, SidecarId: &device}}, true)
	if silent[0].stateId != SidecarBridgeEnclaveUnknown || !silent[0].canStop {
		t.Errorf("one that doesn't answer: %+v", silent)
	}
	ids := sidecarBridgeEnclaveIdsOf([]*sidecar.EnclaveSummary{{EnclaveId: sidecar.Id{15: 1}, Name: "a"}, {EnclaveId: sidecar.Id{15: 2}, Name: "b"}, {EnclaveId: sidecar.Id{15: 3}, Name: "b"}})
	if ids["a"] != (sidecar.Id{15: 1}).String() || ids["b"] != "" {
		t.Errorf("ids by name: %q", ids)
	}
}
