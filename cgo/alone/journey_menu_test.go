//go:build sidecar_alone

package alone

import (
	"slices"
	"strconv"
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
		if !app.hasPorts() {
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
			return page.Bool("Loaded") && menuRow(page, "device", "") != nil && menuRow(page, "listener", strconv.Itoa(here)) != nil &&
				menuRow(page, "listener", strconv.Itoa(there)) != nil && menuRow(page, "programs_empty", "") != nil
		})
		for _, port := range []int{here, there} {
			row, clicked := menuRow(shown, "listener", strconv.Itoa(port)), Snapshot{}
			if row.Text("KindId") != "copy" {
				t.Fatalf("%s's menu copies nothing of a port: %s", app.Name, row)
			}
			if menu.Read("GetRow", &clicked, row.Text("Key")); !strings.HasSuffix(clicked.Text("CopyText"), ":"+strconv.Itoa(port)) {
				t.Fatalf("a click on port %d copies %s", port, clicked)
			}
		}
		if menuRow(shown, "listener", "the garden page") == nil || menuRow(shown, "listener", "the cellar page") == nil {
			t.Fatalf("%s's menu doesn't say what the ports are: %s", app.Name, shown)
		}

		app.HidePort(here, true)
		menu.Await("the menu without the hidden port", func(page Snapshot) bool {
			return menuRow(page, "listener", strconv.Itoa(there)) != nil && menuRow(page, "listener", strconv.Itoa(here)) == nil
		})
		menu.Act("MenuClosed")
	})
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
	self.Pay(Pro)
	self.SetUp()
	other := self.Beside("linux")
	other.SignIn(self)
	self.LetIn(other, other.AwaitWaiting())
	other.AwaitOnline()
	return other
}
