//go:build sidecar_alone

package alone

// network_devices_test.go -- the network's devices as an app lists them: Manage devices in the apps and on ur.io, and ur devices
// list. The site's controller names its fields as every page of the site does, the apps' as the sdk's own.

import (
	"slices"
	"strconv"
	"strings"
)

// One of the network's devices, as this app lists it.
type listedDevice struct {
	clientId string
	name     string
}

// Finds another device of the network by its name and by its whole id, finds none by a word that no device has, and has the whole
// list again.
func (self *App) FindDevice() {
	self.t.Helper()
	if self.ur != nil {
		self.findDeviceByUr()
		return
	}
	field := func(name string) string {
		if self.Name != "browser" {
			return name
		}
		return map[string]string{"Devices": "devices", "ClientId": "client_id", "Name": "name", "ThisDevice": "this_device", "TotalCount": "total_count",
			"MatchCount": "match_count", "Loading": "loading", "Search": "search", "EmptyId": "empty_id"}[name]
	}
	page := self.Open("ManageDevices")
	defer page.Close()
	// what the page shows once the search of text is through
	found := func(what string, text string, is func(page Snapshot, rows []Snapshot) bool) (rows []Snapshot) {
		self.t.Helper()
		page.Act("SetSearch", text)
		page.Await(what, func(page Snapshot) bool {
			rows = page.List(field("Devices"))
			return page.Text(field("Search")) == text && !page.Bool(field("Loading")) && is(page, rows)
		})
		return rows
	}
	whole := func(page Snapshot, rows []Snapshot) bool {
		return 2 <= len(rows) && int(page.Number(field("TotalCount"))) == len(rows)
	}
	rows := found("the network's devices", "", whole)
	at := slices.IndexFunc(rows, func(row Snapshot) bool { return row.Text(field("Name")) != "" && !row.Bool(field("ThisDevice")) })
	if at < 0 {
		self.t.Fatalf("%s names none of the other devices", self.Name)
	}
	other := listedDevice{clientId: rows[at].Text(field("ClientId")), name: rows[at].Text(field("Name"))}
	isOther := func(row Snapshot) bool { return row.Text(field("ClientId")) == other.clientId }
	found("the device by its name", strings.ToUpper(other.name), func(page Snapshot, rows []Snapshot) bool {
		return slices.ContainsFunc(rows, isOther) && int(page.Number(field("MatchCount"))) == len(rows)
	})
	found("the device by its id", other.clientId, func(page Snapshot, rows []Snapshot) bool { return len(rows) == 1 && isOther(rows[0]) })
	found("that no device has the word", "no-device-has-this", func(page Snapshot, rows []Snapshot) bool {
		return len(rows) == 0 && page.Text(field("EmptyId")) == "no_match"
	})
	found("the whole list again", "", whole)
}

// The same at a terminal, where each list is a sign-in of its own, of which our server takes a few a minute.
func (self *App) findDeviceByUr() {
	self.t.Helper()
	list := func(args ...string) (devices []listedDevice, shown string) {
		self.t.Helper()
		shown = self.UrAsPerson(nil, append([]string{"devices", "list", "--network=" + self.NetworkId}, args...)...)
		for _, line := range strings.Split(shown, "\n") {
			// <client_id>  <name>  <system and model>  connected, or when it was last seen
			if parts := strings.Split(strings.TrimRight(line, "\r"), "  "); 3 <= len(parts) && len(parts[0]) == 36 && strings.Count(parts[0], "-") == 4 {
				devices = append(devices, listedDevice{clientId: parts[0], name: parts[1]})
			}
		}
		return devices, shown
	}
	all, shown := list()
	if len(all) < 2 || !strings.Contains(shown, strconv.Itoa(len(all))+" devices, ") {
		self.t.Fatalf("ur lists fewer devices than the network has: %s", shown)
	}
	at := slices.IndexFunc(all, func(device listedDevice) bool { return device.name != "-" })
	if at < 0 {
		self.t.Fatalf("ur names none of the devices: %s", shown)
	}
	if named, shown := list("--search=" + strings.ToUpper(all[at].name)); !slices.Contains(named, all[at]) {
		self.t.Fatalf("ur doesn't find a device by its name: %s", shown)
	}
	if none, shown := list("--search=no-device-has-this"); len(none) != 0 || !strings.Contains(shown, "no such devices") {
		self.t.Fatalf("ur finds a device by a word that none has: %s", shown)
	}
}
