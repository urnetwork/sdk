//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A member's mail on a device that keeps drafts, as the core does.
type testMailDrafts struct {
	*testMailPost
	drafts  []*sidecar.MailDraft
	keeps   int
	keepErr error
	dropErr error
}

func (self *testMailDrafts) readDrafts(ctx context.Context) ([]*sidecarMailSend, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	sends := []*sidecarMailSend{}
	for _, draft := range self.drafts {
		sends = append(sends, sidecarMailSendOf(draft))
	}
	return sends, nil
}

func (self *testMailDrafts) keepDraft(ctx context.Context, send *sidecarMailSend) error {
	draft, err := sidecarMailDraftOf(send)
	if err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.keeps += 1
	if self.keepErr != nil {
		return self.keepErr
	}
	self.drafts = slices.Insert(slices.DeleteFunc(self.drafts, func(held *sidecar.MailDraft) bool { return held.Id == draft.Id }), 0, draft)
	return nil
}

func (self *testMailDrafts) dropDraft(ctx context.Context, key string) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.dropErr != nil {
		return self.dropErr
	}
	self.drafts = slices.DeleteFunc(self.drafts, func(held *sidecar.MailDraft) bool { return held.Id.String() == key })
	return nil
}

// The drafts on the device, the newest first.
func (self *testMailDrafts) kept() []*sidecar.MailDraft {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.drafts)
}

// What the device holds: each text, and a mark on one that may have gone.
func (self *testMailDrafts) held() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	texts := []string{}
	for _, draft := range self.drafts {
		text := draft.Text
		if draft.MaybeSent {
			text += "?"
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, " ")
}

func newTestMailDrafts() *testMailDrafts {
	post := newTestMailPost()
	post.book = testMailOwnBook(testMailSam)
	return &testMailDrafts{testMailPost: post}
}

// The Outbox of an app that opens, on a device with what it kept before.
func newTestMailDraftsOutbox(t *testing.T, ctx context.Context, drafts *testMailDrafts) *testMailOutbox {
	self := &testMailOutbox{t: t, post: drafts.testMailPost}
	self.sidecarMailOutbox = newSidecarMailOutbox(ctx, drafts, defaultSidecarMailOutboxSettings())
	self.attach(drafts)
	self.sub = self.follow(func() {})
	sidecarViewSettle()
	return self
}

func testMailOutboxTexts(box *testMailOutbox) string {
	texts := []string{}
	for _, send := range box.current().sends {
		texts = append(texts, send.form.text+":"+send.state())
	}
	return strings.Join(texts, " ")
}

// What was written is on the device a second after the typing rests, while the screen is open still, in no list until it
// closes, and a draft of the next app's, which sends nothing by itself.
func TestMailDraftSurvivesTheApp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		drafts := newTestMailDrafts()
		box := newTestMailDraftsOutbox(t, ctx, drafts)
		list := newSidecarMailOutboxViewController(ctx, box.sidecarMailOutbox, drafts, defaultSidecarMailOutboxListSettings())
		list.Start()
		compose := newTestMailComposeOn(t, ctx, drafts.testMailPost, newSidecarMailDesk(ctx, drafts, defaultSidecarMailDeskSettings()), box.sidecarMailOutbox)
		compose.Start()
		compose.act(func() { compose.Write(testMailSam) })
		compose.act(compose.typeIn(sidecarMailFieldTo, "someone@plain.example"))
		if snapshot := compose.act(compose.typeIn(sidecarMailFieldText, "Hello")); !snapshot.Kept || drafts.held() != "" {
			t.Errorf("before the typing rests kept is %t, and the device has %q", snapshot.Kept, drafts.held())
		}
		time.Sleep(time.Second)
		if snapshot := compose.act(); !snapshot.Kept || drafts.held() != "Hello" {
			t.Errorf("kept is %t, and the device has %q", snapshot.Kept, drafts.held())
		}
		if snapshot := list.GetSnapshot(); snapshot.Count != 0 || !snapshot.Kept {
			t.Errorf("a message being written is in the list: %d, kept %t", snapshot.Count, snapshot.Kept)
		}
		// the app ends here without a word
		next := newTestMailDraftsOutbox(t, ctx, drafts)
		if texts := testMailOutboxTexts(next); texts != "Hello:draft" || drafts.sending() != 0 {
			t.Errorf("the next app has %q, and %d are sent", texts, drafts.sending())
		}
		again := newTestMailComposeOn(t, ctx, drafts.testMailPost, compose.desk, next.sidecarMailOutbox)
		again.Start()
		snapshot := again.act(func() { again.Continue(next.current().sends[0].key) })
		if snapshot.State != SidecarMailComposeStateForm || testMailEntered(snapshot.To) != "someone@plain.example" || again.fields[sidecarMailFieldText] != "Hello" ||
			!snapshot.CanSend || snapshot.MaybeSent {
			t.Errorf("it opens as %+v with %q", snapshot, again.fields)
		}
		// a screen that closes puts it in the list, and changes nothing on the device
		keeps := testMailHeld(drafts, &drafts.keeps)
		compose.act(compose.Stop)
		if snapshot := list.GetSnapshot(); snapshot.Count != 1 || snapshot.State != SidecarMailOutboxDraft || testMailHeld(drafts, &drafts.keeps) != keeps {
			t.Errorf("after the screen the list has %d, and it was kept %d times more", snapshot.Count, testMailHeld(drafts, &drafts.keeps)-keeps)
		}
	})
}

// What was typed and taken out again leaves nothing, also where the device kept it meanwhile.
func TestMailDraftOfNothingIsNone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		drafts := newTestMailDrafts()
		box := newTestMailDraftsOutbox(t, ctx, drafts)
		compose := newTestMailComposeOn(t, ctx, drafts.testMailPost, newSidecarMailDesk(ctx, drafts, defaultSidecarMailDeskSettings()), box.sidecarMailOutbox)
		compose.Start()
		compose.act(func() { compose.Write(testMailSam) })
		compose.act(compose.typeIn(sidecarMailFieldText, "Hello"))
		time.Sleep(time.Second)
		if compose.act(); drafts.held() != "Hello" {
			t.Fatalf("the device has %q", drafts.held())
		}
		compose.act(compose.typeIn(sidecarMailFieldText, ""), compose.Stop)
		if texts := testMailOutboxTexts(box); texts != "" || drafts.held() != "" {
			t.Errorf("the Outbox has %q, and the device %q", texts, drafts.held())
		}
	})
}

// A message is on the device as one that may have gone before it is sent, and leaves it once it surely went. An app that
// closes meanwhile opens with it, says so, and sends nothing.
func TestMailDraftOfASendMayHaveGone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		drafts := newTestMailDrafts()
		box := newTestMailDraftsOutbox(t, ctx, drafts)
		key := newSidecarMailSendKey()
		box.press(key, "t", false)
		if drafts.held() != "t?" || drafts.sending() != 1 {
			t.Fatalf("the device has %q, and %d are sent", drafts.held(), drafts.sending())
		}
		if next := newTestMailDraftsOutbox(t, ctx, drafts); testMailOutboxTexts(next) != "t:maybe_sent" || drafts.sending() != 1 {
			t.Errorf("the next app has %q, and %d are sent", testMailOutboxTexts(next), drafts.sending())
		}
		drafts.answer(t, nil)
		if drafts.held() != "" {
			t.Errorf("it went, and the device has %q", drafts.held())
		}
		// one that waits for an approval sent nothing, so it is a plain draft
		waits := newSidecarMailSendKey()
		box.press(waits, "w", false)
		drafts.answer(t, &sidecarMailRefusal{code: "APPROVAL_REQUIRED", approvalId: "A"})
		if drafts.held() != "w" {
			t.Errorf("while it waits the device has %q", drafts.held())
		}
		box.act(func() { box.discard(waits) })
		if texts := testMailOutboxTexts(box); strings.Contains(texts, "w:") || drafts.held() != "" {
			t.Errorf("thrown away the Outbox has %q, and the device %q", texts, drafts.held())
		}
	})
}

// Where the device cannot keep a message the app says so and keeps it itself, and a Sidecar that can takes it.
func TestMailDraftThatIsNotKept(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		drafts := newTestMailDrafts()
		drafts.keepErr = sidecar.ErrMailDraftFull
		box := newTestMailDraftsOutbox(t, ctx, drafts)
		list := newSidecarMailOutboxViewController(ctx, box.sidecarMailOutbox, drafts, defaultSidecarMailOutboxListSettings())
		list.Start()
		key := newSidecarMailSendKey()
		box.keepDraft(key, "t")
		if snapshot := list.GetSnapshot(); snapshot.Count != 1 || snapshot.Kept {
			t.Errorf("the list has %d, kept %t", snapshot.Count, snapshot.Kept)
		}
		// no failure of the device keeps the person from sending
		box.press(key, "t", false)
		if drafts.sending() != 1 {
			t.Errorf("%d are sent", drafts.sending())
		}
		drafts.answer(t, &sidecarMailRefusal{code: sidecarMailErrorNoMailbox})

		later := &testMailDrafts{testMailPost: drafts.testMailPost}
		box.act(func() { box.attach(later) })
		if snapshot := list.GetSnapshot(); !snapshot.Kept || later.held() != "t" {
			t.Errorf("a later Sidecar has %q, kept %t", later.held(), snapshot.Kept)
		}
		// nor does what one could not let go come back
		later.do(func() { later.dropErr = errors.New("away") })
		box.act(func() { box.discard(key) })
		last := &testMailDrafts{testMailPost: drafts.testMailPost, drafts: later.kept()}
		box.act(func() { box.attach(last) })
		if texts := testMailOutboxTexts(box); texts != "" || last.held() != "" {
			t.Errorf("thrown away the Outbox has %q, and the device %q", texts, last.held())
		}
	})
}

// An answer to a message that was erased goes with it, and a new message stays.
func TestMailDraftGoesWithTheMessageItAnswers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		drafts := newTestMailDrafts()
		box := newTestMailDraftsOutbox(t, ctx, drafts)
		answer := &sidecarMailSend{key: newSidecarMailSendKey(), kind: SidecarMailComposeReply, form: testMailWritten("answer"), about: "202612/M"}
		box.act(func() { box.save(answer) })
		box.keepDraft(newSidecarMailSendKey(), "new")
		// the core's sweep took it, and the Outbox hears at its next read
		drafts.do(func() { drafts.drafts = drafts.drafts[:1] })
		box.sub.Close()
		sidecarViewSettle()
		box.sub = box.follow(func() {})
		sidecarViewSettle()
		if texts := testMailOutboxTexts(box); texts != "new:draft" {
			t.Errorf("the Outbox has %q", texts)
		}
		drafts.do(func() { drafts.keepErr = errSidecarMailDraftErased })
		box.act(func() { box.save(answer) })
		if texts := testMailOutboxTexts(box); texts != "new:draft" {
			t.Errorf("an answer to an erased message is kept: %q", texts)
		}
	})
}

// A draft crosses to the core and back whole, and through a daemon under its own words.
func TestMailDraftCrossesWhole(t *testing.T) {
	send := &sidecarMailSend{
		key: newSidecarMailSendKey(), kind: SidecarMailComposeForward, about: "202612/M", leavesFiles: true, maybeSent: true, stage: SidecarMailOutboxNotSent,
		form: &sidecarMailForm{
			from: testMailSam, to: testMailRecipients("a@x.example", "b@x.example"), cc: testMailRecipients("c@x.example", ""), bcc: testMailRecipients("d@x.example", ""),
			subject: "s", text: "t", inReplyTo: "2@x.example", references: []string{"1@x.example"}, replySubject: "Lease",
			missing: []string{"Lease.pdf"},
		},
	}
	draft, err := sidecarMailDraftOf(send)
	if err != nil {
		t.Fatal(err)
	}
	back := sidecarMailSendOf(draft)
	if back.key != send.key || back.kind != send.kind || back.about != send.about || !back.leavesFiles || !back.maybeSent || back.stage != SidecarMailOutboxDraft ||
		!back.form.sends(send.form) || back.form.inReplyTo != "2@x.example" || back.form.replySubject != "Lease" || !slices.Equal(back.form.references, send.form.references) {
		t.Errorf("it came back as %+v with %+v", back, back.form)
	}
	if _, err := sidecarMailDraftOf(&sidecarMailSend{key: "no id", form: &sidecarMailForm{}}); err == nil {
		t.Error("a message without an id was kept")
	}

	calls := []string{}
	reason := ""
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		calls = append(calls, method+" "+string(encoded))
		answer := `{}`
		switch method {
		case sidecarControlMethodMailDrafts:
			held, _ := json.Marshal([]*sidecar.MailDraft{draft})
			answer = `{"drafts":` + string(held) + `}`
		case sidecarControlMethodMailKeepDraft:
			answer = `{"reason":"` + reason + `"}`
		}
		return json.Unmarshal([]byte(answer), reply)
	}}}
	ctx := t.Context()
	read, err := backend.drafts(ctx)
	first, _ := json.Marshal(read)
	second, _ := json.Marshal([]*sidecar.MailDraft{draft})
	if err != nil || !bytes.Equal(first, second) {
		t.Errorf("the daemon's drafts are %s, %v", first, err)
	}
	for word, want := range map[string]error{"": nil, "erased": sidecar.ErrMailDraftErased, "full": sidecar.ErrMailDraftFull, "later": sidecar.ErrMailDraftFull} {
		if reason = word; !errors.Is(backend.keepDraft(ctx, draft), want) {
			t.Errorf("%q is not %v", word, want)
		}
	}
	if err := backend.dropDraft(ctx, draft.Id); err != nil {
		t.Fatal(err)
	}
	if last := calls[len(calls)-1]; last != `mail.drop_draft {"network":"a-network","id":"`+draft.Id.String()+`"}` {
		t.Errorf("a draft is let go with %s", last)
	}
}

// Drafts that come in two parts are read to the end: one that was kept again in between is there once, as it is now and
// first, and one that went is not. A daemon that never ends is not asked for ever.
func TestMailDraftsComeInParts(t *testing.T) {
	draftOf := func(text string, updatedMillis int64) *sidecar.MailDraft {
		return &sidecar.MailDraft{Id: sidecar.NewId(), Text: text, UpdatedMillis: updatedMillis}
	}
	newest, middle, gone, oldest := draftOf("newest", 40), draftOf("middle", 30), draftOf("gone", 20), draftOf("oldest", 10)
	asked := [][]sidecar.Id{}
	endless := false
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		ids := params.(*sidecarControlMailDraftsParams).Ids
		asked = append(asked, ids)
		answer := &sidecarControlMailDraftsReply{}
		if len(ids) == 0 {
			answer.Drafts, answer.Rest = []*sidecar.MailDraft{newest, nil, middle}, []sidecar.Id{gone.Id, oldest.Id}
		} else if endless {
			answer.Rest = ids
		} else {
			again := *oldest
			again.Text, again.UpdatedMillis = "again", 50
			answer.Drafts = []*sidecar.MailDraft{&again}
		}
		encoded, err := json.Marshal(answer)
		if err != nil {
			return err
		}
		return json.Unmarshal(encoded, reply)
	}}}
	drafts, err := backend.drafts(t.Context())
	texts := []string{}
	for _, draft := range drafts {
		texts = append(texts, draft.Text)
	}
	if err != nil || strings.Join(texts, " ") != "again newest middle" || len(asked) != 2 || !slices.Equal(asked[1], []sidecar.Id{gone.Id, oldest.Id}) {
		t.Errorf("the drafts are %q after %v: %v", texts, asked, err)
	}
	asked, endless = nil, true
	if drafts, err := backend.drafts(t.Context()); err == nil || len(asked) != 2 {
		t.Errorf("without an end it has %d drafts after %d calls: %v", len(drafts), len(asked), err)
	}
}

// ur daemon's draft methods, as answer answers them.
type testMailDraftDaemon struct {
	sidecarBackend
	answer func(method string, params any, reply any) error
}

func (self *testMailDraftDaemon) network() string {
	return "a-network"
}

func (self *testMailDraftDaemon) call(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	return self.answer(method, params, reply)
}
