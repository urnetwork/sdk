//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// The screen a message is written on, and an app whose fields run ahead of it:
// each edit is in the app's field before the controller hears of it.
type testMailCompose struct {
	*SidecarMailComposeViewController
	t      *testing.T
	post   *testMailPost
	desk   *sidecarMailDesk
	outbox *sidecarMailOutbox
	app    *sidecarTestApp[SidecarMailComposeSnapshot]

	// what each field of the app shows, and the number of its last edit
	fields  [sidecarMailFieldCount]string
	numbers [sidecarMailFieldCount]int64
	// the bytes of the texts that crossed to the app
	givenByteCount int
}

func newTestMailCompose(t *testing.T, ctx context.Context, post *testMailPost) *testMailCompose {
	outbox := newSidecarMailOutbox(ctx, post, defaultSidecarMailOutboxSettings())
	outbox.attach(post)
	return newTestMailComposeOn(t, ctx, post, newSidecarMailDesk(ctx, post, defaultSidecarMailDeskSettings()), outbox)
}

func newTestMailComposeOn(t *testing.T, ctx context.Context, post *testMailPost, desk *sidecarMailDesk, outbox *sidecarMailOutbox) *testMailCompose {
	return newTestMailComposeFrom(t, ctx, post, post, desk, outbox)
}

// On a source that does more than post.
func newTestMailComposeFrom(t *testing.T, ctx context.Context, source sidecarMailComposeSource, post *testMailPost, desk *sidecarMailDesk, outbox *sidecarMailOutbox) *testMailCompose {
	self := &testMailCompose{
		SidecarMailComposeViewController: newSidecarMailComposeViewController(ctx, source, desk, outbox, defaultSidecarMailComposeSettings()),
		t:                                t,
		post:                             post,
		desk:                             desk,
		outbox:                           outbox,
	}
	self.app = &sidecarTestApp[SidecarMailComposeSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarMailComposeSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarMailComposeSnapshot) {
			if snapshot.State != SidecarMailComposeStateForm {
				return
			}
			for field, text := range []*SidecarMailField{snapshot.To.Typed, snapshot.Cc.Typed, snapshot.Bcc.Typed, snapshot.Subject, snapshot.Text} {
				self.givenByteCount += len(text.Text)
				if text.Given && text.Number == self.numbers[field] {
					self.fields[field] = text.Text
				}
			}
		},
	}
	self.AddListener(self)
	return self
}

func (self *testMailCompose) MailComposeChanged() {
	self.app.changed()
}

// Runs calls and gives the screen a moment, shorter than the typing's rest.
func (self *testMailCompose) act(calls ...func()) *SidecarMailComposeSnapshot {
	for _, call := range calls {
		call()
	}
	time.Sleep(200 * time.Millisecond)
	synctest.Wait()
	return self.app.read()
}

// Lets the typing rest.
func (self *testMailCompose) rest() *SidecarMailComposeSnapshot {
	return self.act(sidecarViewSettle)
}

func (self *testMailCompose) typeIn(field int, text string) func() {
	return func() {
		self.fields[field] = text
		self.numbers[field] += 1
		number := self.numbers[field]
		switch field {
		case sidecarMailFieldSubject:
			self.SetSubject(text, number)
		case sidecarMailFieldText:
			self.SetText(text, number)
		default:
			self.SetRecipientText([]string{SidecarMailRecipientsTo, SidecarMailRecipientsCc, SidecarMailRecipientsBcc}[field], text, number)
		}
	}
}

func (self *testMailCompose) takeChecks() []*sidecarDeskDraft {
	self.post.lock.Lock()
	defer self.post.lock.Unlock()
	checks := self.post.checks
	self.post.checks = nil
	return checks
}

func (self *testMailCompose) checkFields(what string, want ...string) {
	self.t.Helper()
	for field, text := range want {
		if self.fields[field] != text {
			self.t.Errorf("%s: field %d has %q, want %q", what, field, self.fields[field], text)
		}
	}
}

func testMailEntered(field *SidecarMailRecipientField) string {
	texts := []string{}
	for _, recipient := range field.Entered.getAll() {
		text := recipient.Address
		if recipient.Bad {
			text += "!"
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, " ")
}

func testMailLines(lines *SidecarMailSendLineList) string {
	texts := []string{}
	for _, line := range lines.getAll() {
		text := line.Domain + " " + line.Kind
		if line.Cap != nil {
			text += fmt.Sprintf(" %d %s of %d %s", line.Size.Tenths, line.Size.Unit, line.Cap.Tenths, line.Cap.Unit)
		} else if line.Size != nil {
			text += fmt.Sprintf(" %d %s", line.Size.Tenths, line.Size.Unit)
		} else {
			text += fmt.Sprintf(" %d h %d min", line.DelayHourCount, line.DelayMinuteCount)
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, ", ")
}

func testMailTooLarge(domain string) []*sidecarDeskSendCheck {
	return []*sidecarDeskSendCheck{{domain: domain, data: true, byteCount: 1_049_600, capByteCount: 1_048_576, prediction: sidecarDeskPredictionTooLarge}}
}

const testMailTooLargeLine = "plain.example too_large 11 megabyte of 10 megabyte"

// A new message that could be sent as it is, not checked yet.
func newTestMailWritten(t *testing.T, ctx context.Context) *testMailCompose {
	post := newTestMailPost()
	post.book = testMailOwnBook(testMailSam)
	compose := newTestMailCompose(t, ctx, post)
	compose.act(compose.Start, func() { compose.Write("") })
	compose.act(compose.typeIn(sidecarMailFieldTo, "someone@plain.example,"), compose.typeIn(sidecarMailFieldSubject, "s"), compose.typeIn(sidecarMailFieldText, "t"))
	return compose
}

func testMailOwnBook(addresses ...string) *sidecarDeskBook {
	book := testMailBook()
	book.addresses = nil
	book.groups = nil
	book.people = []*sidecarDeskPerson{{memberId: "01", role: "member", me: true}}
	for _, address := range addresses {
		book.addresses = append(book.addresses, &sidecarDeskAddress{address: address, kind: sidecarDeskKindId, known: true, mine: true})
	}
	return book
}

func TestMailComposeStartsWithTheAddresses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		post.book = testMailOwnBook(testMailSam)
		post.delay = time.Second
		compose := newTestMailCompose(t, ctx, post)
		now := compose.act(compose.Start, func() { compose.Write("") }, compose.typeIn(sidecarMailFieldText, "early"))
		if now.State != SidecarMailComposeStateReading || now.Read.State != SidecarReadLoading || now.Subject != nil {
			t.Errorf("before the addresses it is %+v", now)
		}
		now = compose.act(func() { time.Sleep(time.Second) })
		if now.State != SidecarMailComposeStateForm || now.From != testMailSam || now.StartNumber != 1 || now.Kind != SidecarMailComposeNew || now.CanSend || now.CanDiscard {
			t.Errorf("it starts as %+v", now)
		}
		// nothing is written before there is a form, and the app's field shows it
		compose.checkFields("at the start", "", "", "", "", "")
		// another message is another screen
		if now = compose.act(func() { compose.Reply(testMailId(1)) }); now.Kind != SidecarMailComposeNew || now.StartNumber != 1 {
			t.Errorf("it became %+v", now)
		}
	})
}

func TestMailComposeFrom(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		const receipts = "receipts@net.example"
		post := newTestMailPost()
		post.book = testMailOwnBook(receipts, testMailSam)
		compose := newTestMailCompose(t, ctx, post)
		// the inbox it was opened from
		if now := compose.act(compose.Start, func() { compose.Write(strings.ToUpper(receipts)) }); now.From != receipts || now.Froms.Len() != 2 {
			t.Errorf("it goes out from %q of %d", now.From, now.Froms.Len())
		}
		// the person's choice stays, and only one of theirs is one
		if now := compose.act(func() { compose.SetFrom(testMailSam) }, func() { compose.SetFrom("dana@net.example") }, compose.Refresh); now.From != testMailSam {
			t.Errorf("it goes out from %q", now.From)
		}
		// with several the person says, until they have written from one
		first := newTestMailComposeOn(t, ctx, post, compose.desk, compose.outbox)
		first.act(first.Start, func() { first.Write("") })
		now := first.act(first.typeIn(sidecarMailFieldTo, "someone@plain.example,"))
		if now.From != "" || now.CanSend {
			t.Errorf("it goes out from %q", now.From)
		}
		first.act(func() { first.SetFrom(testMailSam) }, first.Send)
		second := newTestMailComposeOn(t, ctx, post, compose.desk, compose.outbox)
		if now = second.act(second.Start, func() { second.Write("") }); now.From != testMailSam {
			t.Errorf("the next goes out from %q", now.From)
		}
		// nobody to write as
		post.do(func() { post.book = testMailOwnBook() })
		none := newTestMailCompose(t, ctx, post)
		if now = none.act(none.Start, func() { none.Write("") }); now.State != SidecarMailComposeStateNoAddress {
			t.Errorf("with no address it is %s", now.State)
		}
		// whose each address is cannot be read
		post.do(func() {
			post.book = testMailOwnBook()
			post.book.unavailable = map[string]string{sidecarDeskPartPeople: "MAIL_UNAVAILABLE"}
		})
		post.tell(true)
		if now = none.rest(); now.State != SidecarMailComposeStateReading {
			t.Errorf("it is %s", now.State)
		}
		if now.Read.State != SidecarReadFailed || now.Read.ErrorId != "MAIL_UNAVAILABLE" || !now.Read.CanRetry {
			t.Errorf("it is read as %+v", now.Read)
		}
	})
}

func TestMailComposeAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailCompose(t, ctx, newTestMailPost())
		now := compose.act(compose.Start, func() { compose.Reply(testMailId(2)) })
		if now.State != SidecarMailComposeStateReading || now.Quote == nil || now.Quote.Kind != SidecarMailComposeReply || now.Quote.SenderName != "Dana" ||
			now.Quote.SenderAddress != "dana@sender.example" || now.Quote.TimeMillis == 0 {
			t.Fatalf("it waits for the app's words as %+v", now.Quote)
		}
		now = compose.act(func() { compose.SetQuoteLine("Dana wrote:") })
		if now.State != SidecarMailComposeStateForm || now.Quote != nil || testMailEntered(now.To) != "dana@sender.example" || now.From != testMailSam || now.CanDiscard {
			t.Errorf("it is %+v", now)
		}
		compose.checkFields("an answer", "", "", "", "Re: Subject", "\n\nDana wrote:\n> Still on?")
		// filled in once: another appearance reads nothing again and changes nothing
		now = compose.act(compose.typeIn(sidecarMailFieldText, "Yes.\n> Still on?"), compose.Stop, compose.Start, func() { compose.SetQuoteLine("other") })
		if reads := compose.post.takeMessageReads(); len(reads) != 1 || now.StartNumber != 1 || !now.CanDiscard {
			t.Errorf("it read %v, start %d", reads, now.StartNumber)
		}
		compose.checkFields("shown again", "", "", "", "Re: Subject", "Yes.\n> Still on?")
	})
}

// An answer to a category's mail goes out from that category's address as it is
// now, and from no other, which would say who the person is; none is written for a
// category that was paused or deleted for good. A message sent on goes out from
// where it landed, but never from there.
func TestMailComposeOfACategorysMail(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		const receipts = "receipts@net.example"
		post := newTestMailPost()
		post.book = testMailOwnBook(receipts, testMailSam)
		post.change(1, func(mail *sidecarDeskMail) {
			mail.address, mail.burnerLabel = "shop@otter-52.net.example", "otter-52"
		})
		post.change(0, func(mail *sidecarDeskMail) { mail.address = receipts })
		post.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
			return &sidecarDeskMessage{mail: mail, text: "Sale", replyFrom: mail.address}
		}
		category := &sidecarDeskCategory{label: "otter-52", state: sidecarDeskCategoryPaused, currentAddress: "shop@otter-52.net.example"}
		post.book.categories = []*sidecarDeskCategory{category}
		for state, want := range map[string]string{sidecarDeskCategoryPaused: SidecarMailComposeStateCategoryPaused, sidecarDeskCategoryBurned: SidecarMailComposeStateCategoryEnded} {
			category.state = state
			blocked := newTestMailCompose(t, ctx, post)
			now := blocked.act(blocked.Start, func() { blocked.Reply(testMailId(2)) }, func() { blocked.SetQuoteLine("l") }, blocked.typeIn(sidecarMailFieldSubject, "s"), blocked.Send)
			if now.State != want || now.Quote != nil || post.sending() != 0 {
				t.Errorf("an answer of a %s one is %+v", state, now)
			}
			blocked.act(blocked.Close)
			if len(blocked.outbox.current().sends) != 0 {
				t.Error("it was kept")
			}
		}
		category.state = sidecarDeskCategoryLive
		answer := newTestMailCompose(t, ctx, post)
		now := answer.act(answer.Start, func() { answer.Reply(testMailId(2)) }, func() { answer.SetQuoteLine("l") })
		if now.State != SidecarMailComposeStateForm || !now.FromCategory || now.From != "shop@otter-52.net.example" || strings.Join(now.Froms.getAll(), " ") != now.From {
			t.Fatalf("an answer is %+v", now)
		}
		now = answer.act(func() { answer.SetFrom(receipts) }, answer.typeIn(sidecarMailFieldTo, "someone@plain.example"))
		if now.From != "shop@otter-52.net.example" {
			t.Errorf("it goes out from %s", now.From)
		}
		// the category got another address, which it writes from since
		renamed := *post.book
		renamed.categories = []*sidecarDeskCategory{{
			label: "heron-11", state: sidecarDeskCategoryLive, currentAddress: "shop@heron-11.net.example",
			history: []*sidecarDeskCategoryAddress{{label: "otter-52", address: "shop@otter-52.net.example"}, {label: "heron-11", address: "shop@heron-11.net.example", current: true}},
		}}
		post.do(func() { post.book = &renamed })
		if now = answer.act(func() { post.tell(true) }); now.From != "shop@heron-11.net.example" || !now.FromCategory {
			t.Errorf("after it changed its address it goes out from %s", now.From)
		}
		answer.act(answer.Send)
		if sent := post.answer(t, nil).draft; !sent.category || sent.from != "shop@heron-11.net.example" {
			t.Errorf("what is sent is %+v", sent)
		}
		for id, from := range map[int]string{2: "", 3: receipts} {
			forward := newTestMailCompose(t, ctx, post)
			now = forward.act(forward.Start, func() { forward.Forward(testMailId(id)) }, func() { forward.SetQuoteLine("Forwarded") })
			if now.State != SidecarMailComposeStateForm || now.From != from || testMailEntered(now.To) != "" || now.Kind != SidecarMailComposeForward {
				t.Errorf("%d sent on is %+v", id, now)
			}
			forward.checkFields("sent on", "", "", "", "Fwd: Subject")
		}
	})
}

// The message may be here before the book that says how its category stands: the answer waits for
// it, so none is written that a paused category doesn't send. Where the book can't be read, the
// core judges the answer.
func TestMailComposeOfACategorysMailWaitsForTheBook(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		for _, bookErr := range []error{nil, &sidecarReadError{id: "MAIL_UNAVAILABLE"}} {
			post := newTestMailPost()
			post.book = testMailOwnBook(testMailSam)
			post.book.categories = []*sidecarDeskCategory{{label: "otter-52", state: sidecarDeskCategoryPaused, currentAddress: "shop@otter-52.net.example"}}
			post.change(1, func(mail *sidecarDeskMail) {
				mail.address, mail.burnerLabel = "shop@otter-52.net.example", "otter-52"
			})
			post.bookErr, post.delay = bookErr, time.Second
			answer := newTestMailCompose(t, ctx, post)
			answer.act(answer.Start)
			post.do(func() { post.delay = 0 })
			now := answer.act(func() { answer.Reply(testMailId(2)) })
			if now.State != SidecarMailComposeStateReading || now.Quote == nil {
				t.Errorf("it doesn't ask for the app's words: %+v", now)
			}
			now = answer.act(func() { answer.SetQuoteLine("l") })
			if now.State != SidecarMailComposeStateReading || now.Read.State != SidecarReadLoading || now.Quote != nil {
				t.Errorf("before the book it is %+v, read as %+v", now, now.Read)
			}
			want := SidecarMailComposeStateCategoryPaused
			if bookErr != nil {
				want = SidecarMailComposeStateForm
			}
			if now = answer.act(func() { time.Sleep(time.Second) }); now.State != want {
				t.Errorf("with the book's error %v it is %+v", bookErr, now)
			}
		}
	})
}

func TestMailComposeOfAMessageThatIsNotHere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		gone := newTestMailCompose(t, ctx, post)
		if now := gone.act(gone.Start, func() { gone.Reply(testMailId(9)) }); now.State != SidecarMailComposeStateGone {
			t.Errorf("it is %s", now.State)
		}
		post.do(func() { post.mailErr = &sidecarReadError{id: SidecarMailErrorNoMail} })
		waits := newTestMailCompose(t, ctx, post)
		now := waits.act(waits.Start, func() { waits.Reply(testMailId(2)) })
		if now.State != SidecarMailComposeStateReading || now.Read.State != SidecarReadFailed || now.Read.ErrorId != SidecarMailErrorNoMail {
			t.Errorf("one that cannot be read is %+v", now.Read)
		}
		// the mail attached: what could not be read is read at once
		post.do(func() { post.mailErr = nil })
		if now = waits.act(func() { post.tell(true) }); now.Quote == nil {
			t.Errorf("after it is there it is %+v", now)
		}
		// with its files, which nothing here can copy: it says so, and does not go without a word
		post.do(func() {
			post.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
				return &sidecarDeskMessage{mail: mail, files: []*SidecarMailFile{{Name: "a.pdf"}}}
			}
		})
		files := newTestMailCompose(t, ctx, post)
		if now = files.act(files.Start, func() { files.Forward(testMailId(2)) }, func() { files.SetQuoteLine("Forwarded") }, files.typeIn(sidecarMailFieldTo, "someone@plain.example")); testMailAttached(now) != "a.pdf missing" || now.CanSend {
			t.Errorf("its files are %q, can send %t", testMailAttached(now), now.CanSend)
		}
	})
}

// The app's fields end as the controller has them, whatever crossed meanwhile.
func TestMailComposeFieldsAgree(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		now := compose.act()
		if testMailEntered(now.To) != "someone@plain.example" {
			t.Errorf("it goes to %q", testMailEntered(now.To))
		}
		compose.checkFields("an address was entered", "", "", "", "s", "t")
		// typed on before the answer came
		now = compose.act(compose.typeIn(sidecarMailFieldCc, "a@x.example, b"), compose.typeIn(sidecarMailFieldCc, "a@x.example, bo"), compose.typeIn(sidecarMailFieldCc, "a@x.example, bob"))
		if compose.checkFields("typed on", "", "bob"); testMailEntered(now.Cc) != "a@x.example" {
			t.Errorf("cc is %q", testMailEntered(now.Cc))
		}
		// an answer to an edit before the last is not put in the field
		snapshot := compose.app.read()
		compose.numbers[sidecarMailFieldCc] += 1
		compose.fields[sidecarMailFieldCc] = "bobb"
		compose.app.version = 0
		compose.app.read()
		if compose.fields[sidecarMailFieldCc] != "bobb" || snapshot.Cc.Typed.Number == compose.numbers[sidecarMailFieldCc] {
			t.Errorf("a late text took the place of %q", compose.fields[sidecarMailFieldCc])
		}
		compose.numbers[sidecarMailFieldCc] -= 1
		compose.act(compose.typeIn(sidecarMailFieldCc, "wrong"))
		if now = compose.act(func() { compose.EnterRecipients(SidecarMailRecipientsCc) }); testMailEntered(now.Cc) != "a@x.example wrong!" || now.BadCount != 1 || now.CanSend {
			t.Errorf("cc is %q, %d bad", testMailEntered(now.Cc), now.BadCount)
		}
		compose.checkFields("entered", "", "", "", "s", "t")
		now = compose.act(func() { compose.RemoveRecipient(SidecarMailRecipientsCc, "wrong") }, func() { compose.RemoveRecipient("other", "wrong") })
		if testMailEntered(now.Cc) != "a@x.example" || !now.CanSend {
			t.Errorf("cc is %q", testMailEntered(now.Cc))
		}
		// a subject is one line
		compose.act(compose.typeIn(sidecarMailFieldSubject, "a\nb"))
		compose.checkFields("pasted", "", "", "", "a b", "t")

		// a paste of addresses is read up to a bound, with room for every one that
		// a message names
		limits := compose.settings.Limits
		if limits.RecipientTextMaxCount < limits.RecipientMaxCount*(limits.AddressMaxByteCount+2) {
			t.Error("the most addresses do not fit in one paste")
		}
		compose.act(compose.typeIn(sidecarMailFieldBcc, strings.Repeat("x", limits.RecipientTextMaxCount+1)))
		if got := len(compose.fields[sidecarMailFieldBcc]); got != limits.RecipientTextMaxCount {
			t.Errorf("%d characters were read", got)
		}
		// a text past what one message holds is not taken, and says so
		most := strings.Repeat("x", limits.TextMaxCount)
		if now = compose.act(compose.typeIn(sidecarMailFieldText, most)); now.TextFull {
			t.Error("the longest text is too long")
		}
		if now = compose.act(compose.typeIn(sidecarMailFieldText, most+"y")); !now.TextFull || compose.fields[sidecarMailFieldText] != most {
			t.Errorf("one more is %d long", len(compose.fields[sidecarMailFieldText]))
		}
		if now = compose.act(compose.typeIn(sidecarMailFieldText, "short")); now.TextFull || compose.fields[sidecarMailFieldText] != "short" {
			t.Error("a short text is too long")
		}
	})
}

func TestMailComposeIsCheckedOnceTheTypingRests(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		post.book = testMailOwnBook(testMailSam)
		post.do(func() { post.checked = testMailTooLarge("plain.example") })
		compose := newTestMailCompose(t, ctx, post)
		compose.act(compose.Start, func() { compose.Write("") })
		compose.act(compose.typeIn(sidecarMailFieldText, "t"))
		if compose.rest(); len(compose.takeChecks()) != 0 {
			t.Error("a message to nobody was checked")
		}
		compose.act(compose.typeIn(sidecarMailFieldTo, "someone@plain.example"))
		compose.act(compose.typeIn(sidecarMailFieldText, "tt"))
		now := compose.act(compose.typeIn(sidecarMailFieldText, "ttt"))
		if len(compose.takeChecks()) != 0 || now.Lines.Len() != 0 {
			t.Error("it was checked while the person types")
		}
		now = compose.rest()
		if checks := compose.takeChecks(); len(checks) != 1 || checks[0].text != "ttt" || testMailLines(now.Lines) != testMailTooLargeLine {
			t.Errorf("%d checks say %q", len(checks), testMailLines(now.Lines))
		}
		// an edit that changes nothing of the message asks nothing
		if compose.act(func() { compose.EnterRecipients(SidecarMailRecipientsTo) }); len(compose.takeChecks()) != 0 {
			t.Error("the same message was checked again")
		}

		// the lines stay until the next answer, and one for an earlier message is
		// nobody's
		held := make(chan struct{})
		post.do(func() { post.checksHeld = held })
		compose.act(compose.typeIn(sidecarMailFieldText, "more"))
		compose.act(sidecarViewSettle, compose.typeIn(sidecarMailFieldText, "even more"))
		post.do(func() { post.checksHeld, post.checked = nil, nil })
		if now = compose.act(func() { close(held) }); testMailLines(now.Lines) != testMailTooLargeLine {
			t.Errorf("an earlier answer says %q", testMailLines(now.Lines))
		}
		if now = compose.rest(); now.Lines.Len() != 0 || len(compose.takeChecks()) != 2 {
			t.Errorf("the last answer says %q", testMailLines(now.Lines))
		}

		// a domain that was taken out says nothing
		post.do(func() { post.checked = testMailTooLarge("plain.example") })
		compose.act(compose.typeIn(sidecarMailFieldText, "t"))
		compose.rest()
		now = compose.act(compose.typeIn(sidecarMailFieldCc, "b@chunking.example,"), func() { compose.RemoveRecipient(SidecarMailRecipientsTo, "someone@plain.example") })
		if now.Lines.Len() != 0 {
			t.Errorf("it says %q", testMailLines(now.Lines))
		}
		compose.takeChecks()
		compose.act(func() { compose.RemoveRecipient(SidecarMailRecipientsCc, "b@chunking.example") })
		if compose.rest(); len(compose.takeChecks()) != 0 {
			t.Error("a message to nobody was checked")
		}
	})
}

func TestMailComposeCheckThatFailed(t *testing.T) {
	for errorId, refused := range map[string]bool{
		"MAIL_INVALID": true, "MAIL_REFUSED": true, "MAIL_NO_MAILBOX": true, "MAIL_NOT_CONSENTED": true, "MAIL_UNAVAILABLE": false, "": false,
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			compose := newTestMailWritten(t, ctx)
			compose.post.do(func() { compose.post.checkErr = &sidecarReadError{id: errorId} })
			now := compose.rest()
			if !now.CheckFailed || now.CheckRefused != refused || now.CheckErrorId != errorId || !now.CanSend {
				t.Errorf("%q: it is %+v", errorId, now)
			}
			compose.post.do(func() { compose.post.checkErr = nil })
			if now = compose.act(compose.CheckAgain); now.CheckFailed || len(compose.takeChecks()) != 2 {
				t.Errorf("checked again it is %+v", now)
			}
			// one that answered is not asked again
			if compose.act(compose.CheckAgain); len(compose.takeChecks()) != 0 {
				t.Error("it was checked again")
			}
		})
	}
}

func TestMailComposeHiddenChecksNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		compose.act(compose.Stop, sidecarViewSettle)
		if len(compose.takeChecks()) != 0 {
			t.Error("a hidden screen checked")
		}
		if compose.act(compose.Start); len(compose.takeChecks()) != 1 {
			t.Error("shown again it did not check")
		}
		if compose.act(compose.Stop, compose.Start); len(compose.takeChecks()) != 0 {
			t.Error("it checked the same twice")
		}
	})
}

func TestMailComposeSends(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		post := compose.post
		post.do(func() {
			post.checked = testMailTooLarge("plain.example")
			post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeQueued)
		})
		compose.rest()
		now := compose.act(compose.Send)
		if !now.Sending || !now.Locked || now.CanSend || now.CanEdit || now.CanDiscard || now.Lines.Len() != 0 {
			t.Errorf("while it is sent it is %+v", now)
		}
		if send := compose.outbox.current().sends[0]; !slices.Equal(send.outside, []string{"plain.example"}) || send.key != now.Key {
			t.Errorf("the Outbox holds %+v", send)
		}
		// nothing of it changes, nor is it sent twice
		now = compose.act(compose.typeIn(sidecarMailFieldSubject, "other"), compose.typeIn(sidecarMailFieldText, "other"), func() { compose.SetFrom("other@net.example") },
			func() { compose.RemoveRecipient(SidecarMailRecipientsTo, "someone@plain.example") }, compose.Send, compose.Discard)
		compose.checkFields("locked", "", "", "", "s", "t")
		if testMailEntered(now.To) != "someone@plain.example" || post.sending() != 1 {
			t.Errorf("it is sent %d times", post.sending())
		}
		compose.takeChecks()
		posted := post.answer(t, nil)
		if posted.pending != nil {
			t.Error("an approval would have sent it")
		}
		now = compose.act()
		if now.State != SidecarMailComposeStateSent || now.Sent.State != SidecarMailOutboxOnWay || now.Sent.Domains.Len() != 1 || now.Sent.Inside.Len() != 0 ||
			now.Sent.Domains.Get(0).Recipients.Get(0) != "someone@plain.example" || now.Text != nil || now.Sent.Read.State != SidecarReadContent {
			t.Errorf("sent it is %+v", now.Sent)
		}
		// nothing more is checked or kept of it
		if compose.act(compose.Close, sidecarViewSettle); len(compose.takeChecks()) != 0 || len(compose.outbox.current().sends) != 1 {
			t.Error("it was checked or kept again")
		}
	})
}

func TestMailComposeComesBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		post := compose.post
		// the typing has not rested as the person sends it
		compose.act(compose.Send)
		if compose.rest(); len(compose.takeChecks()) != 0 {
			t.Error("a message on its way was checked")
		}
		post.answer(t, &sidecarMailRefusal{code: "MAIL_INVALID"})
		now := compose.act()
		if !now.Refused || now.ErrorId != "MAIL_INVALID" || now.MaybeSent || now.Locked || !now.CanSend || len(compose.takeChecks()) != 1 {
			t.Errorf("refused it is %+v", now)
		}
		// why stands until it is another message
		if now = compose.act(compose.typeIn(sidecarMailFieldText, "other")); now.Refused || now.ErrorId != "" {
			t.Errorf("changed it is %+v", now)
		}
		// the computer was busy: surely not sent, and Send as it is may go
		compose.act(compose.Send)
		post.answer(t, &sidecarMailRefusal{code: "MAIL_BUSY"})
		if now = compose.act(); !now.Refused || now.ErrorId != "MAIL_BUSY" || now.MaybeSent || now.Locked || !now.CanSend {
			t.Errorf("busy it is %+v", now)
		}
		compose.act(compose.Send)
		post.answer(t, &sidecarMailRefusal{code: "MAIL_REFUSED"})
		if now = compose.act(); !now.MaybeSent || !now.Refused {
			t.Errorf("not known it is %+v", now)
		}
		// an earlier try may still have sent it
		if now = compose.act(compose.typeIn(sidecarMailFieldText, "another")); !now.MaybeSent || now.Refused {
			t.Errorf("changed again it is %+v", now)
		}
		// what is still being typed goes too, and one that is no address is shown
		now = compose.act(compose.typeIn(sidecarMailFieldBcc, "wrong"), compose.Send)
		if testMailEntered(now.Bcc) != "wrong!" || post.sending() != 0 {
			t.Errorf("bcc is %q", testMailEntered(now.Bcc))
		}
		compose.act(func() { compose.RemoveRecipient(SidecarMailRecipientsBcc, "wrong") }, compose.typeIn(sidecarMailFieldBcc, "b@chunking.example"), compose.Send)
		if posted := post.answer(t, nil); !slices.Equal(posted.draft.bcc, []string{"b@chunking.example"}) {
			t.Errorf("bcc was %q", posted.draft.bcc)
		}
	})
}

// B12 and QD-2011: an approval sends a message by itself only where the person
// chose that on this device before they pressed Send (owner, 2026-12-22).
// Otherwise they press Send again.
func TestMailComposeWaitsForAnApproval(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		post := compose.post
		waits := &sidecarMailRefusal{approvalId: "approval"}
		compose.act(compose.Send)
		if posted := post.answer(t, waits); posted.pending != nil {
			t.Error("the approval would send it")
		}
		now := compose.act(compose.typeIn(sidecarMailFieldText, "other"))
		if !now.OffersSendWhenApproved || now.SendWhenApproved {
			t.Error("the choice is not offered, or on before anybody made it")
		}
		if !now.Waiting || !now.Locked || !now.CanSend || !now.CanEdit || now.OnApproval || !now.CanDiscard {
			t.Errorf("it waits as %+v", now)
		}
		compose.checkFields("it waits", "", "", "", "s", "t")
		compose.act(compose.Send)
		if posted := post.answer(t, waits); posted.draft.text != "t" {
			t.Errorf("the second press sent %q", posted.draft.text)
		}
		now = compose.act(compose.Edit)
		if now.Waiting || now.Locked || now.CanEdit {
			t.Errorf("after Edit it is %+v", now)
		}
		// with the person's choice
		now = compose.act(compose.typeIn(sidecarMailFieldText, "other"), func() { compose.SetSendWhenApproved(true) })
		if !now.SendWhenApproved {
			t.Error("the choice does not show")
		}
		compose.act(compose.Send)
		posted := testMailHeld(post, &post.sends)[0]
		now = compose.act(func() { posted.pending("approval") })
		if !now.OnApproval || !now.Locked || now.CanSend || !now.CanEdit || now.CanDiscard || posted.draft.text != "other" {
			t.Errorf("the approval sends it as %+v", now)
		}
		now = compose.act(compose.Edit)
		if withdrawn := strings.Join(testMailHeld(post, &post.withdrawn), " "); withdrawn != "approval" || now.Locked {
			t.Errorf("Edit withdrew %q", withdrawn)
		}
		// the same message all along
		if sends := compose.outbox.current().sends; len(sends) != 1 || sends[0].key != now.Key {
			t.Errorf("the Outbox holds %d", len(sends))
		}
		// taken back in the moment before Send
		compose.act(func() {
			compose.SetSendWhenApproved(false)
			compose.Send()
		})
		if posted = testMailHeld(post, &post.sends)[1]; posted.pending != nil {
			t.Error("the approval would send it after the person took the choice back")
		}
	})
}

func TestMailComposeKeepsWhatWasWritten(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		post, outbox := compose.post, compose.outbox
		open := func(start func(next *testMailCompose)) (*testMailCompose, *SidecarMailComposeSnapshot) {
			next := newTestMailComposeOn(t, ctx, post, compose.desk, outbox)
			next.act(next.Start, func() { start(next) })
			return next, next.act(func() { next.SetQuoteLine("Dana wrote:") })
		}
		// nothing nobody wrote a word of is kept
		empty, _ := open(func(next *testMailCompose) { next.Write("") })
		empty.act(empty.Close)
		answer, _ := open(func(next *testMailCompose) { next.Reply(testMailId(2)) })
		if answer.act(answer.Close); len(outbox.current().sends) != 0 {
			t.Fatal("an empty message was kept")
		}

		now := compose.act(compose.typeIn(sidecarMailFieldCc, "b@chunking.example"), compose.Close)
		sends := outbox.current().sends
		if len(sends) != 1 || sends[0].key != now.Key || sends[0].state() != SidecarMailOutboxDraft || sends[0].form.cc.text() != "b@chunking.example|" {
			t.Fatalf("it holds %+v", sends)
		}
		// written on where it was left, by its key, as after a Sidecar that closed
		kept, now := open(func(next *testMailCompose) { next.Continue(sends[0].key) })
		if now.State != SidecarMailComposeStateForm || now.From != testMailSam || testMailEntered(now.Cc) != "b@chunking.example" || now.Key != sends[0].key || !now.CanDiscard {
			t.Errorf("kept it is %+v", now)
		}
		kept.checkFields("kept", "", "", "", "s", "t")
		kept.act(kept.typeIn(sidecarMailFieldText, "more"), kept.Close)
		if sends = outbox.current().sends; len(sends) != 1 || sends[0].form.text != "more" {
			t.Errorf("it holds %+v", sends)
		}
		// one the person emptied is gone
		emptied, _ := open(func(next *testMailCompose) { next.Continue(sends[0].key) })
		emptied.act(func() { emptied.RemoveRecipient(SidecarMailRecipientsTo, "someone@plain.example") }, func() { emptied.RemoveRecipient(SidecarMailRecipientsCc, "b@chunking.example") },
			emptied.typeIn(sidecarMailFieldSubject, ""), emptied.typeIn(sidecarMailFieldText, ""), emptied.Close)
		if len(outbox.current().sends) != 0 {
			t.Errorf("it holds %+v", outbox.current().sends[0].form)
		}
		// one the Outbox does not hold is gone, until it does: a screen that closes
		// as this one opens keeps it a moment later
		late, now := open(func(next *testMailCompose) { next.Continue("late") })
		if now.State != SidecarMailComposeStateGone {
			t.Errorf("it is %s", now.State)
		}
		form := testMailWritten("late")
		if now = late.act(func() { outbox.save(&sidecarMailSend{key: "late", kind: SidecarMailComposeReply, form: form}) }); now.State != SidecarMailComposeStateForm || now.Kind != SidecarMailComposeReply {
			t.Errorf("it is %+v", now)
		}
		// thrown away, nothing is kept
		if late.act(late.typeIn(sidecarMailFieldText, "x"), late.Discard, late.Close); len(outbox.current().sends) != 0 {
			t.Error("a message thrown away was kept")
		}
	})
}

func TestMailComposeShowsWhatBecameOfOne(t *testing.T) {
	outcomes := func(domains ...*sidecarDeskOutcome) []*sidecarDeskOutcome { return domains }
	for name, vector := range map[string]struct {
		to       string
		outcomes []*sidecarDeskOutcome
		err      error
		check    func(sent *SidecarMailSent) bool
	}{
		"one inside": {testMailFamily, nil, nil, func(sent *SidecarMailSent) bool {
			return sent.State == SidecarMailOutboxSent && sent.Domains.Len() == 0 && sent.Inside.Len() == 1 && sent.InsideDelivered
		}},
		// the core took it for at least one of them
		"two inside": {testMailFamily + ",dana@net.example", nil, nil, func(sent *SidecarMailSent) bool {
			return sent.Inside.Len() == 2 && !sent.InsideDelivered
		}},
		"one of each": {testMailFamily + ",a@Plain.example", outcomes(&sidecarDeskOutcome{domain: "plain.example", outcome: SidecarMailOutcomeSent, readable: true}), nil,
			func(sent *SidecarMailSent) bool {
				return sent.Inside.Len() == 1 && !sent.InsideDelivered && sent.Domains.Get(0).Recipients.Get(0) == "a@Plain.example" && sent.Domains.Get(0).Readable
			}},
		"too large": {"a@plain.example", outcomes(&sidecarDeskOutcome{domain: "plain.example", outcome: SidecarMailOutcomeTooLarge, byteCount: 1_049_600, capByteCount: 1_048_576}), nil,
			func(sent *SidecarMailSent) bool {
				return sent.State == SidecarMailOutboxProblem && sent.Domains.Get(0).Size.Tenths == 11 && sent.Domains.Get(0).Cap.Tenths == 10
			}},
		// its numbers are not known
		"too large plainly": {"a@plain.example", outcomes(&sidecarDeskOutcome{domain: "plain.example", outcome: SidecarMailOutcomeTooLarge}), nil,
			func(sent *SidecarMailSent) bool {
				return sent.Domains.Get(0).Size == nil && sent.Domains.Get(0).Cap == nil
			}},
		"refused": {"a@plain.example", outcomes(&sidecarDeskOutcome{domain: "plain.example", outcome: SidecarMailOutcomeRefused, replyCode: 550, readable: true}), nil,
			func(sent *SidecarMailSent) bool {
				return sent.Domains.Get(0).ReplyCode == 550 && !sent.Domains.Get(0).Readable
			}},
		"not read": {"a@plain.example", nil, &sidecarReadError{id: "MAIL_UNAVAILABLE"}, func(sent *SidecarMailSent) bool {
			return sent.State == SidecarMailOutboxOnWay && sent.Read.State == SidecarReadFailed && sent.Read.ErrorId == "MAIL_UNAVAILABLE" && sent.Domains.Len() == 0 && sent.Inside.Len() == 0
		}},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			post := newTestMailPost()
			post.outcomes["SEND-1"], post.outcomesErr = vector.outcomes, vector.err
			compose := newTestMailCompose(t, ctx, post)
			compose.act(compose.Start, func() { compose.Write(testMailSam) })
			compose.act(compose.typeIn(sidecarMailFieldTo, vector.to), compose.Send)
			post.answer(t, nil)
			now := compose.act()
			if now.Sent == nil || !vector.check(now.Sent) {
				t.Errorf("%s: it is %s", name, sidecarTestJson(t, now.Sent))
			}
			if vector.err != nil {
				post.do(func() { post.outcomesErr, post.outcomes["SEND-1"] = nil, testMailOutcome(SidecarMailOutcomeSent) })
				if now = compose.act(compose.RetryOutcomes); now.Sent.State != SidecarMailOutboxSent {
					t.Errorf("read again it is %+v", now.Sent)
				}
			}
		})
	}
}

// A member with no computer that sends hears so before they write, and takes back
// what waits, unless a computer was sooner.
func TestMailComposeTakesBackWhatWaits(t *testing.T) {
	for _, lost := range []bool{false, true} {
		testMailComposeTakesBackWhatWaits(t, lost)
	}
}

func testMailComposeTakesBackWhatWaits(t *testing.T, lost bool) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		post.sender = sidecarMailSenderNone
		post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeQueued)
		compose := newTestMailCompose(t, ctx, post)
		if now := compose.act(compose.Start, func() { compose.Write(testMailSam) }); !now.NeedsComputer {
			t.Errorf("before writing it is %+v", now)
		}
		if now := compose.act(compose.CancelSend); len(post.cancels) != 0 || now.Sent != nil {
			t.Errorf("an unsent message was taken back: %v", post.cancels)
		}
		compose.act(compose.typeIn(sidecarMailFieldTo, "a@plain.example"), compose.Send)
		post.answer(t, nil)
		if now := compose.act(); now.Sent == nil || !now.Sent.CanCancel || now.Sent.CanRemove || now.Sent.State != SidecarMailOutboxOnWay ||
			now.Sent.Domains.Get(0).Outcome != SidecarMailOutcomeQueuedNeedsComputer {
			t.Fatalf("while it waits it is %s", sidecarTestJson(t, now.Sent))
		}

		// a computer was sooner
		post.do(func() {
			post.cancelErr = &sidecarReadError{id: "MAIL_NOT_WAITING"}
			post.cancelHeld = make(chan struct{})
		})
		if now := compose.act(compose.CancelSend, compose.CancelSend); !now.Sent.Cancelling || now.Sent.CanCancel || now.Sent.CanRemove || len(post.cancels) != 1 {
			t.Errorf("while it is taken back it is %s, asked %v", sidecarTestJson(t, now.Sent), post.cancels)
		}
		close(post.cancelHeld)
		if now := compose.act(); now.Sent.Cancelling || now.Sent.CancelErrorId != "MAIL_NOT_WAITING" || !now.Sent.CanCancel {
			t.Errorf("not taken back it is %s", sidecarTestJson(t, now.Sent))
		}

		post.do(func() {
			post.cancelErr, post.cancelHeld, post.cancelled = nil, nil, testMailOutcome(SidecarMailOutcomeCancelled)
			if lost {
				// it was taken back, and the answer to that never came
				post.cancelErr, post.outcomes["SEND-1"] = &sidecarReadError{id: sidecarMailCodeUnavailable}, post.cancelled
			}
		})
		if now := compose.act(compose.CancelSend); now.Sent.State != SidecarMailOutboxCancelled || now.Sent.CanCancel || !now.Sent.CanRemove || now.Sent.CancelErrorId != "" {
			t.Errorf("taken back it is %s", sidecarTestJson(t, now.Sent))
		}
	})
}

// A domain that never said whether it took a message is no failure, and nothing sends
// it again but the person: a message of its own, to that domain's recipients alone,
// that says it could arrive twice until it went.
func TestMailComposeSendsAgainOnlyWhatWasNeverConfirmed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		post.outcomes["SEND-1"] = []*sidecarDeskOutcome{{domain: "plain.example", outcome: SidecarMailOutcomeUnconfirmed}, {domain: "chunking.example", outcome: SidecarMailOutcomeSent}}
		compose := newTestMailCompose(t, ctx, post)
		compose.act(compose.Start, func() { compose.Write(testMailSam) })
		if now := compose.act(compose.SendAgain); now.Again || now.StartNumber != 1 {
			t.Errorf("a message that did not go is written again: %+v", now)
		}
		compose.act(compose.typeIn(sidecarMailFieldTo, testMailFamily+",a@Plain.example,"), compose.typeIn(sidecarMailFieldCc, "c@chunking.example,"),
			compose.typeIn(sidecarMailFieldBcc, "b@plain.example,"), compose.typeIn(sidecarMailFieldSubject, "s"), compose.typeIn(sidecarMailFieldText, "t"), compose.Send)
		post.answer(t, nil)
		sent := compose.act()
		if sent.Sent == nil || sent.Sent.State != SidecarMailOutboxUnconfirmed || !sent.Sent.CanSendAgain || !sent.Sent.CanRemove || sent.Sent.CanCancel ||
			sent.Sent.Domains.Get(0).Outcome != SidecarMailOutcomeUnconfirmed {
			t.Fatalf("it is %s", sidecarTestJson(t, sent.Sent))
		}
		if compose.rest(); post.sending() != 0 {
			t.Error("it was sent again by itself")
		}

		// also on a screen that never showed it as a form
		opened := newTestMailComposeOn(t, ctx, post, compose.desk, compose.outbox)
		opened.act(opened.Start, func() { opened.Continue(sent.Key) })
		for name, screen := range map[string]*testMailCompose{"where it was written": compose, "opened from the Outbox": opened} {
			screen.takeChecks()
			now := screen.act(screen.SendAgain, screen.SendAgain)
			if now.State != SidecarMailComposeStateForm || now.Key == sent.Key || !now.Again || !now.MaybeSent || !now.CanSend || !now.CanDiscard || now.From != testMailSam ||
				testMailEntered(now.To) != "a@Plain.example" || testMailEntered(now.Cc) != "" || testMailEntered(now.Bcc) != "b@plain.example" {
				t.Fatalf("%s: written again it is %s", name, sidecarTestJson(t, now))
			}
			screen.checkFields(name, "", "", "", "s", "t")
			if checks := screen.takeChecks(); len(checks) != 1 || checks[0].key != now.Key || post.sending() != 0 {
				t.Errorf("%s: %d checks, %d sends", name, len(checks), post.sending())
			}
		}

		// left as it is, it stays, and says so when it is opened again
		again := opened.app.read()
		opened.act(opened.Close)
		if sends := compose.outbox.current().sends; len(sends) != 2 || sends[0].key != again.Key || sends[0].state() != SidecarMailOutboxMaybeSent ||
			sends[1].state() != SidecarMailOutboxUnconfirmed {
			t.Fatalf("the Outbox holds %+v", sends)
		}
		opened = newTestMailComposeOn(t, ctx, post, compose.desk, compose.outbox)
		if now := opened.act(opened.Start, func() { opened.Continue(again.Key) }); !now.Again || !now.MaybeSent {
			t.Errorf("opened again it is %+v", now)
		}
		opened.act(opened.typeIn(sidecarMailFieldText, "more"), opened.Send)
		post.answer(t, &sidecarMailRefusal{code: "MAIL_INVALID"})
		if now := opened.act(); !now.Again || !now.Refused {
			t.Errorf("refused it is %+v", now)
		}
		// a try that may have gone itself is what the person looks for first
		opened.act(opened.Send)
		post.answer(t, &sidecarMailRefusal{code: "MAIL_REFUSED"})
		if now := opened.act(); now.Again || !now.MaybeSent || !now.Refused {
			t.Errorf("not known it is %+v", now)
		}
		opened.act(opened.Send)
		if posted := post.answer(t, nil); posted.draft.key != again.Key || !slices.Equal(posted.draft.to, []string{"a@Plain.example"}) || len(posted.draft.cc) != 0 || posted.draft.text != "more" {
			t.Errorf("sent is %+v", posted.draft)
		}
		post.do(func() { post.outcomes["SEND-4"] = testMailOutcome(SidecarMailOutcomeSent) })
		post.sendChanged("SEND-4")
		if now := opened.act(); now.State != SidecarMailComposeStateSent || now.Again || now.Sent.State != SidecarMailOutboxSent || now.Sent.CanSendAgain {
			t.Errorf("sent it is %s", sidecarTestJson(t, now))
		}
	})
}

// A message that a domain's mail server kept from going, for it couldn't be authenticated: once the person allowed the
// domain they write to its people alone, and nobody is told that they may have it already.
func TestMailComposeWritesAgainToADomainThatWasAllowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		post.outcomes["SEND-1"] = []*sidecarDeskOutcome{
			{domain: "plain.example", outcome: SidecarMailOutcomeTlsRefused, allowable: true}, {domain: "chunking.example", outcome: SidecarMailOutcomeTlsRefused},
		}
		compose := newTestMailCompose(t, ctx, post)
		compose.act(compose.Start, func() { compose.Write(testMailSam) })
		compose.act(compose.typeIn(sidecarMailFieldTo, "a@Plain.example,"), compose.typeIn(sidecarMailFieldCc, "c@chunking.example,"),
			compose.typeIn(sidecarMailFieldSubject, "s"), compose.typeIn(sidecarMailFieldText, "t"), compose.Send)
		post.answer(t, nil)
		sent := compose.act()
		if sent.Sent == nil || sent.Sent.State != SidecarMailOutboxProblem || sent.Sent.CanSendAgain ||
			!sent.Sent.Domains.Get(0).CanAllow || sent.Sent.Domains.Get(1).CanAllow {
			t.Fatalf("it is %s", sidecarTestJson(t, sent.Sent))
		}
		if now := compose.act(func() { compose.SendToAllowed("chunking.example") }); now.Key != sent.Key || now.State != SidecarMailComposeStateSent {
			t.Fatalf("a domain that nobody may allow is written to again: %+v", now)
		}
		now := compose.act(func() { compose.SendToAllowed("plain.example") })
		if now.State != SidecarMailComposeStateForm || now.Key == sent.Key || now.Again || now.MaybeSent || !now.CanSend ||
			testMailEntered(now.To) != "a@Plain.example" || testMailEntered(now.Cc) != "" {
			t.Fatalf("written again it is %s", sidecarTestJson(t, now))
		}
		compose.checkFields("written again", "", "", "", "s", "t")
	})
}

// What is written again never says that a file goes with it which the device let go.
func TestMailSendAgainNamesTheFilesThatAreGone(t *testing.T) {
	form := testMailForm("a@plain.example")
	form.files = []*sidecar.MailDraftFile{{Id: sidecar.NewId(), Name: "one.pdf"}}
	send := sidecarMailSend{stage: SidecarMailOutboxSent, form: form, outcomes: &sidecarMailOutcomes{domains: testMailOutcome(SidecarMailOutcomeUnconfirmed)}}
	if again := send.againForm(); again == nil || len(again.files) != 0 || !slices.Equal(again.missing, []string{"one.pdf"}) || len(form.files) != 1 || len(form.missing) != 0 {
		t.Errorf("written again it is %+v, the first %+v", again, form)
	}
	for name, other := range map[string]sidecarMailSend{
		"no form of it here": {stage: SidecarMailOutboxSent, form: form, outcomes: send.outcomes, headOnly: true},
		"not gone out":       {stage: SidecarMailOutboxWaiting, form: form, outcomes: send.outcomes},
		"not read":           {stage: SidecarMailOutboxSent, form: form},
		"refused":            {stage: SidecarMailOutboxSent, form: form, outcomes: &sidecarMailOutcomes{domains: testMailOutcome(SidecarMailOutcomeRefused)}},
	} {
		if other.againForm() != nil {
			t.Errorf("%s: it can be sent again", name)
		}
	}
}

// A queued message says who sends it, and what is not known is not said.
func TestMailQueuedSaysWhoSendsIt(t *testing.T) {
	for sender, want := range map[string]string{
		sidecarMailSenderHere: SidecarMailOutcomeQueuedHere, sidecarMailSenderComputer: SidecarMailOutcomeQueued,
		sidecarMailSenderNone: SidecarMailOutcomeQueuedNeedsComputer, sidecarMailSenderUnknown: SidecarMailOutcomeQueuedUnknown, "new": SidecarMailOutcomeQueuedUnknown,
	} {
		if shown := (&sidecarDeskOutcome{outcome: SidecarMailOutcomeQueued}).shown(sender); shown != want {
			t.Errorf("sent by %q it is %s", sender, shown)
		}
		if shown := (&sidecarDeskOutcome{outcome: SidecarMailOutcomeDeferred}).shown(sender); shown != SidecarMailOutcomeDeferred {
			t.Errorf("one tried again is %s by %q", shown, sender)
		}
	}
}

// The app that sends a mail itself says how much it uploads, where that is known.
func TestMailSentSaysWhatItUploads(t *testing.T) {
	send := &sidecarMailSend{form: &sidecarMailForm{}, stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: []*sidecarDeskOutcome{
		{domain: "one.example", outcome: SidecarMailOutcomeQueued, uploadByteCount: 12_000_000}, {domain: "two.example", outcome: SidecarMailOutcomeQueued},
	}}}
	domains := send.sentOf(sidecarMailSenderHere).Domains
	if size := domains.Get(0).Size; size == nil || size.Tenths != 120 || size.FractionDigitCount != 0 || size.Unit != SidecarMailSizeMegabyte {
		t.Errorf("12 MB reads %+v", size)
	}
	if domains.Get(1).Size != nil || send.sentOf(sidecarMailSenderComputer).Domains.Get(0).Size != nil {
		t.Error("an upload that isn't known, or that a computer makes, has a size")
	}
}

// The app that sends a mail itself says to keep it open, and only until every domain
// has an end: a mail that a computer sends goes with the app closed too.
func TestMailSentSaysToKeepTheAppOpen(t *testing.T) {
	for _, vector := range []struct {
		sender   string
		outcomes []string
		keep     bool
	}{
		{sender: sidecarMailSenderHere, outcomes: []string{SidecarMailOutcomeQueued}, keep: true},
		{sender: sidecarMailSenderHere, outcomes: []string{SidecarMailOutcomeSent, SidecarMailOutcomeDeferred}, keep: true},
		{sender: sidecarMailSenderHere, outcomes: []string{SidecarMailOutcomeDeferred, SidecarMailOutcomeSent}, keep: true},
		{sender: sidecarMailSenderHere, outcomes: []string{SidecarMailOutcomeSent, SidecarMailOutcomeUnconfirmed}},
		{sender: sidecarMailSenderHere, outcomes: []string{SidecarMailOutcomeCancelled}},
		{sender: sidecarMailSenderHere},
		{sender: sidecarMailSenderComputer, outcomes: []string{SidecarMailOutcomeQueued}},
		{sender: sidecarMailSenderNone, outcomes: []string{SidecarMailOutcomeQueued}},
		{sender: sidecarMailSenderUnknown, outcomes: []string{SidecarMailOutcomeDeferred}},
	} {
		send := &sidecarMailSend{form: &sidecarMailForm{}, stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{}}
		for _, outcome := range vector.outcomes {
			send.outcomes.domains = append(send.outcomes.domains, &sidecarDeskOutcome{domain: outcome + ".example", outcome: outcome})
		}
		if sent := send.sentOf(vector.sender); sent.KeepOpen != vector.keep {
			t.Errorf("sent by %q with %v: keep open %t", vector.sender, vector.outcomes, sent.KeepOpen)
		}
	}
	if sent := (&sidecarMailSend{form: &sidecarMailForm{}, stage: SidecarMailOutboxSent}).sentOf(sidecarMailSenderHere); sent.KeepOpen {
		t.Error("a mail of which nothing is known says to keep the app open")
	}
}

func TestMailComposeSendLines(t *testing.T) {
	const day = 24 * time.Hour
	for _, vector := range []struct {
		check sidecarDeskSendCheck
		want  string
	}{
		{*testMailTooLarge("plain.example")[0], testMailTooLargeLine},
		{sidecarDeskSendCheck{byteCount: 700_001, capByteCount: 614_400, prediction: sidecarDeskPredictionUnknown}, "plain.example maybe_large 7010 kilobyte of 6140 kilobyte"},
		{sidecarDeskSendCheck{data: true, prediction: sidecarDeskPredictionOk, delay: 105 * time.Minute}, "plain.example slow 1 h 50 min"},
		{sidecarDeskSendCheck{data: true, prediction: sidecarDeskPredictionOk, delay: day, uploadByteCount: 12_000_000}, "plain.example upload 120 megabyte"},
		{sidecarDeskSendCheck{prediction: sidecarDeskPredictionOk, uploadByteCount: 3_000_000}, ""},
		// only a domain that takes no message in parts makes it slow
		{sidecarDeskSendCheck{prediction: sidecarDeskPredictionOk, delay: day}, ""},
		{sidecarDeskSendCheck{data: true, prediction: sidecarDeskPredictionOk}, ""},
		// a number its line needs is missing
		{sidecarDeskSendCheck{byteCount: 700_001, prediction: sidecarDeskPredictionTooLarge}, ""},
		{sidecarDeskSendCheck{byteCount: 1, capByteCount: 2, prediction: sidecarDeskPredictionTooLarge}, ""},
		{sidecarDeskSendCheck{byteCount: 2, capByteCount: 1, prediction: "new"}, ""},
	} {
		check := vector.check
		check.domain = "plain.example"
		if got := testMailLines(sidecarMailSendLinesOf([]*sidecarDeskSendCheck{&check}, []string{"a@Plain.Example"})); got != vector.want {
			t.Errorf("%+v says %q, want %q", vector.check, got, vector.want)
		}
	}
}

// Another member sees and sends nothing of it, and nothing of it is kept.
func TestMailComposeIsOneMembers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		compose.rest()
		compose.post.do(func() { compose.post.left = true })
		now := compose.GetSnapshot()
		if now.State != SidecarMailComposeStateReading || now.Read.State != SidecarReadNotAllowed || now.Subject != nil || now.Froms.Len() != 0 {
			t.Errorf("another member is shown %+v", now)
		}
		compose.act(compose.Send, compose.Close)
		if compose.post.sending() != 0 || len(compose.outbox.current().sends) != 0 || compose.form != nil || compose.fields != [sidecarMailFieldCount]string{"", "", "", "s", "t"} ||
			compose.SidecarMailComposeViewController.fields != [sidecarMailFieldCount]sidecarMailTyped{} {
			t.Error("something of it is left")
		}
	})
}

// Typing wakes the app only where the screen changes, and the text never crosses
// back.
func TestMailComposeTypingCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		compose := newTestMailWritten(t, ctx)
		text := strings.Repeat("word ", 20_000)
		compose.act(compose.typeIn(sidecarMailFieldText, text))
		compose.rest()
		compose.app.keepNone = true
		compose.givenByteCount = 0
		calls := compose.app.calls()
		compose.takeChecks()
		const editCount = 1_000
		for range editCount {
			text += "x"
			compose.typeIn(sidecarMailFieldText, text)()
			time.Sleep(50 * time.Millisecond)
		}
		synctest.Wait()
		if called := compose.app.calls() - calls; called != 0 || compose.givenByteCount != 0 {
			t.Errorf("%d keys told the app %d times, and %d B of text crossed", editCount, called, compose.givenByteCount)
		}
		if checks := compose.takeChecks(); len(checks) != 0 {
			t.Errorf("%d checks were made while the person typed", len(checks))
		}
		compose.rest()
		if checks := compose.takeChecks(); len(checks) != 1 || checks[0].text != text {
			t.Errorf("%d checks were made after", len(checks))
		}
	})
}
