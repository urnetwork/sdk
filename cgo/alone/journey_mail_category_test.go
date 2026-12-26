//go:build sidecar_alone

package alone

// journey_mail_category_test.go -- journey C's first permission: a category for a shop, which needs the person's leave and
// has only this app to ask for it.

import (
	"strings"
	"testing"
)

func TestJourneyMakesAMailCategory(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		if app.Name == "ur" {
			if shown := app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "burner", "create", "shop.example"); !strings.Contains(shown, "shop") {
				t.Fatalf("ur makes no category: %q", shown)
			}
			return
		}
		page := app.Open("NewCategory")
		page.Act("EditSite", "shop.example")
		page.Await("Create", func(page Snapshot) bool { return page.Bool("can_create") })
		page.Act("Create")
		end := page.Await("the category", func(page Snapshot) bool {
			return page.Text("created.label") != "" || page.Text("task.error_id") != "" || page.Text("task.approval_id") != ""
		})
		if end.Text("created.label") == "" {
			t.Fatalf("%s makes no category: %s", app.Name, end)
		}
	})
}
