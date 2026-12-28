//go:build !ios_extension && !js

package sdk

// The page of the privacy tiers over a core that is not real. Each test plays the
// person, who sees only what the snapshot has.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A core with a page. Safe for concurrent use.
type testModelTiersSource struct {
	stateLock sync.Mutex
	left      bool
	pageRead  *sidecar.ModelTiersPage
	setErr    error
	acceptErr error
	// of a change of the switches
	setDelay time.Duration
	calls    []string
	changed  func()
}

func testModelTiersPage() *sidecar.ModelTiersPage {
	company := func(id string, name string, kind string) *sidecar.ModelTierCompany {
		return &sidecar.ModelTierCompany{DisclosureId: id, Name: name, Kind: kind}
	}
	return &sidecar.ModelTiersPage{
		Title: "Who can read your work", Note: "A model reads what you send it.", CanAccept: true, CanSet: true,
		Text: &sidecar.ComputeDisclosureView{Id: sidecar.ComputeDisclosureIdModelTiers, Version: 2, Revision: 1, Locale: "en"},
		Tiers: []*sidecar.ModelTierState{
			{Tier: sidecar.ModelTierEnterprise, Text: "Nobody can read it.", On: true, Companies: []*sidecar.ModelTierCompany{
				company("inference:local", "", SidecarModelTierCompanyOwnDevice), company("inference:tinfoil", "Tinfoil", SidecarModelTierCompanyModel),
			}},
			{Tier: sidecar.ModelTierLight, Text: "The holder of the machine could.", On: true, Companies: []*sidecar.ModelTierCompany{
				company("inference:chutes", "Chutes", SidecarModelTierCompanyModel), company("search:brave", "Brave", SidecarModelTierCompanySearch),
			}},
			{Tier: sidecar.ModelTierNotPrivate, Text: "The company can.", On: true, Companies: []*sidecar.ModelTierCompany{
				company("inference:engy", "engy", SidecarModelTierCompanyModel), company("search:parallel", "Parallel", SidecarModelTierCompanySearch),
				company("key:custom", "", SidecarModelTierCompanyKey),
			}},
		},
	}
}

// Changes what the core says, as a new value, and tells of it.
func (self *testModelTiersSource) update(change func(source *testModelTiersSource, page *sidecar.ModelTiersPage)) {
	self.stateLock.Lock()
	page := *self.pageRead
	text := *page.Text
	page.Text = &text
	page.Tiers = nil
	for _, tier := range self.pageRead.Tiers {
		copied := *tier
		copied.Companies = nil
		for _, company := range tier.Companies {
			named := *company
			copied.Companies = append(copied.Companies, &named)
		}
		page.Tiers = append(page.Tiers, &copied)
	}
	change(self, &page)
	self.pageRead = &page
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

func (self *testModelTiersSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testModelTiersSource) called(call string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, call)
}

func (self *testModelTiersSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testModelTiersSource) page(ctx context.Context) (*sidecar.ModelTiersPage, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pageRead, nil
}

func (self *testModelTiersSource) set(ctx context.Context, change *sidecar.InferModelsChange) error {
	self.stateLock.Lock()
	err, delay := self.setErr, self.setDelay
	self.stateLock.Unlock()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return waitErr
	}
	self.called(fmt.Sprintf("set %v", *change.Tiers))
	if err != nil {
		return err
	}
	self.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
		for _, tier := range page.Tiers {
			tier.On = slices.Contains(*change.Tiers, tier.Tier)
		}
	})
	return nil
}

func (self *testModelTiersSource) accept(ctx context.Context, shown *sidecar.ComputeDisclosureView) error {
	self.called(fmt.Sprintf("accept %s %d.%d %s", shown.Id, shown.Version, shown.Revision, shown.Locale))
	self.stateLock.Lock()
	err := self.acceptErr
	self.stateLock.Unlock()
	if err != nil {
		return err
	}
	self.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
		page.Accepted, page.CanAccept = true, false
	})
	return nil
}

func (self *testModelTiersSource) opened(ctx context.Context, shown *sidecar.ComputeDisclosureView) error {
	self.called(fmt.Sprintf("opened %d", shown.Version))
	self.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
		for _, tier := range page.Tiers {
			for _, company := range tier.Companies {
				company.New = false
			}
		}
	})
	return nil
}

func (self *testModelTiersSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	self.called("read " + id)
	return &SidecarDisclosureText{Id: id, Version: 4}, nil
}

func (self *testModelTiersSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changed = changed
	return newSub(func() {})
}

func testModelTiersShown(t *testing.T, test func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testModelTiersSource{pageRead: testModelTiersPage()}
		vc := newSidecarModelTiersViewController(ownerCtx, source, defaultSidecarViewSettings())
		defer vc.Close()
		vc.Start()
		sidecarViewSettle()
		test(t, vc, source)
	})
}

func testModelTierRow(t *testing.T, snapshot *SidecarModelTiersSnapshot, tierId string) *SidecarModelTierRow {
	t.Helper()
	for _, row := range snapshot.Tiers.getAll() {
		if row.TierId == tierId {
			return row
		}
	}
	t.Fatalf("%s is not on the page", tierId)
	return nil
}

// The page is what the core said, in its order, with nothing accepted by opening
// it.
func TestSidecarModelTiersPage(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.Title, snapshot.Note, snapshot.Locale}, []string{"Who can read your work", "A model reads what you send it.", "en"})
		connect.AssertEqual(t, []any{snapshot.Accepted, snapshot.CanAccept, snapshot.Changed, snapshot.TiersOffCount}, []any{false, true, false, 0})
		shown := []string{}
		for _, row := range snapshot.Tiers.getAll() {
			for _, company := range row.Companies.getAll() {
				shown = append(shown, row.TierId+" "+company.KindId+" "+company.Name)
			}
		}
		connect.AssertEqual(t, shown, []string{
			"enterprise own_device ", "enterprise model Tinfoil", "light model Chutes", "light search Brave",
			"not_private model engy", "not_private search Parallel", "not_private key ",
		})
		connect.AssertEqual(t, source.take(), "")

		vc.OpenCompany(testModelTierRow(t, snapshot, SidecarModelTierLight).Companies.Get(0).Key)
		sidecarViewSettle()
		company := vc.GetSnapshot().Company
		connect.AssertEqual(t, []any{company.Name, company.TierId, company.Text.Id}, []any{"Chutes", SidecarModelTierLight, "inference:chutes"})
		connect.AssertEqual(t, source.take(), "read inference:chutes")
		vc.CloseCompany()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Company == nil, true)
	})
}

// A page that lacks a tier, a text or a name shows nothing at all: a missing tier
// must not look like one that is off, nor a missing company like none.
func TestSidecarModelTiersPageIsWholeOrNotShown(t *testing.T) {
	connect.AssertEqual(t, sidecarCheckModelTiers(testModelTiersPage()), nil)
	connect.AssertEqual(t, sidecarCheckModelTiers(nil) != nil, true)
	for name, change := range map[string]func(page *sidecar.ModelTiersPage){
		"no text to accept":  func(page *sidecar.ModelTiersPage) { page.Text = nil },
		"another disclosure": func(page *sidecar.ModelTiersPage) { page.Text.Id = "search:parallel" },
		"no version":         func(page *sidecar.ModelTiersPage) { page.Text.Version = 0 },
		"no title":           func(page *sidecar.ModelTiersPage) { page.Title = "" },
		"no note":            func(page *sidecar.ModelTiersPage) { page.Note = "" },
		"two tiers":          func(page *sidecar.ModelTiersPage) { page.Tiers = page.Tiers[:2] },
		"a tier twice":       func(page *sidecar.ModelTiersPage) { page.Tiers[1] = page.Tiers[0] },
		"another order":      func(page *sidecar.ModelTiersPage) { slices.Reverse(page.Tiers) },
		"a tier not known":   func(page *sidecar.ModelTiersPage) { page.Tiers[2].Tier = "friends" },
		"a tier with no text": func(page *sidecar.ModelTiersPage) {
			page.Tiers[2].Text = ""
		},
		"a company with no name": func(page *sidecar.ModelTiersPage) { page.Tiers[1].Companies[0].Name = "" },
		"a company with no text": func(page *sidecar.ModelTiersPage) { page.Tiers[1].Companies[0].DisclosureId = "" },
	} {
		page := testModelTiersPage()
		change(page)
		if sidecarCheckModelTiers(page) == nil {
			t.Errorf("a page with %s is shown", name)
		}
	}
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		first := testModelTiersPage()
		first.Tiers = first.Tiers[:1]
		held := newSidecarModelTiersViewController(vc.ctx, &testModelTiersSource{pageRead: first}, defaultSidecarViewSettings())
		defer held.Close()
		held.Start()
		sidecarViewSettle()
		snapshot := held.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Tiers.Len(), snapshot.CanAccept, snapshot.TiersOffCount}, []any{0, false, 0})
		connect.AssertEqual(t, snapshot.Read.State == SidecarReadContent, false)
		held.Accept(snapshot.TextVersion)
		held.SetTier(SidecarModelTierNotPrivate, false)
		sidecarViewSettle()
		connect.AssertEqual(t, held.source.(*testModelTiersSource).take(), "")
	})
}

// Accept is of the texts that were shown. Where they changed under the person's
// finger nothing is accepted, and the new ones are shown as changed.
func TestSidecarModelTiersAcceptIsOfWhatWasShown(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		shown := vc.GetSnapshot().TextVersion
		// a company that joins changes no text
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			page.Tiers[1].Companies = append(page.Tiers[1].Companies, &sidecar.ModelTierCompany{DisclosureId: "enclave:hetzner", Name: "Hetzner", Kind: SidecarModelTierCompanyEnclave})
		})
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().TextVersion, shown)
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			page.Text.Version, page.Tiers[1].Text = 3, "The holder can."
		})
		sidecarViewSettle()
		vc.Accept(shown)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Accepted, snapshot.CanAccept, snapshot.Changed, shown < snapshot.TextVersion}, []any{false, true, true, true})
		connect.AssertEqual(t, source.take(), "")

		vc.Accept(snapshot.TextVersion)
		vc.Accept(snapshot.TextVersion)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Accepted, snapshot.CanAccept, snapshot.Changed, snapshot.Accepting}, []any{true, false, false, false})
		connect.AssertEqual(t, source.take(), "accept models:tiers 3.1 en")
	})
}

// The core may know of a change before the page does.
func TestSidecarModelTiersAcceptThatTheCoreRefused(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			source.acceptErr = sidecar.ErrDisclosureChanged
		})
		vc.Accept(vc.GetSnapshot().TextVersion)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Accepted, snapshot.Changed, snapshot.ErrorAct}, []any{false, true, ""})
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			source.acceptErr = errors.New("the disk is full")
		})
		vc.Accept(vc.GetSnapshot().TextVersion)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Accepted, snapshot.CanAccept, snapshot.ErrorAct}, []any{false, true, SidecarModelTiersActAccept})
	})
}

// A run that waits must not start with a tier that was just turned off: the switch
// is saved before the acceptance goes, and one that wasn't saved ends it.
func TestSidecarModelTiersSwitchIsSavedBeforeTheAcceptance(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			source.setDelay, source.setErr = time.Second, errors.New("refused")
		})
		textVersion := vc.GetSnapshot().TextVersion
		vc.SetTier(SidecarModelTierNotPrivate, false)
		vc.Accept(textVersion)
		synctest.Wait()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{testModelTierRow(t, snapshot, SidecarModelTierNotPrivate).On, snapshot.Accepting, snapshot.TiersOffCount}, []any{false, true, 1})
		connect.AssertEqual(t, source.take(), "")
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{testModelTierRow(t, snapshot, SidecarModelTierNotPrivate).On, snapshot.Accepting, snapshot.Accepted, snapshot.ErrorAct},
			[]any{true, false, false, SidecarModelTiersActSet})
		connect.AssertEqual(t, source.take(), "set [enterprise light]")

		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) { source.setErr = nil })
		vc.SetTier(SidecarModelTierNotPrivate, false)
		vc.Accept(textVersion)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{testModelTierRow(t, snapshot, SidecarModelTierNotPrivate).On, snapshot.Accepted, snapshot.ErrorAct}, []any{false, true, ""})
		connect.AssertEqual(t, source.take(), "set [enterprise light], accept models:tiers 2.1 en")
	})
}

// Texts that changed while a switch was being saved were not shown when the person
// accepted: nothing is accepted, and they are shown as changed.
func TestSidecarModelTiersAcceptanceThatWaitedIsOfWhatWasShown(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) { source.setDelay = 10 * time.Second })
		sidecarViewSettle()
		textVersion := vc.GetSnapshot().TextVersion
		vc.SetTier(SidecarModelTierNotPrivate, false)
		vc.Accept(textVersion)
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Accepting, true)
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			page.Text.Version, page.Tiers[1].Text = 3, "The holder can."
		})
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Accepted, snapshot.Accepting, snapshot.CanAccept, snapshot.Changed, textVersion < snapshot.TextVersion},
			[]any{false, false, true, true, true})
		connect.AssertEqual(t, source.take(), "set [enterprise light]")

		vc.Accept(snapshot.TextVersion)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Accepted, true)
		connect.AssertEqual(t, source.take(), "accept models:tiers 3.1 en")
	})
}

// Each change says every switch, so one that wasn't saved is saved with the next,
// and nothing says then that it wasn't.
func TestSidecarModelTiersSwitchIsSavedWithTheNext(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			source.setDelay, source.setErr = 10*time.Second, errors.New("refused")
		})
		vc.SetTier(SidecarModelTierNotPrivate, false)
		vc.SetTier(SidecarModelTierLight, false)
		synctest.Wait()
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) { source.setErr = nil })
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{testModelTierRow(t, snapshot, SidecarModelTierNotPrivate).On, testModelTierRow(t, snapshot, SidecarModelTierLight).On, snapshot.ErrorAct, snapshot.ErrorId},
			[]any{false, false, "", ""})
		connect.AssertEqual(t, source.take(), "set [enterprise light], set [enterprise]")
	})
}

// An admin's word locks a switch and names them, and the last tier that is on can't
// be turned off. The person's own choice under the admin's is kept.
func TestSidecarModelTiersLocks(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			page.Tiers[2].NetworkOff, page.Tiers[2].NetworkOffBy, page.Tiers[2].NetworkOffAtMs = true, "Ada", 1_700_000_000_000
		})
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		locked := testModelTierRow(t, snapshot, SidecarModelTierNotPrivate)
		connect.AssertEqual(t, []any{locked.On, locked.CanChange, locked.LockId, locked.LockByName, locked.LockMillis},
			[]any{false, false, SidecarModelTierLockNetwork, "Ada", int64(1_700_000_000_000)})
		connect.AssertEqual(t, snapshot.TiersOffCount, 1)
		vc.SetTier(SidecarModelTierNotPrivate, true)
		sidecarViewSettle()
		connect.AssertEqual(t, source.take(), "")

		vc.SetTier(SidecarModelTierLight, false)
		vc.SetTier(SidecarModelTierEnterprise, false)
		sidecarViewSettle()
		last := testModelTierRow(t, vc.GetSnapshot(), SidecarModelTierEnterprise)
		connect.AssertEqual(t, []any{last.On, last.CanChange, last.LockId}, []any{true, false, SidecarModelTierLockLast})
		connect.AssertEqual(t, source.take(), "set [enterprise not_private]")

		// a device that may not change the settings shows them all the same
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) { page.CanSet = false })
		sidecarViewSettle()
		vc.SetTier(SidecarModelTierLight, true)
		sidecarViewSettle()
		light := testModelTierRow(t, vc.GetSnapshot(), SidecarModelTierLight)
		connect.AssertEqual(t, []any{light.On, light.CanChange, light.LockId}, []any{false, false, SidecarModelTierLockNone})
		connect.AssertEqual(t, source.take(), "")
	})
}

// What is new is marked for as long as the page is open, though the core is told at
// once that it was opened, and no more the next time.
func TestSidecarModelTiersNewMarks(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) {
			page.Tiers[1].Companies[0].New, page.Tiers[1].Companies[0].OffRule = true, "region"
		})
		sidecarViewSettle()
		company := func() *SidecarModelTierCompanyRow {
			return testModelTierRow(t, vc.GetSnapshot(), SidecarModelTierLight).Companies.Get(0)
		}
		connect.AssertEqual(t, []any{company().IsNew, company().OffId}, []any{true, SidecarModelTierCompanyOffRegion})
		connect.AssertEqual(t, source.take(), "opened 2")
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, company().IsNew, true)
		connect.AssertEqual(t, source.take(), "")
		vc.Stop()
		sidecarViewSettle()
		vc.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, company().IsNew, false)
	})
}

// Another person at the device sees nothing of the page, and accepts nothing.
func TestSidecarModelTiersAreThePersons(t *testing.T) {
	testModelTiersShown(t, func(t *testing.T, vc *SidecarModelTiersViewController, source *testModelTiersSource) {
		textVersion := vc.GetSnapshot().TextVersion
		source.update(func(source *testModelTiersSource, page *sidecar.ModelTiersPage) { source.left = true })
		vc.Accept(textVersion)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Tiers.Len(), snapshot.CanAccept}, []any{SidecarReadNotAllowed, 0, false})
		connect.AssertEqual(t, source.take(), "")
	})
}

// A company that is in two tiers shows the less private one, and what no page has
// shows no pill.
func TestSidecarModelTierIds(t *testing.T) {
	page := testModelTiersPage()
	page.Tiers[0].Companies = append(page.Tiers[0].Companies, &sidecar.ModelTierCompany{DisclosureId: "enclave:tee-a", Name: "tee-a", Kind: SidecarModelTierCompanyEnclave})
	page.Tiers[1].Companies = append(page.Tiers[1].Companies, &sidecar.ModelTierCompany{DisclosureId: "enclave:tee-a", Name: "tee-a", Kind: SidecarModelTierCompanyEnclave})
	page.Tiers[1].On, page.Tiers[2].NetworkOff = false, true
	ids := sidecarModelTierIdsOf(page)
	connect.AssertEqual(t, []any{ids.of(sidecarModelTierFamilyEnclave, "tee-a"), ids.isOff(sidecarModelTierFamilyEnclave, "tee-a")}, []any{SidecarModelTierLight, true})
	connect.AssertEqual(t, []any{ids.of(sidecarModelTierFamilyProvider, "tinfoil"), ids.isOff(sidecarModelTierFamilyProvider, "tinfoil")}, []any{SidecarModelTierEnterprise, false})
	connect.AssertEqual(t, []any{ids.of(sidecarModelTierFamilySearch, "parallel"), ids.isOff(sidecarModelTierFamilySearch, "parallel")}, []any{SidecarModelTierNotPrivate, true})
	connect.AssertEqual(t, ids.of(sidecarModelTierFamilyPlan, "chatgpt"), "")
	connect.AssertEqual(t, sidecarModelTierIds(nil).of(sidecarModelTierFamilyProvider, "engy"), "")
	connect.AssertEqual(t, []string{sidecarModelTierLower(SidecarModelTierLight, ""), sidecarModelTierLower("", SidecarModelTierEnterprise)}, []string{"", ""})
}
