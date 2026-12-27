//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The page's answer to one request, and what it was asked.
type testTeamPageNetwork struct {
	status int
	reply  string
	err    error

	name string
	body map[string]any
}

func (self *testTeamPageNetwork) Ask(ctx context.Context, name string, body []byte) (int, []byte, error) {
	self.name, self.body = name, map[string]any{}
	if err := json.Unmarshal(body, &self.body); err != nil {
		return 0, nil, err
	}
	return self.status, []byte(self.reply), self.err
}

func testTeamPageSource(network SidecarPageNetwork) *sidecarTeamAccessPageSource {
	owner := &Sidecar{}
	owner.SetPageNetwork(network)
	return newSidecarTeamViewSource(owner, nil)
}

// Whether the request is about id alone and carries what the test signed.
func testTeamPageSigned(network *testTeamPageNetwork, field string, id string) bool {
	return len(network.body) == 2 && network.body[field] == id && network.body["statement"] == base64.StdEncoding.EncodeToString([]byte("signed"))
}

// A denial counts only where the server says that the person has no access any more. What nobody knows is said as such, so
// that it is neither signed nor called refused.
func TestSidecarTeamPageDenial(t *testing.T) {
	memberId := connect.NewId().String()
	for name, test := range map[string]struct {
		network testTeamPageNetwork
		code    string
	}{
		"denied":               {testTeamPageNetwork{status: 200, reply: `{"deactivated_client_count":2,"revoked_auth_key_count":1,"deleted_api_key_count":3,"bundle_still_admits":true}`}, ""},
		"denied before":        {testTeamPageNetwork{status: 200, reply: `{"error":{"message":"No such member of the team."}}`}, ""},
		"refused in a 200":     {testTeamPageNetwork{status: 200, reply: `{"error":{"code":"role","message":"Only an owner removes an owner."}}`}, SidecarTeamErrorRole},
		"refused by a role":    {testTeamPageNetwork{status: 403, reply: `"Not allowed."`}, SidecarTeamErrorRole},
		"an old sign-in":       {testTeamPageNetwork{status: 403, reply: `{"code":"sign_in_again"}`}, SidecarTeamErrorSignInAgain},
		"no sign-in":           {testTeamPageNetwork{status: 401}, SidecarTeamErrorSignedOut},
		"another's statement":  {testTeamPageNetwork{status: 200, reply: `{"error":{"code":"statement_other","message":"Your device confirmed something else."}}`}, SidecarTeamErrorChanged},
		"a used statement":     {testTeamPageNetwork{status: 200, reply: `{"error":{"code":"statement_used","message":"Used already."}}`}, SidecarTeamErrorUnknown},
		"no answer":            {testTeamPageNetwork{err: errors.New("closed")}, SidecarTeamErrorUnknown},
		"never sent":           {testTeamPageNetwork{err: fmt.Errorf("%w: no such request", ErrSidecarPageNetworkUnsent)}, SidecarTeamErrorFailed},
		"a failure":            {testTeamPageNetwork{status: 500}, SidecarTeamErrorUnknown},
		"status 0":             {testTeamPageNetwork{status: 0}, SidecarTeamErrorUnknown},
		"an answer that isn't": {testTeamPageNetwork{status: 200, reply: `<html>`}, SidecarTeamErrorUnknown},
	} {
		denial, err := testTeamPageSource(&test.network).denyPerson(t.Context(), memberId, []byte("signed"))
		refusal := sidecarTeamPagePersonError(err)
		if test.code == "" {
			if refusal != nil || denial == nil {
				t.Errorf("%s: %+v, %v", name, denial, err)
			}
		} else if refusal == nil || refusal.code != test.code || denial != nil {
			t.Errorf("%s: %+v, %+v", name, denial, refusal)
		}
		if refusal != nil && refusal.message != "" {
			t.Errorf("%s: the page's words are said as the server's: %q", name, refusal.message)
		}
		if test.network.name != sidecarPageNetworkTeamRemove || !testTeamPageSigned(&test.network, "member_id", memberId) {
			t.Errorf("%s: asked %s %v", name, test.network.name, test.network.body)
		}
	}
	denial, _ := testTeamPageSource(&testTeamPageNetwork{status: 200, reply: `{"deactivated_client_count":2,"revoked_auth_key_count":1,"deleted_api_key_count":3,"bundle_still_admits":true}`}).denyPerson(t.Context(), memberId, []byte("signed"))
	if denial.DeactivatedClientCount != 2 || denial.RevokedAuthKeyCount+denial.DeletedApiKeyCount != 4 || !denial.BundleStillAdmits {
		t.Errorf("what the server ended: %+v", denial)
	}
	if _, err := testTeamPageSource(nil).denyPerson(t.Context(), memberId, []byte("signed")); sidecarTeamPagePersonError(err).code != SidecarTeamErrorUnavailable {
		t.Errorf("without a page: %v", err)
	}
}

// A removal that waits says why, whose removal comes first, and that the access can be ended now. Only the server's own
// reasons do.
func TestSidecarTeamPageRemovalWaits(t *testing.T) {
	unsigned := connect.NewId().String()
	for name, test := range map[string]struct {
		reply       string
		code        string
		canSuspend  bool
		unsignedIds int
	}{
		"an earlier one to sign": {`{"error":{"code":"admins_unsigned","message":"Wait.","can_suspend":true,"unsigned_member_ids":["` + unsigned + `"]}}`, SidecarTeamErrorAdminsUnsigned, true, 1},
		"too few admins":         {`{"error":{"code":"too_few_admins","can_suspend":true}}`, SidecarTeamErrorTooFewAdmins, true, 0},
		"the last Owner's":       {`{"error":{"code":"last_owner"}}`, SidecarTeamErrorLastOwner, false, 0},
		"another":                {`{"error":{"code":"else","can_suspend":true,"unsigned_member_ids":["` + unsigned + `"]}}`, SidecarTeamErrorFailed, false, 0},
		"far too many":           {`{"error":{"code":"admins_unsigned","unsigned_member_ids":["` + strings.Repeat(unsigned+`","`, 99) + unsigned + `"]}}`, SidecarTeamErrorAdminsUnsigned, false, sidecarTeamPageUnsignedCount},
	} {
		denial, err := testTeamPageSource(&testTeamPageNetwork{status: 200, reply: test.reply}).denyPerson(t.Context(), unsigned, []byte("signed"))
		refusal := sidecarTeamPagePersonError(err)
		if denial != nil || refusal == nil || refusal.code != test.code || refusal.canSuspend != test.canSuspend || len(refusal.unsignedMemberIds) != test.unsignedIds || refusal.message != "" {
			t.Errorf("%s: %+v, %+v", name, denial, refusal)
		}
	}
}

// Ending a person's access and giving it back are two requests, each about that person alone, and an answer that says the
// other counts for neither.
func TestSidecarTeamPageSuspension(t *testing.T) {
	memberId := connect.NewId().String()
	for name, test := range map[string]struct {
		suspends bool
		reply    string
		asked    string
		code     string
	}{
		"ended":           {true, `{"member_id":"` + memberId + `","suspended":true}`, "team_suspend", ""},
		"given back":      {false, `{"member_id":"` + memberId + `","suspended":false}`, "team_restore", ""},
		"not ended":       {true, `{"suspended":false}`, "team_suspend", SidecarTeamErrorUnknown},
		"not given back":  {false, `{"suspended":true}`, "team_restore", SidecarTeamErrorUnknown},
		"the last Owner":  {true, `{"error":{"code":"last_owner"}}`, "team_suspend", SidecarTeamErrorLastOwner},
		"nobody let them": {true, `{"error":{"code":"not_admitted"}}`, "team_suspend", SidecarTeamErrorFailed},
	} {
		network := &testTeamPageNetwork{status: 200, reply: test.reply}
		refusal := sidecarTeamPagePersonError(testTeamPageSource(network).setPersonSuspended(t.Context(), memberId, test.suspends, []byte("signed")))
		if (refusal == nil) != (test.code == "") || refusal != nil && refusal.code != test.code {
			t.Errorf("%s: %+v", name, refusal)
		}
		if network.name != test.asked || !testTeamPageSigned(network, "member_id", memberId) {
			t.Errorf("%s: asked %s %v", name, network.name, network.body)
		}
	}
}

// The end of another's device is a request about that device alone, and one that is gone already is no failure.
func TestSidecarTeamPageEndsAnothersClient(t *testing.T) {
	clientId := connect.NewId().String()
	for name, test := range map[string]struct {
		status int
		reply  string
		code   string
	}{
		"ended":                     {200, `{}`, ""},
		"gone before":               {200, `{"error":{"message":"Client does not exist."}}`, ""},
		"nobody signed":             {200, `{"error":{"code":"statement_needed","message":"Your sign-in alone can't do this."}}`, SidecarTeamErrorFailed},
		"a browser nobody let in":   {200, `{"error":{"code":"statement_device","message":"Not let in."}}`, SidecarTeamNotHere},
		"whose role doesn't let it": {403, `"Not allowed."`, SidecarTeamErrorRole},
		"a failure":                 {500, ``, SidecarTeamErrorUnknown},
	} {
		network := &testTeamPageNetwork{status: test.status, reply: test.reply}
		refusal := sidecarTeamPagePersonError(testTeamPageSource(network).endClient(t.Context(), clientId, []byte("signed")))
		if (refusal == nil) != (test.code == "") || refusal != nil && refusal.code != test.code {
			t.Errorf("%s: %+v", name, refusal)
		}
		if network.name != "team_client_remove" || !testTeamPageSigned(network, "client_id", clientId) {
			t.Errorf("%s: asked %s %v", name, network.name, network.body)
		}
	}
	_, one, err := sidecarTeamPageClientOf(clientId, "the hall's printer")
	if err != nil {
		t.Fatal(err)
	}
	if _, renamed, _ := sidecarTeamPageClientOf(clientId, "the owner's phone"); renamed == one {
		t.Error("the yes to one name counts for another")
	}
	if _, _, err := sidecarTeamPageClientOf("no id", ""); err == nil {
		t.Error("what is no device was asked about")
	}
}

// What a removal takes along is said by the apps' own ids, and only what holds it asks for a yes of its own.
func TestSidecarTeamPageRemovalSaysWhatItLoses(t *testing.T) {
	repoId := sidecar.NewId()
	plan := &sidecar.MemberRevokePlan{Inboxes: []*sidecar.InboxKeys{{RepoId: repoId, Keys: sidecar.InboxKeysOthers, Moved: true, Name: "a\nproject"}}}
	losses := sidecarTeamInboxLossesOf(sidecar.InboxKeysAnswersOf(plan.Inboxes))
	if losses.holds() || len(losses) != 1 || losses[0].KindId != SidecarInboxKindMoved || losses[0].Name != "a project" || losses[0].RepoId != connect.Id(repoId).String() {
		t.Errorf("what others go on holding: %+v", losses)
	}
	plan.Inboxes[0].Keys = sidecar.InboxKeysNobody
	if losses := sidecarTeamInboxLossesOf(sidecar.InboxKeysAnswersOf(plan.Inboxes)); !losses.holds() || losses[0].KeysId != SidecarInboxKeysNobody {
		t.Errorf("what nobody holds: %+v", losses)
	}
}

// The page is told that an access can be ended now where a removal did nothing: by the server's word, or where this browser
// had nothing to ask about it. After a question it is the server's alone.
func TestSidecarTeamMembershipOffersToSuspend(t *testing.T) {
	failed := &sidecarTeamError{code: SidecarTeamErrorFailed}
	waits := &sidecarTeamError{code: SidecarTeamErrorTooFewAdmins, canSuspend: true}
	for name, test := range map[string]struct {
		act  *sidecarTeamPageAct
		want bool
	}{
		"it waits":               {&sidecarTeamPageAct{kind: SidecarTeamSheetRemove, asked: true, err: waits}, true},
		"there was no plan":      {&sidecarTeamPageAct{kind: SidecarTeamSheetRemove, err: failed}, true},
		"it was asked":           {&sidecarTeamPageAct{kind: SidecarTeamSheetRemove, asked: true, err: failed}, false},
		"whom they may not":      {&sidecarTeamPageAct{kind: SidecarTeamSheetRemove, err: &sidecarTeamError{code: SidecarTeamErrorRole}}, false},
		"it was done":            {&sidecarTeamPageAct{kind: SidecarTeamSheetRemove, asked: true}, false},
		"of ending the access":   {&sidecarTeamPageAct{kind: SidecarTeamSheetSuspend, err: failed}, false},
		"of giving it back":      {&sidecarTeamPageAct{kind: SidecarTeamSheetRestore, err: failed}, false},
		"of an invite's refusal": {&sidecarTeamPageAct{kind: SidecarTeamSheetInvite, err: failed}, false},
	} {
		if got := test.act.offersSuspension(); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The server is asked for exactly the person, role and days that were agreed to, and no answer makes the invite last longer.
func TestSidecarTeamPageInviteRequest(t *testing.T) {
	ask := &sidecar.MemberInviteAsk{Email: "kim@team.example", Role: bridge.MemberRole_MEMBER_ROLE_AUDITOR, ExpireDays: 7}
	soon := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	for name, test := range map[string]struct {
		expire time.Time
		until  time.Time
	}{
		"sooner": {soon, soon}, "later": {time.Now().Add(90 * 24 * time.Hour), time.Now().Add(7 * 24 * time.Hour)},
	} {
		reply, err := json.Marshal(map[string]any{"invite_bearer": "ur-invite-one", "expire_time": test.expire})
		if err != nil {
			t.Fatal(err)
		}
		network := &testTeamPageNetwork{status: 200, reply: string(reply)}
		bearer, expireAt, err := testTeamPageSource(network).requestInvite(t.Context(), ask)
		if err != nil || bearer != "ur-invite-one" {
			t.Fatalf("%s: %q, %v", name, bearer, err)
		}
		if off := expireAt.Sub(test.until).Abs(); off > time.Minute {
			t.Errorf("%s: it ends at %s, %s off", name, expireAt, off)
		}
		if network.name != sidecarPageNetworkTeamInvite || len(network.body) != 3 || network.body["email"] != ask.Email ||
			network.body["role"] != SidecarTeamRoleAuditor || network.body["expire_days"] != float64(7) {
			t.Errorf("%s: asked %s %v", name, network.name, network.body)
		}
	}
	for name, test := range map[string]struct {
		status      int
		reply, code string
	}{
		// this route's own refusals have words and no code, and the words don't cross the page
		"another network":   {http.StatusOK, `{"error":{"message":"You are signed in to another network than the one this invite is for."}}`, SidecarTeamErrorFailed},
		"their role":        {http.StatusForbidden, "You may invite people as a Member only.", SidecarTeamErrorRole},
		"no Team":           {http.StatusPaymentRequired, `{"limit_key":"team","upgrade":true}`, SidecarTeamErrorUpgrade},
		"too many requests": {http.StatusTooManyRequests, `{"retry_after_ms":1500}`, SidecarTeamErrorLimited},
	} {
		network := &testTeamPageNetwork{status: test.status, reply: test.reply}
		bearer, _, err := testTeamPageSource(network).requestInvite(t.Context(), ask)
		if refusal := sidecarTeamPagePersonError(err); refusal == nil || refusal.code != test.code || refusal.message != "" || bearer != "" {
			t.Errorf("%s: %q, %+v", name, bearer, refusal)
		}
	}
}

// What the core refuses is said by the page's own ids.
func TestSidecarTeamPagePersonErrors(t *testing.T) {
	for err, code := range map[error]string{
		sidecar.ErrMemberRemovalOwed:        SidecarTeamErrorSignatureOwed,
		sidecar.ErrMemberAnswerUnknown:      SidecarTeamErrorUnknown,
		sidecar.ErrMemberPlanChanged:        SidecarTeamErrorChanged,
		sidecar.ErrMemberPlanNoMember:       SidecarTeamErrorChanged,
		sidecar.ErrMemberInviteMalformed:    sidecarTeamViewRequest,
		sidecar.ErrSidecarRoleLastOwner:     SidecarTeamErrorLastOwner,
		sidecar.ErrSidecarApprovalAuthority: SidecarTeamErrorRole,
		sidecar.ErrSidecarRoleOwner:         SidecarTeamErrorRole,
		sidecar.ErrSidecarActPresence:       SidecarTeamErrorPresence,
		errSidecarViewLeft:                  SidecarTeamErrorSignedOut,
	} {
		if refusal := sidecarTeamPagePersonError(err); refusal == nil || refusal.code != code {
			t.Errorf("%v is said as %+v", err, refusal)
		}
	}
	if refusal := sidecarTeamPagePersonError(nil); refusal != nil {
		t.Errorf("no error is said as %+v", refusal)
	}
}

// What came of an act, and an invite's link, are one core's: another person's Worker hears of neither.
func TestSidecarTeamPageActsAreOneCores(t *testing.T) {
	acts := &sidecarTeamPageActs{listeners: connect.NewCallbackList[func()]()}
	told := 0
	sub := acts.listen(func() { told += 1 })
	first, second := &sidecar.Sidecar{}, &sidecar.Sidecar{}
	ask := &sidecar.MemberInviteAsk{Email: "kim@team.example"}
	acts.say(first, &sidecarTeamPageAct{kind: SidecarTeamSheetInvite, step: SidecarTeamStepDone})
	acts.holdLink(first, "secret", ask)
	if link, of := acts.heldLink(first); link != "secret" || of != ask || acts.said(first) == nil || told != 2 {
		t.Fatalf("the first one's: %q, told %d", link, told)
	}
	if link, of := acts.heldLink(second); link != "" || of != nil || acts.said(second) != nil {
		t.Fatalf("another's link: %q", link)
	}
	acts.say(second, nil)
	if link, _ := acts.heldLink(first); link != "" || acts.said(first) != nil {
		t.Fatal("the first one's link outlived its Worker")
	}
	sub.Close()
	acts.say(second, nil)
	if told != 3 {
		t.Errorf("told %d times", told)
	}
}

// A browser that nobody has set up asks nothing and sends nothing, and the sheet decides on nothing that it didn't show.
// ur.io's page opens no such sheet.
func TestSidecarTeamSheetOfNobody(t *testing.T) {
	network := &testTeamPageNetwork{status: 200, reply: `{}`}
	if sheet := NewSidecarOfPage(t.Context(), nil).OpenTeamSheetViewController(nil, SidecarTeamSheetLink, "", "", "", 0, "", ""); sheet != nil {
		t.Error("ur.io's page opens the key origin's sheet")
	}
	owner := NewSidecarOfPageFrame(t.Context(), nil)
	owner.SetPageNetwork(network)
	for _, kindId := range []string{SidecarTeamSheetRemove, SidecarTeamSheetSuspend, SidecarTeamSheetRestore, SidecarTeamSheetClient, SidecarTeamSheetInvite, SidecarTeamSheetLink} {
		sheet := owner.OpenTeamSheetViewController(nil, kindId, connect.NewId().String(), "kim@team.example", SidecarTeamRoleMember, 7, connect.NewId().String(), "the hall's printer")
		for _, digest := range []string{"", "00"} {
			if err := sheet.Confirm(digest); err == nil {
				t.Errorf("%s: confirmed %q", kindId, digest)
			}
		}
		if err := sheet.HandedOver(); err == nil {
			t.Errorf("%s: a link of nobody's was handed over", kindId)
		}
		if shown := sheet.GetSnapshot(); shown.Digest != "" || shown.Link != "" {
			t.Errorf("%s shows %+v", kindId, shown)
		}
		sheet.Close()
	}
	membership := owner.OpenTeamMembershipViewController(nil)
	defer membership.Close()
	membership.Dismiss()
	membership.EndUnfinished()
	if shown := membership.GetSnapshot(); shown.KindId != "" || shown.LinkReady || shown.UnfinishedEmail != "" {
		t.Errorf("the page is told %+v", shown)
	}
	if network.name != "" {
		t.Errorf("the page was asked for %s", network.name)
	}
}

type testTeamPagePresence struct{ asked []string }

func (self *testTeamPagePresence) Held() bool { return true }

func (self *testTeamPagePresence) Unlock(ctx context.Context) error { return nil }

func (self *testTeamPagePresence) Press(ctx context.Context, save string, facts []*sidecar.ApprovalLine) error {
	self.asked = append(self.asked, save)
	return nil
}

func (self *testTeamPagePresence) Check(ctx context.Context, save string, accepts string) sidecar.SidecarPresenceCheck {
	self.asked = append(self.asked, save)
	return func(message []byte) (*bridge.WebAuthnEvidence, error) { return &bridge.WebAuthnEvidence{}, nil }
}

// An act of the sheet's asks for the passkey beside the sheet, and every other one of the page's in the page.
func TestSidecarTeamSheetAsksItsOwnPresence(t *testing.T) {
	page, sheet := &testTeamPagePresence{}, &testTeamPagePresence{}
	owner := NewSidecarOfPage(t.Context(), nil)
	owner.SetPagePresence(page)
	step := &sidecar.HarnessSaveStep{Save: sidecar.HarnessSaveTeamInvite}
	if _, err := owner.pageSavePresence(withSidecarFramePresence(t.Context(), sheet), step)(nil); err != nil {
		t.Fatal(err)
	}
	if len(page.asked) != 0 || len(sheet.asked) != 1 || sheet.asked[0] != string(sidecar.HarnessSaveTeamInvite) {
		t.Fatalf("the page was asked %v, the sheet %v", page.asked, sheet.asked)
	}
	if _, err := owner.pageSavePresence(t.Context(), step)(nil); err != nil || len(page.asked) != 1 || len(sheet.asked) != 1 {
		t.Fatalf("the page was asked %v, the sheet %v, %v", page.asked, sheet.asked, err)
	}
	// a sheet that has no key asks nobody, and not the page in its place
	if _, err := owner.pageSavePresence(withSidecarFramePresence(t.Context(), nil), step)(nil); err == nil || len(page.asked) != 1 {
		t.Fatalf("a sheet without a key: %v, the page was asked %v", err, page.asked)
	}
}
