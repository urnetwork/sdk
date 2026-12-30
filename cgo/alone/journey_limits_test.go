//go:build sidecar_alone

package alone

// journey_limits_test.go -- what a person reads where their plan's limit refuses something, and that the help it names helps
// (owner decisions 1496, 1509, 1511 and 1515). Rows limit-devices and limit-address of plan/w8/EVERY-APP.md.

import (
	"fmt"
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
		computers := app.connectAllDevices()
		app.requireNoDeviceLimit()

		last := app.Beside("ur")
		last.refusedAtDeviceLimit(app, communityDeviceCount)

		if !app.countsAsDevice() {
			computers[0].Quit()
			last.connectOnceThereIsRoom(app)
			app.requireNoDeviceLimit()
			return
		}
		app.Quit()
		last.connectOnceThereIsRoom(app)
		app.start()
		app.awaitDeviceLimit()
		computers[1].Quit()
		app.AwaitOnline()
		app.requireNoDeviceLimit()
	})
}

// One computer holds the network's storage for the other devices. Another takes its place while it restarts, and it connects
// all the same, as the fifth of four, or nobody would reach the storage. No other device does.
func TestJourneyReachesTheStorageAtTheLimitOfDevices(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		holder := app.connectAllDevices()[0]
		holder.UrAnswering(holder.signs(), "indexer", "add", "--store")
		holder.Until("holding the network's storage", func() bool { return strings.Contains(holder.Ur("indexer", "ls"), "  store") })

		holder.Quit()
		app.Beside("ur").connectOnceThereIsRoom(app)
		holder.start()
		holder.AwaitOnline()
		holder.requireNoDeviceLimit()
		app.AwaitOnline()
		app.Beside("ur").refusedAtDeviceLimit(app, communityDeviceCount+1)
	})
}

// Whether the app is one of the connected devices that Community counts, by the connection of its own device client (owner decision
// 1515). A page has none. An iPhone's, a Mac's, Windows' and Linux's stands only while the VPN is on, which it isn't in a journey, and
// the Sidecar that runs in the app meanwhile is its device's child, which counts nothing by itself (DESIGN 20.8).
func (self *App) countsAsDevice() bool {
	return self.Name == "android" || self.Name == "ur"
}

// Connects computers of the person's until the network has as many devices connected as Community allows. On Community each
// device begins with a storage and a log of its own, so none of them waits to be let in by another.
func (self *App) connectAllDevices() (computers []*App) {
	self.t.Helper()
	count := communityDeviceCount - 1
	if !self.countsAsDevice() {
		count = communityDeviceCount
	}
	for len(computers) < count {
		computer := self.Beside("ur")
		computer.SignIn(self)
		computer.AwaitOnline()
		computers = append(computers, computer)
	}
	self.AwaitOnline()
	return computers
}

// Community has one public address, and in a network's first days no plan has more. One more is refused after the person's yes,
// with the limit, how much of it is used and what helps, and it goes up once the first is stopped.
func TestJourneyIsToldTheLimitOfPublicAddresses(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUpWithCode()
		computer := app.computerAtHome()
		app.manages(computer)
		app.AddApprovalKey()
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
func (self *App) refusedAtDeviceLimit(made *App, connected int) {
	self.t.Helper()
	self.NetworkId, self.Address, self.password = made.NetworkId, made.Address, made.password
	shown, err := self.ur.enter(self.t.Context(), nil, "connect", "--token-file="+self.keyForUr(self.NetworkId))
	says := fmt.Sprintf("Devices connected: %d of %d. Disconnect URnetwork on another device", connected, communityDeviceCount)
	if err == nil || !strings.Contains(shown, says) || strings.Contains(shown, "concurrent_clients") {
		self.t.Fatalf("ur doesn't say the limit of devices (%v): %s", err, shown)
	}
}

// Connects this computer to the account that the person of made made, once the server knows that another device is gone.
func (self *App) connectOnceThereIsRoom(made *App) {
	self.t.Helper()
	self.NetworkId, self.Address, self.password = made.NetworkId, made.Address, made.password
	self.Until("connecting in the other device's place", func() bool {
		// ur takes the key's file away as it reads it, so each try has a key of its own
		_, err := self.ur.enter(self.t.Context(), nil, "connect", "--token-file="+self.keyForUr(self.NetworkId))
		return err == nil
	})
	self.AwaitOnline()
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
