//go:build !ios_extension && !js && !ios && !android

package sdk

// The network name's page, case and forms over a source that holds one network's name: whose return from X counts, what
// a press names, and what is said after a lost answer.

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Every field is under stateLock.
type testNameSource struct {
	stateLock sync.Mutex
	state     nameApiStatus
	offer     nameApiOffer
	// what the next write answers instead
	err error

	starts    []*nameApiXStartArgs
	finishes  []*nameApiXFinishArgs
	claims    []*nameApiClaimArgs
	handOvers []*nameApiHandOverArgs
	objects   []*nameApiObjectArgs
	acts      []*nameApiCaseActArgs
	reports   []*nameApiReportArgs
	rightses  []*nameApiRightsArgs
	published []string
	nameCase  nameApiCase
}

func (self *testNameSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testNameSource) write(change func()) (err error) {
	self.set(func() {
		err, self.err = self.err, nil
		change()
	})
	return
}

func (self *testNameSource) personId() string { return "person-a" }

func (self *testNameSource) status(ctx context.Context) (status *nameApiStatus, err error) {
	self.set(func() {
		copied := self.state
		status = &copied
	})
	return
}

func (self *testNameSource) xStart(ctx context.Context, args *nameApiXStartArgs) (*nameApiXStartResult, error) {
	err := self.write(func() { self.starts = append(self.starts, args) })
	if err != nil {
		return nil, err
	}
	return &nameApiXStartResult{FlowId: "flow-1", State: "state-1", Url: "https://x.com/i/oauth2/authorize?state=state-1", ExpireMs: time.Now().Add(10 * time.Minute).UnixMilli()}, nil
}

func (self *testNameSource) xFinish(ctx context.Context, args *nameApiXFinishArgs) (offer *nameApiOffer, err error) {
	err = self.write(func() {
		self.finishes = append(self.finishes, args)
		copied := self.offer
		offer = &copied
	})
	return
}

func (self *testNameSource) claim(ctx context.Context, args *nameApiClaimArgs) (result *nameApiClaimResult, err error) {
	err = self.write(func() {
		self.claims = append(self.claims, args)
		copied := self.offer
		result = &nameApiClaimResult{Offer: &copied}
	})
	return
}

func (self *testNameSource) cancel(ctx context.Context, claimId string) error {
	return self.write(func() { self.state.Claim = nil })
}

func (self *testNameSource) handOver(ctx context.Context, args *nameApiHandOverArgs) (*nameApiHandOverResult, error) {
	err := self.write(func() { self.handOvers = append(self.handOvers, args) })
	if err != nil {
		return nil, err
	}
	if args.NewName == "taken-name" {
		return nil, &nameApiError{Code: SidecarNameErrorNameTaken}
	}
	return &nameApiHandOverResult{NetworkName: args.NewName, MailUntilMs: 99}, nil
}

func (self *testNameSource) object(ctx context.Context, args *nameApiObjectArgs) (string, error) {
	return "case-1", self.write(func() { self.objects = append(self.objects, args) })
}

func (self *testNameSource) showHandle(ctx context.Context, show bool) error {
	return self.write(func() {
		binding := *self.state.Binding
		binding.ShowHandle = show
		self.state.Binding = &binding
	})
}

func (self *testNameSource) publish(ctx context.Context, name string) error {
	return self.write(func() { self.published = append(self.published, name) })
}

func (self *testNameSource) unpublish(ctx context.Context, name string) error {
	return self.write(func() { self.published = append(self.published, "-"+name) })
}

func (self *testNameSource) read(ctx context.Context) (nameCase *nameApiCase, err error) {
	self.set(func() {
		copied := self.nameCase
		nameCase = &copied
	})
	return
}

func (self *testNameSource) act(ctx context.Context, args *nameApiCaseActArgs) (*nameApiCase, error) {
	if err := self.write(func() { self.acts = append(self.acts, args) }); err != nil {
		return nil, err
	}
	return self.read(ctx)
}

func (self *testNameSource) report(ctx context.Context, args *nameApiReportArgs) error {
	return self.write(func() { self.reports = append(self.reports, args) })
}

func (self *testNameSource) rights(ctx context.Context, args *nameApiRightsArgs) (string, error) {
	return "case-9", self.write(func() { self.rightses = append(self.rightses, args) })
}

func (self *SidecarNamePageViewController) testSettled() *SidecarNamePageSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func testNamePage(t *testing.T, test func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testNameSource{
			state: nameApiStatus{NetworkName: "brass-otter-41", CanAct: true, XReady: true, LabelHost: "k7q2m9abcd.ur.network"},
			offer: nameApiOffer{ProofId: "proof-1", XHandle: "Raven_Wood", Name: "raven-wood", Outcome: SidecarNameOfferHeld, MoveMs: 7, CurrentName: "brass-otter-41"},
		}
		test(t, source, func() *SidecarNamePageViewController {
			page := newSidecarNamePageViewController(ownerCtx, &testShownMember{}, source, "Android", defaultSidecarNamePageSettings())
			page.Start()
			page.testSettled()
			return page
		})
	})
}

// Presses through to the browser.
func testNameAtX(page *SidecarNamePageViewController) *SidecarNamePageSnapshot {
	page.OpenClaim()
	page.ContinueToX()
	return page.testSettled()
}

const testNameReturn = "ur://oauth/x-name?state=state-1&code=code-1"

func TestSidecarNamePageClaimsOnlyWhatThePersonPressed(t *testing.T) {
	testNamePage(t, func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController) {
		page := open()
		connect.AssertEqual(t, page.GetSnapshot().CanClaim, true)
		snapshot := testNameAtX(page)
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepBrowser)
		connect.AssertEqual(t, snapshot.BrowserUrlVersion, int64(1))
		connect.AssertEqual(t, source.starts[0].Platform, "android")
		connect.AssertEqual(t, len(source.starts[0].SecretSha256), 64)

		page.HandleReturn(testNameReturn)
		snapshot = page.testSettled()
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepOffer)
		connect.AssertEqual(t, snapshot.BrowserUrl, "")
		connect.AssertEqual(t, snapshot.Offer.Handle, "@Raven_Wood")
		connect.AssertEqual(t, snapshot.Offer.CurrentName, "brass-otter-41")
		connect.AssertEqual(t, source.finishes[0].Code, "code-1")
		// signing in claimed nothing, and neither does a press on something else
		page.Claim("")
		page.Claim("another")
		page.testSettled()
		connect.AssertEqual(t, len(source.claims), 0)

		// it is no longer what it was: the new offer is shown, and needs a press of its own
		seen := snapshot.Offer.Digest
		source.set(func() {
			source.err = &nameApiError{Code: SidecarNameErrorChanged}
			source.offer.Outcome, source.offer.Reason = SidecarNameOfferPerson, SidecarNameReasonOpenCase
		})
		page.Claim(seen)
		snapshot = page.testSettled()
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepOffer)
		connect.AssertEqual(t, snapshot.ErrorId, SidecarNameErrorChanged)
		connect.AssertEqual(t, snapshot.Offer.OutcomeId, SidecarNameOfferPerson)
		page.Claim(seen)
		page.testSettled()
		connect.AssertEqual(t, len(source.claims), 1)
		page.Claim(snapshot.Offer.Digest)
		connect.AssertEqual(t, page.testSettled().StepId, SidecarNameStepNone)
		connect.AssertEqual(t, source.claims[1].Outcome, SidecarNameOfferPerson)
	})
}

// A link somebody sent, a return of another attempt, and one that comes twice or too late: none of them does anything.
func TestSidecarNamePageTakesOnlyItsOwnReturn(t *testing.T) {
	testNamePage(t, func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController) {
		page := open()
		page.HandleReturn(testNameReturn)
		snapshot := page.testSettled()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarNameErrorNotStartedHere)
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepNone)

		testNameAtX(page)
		page.HandleReturn("ur://oauth/x-name?state=state-2&code=code-2")
		snapshot = page.testSettled()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarNameErrorNotStartedHere)
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepBrowser)
		connect.AssertEqual(t, len(source.finishes), 0)

		page.HandleReturn("ur://oauth/x-name?state=state-1&error=access_denied")
		snapshot = page.testSettled()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarNameErrorXCancelled)
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepConsent)
		page.HandleReturn(testNameReturn)
		page.testSettled()
		connect.AssertEqual(t, len(source.finishes), 0)

		page.ContinueToX()
		page.testSettled()
		time.Sleep(11 * time.Minute)
		page.HandleReturn(testNameReturn)
		connect.AssertEqual(t, page.testSettled().ErrorId, SidecarNameErrorExpired)
		connect.AssertEqual(t, len(source.finishes), 0)
	})
}

// The system ended the app while the browser was at X.
func TestSidecarNamePageGoesOnAfterTheAppWasEnded(t *testing.T) {
	testNamePage(t, func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController) {
		page := open()
		connect.AssertEqual(t, page.SaveAttempt(), "")
		testNameAtX(page)
		saved := page.SaveAttempt()
		page.Close()

		next := open()
		next.RestoreAttempt("{}")
		next.RestoreAttempt(strings.Replace(saved, `"android"`, `"ios"`, 1))
		connect.AssertEqual(t, next.testSettled().StepId, SidecarNameStepNone)
		next.RestoreAttempt(saved)
		next.HandleReturn(testNameReturn)
		connect.AssertEqual(t, next.testSettled().StepId, SidecarNameStepOffer)
		connect.AssertEqual(t, source.finishes[0].Secret != "", true)
	})
}

func TestSidecarNameReturnUrls(t *testing.T) {
	for returnUrl, want := range map[string]bool{
		"ur://oauth/x-name?state=a&code=b":                          true,
		"urnetwork://oauth/x-name?state=a&error=c":                  true,
		"http://127.0.0.1:50001/x-name?state=a&code=b":              true,
		"https://ur.io/auth/x/callback#name_claim=1&state=a&code=b": true,
		"https://ur.io/auth/x/callback#state=a&auth_jwt=b":          false,
		"ur://oauth/x?state=a":                                      false,
		"ur://oauth/x-name?code=b":                                  false,
		"http://192.0.2.1:50001/x-name?state=a&code=b":              false,
		"https://example.com/x-name?state=a":                        false,
		"%":                                                         false,
	} {
		connect.AssertEqual(t, IsSidecarNameReturnUrl(returnUrl), want)
	}
	// the sign-in's own return stays the sign-in's
	connect.AssertEqual(t, IsXSignInReturnUrl("ur://oauth/x-name?state=a&code=b"), false)
}

func TestSidecarNamePageAnswersANotice(t *testing.T) {
	testNamePage(t, func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController) {
		source.set(func() {
			source.state.Notice = &nameApiClaim{
				ClaimId: "claim-1", Name: "ravenwood", State: SidecarNameClaimWaiting, MoveMs: time.Now().Add(7*24*time.Hour - time.Hour).UnixMilli(), NextName: "brass-otter-41",
			}
			source.state.NetworkName = "ravenwood"
			source.state.Address = &nameApiAddress{Host: "ravenwood.ur.network", State: SidecarNameAddressOn}
		})
		page := open()
		notice := page.GetSnapshot().Notice
		connect.AssertEqual(t, notice.DaysLeft, int64(7))
		connect.AssertEqual(t, notice.AddressHost, "ravenwood.ur.network")
		connect.AssertEqual(t, notice.CanHandOver && notice.CanObject, true)

		page.OpenHandOver()
		sheet := page.testSettled().HandOver
		connect.AssertEqual(t, sheet.NewName, "brass-otter-41")
		connect.AssertEqual(t, sheet.CanSend, true)
		page.SetNewName("taken-name")
		page.HandOverName(sheet.Digest)
		taken := page.testSettled().HandOver
		connect.AssertEqual(t, taken.NameErrorId, SidecarNameErrorNameTaken)
		connect.AssertEqual(t, taken.CanSend, false)
		page.SetNewName("Quiet Heron")
		sheet = page.testSettled().HandOver
		connect.AssertEqual(t, sheet.Normal, "quiet-heron")
		for _, args := range source.handOvers {
			connect.AssertEqual(t, args.CheckOnly, true)
		}
		page.HandOverName(sheet.Digest)
		connect.AssertEqual(t, page.testSettled().HandOver == nil, true)
		last := source.handOvers[len(source.handOvers)-1]
		connect.AssertEqual(t, *last, nameApiHandOverArgs{ClaimId: "claim-1", Name: "ravenwood", NewName: "quiet-heron"})

		// an objection needs the box, and nothing else
		page.OpenObjection()
		page.SetObjection("", "", false)
		page.SendObjection()
		connect.AssertEqual(t, page.testSettled().Objection.CanSend, false)
		page.SetObjection("Ours since 2019.", "ravenwood.example\nftp://ravenwood.example", true)
		connect.AssertEqual(t, page.testSettled().Objection.ErrorId, SidecarNameErrorLink)
		page.SetObjection("Ours since 2019.", "ravenwood.example", true)
		page.SendObjection()
		connect.AssertEqual(t, page.testSettled().Objection == nil, true)
		connect.AssertEqual(t, source.objects[0].Links, []string{"https://ravenwood.example"})

		// a name that a person has to decide about isn't the holder's to give
		for reason, gives := range map[string]bool{
			SidecarNameReasonOpenCase: false, SidecarNameReasonDecided: false, SidecarNameReasonBrand: false, SidecarNameReasonXNew: true, "": true,
		} {
			source.set(func() {
				source.state.Notice = &nameApiClaim{ClaimId: "claim-1", Name: "ravenwood", State: SidecarNameClaimPerson, Reason: reason}
			})
			page.Refresh()
			connect.AssertEqual(t, page.testSettled().Notice.CanHandOver, gives)
		}

		// settled meanwhile: an open sheet goes
		page.OpenObjection()
		page.testSettled()
		source.set(func() { source.state.Notice = nil })
		page.Refresh()
		connect.AssertEqual(t, page.testSettled().Objection == nil, true)
	})
}

func TestSidecarNamePageOfAMemberOnlyReads(t *testing.T) {
	testNamePage(t, func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController) {
		source.set(func() {
			source.state.CanAct = false
			source.state.Binding = &nameApiBinding{Kind: SidecarNameBindingX, XHandle: "ravenwood"}
			source.state.Notice = &nameApiClaim{ClaimId: "claim-1", Name: "ravenwood", State: SidecarNameClaimWaiting}
			source.state.Address = &nameApiAddress{Host: "ravenwood.ur.network", State: SidecarNameAddressOff}
		})
		page := open()
		page.OpenClaim()
		page.OpenHandOver()
		page.OpenObjection()
		page.SetShowsHandle(true)
		page.PublishAddress("ravenwood.ur.network")
		snapshot := page.testSettled()
		connect.AssertEqual(t, snapshot.StepId, SidecarNameStepNone)
		connect.AssertEqual(t, snapshot.HandOver == nil && snapshot.Objection == nil, true)
		connect.AssertEqual(t, snapshot.CanClaim || snapshot.CanShowHandle || snapshot.Address.CanPublish || snapshot.Notice.CanObject, false)
		connect.AssertEqual(t, snapshot.ShowsHandle, false)
		connect.AssertEqual(t, len(source.published), 0)
	})
}

type testNameChanged struct{ names []string }

func (self *testNameChanged) NetworkNameChanged(networkName string) {
	self.names = append(self.names, networkName)
}

func TestSidecarNamePageTellsOfAnotherNameAndPublishesOne(t *testing.T) {
	testNamePage(t, func(t *testing.T, source *testNameSource, open func() *SidecarNamePageViewController) {
		source.set(func() {
			source.state.Address = &nameApiAddress{Host: "brass-otter-41.ur.network", State: SidecarNameAddressOff}
			source.state.Claim = &nameApiClaim{ClaimId: "claim-2", Name: "raven-wood", State: SidecarNameClaimWaiting}
		})
		page := open()
		changed := &testNameChanged{}
		page.SetNameChangedListener(changed)
		connect.AssertEqual(t, page.GetSnapshot().CanClaim, false)
		page.PublishAddress("another.ur.network")
		page.PublishAddress("brass-otter-41.ur.network")
		page.testSettled()
		connect.AssertEqual(t, source.published, []string{"brass-otter-41"})
		// the name moved while the page was open
		source.set(func() {
			source.state.NetworkName = "raven-wood"
			source.state.Claim = &nameApiClaim{ClaimId: "claim-2", Name: "raven-wood", State: SidecarNameClaimMoved}
		})
		time.Sleep(6 * time.Minute)
		connect.AssertEqual(t, page.testSettled().Name, "raven-wood")
		connect.AssertEqual(t, changed.names, []string{"raven-wood"})
	})
}

func TestSidecarNameCaseSendsTheSamePressAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testNameSource{nameCase: nameApiCase{CaseId: "case-1", Name: "ravenwood", State: SidecarNameCaseAnswering, Role: SidecarNameCaseRoleHolder, CanAnswer: true, CanExtend: true}}
		page := newSidecarNameCaseViewController(ownerCtx, nil, source, defaultSidecarNamePageSettings())
		page.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().WritesId, SidecarNameWritesAnswer)
		page.SetText("Our shop.", "", false)
		page.Send(SidecarNameWritesAnswer)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.acts), 0)
		page.SetText("Our shop.", "", true)
		// a page that is behind takes an answer for an appeal
		page.Send(SidecarNameWritesAppeal)
		source.set(func() { source.err = &nameApiError{Code: SidecarNameErrorUnknown} })
		page.Send(SidecarNameWritesAnswer)
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().ErrorId, SidecarNameErrorUnknown)
		page.Send(SidecarNameWritesAnswer)
		sidecarViewSettle()
		connect.AssertEqual(t, source.acts[0].ActId, source.acts[1].ActId)
		connect.AssertEqual(t, page.GetSnapshot().SentVersion, int64(1))
		connect.AssertEqual(t, page.GetSnapshot().CanSend, false)
		// another text is another press
		page.SetText("And the sign over the door.", "", true)
		page.Send(SidecarNameWritesAnswer)
		sidecarViewSettle()
		connect.AssertEqual(t, source.acts[2].ActId != source.acts[1].ActId, true)
	})
}

func TestSidecarNameFormsNameWhatIsMissing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testNameSource{}
		form := newSidecarNameRightsViewController(ownerCtx, source, "de", defaultSidecarNamePageSettings())
		fields := &SidecarNameRightsFields{}
		expect := func(fieldId string, errorId string) {
			t.Helper()
			form.SetFields(fields)
			sidecarViewSettle()
			snapshot := form.GetSnapshot()
			connect.AssertEqual(t, snapshot.FieldId, fieldId)
			connect.AssertEqual(t, snapshot.FieldErrorId, errorId)
			connect.AssertEqual(t, snapshot.CanSend, fieldId == "")
		}
		expect("name", SidecarNameErrorMissing)
		fields.Name = "ravenwood"
		expect("ground", SidecarNameErrorMissing)
		fields.GroundId = SidecarNameGroundRegistered
		expect("mark", SidecarNameErrorMissing)
		fields.Mark, fields.MarkOffice, fields.MarkNumber = "RAVENWOOD", "EUIPO", "018000001"
		expect("claimant_name", SidecarNameErrorMissing)
		fields.ClaimantName, fields.ContactEmail = "Robin Wood", "Robin <robin@ravenwood.example>"
		expect("contact_email", SidecarNameErrorEmail)
		fields.ContactEmail = "robin@ravenwood.example"
		expect("accepted", SidecarNameErrorMissing)
		fields.Accepted = true
		expect("", "")
		form.Send()
		sidecarViewSettle()
		connect.AssertEqual(t, form.GetSnapshot().StateId, SidecarNameFormSent)
		connect.AssertEqual(t, form.GetSnapshot().CaseId, "case-9")
		connect.AssertEqual(t, source.rightses[0].Locale, "de")

		report := newSidecarNameReportViewController(ownerCtx, source, "ravenwood", SidecarNameReportPlaceInvite, "de", defaultSidecarNamePageSettings())
		report.SetName("another")
		report.SetCategory("nothing")
		report.SetText("", "", "", true)
		sidecarViewSettle()
		connect.AssertEqual(t, report.GetSnapshot().Name, "ravenwood")
		connect.AssertEqual(t, report.GetSnapshot().CanSend, false)
		report.SetCategory(SidecarNameReportPhishing)
		source.set(func() { source.err = errors.New("closed") })
		report.Send()
		sidecarViewSettle()
		connect.AssertEqual(t, report.GetSnapshot().StateId, SidecarNameFormWriting)
		connect.AssertEqual(t, report.GetSnapshot().ErrorId != "", true)
		report.Send()
		sidecarViewSettle()
		connect.AssertEqual(t, report.GetSnapshot().StateId, SidecarNameFormSent)
	})
}

func TestSidecarNameLinksArePagesAlone(t *testing.T) {
	links, ok := sidecarNameLinks("https://a.example/x\n b.example  https://a.example/x")
	connect.AssertEqual(t, ok, true)
	connect.AssertEqual(t, links, []string{"https://a.example/x", "https://b.example"})
	for _, text := range []string{"javascript:alert(1)", "https://user:secret@a.example", "file:///etc/hosts", "localhost", strings.Repeat("a.example/"+url.PathEscape("ä")+" b.example ", 1) + "c.example d.example e.example f.example g.example h.example i.example j.example k.example"} {
		_, ok := sidecarNameLinks(text)
		connect.AssertEqual(t, ok, false)
	}
}

func TestSidecarNameOfMailAddress(t *testing.T) {
	for address, want := range map[string]string{
		"sam@ravenwood.ur.network":                    "ravenwood",
		"Sam <SAM@Ravenwood.UR.network>":              "ravenwood",
		"shop@quiet-heron-4821.ravenwood.ur.network.": "ravenwood",
		"noreply@ur.network":                          "",
		"sam@ravenwood.ur.network.example":            "",
		"sam@ravenwoodur.network":                     "",
		"sam":                                         "",
		"sam@\u0440avenwood.ur.network":               "",
	} {
		connect.AssertEqual(t, SidecarNameOfMailAddress(address), want)
	}
}

type testNameLogins struct {
	entries []*SidecarVaultEntry
}

func (self *testNameLogins) listen(changed func(), attached func()) Sub { return newSub(func() {}) }

func (self *testNameLogins) readNameLogins(ctx context.Context) ([]*SidecarVaultEntry, error) {
	return self.entries, nil
}

// Each login that uses an address at the name or under it, by site, and no other.
func TestSidecarNameAddressesListsTheLoginsOfOneName(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		login := func(username string, site string) *SidecarVaultEntry {
			urls := NewStringList()
			urls.Add("https://" + site + "/login?next=1")
			return &SidecarVaultEntry{Username: username, Urls: urls}
		}
		logins := &testNameLogins{entries: []*SidecarVaultEntry{
			login("sam@ravenwood.ur.network", "shop.example"),
			login("x@quiet-heron-4821.ravenwood.ur.network", "bank.example"),
			login("sam@k7q2m9abcd.ur.network", "news.example"),
			login("sam@notravenwood.ur.network", "music.example"),
			login("sam", "ravenwood.ur.network"),
			{Address: "sam@ravenwood.ur.network", Title: "Router"},
		}}
		page := newSidecarNameAddressesViewController(ownerCtx, &testShownMember{}, logins, "Ravenwood.ur.network.", defaultSidecarViewSettings())
		page.Start()
		sidecarViewSettle()
		snapshot := page.GetSnapshot()
		connect.AssertEqual(t, snapshot.Total, int64(3))
		connect.AssertEqual(t, snapshot.SizeId, SidecarNameSizeSmall)
		connect.AssertEqual(t, snapshot.Rows.Get(0).Site, "bank.example")
		connect.AssertEqual(t, snapshot.Rows.Get(0).OpenUrl, "https://bank.example/")
		connect.AssertEqual(t, snapshot.Rows.Get(1).OpenUrl, "")
		page.SetQuery("SHOP")
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().MatchCount, int64(1))

		for i := range 250 {
			logins.entries = append(logins.entries, login("sam@ravenwood.ur.network", "site-"+string(rune('a'+i%26))+strings.Repeat("x", i/26)+".example"))
		}
		page.SetQuery("")
		page.Refresh()
		sidecarViewSettle()
		snapshot = page.GetSnapshot()
		connect.AssertEqual(t, snapshot.SizeId, SidecarNameSizeLarge)
		connect.AssertEqual(t, snapshot.Rows.Len(), 100)
		connect.AssertEqual(t, snapshot.HasMore, true)
		page.LoadMore()
		page.LoadMore()
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().Rows.Len(), 253)
	})
}
