//go:build !ios_extension && !js

package sdk

// The sheets of file links, over a source that stands in.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// Answers each call after a second.
type testFileLinksSource struct {
	testKeptSource
	links   []*sidecarFileLinkRead
	made    *sidecarFileLinkMade
	callErr error
	// the bytes a get has before it ends with callErr
	came   int64
	closes int
}

func (self *testFileLinksSource) whileId() string { return SidecarFileLinkWhileAppOpen }

func (self *testFileLinksSource) list(ctx context.Context) (links []*sidecarFileLinkRead, err error) {
	self.set(func() {
		self.reads += 1
		links, err = self.links, self.readErr
	})
	return
}

func (self *testFileLinksSource) wait(ctx context.Context, format string, args ...any) (err error) {
	if _, err := self.answer(ctx, format, args...); err != nil {
		return err
	}
	self.set(func() { err = self.callErr })
	return
}

func (self *testFileLinksSource) make(ctx context.Context, args *sidecarFileLinkArgs) (*sidecarFileLinkMade, error) {
	if err := self.wait(ctx, "make %s %s %d %s", args.path, args.name, args.uses, args.expires); err != nil {
		return nil, err
	}
	return self.made, nil
}

func (self *testFileLinksSource) end(ctx context.Context, token string) error {
	return self.wait(ctx, "end %s", token)
}

func (self *testFileLinksSource) drop(path string) { sidecar.DropSharePart(path) }

func (self *testFileLinksSource) close() {
	self.set(func() { self.closes += 1 })
}

func (self *testFileLinksSource) get(ctx context.Context, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) (string, error) {
	if err := os.WriteFile(path+".part", []byte("part"), 0o600); err != nil {
		return "", err
	}
	if 0 < self.came {
		progress(self.came, 100)
	}
	return path, self.wait(ctx, "get %s", filepath.Base(path))
}

type testFileLinksPage struct {
	*SidecarFileLinksViewController
	source *testFileLinksSource
	member *testShownMember
	app    *sidecarTestApp[SidecarFileLinksSnapshot]
}

func (self *testFileLinksPage) FileLinksViewChanged() { self.app.changed() }

func (self *testFileLinksPage) settled() *SidecarFileLinksSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

// What is shown while the source's answer is still to come, which settled doesn't see: it lets a minute pass.
func (self *testFileLinksPage) during() *SidecarFileLinksSnapshot {
	synctest.Wait()
	return self.app.read()
}

func (self *testFileLinksPage) after(wait time.Duration) *SidecarFileLinksSnapshot {
	time.Sleep(wait)
	return self.settled()
}

func (self *testFileLinksPage) calls() (calls []string) {
	self.source.set(func() { calls, self.source.calls = self.source.calls, nil })
	return
}

func testFileLinksShown(t *testing.T, test func(t *testing.T, page *testFileLinksPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testFileLinksPage{source: &testFileLinksSource{links: []*sidecarFileLinkRead{
			{token: "later", name: "b.pdf", usesLeft: -1, endsAt: 2000, serving: true},
			{token: "sooner", name: "a.pdf", uses: 10, usesLeft: 9, endsAt: 1000, serving: true},
		}}, member: &testShownMember{}}
		page.SidecarFileLinksViewController = newSidecarFileLinksViewController(ownerCtx, page.member, page.source, defaultSidecarFileLinksSettings())
		page.app = &sidecarTestApp[SidecarFileLinksSnapshot]{
			t: t, since: page.GetSnapshotSince, versionOf: func(snapshot *SidecarFileLinksSnapshot) int64 { return snapshot.Version },
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func testFileLinkText() string {
	token, secret := sidecar.NewShareCredentials()
	return sidecar.FormatShareLink("abcdefghij", token, sidecar.NewId(), secret)
}

func TestFileLinksAreListedAndEnded(t *testing.T) {
	testFileLinksShown(t, func(t *testing.T, page *testFileLinksPage) {
		now := page.settled()
		if now.Count != 2 || now.Links.Get(0).Name != "a.pdf" || now.Links.Get(0).UseLeftCount != 9 || now.Links.Get(1).UseLeftCount != -1 || now.WhileId != SidecarFileLinkWhileAppOpen {
			t.Fatalf("%+v", now)
		}
		page.EndLink("sooner")
		page.EndLink("sooner")
		page.EndLink("nobody's")
		if now := page.during(); !now.Links.Get(0).Ending || now.Links.Get(1).Ending {
			t.Error("the link that ends is not marked, or another is")
		}
		page.source.set(func() { page.source.links = page.source.links[:1] })
		if now := page.after(2 * time.Second); now.Count != 1 || now.Links.Get(0).Id != "later" || now.EndErrorId != "" {
			t.Errorf("after the end: %+v", now)
		}
		if calls := page.calls(); !reflect.DeepEqual(calls, []string{"end sooner"}) {
			t.Errorf("%q", calls)
		}
		page.source.set(func() { page.source.callErr = errors.New("no") })
		page.EndLink("later")
		if now := page.after(2 * time.Second); now.Count != 1 || now.Links.Get(0).Ending || now.EndErrorId != SidecarFileLinkErrorFailed {
			t.Errorf("an end that failed: %+v", now)
		}
	})
}

// The secret crosses by GetMadeLink alone, as long as the sheet is open, and survives the app being left to send it.
func TestFileLinkMadeIsAnsweredOnlyWhileItsSheetIsOpen(t *testing.T) {
	testFileLinksShown(t, func(t *testing.T, page *testFileLinksPage) {
		link := testFileLinkText()
		page.source.made = &sidecarFileLinkMade{token: "new", link: link, uses: 1, endsAt: 3000}
		page.MakeLink("/tmp/copy", "a.pdf", SidecarFileLinkUsesOnce, SidecarFileLinkDay)
		page.MakeLink("/tmp/other", "b.pdf", SidecarFileLinkUsesOnce, SidecarFileLinkDay)
		if now := page.during(); now.MakeStepId != SidecarFileLinkStepRuns || page.GetMadeLink() != "" {
			t.Errorf("as it is made: %+v", now)
		}
		now := page.after(2 * time.Second)
		if now.MakeStepId != SidecarFileLinkStepDone || now.MadeUseCount != 1 || now.MadeEndsAtMillis != 3000 || page.GetMadeLink() != link {
			t.Errorf("made: %+v", now)
		}
		if calls := page.calls(); !reflect.DeepEqual(calls, []string{"make /tmp/copy a.pdf 1 24h0m0s"}) {
			t.Errorf("%q", calls)
		}
		_, secret, _ := strings.Cut(link, "#")
		if encoded, err := json.Marshal(now); err != nil || strings.Contains(string(encoded), secret) || strings.Contains(fmt.Sprintf("%+v", now), secret) {
			t.Errorf("the snapshot has the link, or %v", err)
		}
		page.Stop()
		page.settled()
		page.Start()
		if page.settled(); page.GetMadeLink() != link {
			t.Error("the link went as the app was left")
		}
		page.CloseMade()
		if now := page.settled(); now.MakeStepId != SidecarFileLinkStepNone || page.GetMadeLink() != "" {
			t.Errorf("after its sheet closed: %+v", now)
		}

		page.MakeLink("/tmp/copy", "a.pdf", SidecarFileLinkUsesOnce, SidecarFileLinkDay)
		page.after(2 * time.Second)
		page.member.left.Store(true)
		if page.GetMadeLink() != "" || page.settled().MakeStepId != SidecarFileLinkStepNone {
			t.Error("the next member reads the link")
		}
	})
}

func TestFileLinkMadeIsForgottenAtTheClose(t *testing.T) {
	testFileLinksShown(t, func(t *testing.T, page *testFileLinksPage) {
		page.source.made = &sidecarFileLinkMade{token: "new", link: testFileLinkText(), uses: 1, endsAt: 3000}
		page.MakeLink("/tmp/copy", "a.pdf", SidecarFileLinkUsesOnce, SidecarFileLinkDay)
		page.after(2 * time.Second)
		page.Close()
		if page.GetMadeLink() != "" {
			t.Error("a closed controller answers the link")
		}
		sidecarViewSettle()
		page.source.set(func() {
			if page.source.closes != 1 {
				t.Errorf("the source was closed %d times", page.source.closes)
			}
		})
	})
}

func TestFileLinkIsOpened(t *testing.T) {
	testFileLinksShown(t, func(t *testing.T, page *testFileLinksPage) {
		path := filepath.Join(t.TempDir(), "saved.pdf")
		left := func() bool {
			_, err := os.Lstat(path + ".part")
			return err == nil
		}
		page.OpenLink("https://ur.io/abc", path)
		if now := page.settled(); now.OpenStepId != SidecarFileLinkStepFailed || now.OpenErrorId != SidecarFileLinkErrorNoLink {
			t.Errorf("no link: %+v", now)
		}
		link := " " + testFileLinkText() + "\n"
		page.source.set(func() { page.source.came, page.source.callErr = 40, sidecar.ErrShareRefused })
		page.OpenLink(link, path)
		if now := page.during(); now.OpenStepId != SidecarFileLinkStepRuns || now.OpenByteCount != 40 || now.OpenTotalByteCount != 100 {
			t.Errorf("as it comes: %+v", now)
		}
		if now := page.after(2 * time.Second); now.OpenErrorId != SidecarFileLinkErrorCutOff || !left() {
			t.Errorf("cut off: %+v", now)
		}
		// again, from where it was
		page.source.set(func() { page.source.callErr = nil })
		page.OpenLink(link, path)
		if now := page.after(2 * time.Second); now.OpenStepId != SidecarFileLinkStepDone || now.OpenErrorId != "" || now.OpenedFile != path {
			t.Errorf("saved: %+v", now)
		}
		// the person leaves while the next one comes, and nothing of it stays
		page.OpenLink(link, path)
		if now := page.during(); now.OpenStepId != SidecarFileLinkStepRuns || !left() {
			t.Errorf("as the next one comes: %+v, a part there: %t", now, left())
		}
		page.CloseOpened()
		if now := page.after(2 * time.Second); now.OpenStepId != SidecarFileLinkStepNone || left() {
			t.Errorf("after the sheet closed: %+v, a part left: %t", now, left())
		}
	})
}

func TestFileLinkErrorsAreToldApart(t *testing.T) {
	refused := func(known error) error {
		return sidecarRemoteKnown(&sidecarControlError{Message: "share: " + known.Error()}, known)
	}
	for _, each := range []struct {
		err   error
		began bool
		want  string
	}{
		{nil, false, ""},
		{sidecar.ErrShareOtherNetwork, false, SidecarFileLinkErrorOtherNetwork},
		{sidecar.ErrShareTooLarge, true, SidecarFileLinkErrorTooLarge},
		{sidecar.ErrShareSpent, false, SidecarFileLinkErrorSpent},
		{sidecar.ErrShareChanged, false, SidecarFileLinkErrorChanged},
		{sidecar.ErrShareRefused, false, SidecarFileLinkErrorEnded},
		{sidecar.ErrShareRefused, true, SidecarFileLinkErrorCutOff},
		{&sidecar.SocketCodeError{Err: sidecar.ErrSocketNoListener}, false, SidecarFileLinkErrorNotServed},
		{&sidecar.SocketCodeError{Err: sidecar.ErrSocketDenied}, false, SidecarFileLinkErrorNotAllowed},
		{&sidecar.SocketCodeError{Err: sidecar.ErrSocketUnavailable}, false, SidecarFileLinkErrorOffline},
		{errSidecarRemoteOffline, false, SidecarFileLinkErrorOffline},
		{refused(sidecar.ErrShareFileChanged), false, SidecarFileLinkErrorFileChanged},
		{fmt.Errorf("%w: it is there", sidecar.ErrSharePart), false, SidecarFileLinkErrorExists},
		{sidecar.ErrShareNotFile, false, SidecarFileLinkErrorNoFile},
		{errors.New("something else"), true, SidecarFileLinkErrorFailed},
	} {
		if got := sidecarFileLinkErrorId(each.err, each.began); got != each.want {
			t.Errorf("%v is %q, not %q", each.err, got, each.want)
		}
	}
}
