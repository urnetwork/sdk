//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The mail of a member who writes and sends: each send waits for the test's
// answer.
type testMailPost struct {
	*testMailbox

	// a send in the order asked, and its answer
	sends   []*testMailPosted
	sendIds int
	// what the next reads of a send answer, by its id in lower case
	outcomes    map[string][]*sidecarDeskOutcome
	outcomesErr error
	// held until the test closes it, nil for at once
	outcomesHeld chan struct{}
	outcomeReads []string
	withdraws    bool
	withdrawn    []string
	// how long a withdrawal takes, as where a daemon holds the approval
	withdrawDelay time.Duration

	// what a cancel answers, held until the test closes cancelHeld, nil for at once
	cancelled  []*sidecarDeskOutcome
	cancelErr  error
	cancelHeld chan struct{}
	cancels    []string
	// what waits from before
	waits []*sidecarDeskWaiting
	// nobody of the member's sends outside the network
	sender string

	checks     []*sidecarDeskDraft
	checked    []*sidecarDeskSendCheck
	checkErr   error
	checksHeld chan struct{}

	sendListens map[int]func(sendId string)
}

type testMailPosted struct {
	draft   *sidecarDeskDraft
	pending func(approvalId string)
	answer  chan error
	sendId  string
}

func newTestMailPost() *testMailPost {
	return &testMailPost{
		testMailbox: newTestMailbox(3),
		outcomes:    map[string][]*sidecarDeskOutcome{},
		withdraws:   true,
		sendListens: map[int]func(sendId string){},
	}
}

func (self *testMailPost) sendMail(ctx context.Context, draft *sidecarDeskDraft, pending func(approvalId string)) (string, error) {
	posted := &testMailPosted{draft: draft, pending: pending, answer: make(chan error, 1)}
	self.do(func() {
		self.sendIds += 1
		posted.sendId = fmt.Sprintf("SEND-%d", self.sendIds)
		self.presses = append(self.presses, ctx)
		self.sends = append(self.sends, posted)
	})
	select {
	case err := <-posted.answer:
		if err != nil {
			return "", err
		}
		return posted.sendId, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (self *testMailPost) withdrawApproval(approvalId string) bool {
	var delay time.Duration
	self.do(func() { delay = self.withdrawDelay })
	time.Sleep(delay)
	self.lock.Lock()
	defer self.lock.Unlock()
	self.withdrawn = append(self.withdrawn, approvalId)
	return self.withdraws
}

func (self *testMailPost) readOutcomes(ctx context.Context, sendId string) ([]*sidecarDeskOutcome, error) {
	var held chan struct{}
	self.do(func() {
		self.outcomeReads = append(self.outcomeReads, sendId)
		held = self.outcomesHeld
	})
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.outcomes[sendId], self.outcomesErr
}

func (self *testMailPost) cancelSend(ctx context.Context, sendId string) ([]*sidecarDeskOutcome, error) {
	var held chan struct{}
	self.do(func() {
		self.cancels = append(self.cancels, sendId)
		held = self.cancelHeld
	})
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.cancelErr == nil {
		self.outcomes[sendId] = self.cancelled
	}
	return self.cancelled, self.cancelErr
}

func (self *testMailPost) readWaiting(ctx context.Context) ([]*sidecarDeskWaiting, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.waits, nil
}

func (self *testMailPost) outsideSender(ctx context.Context) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.sender, nil
}

func (self *testMailPost) checkSend(ctx context.Context, draft *sidecarDeskDraft) ([]*sidecarDeskSendCheck, error) {
	var held chan struct{}
	self.do(func() {
		self.checks = append(self.checks, draft)
		held = self.checksHeld
	})
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.checked, self.checkErr
}

func (self *testMailPost) listenSends(changed func(sendId string)) Sub {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.listenId += 1
	id := self.listenId
	self.sendListens[id] = changed
	return newSub(func() {
		self.do(func() {
			delete(self.sendListens, id)
		})
	})
}

// Tells that the outcome of a send changed.
func (self *testMailPost) sendChanged(sendId string) {
	listens := []func(sendId string){}
	self.do(func() {
		for _, listen := range self.sendListens {
			listens = append(listens, listen)
		}
	})
	for _, listen := range listens {
		listen(sendId)
	}
}

// Answers the oldest send that waits, nil for sent.
func (self *testMailPost) answer(t *testing.T, err error) *testMailPosted {
	t.Helper()
	var posted *testMailPosted
	self.do(func() {
		if 0 < len(self.sends) {
			posted = self.sends[0]
			self.sends = self.sends[1:]
		}
	})
	if posted == nil {
		t.Fatal("nothing was sent")
	}
	posted.answer <- err
	sidecarViewSettle()
	return posted
}

func (self *testMailPost) sending() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return len(self.sends)
}

func (self *testMailPost) takeOutcomeReads() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	reads := strings.Join(self.outcomeReads, " ")
	self.outcomeReads = nil
	return reads
}

func testMailOutcome(outcome string) []*sidecarDeskOutcome {
	return []*sidecarDeskOutcome{{domain: "plain.example", outcome: outcome}}
}

// An Outbox that a screen follows.
type testMailOutbox struct {
	*sidecarMailOutbox
	t    *testing.T
	post *testMailPost
	sub  Sub
}

func newTestMailOutbox(t *testing.T, ctx context.Context) *testMailOutbox {
	self := &testMailOutbox{t: t, post: newTestMailPost()}
	self.sidecarMailOutbox = newSidecarMailOutbox(ctx, self.post, defaultSidecarMailOutboxSettings())
	self.attach(self.post)
	self.sub = self.follow(func() {})
	return self
}

func testMailWritten(text string) *sidecarMailForm {
	form := testMailForm("someone@plain.example")
	form.subject, form.text = "s", text
	return form
}

func (self *testMailOutbox) press(key string, text string, finishOnApproval bool) {
	form := testMailWritten(text)
	self.send(&sidecarMailSend{key: key, kind: SidecarMailComposeNew, form: form}, form.draft(defaultSidecarMailComposeLimits()), finishOnApproval, func() {})
	sidecarViewSettle()
}

func (self *testMailOutbox) keepDraft(key string, text string) {
	self.save(&sidecarMailSend{key: key, kind: SidecarMailComposeNew, form: testMailWritten(text)})
	sidecarViewSettle()
}

func (self *testMailOutbox) act(calls ...func()) {
	for _, call := range calls {
		call()
	}
	sidecarViewSettle()
}

// Each message by its key, its text and its state, the newest first.
func (self *testMailOutbox) text() string {
	texts := []string{}
	for _, send := range self.current().sends {
		text := send.key + ":" + send.form.text + ":" + send.state()
		if send.errorId != "" {
			text += ":" + send.errorId
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, " ")
}

func (self *testMailOutbox) check(what string, want string) {
	self.t.Helper()
	if got := self.text(); got != want {
		self.t.Errorf("%s: it holds %q, want %q", what, got, want)
	}
}

func TestMailOutboxSendsOnceAndFollows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.post.do(func() { box.post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeQueued) })
		box.press("1", "t", false)
		// a second press while it is on its way is the same message
		box.press("1", "t", false)
		box.check("on its way", "1:t:sending")
		if sent := box.post.answer(t, nil); box.post.sending() != 0 || sent.pending != nil || sent.draft.text != "t" {
			t.Errorf("it was sent as %+v", sent.draft)
		}
		box.check("queued", "1:t:on_way")
		// and one that went is never sent again, nor changed
		box.press("1", "t", false)
		box.keepDraft("1", "other")
		if box.check("after another press", "1:t:on_way"); box.post.sending() != 0 {
			t.Error("it was sent again")
		}
		if reads := box.post.takeOutcomeReads(); reads != "SEND-1" {
			t.Errorf("its outcomes were read for %q", reads)
		}

		// only its own event, in either case, reads it again; one read at a time,
		// and one more after it
		held := make(chan struct{})
		box.post.do(func() { box.post.outcomesHeld = held })
		box.act(func() { box.post.sendChanged("other") }, func() { box.post.sendChanged("send-1") }, func() { box.post.sendChanged("send-1") }, func() { box.post.sendChanged("SEND-1") })
		if reads := box.post.takeOutcomeReads(); reads != "SEND-1" {
			t.Errorf("its outcomes were read for %q", reads)
		}
		box.post.do(func() {
			box.post.outcomesHeld = nil
			box.post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeSent)
		})
		box.act(func() { close(held) })
		if reads := box.post.takeOutcomeReads(); reads != "SEND-1" {
			t.Errorf("after it they were read for %q", reads)
		}
		box.check("delivered", "1:t:sent")
		// a problem at one domain is what shows
		box.post.do(func() {
			box.post.outcomes["SEND-1"] = append(testMailOutcome(SidecarMailOutcomeQueued), &sidecarDeskOutcome{domain: "x.example", outcome: SidecarMailOutcomeRefused})
		})
		box.act(func() { box.post.sendChanged("SEND-1") })
		box.check("refused at one", "1:t:problem")
		// an outcome that cannot be read keeps the one before
		box.post.do(func() { box.post.outcomesErr = &sidecarReadError{id: "MAIL_UNAVAILABLE"} })
		box.act(func() { box.refresh("1") })
		box.check("not read", "1:t:problem")
	})
}

// Without the person's own choice an approval sends nothing: they press Send
// again.
func TestMailOutboxApprovalSendsNothingUnasked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		waits := &sidecarMailRefusal{approvalId: "approval"}
		box.press("1", "t", false)
		if posted := box.post.answer(t, waits); posted.pending != nil {
			t.Error("the approval would send it")
		}
		box.check("it waits", "1:t:waiting")
		box.keepDraft("1", "other")
		box.check("leaving the screen changes nothing of it", "1:t:waiting")
		if box.post.sending() != 0 {
			t.Error("it was sent without a press")
		}
		box.press("1", "t", false)
		box.post.answer(t, waits)
		box.check("pressed again", "1:t:waiting")
		box.act(func() { box.edit("1") }, func() { box.edit("other") })
		box.check("changed", "1:t:draft")
		// the choice is one message's, once
		box.press("1", "t", true)
		if posted := box.post.answer(t, waits); posted.pending == nil {
			t.Error("the approval would not send it")
		}
		box.press("1", "t", false)
		if posted := box.post.answer(t, nil); posted.pending != nil {
			t.Error("the choice was carried on")
		}
	})
}

func TestMailOutboxSendsOnTheApprovalAskedFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.press("1", "t", true)
		posted := testMailHeld(box.post, &box.post.sends)[0]
		box.act(func() { posted.pending("approval") })
		box.check("it waits", "1:t:on_approval")
		// an approval that is used already cannot be taken back
		box.post.do(func() { box.post.withdraws = false })
		box.act(func() { box.edit("1") }, func() { box.discard("1") })
		box.press("1", "t", false)
		if box.check("its wait stands", "1:t:on_approval"); box.post.sending() != 1 {
			t.Error("it was sent twice")
		}
		// one that is not is withdrawn, and its answer is nobody's
		box.post.do(func() { box.post.withdraws = true })
		box.act(func() { box.edit("1") })
		box.check("changed", "1:t:draft")
		box.press("1", "changed", true)
		box.post.answer(t, nil)
		if box.check("the first answered late", "1:changed:sending"); box.post.takeOutcomeReads() != "" {
			t.Error("the outcomes of the one before were read")
		}
		box.post.answer(t, &sidecarMailRefusal{code: "EVS_HOLDER_OFFLINE"})
		box.check("refused", "1:changed:maybe_sent:EVS_HOLDER_OFFLINE")
	})
}

// A daemon takes seconds to withdraw an approval: the Outbox goes on meanwhile,
// and what the person asked for happens once it is sure.
func TestMailOutboxWaitsForNoWithdrawal(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.press("1", "t", true)
		first := testMailHeld(box.post, &box.post.sends)[0]
		box.act(func() { first.pending("approval") })
		box.post.do(func() { box.post.withdrawDelay = 5 * time.Second })
		box.edit("1")
		// a second wish of the same message, and another message
		box.discard("1")
		box.save(&sidecarMailSend{key: "2", kind: SidecarMailComposeNew, form: testMailWritten("other")})
		time.Sleep(time.Second)
		synctest.Wait()
		box.check("while it is withdrawn", "2:other:draft 1:t:on_approval")
		if held := box.current().find("1"); !held.withdrawing {
			t.Error("the app would offer it again")
		}
		box.act()
		box.check("withdrawn", "2:other:draft 1:t:draft")
		if held := box.current().find("1"); held.withdrawing || len(testMailHeld(box.post, &box.post.withdrawn)) != 1 {
			t.Errorf("it was withdrawn %d times", len(testMailHeld(box.post, &box.post.withdrawn)))
		}
		// the answer of the send that was withdrawn is nobody's
		box.post.answer(t, nil)
		box.check("answered late", "2:other:draft 1:t:draft")
	})
	// the approval is given while it is being withdrawn: the message went
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.press("1", "t", true)
		posted := testMailHeld(box.post, &box.post.sends)[0]
		box.act(func() { posted.pending("approval") })
		box.post.do(func() {
			box.post.withdrawDelay = 5 * time.Second
			box.post.withdraws = false
			box.post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeQueued)
		})
		box.edit("1")
		posted.answer <- nil
		time.Sleep(time.Second)
		synctest.Wait()
		box.check("not said before it is sure", "1:t:on_approval")
		box.act()
		box.check("it went", "1:t:on_way")
	})
	// and one that was sent as it was withdrawn, whose answer came first
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.press("1", "t", true)
		posted := testMailHeld(box.post, &box.post.sends)[0]
		box.act(func() { posted.pending("approval") })
		box.post.do(func() { box.post.withdrawDelay = 5 * time.Second })
		box.discard("1")
		posted.answer <- &sidecarMailRefusal{code: "APPROVAL_DENIED"}
		time.Sleep(time.Second)
		synctest.Wait()
		box.check("the withdrawal's own answer", "1:t:on_approval")
		box.act()
		box.check("thrown away", "")
	})
	// a sign-out withdraws them all at once
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		for _, key := range []string{"1", "2", "3"} {
			box.press(key, "t", true)
		}
		posted := slices.Clone(testMailHeld(box.post, &box.post.sends))
		box.act(func() {
			for i, send := range posted {
				send.pending(fmt.Sprint(i + 1))
			}
		})
		box.post.do(func() {
			box.post.withdrawDelay = 5 * time.Second
			box.post.left = true
		})
		time.Sleep(7 * time.Second)
		synctest.Wait()
		if withdrawn := strings.Join(slices.Sorted(slices.Values(testMailHeld(box.post, &box.post.withdrawn))), " "); withdrawn != "1 2 3" {
			t.Errorf("seven seconds after the sign-out %q are withdrawn", withdrawn)
		}
		box.check("signed out", "")
		for range posted {
			box.post.answer(t, nil)
		}
	})
}

func TestMailOutboxSaysNotSentOnlyWhereSure(t *testing.T) {
	for _, vector := range []struct {
		err  error
		sent bool
	}{
		{&sidecarMailRefusal{code: SidecarMailErrorNoMail}, false}, {&sidecarMailRefusal{code: "MAIL_INVALID"}, false},
		{&sidecarMailRefusal{code: "MAIL_NO_MAILBOX"}, false}, {&sidecarMailRefusal{code: "MAIL_NOT_CONSENTED"}, false},
		{&sidecarMailRefusal{code: "MAIL_ON_RECEIVER"}, false}, {&sidecarMailRefusal{code: "MAIL_BUSY"}, false},
		// a call that ended early, one the gate could not tell the end of, and an
		// error of no code
		{&sidecarMailRefusal{code: "MAIL_UNAVAILABLE"}, true}, {&sidecarMailRefusal{code: "MAIL_REFUSED"}, true},
		{&sidecarMailRefusal{code: "MAIL_TAKEN"}, true}, {&sidecarMailRefusal{}, true}, {&sidecarMailRefusal{code: "new"}, true},
		{&sidecarMailRefusal{code: "MAIL_INVALID", unknown: true}, true}, {errors.New("synthetic"), true},
	} {
		if sent := sidecarMailMayHaveSent(vector.err); sent != vector.sent {
			t.Errorf("%+v may have sent it: %t", vector.err, sent)
		}
	}
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		invalid := &sidecarMailRefusal{code: "MAIL_INVALID"}
		box.press("1", "t", false)
		box.post.answer(t, invalid)
		box.check("refused", "1:t:not_sent:MAIL_INVALID")
		box.keepDraft("1", "t")
		box.check("why stands while it is the same message", "1:t:not_sent:MAIL_INVALID")
		box.press("1", "t", false)
		box.post.answer(t, &sidecarMailRefusal{code: "MAIL_REFUSED"})
		box.check("not known", "1:t:maybe_sent:MAIL_REFUSED")
		// it stays said, whatever the next try comes to and whatever is written
		box.press("1", "t", false)
		box.post.answer(t, invalid)
		box.check("refused after", "1:t:maybe_sent:MAIL_INVALID")
		box.keepDraft("1", "other")
		box.check("changed", "1:other:maybe_sent")
	})
}

func TestMailOutboxKnowsWhatStayedInside(t *testing.T) {
	for _, vector := range []struct {
		outside []string
		err     error
		want    string
		failed  bool
	}{
		// the core knows no such send: none of it left the network
		{nil, &sidecarReadError{id: "MAIL_INVALID"}, "sent", false},
		{[]string{}, &sidecarReadError{id: "MAIL_INVALID"}, "sent", false},
		{[]string{}, nil, "sent", false},
		// but the check named a domain outside it
		{[]string{"plain.example"}, &sidecarReadError{id: "MAIL_INVALID"}, "on_way", true},
		{nil, &sidecarReadError{id: "MAIL_UNAVAILABLE"}, "on_way", true},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			box := newTestMailOutbox(t, ctx)
			box.post.outcomesErr = vector.err
			form := testMailWritten("t")
			box.act(func() {
				box.send(&sidecarMailSend{key: "1", form: form, outside: vector.outside}, form.draft(defaultSidecarMailComposeLimits()), false, func() {})
			})
			box.post.answer(t, nil)
			box.check(fmt.Sprintf("%+v", vector), "1:t:"+vector.want)
			if send := box.current().find("1"); send.outcomesFailed != vector.failed || (send.outcomes != nil && send.outcomes.inside) == vector.failed {
				t.Errorf("%+v is %+v", vector, send.outcomes)
			}
		})
	}
}

// An app closes its Sidecar in the background. What was being sent is sent, and
// the next Sidecar is asked for what became of it.
func TestMailOutboxOutlivesASidecar(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.post.do(func() { box.post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeQueued) })
		box.post.outcomes["SEND-2"] = testMailOutcome(SidecarMailOutcomeSent)
		box.post.outcomes["SEND-3"] = testMailOutcome(SidecarMailOutcomeQueued)
		for _, key := range []string{"1", "2"} {
			box.press(key, "t", false)
			box.post.answer(t, nil)
		}
		box.press("3", "t", false)
		box.keepDraft("4", "words")
		first := box.post
		box.act(box.sub.Close)
		first.answer(t, nil)
		box.check("in the background", "4:words:draft 3:t:on_way 2:t:sent 1:t:on_way")

		second := newTestMailPost()
		second.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeSent)
		second.outcomes["SEND-3"] = testMailOutcome(SidecarMailOutcomeSent)
		box.post = second
		first.takeOutcomeReads()
		box.act(func() { box.attach(second) }, func() { box.sub = box.follow(func() {}) })
		// what can still change, and nothing else
		reads := strings.Fields(second.takeOutcomeReads())
		if slices.Sort(reads); strings.Join(reads, " ") != "SEND-1 SEND-3" || first.takeOutcomeReads() != "" {
			t.Errorf("the next one was asked for %q", reads)
		}
		box.check("after", "4:words:draft 3:t:sent 2:t:sent 1:t:sent")

		// a third while it is followed: heard at once, and the second no more
		third := newTestMailPost()
		box.act(func() { box.attach(third) }, func() { second.sendChanged("SEND-1") })
		if reads := second.takeOutcomeReads(); reads != "" || len(second.sendListens) != 0 || len(third.sendListens) != 1 {
			t.Errorf("the one before was asked for %q", reads)
		}
	})
}

// A sign-out drops everything, and what waits for the member's approval goes no
// more.
func TestMailOutboxIsOneMembers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.keepDraft("1", "words")
		box.press("2", "t", true)
		box.press("3", "t", true)
		waiting, asked := testMailHeld(box.post, &box.post.sends)[0], testMailHeld(box.post, &box.post.sends)[1]
		box.act(func() { waiting.pending("2") })
		box.post.do(func() { box.post.left = true })
		box.press("4", "t", false)
		box.keepDraft("5", "t")
		if box.check("signed out", ""); box.current().lastFrom != "" || box.post.sending() != 2 {
			t.Errorf("it still writes from %q", box.current().lastFrom)
		}
		// one whose wait is heard of late is withdrawn too
		box.act(func() { asked.pending("3") })
		if withdrawn := strings.Join(slices.Sorted(slices.Values(testMailHeld(box.post, &box.post.withdrawn))), " "); withdrawn != "2 3" {
			t.Errorf("it withdrew %q", withdrawn)
		}
		box.post.answer(t, nil)
		box.post.answer(t, nil)
		if box.check("answered late", ""); box.post.takeOutcomeReads() != "" {
			t.Error("its outcomes were read")
		}
	})
}

// Nothing draws the Outbox as the member signs out, and nothing asks it anything.
func TestMailOutboxTakesBackAnApprovalByItself(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.press("1", "t", true)
		posted := testMailHeld(box.post, &box.post.sends)[0]
		box.act(func() { posted.pending("1") })
		time.Sleep(time.Hour)
		if len(testMailHeld(box.post, &box.post.withdrawn)) != 0 {
			t.Errorf("it withdrew %q of a member who is signed in", testMailHeld(box.post, &box.post.withdrawn))
		}
		box.post.do(func() { box.post.left = true })
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if withdrawn := strings.Join(testMailHeld(box.post, &box.post.withdrawn), " "); withdrawn != "1" {
			t.Errorf("it withdrew %q", withdrawn)
		}
		box.post.answer(t, nil)
	})
}

func TestMailOutboxKeepsWhatDidNotGo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		box.keepDraft("draft", "t")
		box.press("0", "t", false)
		box.act(func() { box.discard("0") })
		box.check("one on its way stays", "0:t:sending draft:t:draft")
		box.post.answer(t, nil)
		box.act(func() { box.discard("0") }, func() { box.discard("gone") })
		box.check("one that went goes", "draft:t:draft")
		for i := range box.settings.SentCount + 2 {
			box.press(fmt.Sprint(i+1), "t", false)
			box.post.answer(t, nil)
		}
		sends := box.current().sends
		if len(sends) != box.settings.SentCount+1 || sends[0].key != fmt.Sprint(box.settings.SentCount+2) || sends[len(sends)-1].key != "draft" {
			t.Errorf("it holds %s", box.text())
		}
		// with no Sidecar yet nothing is asked, and nothing was sent
		other := newSidecarMailOutbox(ctx, box.post, defaultSidecarMailOutboxSettings())
		form := testMailWritten("t")
		other.send(&sidecarMailSend{key: "1", form: form}, form.draft(defaultSidecarMailComposeLimits()), false, func() {})
		sidecarViewSettle()
		if send := other.current().find("1"); send.state() != SidecarMailOutboxNotSent || send.errorId != SidecarMailErrorNoMail || box.post.sending() != 0 {
			t.Errorf("with no Sidecar it is %+v", send)
		}
	})
}

// The Outbox's screen, and B1's row for it.
func TestMailOutboxScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailOutbox(t, ctx)
		screen := newSidecarMailOutboxViewController(ctx, box.sidecarMailOutbox, box.post, defaultSidecarMailOutboxListSettings())
		holder := sidecarTestHolder[SidecarMailOutboxRow]{}
		app := &sidecarTestApp[SidecarMailOutboxSnapshot]{
			t: t, since: screen.GetSnapshotSince, versionOf: func(snapshot *SidecarMailOutboxSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarMailOutboxSnapshot) { holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil) },
		}
		screen.AddListener(testMailOutboxListener(app.changed))
		screen.Start()
		check := func(what string, count int, state string, want string) *SidecarMailOutboxSnapshot {
			t.Helper()
			sidecarViewSettle()
			snapshot := app.read()
			texts := []string{}
			for _, row := range holder.rows {
				texts = append(texts, row.Key+":"+row.State)
			}
			if got := strings.Join(texts, " "); snapshot.Count != count || snapshot.State != state || got != want {
				t.Errorf("%s: %d, %q of %q", what, snapshot.Count, snapshot.State, got)
			}
			return snapshot
		}
		check("empty", 0, "", "")
		box.post.do(func() { box.post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeQueued) })
		box.keepDraft("1", "t")
		box.press("2", "t", false)
		check("two", 2, SidecarMailOutboxDraft, "2:sending 1:draft")
		if row := holder.rows[0]; row.CanRemove || row.RecipientCount != 1 || row.Recipients.Get(0) != "someone@plain.example" || row.Subject != "s" {
			t.Errorf("one on its way is %+v", row)
		}
		box.post.answer(t, nil)
		snapshot := check("on its way", 2, SidecarMailOutboxDraft, "2:on_way 1:draft")
		if snapshot.Rows.Len() != 0 && snapshot.List.Reset {
			t.Error("the whole list crossed again")
		}
		// the most pressing is what a person needs to see first
		box.press("1", "t", false)
		box.post.answer(t, &sidecarMailRefusal{code: "MAIL_INVALID"})
		check("one did not go", 2, SidecarMailOutboxNotSent, "2:on_way 1:not_sent")
		screen.Remove("1")
		check("thrown away", 1, SidecarMailOutboxOnWay, "2:on_way")
		// one that went everywhere is in no list
		box.post.do(func() { box.post.outcomes["SEND-1"] = testMailOutcome(SidecarMailOutcomeSent) })
		box.post.sendChanged("SEND-1")
		check("delivered", 0, "", "")
		box.keepDraft("3", "t")
		box.post.do(func() { box.post.left = true })
		if snapshot := screen.GetSnapshot(); snapshot.Count != 0 || snapshot.Rows.Len() != 0 {
			t.Errorf("another member is shown %+v", snapshot)
		}
	})
}

type testMailOutboxListener func()

func (self testMailOutboxListener) MailOutboxChanged() {
	self()
}

// What waits from before the app was opened is found once, and taken back. A
// message sent here is not listed twice.
func TestMailOutboxFindsWhatWaitsFromBefore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		post := newTestMailPost()
		post.waits = []*sidecarDeskWaiting{{sendId: "before", from: testMailSam, recipients: []string{"a@plain.example"}, subject: "s"}}
		post.outcomes["before"] = testMailOutcome(SidecarMailOutcomeQueued)
		outbox := newSidecarMailOutbox(ctx, post, defaultSidecarMailOutboxSettings())
		outbox.attach(post)
		for range 2 {
			sub := outbox.follow(func() {})
			sidecarViewSettle()
			sub.Close()
			sidecarViewSettle()
		}
		sends := outbox.current().sends
		if len(sends) != 1 || sends[0].state() != SidecarMailOutboxOnWay || !sends[0].canCancel() || !slices.Equal(sends[0].form.recipients(), []string{"a@plain.example"}) {
			t.Fatalf("it holds %+v", sends)
		}
		post.do(func() { post.cancelled = testMailOutcome(SidecarMailOutcomeCancelled) })
		outbox.cancel(sends[0].key)
		sidecarViewSettle()
		if send := outbox.current().sends[0]; send.state() != SidecarMailOutboxCancelled || !slices.Equal(post.cancels, []string{"before"}) {
			t.Errorf("taken back it is %+v, asked %v", send, post.cancels)
		}
		// its line dropped, it stays away
		outbox.discard(sends[0].key)
		sub := outbox.follow(func() {})
		sidecarViewSettle()
		if sub.Close(); len(outbox.current().sends) != 0 {
			t.Errorf("a line that was dropped came back: %+v", outbox.current().sends)
		}
	})
}

func TestMailOutboxStatesAreInTheirOrder(t *testing.T) {
	for i, state := range sidecarMailOutboxStates {
		if slices.Index(sidecarMailOutboxStates, state) != i {
			t.Errorf("%s is there twice", state)
		}
	}
	for _, vector := range []struct {
		send  sidecarMailSend
		state string
	}{
		{sidecarMailSend{stage: SidecarMailOutboxDraft, maybeSent: true}, SidecarMailOutboxMaybeSent},
		{sidecarMailSend{stage: SidecarMailOutboxWaiting, maybeSent: true}, SidecarMailOutboxWaiting},
		{sidecarMailSend{stage: SidecarMailOutboxSent}, SidecarMailOutboxOnWay},
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{inside: true}}, SidecarMailOutboxSent},
		// neither delivery nor failure
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: testMailOutcome("new")}}, SidecarMailOutboxOnWay},
		// what the person took back is no problem, and is not called sent
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: testMailOutcome(SidecarMailOutcomeCancelled)}}, SidecarMailOutboxCancelled},
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: append(testMailOutcome(SidecarMailOutcomeCancelled), testMailOutcome(SidecarMailOutcomeRefused)...)}}, SidecarMailOutboxProblem},
		// it may have arrived: no failure, and nothing is on its way
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: testMailOutcome(SidecarMailOutcomeUnconfirmed)}}, SidecarMailOutboxUnconfirmed},
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: append(testMailOutcome(SidecarMailOutcomeUnconfirmed), testMailOutcome(SidecarMailOutcomeQueued)...)}}, SidecarMailOutboxUnconfirmed},
		{sidecarMailSend{stage: SidecarMailOutboxSent, outcomes: &sidecarMailOutcomes{domains: append(testMailOutcome(SidecarMailOutcomeUnconfirmed), testMailOutcome(SidecarMailOutcomeRefused)...)}}, SidecarMailOutboxProblem},
	} {
		if state := vector.send.state(); state != vector.state {
			t.Errorf("%+v is %s", vector.send, state)
		}
	}
}
