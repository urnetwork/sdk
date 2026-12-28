//go:build !ios_extension

package sdk

// sidecar_team_waiting_view_controller_test.go -- the waiting list's controller
// over admissions a test sets: what was shown is what is signed, and nothing is
// signed for a tap on what was there before. These are the Android app's
// TeamAdmissionsModelTest, carried over with its code, less its approval of all,
// and the rows it did not show.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

const testSafetyNumber = "012345678901234567890123456789012345678901234567890123456789"

// A queue of admissions, over a Team.
type testTeamWaitingSource struct {
	*testTeamSource
	waits      []sidecarTeamAdmission
	waitsErr   error
	waitsCount int
	heard      map[int]func(admissions []sidecarTeamAdmission)

	approved []string
	// what each yes named as signed out
	signedOut []string
	// the devices the verified log has, and how often it was asked
	live         []string
	admittedAsks int
	// refuses the approval of an id
	refusals map[string]error
	refused  []string
	// refuses the refusal of a device
	refuseErr error
	// what an approval does to what waits; nil for taking the device off
	admit func(waits []sidecarTeamAdmission, id string) []sidecarTeamAdmission
}

func testTeamAdmission(i int) sidecarTeamAdmission {
	return sidecarTeamAdmission{
		id: fmt.Sprintf("request-%06d", i), sidecarId: fmt.Sprintf("device-%d", i), memberId: testTeamMemberId, mine: true,
		raisedMillis: int64(1000 * i), safetyNumber: testSafetyNumber, approvable: true,
	}
}

func newTestTeamWaitingSource(admissions ...sidecarTeamAdmission) *testTeamWaitingSource {
	return &testTeamWaitingSource{
		testTeamSource: newTestTeamSource(),
		waits:          admissions,
		heard:          map[int]func(admissions []sidecarTeamAdmission){},
		refusals:       map[string]error{},
	}
}

func (self *testTeamWaitingSource) listenAdmissions(changed func(admissions []sidecarTeamAdmission)) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nextId += 1
	id := self.nextId
	self.heard[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.heard, id)
	})
}

func (self *testTeamWaitingSource) admissions(ctx context.Context) ([]sidecarTeamAdmission, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.waitsCount += 1
	if self.waitsErr != nil {
		return nil, self.waitsErr
	}
	return append([]sidecarTeamAdmission{}, self.waits...), nil
}

func (self *testTeamWaitingSource) admitted(ctx context.Context, sidecarId string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.admittedAsks += 1
	return slices.Contains(self.live, sidecarId)
}

func (self *testTeamWaitingSource) approve(ctx context.Context, admission *sidecarTeamAdmission) error {
	id := admission.id
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.approved, self.signedOut = append(self.approved, id), append(self.signedOut, admission.signsOut)
	if err := self.refusals[id]; err != nil {
		return err
	}
	if self.admit != nil {
		self.waits = self.admit(self.waits, id)
		return nil
	}
	self.waits = slices.DeleteFunc(slices.Clone(self.waits), func(admission sidecarTeamAdmission) bool { return admission.id == id })
	return nil
}

func (self *testTeamWaitingSource) refuse(ctx context.Context, sidecarId string) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refused = append(self.refused, sidecarId)
	if self.refuseErr != nil {
		return self.refuseErr
	}
	self.waits = slices.DeleteFunc(slices.Clone(self.waits), func(admission sidecarTeamAdmission) bool { return admission.sidecarId == sidecarId })
	return nil
}

// Sets what waits, and tells it as the approvals do.
func (self *testTeamWaitingSource) say(admissions ...sidecarTeamAdmission) {
	heard := func() []func(admissions []sidecarTeamAdmission) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.waits = admissions
		heard := []func(admissions []sidecarTeamAdmission){}
		for _, each := range self.heard {
			heard = append(heard, each)
		}
		return heard
	}()
	for _, each := range heard {
		each(append([]sidecarTeamAdmission{}, admissions...))
	}
}

type testTeamWaitingListener func()

func (self testTeamWaitingListener) TeamWaitingChanged() {
	self()
}

type testTeamWaitingView struct {
	*SidecarTeamWaitingViewController
	t      *testing.T
	source *testTeamWaitingSource
	member *testTeamMember
	app    *sidecarTestApp[SidecarTeamWaitingSnapshot]
	holder *sidecarTestHolder[SidecarTeamWaitingRow]
}

func openTestTeamWaitingView(t *testing.T, ownerCtx context.Context, source *testTeamWaitingSource) *testTeamWaitingView {
	t.Helper()
	self := &testTeamWaitingView{t: t, source: source, member: &testTeamMember{}, holder: &sidecarTestHolder[SidecarTeamWaitingRow]{}}
	self.SidecarTeamWaitingViewController = newSidecarTeamWaitingViewController(ownerCtx, source, self.member)
	self.app = &sidecarTestApp[SidecarTeamWaitingSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamWaitingSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarTeamWaitingSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(testTeamWaitingListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

// The row of the i-th device as the app has it.
func (self *testTeamWaitingView) row(i int) *SidecarTeamWaitingRow {
	self.t.Helper()
	key := testTeamAdmission(i).id
	for _, row := range self.holder.rows {
		if row.Key == key {
			return row
		}
	}
	self.t.Fatalf("no row %s in %s", key, self.shown())
	return nil
}

// The rows the app has, by their number, with what each says.
func (self *testTeamWaitingView) shown() string {
	rows := []string{}
	for _, row := range self.holder.rows {
		text := strings.TrimLeft(strings.TrimPrefix(row.Key, "request-"), "0")
		if row.ReasonId != "" {
			text += ":" + row.ReasonId
		}
		rows = append(rows, text)
	}
	return strings.Join(rows, " ")
}

// Opens the request of the i-th device. A sentence that has to be read first holds the yes back.
func (self *testTeamWaitingView) request(i int) *SidecarTeamWaitingRequest {
	self.t.Helper()
	self.OpenRequest(testTeamAdmission(i).id)
	sidecarViewSettle()
	request := self.GetSnapshot().Request
	if request == nil || request.Row.Key != testTeamAdmission(i).id || request.StateId != SidecarTeamStepConfirm ||
		request.CanApprove != (request.Row.ReasonId == "" && request.BrowserNoteId == "" && request.SignsOutNoteId == "") {
		self.t.Fatalf("the request of %d opened as %s", i, sidecarTestJson(self.t, request))
	}
	return request
}

// The number is twelve groups of five with its leading zeroes, and nothing else
// is a number that can be compared.
func TestSidecarSafetyNumberGroups(t *testing.T) {
	groups := sidecarSafetyNumberGroups(testSafetyNumber)
	if len(groups) != 12 || strings.Join(groups, "") != testSafetyNumber {
		t.Fatalf("read as %v", groups)
	}
	for _, group := range groups {
		if len(group) != 5 {
			t.Fatalf("read as %v", groups)
		}
	}
	for _, safetyNumber := range []string{"", testSafetyNumber[1:], testSafetyNumber + "0", "a" + testSafetyNumber[1:], "٠" + testSafetyNumber[2:]} {
		if groups := sidecarSafetyNumberGroups(safetyNumber); groups != nil {
			t.Errorf("%q was read as %v", safetyNumber, groups)
		}
	}
}

// Opening signs nothing, and a list that could not be read is told apart from
// one with nobody in it.
func TestSidecarTeamWaitingOpens(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource()
		source.waitsErr = &sidecarTeamError{code: SidecarTeamErrorFailed}
		view := openTestTeamWaitingView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadFailed {
			t.Fatalf("not read: %+v", read)
		}
		source.set(func(*testTeamSource) { source.waitsErr = nil })
		view.Refresh()
		sidecarViewSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadEmpty {
			t.Fatalf("nobody waits: %+v", read)
		}
		// the same request twice is no list to act on
		source.set(func(*testTeamSource) {
			source.waits = []sidecarTeamAdmission{testTeamAdmission(1), testTeamAdmission(1)}
		})
		view.Refresh()
		sidecarViewSettle()
		if len(view.holder.rows) != 0 || view.GetSnapshot().Read.Stale == SidecarStaleNone {
			t.Fatalf("the same request twice: %s, %+v", view.shown(), view.GetSnapshot().Read)
		}
		if len(source.approved) != 0 {
			t.Fatalf("opening approved %v", source.approved)
		}
	})
}

// Every admission is shown, the last raised first, and each that is not this
// person's to approve says why.
func TestSidecarTeamWaitingRows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		other, noNumber, signed, colleague := testTeamAdmission(1), testTeamAdmission(2), testTeamAdmission(3), testTeamAdmission(4)
		other.approvable = false
		noNumber.safetyNumber = testSafetyNumber[1:]
		signed.approvable, signed.signed, signed.signatureCount, signed.signaturesNeeded = false, true, 1, 2
		colleague.mine, colleague.memberId, colleague.memberEmail = false, testTeamOtherId, "colleague@example.invalid"
		source := newTestTeamWaitingSource(other, noNumber, signed, colleague)
		view := openTestTeamWaitingView(t, ownerCtx, source)
		want := "4 3:" + SidecarTeamWaitingSigned + " 2:" + SidecarTeamWaitingNoNumber + " 1:" + SidecarTeamWaitingOther
		if view.shown() != want {
			t.Fatalf("shows %s, want %s", view.shown(), want)
		}
		if row := view.row(4); row.Mine || row.MemberEmail != "colleague@example.invalid" {
			t.Fatalf("a colleague's: %+v", row)
		}
		if row := view.row(3); row.SignatureCount != 1 || row.SignaturesNeeded != 2 {
			t.Fatalf("one that needs another admin: %+v", row)
		}
		// what can't be refused says why once its request is open (TestSidecarTeamWaitingRefusesWhatIsTheirs)
		if snapshot := view.GetSnapshot(); snapshot.RefuseReasonId != "" || snapshot.Request != nil {
			t.Fatalf("with no request open refusing says %q, and %+v is open", snapshot.RefuseReasonId, snapshot.Request)
		}
		// each opens, and none of the others can be approved
		for _, i := range []int{1, 2, 3} {
			request := view.request(i)
			view.Approve(request.Id)
			view.SayMismatch(request.Id)
			sidecarViewSettle()
			request = view.GetSnapshot().Request
			if request.CanApprove || request.StateId != SidecarTeamStepConfirm || request.Row.ReasonId != view.row(i).ReasonId || (request.SafetyNumber.Len() == 12) != (i != 2) {
				t.Fatalf("the request of %d: %s", i, sidecarTestJson(t, request))
			}
		}
		if view.shown() != want || len(source.approved) != 0 {
			t.Fatalf("approved %v, shows %s", source.approved, view.shown())
		}
		if request := view.request(4); !request.CanApprove || request.ReadsId != "" {
			t.Fatalf("a colleague's: %s", sidecarTestJson(t, request))
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		sidecarViewSettle()
		request := view.GetSnapshot().Request
		if row := view.row(4); row.ReasonId != SidecarTeamNotOffline || request.Row.ReasonId != SidecarTeamNotOffline || request.CanApprove {
			t.Fatalf("without a connection: %+v, %s", row, sidecarTestJson(t, request))
		}
	})
}

// An invited person's request says whom it lets in and as what, as this device
// kept the invite, and what was compared is that too. One that cannot be let in
// says why, and is not taken for one that was signed.
func TestSidecarTeamWaitingInvitedPerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		invited := func(i int) sidecarTeamAdmission {
			admission := testTeamAdmission(i)
			admission.mine, admission.memberId = false, testTeamOtherId
			admission.inviteId, admission.inviteEmail = fmt.Sprintf("invite-%d", i), "priya@team-test.example"
			admission.inviteRole, admission.inviteGives, admission.inviteExpireMillis = SidecarTeamRoleAdmin, SidecarTeamRoleMember, 5000
			return admission
		}
		stranger := testTeamAdmission(2)
		stranger.mine, stranger.approvable, stranger.refusal = false, false, SidecarAdmissionProof
		source := newTestTeamWaitingSource(invited(1), stranger)
		view := openTestTeamWaitingView(t, ownerCtx, source)
		if want := "2:" + SidecarAdmissionProof + " 1"; view.shown() != want {
			t.Fatalf("shows %s, want %s", view.shown(), want)
		}
		if row := view.row(1); !row.Invited || row.InvitedEmail != "priya@team-test.example" || row.InvitedRoleId != SidecarTeamRoleAdmin ||
			row.GivesRoleId != SidecarTeamRoleMember || row.InTeam || row.InviteExpireMillis != 5000 {
			t.Fatalf("an invited person: %+v", row)
		}
		if row := view.row(2); row.Invited {
			t.Fatalf("a stranger: %+v", row)
		}
		request := view.request(2)
		view.Approve(request.Id)
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; request.CanApprove || len(source.approved) != 0 {
			t.Fatalf("a stranger: %s", sidecarTestJson(t, request))
		}

		// another role than the one that was compared is compared again
		request = view.request(1)
		if !request.CanApprove {
			t.Fatalf("compared: %s", sidecarTestJson(t, request))
		}
		changed := invited(1)
		changed.inviteGives = SidecarTeamRoleAuditor
		source.say(changed, stranger)
		sidecarViewSettle()
		view.Approve(request.Id)
		sidecarViewSettle()
		if len(source.approved) != 0 {
			t.Fatalf("approved %v as another role than was compared", source.approved)
		}
		request = view.request(1)
		view.Approve(request.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ApprovedId != SidecarTeamApprovedInvited || len(source.approved) != 1 {
			t.Fatalf("approved %v, and says %q", source.approved, snapshot.ApprovedId)
		}

		// what may be missing from the list is said
		if snapshot := view.GetSnapshot(); snapshot.InvitedErrorId != "" {
			t.Fatalf("the requests were read: %q", snapshot.InvitedErrorId)
		}
		source.move(func(facts *sidecarTeamFacts) {
			facts.unread = map[string]*sidecarTeamError{sidecarTeamViewJoins: {code: SidecarTeamErrorUnavailable}}
		}, false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.InvitedErrorId != SidecarTeamErrorUnavailable {
			t.Fatalf("the requests were not read: %q", snapshot.InvitedErrorId)
		}
	})
}

// A device is approved once, and only in the request that is open.
func TestSidecarTeamWaitingApprovesWhatIsOpen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1), testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		first := view.request(1)
		// one that was left says nothing about the next
		second := view.request(2)
		view.Approve(first.Id)
		view.SayMismatch(first.Id)
		view.CloseRequest(first.Id)
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; len(source.approved) != 0 || request == nil || request.Id != second.Id || !request.CanApprove {
			t.Fatalf("approved %v by a request that is gone: %s", source.approved, sidecarTestJson(t, request))
		}
		again := view.request(1)
		view.Approve(again.Id)
		view.Approve(again.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !slices.Equal(source.approved, []string{testTeamAdmission(1).id}) || view.shown() != "2" ||
			snapshot.Request != nil || snapshot.ApprovedId != SidecarTeamApprovedOwn {
			t.Fatalf("approved %v, shows %s and %q", source.approved, view.shown(), snapshot.ApprovedId)
		}
		// what was done goes as the next request opens
		view.OpenRequest(testTeamAdmission(2).id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ApprovedId != "" || snapshot.Request == nil {
			t.Fatalf("still says %q", snapshot.ApprovedId)
		}
	})
}

// Which browsers it signs out is said before the yes too, also for one that only reads, and the yes names those that were
// said. Another list is another request, whose page says it again.
func TestSidecarTeamWaitingSaysWhichBrowsersItSignsOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		browsers := []sidecar.SidecarSignedOutBrowser{{SidecarId: sidecar.NewId(), Name: "Firefox on Linux", LastUseMs: 1}, {SidecarId: sidecar.NewId(), LastUseMs: 2}}
		reader := testTeamAdmission(1)
		reader.signsOut = sidecarTeamSignsOutText(&sidecar.SidecarSignsOut{Browsers: browsers[:1], Days: 90, Mine: true})
		source := newTestTeamWaitingSource(reader, testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		if request := view.request(2); request.SignsOutNoteId != "" || request.SignsOutBrowsers.Len() != 0 || !request.CanApprove {
			t.Fatalf("one that signs out nobody: %s", sidecarTestJson(t, request))
		}
		before := view.request(1)
		if before.SignsOutNoteId != "signs_out_browser" || before.SignsOutDays != 90 || before.SignsOutBrowsers.Len() != 1 ||
			before.SignsOutBrowsers.Get(0).Name != "Firefox on Linux" || before.CanApprove {
			t.Fatalf("one: %s", sidecarTestJson(t, before))
		}
		view.SayBrowserNoteShown(before.Id)
		sidecarViewSettle()
		if !view.GetSnapshot().Request.CanApprove {
			t.Fatal("shown, and still no yes")
		}
		reader.signsOut = sidecarTeamSignsOutText(&sidecar.SidecarSignsOut{Browsers: browsers, Days: 90, Mine: true})
		source.say(reader)
		sidecarViewSettle()
		after := view.GetSnapshot().Request
		if after.Id == before.Id || after.CanApprove || after.SignsOutNoteId != "signs_out_browsers" ||
			after.SignsOutBrowsers.Get(1).Name != browsers[1].SidecarId.String()[:8] {
			t.Fatalf("the changed list: %s", sidecarTestJson(t, after))
		}
		view.SayBrowserNoteShown(after.Id)
		view.Approve(after.Id)
		sidecarViewSettle()
		if !slices.Equal(source.signedOut, []string{reader.signsOut}) {
			t.Fatalf("the yes names %v", source.signedOut)
		}
	})
}

// A browser is let in only once its page showed what the code served to it can do, for the request that is open now.
func TestSidecarTeamWaitingSaysWhatABrowserCanDoBeforeTheYes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		browser := testTeamAdmission(1)
		browser.browserNoteId, browser.browserNoteText = "does_admit_browser", "This is a browser."
		source := newTestTeamWaitingSource(browser, testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		if request := view.request(2); request.Row.Browser || request.BrowserNoteId != "" || !request.CanApprove {
			t.Fatalf("a phone: %s", sidecarTestJson(t, request))
		}
		before := view.request(1)
		view.Approve(before.Id)
		sidecarViewSettle()
		request := view.GetSnapshot().Request
		if len(source.approved) != 0 || !request.Row.Browser || request.CanApprove || request.StateId != SidecarTeamStepConfirm ||
			request.BrowserNoteId != browser.browserNoteId || request.BrowserNoteText != browser.browserNoteText {
			t.Fatalf("before the page showed it, approved %v: %s", source.approved, sidecarTestJson(t, request))
		}
		view.SayBrowserNoteShown(before.Id)
		sidecarViewSettle()
		if !view.GetSnapshot().Request.CanApprove {
			t.Fatal("shown, and still no yes")
		}
		// another number is another request, whose page shows it again
		browser.safetyNumber = testSafetyNumber[1:] + "0"
		source.say(browser)
		sidecarViewSettle()
		view.SayBrowserNoteShown(before.Id)
		sidecarViewSettle()
		if request = view.GetSnapshot().Request; request.Id == before.Id || request.CanApprove {
			t.Fatalf("the changed one: %s", sidecarTestJson(t, request))
		}
		view.SayBrowserNoteShown(request.Id)
		view.Approve(request.Id)
		sidecarViewSettle()
		if !slices.Equal(source.approved, []string{browser.id}) {
			t.Fatalf("approved %v", source.approved)
		}
	})
}

// A device that changes is another request, on the screen and at the last moment:
// its number, and whose it is said to be.
func TestSidecarTeamWaitingStopsAtAChangedDevice(t *testing.T) {
	changes := map[string]func(admission *sidecarTeamAdmission){
		"number": func(admission *sidecarTeamAdmission) { admission.safetyNumber = testSafetyNumber[1:] + "0" },
		"device": func(admission *sidecarTeamAdmission) { admission.sidecarId = "another" },
		"member": func(admission *sidecarTeamAdmission) { admission.memberId, admission.mine = testTeamOtherId, false },
		"name":   func(admission *sidecarTeamAdmission) { admission.memberEmail = "colleague@example.invalid" },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			changed := testTeamAdmission(1)
			change(&changed)
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamWaitingSource(testTeamAdmission(1))
				view := openTestTeamWaitingView(t, ownerCtx, source)
				before := view.request(1)
				source.say(changed)
				sidecarViewSettle()
				view.Approve(before.Id)
				sidecarViewSettle()
				request := view.GetSnapshot().Request
				if len(source.approved) != 0 || request.Id == before.Id || strings.Join(request.SafetyNumber.getAll(), "") != changed.safetyNumber || request.Row.MemberId != changed.memberId {
					t.Fatalf("while it is open: %s", sidecarTestJson(t, request))
				}
			})
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamWaitingSource(testTeamAdmission(1), testTeamAdmission(2))
				view := openTestTeamWaitingView(t, ownerCtx, source)
				before := view.request(1)
				// it changes, and nobody says so
				source.set(func(*testTeamSource) { source.waits = []sidecarTeamAdmission{changed, testTeamAdmission(2)} })
				view.Approve(before.Id)
				sidecarViewSettle()
				request := view.GetSnapshot().Request
				if len(source.approved) != 0 || request.Id == before.Id || request.StateId != SidecarTeamStepFailed || request.ErrorId != SidecarTeamErrorChanged ||
					strings.Join(request.SafetyNumber.getAll(), "") != changed.safetyNumber {
					t.Fatalf("approved %v: %s", source.approved, sidecarTestJson(t, request))
				}
				// what is there now can be approved
				view.Approve(before.Id)
				view.Approve(request.Id)
				sidecarViewSettle()
				if !slices.Equal(source.approved, []string{changed.id}) {
					t.Fatalf("approved %v", source.approved)
				}
			})
		})
	}
	// more signatures on it are no other device
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		signed := testTeamAdmission(1)
		signed.signaturesNeeded = 3
		source := newTestTeamWaitingSource(signed)
		view := openTestTeamWaitingView(t, ownerCtx, source)
		before := view.request(1)
		signed.signatureCount = 1
		source.say(signed)
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; !request.CanApprove || request.Id != before.Id || request.Row.SignatureCount != 1 {
			t.Fatalf("after another admin signed: %s", sidecarTestJson(t, request))
		}
	})
}

// A person who closes the prompt for the computer's unlock approved nothing and knows it: the request stands as before.
func TestSidecarTeamWaitingStandsWithoutTheUnlock(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1))
		source.refusals[testTeamAdmission(1).id] = &sidecarTeamError{code: sidecarTeamViewNotUnlocked}
		view := openTestTeamWaitingView(t, ownerCtx, source)
		view.Approve(view.request(1).Id)
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; len(source.approved) != 1 || request.StateId != SidecarTeamStepConfirm || request.ErrorId != "" || !request.CanApprove {
			t.Fatalf("approved %v: %s", source.approved, sidecarTestJson(t, request))
		}
	})
}

// A refused approval says why and is not sent again by itself, and a device that
// somebody else answered says so.
func TestSidecarTeamWaitingRefusedAndGone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1), testTeamAdmission(2))
		source.refusals[testTeamAdmission(1).id] = &sidecarTeamError{code: "refused", message: "no presence"}
		view := openTestTeamWaitingView(t, ownerCtx, source)
		view.Approve(view.request(1).Id)
		sidecarViewSettle()
		request := view.GetSnapshot().Request
		if len(source.approved) != 1 || request.StateId != SidecarTeamStepFailed || request.ErrorId != "refused" || request.ErrorMessage != "no presence" ||
			!request.CanApprove || view.GetSnapshot().ApprovedId != "" || view.shown() != "2 1" {
			t.Fatalf("approved %v: %s", source.approved, sidecarTestJson(t, request))
		}
		source.say(testTeamAdmission(2))
		sidecarViewSettle()
		view.Approve(request.Id)
		sidecarViewSettle()
		if request = view.GetSnapshot().Request; len(source.approved) != 1 || request.Row.ReasonId != SidecarTeamWaitingGone || request.CanApprove || view.shown() != "2" {
			t.Fatalf("approved %v once it was gone: %s", source.approved, sidecarTestJson(t, request))
		}
		view.CloseRequest(request.Id)
		sidecarViewSettle()
		if request = view.GetSnapshot().Request; request != nil {
			t.Fatalf("still open: %s", sidecarTestJson(t, request))
		}
	})
}

// A device that takes two admins is signed here and waits, and a colleague's is
// told apart from the person's own.
func TestSidecarTeamWaitingTellsWhatWasSigned(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		two, colleague := testTeamAdmission(1), testTeamAdmission(2)
		two.signaturesNeeded = 2
		colleague.mine = false
		source := newTestTeamWaitingSource(two, colleague)
		source.admit = func(waits []sidecarTeamAdmission, id string) []sidecarTeamAdmission {
			next := []sidecarTeamAdmission{}
			for _, admission := range waits {
				if admission.id == two.id {
					if id == two.id {
						admission.signed, admission.approvable, admission.signatureCount = true, false, 1
					}
					next = append(next, admission)
				}
			}
			return next
		}
		view := openTestTeamWaitingView(t, ownerCtx, source)
		for _, test := range []struct {
			i          int
			approvedId string
			shown      string
		}{
			{2, SidecarTeamApprovedColleague, "1"},
			{1, SidecarTeamApprovedSigned, "1:" + SidecarTeamWaitingSigned},
		} {
			view.Approve(view.request(test.i).Id)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.ApprovedId != test.approvedId || snapshot.Request != nil || view.shown() != test.shown {
				t.Fatalf("after %d: %q, shows %s", test.i, snapshot.ApprovedId, view.shown())
			}
		}
	})
}

// Leaving the screen closes the request, but not an approval on its way, and another sign-in shows nothing of either.
func TestSidecarTeamWaitingEndsWithItsScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1), testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		view.request(1)
		view.Stop()
		view.Start()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Request != nil || view.shown() != "2 1" {
			t.Fatalf("came back with %s and %s", view.shown(), sidecarTestJson(t, snapshot.Request))
		}
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		sending := view.request(2)
		view.Approve(sending.Id)
		sidecarViewSettle()
		// nothing takes its place while it is sent
		view.CloseRequest(sending.Id)
		view.OpenRequest(testTeamAdmission(1).id)
		view.OpenDevice(testTeamAdmission(1).id, testTeamAdmission(1).sidecarId)
		view.SayMismatch(sending.Id)
		view.Stop()
		view.Start()
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; request == nil || request.Id != sending.Id || request.StateId != SidecarTeamStepSending {
			t.Fatalf("while it is signed: %s", sidecarTestJson(t, request))
		}
		view.member.leave()
		close(hold)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !slices.Equal(source.approved, []string{testTeamAdmission(2).id}) || snapshot.List.Count != 0 ||
			snapshot.Request != nil || snapshot.ApprovedId != "" || snapshot.Read.ErrorId != SidecarTeamErrorSignedOut {
			t.Fatalf("approved %v after the sign-in ended: %s", source.approved, sidecarTestJson(t, snapshot))
		}
	})
}

// Another number ends in a warning: nothing is signed or refused, and the device
// still waits. One that then changes is compared anew.
func TestSidecarTeamWaitingWarnsOfAnotherNumber(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		request := view.request(1)
		view.SayMismatch(request.Id)
		view.Approve(request.Id)
		sidecarViewSettle()
		request = view.GetSnapshot().Request
		if len(source.approved) != 0 || request.StateId != SidecarTeamStepMismatch || request.CanApprove || request.Row.ReasonId != "" || view.shown() != "1" {
			t.Fatalf("approved %v: %s", source.approved, sidecarTestJson(t, request))
		}
		changed := testTeamAdmission(1)
		changed.safetyNumber = testSafetyNumber[1:] + "0"
		source.say(changed)
		sidecarViewSettle()
		if next := view.GetSnapshot().Request; next.StateId != SidecarTeamStepConfirm || next.Id == request.Id || !next.CanApprove {
			t.Fatalf("after it changed: %s", sidecarTestJson(t, next))
		}
		view.CloseRequest(request.Id)
		view.CloseRequest(view.GetSnapshot().Request.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Request != nil || view.shown() != "1" {
			t.Fatalf("left as %s", sidecarTestJson(t, snapshot))
		}
	})
}

// A device is refused after a question, once, also when it shows another number,
// and one that changed under the question is refused by no press on it.
func TestSidecarTeamWaitingRefuses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1), testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		request := view.request(1)
		view.Refuse(request.Id)
		view.SayMismatch(request.Id)
		view.OpenRefusal(request.Id)
		view.Approve(request.Id)
		sidecarViewSettle()
		asked := view.GetSnapshot().Request
		if asked.StateId != SidecarTeamStepRefuse || !asked.CanRefuse || asked.CanApprove || asked.Refusing || len(source.refused) != 0 || len(source.approved) != 0 {
			t.Fatalf("asks %s, refused %v", sidecarTestJson(t, asked), source.refused)
		}
		view.CancelRefusal(request.Id)
		sidecarViewSettle()
		view.Approve(request.Id)
		sidecarViewSettle()
		if left := view.GetSnapshot().Request; left.StateId != SidecarTeamStepMismatch || left.CanApprove || !left.CanRefuse || len(source.approved) != 0 {
			t.Fatalf("approved %v, left as %s", source.approved, sidecarTestJson(t, left))
		}
		// a refusal that failed takes the other number back no more than one that was left
		view.OpenRefusal(request.Id)
		source.set(func(*testTeamSource) { source.refuseErr = errors.New("no answer") })
		view.Refuse(request.Id)
		sidecarViewSettle()
		view.Approve(request.Id)
		sidecarViewSettle()
		if failed := view.GetSnapshot().Request; failed.StateId != SidecarTeamStepFailed || failed.CanApprove || !failed.CanRefuse || len(source.approved) != 0 {
			t.Fatalf("approved %v, failed as %s", source.approved, sidecarTestJson(t, failed))
		}
		source.set(func(*testTeamSource) { source.refuseErr, source.refused = nil, nil })
		view.OpenRefusal(request.Id)
		changed := testTeamAdmission(1)
		changed.safetyNumber = testSafetyNumber[1:] + "0"
		source.say(changed, testTeamAdmission(2))
		sidecarViewSettle()
		view.Refuse(request.Id)
		sidecarViewSettle()
		now := view.GetSnapshot().Request
		if now.StateId != SidecarTeamStepConfirm || len(source.refused) != 0 {
			t.Fatalf("after it changed, refused %v: %s", source.refused, sidecarTestJson(t, now))
		}
		view.OpenRefusal(now.Id)
		hold := make(chan struct{})
		source.set(func(*testTeamSource) { source.hold = hold })
		view.Refuse(now.Id)
		view.Refuse(now.Id)
		view.Approve(now.Id)
		sidecarViewSettle()
		if sending := view.GetSnapshot().Request; sending.StateId != SidecarTeamStepSending || !sending.Refusing || sending.CanRefuse {
			t.Fatalf("while it is sent: %s", sidecarTestJson(t, sending))
		}
		close(hold)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.Refused || snapshot.Request != nil || snapshot.ApprovedId != "" || view.shown() != "2" ||
			!slices.Equal(source.refused, []string{changed.sidecarId}) || len(source.approved) != 0 {
			t.Fatalf("refused %v: %s", source.refused, sidecarTestJson(t, snapshot))
		}
		view.request(2)
		if view.GetSnapshot().Refused {
			t.Error("the last refusal is told of the next device")
		}
	})
}

// Whose device a person may refuse, and what is said where they may not or where
// the server says no.
func TestSidecarTeamWaitingRefusesWhatIsTheirs(t *testing.T) {
	colleague := testTeamAdmission(1)
	colleague.memberId, colleague.mine, colleague.approvable = "colleague", false, false
	invited := testTeamAdmission(1)
	invited.memberId, invited.mine, invited.inviteId = "newcomer", false, "invite"
	signed := testTeamAdmission(1)
	signed.signed = true
	for name, test := range map[string]struct {
		admission sidecarTeamAdmission
		role      string
		offline   bool
		reason    string
	}{
		"own":                      {admission: testTeamAdmission(1), role: SidecarTeamRoleMember},
		"own, offline":             {admission: testTeamAdmission(1), role: SidecarTeamRoleMember, offline: true, reason: SidecarTeamNotOffline},
		"own, signed":              {admission: signed, role: SidecarTeamRoleMember, reason: SidecarTeamWaitingSigned},
		"invited":                  {admission: invited, role: SidecarTeamRoleMember},
		"a colleague's":            {admission: colleague, role: SidecarTeamRoleMember, reason: SidecarTeamWaitingOther},
		"a colleague's, auditor":   {admission: colleague, role: SidecarTeamRoleAuditor, reason: SidecarTeamWaitingOther},
		"a colleague's, IT admin":  {admission: colleague, role: SidecarTeamRoleItAdmin},
		"a colleague's, Owner":     {admission: colleague, role: SidecarTeamRoleOwner},
		"a colleague's, Net admin": {admission: colleague, role: SidecarTeamRoleNetworkAdmin, reason: SidecarTeamWaitingOther},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := newTestTeamWaitingSource(test.admission)
				source.now.standing.role, source.now.standing.offline = test.role, test.offline
				source.refuseErr = &sidecarTeamError{code: SidecarTeamErrorWaitingForbidden}
				view := openTestTeamWaitingView(t, ownerCtx, source)
				view.OpenRequest(test.admission.id)
				sidecarViewSettle()
				snapshot := view.GetSnapshot()
				if snapshot.RefuseReasonId != test.reason || snapshot.Request.CanRefuse != (test.reason == "") {
					t.Fatalf("shows %s", sidecarTestJson(t, snapshot))
				}
				view.OpenRefusal(snapshot.Request.Id)
				view.Refuse(snapshot.Request.Id)
				sidecarViewSettle()
				if test.reason != "" {
					if len(source.refused) != 0 {
						t.Errorf("refused %v", source.refused)
					}
					return
				}
				if snapshot := view.GetSnapshot(); snapshot.Refused || snapshot.Request.StateId != SidecarTeamStepFailed || !snapshot.Request.Refusing ||
					snapshot.Request.ErrorId != SidecarTeamErrorWaitingForbidden || view.shown() == "" {
					t.Fatalf("after the server's no: %s", sidecarTestJson(t, snapshot))
				}
			})
		})
	}
}

// The page of one device opens on its approval's id, before the list was read and
// while that read fails, and tells what waits no longer from what was let in.
func TestSidecarTeamWaitingOpensOneDevice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		device := testTeamAdmission(1)
		device.personal = true
		source := newTestTeamWaitingSource(testTeamAdmission(2))
		source.waitsErr = &sidecarTeamError{code: SidecarTeamErrorFailed}
		view := openTestTeamWaitingView(t, ownerCtx, source)
		view.OpenDevice(device.id, device.sidecarId)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Request != nil || snapshot.Opening == nil || snapshot.Opening.State != SidecarReadFailed || !snapshot.Opening.CanRetry {
			t.Fatalf("not read: %s", sidecarTestJson(t, snapshot))
		}
		source.set(func(*testTeamSource) {
			source.waitsErr = nil
			source.waits = append(source.waits, device)
		})
		view.Refresh()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Opening != nil || snapshot.Request == nil || snapshot.Request.Row.Key != device.id || !snapshot.Request.CanApprove || snapshot.Request.ReadsId != SidecarTeamDeviceReadsAll {
			t.Fatalf("opened as %s", sidecarTestJson(t, snapshot))
		}
		view.Approve(snapshot.Request.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Request != nil || snapshot.ApprovedId != SidecarTeamApprovedOwn || !slices.Equal(source.approved, []string{device.id}) {
			t.Fatalf("approved %v: %s", source.approved, sidecarTestJson(t, snapshot))
		}

		// opened when it no longer waits, and not in the log
		view.OpenDevice(device.id, device.sidecarId)
		sidecarViewSettle()
		request := view.GetSnapshot().Request
		if request == nil || request.Row.ReasonId != SidecarTeamWaitingGone || request.CanApprove || request.SafetyNumber.Len() != 0 || view.GetSnapshot().ApprovedId != "" {
			t.Fatalf("not waiting: %s", sidecarTestJson(t, request))
		}
		// another device let it in
		source.set(func(*testTeamSource) { source.live = []string{device.sidecarId} })
		view.OpenDevice(device.id, device.sidecarId)
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; request.Row.ReasonId != SidecarTeamWaitingAdmitted || request.CanApprove {
			t.Fatalf("let in elsewhere: %s", sidecarTestJson(t, request))
		}

		// one that is on the screen goes the same way
		source.set(func(*testTeamSource) { source.live = []string{testTeamAdmission(2).sidecarId} })
		view.request(2)
		source.say()
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; request.Row.ReasonId != SidecarTeamWaitingAdmitted {
			t.Fatalf("let in while it was open: %s", sidecarTestJson(t, request))
		}

		// nothing of a colleague's is asked of the person's own log
		asks := source.admittedAsks
		colleague := testTeamAdmission(3)
		colleague.mine = false
		source.say(colleague)
		view.request(3)
		source.say()
		sidecarViewSettle()
		if request := view.GetSnapshot().Request; request.Row.ReasonId != SidecarTeamWaitingGone || source.admittedAsks != asks {
			t.Fatalf("a colleague's: %s", sidecarTestJson(t, request))
		}
	})
}

// A page that was left while its device was looked for opens nothing later.
func TestSidecarTeamWaitingForgetsTheDeviceWithItsScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmission(1))
		source.waitsErr = &sidecarTeamError{code: SidecarTeamErrorFailed}
		view := openTestTeamWaitingView(t, ownerCtx, source)
		view.OpenDevice(testTeamAdmission(1).id, testTeamAdmission(1).sidecarId)
		sidecarViewSettle()
		view.Stop()
		source.set(func(*testTeamSource) { source.waitsErr = nil })
		view.Start()
		view.Refresh()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Request != nil || snapshot.Opening != nil || view.shown() != "1" {
			t.Fatalf("came back as %s", sidecarTestJson(t, snapshot))
		}
	})
}
