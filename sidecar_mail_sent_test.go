//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A message with a heading, a link whose words name another place, one to write
// to, a picture inside it and one on the web.
func testMailSentMessage() *sidecar.MailSentMessage {
	return &sidecar.MailSentMessage{
		Html: true,
		Blocks: []*sidecar.MailSentBlock{
			{Kind: sidecar.MailSentBlockHeading, Level: 1, Spans: []*sidecar.MailSentSpan{{Text: "Your order"}}},
			{Kind: sidecar.MailSentBlockParagraph, Quote: 1, Spans: []*sidecar.MailSentSpan{
				{Text: "See ", Italic: true}, {Text: "bank.example", Bold: true, Link: 1}, {Text: " or "}, {Text: "write", Link: 2},
			}},
			{Kind: sidecar.MailSentBlockItem, List: 1, Number: 3, Spans: []*sidecar.MailSentSpan{{Text: "three"}}},
			{Kind: sidecar.MailSentBlockPicture, Picture: 1, Link: 1},
			{Kind: sidecar.MailSentBlockPicture, Picture: 2},
		},
		Links: []*sidecar.MailSentLink{
			{Url: "https://shop.example/a", Host: "shop.example", OtherHost: "bank.example"},
			{MailTo: &sidecar.MailSentMailTo{To: []string{"help@shop.example", "no address"}, Cc: []string{"copy@shop.example"}, Subject: "Order\n7", Text: "Hello"}},
		},
		Pictures: []*sidecar.MailSentPicture{{Text: "Logo", Width: 40, Height: 20, Inside: true}, {Host: "cdn.example"}},
		LeftOut:  &sidecar.MailSentLeftOut{},
	}
}

// A daemon's answer with holes in every list leaves them out, and the rest stands
// under its own numbers.
func TestSidecarDeskSentWithHoles(t *testing.T) {
	message := &sidecar.MailSentMessage{
		Html: true,
		Blocks: []*sidecar.MailSentBlock{
			nil,
			{Kind: sidecar.MailSentBlockParagraph, Spans: []*sidecar.MailSentSpan{nil, {Text: "one", Link: 1}, {Text: "two", Link: 2}, {Text: "none", Link: 9}}},
			{Kind: sidecar.MailSentBlockPicture, Picture: 1, Link: 1},
			{Kind: sidecar.MailSentBlockPicture, Picture: 2},
		},
		Links:     []*sidecar.MailSentLink{nil, {Url: "https://shop.example/a", Host: "shop.example"}},
		Pictures:  []*sidecar.MailSentPicture{nil, {Host: "cdn.example"}},
		Files:     []*sidecar.MailSentFile{nil, {Number: 2, Name: "lease.pdf", Type: "application/pdf"}},
		FileCount: 2,
	}
	sent := sidecarDeskSentOf(message)
	text := testMailSentText(&SidecarMailContent{Blocks: sent.blocks})
	want := "paragraph 0 0 0 0:onetwo[2]none\npicture 0 0 0 0:\npicture 0 0 0 0:picture 2 false cdn.example"
	if text != want || len(sent.files) != 1 || sent.files[0].Number != 2 || sent.webPictureCount != 1 {
		t.Errorf("it is %q with %d files and %d pictures from the web", text, len(sent.files), sent.webPictureCount)
	}
	if sent := sidecarDeskSentOf(&sidecar.MailSentMessage{Files: message.Files}); len(sent.files) != 1 || sent.blocks.Len() != 0 {
		t.Errorf("without HTML it has %d files", len(sent.files))
	}
}

func testMailSentText(content *SidecarMailContent) string {
	if content == nil {
		return "none"
	}
	lines := []string{}
	for _, block := range content.Blocks.getAll() {
		line := fmt.Sprintf("%s %d %d %d %d:", block.Kind, block.Level, block.Quote, block.List, block.Number)
		for _, span := range block.Spans.getAll() {
			line += span.Text
			if span.Link != nil {
				line += fmt.Sprintf("[%d]", span.Link.Number)
			}
		}
		if block.Picture != nil {
			line += fmt.Sprintf("picture %d %t %s", block.Picture.Number, block.Picture.Inside, block.Picture.Host)
		}
		if block.Link != nil {
			line += fmt.Sprintf("[%d]", block.Link.Number)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// A message with HTML shows as it was sent, and as its text where the person asks
// for that, for this visit alone.
func TestMailMessageShowsWhatWasSent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailSentMessage(), nil }
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		now := message.act(message.show(2), message.Start)
		want := strings.Join([]string{
			"heading 1 0 0 0:Your order", "paragraph 0 1 0 0:See bank.example[1] or write[2]", "item 0 0 1 3:three",
			"picture 0 0 0 0:picture 1 true [1]", "picture 0 0 0 0:picture 2 false cdn.example",
		}, "\n")
		if text := testMailSentText(message.content); text != want {
			t.Fatalf("it shows\n%s", text)
		}
		if !now.CanShowAsText || now.AsText || message.text() != "" || message.content.WebPictureCount != 1 || message.content.LeftOut != SidecarMailLeftOutNone {
			t.Errorf("it is %+v with %+v", now, message.content)
		}
		link := message.content.Blocks.Get(1).Spans.Get(1).Link
		if link.Url != "https://shop.example/a" || link.Host != "shop.example" || link.OtherHost != "bank.example" || link.MailTo != nil {
			t.Errorf("a link is %+v", link)
		}
		if mailTo := message.content.Blocks.Get(1).Spans.Get(3).Link; mailTo.Url != "" || mailTo.MailTo == nil {
			t.Errorf("a link to write to is %+v", mailTo)
		}
		// another read of the same crosses nothing
		count := message.contentCount
		if now = message.act(message.Refresh); !now.KeepContent || message.contentCount != count {
			t.Errorf("read again its words crossed %d times", message.contentCount-count)
		}
		now = message.act(func() { message.ShowAsText(true) })
		if !now.AsText || !now.CanShowAsText || message.text() != "Still on?" || message.content.Blocks.Len() != 0 {
			t.Errorf("as text it is %+v with %q", now, message.text())
		}
		now = message.act(func() { message.ShowAsText(false) })
		if now.AsText || testMailSentText(message.content) != want {
			t.Errorf("back it is\n%s", testMailSentText(message.content))
		}
		message.act(func() { message.ShowAsText(true) })
		if now = message.act(message.show(1)); now.AsText || testMailSentText(message.content) != want {
			t.Error("the next message shows as text")
		}
	})
}

// What cannot be shown as it was sent is its text, with the line that says so
// where the message has more than that.
func TestMailMessageFallsBackToItsText(t *testing.T) {
	for _, vector := range []struct {
		name    string
		sent    func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error)
		leftOut string
		blocks  bool
	}{
		{"no html", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			return &sidecar.MailSentMessage{}, nil
		}, SidecarMailLeftOutNone, false},
		{"broken", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			message.Broken = true
			return message, nil
		}, SidecarMailLeftOutText, false},
		{"not read", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			return nil, errors.New("away")
		}, SidecarMailLeftOutText, false},
		{"a form alone", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			return &sidecar.MailSentMessage{Html: true, LeftOut: &sidecar.MailSentLeftOut{Forms: 2}}, nil
		}, SidecarMailLeftOutParts, false},
		{"a form", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			message.LeftOut.Forms = 1
			return message, nil
		}, SidecarMailLeftOutParts, true},
		{"cut", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			message.LeftOut.Forms, message.LeftOut.End = 1, true
			return message, nil
		}, SidecarMailLeftOutEnd, true},
		// nothing a person reads is missing
		{"hidden", func(message *sidecar.MailSentMessage) (*sidecar.MailSentMessage, error) {
			message.LeftOut.Hidden, message.LeftOut.Trackers, message.LeftOut.Links = 1, 1, 1
			return message, nil
		}, SidecarMailLeftOutNone, true},
	} {
		t.Run(vector.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				box := newTestMailbox(3)
				box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return vector.sent(testMailSentMessage()) }
				message := newTestMailMessage(t, ownerCtx, box)
				defer message.Close()
				now := message.act(message.show(2), message.Start, func() { message.ShowAsText(!vector.blocks) })
				if now.CanShowAsText != vector.blocks || now.AsText || 0 < message.content.Blocks.Len() != vector.blocks || message.content.LeftOut != vector.leftOut {
					t.Errorf("it is %+v with %+v", now, message.content)
				}
				if text := message.text(); text == "" != vector.blocks {
					t.Errorf("its text is %q", text)
				}
			})
		})
	}
}

// A message that could not be read as it was sent is shown as its text, and as it was sent once it can be, with no pull. It
// is asked for more and more rarely until then, not while the screen is away, and not again once it came.
func TestMailMessageAsSentIsReadAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		reads, isAway := atomic.Int64{}, atomic.Bool{}
		isAway.Store(true)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) {
			reads.Add(1)
			if isAway.Load() {
				return nil, errors.New("away")
			}
			return testMailSentMessage(), nil
		}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		if now := message.act(message.show(2), message.Start); now.CanShowAsText || message.content.LeftOut != SidecarMailLeftOutText || message.text() == "" {
			t.Fatalf("away: it is %+v with %+v", now, message.content)
		}
		sidecarViewSettle()
		read := reads.Load()
		time.Sleep(10 * time.Minute)
		if count, limit := reads.Load()-read, int64(10*time.Minute/sidecarViewAgainIntervalMax)+1; count == 0 || limit < count {
			t.Errorf("it was read %d times in 10 minutes, not 1 to %d", count, limit)
		}
		message.Stop()
		sidecarViewSettle()
		read = reads.Load()
		time.Sleep(10 * time.Minute)
		if count := reads.Load() - read; count != 0 {
			t.Errorf("a screen that is away read it %d times", count)
		}

		message.act(message.Start)
		isAway.Store(false)
		if now := message.act(sidecarViewSettle); !now.CanShowAsText || now.AsText || message.content.Blocks.Len() == 0 || message.content.LeftOut != SidecarMailLeftOutNone {
			t.Errorf("once it can be read: it is %+v with %+v", now, message.content)
		}
		read = reads.Load()
		time.Sleep(10 * time.Minute)
		if count := reads.Load() - read; count != 0 {
			t.Errorf("a message that came was read %d times more", count)
		}
	})
}

type testMailPictures struct {
	pictures chan *SidecarMailPictureCopy
}

func (self *testMailPictures) Result(picture *SidecarMailPictureCopy, err error) {
	self.pictures <- picture
}

func (self *testMailPictures) take(t *testing.T) *SidecarMailPictureCopy {
	t.Helper()
	select {
	case picture := <-self.pictures:
		return picture
	case <-time.After(time.Minute):
		t.Fatal("no answer")
		return nil
	}
}

// ur.io's page takes a picture that came inside the message once, and has none of another message, of the web, or of a
// screen that closed.
func TestMailMessagePictureOfThePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailSentMessage(), nil }
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		files := newSidecarPageFiles(defaultSidecarPageFilesSettings())
		message.act(message.show(2), message.Start)
		name := message.takePagePicture(testMailId(2), 1, files)
		if data, err := files.take(name); err != nil || len(data) != 3 {
			t.Fatalf("the page took %d bytes: %v", len(data), err)
		}
		if _, err := files.take(name); err == nil {
			t.Error("it was taken twice")
		}
		for _, other := range []struct {
			id     string
			number int
		}{{testMailId(2), 2}, {testMailId(2), 0}, {testMailId(1), 1}} {
			if name := message.takePagePicture(other.id, other.number, files); name != "" {
				t.Errorf("%+v is %s", other, name)
			}
		}
		// one that nobody took goes with the screen
		left := message.takePagePicture(testMailId(2), 1, files)
		message.Close()
		time.Sleep(time.Second)
		if _, err := files.take(left); left == "" || err == nil {
			t.Errorf("%q outlived the screen", left)
		}
		if name := message.takePagePicture(testMailId(2), 1, files); name != "" {
			t.Error("a closed screen read a picture")
		}
	})
}

// A picture is read as it is asked for, answers once, and is nobody's once the
// message, the screen or the member went.
func TestMailMessagePictures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailSentMessage(), nil }
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		pictures := &testMailPictures{pictures: make(chan *SidecarMailPictureCopy, 8)}
		message.act(message.show(2), message.Start)
		if len(testMailHeld(box, &box.pictureReads)) != 0 {
			t.Error("a picture was read that nobody asked for")
		}
		message.ReadPicture(testMailId(2), 1, pictures)
		if picture := pictures.take(t); picture.ErrorId != "" || picture.Number != 1 || len(picture.Data) != 3 {
			t.Errorf("it is %+v", picture)
		}
		// one from the web and one that is not there ask for nothing
		for _, number := range []int{2, 3, 0, -1} {
			message.ReadPicture(testMailId(2), number, pictures)
			if picture := pictures.take(t); picture.ErrorId != SidecarMailPictureFailed || picture.Number != number || picture.Data != nil {
				t.Errorf("%d is %+v", number, picture)
			}
		}
		// nor one of a message that is not the one shown
		message.ReadPicture(testMailId(1), 1, pictures)
		if picture := pictures.take(t); picture.ErrorId != SidecarMailPictureFailed {
			t.Error("another message's picture was read")
		}
		if !slices.Equal(testMailHeld(box, &box.pictureReads), []int{1}) {
			t.Errorf("it read %v", testMailHeld(box, &box.pictureReads))
		}
		box.do(func() { box.pictureDelay = 10 * time.Second })
		for name, leave := range map[string]func(){
			"another message": func() { message.ShowMessage(testMailId(1)) },
			"stopped":         message.Stop,
		} {
			message.act(message.Start, message.show(2))
			message.ReadPicture(testMailId(2), 1, pictures)
			time.Sleep(time.Second)
			start := time.Now()
			leave()
			if picture := pictures.take(t); picture.ErrorId != SidecarMailPictureFailed || picture.Data != nil || time.Since(start) != 0 {
				t.Errorf("%s: it is %+v after %s", name, picture, time.Since(start))
			}
		}
		message.act(message.Start, message.show(2))
		message.ReadPicture(testMailId(2), 1, pictures)
		time.Sleep(time.Second)
		box.do(func() { box.left = true })
		if picture := pictures.take(t); picture.ErrorId != SidecarMailPictureFailed || picture.Data != nil {
			t.Error("another member has the picture")
		}
	})
}

// A link fills in a new message: its addresses, subject and text, from the
// address the sender knows. Nothing goes without the person, and what they leave
// as it is is not kept.
func TestMailComposeFromALink(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		const receipts = "receipts@net.example"
		post := newTestMailPost()
		post.book = testMailOwnBook(testMailSam, receipts)
		post.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailSentMessage(), nil }
		post.change(1, func(mail *sidecarDeskMail) { mail.address = receipts })
		compose := newTestMailCompose(t, ctx, post)
		now := compose.act(compose.Start, func() { compose.WriteFromLink(testMailId(2), 2) })
		if now.State != SidecarMailComposeStateForm || now.Kind != SidecarMailComposeNew || !now.FromLink || now.From != receipts || now.CanDiscard ||
			testMailEntered(now.To) != "help@shop.example" || testMailEntered(now.Cc) != "copy@shop.example" || testMailEntered(now.Bcc) != "" {
			t.Errorf("it is %+v, to %s", now, testMailEntered(now.To))
		}
		compose.checkFields("from a link", "", "", "", "Order 7", "Hello")
		compose.rest()
		compose.act(compose.Close)
		if post.sending() != 0 || len(compose.outbox.current().sends) != 0 {
			t.Error("it was sent or kept")
		}
		// what the person added is theirs
		mine := newTestMailComposeOn(t, ctx, post, compose.desk, compose.outbox)
		mine.act(mine.Start, func() { mine.WriteFromLink(testMailId(2), 2) })
		mine.act(mine.typeIn(sidecarMailFieldText, "Hello, my order"), mine.Close)
		if sends := compose.outbox.current().sends; len(sends) != 1 || sends[0].stage != SidecarMailOutboxDraft {
			t.Errorf("the Outbox has %d", len(sends))
		}
		// a link to the web, one that is not there, and none
		for _, number := range []int{1, 7, -1} {
			none := newTestMailCompose(t, ctx, post)
			if now = none.act(none.Start, func() { none.WriteFromLink(testMailId(2), number) }); now.State != SidecarMailComposeStateGone {
				t.Errorf("link %d is %s", number, now.State)
			}
		}
	})
}

// A block runs as its own first letter does, and one with none as the one before.
func TestSidecarDeskSentSides(t *testing.T) {
	message := &sidecar.MailSentMessage{Html: true}
	for _, text := range []string{"12:30", "(1) Hello", "شكرا 5", "5", "", "עברית", "ok שלום"} {
		message.Blocks = append(message.Blocks, &sidecar.MailSentBlock{Kind: sidecar.MailSentBlockParagraph, Spans: []*sidecar.MailSentSpan{{Text: text}}})
	}
	sides := []bool{}
	for _, block := range sidecarDeskSentOf(message).blocks.getAll() {
		sides = append(sides, block.RightToLeft)
	}
	if !slices.Equal(sides, []bool{false, false, true, true, true, true, false}) {
		t.Errorf("the sides are %v", sides)
	}
}
