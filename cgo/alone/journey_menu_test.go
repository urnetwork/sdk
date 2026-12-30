//go:build sidecar_alone

package alone

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// An app of a phone that was left ends within five minutes.
const leftAppEnds = 330 * time.Second

// The menu beside a desktop's clock (DESIGN-UI.md D1 to D4, UI-26): this computer and the person's other device, the ports that
// both serve and the programs, each row with what it copies or opens. A port that the person hides is gone from it. The app
// alone fills it: nothing else of ours is on the computer. A phone, the browser and ur have no such menu: there Bridge shows the
// person's computer and its ports.
func TestJourneySeesTheNetworkInTheMenu(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		other := app.withComputer()
		if !app.hasPorts() || app.ur != nil {
			port := other.StartServer()
			other.LabelPort(port, "the cellar page")
			app.AwaitPort(port, true)
			other.HidePort(port, true)
			app.AwaitPort(port, false)
			return
		}
		here, there := app.StartServer(), other.StartServer()
		app.LabelPort(here, "the garden page")
		other.LabelPort(there, "the cellar page")
		app.AwaitPort(there, true)

		menu := app.Open("NetworkMenu")
		defer func() { menu.Close() }()
		menu.Act("MenuOpened")
		shown := menu.Await("both computers and what they serve", func(page Snapshot) bool {
			return page.Bool("Loaded") && menuRow(page, "device", "") != nil && menuRow(page, "listener", fmt.Sprint(here)) != nil &&
				menuRow(page, "listener", fmt.Sprint(there)) != nil && menuRow(page, "programs_empty", "") != nil
		})
		for _, port := range []int{here, there} {
			if copied := menu.copies(shown, port); !strings.HasSuffix(copied, ":"+fmt.Sprint(port)) {
				t.Fatalf("a click on port %d copies %q", port, copied)
			}
		}
		if menuRow(shown, "listener", "the garden page") == nil || menuRow(shown, "listener", "the cellar page") == nil {
			t.Fatalf("%s's menu doesn't say what the ports are: %s", app.Name, shown)
		}

		app.HidePort(here, true)
		menu.Await("the menu without the hidden port", func(page Snapshot) bool {
			return menuRow(page, "listener", fmt.Sprint(there)) != nil && menuRow(page, "listener", fmt.Sprint(here)) == nil
		})
		menu.Act("MenuClosed")
	})
}

// What a click on the row of a port copies.
func (self *View) copies(shown Snapshot, port int) string {
	self.app.t.Helper()
	if self.app.Name == "linux" {
		// it draws the menu from the groups themselves
		for _, group := range shown.List("ListenerGroups") {
			for _, entry := range group.List("Entries") {
				if text := entry.Text("CopyText"); strings.HasSuffix(text, ":"+fmt.Sprint(port)) {
					return text
				}
			}
		}
		return ""
	}
	row, clicked := menuRow(shown, "listener", fmt.Sprint(port)), Snapshot{}
	if row.Text("KindId") != "copy" {
		return ""
	}
	self.Read("GetRow", &clicked, row.Text("Key"))
	return clicked.Text("CopyText")
}

// A desktop app goes on once its window is closed (owner decision 1231, the setting keep_running): the person's other devices
// still see what the computer serves, and what starts meanwhile. A phone stops soon after the person leaves it, and shows what came
// meanwhile once they are back.
func TestJourneyRunsOnWithItsWindowClosed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		other := app.withComputer()
		if !app.hasPorts() {
			app.Leave()
			port := other.StartServer()
			other.TellTheOthers()
			time.Sleep(leftAppEnds)
			app.Return()
			app.AwaitOnline()
			app.AwaitPort(port, true)
			return
		}
		before := app.StartServer()
		app.LabelPort(before, "the garden page")
		other.AwaitPort(before, true)

		app.Leave()
		time.Sleep(leftAppEnds)
		meanwhile := app.StartServer()
		other.AwaitPort(meanwhile, true)
		other.AwaitPort(before, true)
		app.Return()
		app.AwaitOnline()
	})
}

// The menu's first row of line that shows text in its name, its detail or what a click copies.
func menuRow(page Snapshot, line string, text string) Snapshot {
	rows := page.List("Rows")
	at := slices.IndexFunc(rows, func(row Snapshot) bool {
		return row.Text("LineId") == line && slices.ContainsFunc([]string{"Name", "Detail", "CopyText"}, func(name string) bool { return strings.Contains(row.Text(name), text) })
	})
	if at < 0 {
		return nil
	}
	return rows[at]
}

// A new network with this app in it, and a computer of the same person's.
func (self *App) withComputer() *App {
	self.t.Helper()
	self.SignUp()
	self.Pay(Compute)
	self.SetUp()
	other := self.Beside("linux")
	other.SignIn(self)
	self.LetIn(other, other.AwaitWaiting())
	other.AwaitOnline()
	return other
}
