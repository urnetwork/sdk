//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The setup of a machine in the person's own cloud over a cloud that stands in,
// with what Android's CloudSetupFirstPathTest held.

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
)

type testCloudSource struct {
	testModelTiersNeed
	stateLock sync.Mutex
	answer    sidecarCloudSetupReading
	err       error
	noBrowser bool
	// an app over a daemon: its browser signs in to Google alone
	googleOnly bool
	// whether the browser opened, nil for an app whose session captures the answer
	pageOpens func() bool
	projects  []*SidecarCloudProject
	compared  []*SidecarCloudRegion
	held      []*SidecarCloudMachine
	heldErr   error
	// what an act answers
	actErr error
	// what a delete leaves
	erased sidecarCloudErased
	calls  []string
	// a browser that is open, and a making, each ended by the test
	person chan error
	steps  chan *SidecarCloudMachine
}

func (self *testCloudSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testCloudSource) call(format string, args ...any) (err error) {
	self.set(func() {
		self.calls = append(self.calls, strings.TrimSpace(fmt.Sprintf(format, args...)))
		err = self.actErr
	})
	return
}

func (self *testCloudSource) reading(ctx context.Context) (reading *sidecarCloudSetupReading, err error) {
	self.set(func() {
		answer := self.answer
		reading, err = &answer, self.err
	})
	return
}

func (self *testCloudSource) signInCloudIds() (cloudIds []string) {
	self.set(func() {
		if !self.noBrowser {
			cloudIds = []string{SidecarCloudAmazon, SidecarCloudGoogle}
		}
		if self.googleOnly {
			cloudIds = []string{SidecarCloudGoogle}
		}
	})
	return
}

func (self *testCloudSource) leaveSignIn(signInId string) {
	self.call("leave %s", signInId)
}

// Hands on the page that is set, as a desktop app's browser has it, and counts the
// openings after the first.
func (self *testCloudSource) showPage(paged func(open func() bool, opened bool)) {
	var opens func() bool
	self.set(func() { opens = self.pageOpens })
	if opens == nil {
		return
	}
	paged(func() bool {
		self.call("open page")
		return true
	}, opens())
}

func (self *testCloudSource) signIn(ctx context.Context, paged func(open func() bool, opened bool)) (*sidecarCloudSignIn, error) {
	self.call("sign in")
	self.showPage(paged)
	select {
	case <-ctx.Done():
		self.call("left")
		return nil, ctx.Err()
	case err := <-self.person:
		if err != nil {
			return nil, err
		}
		return &sidecarCloudSignIn{id: "s1", projects: self.projects}, nil
	}
}

func (self *testCloudSource) pickProject(ctx context.Context, signInId string, projectId string) (string, error) {
	return projectId, self.call("project %s %s", signInId, projectId)
}

func (self *testCloudSource) compares(choice SidecarCloudChoice) bool {
	return choice.CloudId == SidecarCloudAmazon
}

func (self *testCloudSource) regions(ctx context.Context, choice SidecarCloudChoice, regionIds []string) ([]*SidecarCloudRegion, error) {
	if err := self.call("regions %s %d", choice.SizeId, choice.DiskGib); err != nil {
		return nil, err
	}
	return self.compared, sidecarViewWait(ctx, time.Second)
}

func (self *testCloudSource) price(ctx context.Context, choice SidecarCloudChoice, services []string) (*sidecarCloudPriced, error) {
	if err := self.call("price %s %s %s %d %t %s", choice.CloudId, choice.RegionId, choice.SizeId, choice.DiskGib, choice.StoreOn, strings.Join(services, " ")); err != nil {
		return nil, err
	}
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	return &sidecarCloudPriced{
		planId: fmt.Sprintf("plan %s %d", choice.RegionId, choice.DiskGib),
		price:  SidecarCloudPrice{MonthlyMicros: choice.DiskGib * 1_000_000},
	}, nil
}

func (self *testCloudSource) making(ctx context.Context, tell func(machine *SidecarCloudMachine)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case machine := <-self.steps:
			tell(machine)
			if machine.StateId != SidecarCloudMachineCreating {
				return nil
			}
		}
	}
}

func (self *testCloudSource) create(ctx context.Context, planId string, tell func(machine *SidecarCloudMachine)) error {
	self.call("create %s", planId)
	return self.making(ctx, tell)
}

func (self *testCloudSource) resume(ctx context.Context, key string, tell func(machine *SidecarCloudMachine)) error {
	self.call("resume %s", key)
	return self.making(ctx, tell)
}

func (self *testCloudSource) machines(ctx context.Context) (machines []*SidecarCloudMachine, err error) {
	self.set(func() { machines, err = slices.Clone(self.held), self.err })
	return
}

func (self *testCloudSource) machine(ctx context.Context, key string) (machine *SidecarCloudMachine, err error) {
	err = self.call("machine %s", key)
	self.set(func() {
		i := slices.IndexFunc(self.held, func(machine *SidecarCloudMachine) bool { return machine.Key == key })
		switch {
		case self.heldErr != nil:
			err = self.heldErr
		case i < 0:
			err = &sidecarCloudRefusal{id: "CLOUD_UNKNOWN_STACK"}
		default:
			copied := *self.held[i]
			machine, err = &copied, nil
		}
	})
	return
}

func (self *testCloudSource) signInTo(ctx context.Context, key string, paged func(open func() bool, opened bool)) error {
	err := self.call("sign in to %s", key)
	if self.showPage(paged); err != nil || self.pageOpens == nil {
		return err
	}
	select {
	case <-ctx.Done():
		self.call("left")
		return ctx.Err()
	case err := <-self.person:
		return err
	}
}

func (self *testCloudSource) start(ctx context.Context, key string) error {
	return self.call("start %s", key)
}

func (self *testCloudSource) stop(ctx context.Context, key string) error {
	return self.call("stop %s", key)
}

func (self *testCloudSource) resize(ctx context.Context, key string, sizeId string, diskGib int64) error {
	return self.call("resize %s %s %d", key, sizeId, diskGib)
}

func (self *testCloudSource) erase(ctx context.Context, key string, withStore bool, removed bool) (*sidecarCloudErased, error) {
	name := "delete"
	if removed {
		name = "deleteRemoved"
	}
	if err := self.call("%s %s %t", name, key, withStore); err != nil {
		return nil, err
	}
	var erased sidecarCloudErased
	self.set(func() { erased = self.erased })
	return &erased, nil
}

func (self *testCloudSource) takeConsoleLink(link string) bool {
	self.call("link %s", link)
	return link == "ur://cloud/aws#right"
}

func (self *testCloudSource) openConsoleAgain() {
	self.call("console")
}

func (self *testCloudSource) forget(ctx context.Context, key string) error {
	return self.call("forget %s", key)
}

// The calls that begin with one of names.
func (self *testCloudSource) called(names ...string) (calls []string) {
	calls = []string{}
	self.set(func() {
		for _, call := range self.calls {
			if slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(call, name) }) {
				calls = append(calls, call)
			}
		}
	})
	return
}

type testCloudSetupPage struct {
	*SidecarCloudSetupViewController
	source *testCloudSource
	member *testShownMember
}

func (self *testCloudSetupPage) settled() *SidecarCloudSetupSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func testCloudSetupPageShown(t *testing.T, purposeId string, resumeKey string, test func(t *testing.T, page *testCloudSetupPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testCloudSetupPage{
			source: &testCloudSource{
				answer:   sidecarCloudSetupReading{listed: testCloudListed(), unhosted: true, canHoldStore: true, storeByteCount: 12 << 30},
				projects: []*SidecarCloudProject{{Id: "sam-home", Name: "Home"}, {Id: "sam-work", Name: "Work", BillingOff: true}},
				person:   make(chan error),
				steps:    make(chan *SidecarCloudMachine),
			},
			member: &testShownMember{},
		}
		page.SidecarCloudSetupViewController = newSidecarCloudSetupViewController(ownerCtx, page.member, page.source, purposeId, resumeKey, defaultSidecarViewSettings())
		page.Start()
		test(t, page)
	})
}

// Only a standard machine that holds the store gets the network's mail: an
// enclave does its search and its mirror, whoever holds the store.
func TestCloudSetupGivesAnEnclaveNoMail(t *testing.T) {
	for _, one := range []struct {
		kindId   string
		unhosted bool
		storeOn  bool
		services []string
	}{
		{SidecarCloudKindIndexer, false, false, []string{"mail", "mirror", "search"}},
		{SidecarCloudKindIndexer, true, true, []string{"mail", "mirror", "search"}},
		{SidecarCloudKindIndexer, true, false, []string{"mirror", "search"}},
		{SidecarCloudKindIndexerEnclave, false, false, []string{"mirror", "search"}},
		{SidecarCloudKindIndexerEnclave, true, true, []string{"mirror", "search"}},
		{SidecarCloudKindAgentsEnclave, false, false, nil},
	} {
		state := &sidecarCloudSetupViewState{unhosted: one.unhosted}
		state.choice.KindId, state.choice.StoreOn = one.kindId, one.storeOn
		connect.AssertEqual(t, one.services, state.services())
	}
}

// Google is signed in to first, and what follows is of the project picked.
func TestSidecarCloudSetupGoogle(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForStore, "", func(t *testing.T, page *testCloudSetupPage) {
		connect.AssertEqual(t, page.settled().Offers.Len(), 2)
		page.SignIn()
		page.ChooseCloud("azure")
		page.ChooseCloud(SidecarCloudGoogle)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupAccount)
		connect.AssertEqual(t, len(page.source.calls), 0)

		page.SignIn()
		page.SignIn()
		connect.AssertEqual(t, page.settled().ActId, SidecarCloudSetupActSignIn)
		// the browser hides the page on a phone
		page.Stop()
		page.source.person <- nil
		sidecarViewSettle()
		page.Start()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.ProjectsIn, true)
		connect.AssertEqual(t, snapshot.ProjectCount, int32(2))
		page.SearchProjects(" HOME ")
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Projects.Len(), 1)
		page.ChooseProject("sam-work")
		page.ChooseProject("sam-else")
		page.ChooseProject("sam-home")
		page.ChooseProject("sam-home")
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.called("sign", "project"), []string{"sign in", "project s1 sam-home"})
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupKind)
		connect.AssertEqual(t, snapshot.AccountName, "sam-home")
		connect.AssertEqual(t, snapshot.ProjectsIn, false)
		connect.AssertEqual(t, snapshot.CanCompare, false)
	})
}

// Leaving the sign-in says nothing. One that was refused does.
func TestSidecarCloudSetupLeavesTheSignIn(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.settled()
		page.ChooseCloud(SidecarCloudGoogle)
		page.SignIn()
		page.settled()
		page.CancelSignIn()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.ActId, "")
		connect.AssertEqual(t, snapshot.NoticeId, "")

		page.SignIn()
		page.settled()
		page.source.person <- errSidecarCloudLeft
		connect.AssertEqual(t, page.settled().NoticeId, "")
		page.SignIn()
		page.settled()
		page.source.person <- &sidecarCloudRefusal{id: SidecarCloudErrorSignIn, text: "the\nscope was not granted"}
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudSetupNoticeRefused)
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorSignIn)

		page.source.set(func() { page.source.noBrowser = true })
		page.SignIn()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.CanSignIn, false)
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorNoBrowser)
		connect.AssertEqual(t, len(page.source.called("sign")), 3)
		page.Back()
		connect.AssertEqual(t, page.settled().StepId, SidecarCloudSetupCloud)

		// the browser hides the page and does not end the wait. Closing the page does
		page.source.set(func() { page.source.noBrowser = false })
		page.ChooseCloud(SidecarCloudGoogle)
		page.SignIn()
		page.settled()
		page.Stop()
		page.settled()
		connect.AssertEqual(t, len(page.source.called("left")), 1)
		page.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, len(page.source.called("left")), 2)
	})
}

// In a desktop app the page waits in the person's own browser, and opens again. What
// a sign-in answered goes with the page, and with the person who left it.
func TestSidecarCloudSetupSignInInTheBrowser(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.set(func() {
			page.source.googleOnly = true
			page.source.pageOpens = func() bool { return false }
		})
		page.Refresh()
		page.settled()
		page.ChooseCloud(SidecarCloudGoogle)
		page.OpenSignInPageAgain()
		page.SignIn()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.CanSignIn, true)
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNotOpened)
		page.OpenSignInPageAgain()
		connect.AssertEqual(t, page.settled().SignInPageId, SidecarSignInPageOpened)
		connect.AssertEqual(t, len(page.source.called("open page")), 1)
		page.source.person <- nil
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.ProjectsIn, true)
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
		page.OpenSignInPageAgain()
		page.settled()
		connect.AssertEqual(t, len(page.source.called("open page")), 1)

		// Cancel with the projects shown drops them, and so does another sign-in
		page.CancelSignIn()
		connect.AssertEqual(t, page.settled().ProjectsIn, false)
		connect.AssertEqual(t, page.source.called("leave"), []string{"leave s1"})
		for _, refusalId := range []string{SidecarCloudErrorReplaced, SidecarCloudErrorOtherMember} {
			page.SignIn()
			page.settled()
			page.source.person <- &sidecarCloudRefusal{id: refusalId}
			snapshot = page.settled()
			connect.AssertEqual(t, snapshot.NoticeErrorId, refusalId)
			connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
		}
		page.SignIn()
		page.settled()
		page.source.person <- nil
		page.settled()
		page.SignIn()
		page.settled()
		connect.AssertEqual(t, len(page.source.called("leave")), 2)
		page.source.person <- nil
		connect.AssertEqual(t, page.settled().ProjectsIn, true)
		page.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, 3 <= len(page.source.called("leave")), true)
	})
}

// Amazon's console makes the machine and answers by a link: an app that cannot take
// it makes nothing there.
func TestSidecarCloudSetupMakesNothingAtAmazonWithoutItsAnswer(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForStore, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.set(func() { page.source.googleOnly = true })
		page.Refresh()
		page.Create(testCloudPlace(page).Price.Version)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorNoBrowser)
		connect.AssertEqual(t, snapshot.Machine == nil, true)
		connect.AssertEqual(t, len(page.source.called("create")), 0)
	})
}

// A price is of the choices shown alone, and one that is typed is read once.
func TestSidecarCloudSetupPrice(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForStore, "", func(t *testing.T, page *testCloudSetupPage) {
		page.settled()
		page.ChooseCloud(SidecarCloudAmazon)
		page.Next()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupKind)
		connect.AssertEqual(t, snapshot.Choice.KindId, "")
		page.ChooseKind(SidecarCloudKindAgentsEnclave)
		// an enclave can't take the storage over
		page.ChooseKind(SidecarCloudKindIndexerEnclave)
		page.SetStoreOn(true)
		enclave := page.settled()
		connect.AssertEqual(t, enclave.CanHoldStore || enclave.Choice.StoreOn, false)
		page.ChooseKind(SidecarCloudKindIndexer)
		page.SetStoreOn(true)
		page.Next()
		snapshot = page.settled()
		// a disk for the store to grow in, and the smallest machine
		connect.AssertEqual(t, *snapshot.Choice, SidecarCloudChoice{CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StoreOn: true, SizeId: "cpu-2", DiskGib: 30})
		connect.AssertEqual(t, snapshot.Regions.Len(), 2)
		connect.AssertEqual(t, snapshot.Price == nil, true)
		connect.AssertEqual(t, len(page.source.called("price")), 0)

		page.ChooseRegion("us-west-2")
		page.ChooseRegion("eu-west-1")
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Price.MonthlyMicros, int64(30_000_000))
		connect.AssertEqual(t, page.source.called("price"), []string{"price aws eu-west-1 cpu-2 30 true mail mirror search"})
		shownVersion := snapshot.Price.Version

		page.SetDiskGib(4)
		page.SetDiskGib(40)
		page.SetDiskGib(400)
		synctest.Wait()
		connect.AssertEqual(t, page.GetSnapshot().Price == nil, true)
		// what was priced is not what is shown now
		page.Create(shownVersion)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Price.MonthlyMicros, int64(400_000_000))
		connect.AssertEqual(t, len(page.source.called("price")), 2)
		connect.AssertEqual(t, len(page.source.called("create")), 0)

		// the disk that was typed stands, and the machine receives no mail
		page.SetStoreOn(false)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Choice.DiskGib, int64(400))
		connect.AssertEqual(t, page.source.called("price")[2], "price aws eu-west-1 cpu-2 400 false mirror search")

		page.SetDiskGib(SidecarCloudDiskMaxGib + 1)
		connect.AssertEqual(t, page.settled().Price == nil, true)
		connect.AssertEqual(t, len(page.source.called("price")), 3)

		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorNotOffered} })
		page.SetDiskGib(10)
		connect.AssertEqual(t, page.settled().PriceRead.State, SidecarReadUnavailable)
		page.Back()
		page.Back()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupCloud)
		connect.AssertEqual(t, snapshot.CanGoBack, false)
		page.ChooseCloud(SidecarCloudAmazon)
		connect.AssertEqual(t, page.settled().Choice.DiskGib, int64(10))
	})
}

// The regions are compared when the person asks, for one size and disk.
func TestSidecarCloudSetupRegions(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAgents, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.compared = []*SidecarCloudRegion{
			{Id: "us-east-2", HourNanoUsd: 1, RoundTripMicros: 90_000},
			{Id: "eu-west-1", HourNanoUsd: 2, RoundTripMicros: 20_000, Preferred: true},
		}
		page.settled()
		page.ChooseCloud(SidecarCloudAmazon)
		page.SetStoreOn(true)
		page.Next()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Choice.KindId, SidecarCloudKindAgentsEnclave)
		connect.AssertEqual(t, snapshot.Choice.StoreOn, false)
		connect.AssertEqual(t, snapshot.CanCompare, true)
		connect.AssertEqual(t, len(page.source.called("regions")), 0)

		// left while the regions are timed, it waits for the person to ask again
		page.CompareRegions()
		synctest.Wait()
		connect.AssertEqual(t, page.GetSnapshot().Comparing, true)
		page.Stop()
		page.Start()
		connect.AssertEqual(t, page.settled().Comparing, false)
		connect.AssertEqual(t, len(page.source.called("regions")), 1)

		page.CompareRegions()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Comparing, false)
		connect.AssertEqual(t, page.source.called("regions"), []string{"regions cpu-2 10", "regions cpu-2 10"})
		connect.AssertEqual(t, snapshot.Regions.Get(0).HourNanoUsd, int64(1))
		connect.AssertEqual(t, snapshot.Choice.RegionId, "eu-west-1")
		connect.AssertEqual(t, snapshot.Price != nil, true)

		page.ChooseSize("cpu-4")
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Regions.Get(0).HourNanoUsd, int64(0))
		connect.AssertEqual(t, snapshot.Choice.RegionId, "eu-west-1")
		page.source.compared = page.source.compared[:1]
		page.CompareRegions()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.RegionsRead.State, SidecarReadUnavailable)
		connect.AssertEqual(t, snapshot.Regions.Len(), 2)
	})
}

func testCloudPlace(page *testCloudSetupPage) *SidecarCloudSetupSnapshot {
	page.settled()
	page.ChooseCloud(SidecarCloudAmazon)
	page.ChooseKind(SidecarCloudKindIndexer)
	page.Next()
	page.settled()
	page.ChooseRegion("us-east-2")
	return page.settled()
}

// A machine is made once for a price. Its key is there from the first step, and
// one that failed goes on from there.
func TestSidecarCloudSetupMakes(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		version := testCloudPlace(page).Price.Version
		page.Create(version)
		page.Create(version)
		connect.AssertEqual(t, page.settled().ActId, SidecarCloudSetupActCreate)
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeCreate, MonthlyMicros: 5}
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupMaking)
		connect.AssertEqual(t, snapshot.Machine.Key, "m1")
		connect.AssertEqual(t, snapshot.WaitsForConsole, true)
		connect.AssertEqual(t, snapshot.CanGoBack, false)
		page.Back()
		page.ChooseRegion("eu-west-1")
		page.DeleteMade()
		page.TryAgain()

		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineFailed, StepId: SidecarCloudMakeBoot, ErrorId: SidecarCloudErrorEnroll, ErrorText: "no boot line"}
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.CanTryAgain, true)
		connect.AssertEqual(t, snapshot.Machine.ErrorId, SidecarCloudErrorEnroll)
		connect.AssertEqual(t, snapshot.Makes.Get(2).StateId, SidecarCloudMakeFailed)
		page.TryAgain()
		page.settled()
		// an enclave asks before its invite, and AWS's console comes after the yes
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexerEnclave, StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeInvite, asks: true}
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.WaitsForApproval, true)
		connect.AssertEqual(t, snapshot.WaitsForConsole, false)
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexerEnclave, StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeCreate}
		connect.AssertEqual(t, page.settled().WaitsForApproval, false)
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeAdmit}
		connect.AssertEqual(t, page.settled().WaitsForApproval, true)
		page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, StateId: SidecarCloudMachineRunning}
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupDone)
		connect.AssertEqual(t, snapshot.Machine.MonthlyMicros, int64(5))
		connect.AssertEqual(t, snapshot.ActId, "")
		connect.AssertEqual(t, page.source.called("create", "resume", "delete"), []string{"create plan us-east-2 10", "resume m1"})
	})
}

// Google ended the sign-in of a making, or this device has none: going on and deleting
// sign in first, the same machine goes on, and whoever leaves the sign-in loses nothing.
func TestSidecarCloudSetupSignsInAgain(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "m1", func(t *testing.T, page *testCloudSetupPage) {
		page.settled()
		page.source.set(func() { page.source.pageOpens = func() bool { return true } })
		told := func(stateId string, stepId string, errorId string) *SidecarCloudSetupSnapshot {
			t.Helper()
			page.source.steps <- &SidecarCloudMachine{Key: "m1", CloudId: SidecarCloudGoogle, KindId: SidecarCloudKindIndexer, StateId: stateId, StepId: stepId, ErrorId: errorId}
			return page.settled()
		}
		snapshot := told(SidecarCloudMachineFailed, SidecarCloudMakeCreate, SidecarCloudErrorSignInEnded)
		connect.AssertEqual(t, []any{snapshot.Machine.ErrorId, snapshot.CanTryAgain, snapshot.SignsInFirst}, []any{SidecarCloudErrorSignInEnded, true, true})

		page.TryAgain()
		page.TryAgain()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.ActId, snapshot.SignInPageId, snapshot.CanTryAgain}, []any{SidecarCloudSetupActSignIn, SidecarSignInPageOpened, false})
		page.CancelSignIn()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.ActId, snapshot.SignInPageId, snapshot.NoticeId, snapshot.SignsInFirst}, []any{"", SidecarSignInPageNone, "", true})

		page.TryAgain()
		page.settled()
		page.source.person <- &sidecarCloudRefusal{id: SidecarCloudErrorOtherAccount}
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeErrorId, snapshot.CanTryAgain, snapshot.SignsInFirst}, []any{SidecarCloudErrorOtherAccount, true, true})
		connect.AssertEqual(t, page.source.called("resume"), []string{"resume m1"})

		page.TryAgain()
		page.settled()
		page.source.person <- nil
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.ActId, snapshot.SignInPageId, snapshot.SignsInFirst}, []any{SidecarCloudSetupActCreate, SidecarSignInPageNone, false})
		connect.AssertEqual(t, page.source.called("resume"), []string{"resume m1", "resume m1"})

		// this device has a key of its own by then, which the sign-in's end doesn't touch
		snapshot = told(SidecarCloudMachineFailed, SidecarCloudMakeBoot, SidecarCloudErrorEnroll)
		connect.AssertEqual(t, snapshot.SignsInFirst, false)
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorSignIn} })
		page.DeleteMade()
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeErrorId, snapshot.Machine == nil, snapshot.SignsInFirst}, []any{SidecarCloudErrorSignIn, false, true})
		page.source.set(func() { page.source.actErr, page.source.noBrowser = nil, true })
		page.DeleteMade()
		connect.AssertEqual(t, page.settled().NoticeErrorId, SidecarCloudErrorNoBrowser)
		page.source.set(func() { page.source.noBrowser = false })
		page.DeleteMade()
		connect.AssertEqual(t, page.settled().ActId, SidecarCloudSetupActSignIn)
		page.source.person <- nil
		snapshot = page.settled()
		connect.AssertEqual(t, []any{snapshot.NoticeId, snapshot.Machine == nil, snapshot.SignsInFirst}, []any{SidecarCloudSetupNoticeDeleted, true, false})
		connect.AssertEqual(t, page.source.called("delete"), []string{"delete m1 false", "delete m1 false"})
	})
}

// What was refused before anything was made leaves the choices with a new price.
func TestSidecarCloudSetupRefused(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		version := testCloudPlace(page).Price.Version
		page.Create(version)
		page.settled()
		page.source.steps <- &SidecarCloudMachine{StateId: SidecarCloudMachineFailed, ErrorId: "CLOUD_INVALID", ErrorText: "no such plan is open"}
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupPlace)
		connect.AssertEqual(t, snapshot.Machine == nil, true)
		connect.AssertEqual(t, snapshot.NoticeErrorId, "CLOUD_INVALID")
		connect.AssertEqual(t, snapshot.Price.Version > version, true)

		page.Create(snapshot.Price.Version)
		page.settled()
		page.source.steps <- &SidecarCloudMachine{Key: "m2", KindId: SidecarCloudKindIndexerEnclave, StateId: SidecarCloudMachineFailed, StepId: SidecarCloudMakeEvidence, ErrorId: SidecarCloudErrorEvidence}
		// its evidence did not hold: it is not tried again
		connect.AssertEqual(t, page.settled().CanTryAgain, false)
		page.DeleteMade()
		page.DeleteMade()
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.called("delete"), []string{"delete m2 false"})
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudSetupNoticeDeleted)
		connect.AssertEqual(t, snapshot.StepId, SidecarCloudSetupPlace)
		connect.AssertEqual(t, snapshot.Price != nil, true)
	})
}

// A setup that a restart cut goes on by the machine's key.
func TestSidecarCloudSetupGoesOn(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "m1", func(t *testing.T, page *testCloudSetupPage) {
		connect.AssertEqual(t, page.settled().StepId, SidecarCloudSetupMaking)
		page.Stop()
		sidecarViewSettle()
		page.Start()
		page.settled()
		connect.AssertEqual(t, page.source.called("resume", "create"), []string{"resume m1"})
		page.source.steps <- &SidecarCloudMachine{Key: "m1", StateId: SidecarCloudMachineRunning}
		connect.AssertEqual(t, page.settled().StepId, SidecarCloudSetupDone)
	})
}

func TestSidecarCloudSetupReadsAndLeaves(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.set(func() { page.source.answer.listed = nil })
		page.Refresh()
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadEmpty)
		page.source.set(func() { page.source.answer.listed = []sidecarCloudListed{{cloudId: "azure"}} })
		page.Refresh()
		connect.AssertEqual(t, page.settled().Read.Stale, SidecarStaleRefreshFailed)
		page.source.set(func() { page.source.err = errSidecarViewUnavailable })
		page.Refresh()
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadUnavailable)
		page.source.set(func() { page.source.err, page.source.answer.listed = nil, testCloudListed() })
		page.Refresh()
		page.settled()
		page.ChooseCloud(SidecarCloudGoogle)
		page.SignIn()
		page.settled()
		page.source.person <- nil
		page.settled()
		page.member.left.Store(true)
		page.ChooseProject("sam-home")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.ProjectsIn, false)
		connect.AssertEqual(t, len(page.source.called("project")), 0)
	})
}

// 5,000 projects are searched and given 100 at a time.
func TestSidecarCloudSetupViewPerf(t *testing.T) {
	testCloudSetupPageShown(t, SidecarCloudForAny, "", func(t *testing.T, page *testCloudSetupPage) {
		page.source.projects = nil
		for i := range 5000 {
			page.source.projects = append(page.source.projects, &SidecarCloudProject{Id: fmt.Sprintf("project-%04d", i)})
		}
		page.settled()
		page.ChooseCloud(SidecarCloudGoogle)
		page.SignIn()
		page.settled()
		page.source.person <- nil
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.ProjectCount, int32(5000))
		connect.AssertEqual(t, snapshot.Projects.Len(), SidecarCloudProjectLimit)
		page.SearchProjects("4999")
		connect.AssertEqual(t, page.settled().Projects.Get(0).Id, "project-4999")
		if allocations := testing.AllocsPerRun(20, func() { page.GetSnapshot() }); 200 < allocations {
			t.Errorf("a snapshot makes %.0f allocations", allocations)
		}
	})
}

type testCloudMachinesPage struct {
	*SidecarCloudMachinesViewController
	source *testCloudSource
	member *testShownMember
}

func (self *testCloudMachinesPage) settled() *SidecarCloudMachinesSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func testCloudMachinesPageShown(t *testing.T, test func(t *testing.T, page *testCloudMachinesPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testCloudMachinesPage{
			source: &testCloudSource{
				answer: sidecarCloudSetupReading{listed: testCloudListed()},
				held: []*SidecarCloudMachine{
					{Key: "m1", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, RegionId: "us-east-2", SizeId: "cpu-2", DiskByteCount: 20 << 30, StateId: SidecarCloudMachineRunning, HoldsStore: true},
					{Key: "m2", CloudId: SidecarCloudGoogle, KindId: SidecarCloudKindAgentsEnclave, RegionId: "us-central1", SizeId: "cpu-4", DiskByteCount: 10 << 30, StateId: SidecarCloudMachineStopped},
				},
				person: make(chan error),
			},
			member: &testShownMember{},
		}
		page.SidecarCloudMachinesViewController = newSidecarCloudMachinesViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings())
		page.Start()
		page.settled()
		test(t, page)
	})
}

func (self *testCloudMachinesPage) state(i int, stateId string) {
	self.source.set(func() {
		machine := *self.source.held[i]
		machine.StateId = stateId
		self.source.held[i] = &machine
	})
}

// A machine is priced as it is, then as the person would have it. Its disk does
// not shrink.
func TestSidecarCloudMachineResize(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		connect.AssertEqual(t, page.GetSnapshot().Machines.Len(), 2)
		page.Open("m1")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Price.MonthlyMicros, int64(20_000_000))
		connect.AssertEqual(t, snapshot.CanResize, false)
		connect.AssertEqual(t, snapshot.SizeIds.getAll(), []string{"cpu-2", "cpu-4", "cpu-8"})
		page.Resize(snapshot.Price.Version)
		page.SetSize("cpu-9", 20)
		page.SetSize("cpu-4", 10)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Price == nil, true)
		connect.AssertEqual(t, snapshot.CanResize, false)
		page.SetSize("cpu-4", 40)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.CanResize, true)
		page.Refresh()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.SizeId, "cpu-4")
		page.Resize(snapshot.Price.Version - 1)
		page.Resize(snapshot.Price.Version)
		page.Resize(snapshot.Price.Version)
		page.source.set(func() {
			machine := *page.source.held[0]
			machine.SizeId, machine.DiskByteCount = "cpu-4", 40<<30
			page.source.held[0] = &machine
		})
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.called("resize"), []string{"resize m1 cpu-4 40"})
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeResized)
		connect.AssertEqual(t, snapshot.Machine.SizeId, "cpu-4")
		connect.AssertEqual(t, snapshot.CanResize, false)
	})
}

// A machine that is starting is read until it runs, and no longer.
func TestSidecarCloudMachineStarts(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.Open("m2")
		page.settled()
		page.StopMachine("m2")
		page.StartMachine("m1")
		page.settled()
		connect.AssertEqual(t, len(page.source.called("start", "stop")), 0)
		page.state(1, SidecarCloudMachineStarting)
		page.StartMachine("m2")
		page.StartMachine("m2")
		page.settled()
		connect.AssertEqual(t, page.GetSnapshot().Machine.StateId, SidecarCloudMachineStarting)
		connect.AssertEqual(t, page.source.called("start", "stop"), []string{"start m2"})
		page.state(1, SidecarCloudMachineRunning)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Machine.StateId, SidecarCloudMachineRunning)
		reads := len(page.source.called("machine"))
		page.settled()
		connect.AssertEqual(t, len(page.source.called("machine")), reads)
		page.StopMachine("m2")
		page.state(1, SidecarCloudMachineStopping)
		page.settled()
		connect.AssertEqual(t, page.source.called("start", "stop"), []string{"start m2", "stop m2"})
		page.Stop()
		sidecarViewSettle()
		reads = len(page.source.called("machine"))
		sidecarViewSettle()
		connect.AssertEqual(t, len(page.source.called("machine")), reads)
	})
}

// The network's store goes with its machine only on the person's word for it.
func TestSidecarCloudMachineDelete(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.Delete("m1", true)
		page.Open("m1")
		page.settled()
		page.Delete("m2", true)
		page.Delete("m1", false)
		snapshot := page.settled()
		connect.AssertEqual(t, len(page.source.called("delete")), 0)
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorHoldsStore)
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorRevokeFirst} })
		page.Delete("m1", true)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorRevokeFirst)
		connect.AssertEqual(t, snapshot.Machine.Key, "m1")
		page.source.set(func() { page.source.actErr, page.source.held = nil, page.source.held[1:] })
		page.Delete("m1", true)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeDeleted)
		connect.AssertEqual(t, snapshot.Machine == nil, true)
		connect.AssertEqual(t, snapshot.MachineKey, "")
		connect.AssertEqual(t, snapshot.Machines.Len(), 1)
	})
}

// A machine that only a removed device wrote down is taken off the list and
// nothing else: it isn't priced, started or deleted, and no other can be forgotten.
func TestSidecarCloudMachineForgotten(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.Open("m1")
		page.settled()
		page.Forget("m1")
		connect.AssertEqual(t, page.settled().Machine.Key, "m1")
		connect.AssertEqual(t, len(page.source.called("forget")), 0)
		page.CloseMachine()

		page.source.set(func() {
			page.source.held = append(slices.Clone(page.source.held), &SidecarCloudMachine{
				Key: "m3", CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, RegionId: "us-east-2",
				StateId: SidecarCloudMachineFailed, ErrorId: SidecarCloudErrorUnchecked, IsUnchecked: true, ByDeviceName: "Old phone",
			})
			page.source.calls = nil
		})
		page.Refresh()
		connect.AssertEqual(t, page.settled().UncheckedCount, 1)
		page.Open("m3")
		page.settled()
		page.StartMachine("m3")
		page.Delete("m3", true)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorUnchecked)
		connect.AssertEqual(t, len(page.source.called("start", "delete", "price")), 0)

		page.source.set(func() { page.source.held = page.source.held[:2] })
		page.Forget("m3")
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.called("forget"), []string{"forget m3"})
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeForgotten)
		connect.AssertEqual(t, snapshot.Machine == nil, true)
		connect.AssertEqual(t, snapshot.Machines.Len(), 2)
		connect.AssertEqual(t, snapshot.UncheckedCount, 0)
	})
}

// Where the cloud lets this device in no more, the person can say that they
// deleted the machine there: only after a delete was refused for that, and only
// for that machine.
func TestSidecarCloudMachineDeletedInTheConsole(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.Open("m2")
		connect.AssertEqual(t, page.settled().CanDeleteRemoved, false)
		page.DeleteRemoved("m2", false)
		page.settled()
		connect.AssertEqual(t, len(page.source.called("deleteRemoved")), 0)

		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorSignIn} })
		page.Delete("m2", false)
		connect.AssertEqual(t, page.settled().CanDeleteRemoved, false)
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorAccessRemoved} })
		page.Delete("m2", false)
		connect.AssertEqual(t, page.settled().CanDeleteRemoved, true)
		page.CloseMachine()
		page.Open("m2")
		connect.AssertEqual(t, page.settled().CanDeleteRemoved, false)

		page.Delete("m2", false)
		page.settled()
		page.source.set(func() {
			page.source.actErr = nil
			page.source.held = page.source.held[:1]
		})
		page.DeleteRemoved("m1", false)
		page.settled()
		connect.AssertEqual(t, len(page.source.called("deleteRemoved")), 0)
		page.DeleteRemoved("m2", false)
		snapshot := page.settled()
		connect.AssertEqual(t, page.source.called("deleteRemoved"), []string{"deleteRemoved m2 false"})
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeDeleted)
		connect.AssertEqual(t, snapshot.CanDeleteRemoved, false)
		connect.AssertEqual(t, snapshot.Machines.Len(), 1)
	})
}

type testCloudUnfinishedSource struct {
	stateLock sync.Mutex
	machines  []*SidecarCloudMachine
	err       error
}

func (self *testCloudUnfinishedSource) set(machines []*SidecarCloudMachine, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.machines, self.err = machines, err
}

func (self *testCloudUnfinishedSource) unfinished(ctx context.Context) ([]*SidecarCloudMachine, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.machines, self.err
}

// The line elsewhere stands from the first read on, through a read that failed,
// until the enclave is gone, and never for a member who left.
func TestSidecarCloudUnfinishedLine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, member := &testCloudUnfinishedSource{}, &testShownMember{}
		source.set([]*SidecarCloudMachine{{Key: "m2", CloudId: SidecarCloudGoogle, IsUnfinished: true}}, nil)
		page := newSidecarCloudUnfinishedViewController(ownerCtx, member, source, defaultSidecarViewSettings())
		connect.AssertEqual(t, page.GetSnapshot().UnfinishedCount, 0)
		page.Start()
		sidecarViewSettle()
		snapshot := page.GetSnapshot()
		connect.AssertEqual(t, snapshot.UnfinishedCount, 1)
		connect.AssertEqual(t, snapshot.Machines.Get(0).CloudId, SidecarCloudGoogle)
		source.set(nil, errors.New("offline"))
		page.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().UnfinishedCount, 1)
		source.set(nil, nil)
		page.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().UnfinishedCount, 0)
	})
}

// An enclave whose making was cut off stands first and is counted. It stays while
// the clouds can't be read and while its delete is refused, with the reason, and
// goes once the delete went through.
func TestSidecarCloudMachineUnfinished(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		connect.AssertEqual(t, page.GetSnapshot().UnfinishedCount, 0)
		page.source.set(func() {
			machine := *page.source.held[1]
			machine.StateId, machine.IsUnfinished = SidecarCloudMachineFailed, true
			page.source.held[1] = &machine
		})
		page.Refresh()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.UnfinishedCount, 1)
		connect.AssertEqual(t, snapshot.Machines.Get(0).Key, "m2")
		connect.AssertEqual(t, snapshot.Machines.Get(1).Key, "m1")
		page.source.set(func() { page.source.err = errors.New("offline") })
		page.Refresh()
		connect.AssertEqual(t, page.settled().UnfinishedCount, 1)
		page.source.set(func() { page.source.err = nil })
		page.Open("m2")
		page.settled()
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorSignIn} })
		page.Delete("m2", false)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeRefused)
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorSignIn)
		connect.AssertEqual(t, snapshot.NeedsSignIn, true)
		connect.AssertEqual(t, snapshot.CanDeleteRemoved, true)
		connect.AssertEqual(t, snapshot.UnfinishedCount, 1)
		// a sign-in to another project tells nothing of this one
		page.source.set(func() { page.source.actErr = &sidecarCloudRefusal{id: SidecarCloudErrorOtherAccount} })
		page.SignInHere("m2")
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarCloudErrorOtherAccount)
		connect.AssertEqual(t, snapshot.NeedsSignIn, true)
		connect.AssertEqual(t, snapshot.UnfinishedCount, 1)
		page.source.set(func() {
			page.source.actErr = nil
			page.source.held = page.source.held[:1]
		})
		page.Delete("m2", false)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeDeleted)
		connect.AssertEqual(t, snapshot.UnfinishedCount, 0)
		connect.AssertEqual(t, snapshot.Machines.Len(), 1)
	})
}

// A device without a key of its own signs in for one.
func TestSidecarCloudMachineSignInHere(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.source.set(func() { page.source.heldErr = &sidecarCloudRefusal{id: SidecarCloudErrorSignIn} })
		page.Open("m3")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NeedsSignIn, true)
		connect.AssertEqual(t, snapshot.Machine == nil, true)
		page.StartMachine("m3")
		page.source.set(func() { page.source.actErr = errSidecarCloudLeft })
		page.SignInHere("m3")
		connect.AssertEqual(t, page.settled().NoticeId, "")
		page.source.set(func() {
			page.source.actErr, page.source.heldErr = nil, nil
			page.source.held = append(page.source.held, &SidecarCloudMachine{Key: "m3", CloudId: SidecarCloudAmazon, StateId: SidecarCloudMachineRunning})
		})
		page.SignInHere("m3")
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeSignedIn)
		connect.AssertEqual(t, snapshot.NeedsSignIn, false)
		connect.AssertEqual(t, snapshot.Machine.Key, "m3")
		connect.AssertEqual(t, page.source.called("sign", "start"), []string{"sign in to m3", "sign in to m3"})

		page.source.set(func() { page.source.actErr = errors.New("the connection was lost") })
		page.StopMachine("m3")
		connect.AssertEqual(t, page.settled().NoticeId, SidecarCloudMachineNoticeCheck)
		page.member.left.Store(true)
		page.Delete("m3", true)
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Machines.Len(), 0)
		connect.AssertEqual(t, len(page.source.called("delete")), 0)
	})
}

// A machine at Google is signed in to in the person's own browser, which opens again
// and is left. One at Amazon has no such sign-in in an app over a daemon.
func TestSidecarCloudMachineSignInInTheBrowser(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.source.set(func() {
			page.source.googleOnly = true
			page.source.pageOpens = func() bool { return true }
			page.source.held = []*SidecarCloudMachine{
				{Key: "g1", CloudId: SidecarCloudGoogle, StateId: SidecarCloudMachineRunning},
				{Key: "a1", CloudId: SidecarCloudAmazon, StateId: SidecarCloudMachineRunning},
			}
		})
		page.Refresh()
		page.Open("a1")
		connect.AssertEqual(t, page.settled().CanSignIn, false)
		page.SignInHere("a1")
		connect.AssertEqual(t, page.settled().NoticeErrorId, SidecarCloudErrorNoBrowser)
		connect.AssertEqual(t, len(page.source.called("sign")), 0)

		page.Open("g1")
		connect.AssertEqual(t, page.settled().CanSignIn, true)
		page.SignInHere("g1")
		connect.AssertEqual(t, page.settled().SignInPageId, SidecarSignInPageOpened)
		page.OpenSignInPageAgain()
		page.settled()
		connect.AssertEqual(t, len(page.source.called("open page")), 1)
		page.CancelSignIn()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.ActId, "")
		connect.AssertEqual(t, snapshot.NoticeId, "")
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
		connect.AssertEqual(t, len(page.source.called("left")), 1)

		page.SignInHere("g1")
		page.settled()
		page.source.person <- nil
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarCloudMachineNoticeSignedIn)
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
	})
}

// 500 machines are read in one answer, and a snapshot copies none of them.
func TestSidecarCloudMachinesViewPerf(t *testing.T) {
	testCloudMachinesPageShown(t, func(t *testing.T, page *testCloudMachinesPage) {
		page.source.set(func() {
			page.source.held = nil
			for i := range 500 {
				page.source.held = append(page.source.held, &SidecarCloudMachine{
					Key: fmt.Sprintf("m%03d", i), CloudId: SidecarCloudAmazon, KindId: SidecarCloudKindIndexer, RegionId: "us-east-2",
					SizeId: "cpu-2", DiskByteCount: 20 << 30, StateId: SidecarCloudMachineRunning,
				})
			}
		})
		page.Refresh()
		connect.AssertEqual(t, page.settled().Machines.Len(), 500)
		page.Open("m499")
		connect.AssertEqual(t, page.settled().Machine.Key, "m499")
		if allocations := testing.AllocsPerRun(20, func() { page.GetSnapshot() }); 60 < allocations {
			t.Errorf("a snapshot makes %.0f allocations", allocations)
		}
	})
}
