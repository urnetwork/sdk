//go:build sidecar_alone

package alone

// journey_limits_test.go -- what a person reads where their plan's limit refuses something, and that the help it names helps
// (owner decisions 1496, 1509, 1511 and 1515). Rows limit-devices and limit-address of plan/w8/EVERY-APP.md.

import (
	"strconv"
	"strings"
	"testing"
)

// How many devices Community connects at once (alone_world_test.go).
const communityDeviceCount = 4

// Community connects four devices at once, each counted once with all that runs on it. A computer more is told so as it is set
// up. Of five that are set up, the one that comes last says how many of how many are connected and what helps, and connects by
// itself once another device is disconnected.
func TestJourneyIsToldTheLimitOfDevices(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		count := communityDeviceCount - 1
		if app.Name == "browser" {
			// a page holds no connection of its own, so it is none of the four and is never held off
			count = communityDeviceCount
		}
		computers := []*App{}
		for len(computers) < count {
			computer := app.Beside("ur")
			computer.SignIn(app)
			app.LetIn(computer, computer.AwaitWaiting())
			computer.AwaitOnline()
			computers = append(computers, computer)
		}
		app.AwaitOnline()
		app.requireNoDeviceLimit()

		last := app.Beside("ur")
		last.refusedAtDeviceLimit(app)

		if app.Name == "browser" {
			computers[0].Quit()
			last.SignIn(app)
			app.LetIn(last, last.AwaitWaiting())
			last.AwaitOnline()
			app.requireNoDeviceLimit()
			return
		}
		app.Quit()
		last.SignIn(app)
		computers[0].LetIn(last, last.AwaitWaiting())
		last.AwaitOnline()
		app.start()
		app.awaitDeviceLimit()
		computers[1].Quit()
		app.AwaitOnline()
		app.requireNoDeviceLimit()
	})
}

// Community has one public address, and in a network's first days no plan has more. One more is refused after the person's yes,
// with the limit, how much of it is used and what helps, and it goes up once the first is stopped.
func TestJourneyIsToldTheLimitOfPublicAddresses(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		port := computer.StartServer()

		address := app.PublishPort(computer, port, "garden", "public")
		app.requireAddressLimit(computer, port, "shed", addressLimit{help: "limit_help_new", says: "Your network is new."})
		app.StopName(computer, address)
		app.PublishPort(computer, port, "porch", "public")

		// the first days are over, so a bigger plan has more addresses
		if computer != app {
			computer.Quit()
		}
		app.AfterDays(firstDays + 1)
		if computer != app {
			computer.start()
			computer.AwaitOnline()
		}
		app.AwaitOnline()
		address = app.PublishPort(computer, port, "attic", "public")
		app.requireAddressLimit(computer, port, "cellar", addressLimit{help: "limit_help_stop", offer: "limit_help_stop_plan", says: "Stop one, or change to a bigger plan."})
		app.StopName(computer, address)
		app.PublishPort(computer, port, "loft", "public")
	})
}

// How long a network is new (DESIGN.md §21.7).
const firstDays = 7

type addressLimit struct {
	// the keys of the second sentence, and of the one in its place where the app sells a bigger plan, "" for none
	help  string
	offer string
	// what ur says of it
	says string
}

// The person asks for one more public name and says yes, and it ends at the limit.
func (self *App) requireAddressLimit(computer *App, port int, name string, limit addressLimit) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), []typed{self.unlocking(true)}, "bridge", "public-tls", name+":127.0.0.1:"+strconv.Itoa(port), "--audience=public", "--expires=1h")
		if err == nil || !strings.Contains(shown, "Public addresses in use: 1 of 1. "+limit.says) || strings.Contains(shown, "tls_endpoints") {
			self.t.Fatalf("ur doesn't say the limit of public addresses (%v): %s", err, shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	host := self.askForName(names, port, name, "public")
	self.Approve("publish", host)
	row := names.Await("the name to end", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return row != nil && (row.Text("state_id") == "ended" || row.Text("state_id") == "open")
	}).Row("names", "host", host)
	if row.Text("state_id") != "ended" || row.Text("ended_id") != "limit" {
		self.t.Fatalf("%s: one name more than the plan has is %s", self.Name, row)
	}
	self.requireLimit("the public addresses", row, "limit", Limit{fact: "limit_fact_addresses", help: limit.help, offer: limit.offer, used: 1, limit: 1})
	if (row.Number("limit.until_millis") != 0) != (limit.offer == "") {
		self.t.Errorf("%s says that the limit ends at %f", self.Name, row.Number("limit.until_millis"))
	}
}

// The sdk's text for a limit (SidecarLimitText), which each app shows in the person's language.
type Limit struct {
	fact  string
	help  string
	offer string
	used  float64
	limit float64
}

func (self *App) requireLimit(what string, page Snapshot, at string, want Limit) {
	self.t.Helper()
	got := Limit{fact: page.Text(at + ".fact_key"), help: page.Text(at + ".help_key"), offer: page.Text(at + ".offer_key"),
		used: page.Number(at + ".used"), limit: page.Number(at + ".limit")}
	if got != want {
		self.t.Errorf("%s says %+v of %s, not %+v", self.Name, got, what, want)
	}
}

// Refused as the person sets it up: how many of how many devices are connected, and what helps.
func (self *App) refusedAtDeviceLimit(made *App) {
	self.t.Helper()
	self.NetworkId, self.Address, self.password = made.NetworkId, made.Address, made.password
	shown, err := self.ur.enter(self.t.Context(), nil, "connect", "--token-file="+self.keyForUr(self.NetworkId))
	if err == nil || !strings.Contains(shown, "Devices connected: 4 of 4. Disconnect URnetwork on another device") || strings.Contains(shown, "concurrent_clients") {
		self.t.Fatalf("ur doesn't say the limit of devices (%v): %s", err, shown)
	}
}

// Waits until the device says that the network's limit of connected devices holds it off.
func (self *App) awaitDeviceLimit() {
	self.t.Helper()
	if self.ur != nil {
		self.Until("saying the limit of devices", func() bool {
			return strings.Contains(self.Ur("status"), "your network has as many devices connected as its plan allows")
		})
		return
	}
	shell := self.awaitShell("the limit of devices", func(shell Snapshot) bool { return shell.at("device_limit") != nil })
	self.requireLimit("the connected devices", shell, "device_limit", Limit{fact: "limit_fact_devices", help: "limit_help_disconnect",
		offer: "limit_help_disconnect_plan", used: communityDeviceCount, limit: communityDeviceCount})
}

func (self *App) requireNoDeviceLimit() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("status"); strings.Contains(shown, "as many devices connected as its plan allows") {
			self.t.Errorf("a connected computer says that it is held off: %s", shown)
		}
		return
	}
	self.awaitShell("the limit of devices to go", func(shell Snapshot) bool { return shell.at("device_limit") == nil })
}
