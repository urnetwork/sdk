//go:build sidecar_alone

package alone

// journey_account_deletion_test.go -- Delete my account (DESIGN-UI.md A3, D-UI-141): what the page says is lost, the no,
// the yes, and what is left afterwards at our server and on the device. ur asks the person to sign in and to type the account's
// name.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJourneyReadsWhatADeletionLosesOnCommunity(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) { journeyDeletionPage(t, app, Community, "own_devices") })
}

func TestJourneyReadsWhatADeletionLosesOnPro(t *testing.T) {
	t.Parallel()
	// Pro keeps its storage on the person's own devices too (decisions 1365 and 1493)
	forEachApp(t, func(t *testing.T, app *App) { journeyDeletionPage(t, app, Pro, "own_devices") })
}

// Signed in to a Team, the page says that the account's own network is another one than the app shows, and tells nothing of the
// Team's storage as lost: the Team remains.
func TestJourneyReadsWhatADeletionLosesInATeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		app.requireDeletionPage("another_network")
	})
}

func journeyDeletionPage(t *testing.T, app *App, plan Plan, storage string) {
	t.Parallel()
	app.SignUp()
	if plan != Community {
		app.Pay(plan)
	}
	app.SetUp()
	app.requireDeletionPage(storage)
}

// The page, and the person leaves it without a yes: nothing is deleted.
func (self *App) requireDeletionPage(storage string) {
	self.t.Helper()
	if self.Name == "ur" {
		words := map[string]string{"own_devices": "are on your own devices", "another_network": "your personal network if you have one. The Teams will remain."}[storage]
		if shown := self.urDeleteAccount(false); !strings.Contains(shown, words) {
			self.t.Errorf("ur says %q where the storage is %s", shown, storage)
		}
	} else {
		page := self.Open("AccountDeletion")
		shown := page.Await("what is lost", func(page Snapshot) bool { return !page.Bool("checking") })
		switch elsewhere := shown.Bool("other_network"); {
		case storage == "another_network":
			// what is stored with us, and the subscriptions, are read once the person is in their own network
			if !elsewhere || shown.Bool("show_warning") || shown.Text("storage") != "either" {
				self.t.Errorf("%s says %s in a Team", self.Name, shown)
			}
		case elsewhere || shown.Bool("check_failed") || shown.Text("storage") != storage:
			self.t.Errorf("%s says %s where the storage is %s", self.Name, shown, storage)
		}
		page.Close()
	}
	if !self.isTaken() || !self.world.deleted(self.t, self.NetworkId).Stands {
		self.t.Fatalf("%s deleted the account without a yes", self.Name)
	}
	self.Restart()
	self.AwaitOnline()
}

func TestJourneyDeletesTheAccount(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		app.MakeAddress("dana")
		site := "gone-" + app.NetworkId + ".example"
		app.MakeCategory(site)
		if !app.isTaken() {
			t.Fatalf("%s doesn't sign its person in", app.Name)
		}
		networkId, address := app.NetworkId, app.Address
		app.deleteAccount()
		if app.isTaken() {
			t.Errorf("%s signs in to the deleted account", app.Name)
		}
		if left := app.world.deleted(t, networkId); left.Stands || !left.Queued || len(left.Rows) != 0 || left.Devices != 0 {
			t.Errorf("our server keeps of the deleted account: %+v", left)
		}
		app.requireNothingOf(networkId, address, site)
		// another account on the same device
		app.SignUp()
		app.SetUp()
		if app.NetworkId == networkId {
			t.Fatal("the new account is the old one")
		}
		if app.Name == "ur" {
			if shown := app.Ur("burner", "ls"); strings.Contains(shown, site) {
				t.Fatalf("ur shows the deleted account's category: %s", shown)
			}
			return
		}
		home := app.openToRead("BurnerHome")
		defer home.Close()
		home.Await("no category", func(home Snapshot) bool {
			return isRead(home) && home.Number("category_count") == 0 && home.Number("burned_count") == 0
		})
	})
}

// The device's files hold nothing that names the account or what its person had: no path with its network, and no text with
// its address or its site. app.log is these tests' record of what the app printed.
func (self *App) requireNothingOf(networkId string, words ...string) {
	self.t.Helper()
	err := filepath.WalkDir(self.directory, func(path string, entry os.DirEntry, err error) error {
		if err != nil || path == self.logPath() {
			return nil
		}
		name := strings.TrimPrefix(path, self.directory)
		if strings.Contains(name, networkId) {
			self.t.Errorf("%s keeps %s of the deleted account", self.Name, name)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, word := range words {
			if bytes.Contains(content, []byte(word)) {
				self.t.Errorf("%s keeps %q of the deleted account in %s", self.Name, word, name)
			}
		}
		return nil
	})
	if err != nil {
		self.t.Fatal(err)
	}
}
