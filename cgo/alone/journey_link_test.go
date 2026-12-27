//go:build sidecar_alone

package alone

// journey_link_test.go -- journey F: a file by link inside one's own network (owner decision 1433, plan/PORTING-SHARE.md). Each
// app makes one and opens one.

import (
	"bytes"
	"testing"
)

// A link opens its file as often as it says and until it is ended, on the network's own devices, and nowhere else.
func TestJourneySharesAFileByLink(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()
		stranger := app.Beside(app.colleague())
		stranger.SignUp()
		stranger.Pay(Compute)
		stranger.SetUp()

		letter := bytes.Repeat([]byte("the garden's plan\n"), 10_000)
		link, _ := app.MakeLink("plan.txt", letter)
		if _, refused := stranger.OpenLink(link); refused == "" {
			t.Fatalf("%s opens the link of another network", stranger.Name)
		}
		if came, refused := second.OpenLink(link); !bytes.Equal(came, letter) {
			t.Fatalf("%s doesn't get the file: %d bytes, %q", second.Name, len(came), refused)
		}
		if _, refused := second.OpenLink(link); refused == "" {
			t.Errorf("%s opens a link a second time that works once", second.Name)
		}

		// the other way, and ended before anybody opened it
		back, _ := second.MakeLink("answer.txt", letter[:100])
		second.Restart()
		second.AwaitOnline()
		if came, refused := app.OpenLink(back); !bytes.Equal(came, letter[:100]) {
			t.Fatalf("%s doesn't get the file after the restart: %q", app.Name, refused)
		}
		last, id := app.MakeLink("draft.txt", letter)
		app.EndLink(id)
		if _, refused := second.OpenLink(last); refused == "" {
			t.Errorf("%s opens a link that %s ended", second.Name, app.Name)
		}
	})
}
