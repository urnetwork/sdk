//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_view_controller_test.go -- the Bridge controller over a network
// a test sets: what is shown of each device and what is not, the acknowledgment
// before anything is followed, a link and a copy only of what is true now, and a
// change of this device only as it was shown. These are the Android app's
// BridgeJsonTest, BridgeEndpointsTest, BridgePublishingTest, BridgeLocalDeviceTest
// and BridgeScreenModelTest, carried over with its code.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const testBridgeDeviceId = "device-0000"

func testBridgeText(version int64) *SidecarDisclosureText {
	return &SidecarDisclosureText{
		Id: SidecarBridgeDisclosureId, TextVersion: version, TextRevision: 1, Locale: "en", Summary: "Every device sees them.",
		Exposed: NewStringList(), Private: NewStringList(), Asks: true, AsksText: "asks before", Changed: true,
	}
}

// A network's lists and this device's disclosure. Safe for concurrent use.
type testBridgeSource struct {
	// what the calls about access answer, nil for a source that can't ask, and what they were
	access     func(act string) (*sidecar.ListenersAccess, error)
	accessActs []string

	*testBridgeHolds

	stateLock sync.Mutex
	listJson  string
	listErr   error
	text      *SidecarDisclosureText
	textErr   error
	person    bool
	// it tells the others nothing, as a page
	reads     bool
	textCount int
	followErr error
	id        string
	// waits before it answers a read
	delay time.Duration

	nextId  int
	changed map[int]func()
	asked   map[int]func()
	texts   map[int]func()

	listCount int
	askCount  int
	acts      []string
	actErr    error
	// what an act does
	acted func(source *testBridgeSource)

	planJson  string
	addJson   string
	planCount int
}

func newTestBridgeSource(listJson string) *testBridgeSource {
	text := testBridgeText(2)
	text.Acknowledged, text.Covered = true, true
	return &testBridgeSource{
		testBridgeHolds: newTestBridgeHolds(),
		listJson:        listJson, text: text, person: true, id: testBridgeDeviceId,
		changed: map[int]func(){}, asked: map[int]func(){}, texts: map[int]func(){},
	}
}

// Changes the source, and tells those who listen when tell.
func (self *testBridgeSource) set(tell bool, change func(source *testBridgeSource)) {
	told := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		change(self)
		told := []func(){}
		if tell {
			for _, heard := range []map[int]func(){self.changed, self.texts} {
				for _, each := range heard {
					told = append(told, each)
				}
			}
		}
		return told
	}()
	for _, each := range told {
		each()
	}
}

func (self *testBridgeSource) listeners() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.changed)
}

func (self *testBridgeSource) lists() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listCount
}

func (self *testBridgeSource) did() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.Join(self.acts, " ")
}

func (self *testBridgeSource) hear(heard map[int]func(), changed func()) Sub {
	self.nextId += 1
	id := self.nextId
	heard[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(heard, id)
	})
}

func (self *testBridgeSource) list(ctx context.Context) ([]byte, error) {
	delay := func() time.Duration {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listCount += 1
		return self.delay
	}()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return []byte(self.listJson), self.listErr
}

func (self *testBridgeSource) network() (string, string) {
	return "acme", "100.88.0.0/16"
}

func (self *testBridgeSource) deviceId() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.id
}

func (self *testBridgeSource) tellsOthers() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.reads
}

func (self *testBridgeSource) disclosure(ctx context.Context) (*SidecarDisclosureText, bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.textCount += 1
	if self.textErr != nil {
		return nil, false, self.textErr
	}
	text := *self.text
	return &text, self.person, nil
}

func (self *testBridgeSource) listenDisclosure(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.hear(self.texts, changed)
}

func (self *testBridgeSource) actOnText(act string, text *SidecarDisclosureText) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, fmt.Sprintf("%s:%d", act, text.TextVersion))
	if self.actErr != nil {
		return self.actErr
	}
	if !self.text.sameText(text) {
		return errors.New("disclosure_changed")
	}
	// each act changes how the text stands, never what it says
	next := *self.text
	next.Changed = false
	if act == "acknowledge" {
		next.Acknowledged, next.Covered = true, true
	}
	self.text = &next
	return nil
}

func (self *testBridgeSource) openDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return self.actOnText("open", text)
}

func (self *testBridgeSource) acknowledgeDisclosure(ctx context.Context, text *SidecarDisclosureText) error {
	return self.actOnText("acknowledge", text)
}

func (self *testBridgeSource) follow(changed func(), asked func()) (Sub, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.followErr != nil {
		return nil, self.followErr
	}
	lists, asks := self.hear(self.changed, changed), self.hear(self.asked, asked)
	return newSub(func() {
		lists.Close()
		asks.Close()
	}), nil
}

func (self *testBridgeSource) askDevices(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.askCount += 1
	return nil
}

func (self *testBridgeSource) act(act string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, act)
	if self.actErr == nil && self.acted != nil {
		self.acted(self)
	}
	return self.actErr
}

func (self *testBridgeSource) planRule(ctx context.Context, deviceId string, kind string, proto string, port int64) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.planCount += 1
	if self.planJson == "" {
		return nil, errors.New("no plan")
	}
	return []byte(self.planJson), nil
}

func (self *testBridgeSource) addRule(ctx context.Context, planId string) ([]byte, error) {
	if err := self.act("add:" + planId); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return []byte(self.addJson), nil
}

func (self *testBridgeSource) asksAccess() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.access != nil
}

func (self *testBridgeSource) planAccess(ctx context.Context, deviceId string, kind string, proto string, port int64, forMillis int64) ([]byte, error) {
	return self.accessAct(fmt.Sprintf("plan:%s/%d:%d", proto, port, forMillis))
}

func (self *testBridgeSource) askAccess(ctx context.Context, ask *sidecar.ListenersAccessAsk) ([]byte, error) {
	return self.accessAct(fmt.Sprintf("ask:%s/%d:%d:%s:%s", ask.Proto, ask.Port, ask.ForMs, ask.Key, ask.Reason))
}

func (self *testBridgeSource) cancelAccess(ctx context.Context, entry sidecar.ListenersRuleEntry) ([]byte, error) {
	return self.accessAct(fmt.Sprintf("cancel:%s/%d", entry.Proto, entry.Port))
}

func (self *testBridgeSource) accessAct(act string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.accessActs = append(self.accessActs, act)
	access, err := self.access(act)
	if err != nil {
		return nil, err
	}
	return json.Marshal(access)
}

func (self *testBridgeSource) hideDevice(ctx context.Context, hide bool) error {
	return self.act(fmt.Sprintf("hide_device:%t", hide))
}

func (self *testBridgeSource) hidePort(ctx context.Context, proto string, port int64, hide bool) error {
	return self.act(fmt.Sprintf("hide:%s/%d:%t", proto, port, hide))
}

func (self *testBridgeSource) labelPort(ctx context.Context, proto string, port int64, text string, serviceType string) error {
	return self.act(fmt.Sprintf("label:%s/%d:%s:%s", proto, port, text, serviceType))
}

func (self *testBridgeSource) confirmDevice(ctx context.Context) error {
	return self.act("confirm")
}

type testBridgeListener func()

func (self testBridgeListener) BridgeChanged() {
	self()
}

type testBridgeView struct {
	*SidecarBridgeViewController
	t         *testing.T
	source    *testBridgeSource
	member    *testTeamMember
	app       *sidecarTestApp[SidecarBridgeSnapshot]
	devices   *sidecarTestHolder[SidecarBridgeDeviceRow]
	endpoints *sidecarTestHolder[SidecarBridgeEntryRow]
}

func openTestBridgeView(t *testing.T, ownerCtx context.Context, source *testBridgeSource) *testBridgeView {
	t.Helper()
	self := &testBridgeView{
		t: t, source: source, member: &testTeamMember{},
		devices: &sidecarTestHolder[SidecarBridgeDeviceRow]{}, endpoints: &sidecarTestHolder[SidecarBridgeEntryRow]{},
	}
	self.SidecarBridgeViewController = newSidecarBridgeViewController(ownerCtx, source, self.member, defaultSidecarBridgeSettings())
	self.app = &sidecarTestApp[SidecarBridgeSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarBridgeSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarBridgeSnapshot) {
			self.devices.apply(t, snapshot.Devices, snapshot.DeviceRows.getAll(), nil)
			self.endpoints.apply(t, snapshot.Endpoints, snapshot.EndpointRows.getAll(), nil)
		},
	}
	self.AddListener(testBridgeListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

// The device rows as the app has them, each as its id and what it says.
func (self *testBridgeView) shownDevices() string {
	rows := []string{}
	for _, row := range self.devices.rows {
		text := row.Key + ":" + row.StatusId
		if row.WaitingId != "" {
			text += "/" + row.WaitingId
		}
		rows = append(rows, text)
	}
	return strings.Join(rows, " ")
}

// The endpoint rows as the app has them.
func (self *testBridgeView) shownEndpoints() string {
	rows := []string{}
	for _, row := range self.endpoints.rows {
		rows = append(rows, fmt.Sprintf("%s:%s:%s:%d", row.SectionId, row.DeviceId, row.KindId, row.Port))
	}
	return strings.Join(rows, " ")
}

func (self *testBridgeView) endpoint(port int64) *SidecarBridgeEntryRow {
	self.t.Helper()
	for _, row := range self.endpoints.rows {
		if row.Port == port {
			return row
		}
	}
	self.t.Fatalf("no endpoint at %d in %s", port, self.shownEndpoints())
	return nil
}

func testBridgeList(devices ...string) string {
	return `{"v":1,"disclosure":"acknowledged","lists":"all","devices":[` + strings.Join(devices, ",") + `]}`
}

func testBridgeEntry(kind string, port int, more string) string {
	return fmt.Sprintf(`{"kind":%q,"proto":"tcp","port":%d,"address":"100.64.0.2:%d"%s}`, kind, port, port, more)
}

// This device with entries, as more says it.
func testBridgeOwn(more string, entries ...string) string {
	return fmt.Sprintf(`{"sidecar":%q,"name":"laptop","whose":"this_device","online":true%s,"entries":[%s]}`, testBridgeDeviceId, more, strings.Join(entries, ","))
}

// The answer of the core's own tests reads whole.
func TestSidecarBridgeReadsTheCoresAnswers(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "app", "listeners", "list-*.json"))
	if err != nil || len(paths) < 5 {
		t.Fatalf("%d answers to read, %v", len(paths), err)
	}
	for _, path := range paths {
		listJson, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := sidecarBridgeAnswerOf(listJson, nil)
		if err != nil || len(answer.Devices) == 0 {
			t.Fatalf("%s reads as %+v, %v", path, answer, err)
		}
		if again, err := sidecarBridgeAnswerOf(listJson, answer); err != nil || again != answer {
			t.Fatalf("%s twice is another answer, %v", path, err)
		}
		for _, device := range answer.Devices {
			row := device.row()
			if row.Key == "" || row.StatusId == "" || device.Withheld == nil && !device.Suspended && len(device.shown) < len(device.Subnets) {
				t.Fatalf("%s has %+v", path, row)
			}
		}
	}
}

// The devices are in the answer's order, each with what its list is worth.
func TestSidecarBridgeShowsWhatEachListIsWorth(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		entries := `"entries":[` + testBridgeEntry("socket", 80, `,"badge":"listed"`) + `]`
		view := openTestBridgeView(t, ownerCtx, newTestBridgeSource(testBridgeList(
			`{"sidecar":"phone","whose":"this_device","online":true,"entries":[]}`,
			`{"sidecar":"suspended","whose":"own","suspended":true,`+entries+`}`,
			`{"sidecar":"off","whose":"own","badge":"offline",`+entries+`}`,
			`{"sidecar":"waits","whose":"own","badge":"waiting"}`,
			`{"sidecar":"first","whose":"own","badge":"waiting","waiting":"device","withheld":"device",`+entries+`}`,
			`{"sidecar":"hidden","whose":"member","withheld":"hidden",`+entries+`}`,
			`{"sidecar":"nowhere","whose":"member","online":true,"badge":"no_address",`+entries+`}`,
			`{"sidecar":"away","whose":"member","online":true,"badge":"not_from_here"}`,
			`{"sidecar":"tagged","whose":"tagged","online":true,"updated":"2026-12-01T17:05Z","subnets":["192.168.1.0/24"],"lan_devices":[{"name":"printer","address":"100.64.0.9"}],`+entries+`}`,
		)))
		if view.shownDevices() != "phone:ok suspended:suspended off:offline waits:waiting first:waiting/device hidden:unavailable nowhere:no_address away:not_from_here tagged:ok" {
			t.Fatalf("shown as %s", view.shownDevices())
		}
		rows := map[string]*SidecarBridgeDeviceRow{}
		for _, row := range view.devices.rows {
			rows[row.Key] = row
		}
		for key, nothing := range map[string]bool{"phone": true, "off": false, "waits": false, "hidden": false, "away": true, "nowhere": false, "tagged": false} {
			if rows[key].OffersNothing != nothing {
				t.Fatalf("%s offers nothing: %t", key, rows[key].OffersNothing)
			}
		}
		for _, key := range []string{"suspended", "hidden", "first"} {
			if rows[key].PortCount != 0 {
				t.Fatalf("a closed list shows: %+v", rows[key])
			}
		}
		tagged := rows["tagged"]
		if tagged.PortCount != 1 || tagged.SubnetCount != 1 || tagged.LanDeviceCount != 1 || tagged.UpdatedMillis != time.Date(2026, 12, 1, 17, 5, 0, 0, time.UTC).UnixMilli() {
			t.Fatalf("read as %+v", tagged)
		}
		snapshot := view.GetSnapshot()
		if snapshot.NetworkName != "acme" || snapshot.Block != "100.88.0.0/16" || snapshot.DeviceCount != 9 || snapshot.EndpointCount != 5 || snapshot.DevicesSizeId != SidecarSizeSmall {
			t.Fatalf("read as %+v", snapshot)
		}
	})
}

// A time that is none is no time.
func TestSidecarBridgeTimes(t *testing.T) {
	for text, millis := range map[string]int64{"": 0, "2026-02-30T17:05Z": 0, "yesterday": 0, "2026-12-01T17:05Z": 1796144700000} {
		if got := sidecarBridgeMillis(text); got != millis {
			t.Fatalf("%q is %d", text, got)
		}
	}
}

// What is not published is not an endpoint.
func TestSidecarBridgeShowsNoOwnViewEntry(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeView(t, ownerCtx, newTestBridgeSource(testBridgeList(testBridgeOwn("",
			testBridgeEntry("tls", 443, `,"name":"name.example","badge":"listed"`),
			testBridgeEntry("socket", 9222, `,"badge":"this_device_only"`),
			testBridgeEntry("socket", 5432, `,"badge":"not_over_overlay"`),
			testBridgeEntry("socket", 8080, `,"badge":"map_it"`),
			testBridgeEntry("socket", 5000, `,"badge":"hidden","hidden":true`),
			testBridgeEntry("socket", 5001, `,"hidden":true`),
		))))
		view.OpenEndpoints("")
		sidecarViewSettle()
		if view.shownEndpoints() != "public:device-0000:tls:443" || !view.endpoints.rows[0].CanSignIn {
			t.Fatalf("shown as %s", view.shownEndpoints())
		}
	})
}

// An answer that cannot be read is a failed read, and takes nothing away.
func TestSidecarBridgeRefusesAnswersItCannotRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		good := testBridgeList(testBridgeOwn(""))
		source := newTestBridgeSource(good)
		view := openTestBridgeView(t, ownerCtx, source)
		for _, bad := range []string{`{"v":2,"devices":[]}`, `{"devices":[]}`, `{"v":1,"devices":[null]}`, `{"v":1,"devices":[{"sidecar":" "}]}`,
			`{"v":1,"devices":[{"sidecar":"a"},{"sidecar":"a"}]}`, `not json`} {
			source.set(false, func(source *testBridgeSource) { source.listJson = bad })
			view.Refresh()
			sidecarViewSettle()
			if read := view.GetSnapshot().Read; read.State != SidecarReadContent || read.Stale != SidecarStaleRefreshFailed || len(view.devices.rows) != 1 {
				t.Fatalf("%s reads as %+v", bad, read)
			}
		}
		source.set(true, func(source *testBridgeSource) { source.listJson = testBridgeList() })
		sidecarViewSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadEmpty || read.Stale != SidecarStaleNone || len(view.devices.rows) != 0 {
			t.Fatalf("read as %+v", read)
		}
	})
}

// A first read that fails is no empty network, and Retry reads it.
func TestSidecarBridgeFirstReadFails(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		source.listErr = &sidecarReadError{offline: true}
		view := openTestBridgeView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadFailed || read.Stale != SidecarStaleOffline {
			t.Fatalf("read as %+v", read)
		}
		source.set(false, func(source *testBridgeSource) { source.listErr = nil })
		view.Refresh()
		sidecarViewSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadContent {
			t.Fatalf("read as %+v", read)
		}
	})
}

// Endpoints are by section, by the device's place and by port, and each filter
// and the search shows its own.
func TestSidecarBridgeEndpointsByFilterAndSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeView(t, ownerCtx, newTestBridgeSource(testBridgeList(
			`{"sidecar":"zeta","name":"zeta","whose":"own","online":true,"subnets":["10.0.0.0/8"],"entries":[`+
				testBridgeEntry("socket", 5432, `,"desc":"Postgres","badge":"blocked","ask":true`)+`,`+testBridgeEntry("socket", 80, `,"badge":"reachable"`)+`]}`,
			`{"sidecar":"alpha","name":"alpha","whose":"own","online":true,"lan_devices":[{"name":"printer","address":"100.64.0.9"}],"entries":[`+
				testBridgeEntry("tls", 443, `,"name":"docs","badge":"blocked"`)+`,`+testBridgeEntry("map", 9000, `,"target":"192.168.1.20:9000","badge":"reachable"`)+`]}`,
		)))
		if view.GetSnapshot().EndpointsOpen {
			t.Fatal("endpoints are shown before anyone asks")
		}
		for filter, shown := range map[string]string{
			"":                           "public:alpha:tls:443 services:zeta:socket:80 services:zeta:socket:5432 forwards:alpha:map:9000 routes:zeta:subnet:0 routes:alpha:lan_device:0",
			SidecarBridgeFilterBlocked:   "public:alpha:tls:443 services:zeta:socket:5432",
			SidecarBridgeSectionPublic:   "public:alpha:tls:443",
			SidecarBridgeSectionServices: "services:zeta:socket:80 services:zeta:socket:5432",
			SidecarBridgeSectionForwards: "forwards:alpha:map:9000",
			SidecarBridgeSectionRoutes:   "routes:zeta:subnet:0 routes:alpha:lan_device:0",
			"unknown":                    "",
		} {
			view.OpenEndpoints(filter)
			sidecarViewSettle()
			if filter == "unknown" {
				if view.GetSnapshot().FilterId == filter {
					t.Fatal("an unknown filter is applied")
				}
				continue
			}
			if view.shownEndpoints() != shown || view.GetSnapshot().FilterId != filter {
				t.Fatalf("%q shows %s", filter, view.shownEndpoints())
			}
		}
		filters := []string{}
		for _, filter := range view.GetSnapshot().Filters.getAll() {
			filters = append(filters, fmt.Sprintf("%s=%d", filter.Id, filter.Count))
		}
		if strings.Join(filters, " ") != "blocked=2 public=1 services=2 forwards=1 routes=2" {
			t.Fatalf("filters are %v", filters)
		}
		view.OpenEndpoints("")
		view.SetQuery(" POSTGRES ")
		sidecarViewSettle()
		if row := view.endpoint(5432); len(view.endpoints.rows) != 1 || !row.CanAskAccess || view.GetSnapshot().Query != " POSTGRES " || view.GetSnapshot().DevicesQuery != "" {
			t.Fatalf("the search shows %s", view.shownEndpoints())
		}
		view.SetQuery("no such thing")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.EndpointsEmpty || snapshot.Read.State != SidecarReadContent || snapshot.EndpointCount != 6 {
			t.Fatalf("an empty search reads as %+v", snapshot)
		}
		view.OpenDevice("alpha")
		sidecarViewSettle()
		if view.shownEndpoints() != "public:alpha:tls:443 forwards:alpha:map:9000 routes:alpha:lan_device:0" || view.GetSnapshot().Device.Key != "alpha" {
			t.Fatalf("a device shows %s", view.shownEndpoints())
		}
		view.SetQuery("9000")
		sidecarViewSettle()
		if view.shownEndpoints() != "forwards:alpha:map:9000" || len(view.devices.rows) != 2 {
			t.Fatalf("a search of a device shows %s of %s", view.shownEndpoints(), view.shownDevices())
		}
		view.CloseEndpoints()
		sidecarViewSettle()
		view.SetQuery("ALPH")
		sidecarViewSettle()
		if view.shownDevices() != "alpha:ok" || view.GetSnapshot().DeviceCount != 2 {
			t.Fatalf("a search of the devices shows %s", view.shownDevices())
		}
		if snapshot := view.GetSnapshot(); snapshot.EndpointsOpen || snapshot.Device != nil || len(view.endpoints.rows) != 0 {
			t.Fatalf("closed as %+v", snapshot)
		}
	})
}

// A device that is not listed any more closes its page, and an endpoint that is
// not closes its own.
func TestSidecarBridgeClosesWhatIsGone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		other := `{"sidecar":"other","whose":"own","online":true,"entries":[` + testBridgeEntry("socket", 80, `,"badge":"blocked"`) + `]}`
		source := newTestBridgeSource(testBridgeList(testBridgeOwn(""), other))
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice("other")
		sidecarViewSettle()
		view.OpenEntry(view.endpoint(80).Key)
		sidecarViewSettle()
		if entry := view.GetSnapshot().Entry; entry == nil || entry.Port != 80 {
			t.Fatalf("opened %+v", entry)
		}
		source.set(true, func(source *testBridgeSource) {
			source.listJson = testBridgeList(testBridgeOwn(""), `{"sidecar":"other","whose":"own","online":true,"entries":[]}`)
		})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Entry != nil || !snapshot.EndpointsOpen || !snapshot.EndpointsEmpty {
			t.Fatalf("shown as %+v", snapshot)
		}
		source.set(true, func(source *testBridgeSource) { source.listJson = testBridgeList(testBridgeOwn("")) })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.EndpointsOpen || snapshot.Device != nil {
			t.Fatalf("shown as %+v", snapshot)
		}
	})
}

// A link is the exact address the core offers, where this device reaches it.
func TestSidecarBridgeOpensOnlyTheOfferedAddress(t *testing.T) {
	entry := sidecarBridgeEntry{Kind: "socket", Proto: "tcp", Port: 443, Address: "host.example:443", Badge: "reachable", Openable: true, OpenUrl: "https://host.example:443"}
	member := &sidecarBridgeDevice{Whose: "member"}
	own := &sidecarBridgeDevice{Whose: "this_device"}
	if entry.openText(member) != entry.OpenUrl {
		t.Fatal("the offered address does not open")
	}
	listed := entry
	listed.Badge = "listed"
	if listed.openText(own) != entry.OpenUrl || listed.openText(member) != "" {
		t.Fatal("listed opens on this device alone")
	}
	for _, badge := range []string{"blocked", "offline", "not_from_here", "hidden", "shared_port", ""} {
		other := entry
		other.Badge = badge
		if other.openText(member) != "" {
			t.Fatalf("a %s endpoint opens", badge)
		}
	}
	for _, link := range []string{"file://host.example:443", "https://host.example:443/path", "https://host.example:443?x", "https://host.example:443#x",
		"https://user@host.example:443", "https://other.example:443", "javascript:alert(1)", ""} {
		other := entry
		other.OpenUrl = link
		if other.openText(member) != "" {
			t.Fatalf("%q opens", link)
		}
	}
	for _, address := range []string{"", "host.example:443 ", "host\u202eexample:443", "host/path:443", "user@host:443", "host?x:443", "#:443"} {
		other := entry
		other.Address, other.OpenUrl = address, "https://"+address
		if other.openText(member) != "" {
			t.Fatalf("%q opens", address)
		}
	}
}

// A use reads the lists again, and is done only when they hold the endpoint as it
// was shown.
func TestSidecarBridgeUsesOnlyWhatIsTrueNow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		list := func(address string) string {
			return testBridgeList(testBridgeOwn(""), fmt.Sprintf(`{"sidecar":"other","whose":"own","online":true,"entries":[{"kind":"socket","proto":"tcp","port":80,"address":%q,"badge":"reachable","openable":true,"open_url":"http://%s"}]}`, address, address))
		}
		source := newTestBridgeSource(list("100.64.0.3:80"))
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice("other")
		sidecarViewSettle()
		row := view.endpoint(80)
		if !row.CanCopy || !row.CanOpen {
			t.Fatalf("shown as %+v", row)
		}
		for act, text := range map[string]string{SidecarBridgeUseCopy: "100.64.0.3:80", SidecarBridgeUseOpen: "http://100.64.0.3:80"} {
			reads := source.lists()
			view.UseEntry(row.Key, row.Version, act)
			sidecarViewSettle()
			use := view.GetSnapshot().Use
			if use == nil || use.StateId != SidecarBridgeStepDone || use.Text != text || source.lists() != reads+1 {
				t.Fatalf("%s is %+v after %d reads", act, use, source.lists()-reads)
			}
			view.CloseUse(use.Id)
			sidecarViewSettle()
			if view.GetSnapshot().Use != nil {
				t.Fatal("a use that was closed is kept")
			}
		}
		source.set(false, func(source *testBridgeSource) { source.listJson = list("100.64.0.4:80") })
		view.UseEntry(row.Key, row.Version, SidecarBridgeUseCopy)
		sidecarViewSettle()
		if use := view.GetSnapshot().Use; use.StateId != SidecarBridgeStepChanged || use.Text != "" {
			t.Fatalf("a moved address is %+v", use)
		}
		next := view.endpoint(80)
		if next.Address != "100.64.0.4:80" || next.Key != row.Key || next.Version == row.Version {
			t.Fatalf("shown as %+v", next)
		}
		view.CloseUse(view.GetSnapshot().Use.Id)
		reads := source.lists()
		// a tap on what was shown before
		view.UseEntry(row.Key, row.Version, SidecarBridgeUseCopy)
		view.UseEntry(next.Key, next.Version, "delete")
		sidecarViewSettle()
		if view.GetSnapshot().Use != nil || source.lists() != reads {
			t.Fatalf("used as %+v", view.GetSnapshot().Use)
		}
		source.set(false, func(source *testBridgeSource) { source.listErr = errors.New("gone") })
		view.UseEntry(next.Key, next.Version, SidecarBridgeUseCopy)
		sidecarViewSettle()
		if use := view.GetSnapshot().Use; use.StateId != SidecarBridgeStepFailed || use.Text != "" {
			t.Fatalf("a failed read is %+v", use)
		}
	})
}

// With what publishing tells acknowledged, the network is followed at once and
// each device asked. Without it nothing is, until the person has opened the whole
// text and acknowledged that one.
func TestSidecarBridgeFollowsOnceAcknowledged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		view := openTestBridgeView(t, ownerCtx, source)
		if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveOn || source.listeners() != 1 || source.askCount != 1 || source.did() != "" {
			t.Fatalf("acknowledged is %+v, %d listeners", live, source.listeners())
		}

		source = newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		source.text = testBridgeText(2)
		view = openTestBridgeView(t, ownerCtx, source)
		live := view.GetSnapshot().Live
		if live.StateId != SidecarBridgeLiveReview || live.CanAcknowledge || source.listeners() != 0 || source.askCount != 0 || len(view.devices.rows) != 1 {
			t.Fatalf("not acknowledged is %+v, %d listeners", live, source.listeners())
		}
		view.AcknowledgeDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		if source.did() != "" {
			t.Fatal("a text that was not opened is acknowledged")
		}
		view.OpenDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		if !view.GetSnapshot().Live.CanAcknowledge {
			t.Fatalf("opened is %+v", view.GetSnapshot().Live)
		}
		// opening it ended its mark, which is no other text
		live = view.GetSnapshot().Live
		view.AcknowledgeDisclosure(live.Disclosure.Version)
		view.AcknowledgeDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveOn || source.did() != "open:2 acknowledge:2" || source.listeners() != 1 {
			t.Fatalf("acknowledged is %+v after %s", live, source.did())
		}
	})
}

// A text that changed under the person is shown again, and never acknowledged as
// the one before it. One that changes while the network is followed ends that.
func TestSidecarBridgeAsksAgainForAnotherText(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		source.text = testBridgeText(2)
		view := openTestBridgeView(t, ownerCtx, source)
		first := view.GetSnapshot().Live.Disclosure
		view.OpenDisclosure(first.Version)
		sidecarViewSettle()
		source.set(false, func(source *testBridgeSource) { source.text = testBridgeText(3) })
		view.AcknowledgeDisclosure(view.GetSnapshot().Live.Disclosure.Version)
		sidecarViewSettle()
		live := view.GetSnapshot().Live
		if source.did() != "open:2 acknowledge:2" || live.StateId != SidecarBridgeLiveReview || !live.Failed || live.CanAcknowledge || live.Disclosure.TextVersion != 3 || source.listeners() != 0 {
			t.Fatalf("another text is %+v after %s", live, source.did())
		}
		view.AcknowledgeDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		if source.did() != "open:2 acknowledge:2" {
			t.Fatal("the other text is acknowledged unread")
		}
		view.OpenDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		view.AcknowledgeDisclosure(view.GetSnapshot().Live.Disclosure.Version)
		sidecarViewSettle()
		if source.listeners() != 1 {
			t.Fatalf("not followed: %+v", view.GetSnapshot().Live)
		}
		// the earlier acknowledgment counts for a while, which is for what is
		// published and not for this page
		source.set(true, func(source *testBridgeSource) {
			source.text = testBridgeText(4)
			source.text.Covered = true
		})
		sidecarViewSettle()
		if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveReview || source.listeners() != 0 {
			t.Fatalf("a new text is %+v, %d listeners", live, source.listeners())
		}
		source.set(true, func(source *testBridgeSource) { source.textErr = errors.New("no policy") })
		sidecarViewSettle()
		if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveUnknown || len(view.devices.rows) != 1 {
			t.Fatalf("no text is %+v", live)
		}
	})
}

// What is the network's to acknowledge is no act of this person's.
func TestSidecarBridgeLeavesTheNetworksTextToItsAdmins(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		source.text, source.person = testBridgeText(2), false
		view := openTestBridgeView(t, ownerCtx, source)
		live := view.GetSnapshot().Live
		view.OpenDisclosure(live.Disclosure.Version)
		sidecarViewSettle()
		view.AcknowledgeDisclosure(view.GetSnapshot().Live.Disclosure.Version)
		sidecarViewSettle()
		if live := view.GetSnapshot().Live; live.StateId != SidecarBridgeLiveNetwork || live.CanAcknowledge || source.did() != "open:2" {
			t.Fatalf("the network's is %+v after %s", live, source.did())
		}
	})
}

// Every subscription ends with the screen, also one that began as it closed, and
// it is followed again when it is shown again.
func TestSidecarBridgeStopsFollowingWithTheScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
		view := openTestBridgeView(t, ownerCtx, source)
		view.Stop()
		sidecarViewSettle()
		if source.listeners() != 0 || len(source.texts) != 0 {
			t.Fatalf("%d listeners after a stop", source.listeners())
		}
		view.Start()
		sidecarViewSettle()
		if source.listeners() != 1 || view.GetSnapshot().Live.StateId != SidecarBridgeLiveOn {
			t.Fatalf("%d listeners after a start", source.listeners())
		}
		view.Start()
		view.Stop()
		view.Start()
		view.Close()
		sidecarViewSettle()
		if source.listeners() != 0 {
			t.Fatalf("%d listeners after a close", source.listeners())
		}
	})
}

// This device's ports are what the network can reach it at, one for every service
// on a port, and only on the device that is this one.
func TestSidecarBridgeLocalPorts(t *testing.T) {
	entries := []string{}
	for _, kind := range []string{"socket", "map", "forward", "ssh", "tls", "sock"} {
		entries = append(entries, testBridgeEntry(kind, 443, `,"badge":"listed","desc":"web"`))
	}
	entries = append(entries,
		testBridgeEntry("socket", 22, `,"badge":"hidden","hidden":true,"desc":"shell","desc_by":"label"`),
		testBridgeEntry("socket", 9222, `,"badge":"this_device_only"`),
		// one port, told in part
		testBridgeEntry("socket", 81, `,"badge":"listed"`), testBridgeEntry("map", 81, `,"badge":"hidden","hidden":true`))
	read := func(listJson string) *sidecarBridgeAnswer {
		answer, err := sidecarBridgeAnswerOf([]byte(listJson), nil)
		if err != nil {
			t.Fatal(err)
		}
		return answer
	}
	answer := read(testBridgeList(testBridgeOwn("", entries...)))
	local := answer.local(testBridgeDeviceId)
	if local == nil || local.hidden || local.unconfirmed || len(local.ports) != 2 {
		t.Fatalf("read as %+v", local)
	}
	if port := local.port("tcp/22"); port == nil || !port.hidden || port.label != "shell" {
		t.Fatalf("read as %+v", port)
	}
	if port := local.port("tcp/443"); port == nil || port.hidden || port.label != "" || port.desc != "web" {
		t.Fatalf("read as %+v", port)
	}
	if answer.local("other") != nil || read(testBridgeList(`{"sidecar":"other","whose":"own"}`)).local("other") != nil ||
		read(testBridgeList(testBridgeOwn(`,"withheld":"disclosure"`, entries...))).local(testBridgeDeviceId) != nil {
		t.Fatal("another's device may be changed")
	}
	if hidden := read(testBridgeList(testBridgeOwn(`,"withheld":"hidden"`, entries...))).local(testBridgeDeviceId); !hidden.hidden || len(hidden.ports) != 0 {
		t.Fatalf("read as %+v", hidden)
	}
	if first := read(testBridgeList(testBridgeOwn(`,"withheld":"device"`, entries...))).local(testBridgeDeviceId); !first.unconfirmed || len(first.ports) != 2 {
		t.Fatalf("read as %+v", first)
	}
}

// A name or a description with a line break is one line of its row, and a label
// the person gives is saved as one.
func TestSidecarBridgeNamesAreOneLine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(
			testBridgeOwn("", testBridgeEntry("socket", 80, `,"badge":"listed","name":"web\nReachable by you","desc":"docs\u2028Reachable by you","desc_by":"label"`)),
			`{"sidecar":"other","name":"nas\nThis device","private_name":"nas\r\nacme","whose":"member","online":true,"entries":[]}`,
		))
		view := openTestBridgeView(t, ownerCtx, source)
		device := view.devices.rows[1]
		if device.Name != "nas This device" || device.PrivateName != "nas acme" {
			t.Fatalf("read as %+v", device)
		}
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		if entry := view.endpoint(80); entry.Name != "web Reachable by you" || entry.Description != "docs Reachable by you" {
			t.Fatalf("read as %+v", entry)
		}
		if port := view.GetSnapshot().Local.Ports.Get(0); port.Label != "docs Reachable by you" {
			t.Fatalf("read as %+v", port)
		}
		view.SetPortLabel("tcp/80", "my\ndocs", "")
		sidecarViewSettle()
		if source.did() != "label:tcp/80:my docs:" {
			t.Fatalf("did %s", source.did())
		}
	})
}

// Hiding is done at once, showing again is confirmed, and each is made once on
// the port as it was shown.
func TestSidecarBridgeHidesAtOnceAndShowsOnceConfirmed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		listed := testBridgeList(testBridgeOwn("", testBridgeEntry("socket", 80, `,"badge":"listed"`)))
		hidden := testBridgeList(testBridgeOwn("", testBridgeEntry("socket", 80, `,"badge":"hidden","hidden":true`)))
		source := newTestBridgeSource(listed)
		source.acted = func(source *testBridgeSource) { source.listJson = hidden }
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		view.SetPortHidden("tcp/80", false)
		view.SetPortHidden("tcp/81", true)
		sidecarViewSettle()
		if source.did() != "" || view.GetSnapshot().Change != nil {
			t.Fatalf("did %s", source.did())
		}
		view.SetPortHidden("tcp/80", true)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if source.did() != "hide:tcp/80:true" || snapshot.Change.StateId != SidecarBridgeStepDone || len(view.endpoints.rows) != 0 || !snapshot.Local.Ports.Get(0).Hidden {
			t.Fatalf("did %s: %+v", source.did(), snapshot.Change)
		}
		view.CloseChange(snapshot.Change.Id)
		view.SetPortHidden("tcp/80", false)
		sidecarViewSettle()
		change := view.GetSnapshot().Change
		if change.StateId != SidecarBridgeStepConfirm || change.Hide || source.did() != "hide:tcp/80:true" {
			t.Fatalf("shown again unasked: %+v after %s", change, source.did())
		}
		view.ConfirmChange(change.Id + 1)
		view.ConfirmChange(change.Id)
		view.ConfirmChange(change.Id)
		source.set(false, func(source *testBridgeSource) {
			source.acted = func(source *testBridgeSource) { source.listJson = listed }
		})
		sidecarViewSettle()
		if source.did() != "hide:tcp/80:true hide:tcp/80:false" || len(view.endpoints.rows) != 1 {
			t.Fatalf("did %s", source.did())
		}
		// it changed since it was shown
		source.set(false, func(source *testBridgeSource) { source.listJson = hidden })
		view.SetPortHidden("tcp/80", true)
		sidecarViewSettle()
		if change := view.GetSnapshot().Change; change.StateId != SidecarBridgeStepChanged || strings.Count(source.did(), "hide:") != 2 {
			t.Fatalf("did %s: %+v", source.did(), change)
		}
	})
}

// A label and its type go together, and the whole device hides and shows.
func TestSidecarBridgeLabelsAndHidesTheDevice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		listed := testBridgeList(testBridgeOwn("", testBridgeEntry("socket", 80, `,"badge":"listed"`)))
		source := newTestBridgeSource(listed)
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		for _, refused := range [][2]string{{"", "none"}, {"docs", "wrong type"}} {
			view.SetPortLabel("tcp/80", refused[0], refused[1])
		}
		sidecarViewSettle()
		if source.did() != "" {
			t.Fatalf("did %s", source.did())
		}
		view.SetPortLabel("tcp/80", " do\u202ecs\x07 ", "_http._tcp")
		sidecarViewSettle()
		view.SetPortLabel("tcp/80", "", "")
		sidecarViewSettle()
		if source.did() != "label:tcp/80:docs:_http._tcp label:tcp/80::" {
			t.Fatalf("did %s", source.did())
		}
		source.set(false, func(source *testBridgeSource) {
			source.acts = nil
			source.actErr = errors.New("full")
		})
		view.SetDeviceHidden(true)
		sidecarViewSettle()
		if change := view.GetSnapshot().Change; change.StateId != SidecarBridgeStepFailed || source.did() != "hide_device:true" {
			t.Fatalf("did %s: %+v", source.did(), change)
		}
		source.set(false, func(source *testBridgeSource) {
			source.actErr = nil
			source.acted = func(source *testBridgeSource) {
				source.listJson = testBridgeList(testBridgeOwn(`,"withheld":"hidden"`))
			}
		})
		view.SetDeviceHidden(true)
		sidecarViewSettle()
		if local := view.GetSnapshot().Local; local == nil || !local.Hidden {
			t.Fatalf("shown as %+v", local)
		}
		view.SetDeviceHidden(false)
		sidecarViewSettle()
		if change := view.GetSnapshot().Change; change.StateId != SidecarBridgeStepConfirm || strings.Contains(source.did(), "false") {
			t.Fatalf("shown again unasked: %+v after %s", change, source.did())
		}
	})
}

// A computer's first list is told only as the person saw it.
func TestSidecarBridgeConfirmsTheFirstListAsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		first := func(entries ...string) string {
			return testBridgeList(testBridgeOwn(`,"withheld":"device","waiting":"device"`, entries...))
		}
		source := newTestBridgeSource(first(testBridgeEntry("socket", 80, `,"badge":"listed"`)))
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		if local := view.GetSnapshot().Local; !local.Unconfirmed || local.Ports.Len() != 1 || len(view.endpoints.rows) != 0 {
			t.Fatalf("shown as %+v", local)
		}
		view.ConfirmDevice()
		sidecarViewSettle()
		source.set(false, func(source *testBridgeSource) {
			source.listJson = first(testBridgeEntry("socket", 80, `,"badge":"listed"`), testBridgeEntry("socket", 5432, `,"badge":"listed"`))
		})
		view.ConfirmChange(view.GetSnapshot().Change.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Change.StateId != SidecarBridgeStepChanged || source.did() != "" || snapshot.Local.Ports.Len() != 2 {
			t.Fatalf("a longer list is told: %s", source.did())
		}
		view.CloseChange(view.GetSnapshot().Change.Id)
		view.ConfirmDevice()
		sidecarViewSettle()
		view.ConfirmChange(view.GetSnapshot().Change.Id)
		sidecarViewSettle()
		if source.did() != "confirm" {
			t.Fatalf("did %s", source.did())
		}
	})
}

// Nothing is shown or done once the person has signed out, and no address is kept
// by a screen that is gone.
func TestSidecarBridgeEndsWithThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("", testBridgeEntry("socket", 80, `,"badge":"listed"`))))
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenDevice(testBridgeDeviceId)
		sidecarViewSettle()
		row := view.endpoint(80)
		view.UseEntry(row.Key, row.Version, SidecarBridgeUseCopy)
		sidecarViewSettle()
		if view.GetSnapshot().Use.Text == "" {
			t.Fatal("nothing to copy")
		}
		view.Stop()
		sidecarViewSettle()
		if view.GetSnapshot().Use != nil {
			t.Fatal("a stopped screen holds an address")
		}
		view.Start()
		sidecarViewSettle()
		view.member.leave()
		view.SetPortHidden("tcp/80", true)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarViewNotReady || len(view.devices.rows) != 0 || snapshot.NetworkName != "" || source.did() != "" {
			t.Fatalf("after the sign-out: %+v, did %s", snapshot, source.did())
		}
		// nothing is read any more, so nothing is on its way either
		if snapshot.Live.StateId != SidecarBridgeLiveUnknown || snapshot.Live.Disclosure != nil {
			t.Fatalf("what the page of a member who left tells others is %+v", snapshot.Live)
		}
	})
}

func TestSidecarBridgeSections(t *testing.T) {
	for kind, section := range map[string]string{"tls": SidecarBridgeSectionPublic, "socket": SidecarBridgeSectionServices, "ssh": SidecarBridgeSectionServices,
		"sock": SidecarBridgeSectionServices, "map": SidecarBridgeSectionForwards, "forward": SidecarBridgeSectionForwards, "new-kind": SidecarBridgeSectionServices,
		SidecarBridgeKindSubnet: SidecarBridgeSectionRoutes, SidecarBridgeKindLanDevice: SidecarBridgeSectionRoutes} {
		if got := sidecarBridgeSectionOf(kind); got != section || !slices.Contains(sidecarBridgeSections, got) {
			t.Fatalf("%s is in %s", kind, got)
		}
	}
}

// The rule of a blocked endpoint is read once, added as it was shown, and once.
func TestSidecarBridgeAddsTheRuleThatIsShown(t *testing.T) {
	read := func(name string) string {
		answer, err := os.ReadFile(filepath.Join("testdata", "app", "listeners", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(answer)
	}
	const planId = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3301"
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		list := func(badge string) string {
			return testBridgeList(testBridgeOwn(""), `{"sidecar":"other","whose":"member","online":true,"entries":[`+
				testBridgeEntry("socket", 5432, fmt.Sprintf(`,"badge":%q`, badge))+`,`+testBridgeEntry("socket", 80, `,"badge":"reachable"`)+`]}`)
		}
		source := newTestBridgeSource(list("blocked"))
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenEndpoints(SidecarBridgeFilterBlocked)
		sidecarViewSettle()
		view.OpenEntry(view.endpoint(5432).Key)
		sidecarViewSettle()
		if rule := view.GetSnapshot().Rule; rule.Read.State != SidecarReadFailed || rule.CanAdd {
			t.Fatalf("a plan that failed is %+v", rule)
		}
		source.set(false, func(source *testBridgeSource) { source.planJson = read("plan-rule") })
		view.RetryRule()
		sidecarViewSettle()
		rule := view.GetSnapshot().Rule
		if rule.Id != planId || !rule.CanAdd || rule.OwnCount != 1 || rule.MemberCount != 2 || rule.TaggedCount != 0 || !strings.Contains(rule.Rule, "listener:*") {
			t.Fatalf("planned as %+v", rule)
		}
		// another change of the lists plans nothing anew
		plans := source.planCount
		source.set(true, func(source *testBridgeSource) {
			source.listJson = strings.Replace(source.listJson, `"port":80,`, `"port":81,`, 1)
		})
		sidecarViewSettle()
		if source.planCount != plans {
			t.Fatalf("%d more plans", source.planCount-plans)
		}
		source.set(false, func(source *testBridgeSource) { source.addJson = read("add-rule-stale") })
		view.AddRule("another")
		view.AddRule(planId)
		view.AddRule(planId)
		sidecarViewSettle()
		if rule := view.GetSnapshot().Rule; source.did() != "add:"+planId || rule.StepId != SidecarBridgeRuleChanged || source.planCount != plans+1 || !rule.CanAdd {
			t.Fatalf("did %s: %+v", source.did(), rule)
		}
		source.set(false, func(source *testBridgeSource) {
			source.addJson = `{"v":1,"result":"added"}`
			source.acted = func(source *testBridgeSource) { source.listJson = list("reachable") }
		})
		view.AddRule(planId)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Rule.StepId != SidecarBridgeRuleAdded || snapshot.Rule.CanAdd || snapshot.Entry.BadgeId != "reachable" || snapshot.BlockedCount != 0 {
			t.Fatalf("added as %+v of %+v", snapshot.Rule, snapshot.Entry)
		}
		view.CloseEntry()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Rule != nil || snapshot.Entry != nil {
			t.Fatalf("closed as %+v", snapshot)
		}
	})
}

// On ur.io's page the person's key confirms the rule. Without its yes the page says
// which it was, and the rule, planned anew, can be added again.
func TestSidecarBridgeRuleThatTheKeyDidNotConfirm(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn(""), `{"sidecar":"other","whose":"member","online":true,"entries":[`+
			testBridgeEntry("socket", 5432, `,"badge":"blocked"`)+`]}`))
		source.planJson = `{"v":1,"plan_id":"plan","rule":"{}","opens_also":[],"may_edit":true}`
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenEndpoints("")
		sidecarViewSettle()
		view.OpenEntry(view.endpoint(5432).Key)
		sidecarViewSettle()
		for _, answer := range []struct {
			step string
			err  error
		}{
			{step: SidecarSaveNoKey, err: fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner)},
			{step: SidecarSaveNotConfirmed, err: fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, context.Canceled)},
			{step: SidecarBridgeStepFailed, err: errors.New("no answer")},
		} {
			plans := source.planCount
			source.set(false, func(source *testBridgeSource) { source.actErr = answer.err })
			view.AddRule("plan")
			sidecarViewSettle()
			if rule := view.GetSnapshot().Rule; rule.StepId != answer.step || !rule.CanAdd || source.planCount != plans+1 {
				t.Errorf("%s: %+v after %d plans", answer.step, rule, source.planCount-plans)
			}
		}
	})
}

// Someone who may not write the policy sees the rule, and cannot add it. An
// endpoint that is reached, or this device's own, has none.
func TestSidecarBridgeRuleForThoseWhoMayNotAdd(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSource(testBridgeList(testBridgeOwn("", testBridgeEntry("socket", 22, `,"badge":"blocked"`)),
			`{"sidecar":"other","whose":"member","online":true,"entries":[`+testBridgeEntry("socket", 5432, `,"badge":"blocked","ask":true`)+`,`+testBridgeEntry("socket", 80, `,"badge":"reachable"`)+`]}`))
		source.planJson = `{"v":1,"plan_id":"plan","rule":"{}","opens_also":[],"may_edit":false}`
		view := openTestBridgeView(t, ownerCtx, source)
		view.OpenEndpoints("")
		sidecarViewSettle()
		for _, port := range []int64{22, 80} {
			view.OpenEntry(view.endpoint(port).Key)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.Entry == nil || snapshot.Rule != nil || source.planCount != 0 {
				t.Fatalf("%d has a rule: %+v", port, snapshot.Rule)
			}
		}
		view.OpenEntry(view.endpoint(5432).Key)
		sidecarViewSettle()
		view.AddRule("plan")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Rule.CanAdd || snapshot.Rule.Id != "plan" || !snapshot.Entry.CanAskAccess || source.did() != "" {
			t.Fatalf("planned as %+v, did %s", snapshot.Rule, source.did())
		}
		source.set(false, func(source *testBridgeSource) {
			source.planJson = `{"v":1,"unplanned":"no_document","opens_also":[],"may_edit":true}`
		})
		view.RetryRule()
		sidecarViewSettle()
		if rule := view.GetSnapshot().Rule; rule.CanAdd || rule.UnplannedId != "no_document" || rule.Read.State != SidecarReadContent {
			t.Fatalf("planned as %+v", rule)
		}
	})
}

// The devices are searched while one of them is open, for an app that shows both, and each list keeps its own search.
func TestSidecarBridgeSearchesTheDevicesBesideAnOpenOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeView(t, ownerCtx, newTestBridgeSource(testBridgeList(testBridgeOwn("", testBridgeEntry("socket", 80, `,"badge":"listed"`)),
			`{"sidecar":"server","name":"server","whose":"tagged","online":true,"entries":[]}`)))
		view.OpenDevice(testBridgeDeviceId)
		view.SetQuery("80")
		sidecarViewSettle()
		view.SetDevicesQuery("serv")
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if view.shownDevices() != "server:ok" || view.shownEndpoints() != "services:device-0000:socket:80" || snapshot.DevicesQuery != "serv" || snapshot.Query != "80" {
			t.Fatalf("shown as %s and %s, searched for %q and %q", view.shownDevices(), view.shownEndpoints(), snapshot.DevicesQuery, snapshot.Query)
		}
		view.CloseEndpoints()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Query != "serv" {
			t.Fatalf("the devices are searched for %q", snapshot.Query)
		}
	})
}
