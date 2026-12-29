//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The sessions that this device holds, by their runs. Safe for concurrent use.
type testSessionLibraries struct {
	lock     sync.Mutex
	runIdOns map[string]bool
	readErr  error
	setErr   error
	setDelay time.Duration
	reads    []string
	sets     []string
}

func (self *testSessionLibraries) setLibraries(change func(libraries *testSessionLibraries)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *testSessionLibraries) sessionLibraryOn(ctx context.Context, runId string) (on bool, isHere bool, err error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.reads = append(self.reads, runId)
	on, isHere = self.runIdOns[runId]
	return on, isHere, self.readErr
}

func (self *testSessionLibraries) setSessionLibraryOn(ctx context.Context, runId string, on bool) error {
	delay := func() time.Duration {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.sets = append(self.sets, fmt.Sprintf("%s %t", runId, on))
		return self.setDelay
	}()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.setErr == nil {
		self.runIdOns[runId] = on
	}
	return self.setErr
}

func (self *testSessionLibraries) taken() (reads []string, sets []string) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.reads), slices.Clone(self.sets)
}

// An agent of this device that the person started, in run r2.
func newTestLibraryAgentSource() *testAgentSource {
	source := newTestAgentSource()
	source.answer.here = true
	source.runIdOns = map[string]bool{"r2": true, "r3": false}
	return source
}

func (self *testAgentScreen) now() *SidecarAgentSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func TestSidecarAgentsSessionHasASkillLibrarySwitch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLibraryAgentSource()
		screen := openTestAgent(t, ownerCtx, source)
		defer screen.Close()
		snapshot := screen.now()
		connect.AssertEqual(t, true, snapshot.CanSetSkillLibrary && snapshot.SkillLibraryOn)

		// it shows at once, whatever the reads meanwhile say
		source.setLibraries(func(libraries *testSessionLibraries) { libraries.setDelay = time.Second })
		screen.SetSkillLibraryOn(false)
		for range 15 {
			time.Sleep(100 * time.Millisecond)
			connect.AssertEqual(t, false, screen.GetSnapshot().SkillLibraryOn)
			source.changed()
		}
		connect.AssertEqual(t, false, screen.now().SkillLibraryOn)
		screen.SetSkillLibraryOn(false)
		sidecarViewSettle()
		_, sets := source.taken()
		connect.AssertEqual(t, []string{"r2 false"}, sets)

		// one that isn't saved goes back, and says why
		source.setLibraries(func(libraries *testSessionLibraries) {
			libraries.setErr = &sidecarReadError{id: SidecarSkillLibraryErrorGone}
		})
		screen.SetSkillLibraryOn(true)
		snapshot = screen.now()
		connect.AssertEqual(t, false, snapshot.SkillLibraryOn)
		connect.AssertEqual(t, SidecarSkillLibraryErrorGone, snapshot.SkillLibraryErrorId)
		source.setLibraries(func(libraries *testSessionLibraries) { libraries.setErr = nil })
		screen.SetSkillLibraryOn(true)
		snapshot = screen.now()
		connect.AssertEqual(t, true, snapshot.SkillLibraryOn)
		connect.AssertEqual(t, "", snapshot.SkillLibraryErrorId)

		// a terminal turned it off
		source.setLibraries(func(libraries *testSessionLibraries) { libraries.runIdOns["r2"] = false })
		source.changed()
		connect.AssertEqual(t, false, screen.now().SkillLibraryOn)
		// a read that fails leaves what is shown
		source.setLibraries(func(libraries *testSessionLibraries) { libraries.readErr = errors.New("busy") })
		source.changed()
		connect.AssertEqual(t, true, screen.now().CanSetSkillLibrary)
	})
}

// The agent goes on in another session, whose switch is another.
func TestSidecarAgentsSkillLibraryIsOfItsSessionNow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestLibraryAgentSource()
		screen := openTestAgent(t, ownerCtx, source)
		defer screen.Close()
		screen.now()
		source.setLibraries(func(libraries *testSessionLibraries) {
			libraries.setDelay, libraries.setErr = 2*time.Minute, errors.New("no")
		})
		screen.SetSkillLibraryOn(false)
		source.set(func(source *testAgentSource) {
			card := *source.answer
			card.facts.RunId = "r3"
			source.answer = &card
		})
		source.changed()
		snapshot := screen.now()
		connect.AssertEqual(t, true, snapshot.CanSetSkillLibrary)
		connect.AssertEqual(t, false, snapshot.SkillLibraryOn)
		// what became of the one before is no news of this one
		time.Sleep(2 * time.Minute)
		connect.AssertEqual(t, "", screen.now().SkillLibraryErrorId)
	})
}

func TestSidecarAgentsWithoutASkillLibrarySwitch(t *testing.T) {
	for name, change := range map[string]func(source *testAgentSource){
		"of another device":   func(source *testAgentSource) { source.answer.here = false },
		"another started it":  func(source *testAgentSource) { source.answer.facts.ParentName = "docs" },
		"retired":             func(source *testAgentSource) { source.answer.facts.Retired = true },
		"in no session":       func(source *testAgentSource) { source.answer.facts.RunId = "" },
		"of no such session":  func(source *testAgentSource) { source.runIdOns = nil },
		"that can't be read":  func(source *testAgentSource) { source.readErr = errors.New("busy") },
		"where none is there": func(source *testAgentSource) { source.answer = nil },
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestLibraryAgentSource()
			change(source)
			screen := openTestAgent(t, ownerCtx, source)
			defer screen.Close()
			if snapshot := screen.now(); snapshot.CanSetSkillLibrary || snapshot.SkillLibraryOn {
				t.Errorf("one %s has a switch", name)
			}
			screen.SetSkillLibraryOn(true)
			sidecarViewSettle()
			if _, sets := source.taken(); 0 < len(sets) {
				t.Errorf("one %s: %v", name, sets)
			}
		})
	}
}
