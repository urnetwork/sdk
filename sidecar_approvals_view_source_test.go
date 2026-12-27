//go:build !ios_extension && !js

package sdk

// Pending approvals over a Sidecar: what an item shows, and that a decision is
// made on the very item that was shown.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func testApprovalsCoreSource(t *testing.T, items ...*SidecarApprovalItem) (*sidecarApprovalsCoreSource, *testApprovalsBackend) {
	t.Helper()
	local := newTestSidecarWorld(t).open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	backend.set(items...)
	return &sidecarApprovalsCoreSource{owner: local}, backend
}

func testApprovalRequest(text string) *SidecarApprovalItem {
	return &SidecarApprovalItem{
		ApprovalId: NewId(), Kind: SidecarApprovalKindRequest, SidecarId: NewId(), Action: "mail_send", Uses: 1, RaisedMillis: 7, Text: text,
		Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny}),
		source:    sidecarApprovalSourceRequest,
	}
}

// An item whose words changed under its id is not decided, and the one that was
// shown is, once.
func TestSidecarApprovalsSourceDecidesWhatWasShown(t *testing.T) {
	item := testApprovalRequest("send one")
	source, backend := testApprovalsCoreSource(t, item)
	cards, err := source.pending(context.Background())
	if err != nil || len(cards) != 1 {
		t.Fatalf("read %v, %v", cards, err)
	}
	changed := *item
	changed.Text = "send another"
	backend.set(&changed)
	answer, err := source.decide(context.Background(), cards[0], SidecarDecisionApprove, nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeChanged)
	connect.AssertEqual(t, len(backend.decided), 0)

	// from another source under the same id
	moved := *item
	moved.source = sidecarApprovalSourceAuthority
	backend.set(&moved)
	answer, _ = source.decide(context.Background(), cards[0], SidecarDecisionApprove, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeChanged)
	connect.AssertEqual(t, len(backend.decided), 0)

	backend.set(item)
	answer, _ = source.decide(context.Background(), cards[0], SidecarDecisionApprove, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeDone)
	connect.AssertEqual(t, backend.decided, []string{item.ApprovalId.String() + " " + SidecarDecisionApprove})

	// the core may list it a while longer; it was decided here
	backend.set(item)
	cards, err = source.pending(context.Background())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(cards), 0)
}

// While the agents' requests can't be read, an empty list isn't "nothing waits": the pages get what the read met, whether
// they read by themselves or were told. What else waits is shown all the same, on the page that shows it.
func TestSidecarApprovalsSourceSaysThatRequestsWereNotRead(t *testing.T) {
	source, backend := testApprovalsCoreSource(t)
	agents := &sidecarAgentApprovalsCoreSource{sidecarApprovalsCoreSource: source}
	unread := errors.New("synthetic: the author has no vault")
	expect := func(name string, count int, want error, requestsWant error) {
		t.Helper()
		cards, err := source.pending(context.Background())
		if len(cards) != count || !errors.Is(err, want) || want == nil && err != nil {
			t.Fatalf("%s: %d cards, %v", name, len(cards), err)
		}
		if requests, err := agents.pending(context.Background()); len(requests) != 0 || !errors.Is(err, requestsWant) || requestsWant == nil && err != nil {
			t.Fatalf("%s: the agents' page has %d, %v", name, len(requests), err)
		}
	}
	expect("nothing waits", 0, nil, nil)
	backend.stateLock.Lock()
	backend.requestsErr = unread
	backend.stateLock.Unlock()
	expect("unread", 0, unread, unread)

	admission := testApprovalRequest("")
	admission.Kind, admission.source = SidecarApprovalKindAdmission, sidecarApprovalSourceAuthority
	backend.set(admission)
	expect("a device waits", 1, nil, unread)

	backend.set()
	list := source.owner.GetApprovals().GetPending()
	hears := &sidecarApprovalsHears{source: source, changed: func() {}}
	hears.ApprovalsChanged(list)
	backend.stateLock.Lock()
	backend.requestsErr = nil
	backend.stateLock.Unlock()
	if cards, err := source.pending(context.Background()); len(cards) != 0 || !errors.Is(err, unread) {
		t.Fatalf("told of a list without the requests: %d cards, %v", len(cards), err)
	}
	expect("read again", 0, nil, nil)
}

// What the request says of a device is shown as it is said, and is no part of
// what was shown for a decision: a name that came later refuses none.
func TestSidecarApprovalsSourceShowsWhatADeviceSays(t *testing.T) {
	item := testApprovalRequest("")
	item.Kind = SidecarApprovalKindAdmission
	item.SafetyNumber = strings.Repeat("0123456789", 6)
	item.source = sidecarApprovalSourceAuthority
	source, backend := testApprovalsCoreSource(t, item)
	cards, err := source.pending(context.Background())
	if err != nil || len(cards) != 1 {
		t.Fatalf("read %v, %v", cards, err)
	}
	detail := cards[0].detail
	connect.AssertEqual(t, detail.ClaimedDeviceName+detail.ClaimedMemberEmail, "")
	connect.AssertEqual(t, detail.ClaimedMemberMine, false)

	named := *item
	named.ClaimedDeviceName, named.ClaimedMemberEmail = "Studio\u202e Mac", "colleague@example.invalid"
	mine := *testApprovalRequest("")
	mine.Kind, mine.ClaimedMemberMine = SidecarApprovalKindAdmissionAlarm, true
	backend.set(&named, &mine)
	said, err := source.pending(context.Background())
	if err != nil || len(said) != 2 {
		t.Fatalf("read %v, %v", said, err)
	}
	connect.AssertEqual(t, said[0].detail.ClaimedDeviceName, "Studio Mac")
	connect.AssertEqual(t, said[0].detail.ClaimedMemberEmail, "colleague@example.invalid")
	connect.AssertEqual(t, said[0].detail.DeviceName, "")
	connect.AssertEqual(t, said[0].row.DeviceName, "")
	connect.AssertEqual(t, said[1].detail.ClaimedMemberMine, true)

	answer, err := source.decide(context.Background(), cards[0], SidecarDecisionApprove, nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeDone)
}

// Approving an invited person's first device lets the person in too: by the invite this device keeps, and never by what the
// request says. All of that is part of what is approved.
func TestSidecarApprovalsSourceSaysWhomAnAdmissionLetsIn(t *testing.T) {
	item := testApprovalRequest("")
	item.Kind = SidecarApprovalKindAdmission
	item.SafetyNumber = strings.Repeat("0123456789", 6)
	item.source = sidecarApprovalSourceAuthority
	// what the request says of whose device it is makes nobody an invited person
	item.ClaimedMemberEmail = "priya@team-test.example"
	source, backend := testApprovalsCoreSource(t, item)
	read := func() *sidecarApprovalCard {
		t.Helper()
		cards, err := source.pending(context.Background())
		if err != nil || len(cards) != 1 {
			t.Fatalf("read %v, %v", cards, err)
		}
		return cards[0]
	}
	if detail := read().detail; detail.Invited || detail.InvitedEmail != "" || detail.GivesRoleId != "" || detail.InTeam {
		t.Fatalf("a claimed address is shown as an invited one: %+v", detail)
	}

	with := func(email string, role string, stands bool) *SidecarApprovalItem {
		invited := *item
		invited.Invite = &SidecarApprovalInvite{Email: email, Role: SidecarTeamRoleAdmin, AdmitRole: role, MemberStands: stands}
		return &invited
	}
	invited := with("priya\u202e@team-test.example", SidecarTeamRoleMember, false)
	backend.set(invited)
	shown := read()
	if detail := shown.detail; !detail.Invited || detail.InvitedEmail != "priya@team-test.example" || detail.GivesRoleId != SidecarTeamRoleMember || detail.InTeam {
		t.Fatalf("the invited person: %+v", detail)
	}

	// another person, another role, or one who is in the Team by now: nothing of what was shown is approved
	for _, changed := range []*SidecarApprovalItem{
		item, with("other@team-test.example", SidecarTeamRoleMember, false), with("priya@team-test.example", SidecarTeamRoleItAdmin, false),
		with("priya\u202e@team-test.example", SidecarTeamRoleMember, true),
	} {
		backend.set(changed)
		answer, err := source.decide(context.Background(), shown, SidecarDecisionApprove, nil)
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeChanged)
		connect.AssertEqual(t, len(backend.decided), 0)
		state := &sidecarApprovalsViewState{}
		state.show(shown)
		state.setCards(map[string]*sidecarApprovalCard{shown.row.Key: read()})
		connect.AssertEqual(t, state.closedId, SidecarApprovalsClosedChanged)
	}
	backend.set(invited)
	answer, err := source.decide(context.Background(), shown, SidecarDecisionApprove, nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeDone)
}

func TestSidecarApprovalsSourceSelectsEvents(t *testing.T) {
	item := testApprovalRequest("")
	item.Action = "calendar_write"
	item.Calendar = sidecarCalendarCardsOf(testSidecarCalendarCards(3))
	source, backend := testApprovalsCoreSource(t, item)
	cards, err := source.pending(context.Background())
	if err != nil || len(cards) != 1 {
		t.Fatalf("read %v, %v", cards, err)
	}
	connect.AssertEqual(t, cards[0].eventIndexes, []int64{0, 1, 2})
	fields := map[string]*SidecarApprovalField{}
	for _, field := range cards[0].detail.Events.Get(0).Fields.getAll() {
		fields[field.LabelId] = field
	}
	connect.AssertEqual(t, *fields[SidecarApprovalFieldTitle], SidecarApprovalField{LabelId: SidecarApprovalFieldTitle, Text: "Event", Before: "Before", Changes: true, Values: NewSidecarApprovalNoteValueList()})
	connect.AssertEqual(t, fields[SidecarApprovalFieldSubject].Text, "Dinner")
	connect.AssertEqual(t, fields[SidecarApprovalFieldLocation] == nil, true)

	answer, err := source.decide(context.Background(), cards[0], SidecarDecisionApprove, []int64{0, 2})
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeDone)
	connect.AssertEqual(t, backend.selections, [][]uint32{{0, 2}})
}

// Two items of one id are not a choice between them, one with no id takes no
// decision, and a device with no number to compare is not let in.
func TestSidecarApprovalsSourceOffersNoUnsafeDecision(t *testing.T) {
	first := testApprovalRequest("one")
	second := *first
	second.Text = "two"
	// a request that can't be read has no text
	refused := testApprovalRequest("")
	refused.ApprovalId = nil
	refused.Refused = "too\u202e old"
	admission := testApprovalRequest("")
	admission.Kind = SidecarApprovalKindAdmission
	admission.SafetyNumber = "12345"
	cards := sidecarApprovalCardsOf([]*SidecarApprovalItem{first, &second, refused, admission}, nil)
	keys := map[string]bool{}
	for _, card := range cards {
		keys[card.row.Key] = true
	}
	connect.AssertEqual(t, len(keys), 4)
	for _, card := range cards[:3] {
		connect.AssertEqual(t, card.row.CanDecide, false)
		connect.AssertEqual(t, card.detail.CanApprove || card.detail.CanDeny || card.detail.CanRevoke, false)
	}
	connect.AssertEqual(t, cards[2].detail.RefusedText, "too old")
	// one this device could not read says so by id, and there is nothing else to draw
	connect.AssertEqual(t, cards[2].detail.Reasons.Get(0).Id, SidecarApprovalNoteRequestUnread)
	connect.AssertEqual(t, cards[2].detail.Reasons.Get(0).Text, "too old")
	connect.AssertEqual(t, cards[2].detail.Worded, true)
	connect.AssertEqual(t, cards[3].detail.CanApprove, false)
	connect.AssertEqual(t, cards[3].detail.CanDeny, true)
}

func TestSidecarApprovalAnswers(t *testing.T) {
	for _, test := range []struct {
		result    *SidecarResult
		outcomeId string
	}{
		{&SidecarResult{Ok: true}, SidecarApprovalsOutcomeDone},
		{&SidecarResult{Ok: true, Value: sidecarAuthorityPendingPrefix + "1"}, SidecarApprovalsOutcomeCosign},
		{sidecarApprovalsResultOf("", errSidecarApprovalUnknown), SidecarApprovalsOutcomeChanged},
		{sidecarApprovalsResultOf("", errSidecarApprovalDecided), SidecarApprovalsOutcomeChanged},
		{sidecarApprovalsResultOf("", errSidecarPresenceRefused), SidecarApprovalsOutcomePresence},
		{sidecarApprovalsResultOf("", errSidecarApprovalDecision), SidecarApprovalsOutcomeNotHere},
		{sidecarApprovalsResultOf("", sidecar.ErrSidecarActRefused), SidecarApprovalsOutcomeRefused},
		{sidecarApprovalsResultOf("", &sidecar.DeviceRevokeError{Code: sidecar.DeviceRevokeCodeLosesFiles, Position: 18}), SidecarApprovalsOutcomeLosesFiles},
		{sidecarApprovalsResultOf("", &sidecarDeviceRefusalError{code: SidecarCodeRevokeLosesFiles}), SidecarApprovalsOutcomeLosesFiles},
	} {
		connect.AssertEqual(t, sidecarApprovalAnswerOf(test.result).outcomeId, test.outcomeId)
	}
}

// What this device can no longer show, open or check since it showed the request decides nothing: the list is read again,
// where the reason stands by its id. The same by ur's text, which is all a daemon's refusal carries. Only a refusal
// without such a reason has the core's own line, for support.
func TestSidecarApprovalAnswerReadsAgain(t *testing.T) {
	for _, err := range []error{sidecar.ErrApprovalNotShown, sidecar.ErrApprovalUnshown, sidecar.ErrApprovalDetailSealed,
		sidecar.ErrApprovalListenName, sidecar.ErrApprovalCalendarLinkChanged} {
		remote := &sidecarControlError{Code: int(sidecar.DaemonRpcFailed), Message: "approvals: " + err.Error()}
		for _, refused := range []error{fmt.Errorf("%w: more", err), remote} {
			answer := sidecarApprovalAnswerOf(sidecarApprovalsResultOf("", refused))
			if answer.outcomeId != SidecarApprovalsOutcomeChanged || answer.support != "" {
				t.Errorf("%v: %+v", refused, answer)
			}
		}
	}
	answer := sidecarApprovalAnswerOf(sidecarApprovalsResultIn(t.Context(), "", fmt.Errorf("%w: why", sidecar.ErrSidecarActRefused)))
	if answer.outcomeId != SidecarApprovalsOutcomeRefused || !strings.Contains(answer.support, "why") {
		t.Errorf("a refusal of the network: %+v", answer)
	}
}

// A decision that the vault or the storage can't take now says what it waits for, by what the call's Sidecar tells too.
// The page's own refusals stay what they are, and a lost answer names nothing: the decision may stand.
func TestSidecarApprovalAnswerNamesWhatTheVaultWaitsFor(t *testing.T) {
	refusal := func(reason string) error {
		return newSidecarControlError(&sidecar.DaemonRpcError{
			Code: sidecar.DaemonRpcFailed, Message: "refused", Data: &sidecar.DaemonRpcErrorData{Reason: reason},
		})
	}
	telling := context.WithValue(t.Context(), sidecarViewFailureKey{}, func(err error) error {
		return errors.Join(err, &sidecar.StorageSwitchingError{})
	})
	for _, check := range []struct {
		ctx       context.Context
		err       error
		outcomeId string
		reasonId  string
	}{
		{t.Context(), fmt.Errorf("decide: %w", &sidecar.StorageSwitchingError{}), SidecarApprovalsOutcomeRefused, SidecarStorageSwitching},
		{t.Context(), refusal(sidecar.StorageSwitchingWaits), SidecarApprovalsOutcomeRefused, SidecarStorageSwitchingWaits},
		{telling, sidecar.ErrSidecarActNoAuthority, SidecarApprovalsOutcomeRefused, SidecarStorageSwitching},
		{telling, errSidecarApprovalDecided, SidecarApprovalsOutcomeChanged, ""},
		{telling, errSidecarPresenceRefused, SidecarApprovalsOutcomePresence, ""},
		{telling, sidecar.ErrSidecarApprovalAuthority, SidecarApprovalsOutcomeNotHere, ""},
		{t.Context(), context.DeadlineExceeded, SidecarApprovalsOutcomeUnknown, ""},
		{t.Context(), errSidecarRemoteClosed, SidecarApprovalsOutcomeUnknown, ""},
	} {
		answer := sidecarApprovalAnswerOf(sidecarApprovalsResultIn(check.ctx, "", check.err))
		if answer.outcomeId != check.outcomeId || answer.reasonId != check.reasonId {
			t.Errorf("%v: %+v", check.err, answer)
		}
	}
}
