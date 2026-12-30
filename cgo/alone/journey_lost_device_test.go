//go:build sidecar_alone

package alone

// journey_lost_device_test.go -- journey B: a person loses their only device, and comes back into their network on a new one
// with nothing but their sign-in and the 12 words. DESIGN.md §5.6 and §7.9 (Recovery); the row "A person whose only device is
// gone" of DESIGN-UI.md's set-up and Your devices.
//
// On the free plan the storage goes with the device, so the way back there is an export (journey_export_test.go).

import (
	"slices"
	"strings"
	"testing"
)

func TestJourneyComesBackWithTheWords(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Compute)
		words := app.SetUp()
		app.MakeRepository("recipes")
		app.Lose()

		back := app.Beside(app.kind)
		back.SignIn(app)
		back.AwaitWaiting()
		if back.ur != nil {
			urComesBack(t, back, words)
			return
		}
		page := back.openWaiting()
		page.Await("that a code can be entered", func(page Snapshot) bool { return page.Bool("can_enter_code") })
		// the network can't know that its only device is lost, so that one could let this one in as well as the words
		if by := page.Await("who lets it in", func(page Snapshot) bool { return page.Text("by_id") != "" }).Text("by_id"); by != "device" {
			t.Errorf("%s says that %q lets the device in", back.Name, by)
		}

		// a word that is on no list, words in another order, and another network's
		page.EnterWords(append(slices.Clone(words[:11]), "urnetwork"))
		if back.Name != "browser" {
			wrong := page.Await("that a word is wrong", func(page Snapshot) bool { return page.Text("error_id") != "" })
			if wrong.Text("error_id") != "words" || wrong.Number("code_word_position") != 12 {
				t.Errorf("%s says of a wrong word: %s", back.Name, wrong)
			}
		}

		page.EnterWords(words)
		sent := page.Await("that the code was taken", func(page Snapshot) bool {
			return slices.Contains([]string{"counts", "counts_by_holder"}, page.Text("code_id")) || page.Text("error_id") != ""
		})
		if sent.Text("error_id") != "" || sent.Number("code_at_millis") == 0 {
			t.Fatalf("%s doesn't take the code: %s", back.Name, sent)
		}
		page.Close()
		// the words are asked for once more later, and are kept nowhere until then
		back.requireNowhere(words)
		back.Restart()
		back.AwaitWaiting()

		back.AfterDays(recoveryDays)
		page = back.openWaiting()
		page.Await("that the code counts now", func(page Snapshot) bool { return page.Text("state_id") == "let_in" && page.Bool("can_enter_code") })
		page.EnterWords(words)
		back.AwaitOnline()
		back.AwaitRepository("recipes")
		back.requireNowhere(words)
		back.Restart()
		back.AwaitOnline()
		back.AwaitRepository("recipes")
	})
}

func urComesBack(t *testing.T, back *App, words []string) {
	if shown, err := back.ur.enter(t.Context(), []typed{{prompt: "recovery code (12 words): ", answer: strings.Join(words[:11], " ") + " urnetwork"}},
		"login", "--recover"); err == nil {
		t.Errorf("ur takes a word that is on no list: %s", shown)
	}
	if shown := back.urRecover(words); !strings.Contains(shown, "recovery filed as proposal") {
		t.Fatalf("ur doesn't take the code: %s", shown)
	}
	back.requireNowhere(words)
	back.AfterDays(recoveryDays)
	back.Until("that the code counts now", func() bool {
		shown := back.urRecover(words)
		return strings.Contains(shown, "recovered: this device is admitted")
	})
	back.AwaitOnline()
	back.AwaitRepository("recipes")
	back.Restart()
	back.AwaitOnline()
}
