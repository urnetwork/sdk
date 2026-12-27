//go:build !ios_extension && !js

package sdk

// The folders this device keeps, over a source that stands in.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Answers each call after a second: next's answers in order, then a done one.
type testKeptSource struct {
	stateLock sync.Mutex
	reading   *sidecarKeptReading
	readErr   error
	reads     int
	calls     []string
	next      []testKeptAnswer
}

type testKeptAnswer struct {
	end *sidecarKeptEnd
	err error
}

func (self *testKeptSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testKeptSource) folders(ctx context.Context) (reading *sidecarKeptReading, err error) {
	self.set(func() {
		self.reads += 1
		reading, err = self.reading, self.readErr
	})
	return
}

func (self *testKeptSource) answer(ctx context.Context, format string, args ...any) (*sidecarKeptEnd, error) {
	self.set(func() { self.calls = append(self.calls, fmt.Sprintf(format, args...)) })
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	answer := testKeptAnswer{end: &sidecarKeptEnd{}}
	self.set(func() {
		if 0 < len(self.next) {
			answer = self.next[0]
			self.next = self.next[1:]
		}
	})
	return answer.end, answer.err
}

func (self *testKeptSource) deleteFolder(ctx context.Context, key string) (*sidecarKeptEnd, error) {
	return self.answer(ctx, "delete %s", key)
}

func (self *testKeptSource) reviewPush(ctx context.Context, key string, directory string) (*sidecarKeptEnd, error) {
	return self.answer(ctx, "review %s %s", key, directory)
}

func (self *testKeptSource) sendPush(ctx context.Context, key string, directory string, digest string) (*sidecarKeptEnd, error) {
	return self.answer(ctx, "send %s %s %s", key, directory, digest)
}

type testKeptPage struct {
	*SidecarKeptViewController
	source *testKeptSource
	member *testShownMember
	app    *sidecarTestApp[SidecarKeptSnapshot]
}

func (self *testKeptPage) KeptViewChanged() {
	self.app.changed()
}

func (self *testKeptPage) settled() *SidecarKeptSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

// The calls made since this was asked last.
func (self *testKeptPage) calls() (calls []string) {
	self.source.set(func() { calls, self.source.calls = self.source.calls, nil })
	return
}

// How often the folders were read since this was asked last.
func (self *testKeptPage) reads() (reads int) {
	self.source.set(func() { reads, self.source.reads = self.source.reads, 0 })
	return
}

func (self *testKeptPage) answers(answers ...testKeptAnswer) {
	self.source.set(func() { self.source.next = append(self.source.next, answers...) })
}

func testKeptPageShown(t *testing.T, reading *sidecarKeptReading, test func(t *testing.T, page *testKeptPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testKeptPage{source: &testKeptSource{reading: reading}, member: &testShownMember{}}
		page.SidecarKeptViewController = newSidecarKeptViewController(ownerCtx, page.member, page.source, defaultSidecarKeptSettings())
		page.app = &sidecarTestApp[SidecarKeptSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarKeptSnapshot) int64 { return snapshot.Version },
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func testKeptFolder(key string, busy bool, repositories ...*SidecarKeptRepository) *SidecarKeptFolder {
	folder := &SidecarKeptFolder{Key: key, Name: "name of " + key, Busy: busy, Repositories: NewSidecarKeptRepositoryList()}
	folder.Repositories.addAll(repositories...)
	return folder
}

func testKeptReading() *sidecarKeptReading {
	return &sidecarKeptReading{folders: []*SidecarKeptFolder{
		testKeptFolder("a", false,
			&SidecarKeptRepository{Directory: "notes", Name: testGitName, HostName: "git.example", CommitCount: 2, WayId: SidecarKeptPushes},
			&SidecarKeptRepository{Directory: ".", FileCount: 3, WayId: SidecarKeptStays},
		),
		testKeptFolder("busy", true, &SidecarKeptRepository{Directory: "notes", Name: testGitName, WayId: SidecarKeptPushes}),
	}}
}

func testKeptPush(digest string) *SidecarKeptPush {
	return &SidecarKeptPush{FolderKey: "a", Directory: "notes", Digest: digest, Detail: &SidecarApprovalDetail{Subject: testGitName}}
}

// A folder goes only by an act on one that is shown and free, one at a time.
func TestSidecarKeptFolderIsDeleted(t *testing.T) {
	testKeptPageShown(t, testKeptReading(), func(t *testing.T, page *testKeptPage) {
		shown := page.settled()
		connect.AssertEqual(t, shown.Read.State, SidecarReadContent)
		connect.AssertEqual(t, shown.Count, int64(2))
		connect.AssertEqual(t, len(page.calls()), 0)

		page.DeleteFolder("busy")
		page.DeleteFolder("not there")
		page.DeleteFolder("")
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)

		page.answers(testKeptAnswer{end: &sidecarKeptEnd{folderGone: true}})
		page.DeleteFolder("a")
		page.DeleteFolder("a")
		page.ReviewPush("a", "notes")
		synctest.Wait()
		during := page.app.read()
		connect.AssertEqual(t, during.ActId+" "+during.ActKey, SidecarKeptActDelete+" a")
		page.source.set(func() { page.source.reading = &sidecarKeptReading{} })
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{"delete a"})
		connect.AssertEqual(t, shown.ActId+shown.ActKey, "")
		connect.AssertEqual(t, shown.NoticeId+" "+shown.NoticeName, SidecarKeptNoticeDeleted+" name of a")
		connect.AssertEqual(t, shown.NoticeFolderGone, true)
		connect.AssertEqual(t, shown.Count, int64(0))
		connect.AssertEqual(t, shown.Read.State, SidecarReadEmpty)

		page.DismissNotice()
		connect.AssertEqual(t, page.settled().NoticeId, SidecarKeptNoticeNone)
	})
}

// A push is sent only as it was shown: by the digest on the page, and not after
// the page was left.
func TestSidecarKeptPushIsShownFirst(t *testing.T) {
	testKeptPageShown(t, testKeptReading(), func(t *testing.T, page *testKeptPage) {
		// what isn't shown can't be sent, and what stays can't be pushed
		page.SendPush("")
		page.SendPush("d1")
		page.ReviewPush("a", ".")
		page.ReviewPush("a", "elsewhere")
		page.ReviewPush("busy", "notes")
		page.settled()
		connect.AssertEqual(t, len(page.calls()), 0)

		page.answers(testKeptAnswer{end: &sidecarKeptEnd{push: testKeptPush("d1")}})
		page.ReviewPush("a", "notes")
		shown := page.settled()
		connect.AssertEqual(t, page.calls(), []string{"review a notes"})
		connect.AssertEqual(t, shown.Push != nil && shown.Push.Digest == "d1" && shown.NoticeId == SidecarKeptNoticeNone, true)

		page.SendPush("d2")
		page.ClosePush()
		page.SendPush("d1")
		connect.AssertEqual(t, page.settled().Push == nil, true)
		connect.AssertEqual(t, len(page.calls()), 0)

		// the host changed since: the person looks at it again
		page.answers(
			testKeptAnswer{end: &sidecarKeptEnd{push: testKeptPush("d1")}}, testKeptAnswer{end: &sidecarKeptEnd{refusalId: SidecarKeptRefusedChanged}},
			testKeptAnswer{end: &sidecarKeptEnd{push: testKeptPush("d3")}}, testKeptAnswer{end: &sidecarKeptEnd{folderGone: true}},
		)
		page.ReviewPush("a", "notes")
		page.settled()
		page.SendPush("d1")
		shown = page.settled()
		connect.AssertEqual(t, shown.NoticeId+" "+shown.RefusalId, SidecarKeptNoticeRefused+" "+SidecarKeptRefusedChanged)
		connect.AssertEqual(t, shown.NoticeName, testGitName)
		connect.AssertEqual(t, shown.Push == nil, true)

		page.ReviewPush("a", "notes")
		page.settled()
		page.SendPush("d3")
		page.SendPush("d3")
		shown = page.settled()
		connect.AssertEqual(t, page.calls(), []string{"review a notes", "send a notes d1", "review a notes", "send a notes d3"})
		connect.AssertEqual(t, shown.NoticeId+" "+shown.NoticeName, SidecarKeptNoticePushed+" "+testGitName)
		connect.AssertEqual(t, shown.NoticeFolderGone && shown.Push == nil && shown.RefusalId == "", true)

		// the host has it all
		page.answers(testKeptAnswer{end: &sidecarKeptEnd{}})
		page.ReviewPush("a", "notes")
		shown = page.settled()
		connect.AssertEqual(t, shown.NoticeId == SidecarKeptNoticeIsThere && shown.Push == nil, true)
	})
}

// A lost answer is neither a yes nor a no: the folders are read again, and the
// person is told to look.
func TestSidecarKeptAnswerIsLost(t *testing.T) {
	testKeptPageShown(t, testKeptReading(), func(t *testing.T, page *testKeptPage) {
		page.reads()
		page.answers(testKeptAnswer{err: errors.New("lost")})
		page.DeleteFolder("a")
		shown := page.settled()
		connect.AssertEqual(t, shown.NoticeId+" "+shown.NoticeName, SidecarKeptNoticeCheck+" name of a")
		connect.AssertEqual(t, shown.ActId+shown.RefusalId, "")
		connect.AssertEqual(t, 0 < page.reads(), true)
	})
}

// It reads again by itself only while something there changes by itself, and
// what couldn't be read is not "none".
func TestSidecarKeptReadsWhileItMoves(t *testing.T) {
	still := &sidecarKeptReading{folders: []*SidecarKeptFolder{testKeptFolder("a", false, &SidecarKeptRepository{Directory: ".", WayId: SidecarKeptStays})}}
	saving := &sidecarKeptReading{diskLow: true, folders: []*SidecarKeptFolder{testKeptFolder("a", false, &SidecarKeptRepository{Directory: ".", WayId: SidecarKeptSaves})}}
	testKeptPageShown(t, still, func(t *testing.T, page *testKeptPage) {
		connect.AssertEqual(t, page.reads(), 1)
		page.settled()
		connect.AssertEqual(t, page.reads(), 0)

		page.source.set(func() { page.source.reading = saving })
		page.Refresh()
		connect.AssertEqual(t, page.settled().DiskLow, true)
		connect.AssertEqual(t, 3 <= page.reads(), true)

		// nobody looks
		page.Stop()
		page.settled()
		page.reads()
		page.settled()
		connect.AssertEqual(t, page.reads(), 0)
		page.Start()

		page.source.set(func() { page.source.reading = &sidecarKeptReading{} })
		shown := page.settled()
		connect.AssertEqual(t, shown.Read.State == SidecarReadEmpty && shown.Count == 0, true)
		page.reads()
		page.settled()
		connect.AssertEqual(t, page.reads(), 0)
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testKeptSource{readErr: errors.New("not read")}
		controller := newSidecarKeptViewController(ownerCtx, &testShownMember{}, source, defaultSidecarKeptSettings())
		controller.Start()
		sidecarViewSettle()
		if shown := controller.GetSnapshot(); shown.Read.State == SidecarReadEmpty || shown.Read.State == SidecarReadContent || shown.Count != 0 {
			t.Errorf("%+v, %d", shown.Read, shown.Count)
		}
		controller.Close()
	})
}

// Another member's page shows nothing of it.
func TestSidecarKeptMemberLeaves(t *testing.T) {
	testKeptPageShown(t, testKeptReading(), func(t *testing.T, page *testKeptPage) {
		page.answers(testKeptAnswer{end: &sidecarKeptEnd{push: testKeptPush("d1")}})
		page.ReviewPush("a", "notes")
		page.settled()
		page.member.left.Store(true)
		page.Refresh()
		page.SendPush("d1")
		page.DeleteFolder("a")
		shown := page.settled()
		connect.AssertEqual(t, page.calls(), []string{"review a notes"})
		connect.AssertEqual(t, shown.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, shown.Count == 0 && shown.Folders.Len() == 0 && shown.Push == nil, true)
	})
}
