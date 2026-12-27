//go:build sidecar_alone

package alone

import (
	"testing"
)

// The person connects the web browser on their computer to Burner, once, by the number that both show, and has shop.example's
// form filled through it (DESIGN-UI.md B8, DESIGN.md §18.8, §15.8; SITE-4). A browser that nobody allowed gets nothing, each
// password takes the computer's unlock, no other site gets shop.example's login, the browser stays connected after a restart,
// and one that the person removed gets nothing more. A phone fills through its system and ur.io's page shows the login: there
// the person has the password itself.
func TestJourneyFillsThroughTheWebBrowser(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		app.MakeAddress("dana")
		label, address := app.MakeCategory("shop.example")
		password := app.NewLoginPassword(label)
		if !app.servesBrowsers() {
			if shown := app.SeePassword(label); shown != password {
				t.Fatalf("%s gives its person no password to copy into shop.example's form", app.Name)
			}
			return
		}

		browser := app.OpenWebBrowser()
		if logins, refused := browser.Logins("https://shop.example", ""); len(logins) != 0 || refused != "unpaired" {
			t.Fatalf("%s tells a browser that nobody allowed of %d logins: %q", app.Name, len(logins), refused)
		}
		number := browser.Connect()
		app.says(false)
		if app.AllowWebBrowser(number) || browser.Connected() {
			t.Fatalf("%s connects a browser against its person's no", app.Name)
		}
		app.says(true)
		number = browser.Connect()
		if !app.AllowWebBrowser(number) || !browser.Connected() {
			t.Fatalf("%s doesn't connect the browser", app.Name)
		}

		logins, refused := browser.Logins("https://shop.example", "")
		login := logins[address]
		if len(logins) != 1 || login == "" {
			t.Fatalf("%s offers shop.example's form %v: %q", app.Name, logins, refused)
		}
		app.says(false)
		if filled, refused := browser.Fill("https://shop.example", login); filled != "" || refused == "" {
			t.Fatalf("%s fills a password against its person's no", app.Name)
		}
		app.says(true)
		if filled, refused := browser.Fill("https://shop.example", login); filled != password {
			t.Fatalf("%s fills shop.example's form with another password than its own: %q", app.Name, refused)
		}
		for _, site := range []string{"https://inn.example", "https://shop.example.inn.example", "http://shop.example"} {
			if logins, _ := browser.Logins(site, ""); len(logins) != 0 {
				t.Errorf("%s offers %s the login of shop.example", app.Name, site)
			}
			if stolen, _ := browser.Fill(site, login); stolen != "" {
				t.Fatalf("%s gives %s the password of shop.example", app.Name, site)
			}
		}

		app.Restart()
		app.AwaitOnline()
		if filled, refused := browser.Fill("https://shop.example", login); filled != password {
			t.Fatalf("%s doesn't fill shop.example's form after a restart: %q", app.Name, refused)
		}
		app.RemoveWebBrowsers()
		if filled, refused := browser.Fill("https://shop.example", login); filled != "" || refused != "unpaired" {
			t.Fatalf("%s fills for a browser that its person removed: %q", app.Name, refused)
		}
	})
}

// The person finds a login over any program and copies its password, after the computer's unlock; it leaves the clipboard after
// a while (DESIGN-UI.md B6 and B8; MAIL-2). A computer's app has that window. Elsewhere the person copies the password from the
// login's own card, and in ur by its command.
func TestJourneyFindsALogin(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		app.MakeAddress("dana")
		label, _ := app.MakeCategory("shop.example")
		app.MakeCategory("inn.example")
		password := app.NewLoginPassword(label)
		if app.ur != nil || !app.servesBrowsers() {
			if shown := app.SeePassword(label); shown != password {
				t.Fatalf("%s gives its person no password to copy", app.Name)
			}
			return
		}
		app.says(false)
		if copied, _ := app.FindLoginAndCopy("shop"); copied != "" {
			t.Fatalf("%s copies a password against its person's no", app.Name)
		}
		app.says(true)
		if copied, seconds := app.FindLoginAndCopy("shop"); copied != password || seconds <= 0 || 60 < seconds {
			t.Fatalf("%s copies another password than the login's, or for %d seconds", app.Name, seconds)
		}
	})
}
