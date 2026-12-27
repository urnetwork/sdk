//go:build sidecar_alone

package alone

// journey_own_cloud_test.go -- a machine in the person's own Google Cloud or AWS account (DESIGN-UI.md CL1 to CL10;
// INTEGRATION.md ENC-5, ENC-6). Nothing here reaches a cloud: the page's first steps are walked up to the sign-in at Google
// and the place at AWS.

import (
	"strings"
	"testing"
)

// The kinds of machine that the page offers.
var ownCloudKinds = []string{"indexer", "indexer_enclave", "agents_enclave"}

func (self *App) requireNoOwnMachine() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("cloud"); !strings.Contains(shown, "No server of yours in a cloud.") {
			self.t.Errorf("ur lists machines for a person who made none: %s", shown)
		}
		return
	}
	page := self.Open("CloudMachines")
	defer page.Close()
	shown := page.Await("the machines", func(page Snapshot) bool {
		return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
	})
	if len(shown.List("machines")) != 0 || shown.Number("unfinished_count") != 0 {
		self.t.Errorf("%s lists machines for a person who made none: %s", self.Name, shown)
	}
}

// Both clouds, each with every kind of machine that it can hold, and nothing chosen for the person.
func (self *App) openCloudSetup() *View {
	self.t.Helper()
	page := self.Open("CloudSetup", "", "")
	shown := page.Await("the clouds", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	for _, cloud := range []string{"gcp", "aws"} {
		offer := shown.Row("offers", "cloud_id", cloud)
		for _, kind := range ownCloudKinds {
			if offer.Row("kinds", "id", kind) == nil {
				self.t.Errorf("%s offers no %s at %s: %s", self.Name, kind, cloud, shown)
			}
		}
	}
	if shown.Text("step_id") != "cloud" || shown.Text("choice.cloud_id") != "" {
		self.t.Errorf("%s has chosen a cloud for its person: %s", self.Name, shown)
	}
	return page
}

func TestJourneyOwnCloudAtGoogle(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		app.requireNoOwnMachine()
		if app.ur != nil {
			t.Fatal("ur lists and deletes the machines in the person's own cloud, and has no command that makes one")
		}
		page := app.openCloudSetup()
		defer page.Close()
		page.Act("ChooseCloud", "gcp")
		page.Await("the sign-in", func(page Snapshot) bool { return page.Text("step_id") == "account" })
		page.Act("SignIn")
		page.Await("Google's page", func(page Snapshot) bool {
			if id := page.Text("notice_error_id"); id != "" {
				t.Fatalf("%s opens no page of Google's to sign in: %s", app.Name, page)
			}
			return page.Text("act_id") == "sign_in" && page.Text("sign_in_page_id") != ""
		})
		page.Act("CancelSignIn")
		page.Await("the end of the sign-in", func(page Snapshot) bool { return page.Text("act_id") == "" })
		app.requireNoOwnMachine()
	})
}

func TestJourneyOwnCloudAtAws(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		app.requireNoOwnMachine()
		if app.ur != nil {
			t.Fatal("ur lists and deletes the machines in the person's own cloud, and has no command that makes one")
		}
		page := app.openCloudSetup()
		defer page.Close()
		page.Act("ChooseCloud", "aws")
		page.Await("what to make", func(page Snapshot) bool { return page.Text("step_id") == "kind" })
		page.Act("ChooseKind", "agents_enclave")
		page.Act("Next")
		page.Await("where and how big", func(page Snapshot) bool { return page.Text("step_id") == "place" && len(page.List("regions")) != 0 })
		// where the machine would stand is known without a sign-in, and nothing is made before Create
		page.Act("Back")
		page.Await("what to make", func(page Snapshot) bool { return page.Text("step_id") == "kind" })
		app.requireNoOwnMachine()
	})
}
