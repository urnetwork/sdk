//go:build !ios_extension && !js

package sdk

// The page of the person's provider keys over a source that is not real: no
// test reaches a provider, and no key here is one.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const (
	// what no snapshot, act or error may hold
	testProviderKeyTyped = "canary-typed-0123456789"
	testProviderKeyWords = "Your key canary-of-the-provider was not taken."
)

type testProviderKeysSource struct {
	stateLock sync.Mutex
	left      bool
	delay     time.Duration
	// a check waits for this, nil for none
	provider chan struct{}
	// what was asked for, in order, the reads of the keys and the usage left out
	acts   []string
	counts map[string]int

	views   []*sidecar.ProviderKeyView
	names   map[string]string
	uses    []*sidecarProviderKeyUse
	text    sidecar.ComputeDisclosureView
	listed  []*sidecar.ProviderKeyListed
	checked sidecar.ProviderKeyCheckState
	refusal sidecar.ProviderKeyAnswer

	readErr error
	actErr  error
	// the keys as they came, and the bytes the draft held, to see them cleared
	typed  []string
	drafts [][]byte
	choice *sidecar.ProviderKeyChoice

	changed func()
}

func newTestProviderKeysSource() *testProviderKeysSource {
	return &testProviderKeysSource{
		counts: map[string]int{}, names: map[string]string{}, checked: sidecar.ProviderKeyCheckPassed,
		text: sidecar.ComputeDisclosureView{
			Id: "key:anthropic", Version: 1, Revision: 2, Locale: "en", Summary: "Uses your own key.", Exposed: []string{"Everything."}, Private: []string{"Your key."},
		},
		listed: []*sidecar.ProviderKeyListed{
			{Id: "model-old", Title: "Old", Window: 100_000, Fit: sidecar.ProviderKeyFitYes, Price: testProviderKeyPrice(3, 15)},
			{Id: "model-picture", Title: "Picture", Fit: sidecar.ProviderKeyFitNo},
			{Id: "model-second", Title: "Second", Fit: sidecar.ProviderKeyFitYes, Newest: 2},
			{Id: "model-first", Title: "First", Window: 200_000, Fit: sidecar.ProviderKeyFitYes, Newest: 1, Price: testProviderKeyPrice(4, 20)},
		},
	}
}

func testProviderKeyPrice(input int64, output int64) *sidecar.ProviderKeyPrice {
	return &sidecar.ProviderKeyPrice{InputNanoUsdPerMillion: input * 1_000_000_000, OutputNanoUsdPerMillion: output * 1_000_000_000, Source: sidecar.ProviderKeyPriceProvider}
}

// A key that stands, of a listed provider or of the address label names.
func testProviderKeyView(provider string, label string) *sidecar.ProviderKeyView {
	definition, spent := sidecar.ProviderKeyDefinitionOf(provider), int64(4_100_000_000)
	view := &sidecar.ProviderKeyView{
		Slug: definition.Slug(label), Provider: provider, Company: definition.Name, Label: label, State: sidecar.ProviderKeyViewActive,
		Check: sidecar.ProviderKeyCheckPassed, SavedMs: 5, ProviderKeyLimitView: sidecar.ProviderKeyLimitView{LimitNanoUsd: 20_000_000_000},
		Month: "2026-12", SpentNanoUsd: &spent, EndsMs: 99, KeyPageUrl: definition.KeyPageUrl, FormerSidecarIds: []sidecar.Id{},
	}
	if label != "" {
		view.Address = "https://models." + label + ".net/v1"
	}
	view.Models = []*sidecar.ProviderKeyModelView{
		{Id: "model-first", Name: view.Slug + "-model-first", Title: "First", Window: 200_000, Price: testProviderKeyPrice(4, 20)},
		{Id: "model-own", Name: view.Slug + "-model-own", Window: 32_768, WindowAssumed: true},
	}
	return view
}

func (self *testProviderKeysSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testProviderKeysSource) update(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// Changes what stands, as another device does, and says so.
func (self *testProviderKeysSource) set(views ...*sidecar.ProviderKeyView) {
	self.update(func() { self.views = views })
	if self.changed != nil {
		self.changed()
	}
	sidecarViewSettle()
}

func (self *testProviderKeysSource) taken() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.acts)
}

func (self *testProviderKeysSource) act(ctx context.Context, act string) error {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, act)
	return self.actErr
}

func (self *testProviderKeysSource) keys(ctx context.Context) (*sidecarProviderKeys, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["keys"] += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	return &sidecarProviderKeys{keys: slices.Clone(self.views), deviceNames: self.names}, nil
}

func (self *testProviderKeysSource) usage(ctx context.Context) ([]*sidecarProviderKeyUse, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["usage"] += 1
	return slices.Clone(self.uses), nil
}

func (self *testProviderKeysSource) terms(ctx context.Context, provider string) (*sidecar.ComputeDisclosureView, error) {
	if err := self.act(ctx, "terms "+provider); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	text := self.text
	return &text, nil
}

func (self *testProviderKeysSource) acknowledge(ctx context.Context, terms *sidecar.ComputeDisclosureView) error {
	if err := self.act(ctx, fmt.Sprintf("yes %d.%d", terms.Version, terms.Revision)); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if terms.Version != self.text.Version || terms.Revision != self.text.Revision {
		return &sidecarProviderKeyError{id: SidecarProviderKeyErrorChanged}
	}
	return nil
}

// Notes a draft as it came, and what of it is the provider's to answer.
func (self *testProviderKeysSource) draft(ctx context.Context, name string, draft *sidecar.ProviderKeyDraft) error {
	self.update(func() {
		self.typed, self.drafts, self.choice = append(self.typed, string(draft.Key)), append(self.drafts, draft.Key), draft.Choice
	})
	if self.provider != nil {
		select {
		case <-self.provider:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return self.act(ctx, strings.TrimSpace(fmt.Sprintf("%s %s %s %s %s", name, draft.Provider, draft.Label, draft.Address, draft.Workspace)))
}

func (self *testProviderKeysSource) check(ctx context.Context, draft *sidecar.ProviderKeyDraft) (*sidecar.ProviderKeyCheckView, error) {
	if err := self.draft(ctx, "check", draft); err != nil {
		return nil, err
	}
	return self.checkedNow(), nil
}

func (self *testProviderKeysSource) checkedNow() *sidecar.ProviderKeyCheckView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.refusal != (sidecar.ProviderKeyAnswer{}) {
		return &sidecar.ProviderKeyCheckView{ProviderKeyAnswer: self.refusal}
	}
	return &sidecar.ProviderKeyCheckView{Check: self.checked, Models: slices.Clone(self.listed)}
}

func (self *testProviderKeysSource) connect(ctx context.Context, draft *sidecar.ProviderKeyDraft) (*sidecar.ProviderKeyConnected, error) {
	name := "connect"
	if draft.Unchecked {
		name = "connect-unchecked"
	}
	if err := self.draft(ctx, name, draft); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.refusal != (sidecar.ProviderKeyAnswer{}) && !(draft.Unchecked && self.refusal.Unanswered != "") {
		return &sidecar.ProviderKeyConnected{ProviderKeyAnswer: self.refusal}, nil
	}
	view := testProviderKeyView(draft.Provider, draft.Label)
	view.SavedMs = 6
	if draft.Address != "" {
		view.Address = draft.Address
	}
	self.views = append(slices.DeleteFunc(slices.Clone(self.views), func(held *sidecar.ProviderKeyView) bool { return held.Slug == view.Slug }), view)
	return &sidecar.ProviderKeyConnected{Key: view}, nil
}

func (self *testProviderKeysSource) choose(ctx context.Context, slug string, choice *sidecar.ProviderKeyChoice) error {
	self.update(func() { self.choice = choice })
	return self.act(ctx, "choose "+slug)
}

func (self *testProviderKeysSource) recheck(ctx context.Context, slug string) (*sidecar.ProviderKeyCheckView, error) {
	if err := self.act(ctx, "recheck "+slug); err != nil {
		return nil, err
	}
	return self.checkedNow(), nil
}

func (self *testProviderKeysSource) answer(ctx context.Context, slug string, savedMillis int64, keep bool) error {
	return self.act(ctx, fmt.Sprintf("answer %s %d %v", slug, savedMillis, keep))
}

func (self *testProviderKeysSource) keep(ctx context.Context, slug string, sidecarIds []sidecar.Id) error {
	return self.act(ctx, fmt.Sprintf("keep %s %d", slug, len(sidecarIds)))
}

func (self *testProviderKeysSource) allow(ctx context.Context, slug string, harness string, warning string) error {
	return self.act(ctx, fmt.Sprintf("allow %s %s %v", slug, harness, warning != ""))
}

func (self *testProviderKeysSource) remove(ctx context.Context, slug string) error {
	return self.act(ctx, "remove "+slug)
}

func (self *testProviderKeysSource) listen(changed func()) Sub {
	self.changed = changed
	return newSub(func() {})
}

type testProviderKeysApp struct {
	*sidecarTestApp[SidecarProviderKeysSnapshot]
}

func (self *testProviderKeysApp) ProviderKeysViewChanged() {
	self.changed()
}

func openTestProviderKeys(ctx context.Context, t *testing.T, source *testProviderKeysSource) (*SidecarProviderKeysViewController, *testProviderKeysApp) {
	t.Helper()
	vc := newSidecarProviderKeysViewController(ctx, source, defaultSidecarProviderKeysViewSettings())
	app := &testProviderKeysApp{sidecarTestApp: &sidecarTestApp[SidecarProviderKeysSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarProviderKeysSnapshot) int64 { return snapshot.Version },
	}}
	sub := vc.AddListener(app)
	t.Cleanup(func() {
		sub.Close()
		vc.Close()
		sidecarViewSettle()
		app.checkGiven()
		// no snapshot ever held the key, and every copy of it is cleared
		for _, given := range app.given {
			if strings.Contains(given.content, testProviderKeyTyped) {
				t.Fatalf("a snapshot holds the typed key")
			}
		}
		for _, draft := range source.drafts {
			if bytes.ContainsFunc(draft, func(r rune) bool { return r != 0 }) {
				t.Fatalf("a draft's key was not cleared")
			}
		}
	})
	vc.Start()
	sidecarViewSettle()
	return vc, app
}

func testProviderKeyRow(t *testing.T, vc *SidecarProviderKeysViewController, key string) *SidecarProviderKeyRow {
	t.Helper()
	for _, row := range vc.GetSnapshot().Keys.getAll() {
		if row.Key == key {
			return row
		}
	}
	t.Fatalf("no row of %s", key)
	return nil
}

// Whether a step of kind is open, "" for none.
func testProviderKeyStep(t *testing.T, vc *SidecarProviderKeysViewController, kind string) *SidecarProviderKeyStep {
	t.Helper()
	step := vc.GetSnapshot().Step
	if step == nil && kind == "" {
		return &SidecarProviderKeyStep{}
	}
	if step == nil || step.Kind != kind {
		t.Fatalf("the step is not %q: %+v", kind, step)
	}
	return step
}

// Goes on from the open step, as a person who read what it shows.
func testProviderKeyProceed(t *testing.T, vc *SidecarProviderKeysViewController, kind string) {
	t.Helper()
	step := testProviderKeyStep(t, vc, kind)
	if step.Revision == "" {
		t.Fatalf("the step %s has no revision", kind)
	}
	vc.Proceed(step.Revision)
	sidecarViewSettle()
}

func testProviderKeySubmit(vc *SidecarProviderKeysViewController) {
	vc.SubmitKey([]byte(testProviderKeyTyped), "")
	sidecarViewSettle()
}

// Connects Anthropic as far as its choices.
func testProviderKeyToChoices(t *testing.T, vc *SidecarProviderKeysViewController) {
	t.Helper()
	vc.Connect(sidecar.ProviderKeyAnthropic)
	sidecarViewSettle()
	testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)
	testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
	testProviderKeySubmit(vc)
	testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
}

func testProviderKeyModels(step *SidecarProviderKeyStep) (keys []string, chosen []string) {
	for _, row := range step.Models.getAll() {
		keys = append(keys, row.Key)
		if row.Chosen {
			chosen = append(chosen, row.Key)
		}
	}
	return keys, chosen
}

func TestSidecarProviderKeysShowEveryProvider(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		refused, unread := testProviderKeyView("openai", ""), testProviderKeyView("xai", "")
		refused.State, refused.FormerSidecarIds = sidecar.ProviderKeyViewRefused, []sidecar.Id{sidecar.NewId(), sidecar.NewId()}
		unread.SpentNanoUsd, unread.NoLimit, unread.LimitNanoUsd = nil, true, 0
		again := testProviderKeyView("custom", "work")
		again.State, again.Address, again.Label, again.Models = sidecar.ProviderKeyViewTypeAgain, "", "", nil
		again.Unconfirmed = &sidecar.ProviderKeyUnconfirmedView{ProviderKeyLimitView: sidecar.ProviderKeyLimitView{LimitNanoUsd: 7}, SavedMs: 3}
		source.views = []*sidecar.ProviderKeyView{again, testProviderKeyView("custom", "home"), refused, unread}
		vc, _ := openTestProviderKeys(ownerCtx, t, source)

		rows := []string{}
		for _, row := range vc.GetSnapshot().Keys.getAll() {
			rows = append(rows, fmt.Sprintf("%s %s %s %s", row.Key, row.Name, row.State, strings.Join(row.Notices.getAll(), ",")))
		}
		connect.AssertEqual(t, rows, []string{
			"anthropickey Anthropic not_connected ", "openaikey OpenAI refused refused,former,unpriced", "geminikey Google not_connected ",
			"xaikey xAI active ", "openrouterkey OpenRouter not_connected ", "homekey home active unpriced", "workkey work type_again type_again,choices",
		})
		row := testProviderKeyRow(t, vc, "openaikey")
		connect.AssertEqual(t, []any{row.SpentKnown, row.SpentNanoUsd, row.SpentBasisPoints, row.ModelCount, row.UnpricedCount, row.FormerDeviceCount},
			[]any{true, int64(4_100_000_000), int64(2050), 2, 1, 2})
		// what isn't known is not 0, and no limit has no share
		row = testProviderKeyRow(t, vc, "xaikey")
		connect.AssertEqual(t, []any{row.SpentKnown, row.SpentBasisPoints, row.NoLimit, row.UnpricedCount}, []any{false, int64(0), true, 0})
		// what a removed device wrote is answered before the choices
		row = testProviderKeyRow(t, vc, "workkey")
		connect.AssertEqual(t, []any{row.CanReplace, row.CanRemove, row.CanChoose, row.CanCheck, row.UnconfirmedLimitNanoUsd}, []any{true, true, false, false, int64(7)})
		connect.AssertEqual(t, testProviderKeyRow(t, vc, "geminikey").CanConnect, true)

		connect.AssertEqual(t, []any{vc.GetSnapshot().CanAddAddress, vc.GetSnapshot().AddressMaxCount, vc.GetSnapshot().ModelMaxCount}, []any{true, 8, 64})
		full := []*sidecar.ProviderKeyView{}
		for i := range 8 {
			full = append(full, testProviderKeyView("custom", fmt.Sprintf("a%d", i)))
		}
		source.set(full...)
		connect.AssertEqual(t, vc.GetSnapshot().CanAddAddress, false)
		vc.AddAddress()
		sidecarViewSettle()
		testProviderKeyStep(t, vc, "")
	})
}

func TestSidecarProviderKeysConnectInOrder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.Connect("nobody")
		vc.Connect(sidecar.ProviderKeyAnthropic)
		sidecarViewSettle()

		// the text comes before the key, and nothing is taken in its place
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms)
		connect.AssertEqual(t, []any{step.Name, step.Text, step.ExposedLines.Get(0), step.PrivateLines.Get(0)}, []any{"Anthropic", "Uses your own key.", "Everything.", "Your key."})
		testProviderKeySubmit(vc)
		vc.Proceed("another")
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms).Changed, true)
		connect.AssertEqual(t, source.taken(), []string{"terms anthropic"})

		// another text stands by now: it is shown, and asked for again
		source.update(func() { source.text.Revision, source.text.Summary = 3, "Uses it, and more." })
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms).Text, "Uses it, and more.")
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)

		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
		connect.AssertEqual(t, []any{step.KeyPageUrl, step.NeedsWorkspace, step.KeyAgain, step.Revision}, []any{"https://platform.claude.com/keys/api-keys", false, false, ""})
		typed := []byte(testProviderKeyTyped)
		vc.SubmitKey(typed, "")
		sidecarViewSettle()
		// what was handed over is cleared, too
		connect.AssertEqual(t, len(bytes.Trim(typed, "\x00")), 0)

		// the newest are taken, the first of them first, and $20
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		keys, chosen := testProviderKeyModels(step)
		connect.AssertEqual(t, keys, []string{"model-first", "model-second", "model-old", "model-picture"})
		connect.AssertEqual(t, chosen, []string{"model-first", "model-second"})
		connect.AssertEqual(t, []any{step.LimitNanoUsd, step.NoLimit, step.UnpricedCount, step.CanSave, step.ListState}, []any{int64(20_000_000_000), false, 1, true, SidecarProviderKeyListReady})
		connect.AssertEqual(t, []any{step.Models.Get(1).WindowTokenCount, step.Models.Get(1).WindowAssumed, step.Models.Get(1).PriceKnown}, []any{int64(32_768), true, false})

		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, vc.GetSnapshot().Page.Row.Key, "anthropickey")
		connect.AssertEqual(t, source.taken(), []string{"terms anthropic", "yes 1.2", "terms anthropic", "yes 1.3", "check anthropic", "connect anthropic"})
		connect.AssertEqual(t, source.typed, []string{testProviderKeyTyped, testProviderKeyTyped})
		connect.AssertEqual(t, []any{source.choice.LimitNanoUsd, len(source.choice.Models), source.choice.Models[0].Id}, []any{int64(20_000_000_000), 2, "model-first"})

		// one that is connected is not connected again
		vc.Connect(sidecar.ProviderKeyAnthropic)
		sidecarViewSettle()
		testProviderKeyStep(t, vc, "")
	})
}

func TestSidecarProviderKeysShowTheTermsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.text.Covered = true
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.Connect(sidecar.ProviderKeyOpenAi)
		sidecarViewSettle()
		testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
		vc.Cancel()
		sidecarViewSettle()
		testProviderKeyStep(t, vc, "")

		// one yes covers every address, so each address shows the text
		vc.AddAddress()
		sidecarViewSettle()
		testProviderKeyStep(t, vc, SidecarProviderKeyStepAddress)
		for _, test := range [][3]string{
			{"Work", "https://models.example.net/v1", SidecarProviderKeyErrorName}, {"openai", "https://models.example.net/v1", SidecarProviderKeyErrorName},
			{"work", "http://models.example.net/v1", SidecarProviderKeyErrorAddressHttps}, {"work", "https://10.0.0.1/v1", SidecarProviderKeyErrorAddressName},
			{"work", "https://api.openai.com/v1", SidecarProviderKeyErrorAddressListed}, {"work", "https://box.local/v1", SidecarProviderKeyErrorAddressLocal},
		} {
			vc.SubmitAddress(test[0], test[1])
			sidecarViewSettle()
			step := testProviderKeyStep(t, vc, SidecarProviderKeyStepAddress)
			connect.AssertEqual(t, []any{step.ErrorId, step.Address, step.Name}, []any{test[2], test[1], test[0]})
		}
		vc.SubmitAddress(" work ", " https://models.example.net/v1 ")
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms)
		connect.AssertEqual(t, []any{step.Name, step.Host, step.ErrorId}, []any{"work", "models.example.net", ""})
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)
		source.update(func() { source.listed, source.checked = nil, sidecar.ProviderKeyCheckOpen })
		testProviderKeySubmit(vc)

		// no list: a model is named, and nothing is saved without one
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.ListState, step.Open, step.CanSave}, []any{SidecarProviderKeyListNone, true, false})
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices).ErrorId, SidecarProviderKeyErrorNoModel)
		vc.AddModel("two words")
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices).ErrorId, SidecarProviderKeyErrorModelName)
		vc.AddModel(" maker/model-7 ")
		sidecarViewSettle()
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, source.taken()[2:], []string{"yes 1.2", "check custom work https://models.example.net/v1", "connect custom work https://models.example.net/v1"})
		connect.AssertEqual(t, source.choice.Models[0].Id, "maker/model-7")

		vc.OpenKey("")
		vc.AddAddress()
		vc.SubmitAddress("work", "https://models.example.net/v1")
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepAddress).ErrorId, SidecarProviderKeyErrorNameTaken)
	})
}

func TestSidecarProviderKeysTellWhatTheProviderSaid(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.text.Covered = true
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.Connect(sidecar.ProviderKeyAnthropic)
		sidecarViewSettle()

		// a key of another provider goes nowhere
		vc.SubmitKey([]byte(" sk-or-"+testProviderKeyTyped), "")
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
		connect.AssertEqual(t, []any{step.ErrorId, step.OtherName, len(source.typed)}, []any{SidecarProviderKeyErrorKeyOther, "OpenRouter", 0})

		source.refusal = sidecar.ProviderKeyAnswer{Refused: "not taken", Fault: sidecar.ProviderKeyFaultRefused, ProviderText: sidecar.NewProviderWords(testProviderKeyWords)}
		testProviderKeySubmit(vc)
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
		connect.AssertEqual(t, []any{step.ErrorId, step.ProviderText, step.NeedsWorkspace}, []any{SidecarProviderKeyErrorRefused, testProviderKeyWords, false})
		// the words are the screen's alone: no form of the state writes them
		if text := fmt.Sprintf("%v %+v %#v", vc.current().step.ProviderText, *vc.current(), vc.current().step.ProviderText); strings.Contains(text, testProviderKeyWords) {
			t.Errorf("the state writes the provider's words")
		}

		source.update(func() {
			source.refusal = sidecar.ProviderKeyAnswer{Refused: "which", Fault: sidecar.ProviderKeyFaultWorkspace}
		})
		testProviderKeySubmit(vc)
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepKey).NeedsWorkspace, true)
		source.update(func() { source.refusal = sidecar.ProviderKeyAnswer{Unanswered: "no way"} })
		vc.SubmitKey([]byte(testProviderKeyTyped), " wrkspc_1 ")
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepUnreachable).ErrorId, SidecarProviderKeyErrorUnreachable)

		// asked again with the key that is held, and then saved unchecked
		vc.TryAgain()
		sidecarViewSettle()
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepUnreachable)
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.Unchecked, step.ListState, step.CanSave}, []any{true, SidecarProviderKeyListUnread, false})
		vc.AddModel("model-7")
		sidecarViewSettle()
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, source.taken()[1:], []string{
			"check anthropic", "check anthropic", "check anthropic   wrkspc_1", "check anthropic   wrkspc_1", "connect-unchecked anthropic   wrkspc_1",
		})
	})
}

// A save that failed for want of the daemon keeps the key and the choices; one
// the provider did not answer asks whether to save it unchecked.
func TestSidecarProviderKeysSaveAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		testProviderKeyToChoices(t, vc)
		vc.SetLimit("4.50")
		sidecarViewSettle()
		source.update(func() { source.actErr = errSidecarRemoteOffline })
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.ErrorId, step.LimitNanoUsd, step.ChosenCount}, []any{SidecarProviderKeyErrorOffline, int64(4_500_000_000), 2})

		source.update(func() { source.actErr, source.refusal = nil, sidecar.ProviderKeyAnswer{Unanswered: "no way"} })
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepUnreachable)
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, source.taken()[3:], []string{"connect anthropic", "connect anthropic", "connect-unchecked anthropic"})
		connect.AssertEqual(t, []any{source.choice.LimitNanoUsd, len(source.choice.Models)}, []any{int64(4_500_000_000), 2})
	})
}

// A browser asks for the person's passkey: without it nothing is saved, and the terms or the choices show again with why.
func TestSidecarProviderKeysWithoutThePasskey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for id, refused := range map[string]error{SidecarSaveNoKey: errSidecarPresenceNoSigner, SidecarSaveNotConfirmed: fmt.Errorf("%w: closed", sidecar.ErrSidecarActPresence)} {
			source := newTestProviderKeysSource()
			vc, _ := openTestProviderKeys(ownerCtx, t, source)
			// the terms are read without it, and only the yes to them asks for it
			vc.Connect(sidecar.ProviderKeyAnthropic)
			sidecarViewSettle()
			source.update(func() { source.actErr = refused })
			testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)
			connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms).ErrorId, id)

			source.update(func() { source.actErr = nil })
			testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)
			testProviderKeySubmit(vc)
			source.update(func() { source.actErr = refused })
			testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
			step := testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
			connect.AssertEqual(t, []any{step.ErrorId, step.ModelCount, step.ChosenCount}, []any{id, 4, 2})

			// the key is still held, so the next try takes no typing
			source.update(func() { source.actErr = nil })
			testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
			testProviderKeyStep(t, vc, "")
			connect.AssertEqual(t, source.typed[len(source.typed)-1], testProviderKeyTyped)
		}
	})
}

// However the page ends or hides, the typed key is gone; what was chosen stays.
func TestSidecarProviderKeysLetGoOfTheKey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		testProviderKeyToChoices(t, vc)
		vc.SetModel("model-second", false)
		vc.SetLimit("5")
		sidecarViewSettle()
		held := vc.current().typed.key
		connect.AssertEqual(t, string(held), testProviderKeyTyped)
		vc.Stop()
		// before Stop returns
		connect.AssertEqual(t, len(bytes.Trim(held, "\x00")), 0)
		connect.AssertEqual(t, vc.current().typed == nil, true)
		vc.Start()
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
		connect.AssertEqual(t, step.KeyAgain, true)
		testProviderKeySubmit(vc)
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		_, chosen := testProviderKeyModels(step)
		connect.AssertEqual(t, []any{chosen, step.LimitNanoUsd, step.KeyAgain}, []any{[]string{"model-first"}, int64(5_000_000_000), false})

		held = vc.current().typed.key
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{len(bytes.Trim(held, "\x00")), vc.current().typed == nil}, []any{0, true})
		testProviderKeyStep(t, vc, "")

		testProviderKeyToChoices(t, vc)
		held = vc.current().typed.key
		vc.Close()
		connect.AssertEqual(t, len(bytes.Trim(held, "\x00")), 0)
		// a key that comes after it goes nowhere
		vc.SubmitKey([]byte(testProviderKeyTyped), "")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.current().typed == nil, true)
	})
}

func TestSidecarProviderKeysEndASlowCheck(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.text.Covered, source.provider = true, make(chan struct{})
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.Connect(sidecar.ProviderKeyAnthropic)
		sidecarViewSettle()
		testProviderKeySubmit(vc)
		testProviderKeyStep(t, vc, SidecarProviderKeyStepChecking)
		vc.Cancel()
		sidecarViewSettle()
		testProviderKeyStep(t, vc, "")
		// nor does a hidden screen wait for it: the key's field shows again
		vc.Connect(sidecar.ProviderKeyAnthropic)
		sidecarViewSettle()
		testProviderKeySubmit(vc)
		vc.Stop()
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepKey).KeyAgain, true)
		close(source.provider)
		sidecarViewSettle()
		testProviderKeyStep(t, vc, SidecarProviderKeyStepKey)
		connect.AssertEqual(t, source.taken(), []string{"terms anthropic", "terms anthropic"})
	})
}

func TestSidecarProviderKeysReplace(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.text.Covered, source.provider = true, make(chan struct{})
		gone := testProviderKeyView("custom", "work")
		gone.State, gone.Address, gone.Models = sidecar.ProviderKeyViewTypeAgain, "", nil
		unread := testProviderKeyView("custom", "")
		unread.Slug, unread.State, unread.Models = "customkey", sidecar.ProviderKeyViewTypeAgain, nil
		source.views = []*sidecar.ProviderKeyView{testProviderKeyView("anthropic", ""), gone, unread}
		vc, _ := openTestProviderKeys(ownerCtx, t, source)

		// the models and the limit stay, and nothing is asked about them
		vc.Replace("anthropickey")
		sidecarViewSettle()
		testProviderKeySubmit(vc)
		testProviderKeyStep(t, vc, SidecarProviderKeyStepChecking)
		// it may be saved by now, so it runs to its answer
		vc.Cancel()
		vc.Stop()
		sidecarViewSettle()
		testProviderKeyStep(t, vc, SidecarProviderKeyStepChecking)
		vc.Start()
		close(source.provider)
		sidecarViewSettle()
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, []any{source.taken(), source.choice == nil}, []any{[]string{"terms anthropic", "connect anthropic"}, true})

		// an address typed on a removed device counts for nothing
		vc.Replace("workkey")
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepAddress)
		connect.AssertEqual(t, []any{step.Act, step.Address}, []any{SidecarProviderKeyActReplace, ""})
		vc.SubmitAddress("", "https://models.example.net/v1")
		sidecarViewSettle()
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepTerms)
		testProviderKeySubmit(vc)
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, source.taken()[4:], []string{"check custom work https://models.example.net/v1", "connect custom work https://models.example.net/v1"})

		// one whose name doesn't read asks for that too
		vc.Replace("customkey")
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepAddress)
		connect.AssertEqual(t, []any{step.Act, step.Name, step.Address}, []any{SidecarProviderKeyActConnect, "", ""})
		vc.SubmitAddress("home", "https://models.example.org/v1")
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms)
		connect.AssertEqual(t, []any{step.Name, step.Host}, []any{"home", "models.example.org"})
	})
}

func TestSidecarProviderKeysChoose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.views = []*sidecar.ProviderKeyView{testProviderKeyView("anthropic", "")}
		source.delay = 90 * time.Second
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.Choose("anthropickey")
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		keys, chosen := testProviderKeyModels(step)
		connect.AssertEqual(t, []any{step.ListState, keys, chosen}, []any{SidecarProviderKeyListLoading, []string{"model-first", "model-own"}, []string{"model-first", "model-own"}})
		vc.SetModel("model-first", false)
		sidecarViewSettle()
		sidecarViewSettle()

		// what is chosen stands before the rest, and nothing moves as it is left out
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		keys, chosen = testProviderKeyModels(step)
		connect.AssertEqual(t, []any{step.ListState, keys, chosen}, []any{
			SidecarProviderKeyListReady, []string{"model-own", "model-first", "model-second", "model-old", "model-picture"}, []string{"model-own"},
		})
		vc.SetModel("model-old", true)
		vc.SetModel("model-picture", true)
		vc.SetModelPrice("model-own", "0", "0.025")
		vc.SetModelWindow("model-own", 64_000)
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		again, chosen := testProviderKeyModels(step)
		connect.AssertEqual(t, []any{again, chosen, step.UnpricedCount}, []any{keys, []string{"model-own", "model-old"}, 0})
		own := step.Models.Get(0)
		connect.AssertEqual(t, []any{own.PriceKnown, own.InputNanoUsd, own.OutputNanoUsd, own.PriceIsPersons, own.WindowTokenCount, own.WindowAssumed, step.Models.Get(4).CanChoose},
			[]any{true, int64(0), int64(25_000_000), true, int64(64_000), false, false})

		// a wrong amount leaves the last one
		vc.SetLimit("12")
		for _, amount := range []string{"", "0", "-1", "1,5", "many"} {
			vc.SetLimit(amount)
			sidecarViewSettle()
			step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
			connect.AssertEqual(t, []any{step.ErrorId, step.LimitNanoUsd, step.CanSave}, []any{SidecarProviderKeyErrorAmount, int64(12_000_000_000), false})
		}
		// it stays wrong whatever else is chosen, so the field never shows
		// another limit than the one that is saved
		vc.SetModel("model-old", false)
		vc.SetModel("model-old", true)
		sidecarViewSettle()
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.ErrorId, step.CanSave, source.taken()}, []any{SidecarProviderKeyErrorAmount, false, []string{"recheck anthropickey"}})
		vc.SetLimit("12.50")
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.ErrorId, step.LimitText, step.CanSave, step.Models.Get(0).InputText, step.Models.Get(0).OutputText}, []any{"", "12.5", true, "0", "0.025"})
		vc.SetModelPrice("model-old", "1", "x")
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices).ErrorId, SidecarProviderKeyErrorAmount)
		// a model that is left out takes its wrong price with it
		vc.SetModel("model-old", false)
		vc.SetModel("model-old", true)
		vc.SetNoLimit()
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices).CanSave, true)
		// who goes back to a limit has no "no limit" left while the field is empty
		vc.SetLimit("")
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.NoLimit, step.LimitNanoUsd, step.LimitText, step.ErrorId, step.CanSave}, []any{false, int64(0), "", SidecarProviderKeyErrorAmount, false})
		vc.SetNoLimit()
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices).CanSave, true)
		source.update(func() { source.delay = 0 })
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, source.taken(), []string{"recheck anthropickey", "choose anthropickey"})
		choice := source.choice
		connect.AssertEqual(t, []any{choice.NoLimit, choice.LimitNanoUsd, choice.Models[0].Id, choice.Models[0].Window, choice.Models[1].Id, choice.Models[1].Price == nil},
			[]any{true, int64(0), "model-own", int64(64_000), "model-old", true})
	})
}

// Two devices that change a key at once: what the other did is told, what this
// person chose stays, and nothing is sent for what was not shown.
func TestSidecarProviderKeysChangedMeanwhile(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.views = []*sidecar.ProviderKeyView{testProviderKeyView("anthropic", "")}
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.Choose("anthropickey")
		sidecarViewSettle()
		vc.SetLimit("7")
		sidecarViewSettle()
		shown := testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		other := testProviderKeyView("anthropic", "")
		other.LimitNanoUsd = 30_000_000_000
		source.set(other)
		vc.Proceed(shown.Revision)
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.Changed, step.LimitNanoUsd, len(source.taken())}, []any{true, int64(7_000_000_000), 1})

		// a change that this device has not heard of is found before the write
		later := testProviderKeyView("anthropic", "")
		later.LimitNanoUsd = 40_000_000_000
		source.update(func() { source.views = []*sidecar.ProviderKeyView{later} })
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepChoices)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.ErrorAct, snapshot.ErrorKey, snapshot.ErrorId, len(source.taken())},
			[]any{SidecarProviderKeyActChoose, "anthropickey", SidecarProviderKeyErrorChanged, 1})

		// one that is gone closes what was open about it
		vc.OpenKey("anthropickey")
		vc.Remove("anthropickey")
		sidecarViewSettle()
		testProviderKeyStep(t, vc, SidecarProviderKeyStepConfirm)
		source.set()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Step == nil, snapshot.Page == nil, snapshot.ErrorId}, []any{true, true, SidecarProviderKeyErrorChanged})
		vc.ClearError()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, "")
	})
}

func TestSidecarProviderKeysRemoveCheckAndAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		key := testProviderKeyView("anthropic", "")
		key.FormerSidecarIds = []sidecar.Id{sidecar.NewId()}
		key.Unconfirmed = &sidecar.ProviderKeyUnconfirmedView{SavedMs: 44}
		source.views = []*sidecar.ProviderKeyView{key}
		vc, _ := openTestProviderKeys(ownerCtx, t, source)

		// an answer is to what was shown
		vc.AnswerChoices("anthropickey", "older", true)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().ErrorAct, vc.GetSnapshot().ErrorId, len(source.taken())}, []any{SidecarProviderKeyActAnswer, SidecarProviderKeyErrorChanged, 0})
		vc.KeepKey("anthropickey", testProviderKeyRow(t, vc, "anthropickey").Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.taken()), 0)
		vc.AnswerChoices("anthropickey", testProviderKeyRow(t, vc, "anthropickey").Revision, false)
		sidecarViewSettle()
		answered := *key
		answered.Unconfirmed = nil
		source.set(&answered)
		vc.KeepKey("anthropickey", testProviderKeyRow(t, vc, "anthropickey").Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.taken(), []string{"answer anthropickey 44 false", "keep anthropickey 1"})

		source.update(func() {
			source.refusal = sidecar.ProviderKeyAnswer{Refused: "not taken", Fault: sidecar.ProviderKeyFaultLimit, ProviderText: sidecar.NewProviderWords(testProviderKeyWords)}
		})
		vc.CheckAgain("anthropickey")
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Step == nil, snapshot.ErrorAct, snapshot.ErrorId, snapshot.ProviderText}, []any{true, SidecarProviderKeyActCheck, SidecarProviderKeyErrorLimit, testProviderKeyWords})

		vc.OpenKey("anthropickey")
		vc.Remove("anthropickey")
		sidecarViewSettle()
		source.update(func() { source.views = nil })
		// another device removed it first, so there is nothing to say of it
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepConfirm)
		connect.AssertEqual(t, []any{vc.GetSnapshot().ErrorId, vc.GetSnapshot().RemovedName}, []any{SidecarProviderKeyErrorChanged, ""})
		source.set(&answered)
		vc.Remove("anthropickey")
		sidecarViewSettle()
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepConfirm)
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.RemovedName, snapshot.RemovedKeyPageUrl, snapshot.ErrorId, snapshot.Page == nil}, []any{"Anthropic", "https://platform.claude.com/keys/api-keys", "", true})
		connect.AssertEqual(t, source.taken()[3:], []string{"remove anthropickey"})
	})
}

func TestSidecarProviderKeysOtherPrograms(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		here, there := sidecar.NewId(), sidecar.NewId()
		key := testProviderKeyView("anthropic", "")
		key.Apps = []*sidecar.ProviderKeyAppView{
			{SidecarId: here, Harness: sidecar.HarnessModelsClaudeCode, Here: true}, {SidecarId: here, Harness: sidecar.HarnessModelsCodex, Here: true, Allowed: true},
			{SidecarId: there, Harness: sidecar.HarnessModelsCodex, Allowed: true},
		}
		source.views, source.names = []*sidecar.ProviderKeyView{key}, map[string]string{there.String(): "Studio"}
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		vc.OpenKey("anthropickey")
		sidecarViewSettle()
		apps := []string{}
		for _, app := range vc.GetSnapshot().Page.Apps.getAll() {
			apps = append(apps, fmt.Sprintf("%s %s here=%v on=%v can=%v", app.Name, app.DeviceName, app.Here, app.Allowed, app.CanAllow))
		}
		connect.AssertEqual(t, apps, []string{"Claude Code  here=true on=false can=true", "Codex  here=true on=true can=true", "Codex Studio here=false on=true can=false"})

		// on only after the whole text, off at once
		vc.SetAllowed("anthropickey", sidecar.HarnessModelsClaudeCode, true)
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepWarning)
		if !strings.Contains(step.Text, "Claude Code on this computer can then spend from your Anthropic key") || len(source.taken()) != 0 {
			t.Errorf("the warning is %q after %v", step.Text, source.taken())
		}
		testProviderKeyProceed(t, vc, SidecarProviderKeyStepWarning)
		vc.SetAllowed("anthropickey", sidecar.HarnessModelsCodex, false)
		sidecarViewSettle()
		connect.AssertEqual(t, source.taken(), []string{"allow anthropickey claude true", "allow anthropickey codex false"})

		// not without a limit, also when it goes while the text is read
		vc.SetAllowed("anthropickey", sidecar.HarnessModelsClaudeCode, true)
		sidecarViewSettle()
		open := *key
		open.NoLimit, open.LimitNanoUsd = true, 0
		source.set(&open)
		connect.AssertEqual(t, []any{vc.GetSnapshot().Step == nil, vc.GetSnapshot().ErrorId}, []any{true, SidecarProviderKeyErrorChanged})
		vc.SetAllowed("anthropickey", sidecar.HarnessModelsClaudeCode, true)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().ErrorId, len(source.taken())}, []any{SidecarProviderKeyErrorNeedsLimit, 2})
	})
}

func TestSidecarProviderKeysPageAndReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.views = []*sidecar.ProviderKeyView{testProviderKeyView("anthropic", "")}
		source.uses = []*sidecarProviderKeyUse{
			{slug: "anthropickey", model: "model-first", month: sidecarProviderKeySpan{nanoUsd: 5, inputTokens: 6, outputTokens: 7}, allTime: sidecarProviderKeySpan{nanoUsd: 8, notReported: 2}},
			{slug: "anthropickey", model: "model-removed"}, {slug: "openaikey", model: "model-first"},
		}
		vc, app := openTestProviderKeys(ownerCtx, t, source)
		connect.AssertEqual(t, source.counts["usage"], 0)
		vc.OpenKey("nokey")
		vc.OpenKey("anthropickey")
		sidecarViewSettle()
		page := vc.GetSnapshot().Page
		connect.AssertEqual(t, []any{page.Usage.Len(), page.Usage.Get(0).Name, page.Usage.Get(0).MonthNanoUsd, page.Usage.Get(0).NotReportedCallCount, page.Usage.Get(1).Name, page.Models.Get(1).Title},
			[]any{2, "First", int64(5), int64(2), "model-removed", "model-own"})

		// what the provider sees can be read again, and asks for nothing
		source.update(func() { source.text.Covered = true })
		vc.ReadTerms("anthropickey")
		sidecarViewSettle()
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepTerms)
		connect.AssertEqual(t, []any{step.Act, step.Revision, step.Text}, []any{SidecarProviderKeyActRead, "", "Uses your own key."})
		vc.Proceed("")
		vc.Cancel()
		sidecarViewSettle()
		testProviderKeyStep(t, vc, "")
		connect.AssertEqual(t, source.taken(), []string{"terms anthropic"})

		// a read that changes nothing tells nothing
		calls := app.calls()
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, app.calls(), calls)
		// and one that fails keeps what is shown
		source.update(func() { source.readErr = &sidecarReadError{offline: true} })
		vc.Refresh()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Read.Stale, snapshot.Keys.Len()}, []any{SidecarReadContent, SidecarStaleOffline, 5})
		// a device that is no person's sees none
		source.update(func() { source.readErr = &sidecarReadError{state: SidecarReadNotAllowed} })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Keys.Len(), snapshot.Page == nil}, []any{SidecarReadNotAllowed, 0, true})
	})
}

// A person who signs out while a key is typed leaves nothing of it.
func TestSidecarProviderKeysOfAPersonWhoLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		vc, _ := openTestProviderKeys(ownerCtx, t, source)
		testProviderKeyToChoices(t, vc)
		held := vc.current().typed.key
		source.update(func() { source.left = true })
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Step == nil, len(bytes.Trim(held, "\x00"))}, []any{SidecarReadNotAllowed, true, 0})
		vc.Proceed("any")
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.taken()), 3)
	})
}

func TestSidecarProviderKeysManyModels(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProviderKeysSource()
		source.text.Covered, source.listed = true, nil
		for i := range 1000 {
			source.listed = append(source.listed, &sidecar.ProviderKeyListed{Id: fmt.Sprintf("maker/model-%04d", i), Title: fmt.Sprintf("Model %d", i), Fit: sidecar.ProviderKeyFitYes, Window: 1000})
		}
		vc, app := openTestProviderKeys(ownerCtx, t, source)
		vc.Connect(sidecar.ProviderKeyOpenRouter)
		sidecarViewSettle()
		testProviderKeySubmit(vc)
		step := testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		// nothing is taken for the person where nothing is the newest
		connect.AssertEqual(t, []any{step.Models.Len(), step.ModelCount, step.MoreModels, step.ChosenCount, step.CanSave}, []any{100, 1000, true, 0, false})
		vc.MoreModels()
		sidecarViewSettle()
		connect.AssertEqual(t, testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices).Models.Len(), 200)
		vc.SetModelQuery("MODEL 77")
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		// 077, 177 to 977 and 770 to 779
		connect.AssertEqual(t, []any{step.ModelCount, step.MoreModels}, []any{19, false})
		vc.SetModelQuery("")

		// a burst of presses is told in few calls, and 64 is the most
		calls := app.calls()
		for i := range 70 {
			vc.SetModel(fmt.Sprintf("maker/model-%04d", i), true)
		}
		sidecarViewSettle()
		step = testProviderKeyStep(t, vc, SidecarProviderKeyStepChoices)
		connect.AssertEqual(t, []any{step.ChosenCount, step.ErrorId, step.UnpricedCount}, []any{64, SidecarProviderKeyErrorManyModels, 64})
		if told := app.calls() - calls; 8 < told {
			t.Errorf("%d calls of the listener for one burst", told)
		}
		cost := sidecarBindingCostOf(t, vc.GetSnapshot())
		t.Logf("choices of 1000 listed models: %s", cost)
		if 40_000 < cost.jsonByteCount || 2000 < cost.callCount {
			t.Errorf("a snapshot of 1000 listed models costs %s", cost)
		}
	})
}

// A press in a long list costs what its page costs, not the list's length.
func TestSidecarProviderKeysPressCost(t *testing.T) {
	costs := map[int]sidecarUpdateCost{}
	for _, count := range []int{200, 2000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestProviderKeysSource()
			source.text.Covered, source.listed = true, nil
			for i := range count {
				source.listed = append(source.listed, &sidecar.ProviderKeyListed{Id: fmt.Sprintf("maker/model-%04d", i), Fit: sidecar.ProviderKeyFitYes, Window: 1000})
			}
			vc, app := openTestProviderKeys(ownerCtx, t, source)
			app.keepNone = true
			vc.Connect(sidecar.ProviderKeyOpenRouter)
			sidecarViewSettle()
			testProviderKeySubmit(vc)
			costs[count] = measureSidecarUpdate(t, func(i int) {
				vc.SetModel("maker/model-0003", i%2 == 0)
				sidecarViewSettle()
			})
		})
	}
	checkSidecarUpdateCost(t, "a press in the list of models", costs[200], costs[2000])
}

// Every error of the core is told by an id that the apps have words for, and one
// that a daemon tells by its words is the same one.
func TestSidecarProviderKeysErrors(t *testing.T) {
	for _, told := range sidecarProviderKeyErrors {
		connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyActError(fmt.Errorf("%w: more", told.err))), told.id)
		connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyActError(&sidecarControlError{Message: told.err.Error() + ": more"})), told.id)
	}
	for text, id := range map[string]string{
		"http://a.example.net": SidecarProviderKeyErrorAddressHttps, "https://a.example.net?key=1": SidecarProviderKeyErrorAddressForm, "https://ur.io/v1": SidecarProviderKeyErrorAddressOwn,
	} {
		_, err := sidecar.ParseProviderKeyAddress(text, nil)
		connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyActError(err)), id)
		connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyActError(&sidecarControlError{Message: err.Error()})), id)
	}
	form := fmt.Errorf("%w: a key has no space in it", sidecar.ErrProviderKeyInvalid)
	connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyDraftError(form)), SidecarProviderKeyErrorKeyForm)
	connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyActError(form)), SidecarProviderKeyErrorFailed)
	connect.AssertEqual(t, sidecarProviderKeyErrorOf(sidecarProviderKeyActError(errSidecarRemoteOffline)), SidecarProviderKeyErrorOffline)
	connect.AssertEqual(t, sidecarProviderKeyErrorOf(context.Canceled), "")
	connect.AssertEqual(t, sidecarProviderKeyErrorOf(errors.New("a word of the provider's")), SidecarProviderKeyErrorFailed)
	for _, fault := range []sidecar.ProviderKeyFault{
		sidecar.ProviderKeyFaultRefused, sidecar.ProviderKeyFaultLimit, sidecar.ProviderKeyFaultBusy, sidecar.ProviderKeyFaultModel, sidecar.ProviderKeyFaultRegion,
		sidecar.ProviderKeyFaultWorkspace, sidecar.ProviderKeyFaultRequest, sidecar.ProviderKeyFaultServer,
	} {
		connect.AssertEqual(t, slices.Contains([]string{
			SidecarProviderKeyErrorRefused, SidecarProviderKeyErrorLimit, SidecarProviderKeyErrorBusy, SidecarProviderKeyErrorModel, SidecarProviderKeyErrorRegion,
			SidecarProviderKeyErrorWorkspace, SidecarProviderKeyErrorRequest, SidecarProviderKeyErrorProvider,
		}, sidecarProviderKeyAnswerOf(&sidecar.ProviderKeyAnswer{Refused: "no", Fault: fault})), true)
	}
}
