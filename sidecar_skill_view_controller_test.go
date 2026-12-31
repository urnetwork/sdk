//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	testSkillAgent   = "e8938d69-a625-4151-b6bd-935ead92745f"
	testSkillSession = "f68facee-23bb-4120-84a7-354b13bcfd15"
)

var (
	testSkillPin    = strings.Repeat("a", 40)
	testSkillNext   = strings.Repeat("b", 40)
	testSkillDigest = strings.Repeat("d", 64)
	testSkillTree   = strings.Repeat("\x01", 32)
)

// The core of the skill screens. Safe for concurrent use.
type testSkillSource struct {
	stateLock sync.Mutex
	left      bool
	// whether it can be installed. The release's skills have no price then
	installs string
	// the price list can't be read: the skills have no price, and there is no review
	pricesUnread bool

	// the release has the skill, and the import is of it
	official  bool
	installed bool
	// the files at the source now
	commit string
	// of the import
	snapshot  string
	enclave   string
	phase     string
	spent     int64
	live      map[string]any
	afterLive map[string]any
	// what is answered in place of the core's own; nil for that
	changeReview  func(review map[string]any)
	changeOffer   func(offer map[string]any)
	changeUpdate  func(update map[string]any)
	featuredErr   error
	detectErr     error
	updateErr     error
	answer        map[string]any
	afterControl  func(source *testSkillSource)
	actErr        error
	reason        string
	digest        string
	warningErr    error
	items         []any
	noticeVersion int64
	accepted      map[string]int64

	counts  map[string]int
	detects []sidecarJsonObject
	writes  []sidecarJsonObject
	talks   []sidecarJsonObject
}

func newTestSkillSource() *testSkillSource {
	return &testSkillSource{
		official: true, commit: testSkillPin, snapshot: "snapshot", enclave: "one", phase: "ready", spent: 2, reason: "Moved", digest: testSkillDigest,
		noticeVersion: 1, accepted: map[string]int64{}, counts: map[string]int{}, items: []any{},
	}
}

func (self *testSkillSource) set(set func(source *testSkillSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	set(self)
}

func (self *testSkillSource) acceptAll() *testSkillSource {
	self.accepted["import:enclave"] = 1
	self.accepted["enclave:hippius"] = 1
	return self
}

func (self *testSkillSource) count(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

func (self *testSkillSource) written() []sidecarJsonObject {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.writes)
}

func testSkillReference(name string, commit string) map[string]any {
	return map[string]any{
		"name": name, "task": "build", "values": map[string]any{
			"source": "https://github.com/test/sample", "commit": commit, "tree_sha256": base64.StdEncoding.EncodeToString([]byte(testSkillTree)),
			"formats": []string{"skill"}, "harness": "claude", "model": "test", "size": "cpu-2", "repo": "ask", "egress": "default",
			"opaque_new": json.Number("9007199254740993"), "idle_stop": 30, "budget_month": int64(20000000000),
		},
	}
}

func (self *testSkillSource) known() map[string]any {
	reference := testSkillReference("sample", testSkillPin)
	reference["enclave"], reference["snapshot"] = self.enclave, self.snapshot
	if self.official {
		reference["values"].(map[string]any)["featured"] = map[string]any{"name": "sample", "release": "r1", "sha256": "pin"}
	}
	return reference
}

func (self *testSkillSource) offer() map[string]any {
	offer := map[string]any{"provider": "hippius", "label": "AP", "price_per_hour": 120000000, "model_price": map[string]any{
		"model": "test", "input_nano_usd_per_million": 800100, "output_nano_usd_per_million": 2023143, "cached_input_nano_usd_per_million": 100000,
	}}
	if self.changeOffer != nil {
		self.changeOffer(offer)
	}
	return offer
}

func (self *testSkillSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func testSkillCard(name string, category string) map[string]any {
	return map[string]any{"price_per_hour": 120000000, "skill": map[string]any{
		"name": name, "repo": "test/" + name, "commit": testSkillPin, "tree_sha256": strings.Repeat("01", 32), "category": category, "date": "2026-12-01",
		"summary": "Check changes", "detail": "A test fixture.", "commands": map[string]string{"/test": "Check a sample"},
		"folders": []any{map[string]any{"path": "skill", "licence": "MIT", "attribution": "Fixture"}}, "harness": "claude", "sites": []string{}, "hosts": []string{},
	}}
}

func (self *testSkillSource) installState(ctx context.Context) (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.installs, nil
}

func (self *testSkillSource) featured(ctx context.Context) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["featured"] += 1
	if self.featuredErr != nil {
		return nil, self.featuredErr
	}
	cards := []any{}
	if self.official {
		card := testSkillCard("sample", "Engineering")
		card["skill"].(map[string]any)["commit"] = self.commit
		cards = append(cards, testSkillCard("invoices", "Business and writing"), card)
	}
	if self.installs != "" {
		for _, card := range cards {
			card.(map[string]any)["price_per_hour"] = 0
		}
	}
	if self.pricesUnread {
		for _, card := range cards {
			card.(map[string]any)["price_per_hour"], card.(map[string]any)["price_unread"] = 0, true
		}
	}
	return json.Marshal(cards)
}

func (self *testSkillSource) importNow() map[string]any {
	row := map[string]any{"phase": self.phase, "month_spent_nano_usd": self.spent, "reference": self.known()}
	if self.live != nil {
		row["live"] = self.live
	}
	return row
}

func (self *testSkillSource) installedAnswer() ([]byte, error) {
	self.counts["installed"] += 1
	if !self.installed {
		return []byte("null"), nil
	}
	return json.Marshal([]any{self.importNow()})
}

func (self *testSkillSource) warning(ctx context.Context, name string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["warning"] += 1
	if self.warningErr != nil {
		return nil, self.warningErr
	}
	if self.reason == "" {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any{"commit": testSkillPin, "digest": self.digest, "withdrawal": map[string]any{
		"name": "sample", "code": "ownership", "reason": self.reason, "advice": "Review it", "date": "2026-12-01", "commits": []string{testSkillPin},
	}})
}

func (self *testSkillSource) detect(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	object := newSidecarJsonObject(request)
	self.detects = append(self.detects, object)
	if self.detectErr != nil {
		return nil, self.detectErr
	}
	name := "sample"
	if chosen, ok := object.object("options").text("name"); ok {
		name = chosen
	}
	reference := testSkillReference(name, self.commit)
	if self.official && !object.has("copy") {
		reference["values"].(map[string]any)["featured"] = map[string]any{"name": "sample", "release": "r1", "sha256": "pin"}
	}
	on := []string{}
	items := []any{}
	for _, held := range self.items {
		item := maps.Clone(held.(map[string]any))
		if enabled, ok := testSkillChoice(object, item["path"].(string)); ok {
			item["enabled"] = enabled
		}
		if item["enabled"] == true {
			on = append(on, item["path"].(string))
		}
		items = append(items, item)
	}
	if 0 < len(on) {
		reference["values"].(map[string]any)["on"] = on
	}
	review := map[string]any{"reference": reference, "offer": self.offer(), "items": items, "notices": []string{"No telemetry switch."}, "setup_host_reasons": map[string]string{"pypi.org": "packages"}}
	if self.changeReview != nil {
		self.changeReview(review)
	}
	return json.Marshal(review)
}

func testSkillChoice(request sidecarJsonObject, path string) (enabled bool, ok bool) {
	items := request.object("options").object("items")
	return items.flag(path), items.has(path)
}

func (self *testSkillSource) close() {}

func (self *testSkillSource) file(ctx context.Context, path string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	review := map[string]any{
		"file_kind": "import", "review_id": "", "trusted": false, "name": "sample", "sha256": testSkillDigest,
		"reference": testSkillReference("sample", testSkillPin), "offer": self.offer(), "items": []any{},
	}
	if self.changeReview != nil {
		self.changeReview(review)
	}
	return json.Marshal(review)
}

func (self *testSkillSource) write(request []byte) error {
	self.writes = append(self.writes, newSidecarJsonObject(request))
	return self.actErr
}

func (self *testSkillSource) get(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := self.write(request); err != nil {
		return nil, err
	}
	if self.answer != nil {
		return json.Marshal(self.answer)
	}
	return []byte(`{"phase":"approval","month_spent_nano_usd":0}`), nil
}

func (self *testSkillSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	texts := []*SidecarDisclosureText{}
	for _, id := range ids {
		texts = append(texts, &SidecarDisclosureText{
			Version: 1, Id: id, TextVersion: self.noticeVersion, TextRevision: 1, Locale: "en", Summary: "Read before use of " + id,
			Exposed: NewStringList(), Private: NewStringList(), Asks: true, Covered: self.accepted[id] == self.noticeVersion,
		})
	}
	return texts
}

func (self *testSkillSource) acknowledge(ctx context.Context, disclosureId string, version int64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if version != self.noticeVersion {
		return errSidecarReview
	}
	self.accepted[disclosureId] = version
	return nil
}

func (self *testSkillSource) reviewUpdate(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.updateErr != nil {
		return nil, self.updateErr
	}
	after := testSkillReference("sample", testSkillNext)
	after["values"].(map[string]any)["update_of"] = testSkillPin
	after["values"].(map[string]any)["egress"] = "all"
	update := map[string]any{
		"before": self.known(), "after": map[string]any{"reference": after, "offer": self.offer()}, "digest": self.digest, "needs_licence_review": true,
		"files": []any{
			map[string]any{"path": "LICENSE", "area": "file", "before": "a", "after": "b"},
			map[string]any{"path": "setup.sh", "area": "setup", "after": "b"},
		},
		"licences": []any{map[string]any{"folder": "skills", "before": "MIT", "after": "Apache-2.0"}},
		"commits":  []any{map[string]any{"commit": testSkillNext, "date": "2026-12-02", "author": "A", "message": "Change"}},
	}
	if path, ok := newSidecarJsonObject(request).text("path"); ok {
		update["file"] = map[string]any{"path": path, "binary": false, "before": "old\nsame\n", "after": "new\nsame\n"}
	}
	if self.changeUpdate != nil {
		self.changeUpdate(update)
	}
	return json.Marshal(update)
}

func (self *testSkillSource) update(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := self.write(request); err != nil {
		return nil, err
	}
	after := testSkillReference("sample", testSkillNext)
	after["values"].(map[string]any)["update_of"] = testSkillPin
	after["values"].(map[string]any)["egress"] = "all"
	after["enclave"], after["snapshot"] = "two", "snapshot"
	return json.Marshal(map[string]any{"phase": "ready", "month_spent_nano_usd": 1, "reference": after})
}

func (self *testSkillSource) reviewRemoval(ctx context.Context, name string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return json.Marshal(map[string]any{"name": "sample", "commit": testSkillPin, "enclave": "one", "digest": self.digest})
}

func (self *testSkillSource) remove(ctx context.Context, request []byte) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.write(request)
}

func (self *testSkillSource) keep(ctx context.Context, request []byte) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.write(request)
}

func (self *testSkillSource) control(ctx context.Context, request []byte) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := self.write(request); err != nil {
		return nil, err
	}
	answer, err := json.Marshal(self.answer)
	if self.afterControl != nil {
		self.afterControl(self)
	}
	return answer, err
}

func (self *testSkillSource) talk(ctx context.Context, request []byte) (*sidecarSkillTalk, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.talks = append(self.talks, newSidecarJsonObject(request))
	return &sidecarSkillTalk{agentId: testSkillAgent, harnessId: "enclave:check", runId: "run"}, nil
}

// The source as each controller asks for the imports.
type testSkillInstalledSource struct {
	*testSkillSource
}

func (self testSkillInstalledSource) installed(ctx context.Context, name string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.installedAnswer()
}

func testSkillAction(act string) map[string]any {
	return map[string]any{"action": act, "review": testSkillDigest}
}

func testSkillPull() map[string]any {
	return map[string]any{
		"repository": "test/sample", "target": "main", "base": "aa", "branch": "fix", "new_head": "bb", "commits": []string{"bb"}, "files": []string{"test.txt"},
		"title": "Fix", "body": "Verified", "commit_messages": []string{"Review"},
	}
}

func testSkillBudget(limit int64, spent int64, period string) map[string]any {
	return map[string]any{"limit_nano_usd": limit, "spent_nano_usd": spent, "period": period}
}

func (self *testSkillSource) atLimit() *testSkillSource {
	self.installed, self.phase, self.spent = true, "stopped", 20
	self.live = map[string]any{"talk": false, "budget": testSkillBudget(20, 20, "2026-12"), "actions": []any{testSkillAction("raise")}}
	return self
}

// Answers a raise, and has the import say after it what the core would.
func (self *testSkillSource) answerRaise(outcome string, limit int64) {
	self.answer = map[string]any{"phase": self.phase, "month_spent_nano_usd": self.spent, "reference": self.known(), "live": map[string]any{
		"talk": false, "budget": testSkillBudget(limit, self.spent, "2026-12"), "raise_outcome": outcome,
	}}
	self.afterControl = func(source *testSkillSource) {
		source.live = map[string]any{"talk": false, "budget": testSkillBudget(limit, source.spent, "2026-12")}
	}
}

func (self *testSkillSource) withSession() *testSkillSource {
	self.installed, self.phase = true, "running"
	self.live = map[string]any{
		"talk": true, "talk_session": testSkillSession, "talk_review": testSkillDigest, "price_per_hour": 12345,
		"commands": map[string]string{"/check": "Check work"}, "actions": []any{testSkillAction("stop")},
	}
	return self
}

type testSkillGetApp struct {
	*sidecarTestApp[SidecarSkillGetSnapshot]
	vc *SidecarSkillGetViewController
}

func newTestSkillGetApp(t *testing.T, ownerCtx context.Context, source *testSkillSource, target sidecarSkillGetTarget) *testSkillGetApp {
	t.Helper()
	vc := newSidecarSkillGetViewController(ownerCtx, testSkillInstalledSource{source}, target, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
	self := &testSkillGetApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarSkillGetSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarSkillGetSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarSkillGetSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testSkillGetApp) SkillGetChanged() {
	self.changed()
}

func (self *testSkillGetApp) settle() *SidecarSkillGetSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func (self *testSkillGetApp) open() *SidecarSkillGetSnapshot {
	self.t.Helper()
	self.vc.Start()
	self.settle()
	self.vc.Review()
	return self.settle()
}

// Accepts all a review asks, and acts on it.
func (self *testSkillGetApp) take(snapshot *SidecarSkillGetSnapshot) *SidecarSkillGetSnapshot {
	self.t.Helper()
	for _, ask := range snapshot.Review.Asks.getAll() {
		self.vc.Accept(snapshot.Review.Version, ask.Key, true)
	}
	self.vc.Get(snapshot.Review.Version)
	return self.settle()
}

var testSkillFeatured = sidecarSkillGetTarget{name: "sample", isFeatured: true}

func TestSkillFirstUseShowsBothNoticesApartFromTheAct(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		app := newTestSkillGetApp(t, ownerCtx, source, testSkillFeatured)
		defer app.vc.Close()
		app.vc.Start()
		first := app.settle()
		connect.AssertEqual(t, "sample", first.Skill.Name)
		connect.AssertEqual(t, true, first.Preview == nil)
		connect.AssertEqual(t, 0, len(source.detects))
		connect.AssertEqual(t, true, first.Review.CanReview)

		app.vc.Review()
		shown := app.settle()
		connect.AssertEqual(t, 2, shown.Review.Asks.Len())
		connect.AssertEqual(t, SidecarReviewAskImport, shown.Review.Asks.Get(0).Kind)
		connect.AssertEqual(t, "Read before use of enclave:hippius", shown.Review.Asks.Get(1).Disclosure.Summary)
		connect.AssertEqual(t, false, shown.Review.CanAct)
		connect.AssertEqual(t, 0, shown.Fields.Len())
		// neither the act nor one of the two is enough
		app.vc.Get(shown.Review.Version)
		app.vc.Accept(shown.Review.Version, shown.Review.Asks.Get(0).Key, true)
		app.vc.Get(shown.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.written()))
		connect.AssertEqual(t, 0, len(source.accepted))

		done := app.take(shown)
		connect.AssertEqual(t, SidecarReviewStageDone, done.Review.Stage)
		connect.AssertEqual(t, SidecarSkillPhaseApproval, done.Receipt.Phase)
		connect.AssertEqual(t, map[string]int64{"import:enclave": 1, "enclave:hippius": 1}, source.accepted)
		app.vc.Get(shown.Review.Version)
		app.settle()
		connect.AssertEqual(t, 1, len(source.written()))
		request := source.written()[0]
		connect.AssertEqual(t, true, request.only("reference", "offer"))
		price, _ := request.object("offer").count("price_per_hour")
		connect.AssertEqual(t, int64(120000000), price)
		// a field this version does not know goes back to the last digit
		connect.AssertEqual(t, "9007199254740993", string(request.object("reference").object("values")["opaque_new"]))
	})
}

func TestSkillOfAnotherPriceNoticeOrMemberIsNotTaken(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		source.changeOffer = func(offer map[string]any) { offer["price_per_hour"] = 900000000 }
		app := newTestSkillGetApp(t, ownerCtx, source, testSkillFeatured)
		defer app.vc.Close()
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.open().Review.Problem)

		// a price that is not whole, or is not of the model it runs
		for _, change := range []func(offer map[string]any){
			func(offer map[string]any) { delete(offer, "model_price") },
			func(offer map[string]any) { offer["model_price"].(map[string]any)["input_nano_usd_per_million"] = 0 },
			func(offer map[string]any) {
				offer["model_price"].(map[string]any)["cached_input_nano_usd_per_million"] = 800101
			},
			func(offer map[string]any) { offer["model_price"].(map[string]any)["model"] = "different" },
		} {
			source.set(func(source *testSkillSource) { source.changeOffer = change })
			app.vc.Review()
			connect.AssertEqual(t, SidecarReviewProblemRefused, app.settle().Review.Problem)
		}

		// the notice moved between the reading and the act
		source.set(func(source *testSkillSource) { source.changeOffer = nil })
		app.vc.Review()
		shown := app.settle()
		source.set(func(source *testSkillSource) { source.noticeVersion = 2 })
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.take(shown).Review.Problem)
		connect.AssertEqual(t, 0, len(source.accepted))

		app.vc.Review()
		shown = app.settle()
		source.set(func(source *testSkillSource) { source.left = true })
		app.take(shown)
		connect.AssertEqual(t, 0, len(source.written()))
	})
}

func TestSkillLinkIsNoSkillOfTheRelease(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		app := newTestSkillGetApp(t, ownerCtx, source, sidecarSkillGetTarget{link: "test/sample"})
		defer app.vc.Close()
		app.vc.Start()
		// a link that was given is read at once, and one that says it is the release's is refused
		connect.AssertEqual(t, SidecarReviewProblemRefused, app.settle().Review.Problem)
		source.set(func(source *testSkillSource) { source.official = false })
		app.vc.Review()
		shown := app.settle()
		connect.AssertEqual(t, "https://github.com/test/sample", shown.Preview.Values.Source)
		connect.AssertEqual(t, "pypi.org", shown.Preview.SetupSites.Get(0).Name)
		connect.AssertEqual(t, true, shown.Review.CanAct)

		app.vc.SetLink("test/another\u202e")
		typed := app.settle()
		connect.AssertEqual(t, false, typed.LinkFits)
		connect.AssertEqual(t, false, typed.Review.CanReview)
		connect.AssertEqual(t, true, typed.Preview == nil)
		app.vc.Get(shown.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.written()))
	})
}

func testSkillItem(path string, kind string, name string, enabled bool) map[string]any {
	return map[string]any{"path": path, "kind": kind, "name": name, "folder": ".", "enabled": enabled, "blocked": false}
}

// Switches change a draft and read nothing; one review checks them together.
func TestSkillSwitchesAreReviewedTogether(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		source.official = false
		source.items = []any{
			testSkillItem("a/one", "skill", "one", true), testSkillItem("b/one", "skill", "one", false), testSkillItem("hooks.json", "hooks", "hooks", false),
			map[string]any{"path": "mcp:x", "kind": "server", "name": "x", "folder": ".", "enabled": false, "blocked": true, "reason": "No server here"},
		}
		app := newTestSkillGetApp(t, ownerCtx, source, sidecarSkillGetTarget{link: "test/sample"})
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, 4, shown.Preview.ItemCount)
		// what runs by itself is first
		connect.AssertEqual(t, "hooks", shown.Preview.Groups.Get(0).Kind)
		connect.AssertEqual(t, "a/one", shown.Preview.Groups.Get(2).Items.Get(1).SwapKey)

		app.vc.SetItem("mcp:x", true)
		app.vc.SetItem("b/one", true)
		app.vc.SetItem("hooks.json", true)
		drafted := app.settle()
		connect.AssertEqual(t, 1, len(source.detects))
		connect.AssertEqual(t, true, drafted.Changed)
		connect.AssertEqual(t, false, drafted.Review.CanAct)
		connect.AssertEqual(t, false, drafted.Preview.item("a/one").Enabled)
		connect.AssertEqual(t, false, drafted.Preview.item("mcp:x").Enabled)
		app.vc.Get(shown.Review.Version)

		app.vc.Review()
		reviewed := app.settle()
		connect.AssertEqual(t, 2, len(source.detects))
		connect.AssertEqual(t, false, reviewed.Changed)
		connect.AssertEqual(t, true, reviewed.Review.CanAct)
		connect.AssertEqual(t, `{"items":{"a/one":false,"b/one":true,"hooks.json":true}}`, string(source.detects[1]["options"]))

		// the core that turns on something else is not believed
		app.vc.SetItem("hooks.json", false)
		source.set(func(source *testSkillSource) {
			source.changeReview = func(review map[string]any) {
				review["items"] = []any{testSkillItem("a/one", "skill", "one", false), testSkillItem("b/one", "skill", "one", true), testSkillItem("hooks.json", "hooks", "hooks", true)}
			}
		})
		app.vc.Review()
		refused := app.settle()
		connect.AssertEqual(t, SidecarReviewProblemRefused, refused.Review.Problem)
		connect.AssertEqual(t, true, refused.Preview != nil)

		// other files at the source: what was chosen is not of them
		source.set(func(source *testSkillSource) {
			source.changeReview = nil
			source.commit = testSkillNext
		})
		app.vc.Review()
		moved := app.settle()
		connect.AssertEqual(t, SidecarReviewProblemRefused, moved.Review.Problem)
		connect.AssertEqual(t, true, moved.Preview == nil)
		app.vc.Review()
		connect.AssertEqual(t, testSkillNext, app.settle().Preview.Values.Commit)
		connect.AssertEqual(t, false, source.detects[len(source.detects)-1].has("options"))
		connect.AssertEqual(t, 0, len(source.written()))
	})
}

func TestSkillValuesAreCheckedAsTheyAreTyped(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		source.official = false
		app := newTestSkillGetApp(t, ownerCtx, source, sidecarSkillGetTarget{link: "test/sample"})
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		for _, one := range []struct {
			key  string
			text string
			fits bool
		}{
			{SidecarSkillFieldName, "-mine", false}, {SidecarSkillFieldName, strings.Repeat("a", 33), false}, {SidecarSkillFieldName, "mine-2", true},
			{SidecarSkillFieldHarness, "other", false}, {SidecarSkillFieldHarness, "codex", true},
			{SidecarSkillFieldModel, "", false}, {SidecarSkillFieldModel, "a b\u202e", false}, {SidecarSkillFieldModel, "test", true},
			{SidecarSkillFieldEnv, "KEY", false}, {SidecarSkillFieldEnv, "A=1\nA=2", false}, {SidecarSkillFieldEnv, "A=1\n\nB=x=y", true},
			{SidecarSkillFieldIdleStop, "0", false}, {SidecarSkillFieldIdleStop, "-1", false}, {SidecarSkillFieldIdleStop, "15", true},
			{SidecarSkillFieldSetupMinutes, "0", false}, {SidecarSkillFieldSetupMinutes, "35", true},
			{SidecarSkillFieldSetupMinutes, "19", false}, {SidecarSkillFieldSetupMinutes, "61", false}, {SidecarSkillFieldSetupMinutes, "45", true},
			{SidecarSkillFieldBudget, "0", false}, {SidecarSkillFieldBudget, "1,5", false}, {SidecarSkillFieldBudget, "12.5", true},
			{SidecarSkillFieldRuntimeHosts, "a.example\nb.example\n", true},
			{SidecarSkillFieldSize, strings.Repeat("x", 5000), false}, {SidecarSkillFieldSize, "cpu-2", true},
		} {
			app.vc.SetField(one.key, one.text)
			snapshot := app.settle()
			i := slices.IndexFunc(snapshot.Fields.getAll(), func(field *SidecarSkillField) bool { return field.Key == one.key })
			if fits := snapshot.Fields.Get(i).Fits; fits != one.fits || snapshot.Review.CanReview != one.fits {
				t.Errorf("%s %q: fits %t, can review %t", one.key, one.text, fits, snapshot.Review.CanReview)
			}
		}
		app.vc.Review()
		app.settle()
		options := source.detects[len(source.detects)-1].object("options")
		connect.AssertEqual(t, `{"A":"1","B":"x=y"}`, string(options["env"]))
		connect.AssertEqual(t, `["a.example","b.example"]`, string(options["runtime_hosts"]))
		connect.AssertEqual(t, "12500000000", string(options["budget_month"]))
		connect.AssertEqual(t, "15", string(options["idle_stop"]))
		connect.AssertEqual(t, "45", string(options["setup_minutes"]))
	})
}

// Values that name no minutes for the setup have the core's own.
func TestSkillSetupMinutes(t *testing.T) {
	connect.AssertEqual(t, sidecar.DefaultProgramImportSettings().SetupMinutes, uint32(sidecarSkillSetupMinMinutes))
	for _, test := range []struct {
		minutes any
		want    int
		read    bool
	}{{nil, sidecarSkillSetupMinMinutes, true}, {45, 45, true}, {-1, 0, false}, {"45", 0, false}} {
		object := testSkillReference("sample", testSkillPin)
		if test.minutes != nil {
			object["values"].(map[string]any)["setup_minutes"] = test.minutes
		}
		encoded, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		wire := sidecarJsonObject{}
		if err := json.Unmarshal(encoded, &wire); err != nil {
			t.Fatal(err)
		}
		reference, read := newSidecarSkillReference(wire, false)
		if read != test.read || read && reference.values.SetupMinutes != test.want {
			t.Errorf("%v: read %t, %+v", test.minutes, read, reference)
		}
	}
}

func TestSkillCopyInheritsNoNamePermissionOrRelease(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		app := newTestSkillGetApp(t, ownerCtx, source, sidecarSkillGetTarget{name: "sample", isCopy: true, isFeatured: true})
		defer app.vc.Close()
		app.vc.Start()
		form := app.settle()
		connect.AssertEqual(t, "sample", form.CopyOf)
		connect.AssertEqual(t, "20", form.Fields.Get(form.Fields.Len()-1).Text)
		connect.AssertEqual(t, false, form.Review.CanReview)
		// the name of the first is not free
		app.vc.SetField(SidecarSkillFieldName, "sample")
		connect.AssertEqual(t, false, app.settle().Review.CanReview)
		app.vc.SetField(SidecarSkillFieldName, "my-copy")

		// a hook that nobody turned on, and other files
		for _, change := range []func(review map[string]any){
			func(review map[string]any) {
				review["items"] = []any{testSkillItem("hook", "hooks", "h", true)}
				review["reference"].(map[string]any)["values"].(map[string]any)["on"] = []string{"hook"}
			},
			func(review map[string]any) { review["reference"] = testSkillReference("my-copy", testSkillNext) },
			func(review map[string]any) { review["reference"] = testSkillReference("another", testSkillPin) },
		} {
			source.set(func(source *testSkillSource) { source.changeReview = change })
			app.vc.Review()
			refused := app.settle()
			connect.AssertEqual(t, SidecarReviewProblemRefused, refused.Review.Problem)
			// what was typed stands
			connect.AssertEqual(t, "my-copy", refused.Fields.Get(0).Text)
		}
		source.set(func(source *testSkillSource) { source.changeReview = nil })
		app.vc.Review()
		shown := app.settle()
		request := source.detects[len(source.detects)-1]
		connect.AssertEqual(t, "9007199254740993", string(request.object("copy").object("values")["opaque_new"]))
		connect.AssertEqual(t, true, request.object("copy").object("values").has("featured"))
		connect.AssertEqual(t, "my-copy", shown.Preview.Values.Name)
		connect.AssertEqual(t, 0, len(source.written()))
		app.take(shown)
		connect.AssertEqual(t, true, source.written()[0].only("reference", "offer"))
	})
}

func TestSkillFileStaysOnItsPinAndHasNoTrust(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		target := sidecarSkillGetTarget{path: "/tmp/pack.agentx", sha256: testSkillDigest}
		for name, change := range map[string]func(review map[string]any){
			"trusted":      func(review map[string]any) { review["trusted"] = true },
			"a handle":     func(review map[string]any) { review["review_id"] = "generic" },
			"a program":    func(review map[string]any) { review["file_kind"] = "program" },
			"agents":       func(review map[string]any) { review["agents"] = []any{} },
			"another file": func(review map[string]any) { review["sha256"] = strings.Repeat("e", 64) },
			"another name": func(review map[string]any) { review["name"] = "other" },
			"of the release": func(review map[string]any) {
				review["reference"].(map[string]any)["values"].(map[string]any)["featured"] = map[string]any{"name": "sample", "release": "r1", "sha256": "pin"}
			},
		} {
			source := newTestSkillSource().acceptAll()
			source.changeReview = change
			app := newTestSkillGetApp(t, ownerCtx, source, target)
			app.vc.Start()
			if problem := app.settle().Review.Problem; problem != SidecarReviewProblemRefused {
				t.Errorf("%s: %q", name, problem)
			}
			app.vc.Close()
		}
		source := newTestSkillSource().acceptAll()
		app := newTestSkillGetApp(t, ownerCtx, source, target)
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, 0, shown.Fields.Len())
		app.vc.SetField(SidecarSkillFieldName, "other")
		app.take(shown)
		connect.AssertEqual(t, true, source.written()[0].only("reference", "offer"))
	})
}

// An answer about another import is no success, and nothing is sent again.
func TestSkillReceiptIsOfWhatWasReviewed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for name, one := range map[string]struct {
			change func(answer map[string]any)
			stage  string
		}{
			"installed": {func(answer map[string]any) {}, SidecarReviewStageDone},
			"another version": {func(answer map[string]any) {
				answer["reference"].(map[string]any)["values"].(map[string]any)["commit"] = testSkillNext
			}, SidecarReviewStageForm},
			"no machine":      {func(answer map[string]any) { delete(answer["reference"].(map[string]any), "enclave") }, SidecarReviewStageForm},
			"ready with none": {func(answer map[string]any) { delete(answer, "reference") }, SidecarReviewStageForm},
		} {
			source := newTestSkillSource().acceptAll()
			source.answer = map[string]any{"phase": "ready", "month_spent_nano_usd": 0, "reference": source.known()}
			one.change(source.answer)
			app := newTestSkillGetApp(t, ownerCtx, source, testSkillFeatured)
			snapshot := app.take(app.open())
			if snapshot.Review.Stage != one.stage || (snapshot.Receipt != nil) != (one.stage == SidecarReviewStageDone) || len(source.written()) != 1 {
				t.Errorf("%s: %s after %d", name, snapshot.Review.Stage, len(source.written()))
			}
			app.vc.Close()
		}
	})
}

type testSkillImportApp struct {
	*sidecarTestApp[SidecarSkillImportSnapshot]
	vc *SidecarSkillImportViewController
}

func newTestSkillImportApp(t *testing.T, ownerCtx context.Context, source *testSkillSource) *testSkillImportApp {
	t.Helper()
	vc := newSidecarSkillImportViewController(
		ownerCtx, testSkillInstalledSource{source}, "sample", defaultSidecarViewSettings(), defaultSidecarReviewSettings(), defaultSidecarSkillSettings(),
	)
	self := &testSkillImportApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarSkillImportSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarSkillImportSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarSkillImportSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testSkillImportApp) SkillImportChanged() {
	self.changed()
}

func (self *testSkillImportApp) settle() *SidecarSkillImportSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func (self *testSkillImportApp) ask(act string, key string) *SidecarSkillImportSnapshot {
	self.t.Helper()
	self.vc.Refresh()
	self.settle()
	self.vc.Ask(act, key)
	return self.settle()
}

func (self *testSkillImportApp) confirm(snapshot *SidecarSkillImportSnapshot) *SidecarSkillImportSnapshot {
	self.t.Helper()
	for _, ask := range snapshot.Review.Asks.getAll() {
		self.vc.Accept(snapshot.Review.Version, ask.Key, true)
	}
	self.vc.Confirm(snapshot.Review.Version)
	return self.settle()
}

func (self *testSkillImportApp) raise(limit string) *SidecarSkillImportSnapshot {
	self.t.Helper()
	self.ask(SidecarSkillActRaise, "")
	self.vc.SetLimit(limit)
	self.vc.Review()
	return self.settle()
}

func TestSkillImportKeepAndRemoveAreOfThisImportAndReason(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		source.installed = true
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, "Moved", app.settle().Import.Warning.Reason)
		stale := app.ask(SidecarSkillActKeep, "")
		source.set(func(source *testSkillSource) { source.reason = "Another reason" })
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(stale).Review.Problem)
		removal := app.ask(SidecarSkillActRemove, "")
		source.set(func(source *testSkillSource) { source.snapshot = "changed" })
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(removal).Review.Problem)
		connect.AssertEqual(t, 0, len(source.written()))

		source.set(func(source *testSkillSource) { source.snapshot = "snapshot" })
		kept := app.confirm(app.ask(SidecarSkillActKeep, ""))
		connect.AssertEqual(t, SidecarSkillActKeep, kept.Result.Act)
		connect.AssertEqual(t, "Another reason", source.written()[0].exactText("reason"))
		removed := app.confirm(app.ask(SidecarSkillActRemove, ""))
		connect.AssertEqual(t, true, removed.IsRemoved)
		connect.AssertEqual(t, true, source.written()[1].only("input", "reviewed"))
		// there is nothing left to read or to do
		count := source.count("installed")
		app.vc.Refresh()
		app.vc.Ask(SidecarSkillActRemove, "")
		app.settle()
		connect.AssertEqual(t, count, source.count("installed"))
	})
}

func TestSkillUpdateIsTheOneShownWithItsLicence(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		source.official, source.installed = false, true
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		stale := app.ask(SidecarSkillActUpdate, "")
		update := stale.Terms.Update
		connect.AssertEqual(t, "setup", update.Files.Get(0).Area)
		connect.AssertEqual(t, true, update.Files.Get(0).Files.Get(0).IsNew)
		connect.AssertEqual(t, "Apache-2.0", update.Licences.Get(0).Licence)
		keys := []string{}
		for _, change := range update.Changes.getAll() {
			keys = append(keys, change.Key)
		}
		// the price before is not known, so the new one is shown
		connect.AssertEqual(t, []string{SidecarSkillChangePrice, SidecarSkillFieldEgress, SidecarSkillChangeCommit}, keys)

		source.set(func(source *testSkillSource) { source.digest = strings.Repeat("e", 64) })
		app.vc.OpenFile(stale.Review.Version, "LICENSE")
		connect.AssertEqual(t, true, app.settle().File.Failed)
		current := app.ask(SidecarSkillActUpdate, "")
		app.vc.OpenFile(current.Review.Version, "LICENSE")
		file := app.settle().File
		connect.AssertEqual(t, 1, file.AddedCount)
		connect.AssertEqual(t, 1, file.RemovedCount)
		app.vc.CloseFile()

		// the licence is a consent of its own
		connect.AssertEqual(t, SidecarReviewAskLicence, current.Review.Asks.Get(0).Kind)
		app.vc.Confirm(current.Review.Version)
		app.settle()
		connect.AssertEqual(t, 0, len(source.written()))
		done := app.confirm(current)
		connect.AssertEqual(t, SidecarSkillActUpdate, done.Result.Act)
		request := source.written()[0]
		connect.AssertEqual(t, true, request.flag("licence_reviewed"))
		connect.AssertEqual(t, source.digest, request.exactText("reviewed"))

		for name, change := range map[string]func(update map[string]any){
			"another before":     func(update map[string]any) { update["before"].(map[string]any)["snapshot"] = "other" },
			"no licence consent": func(update map[string]any) { update["needs_licence_review"] = false },
			"another source": func(update map[string]any) {
				update["after"].(map[string]any)["reference"].(map[string]any)["values"].(map[string]any)["source"] = "https://github.com/test/other"
			},
			"the same version": func(update map[string]any) {
				update["after"].(map[string]any)["reference"].(map[string]any)["values"].(map[string]any)["commit"] = testSkillPin
			},
			"a file twice": func(update map[string]any) {
				update["files"] = append(update["files"].([]any), update["files"].([]any)[0])
			},
		} {
			source.set(func(source *testSkillSource) { source.changeUpdate = change })
			if problem := app.ask(SidecarSkillActUpdate, "").Review.Problem; problem != SidecarReviewProblemRefused {
				t.Errorf("%s: %q", name, problem)
			}
		}
		connect.AssertEqual(t, 1, len(source.written()))
	})
}

func TestSkillImportTalkOpensItsOwnSessionAndSendsNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().withSession()
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, true, shown.Import.CanTalk)
		connect.AssertEqual(t, "/check", shown.Import.Commands.Get(0).Name)
		source.set(func(source *testSkillSource) { source.spent = 44 })
		app.vc.Talk()
		app.vc.Talk()
		opened := app.settle()
		connect.AssertEqual(t, testSkillAgent, opened.TalkAgentId)
		connect.AssertEqual(t, "enclave:check", opened.TalkHarnessId)
		connect.AssertEqual(t, "run", opened.TalkRunId)
		connect.AssertEqual(t, 1, len(source.talks))
		connect.AssertEqual(t, true, source.talks[0].only("input", "session", "review"))
		connect.AssertEqual(t, 0, len(source.written()))
		app.vc.CloseTalk()
		connect.AssertEqual(t, "", app.settle().TalkRunId)

		// another review of the session: the one shown opens nothing
		source.set(func(source *testSkillSource) { source.live["talk_review"] = strings.Repeat("f", 64) })
		app.vc.Talk()
		refused := app.settle()
		connect.AssertEqual(t, true, refused.TalkFailed)
		connect.AssertEqual(t, "", refused.TalkAgentId)
		connect.AssertEqual(t, 1, len(source.talks))
	})
}

func TestSkillImportStopIsOfTheActionShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().withSession()
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		stale := app.ask(SidecarSkillActStop, "")
		source.set(func(source *testSkillSource) { source.snapshot = "changed" })
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(stale).Review.Problem)
		connect.AssertEqual(t, 0, len(source.written()))
		source.set(func(source *testSkillSource) { source.snapshot = "snapshot" })

		// an answer that lost the import, or is of another machine
		for i, change := range []func(answer map[string]any){
			func(answer map[string]any) { delete(answer, "reference") },
			func(answer map[string]any) { answer["reference"].(map[string]any)["enclave"] = "another" },
		} {
			shown := app.ask(SidecarSkillActStop, "")
			source.set(func(source *testSkillSource) {
				source.answer = map[string]any{"phase": "stopped", "month_spent_nano_usd": 2, "reference": source.known()}
				change(source.answer)
			})
			connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(shown).Review.Problem)
			app.confirm(shown)
			connect.AssertEqual(t, i+1, len(source.written()))
		}
		shown := app.ask(SidecarSkillActStop, "")
		source.set(func(source *testSkillSource) {
			source.answer = map[string]any{"phase": "stopped", "month_spent_nano_usd": 2, "reference": source.known()}
			source.phase, source.live = "stopped", nil
		})
		// the import itself moved to where it was asked to go: its action is gone with it
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(shown).Review.Problem)
		connect.AssertEqual(t, 2, len(source.written()))
		source.set(func(source *testSkillSource) { source.withSession() })
		stopped := app.confirm(app.ask(SidecarSkillActStop, ""))
		connect.AssertEqual(t, SidecarSkillActStop, stopped.Result.Act)
		request := source.written()[2]
		connect.AssertEqual(t, true, request.only("input", "action", "review"))
	})
}

func TestSkillImportRetryAndPullNeedWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		source.installed, source.phase = true, "failed"
		source.live = map[string]any{"talk": false, "actions": []any{testSkillAction("retry")}, "setup_step": "npm install", "log": "no network"}
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		retry := app.ask(SidecarSkillActRetry, "")
		connect.AssertEqual(t, "no network", retry.Import.Log)
		source.set(func(source *testSkillSource) {
			source.phase = "running"
			source.live = map[string]any{"talk": false}
		})
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(retry).Review.Problem)

		pull := testSkillAction("pull")
		pull["pull"] = testSkillPull()
		source.set(func(source *testSkillSource) { source.live = map[string]any{"talk": false, "actions": []any{pull}} })
		app.vc.Refresh()
		branch := app.settle().Import.Branches.Get(0)
		connect.AssertEqual(t, "fix", branch.Branch)
		proposal := app.ask(SidecarSkillActPull, branch.Key)
		connect.AssertEqual(t, "Verified", proposal.Terms.Pull.Body)
		connect.AssertEqual(t, "Review", proposal.Terms.Pull.Commits.Get(0).Text)
		source.set(func(source *testSkillSource) {
			changed := testSkillPull()
			changed["body"] = "Another"
			pull := testSkillAction("pull")
			pull["pull"] = changed
			source.live = map[string]any{"talk": false, "actions": []any{pull}}
		})
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(proposal).Review.Problem)
		connect.AssertEqual(t, 0, len(source.written()))
	})
}

func TestSkillImportOfDoubtfulStateIsNotShown(t *testing.T) {
	read := func(change func(source *testSkillSource)) bool {
		source := newTestSkillSource().withSession()
		change(source)
		encoded, err := json.Marshal([]any{source.importNow()})
		if err != nil {
			t.Fatal(err)
		}
		_, ok := newSidecarSkillImports(encoded)
		return ok
	}
	connect.AssertEqual(t, true, read(func(source *testSkillSource) {}))
	connect.AssertEqual(t, true, read(func(source *testSkillSource) { source.atLimit() }))
	hidden := testSkillAction("pull")
	hidden["pull"] = testSkillPull()
	hidden["pull"].(map[string]any)["body"] = "Fine\u202e"
	twice := testSkillAction("raise")
	twice["review"] = strings.Repeat("b", 64)
	for name, change := range map[string]func(source *testSkillSource){
		"an action it does not know": func(source *testSkillSource) { source.live["actions"] = []any{testSkillAction("attach")} },
		"a retry of what runs":       func(source *testSkillSource) { source.live["actions"] = []any{testSkillAction("retry")} },
		"hidden characters":          func(source *testSkillSource) { source.live["actions"] = []any{hidden} },
		"talk with no session":       func(source *testSkillSource) { delete(source.live, "talk_session") },
		"another phase":              func(source *testSkillSource) { source.phase = "paused" },
		"another spend":              func(source *testSkillSource) { source.atLimit().spent = 21 },
		"a raise below the limit": func(source *testSkillSource) {
			source.atLimit().live["budget"] = testSkillBudget(21, 20, "2026-12")
		},
		"no month": func(source *testSkillSource) { source.atLimit().live["budget"] = testSkillBudget(20, 20, "2026-13") },
		"a budget with more in it": func(source *testSkillSource) {
			source.atLimit().live["budget"].(map[string]any)["billing_agent_id"] = "legacy"
		},
		"a raise with an amount": func(source *testSkillSource) {
			source.atLimit().live["actions"].([]any)[0].(map[string]any)["amount_nano_usd"] = 30
		},
		"two raises": func(source *testSkillSource) {
			source.atLimit().live["actions"] = []any{testSkillAction("raise"), twice}
		},
		"a digest that isn't": func(source *testSkillSource) {
			source.atLimit().live["actions"].([]any)[0].(map[string]any)["review"] = "unknown"
		},
		"a raise's answer": func(source *testSkillSource) { source.atLimit().live["raise_outcome"] = "approval_pending" },
	} {
		if read(change) {
			t.Errorf("%s was shown", name)
		}
	}
}

func TestSkillImportRaiseIsWhatTheCoreSaysAfterIt(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().atLimit()
		app := newTestSkillImportApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.ask(SidecarSkillActRaise, "")
		// no more than it has, and nothing too fine to count
		for _, limit := range []string{"0.00000002", "0.0000000301", "", "0"} {
			app.vc.SetLimit(limit)
			connect.AssertEqual(t, false, app.settle().Review.CanReview)
		}
		// the action, and then the month, are others by the time it is confirmed
		first := app.raise("0.00000003")
		connect.AssertEqual(t, int64(30), first.Terms.NewLimitNanoUsd)
		source.set(func(source *testSkillSource) {
			source.live["actions"].([]any)[0].(map[string]any)["review"] = strings.Repeat("c", 64)
		})
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(first).Review.Problem)
		source.set(func(source *testSkillSource) { source.atLimit() })
		stale := app.raise("0.00000003")
		source.set(func(source *testSkillSource) { source.live["budget"] = testSkillBudget(20, 20, "2027-01") })
		connect.AssertEqual(t, SidecarReviewProblemActFailed, app.confirm(stale).Review.Problem)
		connect.AssertEqual(t, 0, len(source.written()))

		source.set(func(source *testSkillSource) {
			source.atLimit()
			source.answerRaise("approval_pending", 20)
		})
		pending := app.confirm(app.raise("0.00000003"))
		connect.AssertEqual(t, true, pending.Result.IsPending)
		connect.AssertEqual(t, int64(20), pending.Import.LimitNanoUsd)
		request := source.written()[0]
		connect.AssertEqual(t, true, request.only("input", "action", "review", "amount_nano_usd"))
		connect.AssertEqual(t, "30", string(request["amount_nano_usd"]))
		// it is not sent again while it waits
		time.Sleep(time.Minute)
		app.settle()
		connect.AssertEqual(t, 1, len(source.written()))

		source.set(func(source *testSkillSource) {
			source.atLimit()
			source.answerRaise("done", 30)
		})
		done := app.confirm(app.raise("0.00000003"))
		connect.AssertEqual(t, false, done.Result.IsPending)
		connect.AssertEqual(t, int64(30), done.Import.LimitNanoUsd)
		connect.AssertEqual(t, SidecarSkillPhaseStopped, done.Import.Phase)
	})
}

func TestSkillImportRaiseThatDoesNotAddUpIsNotShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for name, one := range map[string]struct {
			outcome string
			limit   int64
			change  func(source *testSkillSource)
		}{
			"done at the old limit": {"done", 20, nil},
			"done at another":       {"done", 31, nil},
			"pending at the new":    {"approval_pending", 30, nil},
			"denied":                {"denied", 20, nil},
			"another month": {"done", 30, func(source *testSkillSource) {
				source.answer["live"].(map[string]any)["budget"].(map[string]any)["period"] = "2027-01"
			}},
			"another import":            {"done", 30, func(source *testSkillSource) { source.answer["reference"].(map[string]any)["name"] = "different" }},
			"the import says otherwise": {"done", 30, func(source *testSkillSource) { source.afterControl = nil }},
			"the import is another": {"done", 30, func(source *testSkillSource) {
				source.afterControl = func(source *testSkillSource) { source.snapshot = "changed" }
			}},
		} {
			source := newTestSkillSource().atLimit()
			app := newTestSkillImportApp(t, ownerCtx, source)
			app.vc.Start()
			shown := app.raise("0.00000003")
			source.set(func(source *testSkillSource) {
				source.answerRaise(one.outcome, one.limit)
				if one.change != nil {
					one.change(source)
				}
			})
			snapshot := app.confirm(shown)
			app.confirm(shown)
			if snapshot.Review.Problem != SidecarReviewProblemActFailed || snapshot.Result != nil || len(source.written()) != 1 {
				t.Errorf("%s: %q, sent %d times", name, snapshot.Review.Problem, len(source.written()))
			}
			app.vc.Close()
		}
	})
}

type testSkillsApp struct {
	*sidecarTestApp[SidecarSkillsSnapshot]
	vc *SidecarSkillsViewController
}

func newTestSkillsApp(t *testing.T, ownerCtx context.Context, source sidecarSkillsSource) *testSkillsApp {
	t.Helper()
	return newTestSkillsAppWith(t, ownerCtx, source, sidecarSkillLibraryNoSource{})
}

func newTestSkillsAppWith(t *testing.T, ownerCtx context.Context, source sidecarSkillsSource, library sidecarLibrarySkillsSource) *testSkillsApp {
	t.Helper()
	vc := newSidecarSkillsViewController(ownerCtx, source, library, defaultSidecarViewSettings(), defaultSidecarSkillSettings())
	self := &testSkillsApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarSkillsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarSkillsSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarSkillsSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testSkillsApp) SkillsChanged() {
	self.changed()
}

func (self *testSkillsApp) settle() *SidecarSkillsSnapshot {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot()
}

func TestSkillsKeepTheLastWarningOfTheSameImport(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		source.installed = true
		source.commit = testSkillNext
		app := newTestSkillsApp(t, ownerCtx, testSkillInstalledSource{source})
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, "Moved", shown.Imports.Get(0).Warning.Reason)
		// the release has another version of it
		connect.AssertEqual(t, true, shown.Imports.Get(0).HasUpdate)
		connect.AssertEqual(t, "Engineering", shown.Categories.Get(0).Name)
		connect.AssertEqual(t, true, shown.Categories.Get(0).Skills.Get(0).HasUpdate)
		connect.AssertEqual(t, false, shown.Categories.Get(1).Skills.Get(0).IsImported)

		source.set(func(source *testSkillSource) { source.warningErr = errors.New("pending") })
		app.vc.Refresh()
		kept := app.settle()
		connect.AssertEqual(t, SidecarStaleNone, kept.ImportsRead.Stale)
		connect.AssertEqual(t, "Moved", kept.Imports.Get(0).Warning.Reason)
		source.set(func(source *testSkillSource) { source.snapshot = "changed" })
		app.vc.Refresh()
		// of another import nothing is known: the last answer stays, as an old one
		connect.AssertEqual(t, SidecarStaleRefreshFailed, app.settle().ImportsRead.Stale)

		source.set(func(source *testSkillSource) { source.left = true })
		app.vc.Refresh()
		left := app.settle()
		connect.AssertEqual(t, SidecarReadNotAllowed, left.ImportsRead.State)
		connect.AssertEqual(t, 0, left.Imports.Len())
	})
}

func TestSkillsSearchReadsNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		app := newTestSkillsApp(t, ownerCtx, testSkillInstalledSource{source})
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().ImportsRead.State)
		app.vc.SetSearch("INVOICES business")
		found := app.settle()
		connect.AssertEqual(t, 1, found.MatchCount)
		connect.AssertEqual(t, 2, found.SkillCount)
		connect.AssertEqual(t, "invoices", found.Categories.Get(0).Skills.Get(0).Name)
		app.vc.SetSearch("nothing of that")
		none := app.settle()
		connect.AssertEqual(t, 0, none.MatchCount)
		connect.AssertEqual(t, SidecarReadContent, none.Read.State)
		connect.AssertEqual(t, 1, source.count("featured"))
	})
}

func TestSkillsFollowAnImportThatMoves(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource()
		source.installed, source.phase, source.reason = true, "waking", ""
		app := newTestSkillsApp(t, ownerCtx, testSkillInstalledSource{source})
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, SidecarSkillPhaseWaking, app.settle().Imports.Get(0).Phase)
		source.set(func(source *testSkillSource) { source.phase = "running" })
		time.Sleep(5 * time.Second)
		connect.AssertEqual(t, SidecarSkillPhaseRunning, app.settle().Imports.Get(0).Phase)
		// and is read no more once it is there
		count := source.count("installed")
		time.Sleep(time.Minute)
		app.settle()
		connect.AssertEqual(t, count, source.count("installed"))
	})
}

// A release of many skills. It answers with no fakes of its own.
type testManySkillsSource struct {
	*testSkillSource
	cards []byte
}

func (self testManySkillsSource) featured(ctx context.Context) ([]byte, error) {
	return self.cards, nil
}

func (self testManySkillsSource) installed(ctx context.Context, name string) ([]byte, error) {
	return []byte("null"), nil
}

// 500 skills open, and are searched, far within a frame's worth of bytes to an app.
func TestSkillsOfManyAreCheapToSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		cards := []any{}
		for i := range 500 {
			cards = append(cards, testSkillCard(fmt.Sprintf("skill-%03d", i), sidecarSkillCategories[i%5]))
		}
		encoded, err := json.Marshal(cards)
		if err != nil {
			t.Fatal(err)
		}
		app := newTestSkillsApp(t, ownerCtx, testManySkillsSource{testSkillSource: newTestSkillSource(), cards: encoded})
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, 500, app.settle().MatchCount)
		for i := range 100 {
			app.vc.SetSearch(fmt.Sprintf("skill-%03d", i))
		}
		found := app.settle()
		connect.AssertEqual(t, 1, found.MatchCount)
		cost := sidecarBindingCostOf(t, found)
		t.Logf("an app reads %d values and %d B of one skill found among 500", cost.callCount, cost.stringByteCount)
		if 200 < cost.callCount {
			t.Errorf("an app reads %d values for one skill found", cost.callCount)
		}
	})
}

// A pack of 400 items: a switch is answered from what is held.
func TestSkillSwitchOfAManyItemPackReadsNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillSource().acceptAll()
		source.official = false
		for i := range 400 {
			source.items = append(source.items, testSkillItem(fmt.Sprintf("s/%d", i), []string{"skill", "commands", "hooks"}[i%3], fmt.Sprintf("n%d", i), i%3 != 2))
		}
		app := newTestSkillGetApp(t, ownerCtx, source, sidecarSkillGetTarget{link: "test/sample"})
		defer app.vc.Close()
		app.vc.Start()
		shown := app.settle()
		connect.AssertEqual(t, SidecarSizeLarge, shown.Preview.Size)
		for i := range 400 {
			app.vc.SetItem(fmt.Sprintf("s/%d", i), i%2 == 0)
		}
		connect.AssertEqual(t, true, app.settle().Changed)
		connect.AssertEqual(t, 1, len(source.detects))
		app.vc.Review()
		connect.AssertEqual(t, true, app.settle().Review.CanAct)
		connect.AssertEqual(t, 2, len(source.detects))
	})
}
