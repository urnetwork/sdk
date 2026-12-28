//go:build !ios_extension && !js && !ios && !android

package sdk

// Approving what this computer's own agent asks with the computer's unlock
// (sidecar_approvals_unlock.go), over ur daemon's control channel: what the page
// says before the press, that the press alone asks, and what each answer reads as.

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const (
	testUnlockReview = "a-synthetic-review"
	testUnlockCode   = "4F7K"
)

// A daemon whose own agent asks for one act that an unlock approves, asked, and for one
// that it can't, lasting; unlocks says what approvals.unlock answers.
type testUnlockDaemon struct {
	*testRemoteDaemon
	asked   sidecar.Id
	lasting sidecar.Id
	unlocks map[string]any
}

func newTestUnlockDaemon(t *testing.T) (*testUnlockDaemon, *sidecarApprovalsCoreSource, *sidecarRemoteBackend) {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	daemon := &testUnlockDaemon{
		testRemoteDaemon: newTestRemoteDaemon(t, socketPath),
		asked:            sidecar.NewId(),
		lasting:          sidecar.NewId(),
		unlocks:          map[string]any{"approved": true},
	}
	item := func(id sidecar.Id, fields map[string]any) map[string]any {
		all := map[string]any{"approval_id": id, "request_sha256": testShownSha256, "entry_id": id, "kind": "mail_send", "text": "request: mail_send"}
		for name, value := range fields {
			all[name] = value
		}
		return all
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsList:
			return map[string]any{"items": []map[string]any{}}, nil, true
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{
				item(daemon.asked, map[string]any{"channel": "unlock", "review": testUnlockReview, "code": testUnlockCode, "decisions": []string{"approve", "deny"}}),
				item(daemon.lasting, map[string]any{"unlock_refused": "not_single", "instead": []string{"device", "presence"}, "decisions": []string{"deny"}}),
			}}, nil, true
		case sidecarControlMethodApprovalsAppRequest, sidecarControlMethodApprovalsUnlock:
			if !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "confirmation required"}, true
			}
			if request.Method == sidecarControlMethodApprovalsUnlock {
				return daemon.unlocks, nil, true
			}
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	return daemon, &sidecarApprovalsCoreSource{owner: remote}, backend
}

func (self *testUnlockDaemon) requests(method string) []testRemoteDaemonRequest {
	return slices.DeleteFunc(self.seen(), func(request testRemoteDaemonRequest) bool { return request.Method != method })
}

func testUnlockCards(t *testing.T, daemon *testUnlockDaemon, source *sidecarApprovalsCoreSource) (asked *sidecarApprovalCard, lasting *sidecarApprovalCard) {
	t.Helper()
	cards, err := source.pending(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range cards {
		switch card.detail.ApprovalId {
		case daemon.asked.String():
			asked = card
		case daemon.lasting.String():
			lasting = card
		}
	}
	if asked == nil || lasting == nil {
		t.Fatalf("read %d cards", len(cards))
	}
	return
}

// Before the press the page shows the code and says what the unlock can't approve and what does, and nothing has asked.
// Approve asks once, by the review of what was shown; Deny asks for nothing.
func TestSidecarApprovalsUnlockAsksOnceThePersonApproves(t *testing.T) {
	daemon, source, _ := newTestUnlockDaemon(t)
	asked, lasting := testUnlockCards(t, daemon, source)
	connect.AssertEqual(t, asked.detail.AsksUnlock, true)
	connect.AssertEqual(t, asked.detail.UnlockCode, testUnlockCode)
	connect.AssertEqual(t, asked.detail.CanApprove, true)
	connect.AssertEqual(t, asked.detail.ElsewhereId, "")
	connect.AssertEqual(t, asked.detail.Reasons.Len(), 0)
	connect.AssertEqual(t, asked.detail.Instead == nil, true)

	connect.AssertEqual(t, lasting.detail.AsksUnlock, false)
	connect.AssertEqual(t, lasting.detail.UnlockCode, "")
	connect.AssertEqual(t, lasting.detail.CanApprove, false)
	connect.AssertEqual(t, lasting.detail.CanDeny, true)
	if reasons := lasting.detail.Reasons.getAll(); len(reasons) != 1 || reasons[0].Id != SidecarApprovalNoteUnlockLasting || reasons[0].Text == "" {
		t.Errorf("why there is no Approve: %+v", reasons)
	}
	if instead := lasting.detail.Instead; instead == nil || instead.Id != SidecarApprovalNoteInsteadDeviceKey || instead.Text == "" {
		t.Errorf("what approves it: %+v", instead)
	}
	connect.AssertEqual(t, len(daemon.requests(sidecarControlMethodApprovalsUnlock)), 0)

	answer, err := source.decide(t.Context(), lasting, SidecarDecisionDeny, nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeDone)
	connect.AssertEqual(t, len(daemon.requests(sidecarControlMethodApprovalsAppRequest)), 1)
	connect.AssertEqual(t, len(daemon.requests(sidecarControlMethodApprovalsUnlock)), 0)

	answer, err = source.decide(t.Context(), asked, SidecarDecisionApprove, nil)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, answer, sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeDone})
	unlocks := daemon.requests(sidecarControlMethodApprovalsUnlock)
	if len(unlocks) != 1 || !unlocks[0].UrConfirmed {
		t.Fatalf("approvals.unlock: %+v", unlocks)
	}
	params := &sidecar.DaemonApprovalsUnlockParams{}
	if err := json.Unmarshal(unlocks[0].Params, params); err != nil || params.ApprovalId != daemon.asked || params.Review != testUnlockReview || params.Selected != nil {
		t.Errorf("sent %s", unlocks[0].Params)
	}
	// the approval went by the unlock alone
	connect.AssertEqual(t, len(daemon.requests(sidecarControlMethodApprovalsAppRequest)), 1)
}

// An approval that didn't come says why by its id, and the request waits on: the page can ask again.
func TestSidecarApprovalsUnlockRefusals(t *testing.T) {
	daemon, source, _ := newTestUnlockDaemon(t)
	for _, test := range []struct {
		refused   string
		outcomeId string
		unlockId  string
		kind      string
	}{
		{"declined", SidecarApprovalsOutcomeUnlock, SidecarUnlockDeclined, SidecarUnlockKindQuiet},
		{"timed_out", SidecarApprovalsOutcomeUnlock, SidecarUnlockTimedOut, SidecarUnlockKindQuiet},
		{"ended", SidecarApprovalsOutcomeUnlock, SidecarUnlockEnded, SidecarUnlockKindQuiet},
		{"other_asked", SidecarApprovalsOutcomeUnlock, SidecarUnlockOtherAsked, SidecarUnlockKindSay},
		{"still_open", SidecarApprovalsOutcomeUnlock, SidecarUnlockStillOpen, SidecarUnlockKindSay},
		{"too_many", SidecarApprovalsOutcomeUnlock, SidecarUnlockTooMany, SidecarUnlockKindSay},
		{"keys_lost", SidecarApprovalsOutcomeUnlock, SidecarUnlockKeysLostOther, SidecarUnlockKindSay},
		{"no_display", SidecarApprovalsOutcomeUnlock, SidecarUnlockNoDisplay, SidecarUnlockKindCannotAsk},
		{"no_agent", SidecarApprovalsOutcomeUnlock, SidecarUnlockNoAgent, SidecarUnlockKindCannotAsk},
		{"not_set_up", SidecarApprovalsOutcomeUnlock, SidecarUnlockNotSetUp, SidecarUnlockKindCannotAsk},
		// Linux without its helper: the app opens the install dialog
		{"not_installed", SidecarApprovalsOutcomeUnlock, SidecarUnlockNotInstalled, SidecarUnlockKindCannotAsk},
		{"never_asks", SidecarApprovalsOutcomeUnlock, SidecarUnlockNeverAsks, SidecarUnlockKindCannotAsk},
		{"unsupported", SidecarApprovalsOutcomeUnlock, SidecarUnlockUnsupported, SidecarUnlockKindCannotAsk},
		{"failed", SidecarApprovalsOutcomeUnlock, SidecarUnlockFailed, SidecarUnlockKindCannotAsk},
		// a later daemon's, and an answer that says neither
		{"a_later_reason", SidecarApprovalsOutcomeUnlock, SidecarUnlockFailed, SidecarUnlockKindCannotAsk},
		{"", SidecarApprovalsOutcomeUnlock, SidecarUnlockFailed, SidecarUnlockKindCannotAsk},
		{"gone", SidecarApprovalsOutcomeChanged, "", ""},
		{"changed", SidecarApprovalsOutcomeChanged, "", ""},
		{"not_own", SidecarApprovalsOutcomeNotHere, "", ""},
		{"not_single", SidecarApprovalsOutcomeNotHere, "", ""},
		{"policy", SidecarApprovalsOutcomeNotHere, "", ""},
		{"policy_unread", SidecarApprovalsOutcomeNotHere, "", ""},
		{"unshown", SidecarApprovalsOutcomeNotHere, "", ""},
	} {
		t.Run("refused "+test.refused, func(t *testing.T) {
			daemon.unlocks = map[string]any{"refused": test.refused}
			asked, _ := testUnlockCards(t, daemon, source)
			answer, err := source.decide(t.Context(), asked, SidecarDecisionApprove, nil)
			connect.AssertEqual(t, err, nil)
			connect.AssertEqual(t, answer.outcomeId, test.outcomeId)
			connect.AssertEqual(t, answer.unlockId, test.unlockId)
			connect.AssertEqual(t, SidecarUnlockKindOf(answer.unlockId), test.kind)
		})
	}
	daemon.unlocks = map[string]any{"approved": true}
	asked, _ := testUnlockCards(t, daemon, source)
	answer, _ := source.decide(t.Context(), asked, SidecarDecisionApprove, nil)
	connect.AssertEqual(t, answer.outcomeId, SidecarApprovalsOutcomeDone)
}

// Whatever the reason is, the core's list has it and this package says something for it.
func TestSidecarApprovalsUnlockKnowsEveryReason(t *testing.T) {
	for _, reason := range []sidecar.PersonUnlockReason{
		sidecar.PersonUnlockDeclined, sidecar.PersonUnlockTimedOut, sidecar.PersonUnlockOtherAsked, sidecar.PersonUnlockStillOpen,
		sidecar.PersonUnlockTooMany, sidecar.PersonUnlockEnded, sidecar.PersonUnlockNoDisplay, sidecar.PersonUnlockNoAgent,
		sidecar.PersonUnlockNotSetUp, sidecar.PersonUnlockNotInstalled, sidecar.PersonUnlockNeverAsks, sidecar.PersonUnlockUnsupported,
		sidecar.PersonUnlockFailed, sidecar.PersonUnlockKeysLost,
	} {
		var unlock *sidecarApprovalUnlockError
		if err := sidecarApprovalUnlockErrOf(false, string(reason), true); !errors.As(err, &unlock) || SidecarUnlockKindOf(unlock.id) == SidecarUnlockKindNone {
			t.Errorf("%s reads as %v", reason, err)
		}
		if _, ok := sidecarUnlockIds[string(reason)]; !ok {
			t.Errorf("%s has no id", reason)
		}
	}
	for _, reason := range []sidecar.PersonUnlockReason{
		sidecar.ApprovalsUnlockGone, sidecar.PersonUnlockChanged, sidecar.ApprovalsUnlockNotOwn, sidecar.ApprovalsUnlockNotSingle,
		sidecar.ApprovalsUnlockPolicy, sidecar.ApprovalsUnlockPolicyUnread, sidecar.ApprovalsUnlockUnshown,
	} {
		var unlock *sidecarApprovalUnlockError
		if err := sidecarApprovalUnlockErrOf(false, string(reason), true); err == nil || errors.As(err, &unlock) {
			t.Errorf("%s reads as %v", reason, err)
		}
	}
	for _, reason := range []sidecar.PersonUnlockReason{
		sidecar.ApprovalsUnlockNotSingle, sidecar.ApprovalsUnlockPolicy, sidecar.ApprovalsUnlockPolicyUnread, sidecar.ApprovalsUnlockUnshown,
	} {
		if sidecarApprovalUnlockNotes[string(reason)] == nil {
			t.Errorf("the page says nothing of %s", reason)
		}
	}
	connect.AssertEqual(t, sidecarApprovalUnlockErrOf(true, "", true), nil)
}

// What the page says already stays alone: a reason of its own that the request isn't shown whole, and what to do instead.
func TestSidecarApprovalsUnlockRefusalKeepsThePagesOwnWords(t *testing.T) {
	refused := func(refusedId string, page *SidecarApprovalPage) SidecarApprovalDetail {
		item := testApprovalRequest("send one")
		item.Decisions = newSidecarDecisionList([]string{SidecarDecisionDeny})
		item.Page = page
		item.setUnlock("", "", refusedId, []string{"device"})
		return sidecarApprovalCardOf(item, nil).detail
	}
	page := func() *SidecarApprovalPage {
		return sidecarApprovalPageOf(&sidecar.ApprovalPage{
			Reasons: []*sidecar.ApprovalNote{{Id: SidecarApprovalNoteRequestLong, Text: "too long"}},
			Instead: &sidecar.ApprovalNote{Id: SidecarApprovalNoteInsteadGitList, Text: "add it yourself"},
		}, nil)
	}
	ids := func(detail SidecarApprovalDetail) (ids []string) {
		for _, note := range detail.Reasons.getAll() {
			ids = append(ids, note.Id)
		}
		return append(ids, detail.Instead.Id)
	}
	connect.AssertEqual(t, ids(refused("unshown", nil)), []string{SidecarApprovalNoteUnlockUnshown, SidecarApprovalNoteInsteadDevice})
	connect.AssertEqual(t, ids(refused("unshown", page())), []string{SidecarApprovalNoteRequestLong, SidecarApprovalNoteInsteadGitList})
	connect.AssertEqual(t, ids(refused("policy", page())), []string{SidecarApprovalNoteRequestLong, SidecarApprovalNoteUnlockPolicy, SidecarApprovalNoteInsteadGitList})
}

// What the key held here approves is offered as what the unlock approves is, with the same code, and the page says that the
// key does it and why the unlock doesn't: never as a reason against it. A key that no unlock goes with stays a phone's.
func TestSidecarApprovalsUnlockSaysThatTheKeyApproves(t *testing.T) {
	approved := func(channel string, review string, refusedId string) (*SidecarApprovalItem, *sidecarApprovalCard) {
		item := testApprovalRequest("share one")
		item.Channel = channel
		item.Decisions = newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})
		item.setUnlock(review, testUnlockCode, refusedId, nil)
		return item, sidecarApprovalCardOf(item, nil)
	}
	for refusedId, noteId := range map[string]string{
		SidecarApprovalUnlockRefusedLasting: SidecarApprovalNoteKeyLasting,
		SidecarApprovalUnlockRefusedPolicy:  SidecarApprovalNoteKeyPolicy,
		"":                                  SidecarApprovalNoteKeyApproves,
		"a_later_reason":                    SidecarApprovalNoteKeyApproves,
	} {
		_, card := approved("presence", testUnlockReview, refusedId)
		detail := card.detail
		if !detail.AsksUnlock || !detail.AsksKey || !detail.CanApprove || detail.UnlockCode != testUnlockCode || card.asksOwnKey() {
			t.Errorf("%q: %+v", refusedId, detail)
		}
		if detail.Reasons.Len() != 0 || detail.Instead != nil || detail.row().Refused {
			t.Errorf("%q reads as one that can't be approved here: %+v", refusedId, detail.Reasons.getAll())
		}
		if notes := detail.Meanings.getAll(); len(notes) != 1 || notes[0].Id != noteId || !strings.Contains(notes[0].Text, "approval key") {
			t.Errorf("%q says %+v", refusedId, notes)
		}
	}
	_, card := approved("unlock", testUnlockReview, "")
	connect.AssertEqual(t, card.detail.AsksUnlock && !card.detail.AsksKey, true)
	connect.AssertEqual(t, card.detail.Meanings.Len(), 0)
	_, card = approved("presence", "", "")
	connect.AssertEqual(t, card.detail.AsksUnlock || card.detail.AsksKey, false)
	connect.AssertEqual(t, card.asksOwnKey(), true)
}

// A session over the test's daemon whose approval waits as a prompt does.
type testUnlockChannel struct {
	sidecarControlChannel
	asked  chan struct{}
	closed chan struct{}
}

func (self *testUnlockChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method != sidecarControlMethodApprovalsUnlock {
		return self.sidecarControlChannel.call(ctx, method, params, confirmed, result)
	}
	close(self.asked)
	<-ctx.Done()
	return ctx.Err()
}

func (self *testUnlockChannel) close() {
	close(self.closed)
	self.sidecarControlChannel.close()
}

// A page that is left, or a Sidecar that closes, ends the prompt's session, which takes it off the screen. The app's
// other calls go on while it stands.
func TestSidecarApprovalsUnlockEndsItsSession(t *testing.T) {
	for _, closes := range []bool{false, true} {
		daemon, source, backend := newTestUnlockDaemon(t)
		asked, _ := testUnlockCards(t, daemon, source)
		dial := backend.dial
		channel := &testUnlockChannel{asked: make(chan struct{}), closed: make(chan struct{})}
		// the app's own session stands already, so only the approval dials
		backend.dial = func(ctx context.Context) (sidecarControlChannel, error) {
			opened, err := dial(ctx)
			channel.sidecarControlChannel = opened
			return channel, err
		}
		ctx, cancel := context.WithCancel(t.Context())
		answers := make(chan sidecarApprovalAnswer, 1)
		go func() {
			answer, _ := source.decide(ctx, asked, SidecarDecisionApprove, nil)
			answers <- answer
		}()
		testSecretWait(t, "the prompt", channel.asked)
		if _, err := source.pending(t.Context()); err != nil {
			t.Fatalf("another call while the prompt stands: %v", err)
		}
		if closes {
			backend.close()
		} else {
			cancel()
		}
		testSecretWait(t, "the session's end", channel.closed)
		if answer := <-answers; answer.outcomeId == SidecarApprovalsOutcomeDone {
			t.Error("an approval that was given up reads as done")
		}
		cancel()
	}
}

// The page keeps the request open where no unlock came and says why, until the person tries again.
func TestSidecarApprovalsViewUnlockOutcome(t *testing.T) {
	testApprovalsShown(t, []*sidecarApprovalCard{testApprovalCard("a", 1, 1, 0)}, func(t *testing.T, page *testApprovals) {
		page.source.set(func() {
			page.source.answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeUnlock, unlockId: SidecarUnlockTooMany}
		})
		page.Open("a")
		page.Decide(page.settled().Detail.Version, "approve")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.OutcomeId, SidecarApprovalsOutcomeUnlock)
		connect.AssertEqual(t, snapshot.OutcomeUnlockId, SidecarUnlockTooMany)
		connect.AssertEqual(t, snapshot.Detail != nil, true)
		page.source.set(func() { page.source.answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeDone} })
		page.Decide(snapshot.Detail.Version, "approve")
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.OutcomeId, SidecarApprovalsOutcomeDone)
		connect.AssertEqual(t, snapshot.OutcomeUnlockId, "")
		connect.AssertEqual(t, snapshot.Detail == nil, true)
	})
}

// The names are the root's, which reads params strictly.
func TestSidecarApprovalsUnlockWireMatchesTheRoot(t *testing.T) {
	root := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "approvals_unlock_wire.go"), filepath.Join("..", "sidecar", "daemon_approvals_app.go"))
	if name := "DaemonMethodApprovalsUnlock"; !strings.Contains(root[name], strconv.Quote(sidecarControlMethodApprovalsUnlock)) {
		t.Errorf("%s is not %q: %s", name, sidecarControlMethodApprovalsUnlock, root[name])
	}
	for declaration, fields := range map[string][]string{
		"DaemonApprovalsUnlockParams": {`json:"network,omitempty"`, `json:"approval_id"`, `json:"review"`, `json:"selected,omitempty"`},
		"DaemonApprovalsUnlockReply":  {`json:"approved,omitempty"`, `json:"refused,omitempty"`, `json:"lost_network_id,omitempty"`},
		"DaemonApprovalsAppItem":      {`json:"review,omitempty"`, `json:"code,omitempty"`, `json:"unlock_refused,omitempty"`, `json:"instead,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(root[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}

type testPersonUnlock struct {
	words   string
	name    string
	message string
	answer  *SidecarPersonUnlockAnswer
	asks    chan struct{}
	cancels chan struct{}
	none    bool
}

func (self *testPersonUnlock) Ask(words string, answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt {
	if self.none {
		return nil
	}
	self.words, self.answer = words, answer
	close(self.asks)
	return self
}

func (self *testPersonUnlock) AskKey(name string, message []byte, words string, answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt {
	self.name, self.message = name, string(message)
	return self.Ask(words, answer)
}

func (self *testPersonUnlock) Cancel() {
	close(self.cancels)
}

func newTestPersonUnlock() *testPersonUnlock {
	return &testPersonUnlock{asks: make(chan struct{}), cancels: make(chan struct{})}
}

// An app that asks by itself: an unlock counts, a refusal carries the system's code, and one that is given up ends only
// once its prompt is gone, with no unlock whatever that prompt still says.
func TestSidecarPersonUnlockAsks(t *testing.T) {
	ask := func(ctx context.Context, host *testPersonUnlock) chan error {
		result := make(chan error, 1)
		go func() { result <- sidecarAskPersonUnlock(ctx, host, "approve: a synthetic act") }()
		return result
	}
	host := newTestPersonUnlock()
	result := ask(t.Context(), host)
	testSecretWait(t, "the prompt", host.asks)
	connect.AssertEqual(t, host.words, "approve: a synthetic act")
	host.answer.Unlocked()
	host.answer.NotUnlocked(-2)
	connect.AssertEqual(t, <-result, nil)

	host = newTestPersonUnlock()
	result = ask(t.Context(), host)
	testSecretWait(t, "the prompt", host.asks)
	host.answer.NotUnlocked(-2)
	host.answer.Unlocked()
	var refused *sidecarPersonUnlockCode
	if err := <-result; !errors.As(err, &refused) || refused.code != -2 {
		t.Errorf("a refusal reads as %v", err)
	}

	// a signature is no unlock
	host = newTestPersonUnlock()
	result = ask(t.Context(), host)
	testSecretWait(t, "the prompt", host.asks)
	host.answer.Signed([]byte("a signature"))
	if err := <-result; err == nil {
		t.Error("a signature reads as an unlock")
	}

	ctx, cancel := context.WithCancel(t.Context())
	host = newTestPersonUnlock()
	result = ask(ctx, host)
	testSecretWait(t, "the prompt", host.asks)
	cancel()
	testSecretWait(t, "its end", host.cancels)
	select {
	case err := <-result:
		t.Errorf("it ended with %v while its prompt stood", err)
	default:
	}
	host.answer.Unlocked()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("a prompt that was given up reads as %v", err)
	}
	if err := <-ask(ctx, newTestPersonUnlock()); !errors.Is(err, context.Canceled) {
		t.Errorf("a call that had ended reads as %v", err)
	}
	none := newTestPersonUnlock()
	none.none = true
	if err := <-ask(t.Context(), none); !errors.Is(err, errSidecarPersonUnlockNone) {
		t.Errorf("no prompt reads as %v", err)
	}
}

// The key is asked for by its name, over the very message, under the core's words, and only a signature is one.
func TestSidecarPersonUnlockAsksForTheKey(t *testing.T) {
	type answer struct {
		signature []byte
		err       error
	}
	ask := func(say func(host *testPersonUnlock)) (*testPersonUnlock, answer) {
		host, answers := newTestPersonUnlock(), make(chan answer, 1)
		go func() {
			signature, err := sidecarAskPersonKey(t.Context(), host, "an-instance/0a", []byte("a message"), "approve: a synthetic act")
			answers <- answer{signature, err}
		}()
		testSecretWait(t, "the prompt", host.asks)
		say(host)
		return host, <-answers
	}
	host, signed := ask(func(host *testPersonUnlock) { host.answer.Signed([]byte("a signature")) })
	connect.AssertEqual(t, []string{host.name, host.message, host.words}, []string{"an-instance/0a", "a message", "approve: a synthetic act"})
	if signed.err != nil || string(signed.signature) != "a signature" {
		t.Errorf("signed %q, %v", signed.signature, signed.err)
	}
	for statusId, say := range map[string]func(host *testPersonUnlock){
		SidecarPresenceKeyRefused: func(host *testPersonUnlock) { host.answer.NotSigned(SidecarPresenceKeyRefused) },
		// an unlock is no signature, and neither is an empty one
		SidecarPresenceKeyFailed: func(host *testPersonUnlock) { host.answer.Unlocked() },
	} {
		var status *sidecarPersonKeyStatus
		if _, answered := ask(say); !errors.As(answered.err, &status) || status.statusId != statusId || answered.signature != nil {
			t.Errorf("%s reads as %q, %v", statusId, answered.signature, answered.err)
		}
	}
	if _, answered := ask(func(host *testPersonUnlock) { host.answer.Signed(nil) }); answered.err == nil {
		t.Error("an empty signature is one")
	}
	// an answer that nobody waits for goes nowhere, as in an app's own tests
	(&SidecarPersonUnlockAnswer{}).Unlocked()
}

// A message to support with files, which this computer's own agent wrote: the page names the files its daemon holds, the
// app reads each from there, and only then does Approve ask for the unlock, naming each file as shown.
func TestSidecarApprovalsUnlockNamesTheFilesShown(t *testing.T) {
	daemon, source, _ := newTestUnlockDaemon(t)
	files := []map[string]any{
		{"index": 0, "name": "notes.txt", "type": "text", "bytes": 6, "sha256": strings.Repeat("a", 64)},
		{"index": 1, "name": "screen.png", "type": "png", "bytes": 3, "sha256": strings.Repeat("b", 64)},
	}
	answer := daemon.answer
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodApprovalsAppRequests:
			return map[string]any{"items": []map[string]any{{
				"approval_id": daemon.asked, "request_sha256": testShownSha256, "entry_id": daemon.asked, "kind": "support_send", "text": "request: support_send",
				"channel": "unlock", "review": testUnlockReview, "code": testUnlockCode, "decisions": []string{"approve", "deny"}, "files": map[string]any{"files": files},
			}}}, nil, true
		case sidecarControlMethodApprovalsFile:
			params := &sidecar.DaemonApprovalFileParams{}
			if err := json.Unmarshal(request.Params, params); err != nil || params.ApprovalId != daemon.asked || params.Index < 0 || 1 < params.Index {
				return nil, &sidecar.DaemonRpcError{Code: 1, Message: "no such file"}, true
			}
			reply := map[string]any{"lines": []string{"step 3", "failed"}}
			if params.Index == 1 {
				reply = map[string]any{"image": []byte("png")}
			}
			for name, value := range files[params.Index] {
				reply[name] = value
			}
			return reply, nil, true
		}
		return answer(request)
	}
	daemon.stateLock.Unlock()

	cards, err := source.pending(t.Context())
	if err != nil || len(cards) != 1 || cards[0].detail.Files == nil || cards[0].detail.Files.Files.Len() != 2 || !cards[0].detail.CanApprove {
		t.Fatalf("the cards: %+v, %v", cards, err)
	}
	approvals, asked := source.owner.GetApprovals(), newId([16]byte(daemon.asked))
	read := func(index int64) *SidecarApprovalFile {
		t.Helper()
		file, err := approvals.ReadFile(asked, index)
		if err != nil {
			t.Fatalf("file %d: %v", index, err)
		}
		return file
	}
	connect.AssertEqual(t, read(0).Text, "step 3\nfailed")
	refused, err := source.decide(t.Context(), cards[0], SidecarDecisionApprove, nil)
	if err != nil || refused.outcomeId != SidecarApprovalsOutcomeFiles || len(daemon.requests(sidecarControlMethodApprovalsUnlock)) != 0 {
		t.Fatalf("before the image was shown: %+v, %v", refused, err)
	}
	if image := read(1); string(image.Image) != "png" || image.Type != "png" || image.Text != "" {
		t.Errorf("the image: %+v", image)
	}
	approvals.SayFileShown(asked, 0)
	refused, err = source.decide(t.Context(), cards[0], SidecarDecisionApprove, nil)
	if err != nil || refused.outcomeId != SidecarApprovalsOutcomeFiles || len(daemon.requests(sidecarControlMethodApprovalsUnlock)) != 0 {
		t.Fatalf("an image that was read and never drawn: %+v, %v", refused, err)
	}
	approvals.SayFileShown(asked, 1)
	if file, err := approvals.ReadFile(asked, 2); err == nil {
		t.Errorf("a file the message doesn't have: %+v", file)
	}
	done, err := source.decide(t.Context(), cards[0], SidecarDecisionApprove, nil)
	if err != nil || done.outcomeId != SidecarApprovalsOutcomeDone {
		t.Fatalf("once each was shown: %+v, %v", done, err)
	}
	unlocks, params := daemon.requests(sidecarControlMethodApprovalsUnlock), &sidecar.DaemonApprovalsUnlockParams{}
	if len(unlocks) != 1 || json.Unmarshal(unlocks[0].Params, params) != nil || params.Review != testUnlockReview ||
		!slices.Equal(params.FilesShown, []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}) {
		t.Errorf("approvals.unlock: %+v", unlocks)
	}
}
