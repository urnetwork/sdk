//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_sent_web_test.go -- the pictures of a message that are on the web:
// nothing asks for them before the person does, each is asked for once, and they
// go with the message.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A message of count pictures on the web.
func testMailWebMessage(count int) *sidecar.MailSentMessage {
	message := &sidecar.MailSentMessage{Html: true, LeftOut: &sidecar.MailSentLeftOut{}}
	for i := range count {
		message.Pictures = append(message.Pictures, &sidecar.MailSentPicture{Host: "cdn.example"})
		message.Blocks = append(message.Blocks, &sidecar.MailSentBlock{Kind: sidecar.MailSentBlockPicture, Picture: i + 1})
	}
	return message
}

// What each picture of numbers is: its byte, or why it is none.
func testMailWebRead(t *testing.T, message *testMailMessage, id string, numbers ...int) []string {
	t.Helper()
	answers := []string{}
	pictures := &testMailPictures{pictures: make(chan *SidecarMailPictureCopy, 1)}
	for _, number := range numbers {
		message.ReadPicture(id, number, pictures)
		picture := pictures.take(t)
		if picture.ErrorId == "" && (len(picture.Data) == 0 || picture.Data[0] != byte(number)) || picture.Number != number {
			t.Errorf("picture %d is %+v", number, picture)
		}
		answers = append(answers, picture.ErrorId)
	}
	return answers
}

func TestMailWebPicturesComeWhenAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) {
			if id == testMailId(0) {
				return testMailWebMessage(0), nil
			}
			return testMailWebMessage(6), nil
		}
		box.loadedDelay = time.Second
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		id := testMailId(2)
		now := message.act(message.show(2), message.Start)
		if now.WebPictures != SidecarMailWebPicturesOffered || now.WebPictureLoad != 0 {
			t.Errorf("before it is asked, %q after %d", now.WebPictures, now.WebPictureLoad)
		}
		if got := testMailWebRead(t, message, id, 1); got[0] != SidecarMailPictureFailed || len(testMailHeld(box, &box.pictureLoads))+len(testMailHeld(box, &box.loadedReads)) != 0 {
			t.Errorf("a picture nobody asked for is %v, with %d loads", got, len(testMailHeld(box, &box.pictureLoads)))
		}
		content := message.contentCount
		message.LoadPictures()
		time.Sleep(time.Millisecond)
		if snapshot := message.GetSnapshot(); snapshot.WebPictures != SidecarMailWebPicturesLoading || snapshot.WebPictureLoad != 1 {
			t.Errorf("as they load, %q after %d", snapshot.WebPictures, snapshot.WebPictureLoad)
		}
		// each waits for the one on its way, and a second tap asks for nothing more
		message.LoadPictures()
		if got := testMailWebRead(t, message, id, 1, 2, 3, 4, 5, 6, 7); !slices.Equal(got, []string{"", "", "", "", "", "", SidecarMailPictureFailed}) {
			t.Errorf("they are %q", got)
		}
		now = message.act(message.LoadPictures)
		reads := slices.Sorted(slices.Values(testMailHeld(box, &box.loadedReads)))
		if now.WebPictures != SidecarMailWebPicturesLoaded || !slices.Equal(reads, []int{1, 2, 3, 4, 5, 6}) || testMailHeld(box, &box.loadedAtOnce) != sidecar.DefaultMailSentWebSettings().AtOnceMaxCount {
			t.Errorf("%q, %v read, %d at once", now.WebPictures, reads, testMailHeld(box, &box.loadedAtOnce))
		}
		if message.contentCount != content {
			t.Errorf("the message's words crossed %d times for its pictures", message.contentCount-content)
		}
		// away and back: they are here still, and its sender hears nothing
		message.act(message.Stop)
		now = message.act(message.Start)
		if got := testMailWebRead(t, message, id, 6); got[0] != "" || now.WebPictures != SidecarMailWebPicturesLoaded || len(testMailHeld(box, &box.pictureLoads)) != 1 {
			t.Errorf("back on the page, %q, %q with %d loads", got, now.WebPictures, len(testMailHeld(box, &box.pictureLoads)))
		}
		// as text it has none to offer
		if now = message.act(func() { message.ShowAsText(true) }); now.WebPictures != SidecarMailWebPicturesNone {
			t.Errorf("as text, %q", now.WebPictures)
		}
		message.act(func() { message.ShowAsText(false) })
		// another message, one with none, and this one again: each has its own tap
		if now = message.act(message.show(1)); now.WebPictures != SidecarMailWebPicturesOffered || now.WebPictureLoad != 0 {
			t.Errorf("another message, %q", now.WebPictures)
		}
		if now = message.act(message.show(0), message.LoadPictures); now.WebPictures != SidecarMailWebPicturesNone {
			t.Errorf("a message with none, %q", now.WebPictures)
		}
		now = message.act(message.show(2))
		if got := testMailWebRead(t, message, id, 1); got[0] != SidecarMailPictureFailed || now.WebPictures != SidecarMailWebPicturesOffered || len(testMailHeld(box, &box.pictureLoads)) != 1 {
			t.Errorf("the message again, %q, %q with %d loads", got, now.WebPictures, len(testMailHeld(box, &box.pictureLoads)))
		}
	})
}

// What did not come is asked for again at the next tap, and nothing else is.
func TestMailWebPicturesThatDoNotCome(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailWebMessage(4), nil }
		away := true
		box.loadedOf = func(number int) (*SidecarMailPictureCopy, error) {
			switch {
			case number == 2:
				return &SidecarMailPictureCopy{Number: number, ErrorId: SidecarMailPictureRefused}, nil
			case number == 3 && away:
				return nil, errors.New("away")
			}
			return &SidecarMailPictureCopy{Number: number, Type: "image/png", Data: []byte{byte(number)}}, nil
		}
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		id := testMailId(2)
		message.act(message.show(2), message.Start)
		box.do(func() { box.pictureLoad = func() (string, error) { return "", errors.New("no exit in time") } })
		if now := message.act(message.LoadPictures); now.WebPictures != SidecarMailWebPicturesFailed || len(testMailHeld(box, &box.loadedReads)) != 0 {
			t.Errorf("a load that did not begin: %q, %v", now.WebPictures, testMailHeld(box, &box.loadedReads))
		}
		box.do(func() { box.pictureLoad = nil })
		if now := message.act(message.LoadPictures); now.WebPictures != SidecarMailWebPicturesFailed || now.WebPictureLoad != 2 {
			t.Errorf("one that did not come: %q after %d", now.WebPictures, now.WebPictureLoad)
		}
		if got := testMailWebRead(t, message, id, 1, 2, 3, 4); !slices.Equal(got, []string{"", SidecarMailPictureRefused, SidecarMailPictureFailed, ""}) {
			t.Errorf("they are %q", got)
		}
		box.do(func() { away, box.loadedReads = false, nil })
		if now := message.act(message.LoadPictures); now.WebPictures != SidecarMailWebPicturesLoaded || !slices.Equal(testMailHeld(box, &box.loadedReads), []int{3}) {
			t.Errorf("asked again: %q, %v", now.WebPictures, testMailHeld(box, &box.loadedReads))
		}
		if got := testMailWebRead(t, message, id, 1, 2, 3); !slices.Equal(got, []string{"", SidecarMailPictureRefused, ""}) {
			t.Errorf("then they are %q", got)
		}

		// this device has no way out: it says so, and there is nothing to tap
		box.do(func() { box.pictureLoad = func() (string, error) { return "", nil } })
		message.act(message.show(1))
		if now := message.act(message.LoadPictures); now.WebPictures != SidecarMailWebPicturesOff {
			t.Errorf("without a way out: %q", now.WebPictures)
		}
		if message.act(message.LoadPictures); len(testMailHeld(box, &box.pictureLoads)) != 4 {
			t.Errorf("%d loads", len(testMailHeld(box, &box.pictureLoads)))
		}
	})
}

// A browser's page has no exit and says so at once, with nothing to tap that could not work. Paired with the device
// that has the mail, it has them loaded there.
func TestMailWebPicturesInABrowser(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for want, place := range map[string]*sidecarDeskPlace{
			SidecarMailWebPicturesBrowser: {mode: sidecarDeskPlaceStore},
			SidecarMailWebPicturesLoaded:  {mode: sidecarDeskPlacePaired, receiver: "Home Mac", receiverOnline: true},
		} {
			box := newTestMailbox(3)
			box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailWebMessage(1), nil }
			box.book.place = place
			settings := defaultSidecarMailMessageSettings()
			if settings.InBrowser {
				t.Error("this is no browser")
			}
			settings.InBrowser = true
			message := newSidecarMailMessageViewController(ownerCtx, box, newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings()), settings)
			message.ShowMessage(testMailId(2))
			message.Start()
			sidecarViewSettle()
			first := message.GetSnapshot().WebPictures
			message.LoadPictures()
			sidecarViewSettle()
			loads := len(testMailHeld(box, &box.pictureLoads))
			if now := message.GetSnapshot().WebPictures; now != want || (first == want) != (loads == 0) {
				t.Errorf("a %s page says %q, and then %q after %d loads", place.mode, first, now, loads)
			}
			message.Close()
		}
	})
}

// A source that loads none offers none.
func TestMailWebPicturesNeedASourceForThem(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailWebMessage(1), nil }
		source := struct {
			sidecarMailMessageSource
			sidecarMailSentSource
		}{box, box}
		desk := newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings())
		message := newSidecarMailMessageViewController(ownerCtx, source, desk, defaultSidecarMailMessageSettings())
		defer message.Close()
		message.ShowMessage(testMailId(2))
		message.Start()
		message.LoadPictures()
		sidecarViewSettle()
		if now := message.GetSnapshot(); now.WebPictures != SidecarMailWebPicturesOff || now.WebPictureLoad != 0 || len(testMailHeld(box, &box.pictureLoads)) != 0 {
			t.Errorf("it offers %q with %d loads", now.WebPictures, len(testMailHeld(box, &box.pictureLoads)))
		}
	})
}

// They go with the message, the page and the member, and a load that is out ends
// with them.
func TestMailWebPicturesGoWithTheMessage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailWebMessage(6), nil }
		box.loadedDelay = 10 * time.Second
		message := newTestMailMessage(t, ownerCtx, box)
		id := testMailId(2)
		message.act(message.show(2), message.Start)
		pictures := &testMailPictures{pictures: make(chan *SidecarMailPictureCopy, 8)}
		for name, leave := range map[string]func(){
			"another message": func() { message.ShowMessage(testMailId(1)) },
			"stopped":         message.Stop,
		} {
			message.act(message.Start, message.show(2))
			box.do(func() { box.loadedReads = nil })
			message.LoadPictures()
			message.ReadPicture(id, 1, pictures)
			time.Sleep(time.Second)
			start := time.Now()
			leave()
			if picture := pictures.take(t); picture.ErrorId != SidecarMailPictureFailed || time.Since(start) != 0 {
				t.Errorf("%s: it is %+v after %s", name, picture, time.Since(start))
			}
			message.act(message.Start, message.show(2))
			box.do(func() {
				if len(box.loadedReads) != 4 || box.loadedNow != 0 {
					t.Errorf("%s: %v were read, %d still are", name, box.loadedReads, box.loadedNow)
				}
			})
			if now := message.GetSnapshot(); now.WebPictures != SidecarMailWebPicturesOffered {
				t.Errorf("%s: back again it is %q", name, now.WebPictures)
			}
		}
		message.act(message.LoadPictures)
		if got := testMailWebRead(t, message, id, 1); got[0] != "" {
			t.Fatalf("it is %q", got)
		}
		box.do(func() { box.left = true })
		if got := testMailWebRead(t, message, id, 1); got[0] != SidecarMailPictureFailed || message.web.get(1) != nil {
			t.Errorf("another member has %q", got)
		}
		message.Close()
		if message.ReadPicture(id, 1, pictures); pictures.take(t).ErrorId != SidecarMailPictureFailed {
			t.Error("a closed page answered")
		}
	})
}

// What is held of them is bounded: past it a picture is one this device does not
// show.
func TestMailWebPicturesAreHeldToTheirBytes(t *testing.T) {
	web := &sidecarMailWebPictures{}
	ctx, cancel := context.WithCancel(t.Context())
	numbers := web.begin([]int{1, 2, 3}, cancel)
	for _, number := range numbers {
		web.take(ctx, &SidecarMailPictureCopy{Number: number, Data: make([]byte, 4)}, 8)
	}
	if web.get(1).copy.ErrorId != "" || web.get(2).copy.ErrorId != "" || web.get(3).copy.ErrorId != SidecarMailPictureRefused || web.get(3).copy.Data != nil || web.byteCount != 8 {
		t.Errorf("they are %+v, %+v, %+v", web.get(1).copy, web.get(2).copy, web.get(3).copy)
	}
	if all, ok := web.end(ctx); !all || !ok || ctx.Err() == nil {
		t.Errorf("the load ended with %t, %t", all, ok)
	}
	if web.drop(); web.get(1) != nil || web.byteCount != 0 {
		t.Error("they are held still")
	}
}
