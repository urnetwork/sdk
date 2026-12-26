//go:build sidecar_alone

package alone

// journey_lost_keys_test.go -- journey B: a device whose key store lost its key, as after a new login password or a repair of
// the system. The person is still signed in, and gets going again on it: with their 12 words, as a new device that another of
// theirs lets in, or as the old one once more after that. DESIGN.md §5.9 (D-CORE-15; owner decision 1175), QD-1764.
//
// A browser never loses its keys alone: "A browser clears the storage that holds its island, or somebody clears the site's
// data, and the keys go with it" (DESIGN.md §11.13.1, risks). There the person signs in again, and the words let them in
// (TestJourneyComesBackWithTheWords has the days that pass until then).

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A code that is right in itself, of nobody's.
var anotherCode = append(slices.Repeat([]string{"abandon"}, 11), "about")

// The platform's key store has the Sidecar's key no more, while the app is away: the Keychain's and the Keystore's item on a
// phone and the Mac, and on Linux without a keyring the file beside the note of which store is in use.
func (self *App) LoseKeys() {
	self.t.Helper()
	lost := 0
	self.away(func() {
		err := filepath.WalkDir(self.directory, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			name, _ := hex.DecodeString(entry.Name())
			switch filepath.Base(filepath.Dir(path)) {
			case "keys":
				if !strings.HasPrefix(string(name), "urnetwork-sidecar-v1/unlock/") {
					return nil
				}
			case "keystore":
				if len(name) == 0 {
					return nil
				}
			default:
				return nil
			}
			lost++
			return os.Remove(path)
		})
		if err != nil && !os.IsNotExist(err) {
			self.t.Fatal(err)
		}
	})
	if lost == 0 {
		self.t.Fatalf("%s keeps no key where the journey looks for one", self.Name)
	}
	self.awaitKeysLost()
}

func (self *App) awaitKeysLost() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.awaitStatus(self.t, "to say that its keys are lost", func(status *urStatus) bool {
			return len(status.Networks) == 1 && status.Networks[0].Reason == "keystore_lost"
		})
		return
	}
	self.awaitStanding("to say that its keys are lost", func(standing Snapshot) bool {
		return standing.Text("reason_id") == "keystore_lost" || standing.Text("reason") == "keystore_lost"
	})
}

// The page of lost keys, once it was read and says who would let a new device in.
func (self *App) openLostKeys(admitter string) *View {
	self.t.Helper()
	page := self.Open("LostKeys", true)
	page.Await("who lets a new device in", func(page Snapshot) bool {
		return page.Text("state_id") == "choose" && page.Bool("has_code_field") && page.Text("admitter_id") == admitter
	})
	return page
}

func (self *View) unlock(words []string) {
	self.app.t.Helper()
	self.Act("Unlock", []byte(strings.Join(words, " ")))
}

func TestJourneyOpensLostKeysWithTheWords(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		words := app.SetUp()
		app.MakeRepository("recipes")
		if app.Name == "browser" {
			app.Lose()
			app.start()
			app.SignIn(app)
			app.AwaitWaiting()
			page := app.openWaiting()
			page.Await("that the words let it in", func(page Snapshot) bool { return page.Bool("can_enter_code") && page.Text("by_id") == "code" })
			page.EnterWords(words)
			page.Await("that the code was taken", func(page Snapshot) bool { return page.Text("code_id") == "counts" })
			return
		}
		app.LoseKeys()

		mistyped := append(slices.Clone(words[:11]), "urnetwork")
		if app.ur != nil {
			for _, wrong := range [][]string{mistyped, anotherCode} {
				if shown, err := app.ur.enter(t.Context(), []typed{{prompt: "recovery code (12 words): ", answer: strings.Join(wrong, " ")}}, "keychain", "recover"); err == nil {
					t.Fatalf("ur opens lost keys with other words: %s", shown)
				}
			}
			app.awaitKeysLost()
			shown := app.UrAnswering([]typed{{prompt: "recovery code (12 words): ", answer: strings.Join(words, " ")}}, "keychain", "recover")
			if !strings.Contains(shown, "the same device as before") {
				t.Fatalf("ur doesn't open the lost keys: %s", shown)
			}
		} else {
			page := app.openLostKeys("code")
			page.unlock(mistyped)
			typo := page.Await("that a word is wrong", func(page Snapshot) bool { return page.Text("code_error_id") != "" })
			if typo.Number("code_word_position") != 12 || typo.Number("try_count") != 0 {
				t.Errorf("%s says of a mistyped word: %s", app.Name, typo)
			}
			page.unlock(anotherCode)
			wrong := page.Await("that the code is another's", func(page Snapshot) bool {
				return page.Text("state_id") == "choose" && page.Number("try_count") == 1 && page.Text("code_error_id") != ""
			})
			if wrong.Text("code_error_id") != "RECOVERY_UNLOCK_WRONG_CODE" || !wrong.Bool("can_unlock") {
				t.Errorf("%s says of another network's code: %s", app.Name, wrong)
			}
			// closed with nothing chosen, it is all as before
			page.Close()
			app.Restart()
			app.awaitKeysLost()
			page = app.openLostKeys("code")
			page.unlock(words)
			page.Await("that the keys are back", func(page Snapshot) bool { return page.Text("state_id") == "opened" })
			page.Close()
		}
		app.AwaitOnline()
		app.AwaitRepository("recipes")
		app.requireNowhere(words)
		app.Restart()
		app.AwaitOnline()
		app.AwaitRepository("recipes")
	})
}

// The person has another device, and starts new on this one: it is let in as any new device. Until then the old one can come
// back, and after that it can't.
func TestJourneyStartsNewAfterLostKeys(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		if app.Name == "browser" {
			startsNewInTheBrowser(t, app)
			return
		}
		app.SignUp()
		app.Pay(Pro)
		words := app.SetUp()
		app.MakeRepository("recipes")
		other := app.Beside(app.next())
		other.SignIn(app)
		app.LetIn(other, other.AwaitWaiting())
		other.AwaitOnline()
		app.LoseKeys()

		app.startNew(false)
		app.awaitKeysLost()
		app.startNew(true)
		app.AwaitWaiting()
		app.takeOldBack(words)
		app.AwaitOnline()
		app.AwaitRepository("recipes")

		app.LoseKeys()
		app.startNew(true)
		other.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		app.AwaitRepository("recipes")
		app.requireNoWayBack()
	})
}

func startsNewInTheBrowser(t *testing.T, app *App) {
	app.SignUp()
	app.Pay(Pro)
	app.SetUp()
	app.MakeRepository("recipes")
	other := app.Beside(app.next())
	other.SignIn(app)
	app.LetIn(other, other.AwaitWaiting())
	other.AwaitOnline()
	app.Lose()
	app.start()
	app.SignIn(app)
	other.LetIn(app, app.AwaitWaiting())
	app.AwaitOnline()
	app.AwaitRepository("recipes")
}

// Starting new on the device that lost its keys, up to the app's question, and the person's yes or no to it.
func (self *App) startNew(confirms bool) {
	self.t.Helper()
	if self.ur != nil {
		answers := []typed{{prompt: "[y/N] ", answer: "y"}, {prompt: "[y/N] ", answer: "n"}}
		says := "nothing changed"
		if confirms {
			answers[1].answer, says = "y", "the old device is given up"
		}
		if shown := self.UrAnswering(answers, "keychain", "start-over"); !strings.Contains(shown, says) {
			self.t.Fatalf("ur's start over says %s", shown)
		}
		if confirms {
			self.connectUr(self.siteSignIn())
		}
		return
	}
	page := self.openLostKeys("device")
	defer page.Close()
	asks := page.Await("that it can start new", func(page Snapshot) bool { return page.Bool("can_start_new") })
	if !asks.Bool("can_come_back") {
		self.t.Errorf("%s doesn't say that the old device can come back: %s", self.Name, asks)
	}
	if !confirms {
		return
	}
	page.Act("StartNew")
	end := page.Await("that it started new", func(page Snapshot) bool {
		return page.Text("state_id") == "started" || page.Text("start_error_id") != ""
	})
	if end.Text("old_sidecar_id") == "" {
		self.t.Fatalf("%s doesn't start new: %s", self.Name, end)
	}
}

// The person found their words after all, and takes the start over back.
func (self *App) takeOldBack(words []string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, {prompt: "recovery code (12 words): ", answer: strings.Join(words, " ")}},
			"keychain", "start-over", "--undo")
		if !strings.Contains(shown, "the old device is back") {
			self.t.Fatalf("ur doesn't bring the old device back: %s", shown)
		}
		return
	}
	page := self.Open("TakeBack")
	defer page.Close()
	page.Await("that the words bring it back", func(page Snapshot) bool { return page.Bool("can_take_back") && page.Bool("has_code_field") })
	page.Act("TakeBackWithCode", []byte(strings.Join(anotherCode, " ")))
	page.Await("that the code is another's", func(page Snapshot) bool { return page.Text("state_id") == "choose" && page.Text("error_id") != "" })
	page.Act("TakeBackWithCode", []byte(strings.Join(words, " ")))
	page.Await("that the old device is back", func(page Snapshot) bool { return page.Text("state_id") == "returned" })
}

// Another device let the new one in, so the old one is given up for good.
func (self *App) requireNoWayBack() {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "[y/N] ", answer: "n", optional: true}}, "keychain", "start-over", "--undo"); err == nil {
			self.t.Fatalf("ur still offers the old device: %s", shown)
		}
		return
	}
	page := self.Open("TakeBack")
	defer page.Close()
	page.Await("that nothing is kept, or can't come back", func(page Snapshot) bool {
		return !page.Bool("can_take_back") && (page.Text("read.state") == "empty" || page.Text("refusal_id") != "")
	})
}
