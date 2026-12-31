//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Files that are looked for: each ask is written down, and answer says what it finds.
type testFileLook struct {
	*testFileView

	lock   sync.Mutex
	asked  []fileViewSelection
	answer func(asked fileViewSelection) (string, error)
}

func (self *testFileLook) Card(request string) (string, error) {
	asked := fileViewSelection{}
	if err := json.Unmarshal([]byte(request), &asked); err != nil {
		return "", err
	}
	self.lock.Lock()
	self.asked = append(self.asked, asked)
	answer := self.answer
	self.lock.Unlock()
	return answer(asked)
}

// What was asked since the last time.
func (self *testFileLook) take() []fileViewSelection {
	self.lock.Lock()
	defer self.lock.Unlock()
	asked := self.asked
	self.asked = nil
	return asked
}

func testFileLookCards(asked fileViewSelection) (string, error) {
	if asked.Typing {
		return fmt.Sprintf(`{"cards":[{"path":"%s.md","name":"%s.md"}]}`, asked.Query, asked.Query), nil
	}
	return fmt.Sprintf(`{"cards":[{"path":"%s.md","name":"%s.md","preview":"one"},{"path":"by-mail.md","preview":"two"}]}`, asked.Query, asked.Query), nil
}

// In a synctest bubble, on the empty screen of the file search.
func newTestFileLook(t *testing.T, answer func(asked fileViewSelection) (string, error)) (*FileEditorViewController, *testFileLook) {
	source := &testFileLook{
		testFileView: &testFileView{opening: make(chan struct{}, 1), allowOpen: make(chan struct{}), drafts: make(chan string, 2), allowDraft: make(chan struct{}), leaves: make(chan string, 2), changed: make(chan struct{}, 1)},
		answer:       answer,
	}
	view := newFileEditorViewController(t.Context())
	if !view.bind(source) {
		t.Fatal("not bound")
	}
	view.Start()
	view.Show("", "", false)
	return view, source
}

func testFileCardPaths(cards *FileEditorCardList) []string {
	paths := []string{}
	if cards != nil {
		for _, card := range cards.getAll() {
			paths = append(paths, card.Path)
		}
	}
	return paths
}

// Each letter has its names at once, and the whole answer is asked for once, when the
// typing rests. The screen is never locked.
func TestFileViewNamesAtEachLetter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		view, source := newTestFileLook(t, testFileLookCards)
		defer view.Close()
		for _, words := range []string{"r", "re", "rep"} {
			view.Type(words)
			// a field that says the same again asks nothing again
			view.Type(words)
			typed := view.GetView()
			if typed.Busy || !typed.Reading || typed.Words != words || !typed.CanSearch {
				t.Fatalf("while %q is read: %s", words, sidecarTestJson(t, typed))
			}
			synctest.Wait()
			if asked := source.take(); len(asked) != 1 || !asked[0].Typing || asked[0].Query != words || asked[0].Path != "" {
				t.Fatalf("%q asked %+v", words, asked)
			}
			named := view.GetView()
			if !named.Reading || !slices.Equal(testFileCardPaths(named.Cards), []string{words + ".md"}) || named.Cards.Get(0).Preview != "" {
				t.Fatalf("the names of %q: %s", words, sidecarTestJson(t, named))
			}
			time.Sleep(fileLookRest - time.Millisecond)
			synctest.Wait()
			if asked := source.take(); len(asked) != 0 {
				t.Fatalf("before the typing of %q rests: %+v", words, asked)
			}
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if asked := source.take(); len(asked) != 1 || asked[0].Typing || asked[0].Query != "rep" {
			t.Fatalf("at rest: %+v", asked)
		}
		whole := view.GetView()
		if whole.Reading || whole.Busy || !slices.Equal(testFileCardPaths(whole.Cards), []string{"rep.md", "by-mail.md"}) || whole.Cards.Get(0).Preview != "one" {
			t.Fatalf("the whole answer: %s", sidecarTestJson(t, whole))
		}

		view.Type("  ")
		time.Sleep(time.Second)
		synctest.Wait()
		empty := view.GetView()
		if asked := source.take(); len(asked) != 0 || empty.Reading || empty.Cards != nil || empty.Words != "  " || empty.Closed {
			t.Fatalf("no words: %+v, %s", asked, sidecarTestJson(t, empty))
		}
	})
}

// A slow whole answer holds back no letter, and is dropped once something else is looked for.
func TestFileViewShowsTheNewestWordsAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := make(chan struct{})
		view, _ := newTestFileLook(t, func(asked fileViewSelection) (string, error) {
			if !asked.Typing && asked.Query == "old" {
				<-slow
			}
			return testFileLookCards(asked)
		})
		defer view.Close()
		view.Type("old")
		time.Sleep(time.Second)
		synctest.Wait()
		view.Type("new")
		synctest.Wait()
		if now := view.GetView(); !slices.Equal(testFileCardPaths(now.Cards), []string{"new.md"}) || !now.Reading {
			t.Fatalf("while the old answer is read: %s", sidecarTestJson(t, now))
		}
		close(slow)
		synctest.Wait()
		if now := view.GetView(); !slices.Equal(testFileCardPaths(now.Cards), []string{"new.md"}) || !now.Reading {
			t.Fatalf("the old answer: %s", sidecarTestJson(t, now))
		}
		time.Sleep(fileLookRest)
		synctest.Wait()
		if now := view.GetView(); !slices.Equal(testFileCardPaths(now.Cards), []string{"new.md", "by-mail.md"}) || now.Reading {
			t.Fatalf("the new answer: %s", sidecarTestJson(t, now))
		}
		// Search on the keyboard doesn't wait, and what stands stays meanwhile
		view.Search("other", false)
		if now := view.GetView(); now.Busy || !now.Reading || now.Cards.Len() != 2 {
			t.Fatalf("a search: %s", sidecarTestJson(t, now))
		}
		synctest.Wait()
		if now := view.GetView(); now.Reading || !slices.Equal(testFileCardPaths(now.Cards), []string{"other.md", "by-mail.md"}) {
			t.Fatalf("a search's answer: %s", sidecarTestJson(t, now))
		}
	})
}

// A search that fails keeps the names of its own words, and never another search's files.
func TestFileViewLookThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		namesFail, wholeFails := false, false
		view, source := newTestFileLook(t, nil)
		defer view.Close()
		answer := func() {
			source.lock.Lock()
			defer source.lock.Unlock()
			names, whole := namesFail, wholeFails
			source.answer = func(asked fileViewSelection) (string, error) {
				if asked.Typing && names || !asked.Typing && whole {
					return "", errors.New("unavailable")
				}
				return testFileLookCards(asked)
			}
		}
		wait := func() *FileEditorView {
			time.Sleep(fileLookRest)
			synctest.Wait()
			return view.GetView()
		}
		answer()
		view.Type("one")
		if now := wait(); now.Failed != "" || now.Cards.Len() != 2 {
			t.Fatalf("a search: %s", sidecarTestJson(t, now))
		}
		wholeFails = true
		answer()
		view.Type("two")
		if now := wait(); now.Failed != FileEditorActFind || now.Reading || !slices.Equal(testFileCardPaths(now.Cards), []string{"two.md"}) {
			t.Fatalf("the names stand: %s", sidecarTestJson(t, now))
		}
		namesFail = true
		answer()
		view.Type("three")
		if now := wait(); now.Failed != FileEditorActFind || now.Cards != nil {
			t.Fatalf("nothing was read: %s", sidecarTestJson(t, now))
		}
		namesFail, wholeFails = false, false
		answer()
		view.Search("", false)
		if now := wait(); now.Failed != "" || now.Words != "three" || now.Cards.Len() != 2 {
			t.Fatalf("again: %s", sidecarTestJson(t, now))
		}
	})
}

// The repos whose names a browser or a phone put away are looked in too once the person asks for it, and what was found
// stays meanwhile. Other words ask for it anew, and a second try, or the list of all the names, does not.
func TestFileViewSearchesMore(t *testing.T) {
	const line = "2 repos not searched in this browser: Search more"
	synctest.Test(t, func(t *testing.T) {
		fetched, fails := make(chan struct{}), true
		view, source := newTestFileLook(t, func(asked fileViewSelection) (string, error) {
			switch {
			case asked.Typing:
				return `{"cards":[]}`, nil
			case !asked.More:
				return `{"cards":[{"path":"held.md"}],"coverage":["build1 not searched","` + line + `"],"away":{"count":2,"line":"` + line + `"}}`, nil
			}
			<-fetched
			if fails {
				return "", errors.New("unavailable")
			}
			return `{"cards":[{"path":"held.md"},{"path":"away.md"}],"coverage":["build1 not searched"]}`, nil
		})
		defer view.Close()
		wait := func() *FileEditorView {
			time.Sleep(fileLookRest)
			synctest.Wait()
			return view.GetView()
		}
		view.SearchMore()
		synctest.Wait()
		if asked := source.take(); len(asked) != 0 {
			t.Fatalf("nothing to search asked %+v", asked)
		}
		view.Type("plan")
		if now := view.GetView(); now.CanSearchMore || now.SearchingMore || now.AwayCount != 0 {
			t.Fatalf("before the answer: %s", sidecarTestJson(t, now))
		}
		first := wait()
		if first.AwayCount != 2 || first.AwayLine != line || !first.Coverage.Contains(line) || !first.CanSearchMore || first.SearchingMore || first.Reading {
			t.Fatalf("without the two repos: %s", sidecarTestJson(t, first))
		}
		source.take()

		more := func(when string, search func()) {
			t.Helper()
			search()
			// a second press while it is on its way asks nothing
			view.SearchMore()
			if now := view.GetView(); !now.SearchingMore || !now.Reading || now.CanSearchMore || now.Busy || now.Failed != "" || now.AwayCount != 2 || !slices.Equal(testFileCardPaths(now.Cards), []string{"held.md"}) {
				t.Fatalf("%s: %s", when, sidecarTestJson(t, now))
			}
			fetched <- struct{}{}
			synctest.Wait()
			if asked := source.take(); len(asked) != 1 || !asked[0].More || asked[0].Typing || asked[0].Query != "plan" || asked[0].NamesOnly {
				t.Fatalf("%s asked %+v", when, asked)
			}
		}
		for _, one := range []struct {
			when   string
			search func()
		}{{when: "Search more", search: view.SearchMore}, {when: "a second try", search: func() { view.Search("", false) }}} {
			more(one.when, one.search)
			if now := view.GetView(); now.Failed != FileEditorActFind || now.SearchingMore || !now.CanSearchMore || !slices.Equal(testFileCardPaths(now.Cards), []string{"held.md"}) {
				t.Fatalf("%s that failed: %s", one.when, sidecarTestJson(t, now))
			}
		}
		fails = false
		more("at last", view.SearchMore)
		if now := view.GetView(); now.Failed != "" || now.AwayCount != 0 || now.AwayLine != "" || now.CanSearchMore || now.SearchingMore || !slices.Equal(testFileCardPaths(now.Cards), []string{"held.md", "away.md"}) {
			t.Fatalf("with the two repos: %s", sidecarTestJson(t, now))
		}
		close(fetched)
		view.Search("", true)
		wait()
		// the same words again are the same search, as Enter after a press
		view.Search("plan", false)
		if now := wait(); now.AwayCount != 0 || !slices.Equal(testFileCardPaths(now.Cards), []string{"held.md", "away.md"}) {
			t.Fatalf("the same words: %s", sidecarTestJson(t, now))
		}
		// other words, typed or searched for, look only where the names are, whatever the search before them did
		view.Type("others")
		wait()
		view.SearchMore()
		wait()
		view.Search("other", false)
		wait()
		asked := []string{}
		for _, one := range source.take() {
			asked = append(asked, fmt.Sprint(one.Query, " ", one.NamesOnly, " ", one.Typing, " ", one.More))
		}
		if !slices.Equal(asked, []string{"plan true false true", "plan false false true", "others false true false", "others false false false", "others false false true", "other false false false"}) {
			t.Fatalf("after it: %q", asked)
		}
		// a file of the repos that were read now opens as any other
		view.SearchMore()
		wait()
		close(source.allowOpen)
		view.Choose("away.md", "")
		synctest.Wait()
		if now := view.GetView(); now.File == nil || now.File.Path != "away.md" || now.CanSearchMore || now.SearchingMore {
			t.Fatalf("a file of theirs: %s", sidecarTestJson(t, now))
		}
	})
}

// A name opens before the whole answer is there, which then changes nothing. So does a
// file that deleted mail found.
func TestFileViewChoosesWhileItReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := make(chan struct{})
		view, source := newTestFileLook(t, func(asked fileViewSelection) (string, error) {
			if asked.Typing {
				return `{"cards":[{"path":"a.md"}]}`, nil
			}
			<-slow
			return `{"cards":[],"deleted":[{"path":"a.md"}],"deleted_count":4}`, nil
		})
		defer view.Close()
		close(source.allowOpen)
		view.Type("a")
		time.Sleep(time.Second)
		synctest.Wait()
		view.Choose("a.md", "")
		synctest.Wait()
		if now := view.GetView(); now.File == nil || now.Reading {
			t.Fatalf("the file: %s", sidecarTestJson(t, now))
		}
		close(slow)
		synctest.Wait()
		if now := view.GetView(); now.File == nil || now.File.Path != "a.md" {
			t.Fatalf("after the answer: %s", sidecarTestJson(t, now))
		}
		<-source.opening
		view.Back(false)
		synctest.Wait()
		view.Type("a")
		time.Sleep(time.Second)
		synctest.Wait()
		found := view.GetView()
		if found.Cards.Len() != 0 || found.DeletedCount != 4 || !slices.Equal(testFileCardPaths(found.DeletedCards), []string{"a.md"}) {
			t.Fatalf("deleted mail's: %s", sidecarTestJson(t, found))
		}
		view.Choose("a.md", "")
		synctest.Wait()
		if now := view.GetView(); now.File == nil {
			t.Fatalf("deleted mail's file: %s", sidecarTestJson(t, now))
		}
	})
}

// An answer that comes once the member is another is never shown.
func TestFileViewLookEndsWithTheMember(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := make(chan struct{})
		view, source := newTestFileLook(t, func(asked fileViewSelection) (string, error) {
			<-slow
			return testFileLookCards(asked)
		})
		view.Type("a")
		synctest.Wait()
		source.revoked.Store(true)
		close(slow)
		synctest.Wait()
		if now := view.GetView(); !now.Closed || now.Cards != nil {
			t.Fatalf("after the sign-out: %s", sidecarTestJson(t, now))
		}
	})
}

// Why an email found a file, with the places of what was looked for, and who changed it.
func TestFileViewCardsSayWhyAndWho(t *testing.T) {
	now := time.Now()
	cards := newFileViewCards([]byte(fmt.Sprintf(`{"cards":[
		{"path":"a.md","why":"Dana wrote","changed_seconds":%d,"changed_by":"agent","writer":"Codex","writer_device":"Laptop",
		 "mail":{"id":"202612/x","from":"Da\u202ena","words":"😀 the lease and unleased Lease","time_millis":5}},
		{"path":"b.md","changed_seconds":%d,"changed_by":"you","writer":"nobody","mail":{"id":"202612/y","from":"kept back","own":true,"words":"none"}},
		{"path":"c.md","why":"name: c.md","writer":"01ab-raw-id","writer_device":"Phone","changed_seconds":7},
		{"path":"d.md","changed_by":"person"}],"deleted":[{"path":"e.md","changed_by":"person","writer":"Sam"}],"deleted_count":1,"more":2,"coverage":["Mail is on another device"]}`,
		now.Unix(), now.Add(-2*time.Minute).Unix())), "lease  last week")
	mail := cards.cards.Get(0)
	connect.AssertEqual(t, mail.WhyKindId, FileEditorWhyMail)
	connect.AssertEqual(t, mail.WhyFrom, "Dana")
	connect.AssertEqual(t, mail.WhyMessageId, "202612/x")
	connect.AssertEqual(t, mail.WhyMillis, int64(5))
	// the emoji is two units, and "unleased" doesn't start with the word
	connect.AssertEqual(t, mail.WhyMarks.getAll(), []int{7, 12, 26, 31})
	connect.AssertEqual(t, []string{mail.ChangedById, mail.Writer, mail.WriterDevice}, []string{FileEditorByAgent, "Codex", "Laptop"})
	connect.AssertEqual(t, mail.ChangedNow, true)
	own := cards.cards.Get(1)
	connect.AssertEqual(t, []string{own.WhyKindId, own.WhyFrom, own.ChangedById, own.Writer, own.WriterDevice}, []string{FileEditorWhyMailYou, "", FileEditorByYou, "", ""})
	connect.AssertEqual(t, own.ChangedNow, false)
	connect.AssertEqual(t, own.WhyMarks.Len(), 0)
	// a name that nobody vouches for, as an older host's raw id, is not shown
	plain := cards.cards.Get(2)
	connect.AssertEqual(t, []string{plain.WhyKindId, plain.Why, plain.ChangedById, plain.Writer, plain.WriterDevice}, []string{"", "name: c.md", "", "", ""})
	connect.AssertEqual(t, cards.cards.Get(3).ChangedById, "")
	connect.AssertEqual(t, cards.deleted.Get(0).Writer, "Sam")
	connect.AssertEqual(t, cards.deletedCount, 1)
	connect.AssertEqual(t, cards.moreCount, 2)
	for _, broken := range []string{`{"cards":[null]}`, `{"cards":[],"deleted":[null]}`, `{}`, ``} {
		connect.AssertEqual(t, newFileViewCards([]byte(broken), "") == nil, true)
	}
}

// A file that is no text has its kind, and its Share and Export where the editor can't
// take it. The person's own editor is named on one line, with its device.
func TestFileViewCardsSayWhereTheFileIsOpen(t *testing.T) {
	cards := newFileViewCards([]byte(`{"cards":[
		{"path":"map.png","kind":"image/png","hand_over":true,"open_in":"vi\u202em","open_on":"Kim's\nlaptop"},
		{"path":"a.md"}]}`), "").cards
	image, text := cards.Get(0), cards.Get(1)
	connect.AssertEqual(t, []string{image.Kind, image.OpenIn, image.OpenOn}, []string{"image/png", "vim", "Kim's laptop"})
	connect.AssertEqual(t, image.HandOver, true)
	connect.AssertEqual(t, []string{text.Kind, text.OpenIn, text.OpenOn}, []string{"", "", ""})
	connect.AssertEqual(t, text.HandOver, false)
}

// The open file and a conflict name who changed it as a card does.
func TestFileViewNamesWhoChangedTheOpenFile(t *testing.T) {
	editor := &fileViewEditor{fileViewState: fileViewState{
		Selection: &fileViewSelection{Path: "a.md"},
		Revision:  &fileViewRevision{SessionId: "held", Path: "a.md", ChangedBy: FileEditorByYou, WriterDevice: "Phone", ChangedSeconds: 7},
		Conflict:  &fileViewRevision{SessionId: "held", ChangedBy: FileEditorByPerson, Writer: "Sam", WriterDevice: "Laptop", ChangedSeconds: 8},
	}}
	view := editor.view(1)
	connect.AssertEqual(t, []string{view.File.ChangedById, view.File.Writer, view.File.WriterDevice}, []string{FileEditorByYou, "", "Phone"})
	connect.AssertEqual(t, view.File.ChangedNow, false)
	connect.AssertEqual(t, []string{view.Conflict.ChangedById, view.Conflict.Writer, view.Conflict.WriterDevice}, []string{FileEditorByPerson, "Sam", "Laptop"})
	if text := sidecarTestJson(t, view); !strings.Contains(text, `"reading":false`) {
		t.Fatalf("the state: %s", text)
	}
}
