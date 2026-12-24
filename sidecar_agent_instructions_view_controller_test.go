//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// The instructions as a test says them, counting what is asked. Safe for concurrent use.
type testAgentInstructionsSource struct {
	stateLock sync.Mutex
	writes    []string
	readCount int
	text      sidecarAgentInstructionsRead
	readErr   error
	writeErr  error
	delay     time.Duration
}

func newTestAgentInstructionsSource() *testAgentInstructionsSource {
	return &testAgentInstructionsSource{text: sidecarAgentInstructionsRead{vaultId: "vault", text: " first\n", changedMillis: 5, maxByteCount: 8192}}
}

func (self *testAgentInstructionsSource) set(change func(source *testAgentInstructionsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testAgentInstructionsSource) read(ctx context.Context) (*sidecarAgentInstructionsRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	text := self.text
	return &text, self.readErr
}

func (self *testAgentInstructionsSource) write(ctx context.Context, vaultId string, before string, text string) error {
	self.stateLock.Lock()
	self.writes = append(self.writes, fmt.Sprintf("%s %q %q", vaultId, before, text))
	delay := self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.writeErr == nil {
		self.text.text = text
	}
	return self.writeErr
}

type testAgentInstructionsListener struct {
	changed func()
}

func (self *testAgentInstructionsListener) AgentInstructionsChanged() {
	self.changed()
}

type testAgentInstructionsScreen struct {
	*SidecarAgentInstructionsViewController
	t      *testing.T
	source *testAgentInstructionsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarAgentInstructionsSnapshot]
}

func openTestAgentInstructions(t *testing.T, ownerCtx context.Context, source *testAgentInstructionsSource) *testAgentInstructionsScreen {
	return openTestAgentInstructionsOf(t, ownerCtx, source, false)
}

func openTestAgentInstructionsOf(t *testing.T, ownerCtx context.Context, source *testAgentInstructionsSource, readOnly bool) *testAgentInstructionsScreen {
	self := &testAgentInstructionsScreen{t: t, source: source, member: &testSessionsMember{}}
	self.SidecarAgentInstructionsViewController = newSidecarAgentInstructionsViewController(ownerCtx, source, self.member, readOnly, defaultSidecarViewSettings())
	self.app = &sidecarTestApp[SidecarAgentInstructionsSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarAgentInstructionsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testAgentInstructionsListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// Fails unless the source was asked to write writes, whatever was read.
func (self *testAgentInstructionsScreen) wrote(writes ...string) *SidecarAgentInstructionsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	written := []string{}
	self.source.set(func(source *testAgentInstructionsSource) { written, source.writes = source.writes, nil })
	if strings.Join(written, ", ") != strings.Join(writes, ", ") {
		self.t.Fatalf("the source was asked to write %q, not %q", written, writes)
	}
	snapshot, _ := self.app.lastSnapshot()
	return snapshot
}

func TestSidecarAgentInstructionsAreSavedWhole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentInstructions(t, ownerCtx, newTestAgentInstructionsSource())
		text := screen.wrote().Instructions
		if text.Text != " first\n" || text.Draft != text.Text || text.ByteCount != 7 || !text.CanEdit || text.CanSave || text.HasDraft {
			t.Fatalf("%+v", *text)
		}
		// the limit is of bytes, and a text that is no text is not sent
		for draft, canSave := range map[string]bool{
			strings.Repeat("🌎", 2048): true, strings.Repeat("🌎", 2048) + " ": false, "\xed\xa0\x80": false, " first\n": false, "": true, "first": true,
		} {
			screen.SetDraft(draft)
			if text = screen.wrote().Instructions; text.CanSave != canSave || text.Draft != draft || text.ByteCount != len(draft) {
				t.Fatalf("%.20q: %t with %d bytes", draft, text.CanSave, text.ByteCount)
			}
		}
		// only over the text that was shown, and once
		screen.source.set(func(source *testAgentInstructionsSource) { source.delay = time.Second })
		screen.SetDraft("")
		screen.Save("another")
		screen.Save(text.Revision)
		screen.Save(text.Revision)
		time.Sleep(time.Second / 2)
		screen.SetDraft("written while it is saved")
		if snapshot := screen.app.read(); !snapshot.IsSaving || snapshot.Instructions.CanEdit || snapshot.Instructions.Draft != "" {
			t.Fatalf("while it is saved it is %+v", *snapshot.Instructions)
		}
		if snapshot := screen.wrote(`vault " first\n" ""`); snapshot.Instructions.Text != "" || snapshot.Instructions.HasDraft || snapshot.IsSaving {
			t.Fatalf("saved, it is %+v", *snapshot.Instructions)
		}
	})
}

func TestSidecarAgentInstructionsKeepTheDraft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentInstructions(t, ownerCtx, newTestAgentInstructionsSource())
		shown := screen.wrote().Instructions
		screen.SetDraft("mine")
		screen.source.set(func(source *testAgentInstructionsSource) {
			source.writeErr, source.text.text = errSidecarAgentInstructionsChanged, "theirs"
		})
		screen.Save(shown.Revision)
		snapshot := screen.wrote(`vault " first\n" "mine"`)
		if text := snapshot.Instructions; snapshot.FailedReason != SidecarAgentInstructionsChanged || text.Draft != "mine" || text.Text != "theirs" ||
			!text.HasNewer || !text.CanSave {
			t.Fatalf("over a newer text it is %q %+v", snapshot.FailedReason, *text)
		}
		// it replaces the newer one only by that one's revision
		screen.source.set(func(source *testAgentInstructionsSource) { source.writeErr = nil })
		screen.Save(shown.Revision)
		screen.wrote()
		screen.Save(snapshot.Instructions.Revision)
		if snapshot = screen.wrote(`vault "theirs" "mine"`); snapshot.Instructions.Text != "mine" || snapshot.Instructions.HasDraft || snapshot.FailedReason != "" {
			t.Fatalf("it is %+v", *snapshot.Instructions)
		}

		// offline it stays, and says so
		screen.SetDraft("more")
		screen.source.set(func(source *testAgentInstructionsSource) {
			source.writeErr, source.readErr = &sidecarReadError{offline: true}, &sidecarReadError{offline: true}
		})
		screen.Save(snapshot.Instructions.Revision)
		if snapshot = screen.wrote(`vault "mine" "more"`); snapshot.FailedReason != SidecarAgentInstructionsOffline || snapshot.Instructions.Draft != "more" ||
			snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale != SidecarStaleOffline {
			t.Fatalf("offline it is %q %+v", snapshot.FailedReason, *snapshot.Read)
		}
		screen.DiscardDraft()
		if snapshot = screen.wrote(); snapshot.Instructions.HasDraft || snapshot.Instructions.Draft != "mine" || snapshot.FailedReason != "" {
			t.Fatalf("left, it is %+v", *snapshot.Instructions)
		}
	})
}

// A draft that the app kept while it was closed comes back, with the text it began from.
func TestSidecarAgentInstructionsRestoreADraft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentInstructionsSource()
		revision := source.text.revision()
		screen := openTestAgentInstructions(t, ownerCtx, source)
		screen.RestoreDraft("kept", revision)
		if text := screen.wrote().Instructions; text.Draft != "kept" || text.HasNewer || !text.CanSave {
			t.Fatalf("%+v", *text)
		}
		source.set(func(source *testAgentInstructionsSource) { source.text.text = "newer" })
		screen.Retry()
		if text := screen.wrote().Instructions; text.Draft != "kept" || !text.HasNewer {
			t.Fatalf("%+v", *text)
		}
		// what is in force already is no draft
		source.set(func(source *testAgentInstructionsSource) { source.text.text = "kept" })
		screen.Retry()
		if text := screen.wrote().Instructions; text.HasDraft || text.Draft != "kept" {
			t.Fatalf("%+v", *text)
		}
	})
}

func TestSidecarAgentInstructionsWithNowhereToKeepThem(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentInstructionsSource()
		source.text.vaultId = ""
		screen := openTestAgentInstructions(t, ownerCtx, source)
		text := screen.wrote().Instructions
		screen.SetDraft("mine")
		screen.Save(text.Revision)
		if text = screen.wrote().Instructions; text.CanEdit || text.CanSave {
			t.Fatalf("%+v", *text)
		}

		screen.member.leave()
		screen.SetDraft("late")
		screen.Save(text.Revision)
		if snapshot := screen.wrote(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Instructions != nil {
			t.Fatalf("after the member left: %+v", *snapshot)
		}
	})
}

// A word typed is one update for the app, and reads nothing.
// A build that only reads them, as ur.io's page Worker does, writes nothing.
func TestSidecarAgentInstructionsOnlyRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentInstructionsOf(t, ownerCtx, newTestAgentInstructionsSource(), true)
		text := screen.wrote().Instructions
		if text.Text != " first\n" || text.CanEdit || !text.ChangeElsewhere {
			t.Fatalf("%+v", *text)
		}
		screen.SetDraft("mine")
		screen.Save(text.Revision)
		if text = screen.wrote().Instructions; text.HasDraft || text.CanSave || text.Draft != text.Text {
			t.Fatalf("%+v", *text)
		}
	})
}

func TestSidecarAgentInstructionsTypingIsCheap(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestAgentInstructions(t, ownerCtx, newTestAgentInstructionsSource())
		screen.wrote()
		readCount, calls := 0, screen.app.calls()
		screen.source.set(func(source *testAgentInstructionsSource) { readCount = source.readCount })
		for i := range 1000 {
			screen.SetDraft(strings.Repeat("a", i+1))
		}
		text := screen.wrote().Instructions
		if len(text.Draft) != 1000 {
			t.Fatalf("the draft has %d bytes", len(text.Draft))
		}
		screen.source.set(func(source *testAgentInstructionsSource) {
			if source.readCount != readCount {
				t.Errorf("typing read %d times", source.readCount-readCount)
			}
		})
		if told := screen.app.calls() - calls; 1000 < told {
			t.Errorf("1000 letters told the app %d times", told)
		}
	})
}
