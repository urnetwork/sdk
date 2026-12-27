//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The core's part: it signs out the browsers of now, and refuses a yes whose person was shown others.
type testSignsOutBackend struct {
	testApprovalsBackend
	now *sidecar.SidecarSignsOut
	// what each decision named, and "none" for one that said nothing
	named []string
}

func (self *testSignsOutBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	ids, told := sidecar.SignsOutShown(ctx)
	if !told {
		self.named = append(self.named, "none")
	} else if self.named = append(self.named, fmt.Sprint(ids)); !slices.Equal(ids, self.now.Ids()) {
		return "", sidecar.ErrSidecarSignsOutChanged
	}
	return self.testApprovalsBackend.decide(ctx, item, decision, selected, signer)
}

func testSignsOutAdmission(signsOut *sidecar.SidecarSignsOut) *SidecarApprovalItem {
	return &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindAdmission, SidecarId: NewId(), MemberId: NewId(), SafetyNumber: testSafetyNumber, Browser: true,
		Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny}), source: sidecarApprovalSourceAuthority, signsOut: signsOut}
}

// The page says which browsers it signs out as one sentence, with a line for each of several, a device by the name that
// this person gave it.
func TestAnAdmissionSaysWhichBrowsersItSignsOut(t *testing.T) {
	day := time.Date(2026, time.September, 12, 12, 0, 0, 0, time.Local).UnixMilli()
	firefox, other := sidecar.NewId(), sidecar.NewId()
	names := map[sidecar.Id]string{firefox: "Firefox on Linux"}
	one := &sidecar.SidecarSignsOut{Days: 90, Mine: true, Browsers: []sidecar.SidecarSignedOutBrowser{{SidecarId: firefox, Name: names[firefox], LastUseMs: day}}}
	two := &sidecar.SidecarSignsOut{Days: 90, Mine: true, Browsers: append(slices.Clone(one.Browsers), sidecar.SidecarSignedOutBrowser{SidecarId: other, LastUseMs: day})}

	detail := sidecarApprovalCardOf(testSignsOutAdmission(one), names).detail
	notes := testApprovalNoteLines(detail.Meanings)
	if want := SidecarApprovalNoteSignsOutBrowser + "|0||device device=\u2068Firefox on Linux\u2069|day day=12 September 2026|This also signs out Firefox on Linux, last used on 12 September 2026."; notes[len(notes)-1] != want {
		t.Errorf("one: %q", notes)
	}
	if len(detail.Fields.getAll()) != 0 {
		t.Errorf("one has %d lines", len(detail.Fields.getAll()))
	}

	detail = sidecarApprovalCardOf(testSignsOutAdmission(two), names).detail
	notes, fields := testApprovalNoteLines(detail.Meanings), detail.Fields.getAll()
	if !strings.HasPrefix(notes[len(notes)-1], SidecarApprovalNoteSignsOutBrowsers+"|") || !strings.HasSuffix(notes[len(notes)-1], "|This also signs out 2 browsers you haven't used for 90 days.") {
		t.Errorf("two: %q", notes)
	}
	if len(fields) != 2 || fields[0].LabelId != SidecarApprovalFieldSignsOut || fields[0].Text != "Firefox on Linux, last used on 12 September 2026" ||
		fields[1].Values.Get(0).Text != "\u2068"+other.String()[:8]+"\u2069" || fields[1].Values.Get(1).Number != day {
		t.Errorf("the lines: %s", sidecarTestJson(t, fields))
	}
	if notes := testApprovalNoteLines(sidecarApprovalCardOf(testSignsOutAdmission(nil), names).detail.Meanings); len(notes) != 2 {
		t.Errorf("nobody: %q", notes)
	}
}

// A yes names the browsers that were shown. The core's word that they are others is APPROVAL_CHANGED, by which the page reads
// again, and the item still waits; a yes by an id alone names none.
func TestAYesNamesTheBrowsersThatWereShown(t *testing.T) {
	shown := &sidecar.SidecarSignsOut{Days: 90, Browsers: []sidecar.SidecarSignedOutBrowser{{SidecarId: sidecar.NewId()}}}
	backend := &testSignsOutBackend{now: &sidecar.SidecarSignsOut{Browsers: []sidecar.SidecarSignedOutBrowser{{SidecarId: sidecar.NewId()}}}}
	approvals := newSidecarApprovals(t.Context(), backend, defaultSidecarApprovalsSettings(), nil)
	defer approvals.close()
	item := testSignsOutAdmission(shown)
	backend.set(item)
	result := approvals.decideShown(t.Context(), item, SidecarDecisionApprove, nil)
	if result.Ok || result.Code != SidecarCodeApprovalChanged || sidecarApprovalAnswerOf(result).outcomeId != SidecarApprovalsOutcomeChanged || len(backend.decided) != 0 {
		t.Fatalf("others than were shown: %+v, decided %v", result, backend.decided)
	}
	if code := sidecarApprovalsCodeOf(&sidecarControlError{Message: sidecar.ErrSidecarSignsOutChanged.Error()}); code != SidecarCodeApprovalChanged {
		t.Errorf("a daemon's word of it: %s", code)
	}
	// read again, with its list as it is now
	again := *item
	again.signsOut = backend.now
	backend.set(&again)
	if result := approvals.decideShown(t.Context(), &again, SidecarDecisionApprove, nil); !result.Ok {
		t.Fatalf("as shown: %+v", result)
	}
	team, nobody, alone := testSignsOutAdmission(backend.now), testSignsOutAdmission(nil), testSignsOutAdmission(backend.now)
	backend.set(team, nobody, alone)
	if result := awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.approveSigningOut(team.ApprovalId, backend.now, callback)
	}); !result.Ok {
		t.Errorf("the Team page: %+v", result)
	}
	backend.now = nil
	if result := approvals.decideShown(t.Context(), nobody, SidecarDecisionApprove, nil); !result.Ok {
		t.Errorf("nobody: %+v", result)
	}
	if result := awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.Decide(alone.ApprovalId, SidecarDecisionApprove, callback)
	}); !result.Ok {
		t.Errorf("an id alone: %+v", result)
	}
	now := fmt.Sprint(again.signsOut.Ids())
	if want := []string{fmt.Sprint(shown.Ids()), now, now, "[]", "none"}; !slices.Equal(backend.named, want) {
		t.Errorf("the decisions named %v, not %v", backend.named, want)
	}
}

// Over the daemon the item brings its browsers and the decision takes them along, an empty list for nobody.
func TestADaemonIsToldWhichBrowsersWereShown(t *testing.T) {
	browser := sidecar.NewId()
	reply := &sidecarControlApprovalsReply{}
	if err := json.Unmarshal([]byte(`{"items":[{"approval_id":"`+sidecar.NewId().String()+`","kind":"admission","decisions":["approve"],"signs_out":{"browsers":[{"sidecar_id":"`+
		browser.String()+`","name":"Firefox on Linux","last_use_ms":7}],"days":90,"mine":true}}]}`), reply); err != nil {
		t.Fatal(err)
	}
	if signsOut := reply.Items[0].SignsOut; !slices.Equal(signsOut.Ids(), []sidecar.Id{browser}) || signsOut.Browsers[0].LastUseMs != 7 || !signsOut.Mine {
		t.Errorf("the item brings %+v", signsOut)
	}
	for _, each := range []struct {
		ctx  context.Context
		want string
	}{
		{sidecar.WithSignsOutShown(t.Context(), []sidecar.Id{browser}), `{"approval_id":null,"signs_out":["` + browser.String() + `"]}`},
		{sidecar.WithSignsOutShown(t.Context(), nil), `{"approval_id":null,"signs_out":[]}`},
		{t.Context(), `{"approval_id":null}`},
	} {
		params, err := json.Marshal(&sidecarControlDecideParams{SignsOut: sidecarControlSignsOut(each.ctx)})
		if err != nil || string(params) != each.want {
			t.Errorf("the decision takes %s: %v", params, err)
		}
	}
}
