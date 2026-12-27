//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_desk_core_test.go -- what Burner's controllers read and change of a
// Sidecar's mail, against the package's own backends: that nothing is lost or
// guessed between the core's answer and the screens', and that an act names what
// was shown. The controllers themselves are tested on a mailbox of their own.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The source of a Sidecar with this mail.
func newTestMailOwnerSource(t *testing.T, backend sidecarMailBackend) *sidecarMailOwnerSource {
	t.Helper()
	owner := &Sidecar{ctx: t.Context(), mail: newTestSidecarMail(t, backend)}
	return &sidecarMailOwnerSource{owner: owner}
}

// The controllers write a cursor themselves, to page back from a row they hold.
func TestMailDeskCursorIsTheCores(t *testing.T) {
	for _, message := range []*sidecar.MailInboxMessage{testMailInboxMessage(1), testMailInboxMessage(200)} {
		ref, err := sidecar.ParseMailMessageRef(message.Id)
		if err != nil {
			t.Fatal(err)
		}
		mark := sidecarMailMarkOf(int64(message.TimeMillis), message.Id)
		if text := sidecar.MailListCursorText(&sidecar.MailListCursor{Time: uint64(message.TimeMillis), Id: ref.Id}); mark.cursor() != text {
			t.Errorf("a cursor is %q, not %q", mark.cursor(), text)
		}
	}
}

// The app's own words are of the core's disclosure.
func TestMailHostDisclosureIsTheCores(t *testing.T) {
	if sidecarMailHostDisclosure != sidecar.DnsCustomHostWeakDisclosure {
		t.Fatal("the disclosure changed: the apps' own words, and their id, change with it")
	}
}

// A code that a login makes never gets to the home, whatever the source answers,
// and one that arrived by mail does (B1, UI-90).
func TestMailDeskGivesTheHomeMailedCodesAlone(t *testing.T) {
	backend := newTestMailReadBackend()
	entryId := newId([16]byte{0x21})
	ends := time.Now().Add(time.Hour).UnixMilli()
	backend.codesAnswer = []*SidecarOneTimeCode{
		{Code: "418207", Source: sidecarOneTimeCodeSourceVault, EntryId: entryId, ExpiresMillis: ends},
		{Code: "418208", Source: sidecarOneTimeCodeSourceMail, EntryId: entryId, ExpiresMillis: ends},
		{Code: "482913", Source: sidecarOneTimeCodeSourceMail, Address: "x@otter-52.net.example", TimeMillis: 7},
	}
	source := newTestMailOwnerSource(t, backend)
	codes, err := source.readMailedCodes(t.Context(), 0)
	if err != nil || len(codes) != 1 || *codes[0] != (sidecarDeskMailedCode{code: "482913", address: "x@otter-52.net.example", timeMillis: 7}) {
		t.Fatalf("the home gets %d codes, %v", len(codes), err)
	}
	// it is its login's, for a person who unlocked
	secret, err := source.readSecret(t.Context(), entryId.String(), SidecarMailSecretCode)
	if err != nil || secret.text != "418207" || secret.expiresMillis != ends {
		t.Fatalf("the login's code is not its own: %v", err)
	}
}

func TestMailDeskReadsABook(t *testing.T) {
	source := newTestMailOwnerSource(t, newTestMailReadBackend())
	book, err := source.readBook(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(book.addresses) == 0 || len(book.groups) == 0 || len(book.categories) == 0 {
		t.Fatalf("the book holds %d addresses, %d groups and %d categories", len(book.addresses), len(book.groups), len(book.categories))
	}
	for _, group := range book.groups {
		if local, _, ok := strings.Cut(group.address, "@"); !ok || group.localPart != local {
			t.Errorf("a group is %q of %q", group.localPart, group.address)
		}
	}
	unread, err := source.readUnread(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if unread.addresses["sam@net.example"] != 5 || unread.categories["otter-4821"] != 2 || !unread.complete {
		t.Fatalf("the counts are %+v", unread)
	}
	page, err := source.readMail(t.Context(), &sidecarDeskMailRequest{limit: 10})
	if err != nil || len(page.mails) != 1 || page.mails[0].code != "482913" || page.mails[0].address != "sam@net.example" {
		t.Fatalf("a page is %+v, %v", page, err)
	}
	status, err := source.readStatus(t.Context())
	if err != nil || status.indexer != SidecarMailIndexerNone {
		t.Fatalf("the status is %+v, %v", status, err)
	}
}

// A status that does not say whether an indexer stands is unknown, never none.
func TestMailDeskIndexerIsNeverGuessed(t *testing.T) {
	for _, test := range []struct {
		known    bool
		standing bool
		indexer  string
	}{
		{true, true, SidecarMailIndexerStanding},
		{true, false, SidecarMailIndexerNone},
		{false, false, SidecarMailIndexerUnknown},
		{false, true, SidecarMailIndexerUnknown},
	} {
		backend := newTestMailReadBackend()
		backend.statusOf = &sidecarMailStatus{Enabled: true, MailIndexerKnown: test.known, MailIndexer: test.standing}
		status, err := newTestMailOwnerSource(t, backend).readStatus(t.Context())
		if err != nil || status.indexer != test.indexer {
			t.Errorf("known %t, standing %t: %+v, %v", test.known, test.standing, status, err)
		}
	}
}

// What the mail's status says of the trash reaches the desk as it is, and nothing where it says nothing.
func TestMailDeskStatusTellsTheTrash(t *testing.T) {
	backend := newTestMailReadBackend()
	source := newTestMailOwnerSource(t, backend)
	for _, trash := range []*sidecarMailTrashStatus{nil, {Left: SidecarMailTrashClock, SinceTimeMillis: 1_800_000_000_000, UnerasedCount: 2}} {
		backend.statusOf = &sidecarMailStatus{Enabled: true, Trash: trash}
		status, err := source.readStatus(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if trash == nil && status.trash != nil ||
			trash != nil && (status.trash == nil || *status.trash != sidecarDeskTrash{left: trash.Left, sinceMillis: trash.SinceTimeMillis, unerasedCount: trash.UnerasedCount}) {
			t.Errorf("of %+v the desk has %+v", trash, status.trash)
		}
	}
}

// The core's words for why a trash is not emptied are the apps'.
func TestMailTrashStatesAreTheCores(t *testing.T) {
	for core, app := range map[string]string{
		sidecar.MailTrashLeftClock: SidecarMailTrashClock, sidecar.MailTrashLeftOffline: SidecarMailTrashOffline, sidecar.MailTrashLeftBusy: SidecarMailTrashBusy,
		sidecar.MailTrashLeftQueued: SidecarMailTrashQueued, sidecar.MailTrashLeftUnreadable: SidecarMailTrashUnreadable, sidecar.MailTrashLeftFailed: SidecarMailTrashFailed,
	} {
		if core != app {
			t.Errorf("the core says %q, the apps know %q", core, app)
		}
	}
}

func TestMailDeskRefusals(t *testing.T) {
	for _, test := range []struct {
		err     error
		code    string
		unknown bool
	}{
		{sidecar.ErrMailClientInvalid, sidecarMailCodeInvalid, false},
		{sidecar.ErrMailBlockFull, "MAIL_BLOCK_FULL", false},
		// asked, and no answer came: it may have been done
		{context.DeadlineExceeded, "", true},
		{context.Canceled, "", true},
		{errSidecarMailReadEmpty, "", true},
	} {
		var refusal *sidecarMailRefusal
		if !errors.As(sidecarMailRefusalOf(test.err), &refusal) || refusal.unknown != test.unknown || test.code != "" && refusal.code != test.code {
			t.Errorf("%v is %+v", test.err, refusal)
		}
	}
	id := sidecar.NewId()
	var refusal *sidecarMailRefusal
	if !errors.As(sidecarMailRefusalOf(&sidecar.ApprovalPendingError{ApprovalId: id}), &refusal) || refusal.approvalId != id.String() || refusal.unknown {
		t.Errorf("an approval is %+v", refusal)
	}
}

// Each act on a group names the repo of the group that was shown.
func TestMailDeskGroupActsNameTheirRepo(t *testing.T) {
	backend := newTestMailReadBackend()
	source := newTestMailOwnerSource(t, backend)
	repoId := sidecar.NewId()
	memberId := sidecar.NewId()
	group := sidecarDeskGroupRef{localPart: "family", repoId: repoId.String()}
	answers, err := source.addPeople(t.Context(), group, []string{memberId.String(), "nobody"})
	if err != nil || len(answers) != 2 || answers[0].err != nil || answers[1].err == nil {
		t.Fatalf("adding answers %+v, %v", answers, err)
	}
	if err := source.removePerson(t.Context(), group, memberId.String()); err != nil {
		t.Fatal(err)
	}
	// with no repo it could be another group's by now
	for _, repo := range []string{"", "family", sidecar.Id{}.String()} {
		if err := source.removePerson(t.Context(), sidecarDeskGroupRef{localPart: "family", repoId: repo}, memberId.String()); err == nil {
			t.Errorf("a person was removed from repo %q", repo)
		}
	}
	writes := []testMailGroupWrite{}
	backend.set(func() { writes = slices.Clone(backend.groupWrites) })
	if len(writes) != 2 || writes[0].action != "add" || writes[1].action != "remove" {
		t.Fatalf("the writes are %+v", writes)
	}
	for _, write := range writes {
		if write.group != "family" || write.expectedRepoId != repoId || write.memberId != memberId {
			t.Errorf("a write is %+v", write)
		}
	}
}

func TestMailDeskBlocks(t *testing.T) {
	backend := &testMailBlockBackend{testMailReadBackend: newTestMailReadBackend(), card: sidecar.MailBlockCard{
		Key: "list:news.example", Name: "News", Kind: "list", Verified: true, Messages: 9, Opened: 1, Subjects: []string{"One"},
		Reasons: []string{"in_spam"}, Unsubscribe: "post", Why: "",
	}}
	source := newTestMailOwnerSource(t, backend)
	batch, err := source.readBlockBatch(t.Context(), false)
	if err != nil || batch.review != "offered" || len(batch.cards) != 1 {
		t.Fatalf("a cleanup is %+v, %v", batch, err)
	}
	if card := batch.cards[0]; card.key != "list:news.example" || card.messageCount != 9 || card.openedCount != 1 || !card.verified || card.primary() != SidecarMailCleanupUnsubscribe {
		t.Fatalf("a card is %+v", card)
	}
	if err := source.decideBlock(t.Context(), "list:news.example", SidecarMailCleanupBlock); err != nil {
		t.Fatal(err)
	}
	if _, err := source.finishBlock(t.Context(), "another"); err == nil {
		t.Fatal("another review was finished")
	}
	if done, err := source.finishBlock(t.Context(), "offered"); err != nil || !done.done {
		t.Fatalf("finished it is %+v, %v", done, err)
	}
	// a message as a list names it, by its month and id
	if _, err := source.previewBlockSender(t.Context(), testMailInboxMessage(1).Id); err != nil {
		t.Fatal(err)
	}
	history, err := source.readBlockHistory(t.Context())
	if err != nil || history.blockedCount != 1 || history.entries[0].card.choice != SidecarMailCleanupBlock || history.entries[0].timeMillis != 1710000000000 {
		t.Fatalf("the history is %+v, %v", history, err)
	}
	if !slices.Equal(backend.calls, []string{"batch", "decide", "finish_reviewed", "finish_reviewed", "preview_sender", "history"}) {
		t.Fatalf("it asked %q", backend.calls)
	}
}

// The mail's own answers about a rule.
type testMailRuleBackend struct {
	*testMailReadBackend
	rule  sidecar.MailListRule
	asked []*sidecar.MailListRuleRequest
	err   error
}

func (self *testMailRuleBackend) ruleRequest(ctx context.Context, request *sidecar.MailListRuleRequest) (*sidecar.MailListRuleResult, error) {
	self.asked = append(self.asked, request)
	if self.err != nil {
		return nil, self.err
	}
	switch request.Action {
	case "preview":
		return &sidecar.MailListRuleResult{Preview: &sidecar.MailListRulePreview{Review: "one", ToCheckCount: 2}}, nil
	case "preview_next":
		return &sidecar.MailListRuleResult{Preview: &sidecar.MailListRulePreview{Review: request.Review, CheckedCount: 2, ToCheckCount: 2, Done: true, Lists: []*sidecar.MailListRulePreviewList{
			{Key: "list:news.example", Name: "News", Address: "news@news.example", Verified: true, MessageCount: 9, LastMillis: 1710000000000},
		}}}, nil
	case "turn_on", "turn_off":
		self.rule.On = request.Action == "turn_on"
	}
	rule := self.rule
	return &sidecar.MailListRuleResult{Rules: []*sidecar.MailListRule{&rule}}, nil
}

func TestMailDeskRules(t *testing.T) {
	backend := &testMailRuleBackend{testMailReadBackend: newTestMailReadBackend(), rule: sidecar.MailListRule{
		Id: sidecar.MailListRuleUnopened, DoneCount: 12, TodayCount: 2, LastRun: 1710000000000, MessageMinCount: 4, WindowDays: 60, DayMaxCount: 10,
	}}
	source := newTestMailOwnerSource(t, backend)
	for notHere, id := range map[string]string{
		"": "", sidecar.MailListRuleNoModel: SidecarMailRuleNoModel, sidecar.MailListRuleModelNotReady: SidecarMailRuleModelNotReady,
		sidecar.MailListRuleModelUnread: SidecarMailRuleModelUnread, "of a later daemon": SidecarMailRuleModelUnread,
	} {
		backend.rule.NotHere = notHere
		rules, err := source.readMailRules(t.Context())
		if err != nil || len(rules) != 1 {
			t.Fatalf("the rules are %+v, %v", rules, err)
		}
		if rule := rules[0]; rule.id != SidecarMailRuleUnopenedLists || rule.on || rule.notHereId != id || rule.doneCount != 12 || rule.todayCount != 2 ||
			rule.lastRunMillis != 1710000000000 || rule.messageMinCount != 4 || rule.windowDays != 60 || rule.dayMaxCount != 10 {
			t.Errorf("%q is %+v", notHere, rule)
		}
	}
	backend.asked = nil
	begun, err := source.readMailRulePreview(t.Context(), SidecarMailRuleUnopenedLists, "")
	if err != nil || begun.review != "one" || begun.done || begun.toCheckCount != 2 {
		t.Fatalf("it begins as %+v, %v", begun, err)
	}
	preview, err := source.readMailRulePreview(t.Context(), SidecarMailRuleUnopenedLists, begun.review)
	if err != nil || !preview.done || len(preview.lists) != 1 || preview.lists[0].key != "list:news.example" || preview.lists[0].messageCount != 9 {
		t.Fatalf("it goes on as %+v, %v", preview, err)
	}
	if rules, err := source.turnOnMailRule(t.Context(), preview.review, []string{"list:news.example"}); err != nil || !rules[0].on {
		t.Fatalf("on it is %+v, %v", rules, err)
	}
	if count, err := source.countMailRules(t.Context()); err != nil || count != 1 {
		t.Fatalf("%d are on, %v", count, err)
	}
	if err := source.keepRuleList(t.Context(), "rule_list:list:news.example", false); err != nil {
		t.Fatal(err)
	}
	if rules, err := source.turnOffMailRule(t.Context(), SidecarMailRuleUnopenedLists); err != nil || rules[0].on {
		t.Fatalf("off it is %+v, %v", rules, err)
	}
	actions := []string{}
	for _, request := range backend.asked {
		actions = append(actions, request.Action)
	}
	if !slices.Equal(actions, []string{"preview", "preview_next", "turn_on", "list", "keep", "turn_off"}) ||
		!slices.Equal(backend.asked[2].Keep, []string{"list:news.example"}) || *backend.asked[4].Kept {
		t.Fatalf("it asked %q", actions)
	}
	for err, code := range map[error]string{
		sidecar.ErrMailListRuleChanged: sidecarMailCodeRuleChanged, sidecar.ErrMailListRuleNotHere: sidecarMailCodeRuleNotHere, sidecar.ErrMailListRuleBusy: sidecarMailCodeBusy,
		// as a daemon says it
		&sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: "mail.rule: " + sidecar.ErrMailListRuleChanged.Error()}: sidecarMailCodeRuleChanged,
	} {
		backend.err = err
		if _, err := source.turnOnMailRule(t.Context(), "one", nil); sidecarMailErrorIdOf(err) != code {
			t.Errorf("%v is %q", err, sidecarMailErrorIdOf(err))
		}
	}
	// a daemon from before the rules
	backend.err = errSidecarMailNotLanded("the mail's rules through its daemon")
	var readError *sidecarReadError
	if _, err := source.readMailRules(t.Context()); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Errorf("with no such method it is %v", err)
	}
}

// The label the rule leaves on the message whose link it used.
func TestMailDeskMessageOfTheRule(t *testing.T) {
	message := testMailInboxMessage(1)
	if mail := sidecarDeskMailOf(message); mail.unsubscribedRuleId != "" {
		t.Errorf("a message of no rule is %+v", mail)
	}
	message.Labels = append(message.Labels, "receipts", sidecar.MailLabelRuleUnopened)
	if mail := sidecarDeskMailOf(message); mail.unsubscribedRuleId != SidecarMailRuleUnopenedLists {
		t.Errorf("the rule's message is %+v", mail)
	}
}

func TestMailDeskRecords(t *testing.T) {
	backend := &testMailRecordsBackend{testMailReadBackend: newTestMailReadBackend()}
	source := newTestMailOwnerSource(t, backend)
	read, err := source.readRecords(t.Context(), true)
	if err != nil || read.reviewId != "" || len(read.domains) != 1 || read.domains[0].records[0].replacement != "explicit" || read.domains[0].events[0].action != "repair" {
		t.Fatalf("the records are %+v, %v", read, err)
	}
	preview, err := source.previewFix(t.Context())
	if err != nil || preview.reviewId != "current" {
		t.Fatalf("a preview is %+v, %v", preview, err)
	}
	if _, err := source.applyFix(t.Context(), ""); err == nil {
		t.Fatal("a fix with no review was applied")
	}
	if _, err := source.applyFix(t.Context(), preview.reviewId); err != nil {
		t.Fatal(err)
	}
	if _, err := source.replaceKey(t.Context(), "explicit"); err != nil {
		t.Fatal(err)
	}
	if mail, err := source.readNetworkMail(t.Context()); err != nil || mail.state != SidecarNetworkMailOff {
		t.Fatalf("mail is %+v, %v", mail, err)
	}
	for _, over := range []string{"", " over it"} {
		if err := source.turnOnNetworkMail(t.Context(), over); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(backend.actions, []string{"refresh", "preview", "apply", "replace", "status", "enable", "enable over it"}) {
		t.Fatalf("it asked %q", backend.actions)
	}
}

// The device's own words of an enclave, whole and as they are.
func TestMailDeskIndexerMachines(t *testing.T) {
	enclaveId, keeperId := sidecar.NewId(), sidecar.NewId()
	encoded, err := json.Marshal([]*sidecar.EnclaveSummary{
		{EnclaveId: sidecar.NewId(), Name: "agents", Role: "agents", State: "running"},
		{EnclaveId: enclaveId, Name: "mail-indexer", Role: "indexer", State: "running", Unreachable: true, Shape: "cpu-1", Provider: "hippius",
			Disclosure: "One line.", HourNanoUsd: 6_000_000, Keeper: &keeperId},
	})
	if err != nil {
		t.Fatal(err)
	}
	machines, err := sidecarDeskMachinesOf(string(encoded))
	if err != nil || len(machines) != 1 {
		t.Fatalf("the machines are %+v, %v", machines, err)
	}
	if machine := machines[0]; machine.enclaveId != enclaveId.String() || machine.keeperId != keeperId.String() || !machine.unreachable ||
		machine.hourNanoUsd != 6_000_000 || machine.disclosure != "One line." {
		t.Errorf("a machine is %+v", machine)
	}
	if _, err := sidecarDeskMachinesOf(`{"refusal":{}}`); err == nil {
		t.Error("an answer that is no list is no machines")
	}
}

// A review of another enclave, or of another act, is none.
func TestMailDeskIndexerReviewIsOfWhatWasAsked(t *testing.T) {
	enclaveId := sidecar.NewId()
	textOf := func(value any) string {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	stop := &sidecar.EnclaveLifecycleReview{Target: sidecar.EnclaveLifecycleTarget{EnclaveId: enclaveId}, Name: "mail-indexer", Role: "indexer", Provider: "hippius"}
	act := sidecarDeskIndexerAct{kind: SidecarMailIndexerStop, enclaveId: enclaveId.String(), name: "mail-indexer"}
	review, err := sidecarDeskIndexerReviewOf(act, textOf(stop))
	if err != nil || review.provider != "hippius" || review.origin != any(textOf(stop)) {
		t.Fatalf("the review is %+v, %v", review, err)
	}
	for _, change := range []func(answer *sidecar.EnclaveLifecycleReview){
		func(answer *sidecar.EnclaveLifecycleReview) { answer.Target.EnclaveId = sidecar.NewId() },
		func(answer *sidecar.EnclaveLifecycleReview) { answer.Remove = true },
		func(answer *sidecar.EnclaveLifecycleReview) { answer.Role = "agents" },
	} {
		changed := *stop
		change(&changed)
		if review, err := sidecarDeskIndexerReviewOf(act, textOf(&changed)); err == nil {
			t.Errorf("%+v is taken for the review asked for", review)
		}
	}
	keeper := sidecarDeskIndexerAct{kind: SidecarMailIndexerKeeper, enclaveId: enclaveId.String(), name: "mail-indexer"}
	if review, err := sidecarDeskIndexerReviewOf(keeper, textOf(&sidecar.EnclaveKeeperReview{EnclaveId: enclaveId, Choice: "off", Eligible: true, Terms: "Terms."})); err != nil || !review.eligible || review.terms != "Terms." {
		t.Errorf("no keeper is %+v, %v", review, err)
	}
	if _, err := sidecarDeskIndexerReviewOf(keeper, textOf(&sidecar.EnclaveKeeperReview{EnclaveId: enclaveId, Choice: sidecar.NewId().String()})); err == nil {
		t.Error("a keeper that was not asked for is taken")
	}
	grant := sidecarDeskIndexerAct{kind: SidecarMailIndexerMailbox, on: true}
	if review, err := sidecarDeskIndexerReviewOf(grant, textOf(&sidecar.EnclaveMailboxPlan{NeedsDisclosure: true, DisclosureVersion: 2})); err != nil || !review.needsDisclosure || review.disclosureVersion != 2 {
		t.Errorf("a grant is %+v, %v", review, err)
	}
	if _, err := sidecarDeskIndexerReviewOf(grant, textOf(&sidecar.EnclaveMailboxPlan{Revoke: true})); err == nil {
		t.Error("a withdrawal is taken for a grant")
	}
}

func TestMailDeskIndexerRefusals(t *testing.T) {
	for _, test := range []struct {
		err     error
		code    string
		unknown bool
	}{
		{sidecar.ErrEnclaveSettingsConflict, SidecarMailErrorIndexerChanged, false},
		{sidecar.ErrEnclaveKeeperUnavailable, SidecarMailErrorIndexerKeeper, false},
		// done here, and not everywhere yet: no refusal
		{sidecar.ErrEnclaveSharePending, SidecarMailErrorIndexerPending, true},
		{sidecar.ErrEnclaveWithdrawalPending, SidecarMailErrorIndexerPending, true},
		{sidecar.ErrEnclaveRemovalPending, SidecarMailErrorIndexerPending, true},
	} {
		var refusal *sidecarMailRefusal
		if !errors.As(sidecarEnclaveRefusalOf(test.err), &refusal) || refusal.code != test.code || refusal.unknown != test.unknown {
			t.Errorf("%v is %+v", test.err, refusal)
		}
	}
	if funded, err := sidecarDeskReserveFunded(`{"reserve":null,"returned_nano_usd":0,"unfunded":true,"need_nano_usd":5,"available_nano_usd":1}`); err != nil || funded {
		t.Errorf("not paid for it is %t, %v", funded, err)
	}
	if _, err := sidecarDeskReservesOf(`{"available_nano_usd":1}`); err == nil {
		t.Error("a balance that says nothing of reserves says there is none")
	}
}

// A send, its check and its outcomes, as the core answers them.
func TestMailComposeOnTheCore(t *testing.T) {
	core := newTestMailSendCore(newSidecarEventDispatch(t.Context(), defaultSidecarEventSettings()), 1_049_600, 1_048_576)
	core.learnMode("plain.example", sidecar.SmtpModeData)
	core.learnMode("chunking.example", sidecar.SmtpModeBdat)
	source := newTestMailOwnerSource(t, core)
	draft := &sidecarDeskDraft{
		from: "sam@net.example", to: []string{"a@Plain.example"}, cc: []string{"b@chunking.example"}, bcc: []string{"c@new.example"}, subject: "s", text: "t",
	}
	checks, err := source.checkSend(t.Context(), draft)
	if err != nil || len(checks) != 3 {
		t.Fatalf("the check is %d domains, %v", len(checks), err)
	}
	for i, want := range []sidecarDeskSendCheck{
		{domain: "plain.example", data: true, byteCount: 1_049_600, capByteCount: 1_048_576, prediction: sidecarDeskPredictionTooLarge, delay: core.dataDelay},
		{domain: "chunking.example", byteCount: 1_049_600, capByteCount: 1_048_576, prediction: sidecarDeskPredictionOk, delay: core.bdatDelay},
		{domain: "new.example", byteCount: 1_049_600, capByteCount: 1_048_576, prediction: sidecarDeskPredictionUnknown, delay: core.bdatDelay},
	} {
		if *checks[i] != want {
			t.Errorf("a check is %+v, want %+v", *checks[i], want)
		}
	}
	// the words of an outcome are the core's
	for _, words := range [][2]string{
		{SidecarMailOutcomeSent, SidecarSendOutcomeSent}, {SidecarMailOutcomeQueued, SidecarSendOutcomeQueued},
		{SidecarMailOutcomeDeferred, SidecarSendOutcomeDeferred}, {SidecarMailOutcomeTooLarge, SidecarSendOutcomeTooLarge},
		{SidecarMailOutcomeRefused, SidecarSendOutcomeRefused}, {SidecarMailOutcomeTlsRefused, SidecarSendOutcomeTlsRefused},
		{SidecarMailOutcomeFailed, SidecarSendOutcomeFailed}, {SidecarMailOutcomeCancelled, SidecarSendOutcomeCancelled},
		{SidecarMailOutcomeUnconfirmed, SidecarSendOutcomeUnconfirmed}, {SidecarMailOutcomeUnknown, SidecarSendOutcomeUnknown},
		{sidecarDeskPredictionOk, SidecarSendPredictionOk}, {sidecarDeskPredictionTooLarge, SidecarSendPredictionTooLarge},
		{sidecarDeskPredictionUnknown, SidecarSendPredictionUnknown},
	} {
		if words[0] != words[1] {
			t.Errorf("%q is %q to the core", words[0], words[1])
		}
	}

	sendId, err := source.sendMail(t.Context(), draft, nil)
	if err != nil {
		t.Fatal(err)
	}
	sent := core.sentDrafts[0]
	if sent.From != draft.from || sent.Subject != "s" || sent.Body != "t" || !slices.Equal(sent.recipients(), []string{"a@Plain.example", "b@chunking.example", "c@new.example"}) {
		t.Errorf("it sent %+v", sent)
	}
	id, err := sidecar.ParseId(sendId)
	if err != nil {
		t.Fatal(err)
	}
	core.write(id, &sidecar.SmtpDomainOutcome{Domain: "chunking.example", Outcome: sidecar.SmtpOutcomeSent, TlsLevel: 4})
	core.write(id, &sidecar.SmtpDomainOutcome{Domain: "new.example", Outcome: sidecar.SmtpOutcomeRefused, ReplyCode: 550})
	outcomes, err := source.readOutcomes(t.Context(), strings.ToUpper(sendId))
	if err != nil || len(outcomes) != 3 {
		t.Fatalf("it came to %d domains, %v", len(outcomes), err)
	}
	if *outcomes[0] != (sidecarDeskOutcome{domain: "plain.example", outcome: SidecarMailOutcomeQueued}) ||
		*outcomes[1] != (sidecarDeskOutcome{domain: "chunking.example", outcome: SidecarMailOutcomeSent, readable: true}) ||
		*outcomes[2] != (sidecarDeskOutcome{domain: "new.example", outcome: SidecarMailOutcomeRefused, replyCode: 550}) {
		t.Errorf("it came to %+v, %+v, %+v", *outcomes[0], *outcomes[1], *outcomes[2])
	}
	if _, err := source.readOutcomes(t.Context(), "none"); sidecarMailErrorIdOf(err) != sidecarMailErrorInvalid {
		t.Errorf("no send is %v", err)
	}
	// a mail server that only couldn't be authenticated may be allowed, and no other refused one
	core.write(id, &sidecar.SmtpDomainOutcome{Domain: "chunking.example", Outcome: sidecar.SmtpOutcomeTlsRefused, TlsLevel: sidecar.SmtpTlsLevelUnauthenticated})
	core.write(id, &sidecar.SmtpDomainOutcome{Domain: "new.example", Outcome: sidecar.SmtpOutcomeTlsRefused})
	outcomes, err = source.readOutcomes(t.Context(), sendId)
	if err != nil || len(outcomes) != 3 ||
		*outcomes[1] != (sidecarDeskOutcome{domain: "chunking.example", outcome: SidecarMailOutcomeTlsRefused, allowable: true}) ||
		*outcomes[2] != (sidecarDeskOutcome{domain: "new.example", outcome: SidecarMailOutcomeTlsRefused}) {
		t.Errorf("refused at their mail servers it came to %+v, %v", outcomes, err)
	}
	// with no approval to tell of, none waits
	if source.withdrawApproval(sidecar.NewId().String()) {
		t.Error("an approval was withdrawn")
	}
}
