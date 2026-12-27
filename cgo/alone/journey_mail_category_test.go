//go:build sidecar_alone

package alone

// journey_mail_category_test.go -- journey C's first permissions: a person's address, and a category for a shop. Each needs
// the person's leave and has only this app to ask for it.

import (
	"strings"
	"testing"
)

func TestJourneyMakesAMailCategory(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		if app.ur == nil {
			// a category stands beside the person's own address, and before they have one the page says so
			page := app.Open("NewCategory")
			page.Act("EditSite", "shop.example")
			page.Await("that there is no mailbox yet", func(page Snapshot) bool {
				return page.Text("vault_error_id") == "MAIL_NO_MAILBOX" && !page.Bool("can_create")
			})
			page.Close()
		}
		app.MakeAddress("dana")
		label, address := app.MakeCategory("shop.example")
		if label == "" || !strings.Contains(address, "@"+label+".") {
			t.Fatalf("%s makes the category %q with the address %q", app.Name, label, address)
		}
	})
}
