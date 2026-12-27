//go:build sidecar_alone

package alone

// journey_own_cloud_test.go -- a machine in the person's own Google Cloud or AWS account (DESIGN-UI.md CL1 to CL10;
// INTEGRATION.md ENC-5, ENC-6). Nothing here reaches a cloud: the steps are walked up to the sign-in at Google and to the page
// that AWS makes the machine on, and nothing is made before the person's yes. The rest needs the clouds:
// sidecartest/fault/fs145.go walks it against stand-ins of both, and build's cloud/prove-own-cloud.zsh in a real account.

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

// One ur cloud new, in which the clouds and the kinds are numbers of a list: every kind that a cloud can hold is in it.
func (self *App) urNewInCloud(answers []typed, args ...string) string {
	self.t.Helper()
	// the address is on the screen, and no browser opens it here
	self.ur.environment = append(self.ur.environment, "BROWSER=true")
	// a person who gives up ends the command, which is no success
	shown, _ := self.ur.enter(self.t.Context(), answers, append([]string{"cloud", "new"}, args...)...)
	for _, part := range []string{"Where should the server run?", "AWS, which bills you directly", "Google Cloud, which bills you directly", "What is it for?",
		"(an ordinary server, whose memory the cloud can read)", "keep search going, sealed: ", "run agents, sealed in the same way"} {
		if !strings.Contains(shown, part) {
			self.t.Errorf("ur cloud new shows no %q: %s", part, shown)
		}
	}
	return shown
}

// The address under ur's words for the sign-in, "" while its line isn't whole.
func ownCloudSignInAddress(shown string) string {
	_, after, _ := strings.Cut(shown, "Sign in to Google Cloud:\n\n  ")
	address, _, isWhole := strings.Cut(after, "\n")
	if !isWhole {
		return ""
	}
	return strings.TrimSpace(address)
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
			// the person looks at Google's address, and gives up before anybody signed in
			shown := app.urNewInCloud([]typed{
				{prompt: "Number: ", answer: "2"},
				{prompt: "Number: ", answer: "1"},
				{prompt: "Sign in to Google Cloud:", does: func(shown string) bool { return ownCloudSignInAddress(shown) != "" }, answer: "\x03"},
			}, "--region=us-central1", "--size=cpu-2")
			if address := ownCloudSignInAddress(shown); !strings.HasPrefix(address, "https://accounts.google.com/") {
				t.Errorf("ur sends its person to %q to sign in at Google", address)
			}
			if strings.Contains(shown, "make this server?") {
				t.Errorf("ur asks for the yes before anybody signed in: %s", shown)
			}
			app.requireNoOwnMachine()
			return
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
			shown := app.urNewInCloud([]typed{
				{prompt: "Number: ", answer: "1"},
				{prompt: "Number: ", answer: "1"},
				{prompt: "make this server? [y/N] ", answer: "n"},
			}, "--region=us-east-2", "--size=cpu-2")
			// the price is there before the yes, each part of it and its day
			for _, part := range []string{"AWS, us-east-2, ", " disk", "about $", "its own disks $", "address $", "AWS's list prices of 20", "AWS bills you directly.", "nothing was made"} {
				if !strings.Contains(shown, part) {
					t.Errorf("ur shows no %q before the server is made: %s", part, shown)
				}
			}
			app.requireNoOwnMachine()
			return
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

// The network's search on a sealed machine at AWS, made up to AWS's own page. Before that page our server gives the machine its
// one-time key, which names it as the network's sealed indexer (decision 1628): a refusal there would end the making.
func TestJourneyOwnCloudSealedSearchAtAws(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		app.AwaitOnline()
		app.AcceptTiers()
		app.requireNoOwnMachine()
		if app.ur != nil {
			// the address is on the screen, and no browser opens it here
			app.ur.environment = append(app.ur.environment, "BROWSER=true")
			made := app.Terminal("cloud", "new", "--cloud=aws", "--kind=indexer_enclave", "--region=us-east-2", "--size=cpu-2")
			made.Await("make this server? [y/N] ")
			made.Type("y")
			made.Await("it waits for your approval")
			app.Approve("enclave_create")
			made.Await("Make it in the AWS console:")
			address := made.AwaitText("When it finishes, open its Outputs")
			for _, part := range []string{"https://console.aws.amazon.com/cloudformation/home?region=us-east-2", "alone-templates-example.s3.us-east-2.amazonaws.com", "&param_Invite="} {
				if !strings.Contains(address, part) {
					t.Errorf("ur sends its person to %q to make the server, which names no %q", address, part)
				}
			}
			made.Await("The link behind Return to the app: ")
			return
		}
		page := app.openCloudSetup()
		defer page.Close()
		page.Act("ChooseCloud", "aws")
		page.Await("what to make", func(page Snapshot) bool { return page.Text("step_id") == "kind" })
		page.Act("ChooseKind", "indexer_enclave")
		page.Act("Next")
		page.Await("where and how big", func(page Snapshot) bool { return page.Text("step_id") == "place" && len(page.List("regions")) != 0 })
		page.Act("ChooseRegion", "us-east-2")
		page.Act("ChooseSize", "cpu-2")
		priced := page.Await("the price", func(page Snapshot) bool {
			return page.Text("choice.region_id") == "us-east-2" && page.Text("choice.size_id") == "cpu-2" && page.Number("price.monthly_micros") != 0
		})
		page.Act("Create", int64(priced.Number("price.version")))
		// the page says whose turn it is: the person's, in Pending approvals and then at AWS
		await := func(what string, is func(page Snapshot) bool) Snapshot {
			return page.Await(what, func(page Snapshot) bool {
				if page.Text("notice_error_id") != "" || page.Text("machine.error_id") != "" {
					t.Fatalf("%s makes no sealed machine at AWS: %s", app.Name, page)
				}
				return is(page)
			})
		}
		if !await("what waits for the person", func(page Snapshot) bool { return page.Bool("waits_for_approval") || page.Bool("waits_for_console") }).Bool("waits_for_console") {
			app.Approve("enclave_create")
		}
		made := await("AWS's page", func(page Snapshot) bool { return page.Bool("waits_for_console") })
		if made.Text("machine.kind_id") != "indexer_enclave" || made.Text("machine.confidential_id") != "sev-snp" && made.Text("machine.confidential_id") != "" {
			t.Errorf("%s makes another machine: %s", app.Name, made)
		}
	})
}
