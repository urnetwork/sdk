//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A library of a few skills. Safe for concurrent use.
type testLibrarySkills struct {
	stateLock sync.Mutex
	names     []string
	ownNames  []string
	findErr   error
	copyErr   error
	copyDelay time.Duration
	// how long a search takes, by its text
	searchDelays map[string]time.Duration
	searches     []string
	copies       []string
}

func newTestLibrarySkills() *testLibrarySkills {
	return &testLibrarySkills{names: []string{"pdf-forms", "pdf-merge", "zebra"}, ownNames: []string{"zebra"}, searchDelays: map[string]time.Duration{}}
}

func (self *testLibrarySkills) change(change func(library *testLibrarySkills)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testLibrarySkills) asked() (searches []string, copies []string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.searches), slices.Clone(self.copies)
}

// The person's own are those of when the search began.
func (self *testLibrarySkills) find(ctx context.Context, needed string, count int) (*sidecarLibrarySkills, error) {
	found, delay, err := func() (*sidecarLibrarySkills, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.searches = append(self.searches, needed)
		found := &sidecarLibrarySkills{ownNames: slices.Clone(self.ownNames)}
		for _, name := range self.names {
			if strings.Contains(name, needed) && len(found.skills) < count {
				found.skills = append(found.skills, &SidecarLibrarySkill{Key: name, Name: name, Description: "about " + name, Repository: "github.com/sample/" + name, License: "MIT"})
			}
		}
		return found, self.searchDelays[needed], self.findErr
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	if err != nil {
		return nil, err
	}
	return found, nil
}

func (self *testLibrarySkills) copyToOwn(ctx context.Context, name string) error {
	delay := func() time.Duration {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.copies = append(self.copies, name)
		return self.copyDelay
	}()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.copyErr == nil {
		self.ownNames = append(self.ownNames, name)
	}
	return self.copyErr
}

func openTestLibrarySkills(t *testing.T, ownerCtx context.Context, library *testLibrarySkills) *testSkillsApp {
	t.Helper()
	app := newTestSkillsAppWith(t, ownerCtx, testSkillInstalledSource{newTestSkillSource()}, library)
	app.vc.Start()
	return app
}

// The page once every search and copy is over.
func settleTestLibrarySkills(app *testSkillsApp) *SidecarSkillsSnapshot {
	app.t.Helper()
	sidecarViewSettle()
	return app.settle()
}

func testLibrarySkillNames(snapshot *SidecarSkillsSnapshot) []string {
	names := []string{}
	for _, skill := range snapshot.LibrarySkills.getAll() {
		names = append(names, skill.Name)
	}
	return names
}

func TestSkillsSearchFindsTheLibrarysToo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		library := newTestLibrarySkills()
		app := openTestLibrarySkills(t, ownerCtx, library)
		defer app.vc.Close()
		snapshot := settleTestLibrarySkills(app)
		// nothing is searched, so there is no section
		connect.AssertEqual(t, true, snapshot.LibraryRead == nil)
		connect.AssertEqual(t, 0, snapshot.LibrarySkills.Len())
		app.vc.SetSearch("  ")
		connect.AssertEqual(t, true, settleTestLibrarySkills(app).LibraryRead == nil)

		app.vc.SetSearch("p")
		app.vc.SetSearch("pd")
		app.vc.SetSearch("pdf ")
		time.Sleep(50 * time.Millisecond)
		connect.AssertEqual(t, SidecarReadLoading, app.vc.GetSnapshot().LibraryRead.State)
		snapshot = settleTestLibrarySkills(app)
		connect.AssertEqual(t, SidecarReadContent, snapshot.LibraryRead.State)
		connect.AssertEqual(t, []string{"pdf-forms", "pdf-merge"}, testLibrarySkillNames(snapshot))
		connect.AssertEqual(t, SidecarLibrarySkill{
			Key: "pdf-forms", Name: "pdf-forms", Description: "about pdf-forms", Repository: "github.com/sample/pdf-forms", License: "MIT",
		}, *snapshot.LibrarySkills.Get(0))
		// the person who types on is waited for
		searches, _ := library.asked()
		connect.AssertEqual(t, []string{"pdf"}, searches)

		app.vc.SetSearch("zebra")
		snapshot = settleTestLibrarySkills(app)
		connect.AssertEqual(t, true, snapshot.LibrarySkills.Get(0).IsOwned)
		app.vc.SetSearch("nothing of that")
		snapshot = settleTestLibrarySkills(app)
		connect.AssertEqual(t, SidecarReadEmpty, snapshot.LibraryRead.State)
		connect.AssertEqual(t, 0, snapshot.LibrarySkills.Len())
		app.vc.SetSearch("")
		connect.AssertEqual(t, true, settleTestLibrarySkills(app).LibraryRead == nil)
	})
}

// A search that takes long never comes in the place of one after it.
func TestSkillsSearchShowsTheLastSearchAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		library := newTestLibrarySkills()
		library.searchDelays["pdf"] = 10 * time.Second
		library.searchDelays["zebra"] = time.Second
		app := openTestLibrarySkills(t, ownerCtx, library)
		defer app.vc.Close()
		settleTestLibrarySkills(app)
		app.vc.SetSearch("pdf")
		time.Sleep(time.Second)
		app.vc.SetSearch("zebra")
		snapshot := settleTestLibrarySkills(app)
		connect.AssertEqual(t, []string{"zebra"}, testLibrarySkillNames(snapshot))
		connect.AssertEqual(t, []string{"zebra"}, testLibrarySkillNames(settleTestLibrarySkills(app)))
		searches, _ := library.asked()
		connect.AssertEqual(t, []string{"pdf", "zebra"}, searches)

		// one that was cleared shows nothing when its answer comes
		app.vc.SetSearch("pdf")
		time.Sleep(time.Second)
		connect.AssertEqual(t, true, app.vc.GetSnapshot().LibraryRead.Refreshing)
		app.vc.SetSearch("")
		snapshot = settleTestLibrarySkills(app)
		connect.AssertEqual(t, true, snapshot.LibraryRead == nil)
		connect.AssertEqual(t, 0, snapshot.LibrarySkills.Len())
	})
}

func TestSkillsSearchWithoutTheLibrary(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		library := newTestLibrarySkills()
		app := openTestLibrarySkills(t, ownerCtx, library)
		defer app.vc.Close()
		app.vc.SetSearch("pdf")
		connect.AssertEqual(t, 2, settleTestLibrarySkills(app).LibrarySkills.Len())
		// what was found for another search is no answer to one that failed
		library.change(func(library *testLibrarySkills) { library.findErr = errors.New("busy") })
		app.vc.SetSearch("zebra")
		snapshot := settleTestLibrarySkills(app)
		connect.AssertEqual(t, SidecarReadFailed, snapshot.LibraryRead.State)
		connect.AssertEqual(t, true, snapshot.LibraryRead.CanRetry)
		connect.AssertEqual(t, 0, snapshot.LibrarySkills.Len())
		// the release's are searched all the same
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		library.change(func(library *testLibrarySkills) { library.findErr = nil })
		app.vc.Refresh()
		connect.AssertEqual(t, []string{"zebra"}, testLibrarySkillNames(settleTestLibrarySkills(app)))

		library.change(func(library *testLibrarySkills) { library.findErr = errSidecarViewUnavailable })
		app.vc.SetSearch("pdf")
		snapshot = settleTestLibrarySkills(app)
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.LibraryRead.State)
		connect.AssertEqual(t, 0, snapshot.LibrarySkills.Len())
	})
}

func TestLibrarySkillsAreCopiedToThePersonsOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		library := newTestLibrarySkills()
		library.copyDelay = 5 * time.Second
		app := openTestLibrarySkills(t, ownerCtx, library)
		defer app.vc.Close()
		app.vc.SetSearch("pdf")
		settleTestLibrarySkills(app)
		app.vc.CopyLibrarySkill("pdf-forms")
		app.vc.CopyLibrarySkill("pdf-forms")
		app.vc.CopyLibrarySkill("nothing")
		time.Sleep(time.Second)
		snapshot := app.vc.GetSnapshot()
		connect.AssertEqual(t, true, snapshot.LibrarySkills.Get(0).Getting)
		connect.AssertEqual(t, false, snapshot.LibrarySkills.Get(1).Getting)
		// a search that began before it was the person's
		library.change(func(library *testLibrarySkills) { library.searchDelays["pdf-f"] = 30 * time.Second })
		app.vc.SetSearch("pdf-f")
		time.Sleep(10 * time.Second)
		connect.AssertEqual(t, true, app.vc.GetSnapshot().LibrarySkills.Get(0).IsOwned)
		for range 2 {
			snapshot = settleTestLibrarySkills(app)
			connect.AssertEqual(t, true, snapshot.LibrarySkills.Get(0).IsOwned)
			connect.AssertEqual(t, false, snapshot.LibrarySkills.Get(0).Getting)
		}
		app.vc.CopyLibrarySkill("pdf-forms")
		settleTestLibrarySkills(app)
		_, copies := library.asked()
		connect.AssertEqual(t, []string{"pdf-forms"}, copies)

		// what goes wrong stands in its own row, until the next try or another search
		library.change(func(library *testLibrarySkills) { library.copyErr = errors.New("the disk is full") })
		app.vc.SetSearch("pdf")
		settleTestLibrarySkills(app)
		app.vc.CopyLibrarySkill("pdf-merge")
		snapshot = settleTestLibrarySkills(app)
		connect.AssertEqual(t, SidecarSkillLibraryErrorFailed, snapshot.LibrarySkills.Get(1).ErrorId)
		connect.AssertEqual(t, "the disk is full", snapshot.LibrarySkills.Get(1).ErrorText)
		connect.AssertEqual(t, "", snapshot.LibrarySkills.Get(0).ErrorId)
		connect.AssertEqual(t, false, snapshot.LibrarySkills.Get(1).IsOwned || snapshot.LibrarySkills.Get(1).Getting)
		app.vc.SetSearch("pdf-m")
		connect.AssertEqual(t, "", settleTestLibrarySkills(app).LibrarySkills.Get(0).ErrorId)
		library.change(func(library *testLibrarySkills) { library.copyErr = nil })
		app.vc.CopyLibrarySkill("pdf-merge")
		connect.AssertEqual(t, true, settleTestLibrarySkills(app).LibrarySkills.Get(0).IsOwned)
	})
}
