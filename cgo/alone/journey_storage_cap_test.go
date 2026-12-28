//go:build sidecar_alone

package alone

// journey_storage_cap_test.go -- on the free plan the person's own device holds their storage, and they say how much of its
// disk that may take (ST4).

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	// the smallest size in the apps' lists
	smallestCap = 1_000_000_000
	// less than any store holds, so that nobody has to write a gigabyte here. The same call takes it, and the lists don't have it
	reachedCap = 1_000
)

// Storage > Change cap: a size, or 0 for no cap. What follows from it is said before it is saved.
func (self *App) CapStorage(byteCount int64, effect string) {
	self.t.Helper()
	if self.ur != nil {
		size, done := "none", "cap lifted"
		if byteCount != 0 {
			size, done = fmt.Sprintf("%dB", byteCount), "capped at"
		}
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "storage", "cap", size); !strings.Contains(shown, done) {
			self.t.Fatalf("ur says of a cap of %s: %s", size, shown)
		}
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	held := page.Await("what this device holds", func(page Snapshot) bool {
		return page.Text("part.id") == "store" && 0 < page.Number("part.used_byte_count")
	})
	if byteCount == smallestCap {
		choices, _ := held.at("part.cap_choices").([]any)
		if len(choices) == 0 || choices[0] != float64(0) || !slices.Contains(choices, any(float64(byteCount))) {
			self.t.Errorf("%s offers no cap of 1 GB: %s", self.Name, held)
		}
	}
	said := ""
	if page.Read("GetCapEffect", &said, byteCount); said != effect {
		self.t.Errorf("%s says %q of a cap of %d: %s", self.Name, said, byteCount, held)
	}
	page.Act("SaveCap", "store", byteCount)
	if end := page.Await("the cap", func(page Snapshot) bool {
		return page.Text("act_id") == "" && page.Number("part.cap_byte_count") == float64(byteCount) || page.Text("notice_id") != ""
	}); end.Number("part.cap_byte_count") != float64(byteCount) {
		self.t.Fatalf("%s saves no cap of %d: %s", self.Name, byteCount, end)
	}
}

// "Storage full on ...", or not any more.
func (self *App) awaitFull(full bool) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("storage", "status"); strings.Contains(shown, "Storage full on ") != full {
			self.t.Fatalf("ur says of a store at its cap (%v): %s", full, shown)
		}
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await(fmt.Sprintf("a full storage: %v", full), func(page Snapshot) bool {
		return page.Text("part.id") == "store" && (page.Text("full_holder_name") != "") == full
	})
}

// "New repository" while there is no room for it.
func (self *App) requireNoRoom(name string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), nil, "repo", "create", name); err == nil || !strings.Contains(shown, "no room") {
			self.t.Fatalf("ur stores past the cap, or doesn't say why not: %v: %s", err, shown)
		}
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await("New repository", func(page Snapshot) bool { return page.Bool("repositories.can_make") })
	page.Act("MakeRepository", name, false)
	answer := page.Await("an answer", func(page Snapshot) bool {
		return page.Text("repositories.answer.name") == name && !page.Bool("repositories.making")
	})
	if answer.Text("repositories.answer.refusal_id") != "full" || hasRepository(answer, name) {
		self.t.Fatalf("%s stores past the cap, or doesn't say why not: %s", self.Name, answer)
	}
}

// ST4, HOME-5. At the cap nothing more is stored, and what is there stays readable, also after a restart. Nothing is deleted to
// make room, and with the cap lifted the same step goes through.
func TestJourneyCapsItsStorage(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.CapStorage(smallestCap, "fits")
		app.awaitFull(false)
		app.MakeRepository("recipes")

		app.CapStorage(reachedCap, "refuses")
		app.awaitFull(true)
		app.requireNoRoom("letters")
		app.AwaitRepository("recipes")
		app.Restart()
		app.AwaitOnline()
		app.awaitFull(true)
		app.requireNoRoom("letters")
		app.AwaitRepository("recipes")

		app.CapStorage(0, "fits")
		app.awaitFull(false)
		app.MakeRepository("letters")
		app.AwaitRepository("recipes")
	})
}
