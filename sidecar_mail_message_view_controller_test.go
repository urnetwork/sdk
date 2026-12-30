//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_message_view_controller_test.go -- one message (B12) and its
// Unsubscribe (B19): what it shows and marks read, what can be done with it,
// which addresses in it may open, and what a large one costs. The vectors came
// with the first app's own tests.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type testMailMessage struct {
	*SidecarMailMessageViewController
	t       *testing.T
	box     *testMailbox
	desk    *sidecarMailDesk
	app     *sidecarTestApp[SidecarMailMessageSnapshot]
	content *SidecarMailContent
	// how often the content crossed
	contentCount int
	files        sidecarTestHolder[SidecarMailFile]
}

func newTestMailMessage(t *testing.T, ownerCtx context.Context, box *testMailbox) *testMailMessage {
	desk := newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings())
	return newTestMailMessageOn(t, ownerCtx, box, desk)
}

func newTestMailMessageOn(t *testing.T, ownerCtx context.Context, box *testMailbox, desk *sidecarMailDesk) *testMailMessage {
	self := &testMailMessage{
		SidecarMailMessageViewController: newSidecarMailMessageViewController(ownerCtx, box, desk, defaultSidecarMailMessageSettings()),
		t:                                t,
		box:                              box,
		desk:                             desk,
	}
	self.app = &sidecarTestApp[SidecarMailMessageSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarMailMessageSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarMailMessageSnapshot) {
			if snapshot.Content != nil {
				self.contentCount += 1
			}
			if !snapshot.KeepContent {
				self.content = snapshot.Content
			} else if self.content == nil {
				t.Error("it is to keep a content that it does not hold")
			}
			self.files.apply(t, snapshot.FileList, snapshot.Files.getAll(), nil)
		},
	}
	self.AddListener(self)
	return self
}

func (self *testMailMessage) MailMessageChanged() {
	self.app.changed()
}

func (self *testMailMessage) act(calls ...func()) *SidecarMailMessageSnapshot {
	self.t.Helper()
	for _, call := range calls {
		call()
	}
	sidecarViewSettle()
	return self.app.read()
}

func (self *testMailMessage) show(n int) func() {
	return func() { self.ShowMessage(testMailId(n)) }
}

func (self *testMailMessage) change(change string) func() {
	return func() { self.Change(change) }
}

func (self *testMailMessage) text() string {
	if self.content == nil {
		return ""
	}
	text := strings.Builder{}
	block := 0
	for _, part := range self.content.Parts.getAll() {
		if part.Block != block {
			// each block begins a line
			text.WriteString("\n")
			block = part.Block
		}
		text.WriteString(part.Text)
	}
	return text.String()
}

func (self *testMailbox) takeFlags() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	flags := strings.Join(self.flags, ", ")
	self.flags = nil
	return flags
}

func (self *testMailbox) takeMessageReads() []int {
	self.lock.Lock()
	defer self.lock.Unlock()
	reads := self.messageReads
	self.messageReads = nil
	return reads
}

func testMailActs(acts *SidecarMailActList) string {
	texts := []string{}
	for _, act := range acts.getAll() {
		texts = append(texts, act.Act)
	}
	return strings.Join(texts, " ")
}

// It is read while it shows, once for each change of the mail, and marked read
// once.
func TestMailMessageIsReadAndMarkedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		if now := message.act(message.show(2)); now.Read.State != SidecarReadLoading || now.Message != nil || len(box.takeMessageReads()) != 0 {
			t.Fatalf("before it shows it is %s", now.Read.State)
		}
		now := message.act(message.Start)
		if now.Read.State != SidecarReadContent || message.text() != "Still on?" || now.Message.Subject != "Subject" ||
			now.Message.SenderName != "Dana" || now.Message.InboxName != "sam@" || now.Message.LabelStatement != "Validated: a test" ||
			now.Message.Label != SidecarMailLabelValidated || now.Message.Unread {
			t.Errorf("it shows %+v, %+v", now.Read, now.Message)
		}
		if flags := box.takeFlags(); flags != "2 seen=true" {
			t.Errorf("it set %q", flags)
		}
		// as it was read, and as the box said that it changed
		if reads := box.takeMessageReads(); !slices.Equal(reads, []int{2, 2}) {
			t.Errorf("it read %v", reads)
		}
		// the person leaves it for later, and it stays so
		if now = message.act(message.change(SidecarMailChangeUnread)); !now.Message.Unread {
			t.Error("it is read after Mark as unread")
		}
		now = message.act(message.Stop, message.Start, func() { box.tell(false) })
		if flags := box.takeFlags(); flags != "2 seen=false" || !now.Message.Unread {
			t.Errorf("it set %q", flags)
		}
		// once more as it is shown again: a hidden view remembers nothing it gave
		if message.contentCount != 2 {
			t.Errorf("its text crossed %d times", message.contentCount)
		}
		// another one is marked for itself, and shows nothing of the first
		now = message.act(message.show(1))
		if now.Id != testMailId(1) || now.Message.Id != testMailId(1) || message.contentCount != 3 {
			t.Errorf("it shows %+v", now.Message)
		}
		if flags := box.takeFlags(); flags != "1 seen=true" {
			t.Errorf("it set %q", flags)
		}
	})
}

// One that was read is not marked, nor one the screen left before it came.
func TestMailMessageMarksOnlyWhatWasSeen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.change(0, func(mail *sidecarDeskMail) { mail.seen = true })
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		message.act(message.show(3), message.Start)
		if flags := box.takeFlags(); flags != "" {
			t.Errorf("one that was read set %q", flags)
		}
		box.do(func() { box.delay = 10 * time.Second })
		message.ShowMessage(testMailId(2))
		time.Sleep(time.Second)
		if now := message.act(message.Stop); now.Read.State != SidecarReadLoading {
			t.Errorf("one that was left is %s", now.Read.State)
		}
		if flags := box.takeFlags(); flags != "" {
			t.Errorf("one that was left set %q", flags)
		}
		if now := message.act(message.Start); now.Read.State != SidecarReadContent {
			t.Errorf("shown again it is %s", now.Read.State)
		}
		if flags := box.takeFlags(); flags != "2 seen=true" {
			t.Errorf("shown again it set %q", flags)
		}
	})
}

// A mark that is refused is not made again, and nobody is told: nobody asked.
func TestMailMessageMarksInSilence(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.flagErr = &sidecarMailRefusal{code: "MAIL_REFUSED"}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		now := message.act(message.show(2), message.Start)
		now = message.act(func() { box.tell(false) })
		if flags := box.takeFlags(); flags != "2 seen=true" || now.Notice != nil || !now.Message.Unread {
			t.Errorf("it set %q and says %+v", flags, now.Notice)
		}
	})
}

// A change shows at once, and as it was where it did not happen.
func TestMailMessageShowsAChangeAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.do(func() { box.flagDelay = 10 * time.Second })
		box.change(1, func(mail *sidecarDeskMail) { mail.seen = true })
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		message.act(message.show(2), message.Start)
		message.Change(SidecarMailActReply)
		message.Change(SidecarMailChangePutBack)
		message.Change("nothing")
		message.Change(SidecarMailChangeFlag)
		time.Sleep(time.Second)
		if now := message.app.read(); !now.Message.Flagged || testMailActs(now.Menu) != "unflag unread spam" {
			t.Errorf("a flag on its way shows %+v with %s", now.Message, testMailActs(now.Menu))
		}
		if now := message.act(); !now.Message.Flagged || now.Notice != nil {
			t.Errorf("a flag shows %+v and says %+v", now.Message, now.Notice)
		}
		if flags := box.takeFlags(); flags != "2 flagged=true" {
			t.Errorf("it set %q", flags)
		}
		now := message.act(message.change(SidecarMailChangeArchive))
		if testMailActs(now.Bar) != "reply forward to_inbox trash" || now.Notice == nil || !now.Notice.CanUndo {
			t.Errorf("archived it offers %s and says %+v", testMailActs(now.Bar), now.Notice)
		}
		number := now.Notice.Number
		if now = message.act(func() { message.Undo(number) }); testMailActs(now.Bar) != "reply forward archive trash" || now.Notice != nil {
			t.Errorf("back it offers %s", testMailActs(now.Bar))
		}
		box.do(func() { box.flagErr = &sidecarMailRefusal{code: "MAIL_REFUSED"} })
		message.Change(SidecarMailChangeTrash)
		time.Sleep(time.Second)
		if now = message.app.read(); !now.Message.InTrash || testMailActs(now.Bar) != "put_back" {
			t.Errorf("deleted it offers %s", testMailActs(now.Bar))
		}
		now = message.act()
		if now.Message.InTrash || now.Notice == nil || now.Notice.State != SidecarMailNoticeFailed || now.Notice.ErrorId != "MAIL_REFUSED" {
			t.Errorf("refused it is %+v and says %+v", now.Message, now.Notice)
		}
		number = now.Notice.Number
		if now = message.act(func() { message.DismissNotice(number) }); now.Notice != nil {
			t.Error("the notice stays")
		}
	})
}

// One this device no longer holds says so and shows nothing old. One that cannot
// be read again stays, and says that it is old.
func TestMailMessageSaysWhyItCannotShow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.mailErr = &sidecarReadError{id: "MAIL_REFUSED"}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		now := message.act(message.show(2), message.Start)
		if now.Read.State != SidecarReadFailed || !now.Read.CanRetry || now.Read.ErrorId != "MAIL_REFUSED" {
			t.Errorf("it is %+v", now.Read)
		}
		box.do(func() { box.mailErr = nil })
		// a screen that comes back tries again by itself
		if now = message.act(message.Stop, message.Start); now.Read.State != SidecarReadContent {
			t.Errorf("shown again it is %s", now.Read.State)
		}
		box.do(func() { box.mailErr = &sidecarReadError{offline: true} })
		now = message.act(message.Refresh)
		if now.Read.State != SidecarReadContent || now.Read.Stale != SidecarStaleOffline || message.text() != "Still on?" {
			t.Errorf("offline it is %+v with %q", now.Read, message.text())
		}
		box.do(func() {
			box.mailErr = nil
			box.count = 1
		})
		now = message.act(message.Refresh)
		if now.Read.State != SidecarReadEmpty || now.Message != nil || message.content != nil || now.Bar.Len() != 0 || now.Menu.Len() != 0 {
			t.Errorf("gone it is %+v with %+v", now.Read, now.Message)
		}
		box.do(func() { box.mailErr = &sidecarReadError{state: SidecarReadUnavailable, id: "MAIL_ON_RECEIVER"} })
		if now = message.act(message.Refresh); now.Read.State != SidecarReadUnavailable || now.Message != nil {
			t.Errorf("on another device it is %+v", now.Read)
		}
	})
}

// Nothing of a message is left once another person signed in.
func TestMailMessageGivesNothingOfAnotherMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		message.act(message.show(2), message.Start)
		box.takeFlags()
		box.do(func() { box.left = true })
		message.Change(SidecarMailChangeTrash)
		message.Unsubscribe()
		now := message.act()
		if now.Read.State != SidecarReadNotAllowed || now.Message != nil || message.content != nil || now.Id != "" || now.Notice != nil {
			t.Errorf("it shows %+v, %+v", now.Read, now.Message)
		}
		if flags := box.takeFlags(); flags != "" {
			t.Errorf("it set %q", flags)
		}
	})
}

func TestMailMessageActs(t *testing.T) {
	for _, vector := range []struct {
		mail     sidecarDeskMail
		canReply bool
		bar      string
		menu     string
	}{
		{sidecarDeskMail{}, true, "reply forward archive trash", "flag unread spam"},
		{sidecarDeskMail{flagged: true}, false, "forward archive trash", "unflag unread spam"},
		{sidecarDeskMail{archived: true}, true, "reply forward to_inbox trash", "flag unread spam"},
		// a copy of what was sent is in no inbox
		{sidecarDeskMail{sent: true}, true, "reply forward trash", "flag unread"},
		// any message in Spam can be reported, whoever put it there, but no category's (DESIGN 15.9, mail tool 3)
		{sidecarDeskMail{spam: true}, true, "not_spam trash", "flag unread report"},
		{sidecarDeskMail{spam: true, categoryLabel: "shop"}, false, "not_spam trash", "flag unread"},
		{sidecarDeskMail{spam: true, verdict: sidecarDeskVerdictSpam}, true, "to_inbox trash", "flag unread report"},
		{sidecarDeskMail{spam: true, verdict: sidecarDeskVerdictSpam, spamReported: true}, true, "to_inbox trash", "flag unread"},
		{sidecarDeskMail{trash: true, spam: true, archived: true}, true, "put_back", "flag unread"},
	} {
		text := func(acts []*SidecarMailAct) string {
			texts := []string{}
			for _, act := range acts {
				texts = append(texts, act.Act)
			}
			return strings.Join(texts, " ")
		}
		if bar := text(sidecarMailBarOf(&vector.mail, vector.canReply)); bar != vector.bar {
			t.Errorf("%+v offers %q", vector.mail, bar)
		}
		if menu := text(sidecarMailMenuOf(&vector.mail)); menu != vector.menu {
			t.Errorf("%+v offers %q in the menu", vector.mail, menu)
		}
	}
	for act, leaves := range map[string]bool{
		SidecarMailActReply: false, SidecarMailActForward: false, SidecarMailActReport: false, SidecarMailChangeFlag: false, SidecarMailChangeUnflag: false,
		SidecarMailChangeUnread: true, SidecarMailChangeArchive: true, SidecarMailChangeToInbox: true, SidecarMailChangeTrash: true,
		SidecarMailChangePutBack: true, SidecarMailChangeSpam: true, SidecarMailChangeNotSpam: true,
	} {
		if got := sidecarMailActOf(act); got.Leaves != leaves {
			t.Errorf("%s leaves the message: %t", act, got.Leaves)
		}
	}
}

// A category's message is named by the category's label now, and is answered from
// no other address.
func TestMailMessageOfACategory(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.change(1, func(mail *sidecarDeskMail) {
			mail.address = "shop@heron-11.net.example"
			mail.burnerLabel = "heron-11"
			mail.categoryLabel = "otter-52"
		})
		box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
			return &sidecarDeskMessage{mail: mail, listMail: true, text: "Sale", replyFrom: "shop@otter-52.net.example"}
		}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		now := message.act(message.show(2), message.Start)
		if now.Message.Category != "otter-52" || now.Message.CategoryName != "Corner Shop" {
			t.Errorf("it is of %q, %q", now.Message.Category, now.Message.CategoryName)
		}
		if now.Message.ReplyBlocked != SidecarMailReplyOpen || testMailActs(now.Bar) != "reply forward archive trash" {
			t.Errorf("it offers %s with replies %q", testMailActs(now.Bar), now.Message.ReplyBlocked)
		}
		// one that takes no mail now is not answered from
		for state, blocked := range map[string]string{
			sidecarDeskCategoryPaused: SidecarMailReplyCategoryPaused, sidecarDeskCategoryBurned: SidecarMailReplyCategoryEnded, sidecarDeskCategoryLive: SidecarMailReplyOpen,
		} {
			book := *box.book
			category := *book.categories[0]
			category.state = state
			book.categories = []*sidecarDeskCategory{&category}
			box.do(func() { box.book = &book })
			now = message.act(func() { box.tell(true) })
			if offers := strings.HasPrefix(testMailActs(now.Bar), "reply "); now.Message.ReplyBlocked != blocked || offers != (blocked == SidecarMailReplyOpen) {
				t.Errorf("a %s one offers %s with replies %q", state, testMailActs(now.Bar), now.Message.ReplyBlocked)
			}
		}
		// a category's sender is refused by its own ways
		if now.Message.CanBlockSender || now.Unsubscribe.State != SidecarMailUnsubscribeNone || now.Unsubscribe.CanSend {
			t.Errorf("it offers %+v", now.Unsubscribe)
		}
		// another one's stays its own
		if now = message.act(message.show(3)); now.Message.Category != "" || testMailActs(now.Bar) != "reply forward archive trash" {
			t.Errorf("the next is of %q and offers %s", now.Message.Category, testMailActs(now.Bar))
		}
	})
}

// Block sender and Unsubscribe are for mail to the person's own address, once the
// book says whose it is.
func TestMailMessageOffersOnlyWhatIsThePersons(t *testing.T) {
	for _, vector := range []struct {
		name    string
		change  func(box *testMailbox)
		blocks  bool
		offered bool
	}{
		{"mail to sam@", func(box *testMailbox) {}, true, true},
		{"mail that is no list's", func(box *testMailbox) { box.messageOf = nil }, true, false},
		{"what was sent", func(box *testMailbox) {
			box.change(1, func(mail *sidecarDeskMail) { mail.sent = true })
		}, false, false},
		{"mail to a group", func(box *testMailbox) {
			box.change(1, func(mail *sidecarDeskMail) { mail.address = testMailFamily })
		}, false, false},
		{"another person's address", func(box *testMailbox) { box.book.addresses[1].mine = false }, false, false},
		{"a book without its people", func(box *testMailbox) {
			box.book.unavailable = map[string]string{sidecarDeskPartPeople: "MAIL_REFUSED"}
		}, false, false},
		{"a book that names two as the person", func(box *testMailbox) {
			box.book.people = append(box.book.people, &sidecarDeskPerson{memberId: "02", me: true})
		}, false, false},
		{"no book", func(box *testMailbox) { box.bookErr = errors.New("no") }, false, false},
		{"a source that cannot block, as ur.io's page", func(box *testMailbox) { box.book.noTools = true }, false, true},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailbox(3)
			box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
				return &sidecarDeskMessage{mail: mail, listMail: true, text: "Sale", replyFrom: mail.address}
			}
			vector.change(box)
			message := newTestMailMessage(t, ownerCtx, box)
			defer message.Close()
			now := message.act(message.show(2), message.Start)
			if now.Message.CanBlockSender != vector.blocks || (now.Unsubscribe.State == SidecarMailUnsubscribeOffered) != vector.offered {
				t.Errorf("%s: it offers to block %t, and %+v", vector.name, now.Message.CanBlockSender, now.Unsubscribe)
			}
			message.act(message.Unsubscribe)
			if vector.offered != (len(testMailHeld(box, &box.unsubscribes)) == 1) {
				t.Errorf("%s: it asked for %v", vector.name, testMailHeld(box, &box.unsubscribes))
			}
		})
	}
}

// One tap is one request. What came of it stays with the message, and only the
// person asks again, where asking again can help.
func TestMailMessageUnsubscribes(t *testing.T) {
	const approvalId = "33333333-3333-3333-3333-333333333333"
	for _, vector := range []struct {
		answer  string
		err     error
		state   string
		errorId string
		again   bool
	}{
		{SidecarMailUnsubscribeSent, nil, SidecarMailUnsubscribeSent, "", false},
		{SidecarMailUnsubscribeQueued, nil, SidecarMailUnsubscribeQueued, "", false},
		{SidecarMailUnsubscribeRefused, nil, SidecarMailUnsubscribeRefused, "", false},
		{"", &sidecarMailRefusal{approvalId: approvalId}, SidecarMailUnsubscribeWaiting, "", true},
		{"", &sidecarMailRefusal{code: "MAIL_UNSUBSCRIBE_UNCERTAIN"}, SidecarMailUnsubscribeUnknown, "MAIL_UNSUBSCRIBE_UNCERTAIN", true},
		{"", &sidecarMailRefusal{code: "MAIL_UNAVAILABLE", unknown: true}, SidecarMailUnsubscribeUnknown, "MAIL_UNAVAILABLE", true},
		{"", &sidecarMailRefusal{code: "MAIL_UNSUBSCRIBE_SIGNATURE"}, SidecarMailUnsubscribeFailed, "MAIL_UNSUBSCRIBE_SIGNATURE", false},
		{"", &sidecarMailRefusal{code: "MAIL_UNSUBSCRIBE_SCOPE"}, SidecarMailUnsubscribeFailed, "MAIL_UNSUBSCRIBE_SCOPE", false},
		{"", &sidecarMailRefusal{code: "MAIL_UNSUBSCRIBE_HEADER"}, SidecarMailUnsubscribeFailed, "MAIL_UNSUBSCRIBE_HEADER", false},
		{"", &sidecarMailRefusal{code: "MAIL_UNSUBSCRIBE_TARGET"}, SidecarMailUnsubscribeFailed, "MAIL_UNSUBSCRIBE_TARGET", false},
		{"", &sidecarMailRefusal{code: "MAIL_UNSUBSCRIBE_EGRESS"}, SidecarMailUnsubscribeFailed, "MAIL_UNSUBSCRIBE_EGRESS", true},
		{"", errors.New("no code"), SidecarMailUnsubscribeFailed, "", true},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailbox(3)
			box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
				return &sidecarDeskMessage{mail: mail, listMail: true, text: "Sale", replyFrom: mail.address}
			}
			box.flagDelay = 5 * time.Second
			box.unsubscribeState = vector.answer
			box.unsubscribeErr = vector.err
			desk := newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings())
			// the list stays open behind the message
			defer desk.follow(func() {}).Close()
			message := newTestMailMessageOn(t, ownerCtx, box, desk)
			message.act(message.show(2), message.Start)
			message.Unsubscribe()
			message.Unsubscribe()
			time.Sleep(time.Second)
			if now := message.app.read(); now.Unsubscribe.State != SidecarMailUnsubscribeSending || now.Unsubscribe.CanSend {
				t.Errorf("on its way it is %+v", now.Unsubscribe)
			}
			message.Unsubscribe()
			// the screen may be left meanwhile
			message.Close()
			sidecarViewSettle()
			message = newTestMailMessageOn(t, ownerCtx, box, desk)
			defer message.Close()
			now := message.act(message.show(2), message.Start).Unsubscribe
			if now.State != vector.state || now.ErrorId != vector.errorId || now.CanSend != vector.again || len(testMailHeld(box, &box.unsubscribes)) != 1 {
				t.Errorf("after %q, %v it is %+v, asked %v", vector.answer, vector.err, now, testMailHeld(box, &box.unsubscribes))
			}
			if vector.state == SidecarMailUnsubscribeWaiting != (now.ApprovalId == approvalId) {
				t.Errorf("it waits for %q", now.ApprovalId)
			}
			message.act(message.Unsubscribe)
			if asked := len(testMailHeld(box, &box.unsubscribes)); (asked == 2) != vector.again {
				t.Errorf("after %s it was asked %d times", vector.state, asked)
			}
			// another message's is its own
			if now := message.act(message.show(1)).Unsubscribe; now.State != SidecarMailUnsubscribeOffered {
				t.Errorf("the next message's is %+v", now)
			}
		})
	}
}

// A page that is behind asks the list of the message it shows, and of no other.
func TestMailMessageUnsubscribesFromTheOneNamed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
			return &sidecarDeskMessage{mail: mail, listMail: true, text: "Sale", replyFrom: mail.address}
		}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		before := message.act(message.show(2), message.Start).Id
		shown := message.act(message.show(1)).Id
		message.act(func() { message.UnsubscribeFrom(before) }, func() { message.UnsubscribeFrom("") })
		if asked := testMailHeld(box, &box.unsubscribes); before == shown || len(asked) != 0 {
			t.Errorf("with %s on the page, a press on %s asked %v", shown, before, asked)
		}
		message.act(func() { message.UnsubscribeFrom(shown) })
		if asked := testMailHeld(box, &box.unsubscribes); !slices.Equal(asked, []int{testMailNumber(shown)}) {
			t.Errorf("a press on %s asked %v", shown, asked)
		}
	})
}

// The sender's text is made safe to show, and only the fields a person can read
// do.
func TestMailMessageContent(t *testing.T) {
	message := &sidecarDeskMessage{
		mail: &sidecarDeskMail{},
		text: "\r\n\u202eone\u202c\r\ntwo\n\n",
		headers: []*SidecarMailHeader{
			{Name: "From", Value: "Dana\u202e <dana@sender.example>"}, {Name: "Sender", Value: "x"}, {Name: "Reply-To", Value: "x"},
			{Name: "To", Value: "x"}, {Name: "Cc", Value: " "}, {Name: "Subject", Value: "x"}, {Name: "Date", Value: "x\ny"},
			{Name: "Message-ID", Value: "x"}, {Name: "Authentication-Results", Value: "x"},
		},
		files: []*SidecarMailFile{{Name: "\u202egnp.exe", Type: "image\n/png", ByteCount: 12}, {Name: "a.pdf", Type: "Application/PDF; name=a", ByteCount: 30}},
	}
	answer := &sidecarMailMessageAnswer{}
	answer.take(message, defaultSidecarMailTextSettings())
	if parts := answer.content.Parts.getAll(); len(parts) != 1 || parts[0].Text != "one\ntwo" || parts[0].Url != "" {
		t.Errorf("its text is in %d parts", len(parts))
	}
	fields := []string{}
	for _, header := range answer.content.Headers.getAll() {
		fields = append(fields, header.Name+": "+header.Value)
	}
	if text := strings.Join(fields, "|"); text != "From: Dana <dana@sender.example>|Sender: x|Reply-To: x|To: x|Date: x y" {
		t.Errorf("its fields are %s", text)
	}
	files := answer.message.files
	if files[0].Name != "gnp.exe" || files[0].Type != "image /png" || files[1].Kind != SidecarMailFileDocument || answer.fileByteCount != 42 {
		t.Errorf("its files are %+v, %+v", files[0], files[1])
	}
	if answer.message.text != "" || answer.message.headers != nil || message.text == "" {
		t.Error("the text is held twice, or the source's answer was changed")
	}
}

func TestMailMessageLinks(t *testing.T) {
	settings := defaultSidecarMailTextSettings()
	urls := func(text string) []string {
		urls := []string{}
		for _, link := range sidecarMailLinksOf(text, settings) {
			urls = append(urls, text[link.start:link.end])
		}
		return urls
	}
	for _, vector := range []struct {
		text string
		urls []string
	}{
		{"See https://bank.example/help.", []string{"https://bank.example/help"}},
		{"(http://bank.example)", []string{"http://bank.example"}},
		{"https://wiki.example/A_(b), then", []string{"https://wiki.example/A_(b)"}},
		{"[https://wiki.example/{a}[b]].", []string{"https://wiki.example/{a}[b]"}},
		{"<https://a.example/?q=1&r=2#top>", []string{"https://a.example/?q=1&r=2#top"}},
		{"https://a.example\nHTTPS://B.example/x", []string{"https://a.example", "HTTPS://B.example/x"}},
		{"https://a.example:8443/x!", []string{"https://a.example:8443/x"}},
		// white space and unseen characters that are no plain space end one too
		{"https://a.example/x\u00a0y", []string{"https://a.example/x"}},
		{"https://a.example/x\u200by", []string{"https://a.example/x"}},
		{"https://a.example/" + strings.Repeat("x", 2048-18), []string{"https://a.example/" + strings.Repeat("x", 2048-18)}},
	} {
		if got := urls(vector.text); !slices.Equal(got, vector.urls) {
			t.Errorf("%q holds %q", vector.text, got)
		}
	}
	for _, text := range []string{
		"", "bank.example", "www.bank.example", "mailto:dana@sender.example", "javascript:alert(1)", "intent://x#Intent;end",
		"file:///etc/hosts", "https://", "https:///x", "xhttps://bank.example",
		// a name before the host makes one host look like another
		"https://bank.example@evil.example/", "https://bank.example:pass@evil.example/", "https://bank.example%2f@evil.example/",
		`https://bank.example\@evil.example/`, "https://under_score.example/", "https://a..example/", "https://-a.example/",
		"https://a.example:80x/", "https://[::1]/", "https://" + strings.Repeat("a", 64) + ".example/",
		"https://a.example/" + strings.Repeat("x", 2048-17),
	} {
		if got := urls(text); len(got) != 0 {
			t.Errorf("%q opens %q", text, got)
		}
	}
	for _, vector := range [][2]string{
		// a Cyrillic letter in bank, shown as the code it stands for
		{"https://b\u0430nk.example/", "xn--bnk-6cd.example"},
		{"https://BANK.example/", "bank.example"},
		{"https://b\u00fccher.example:443", "xn--bcher-kva.example"},
		{"https://r3---sn-a.example/", "r3---sn-a.example"},
	} {
		if links := sidecarMailLinksOf(vector[0], settings); len(links) != 1 || links[0].host != vector[1] {
			t.Errorf("%q is of %+v", vector[0], links)
		}
	}
}

// The parts are the whole text in its order, and no block cuts a link, a line
// that fits, or a character.
func TestMailMessageTextInBlocks(t *testing.T) {
	settings := defaultSidecarMailTextSettings()
	settings.BlockByteCount = 32
	for _, vector := range []struct {
		text   string
		blocks []string
	}{
		{"", nil},
		{"one", []string{"one"}},
		{"go to https://a.example/x now", []string{"go to |https://a.example/x| now"}},
		{"a line of twenty bytes\nand another of as many", []string{"a line of twenty bytes", "and another of as many"}},
		{"a line of twenty bytes\n\nand one after a gap", []string{"a line of twenty bytes\n", "and one after a gap"}},
		{"one line that is longer than a block is", []string{"one line that is longer than a ", "block is"}},
		{strings.Repeat("é", 20), []string{strings.Repeat("é", 16), strings.Repeat("é", 4)}},
		{"see the page at https://a.example/a/long/way/down ok", []string{"see the page at ", "|https://a.example/a/long/way/down|", " ok"}},
	} {
		blocks := []string{}
		last := -1
		for _, part := range sidecarMailTextPartsOf(vector.text, settings).getAll() {
			text := part.Text
			if part.Url != "" {
				text = "|" + text + "|"
			}
			if part.Block != last {
				blocks = append(blocks, "")
				last = part.Block
			}
			blocks[len(blocks)-1] += text
		}
		if !slices.Equal(blocks, vector.blocks) {
			t.Errorf("%q is drawn as %q", vector.text, blocks)
		}
	}
}

// 13 files are in the order of their kinds. 101 are shown so many at a time, and
// searched by name.
func TestMailMessageFiles(t *testing.T) {
	names := func(message *testMailMessage) string {
		names := []string{}
		for _, file := range message.files.rows {
			names = append(names, file.Name)
		}
		return strings.Join(names, " ")
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		count := 12
		box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
			message := &sidecarDeskMessage{mail: mail, replyFrom: mail.address}
			for i := range count {
				kind := []string{"application/zip", "image/png"}[i%2]
				message.files = append(message.files, &SidecarMailFile{Name: fmt.Sprintf("f%d", i), Type: kind, ByteCount: 10})
			}
			return message
		}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		now := message.act(message.show(2), message.Start)
		if now.FilesByKind || now.CanSearchFiles || names(message) != "f0 f1 f2 f3 f4 f5 f6 f7 f8 f9 f10 f11" || message.content.Parts.Len() != 0 {
			t.Errorf("12 files show as %s", names(message))
		}
		box.do(func() { count = 13 })
		now = message.act(message.show(1))
		if !now.FilesByKind || now.CanSearchFiles || names(message) != "f1 f3 f5 f7 f9 f11 f0 f2 f4 f6 f8 f10 f12" {
			t.Errorf("13 files show as %s", names(message))
		}
		box.do(func() { count = 1000 })
		now = message.act(message.show(3))
		if !now.CanSearchFiles || now.FileCount != 1000 || now.FileByteCount != 10000 || now.FileList.Count != 100 || !now.FileList.HasOlder ||
			now.FileList.TotalCount != 1000 {
			t.Errorf("1000 files show as %+v", now.FileList)
		}
		if now = message.act(message.LoadMoreFiles); now.FileList.Count != 200 {
			t.Errorf("more of them are %d", now.FileList.Count)
		}
		if now = message.act(func() { message.SearchFiles(" F99 ") }); names(message) != "f99 f991 f993 f995 f997 f999 f990 f992 f994 f996 f998" || now.FileList.HasOlder {
			t.Errorf("a search shows %s", names(message))
		}
		if now = message.act(func() { message.SearchFiles("") }); now.FileList.Count != 100 {
			t.Errorf("with no search there are %d", now.FileList.Count)
		}
	})
}

// A text of 1 MB crosses once, and a change of the message or of the mailbox
// costs the same as with a line.
func TestMailMessageCostsNoMoreWithALongText(t *testing.T) {
	cost := func(text string) sidecarUpdateCost {
		var cost sidecarUpdateCost
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailbox(testMailPerfCount)
			box.change(1, func(mail *sidecarDeskMail) { mail.seen = true })
			box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
				return &sidecarDeskMessage{mail: mail, text: text, replyFrom: mail.address}
			}
			message := newTestMailMessage(t, ownerCtx, box)
			defer message.Close()
			message.act(message.show(testMailPerfCount-1), message.Start)
			if reads := box.takeMessageReads(); len(reads) != 1 || testMailHeld(box, &box.bookReads) != 1 {
				t.Errorf("it opens with %d reads, and %d of the book", len(reads), testMailHeld(box, &box.bookReads))
			}
			if message.text() != text {
				t.Error("its text is not whole")
			}
			// a flag costs no read of the text here: the box says nothing of it
			message.app.keepNone = true
			box.do(func() {
				box.listens = map[int]*testMailListen{}
				// or the app would be told of a change's beginning and end at once in
				// some rounds, and one after the other in others
				box.flagDelay = time.Second
			})
			flag := []string{SidecarMailChangeFlag, SidecarMailChangeUnflag}
			cost = measureSidecarUpdate(t, func(i int) {
				message.Change(flag[i%2])
				sidecarViewSettle()
			})
			if message.contentCount != 1 {
				t.Errorf("its text crossed %d times", message.contentCount)
			}
		})
		return cost
	}
	line := "Read https://a.example/x and write back.\n"
	long := strings.TrimSpace(strings.Repeat(line, 1024*1024/len(line)))
	checkSidecarUpdateCost(t, "a flag on a message", cost(strings.TrimSpace(line)), cost(long))
}

// What a sender can write to make a text slow to read takes no longer than its
// length.
func TestMailMessageTakesAHostileText(t *testing.T) {
	settings := defaultSidecarMailTextSettings()
	const count = 256 * 1024
	for name, text := range map[string]string{
		"brackets":  "https://a.example/" + strings.Repeat(")", count),
		"open":      "https://a.example/" + strings.Repeat("(", count),
		"marks":     "https://a.example/" + strings.Repeat(".", count),
		"addresses": strings.Repeat("https://a.example/ ", count/19),
		"names":     strings.Repeat("https://b\u0430nk.example/ ", count/24),
		"starts":    strings.Repeat("https://", count/8),
		"one line":  strings.Repeat("x", count),
	} {
		start := time.Now()
		parts := sidecarMailTextPartsOf(text, settings).getAll()
		// a second is far more than it takes, and far less than a text's length
		// times itself would
		if took := time.Since(start); 5*time.Second < took {
			t.Errorf("%s took %s", name, took)
		}
		links := 0
		length := 0
		for _, part := range parts {
			length += len(part.Text)
			if part.Url != "" {
				links += 1
			}
		}
		if settings.LinkMaxCount < links {
			t.Errorf("%s: %d links open", name, links)
		}
		if length < len(strings.TrimSpace(text)) {
			t.Errorf("%s: %d bytes of %d show", name, length, len(text))
		}
	}
}
