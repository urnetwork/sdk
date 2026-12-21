//go:build !ios_extension

// The tests of fixed_ip_backup_window_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of fixed_ip_backup_window_test.go
// builds there.
package sdk

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// The status the connect screen shows for the connection
// (gridConnectionStatus).
func (self *testingFixedIpDevice) connectionStatus() ConnectionStatus {
	windowStatus := self.device.GetWindowStatus()
	return gridConnectionStatus(
		windowStatus.MinSatisfied,
		windowStatus.Failed,
		len(self.connectedClientIds()),
		0,
	)
}

// Waits until the connection is connected to exactly clientIds, one window
// client each, on the bubble's clock, and fails past bound.
func (self *testingFixedIpDevice) waitConnectedTo(t *testing.T, what string, bound time.Duration, clientIds ...connect.Id) {
	t.Helper()
	self.waitConnected(t, what, bound, self.connectedClientIds, true, clientIds...)
}

// Waits until the connection reaches exactly the providers clientIds, however
// many window clients each has, whatever its status: a window larger than its
// destination's providers reaches some of them more than once, and with fewer
// providers than its fewest it stays Connecting.
func (self *testingFixedIpDevice) waitConnectedToProviders(t *testing.T, what string, bound time.Duration, clientIds ...connect.Id) {
	t.Helper()
	self.waitConnected(t, what, bound, func() []connect.Id {
		return slices.Compact(self.connectedClientIds())
	}, false, clientIds...)
}

func (self *testingFixedIpDevice) waitConnected(
	t *testing.T,
	what string,
	bound time.Duration,
	connected func() []connect.Id,
	requireConnected bool,
	clientIds ...connect.Id,
) {
	t.Helper()
	want := slices.Clone(clientIds)
	slices.SortFunc(want, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	deadline := time.After(bound)
	for {
		if slices.Equal(connected(), want) && (!requireConnected || self.connectionStatus() == Connected) {
			return
		}
		select {
		case <-self.listener.changed:
		case <-deadline:
			namedClientIds, placeIds := self.network.requests()
			t.Fatalf(
				"%s: not connected to %v within %s; connected to %v (%s), asked by name for %v and for places %v",
				what, want, bound, self.connectedClientIds(), self.connectionStatus(), namedClientIds, placeIds,
			)
		}
	}
}

// Fixed IP on Web, connected to its fixed exit, with an exit as the backup.
// The fixed exit goes offline: the device loses its route to it and the
// platform no longer answers it. The connection asks for the fixed exit by
// name, then for the backup, and moves to the backup within the designed
// bound, as one connected provider. Discovery's other provider is never used.
func TestFixedIpMovesToTheBackupExitWhileTheFixedExitIsOffline(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		fixedExit := network.addProvider()
		backup := network.addProvider()
		other := network.addProvider()
		network.setDiscovered(fixedExit)

		device := newTestingFixedIpDevice(t, network)
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(backup)); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(testingFixedIpWindowType, true)
		device.connect(t)
		device.waitConnectedTo(t, "the fixed exit", time.Minute, fixedExit)
		// discovery has another provider from here on
		network.setDiscovered(fixedExit, other)

		device.loseFixedExit(t, fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpFailoverBound(), backup)

		namedClientIds, _ := network.requests()
		if !slices.Equal(namedClientIds, []connect.Id{fixedExit, backup}) {
			t.Fatalf("asked by name for %v, want the fixed exit then the backup", namedClientIds)
		}
	})
}

// Advances the bubble's clock by d and requires the connection to still be
// connected to exactly clientIds: for what the design says does not happen.
func (self *testingFixedIpDevice) requireStillConnectedTo(t *testing.T, what string, d time.Duration, clientIds ...connect.Id) {
	t.Helper()
	time.Sleep(d)
	synctest.Wait()
	want := slices.Clone(clientIds)
	slices.SortFunc(want, func(a connect.Id, b connect.Id) int {
		return a.Cmp(b)
	})
	if got := self.connectedClientIds(); !slices.Equal(got, want) || self.connectionStatus() != Connected {
		t.Fatalf("%s: connected to %v (%s) after %s, want %v", what, got, self.connectionStatus(), d, want)
	}
}

func newTestingFixedIpConnected(t *testing.T, network *testingFixedIpNetwork) *testingFixedIpConnected {
	t.Helper()
	fixedExit := network.addProvider()
	backup := network.addProvider()
	other := network.addProvider()
	network.setDiscovered(fixedExit)
	device := newTestingFixedIpDevice(t, network)
	if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(backup)); err != nil {
		t.Fatal(err)
	}
	device.applyProfile(testingFixedIpWindowType, true)
	device.connect(t)
	device.waitConnectedTo(t, "the fixed exit", time.Minute, fixedExit)
	network.setDiscovered(fixedExit, other)
	return &testingFixedIpConnected{
		testingFixedIpDevice: device,
		fixedExit:            fixedExit,
		backup:               backup,
		other:                other,
	}
}

// Recovery, as designed: after the fixed exit went offline and the connection
// moved to the backup, the connection asks for the fixed exit by name every
// recheck interval, and once the platform answers it again it retires the
// backup and connects to the fixed exit, its egress ip, again.
func TestFixedIpReturnsToTheFixedExitOnceItIsBack(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpFailoverBound(), device.backup)

		network.setOnline(device.fixedExit)
		device.waitConnectedTo(t, "the fixed exit again", testingFixedIpReturnBound(), device.fixedExit)
	})
}

// The device result of 2026-12-08: the user removes the fixed exit by hand
// (the provider list's remove). A removal is the user's own choice, not an
// exit going offline, so the connection does not move to the backup: it
// replaces the exit with another provider of the user's destination, and
// never with the removed one.
func TestUserRemovalOfTheFixedExitIsNotOffline(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		device.device.RemoveConnectedProvider(newId(device.fixedExit))
		device.waitConnectedTo(t, "another provider of the destination", testingFixedIpReplaceBound(), device.other)
		namedClientIds, placeIds := network.requests()
		if 0 < len(namedClientIds) || 0 < len(placeIds) {
			t.Fatalf("the removal asked by name for %v and for places %v", namedClientIds, placeIds)
		}
		// the removed exit stays out, and the backup is not used later either
		device.requireStillConnectedTo(t, "after the removal", 2*testingFixedIpReturnBound(), device.other)
	})
}

// The device result of 2026-12-08, the other half: a fixed exit that dies
// (it stops acknowledging while the device's route to it stays up) is
// offline in practice. Its idle cping ends on the send-ack lifetime, a
// verdict against the provider, and the connection moves to the backup
// rather than to discovery. It does not wait for the dead exit: once the
// platform answers it again, the connection stays on the backup.
func TestDeadFixedExitMovesToTheBackup(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		network.killProvider(device.fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpDeadExitBound(), device.backup)
		namedClientIds, _ := network.requests()
		if !slices.Equal(namedClientIds, []connect.Id{device.backup}) {
			t.Fatalf("asked by name for %v, want the backup alone", namedClientIds)
		}
	})
}

// After a verdict the connection stays on the backup (owner, 2026-12-08: "after
// a verdict, stay on the backup"): the dead fixed exit coming back, answered by
// the platform and reachable again, is no automatic return.
func TestFixedIpStaysOnTheBackupAfterAVerdict(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		network.killProvider(device.fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpDeadExitBound(), device.backup)

		network.setOnline(device.fixedExit)
		device.requireStillConnectedTo(t, "after the dead exit came back", 2*testingFixedIpReturnBound(), device.backup)
		namedClientIds, _ := network.requests()
		if slices.Contains(namedClientIds, device.fixedExit) {
			t.Fatalf("the exit lost to a verdict was asked for: %v", namedClientIds)
		}
	})
}

// A place as the backup, with a provider the user removed earlier in the
// connection: the connection moves to one of the place's other providers and
// never to the removed one.
func TestFixedIpMovesToTheBackupPlaceWithoutTheRemovedProvider(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		fixedExit := network.addProvider()
		removed := network.addProvider()
		kept := network.addProvider()
		other := network.addProvider()
		placeId := connect.NewId()
		network.setPlace(placeId, removed, kept)
		network.setDiscovered(fixedExit)

		device := newTestingFixedIpDevice(t, network)
		backupPlace := &ConnectLocation{
			ConnectLocationId: &ConnectLocationId{LocationId: newId(placeId)},
			Name:              "backup-place",
			LocationType:      LocationTypeCity,
		}
		if err := device.localState.SetFixedIpBackup(backupPlace); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(testingFixedIpWindowType, true)
		device.connect(t)
		device.waitConnectedTo(t, "the fixed exit", time.Minute, fixedExit)
		network.setDiscovered(fixedExit, other)
		device.device.RemoveConnectedProvider(newId(removed))

		device.loseFixedExit(t, fixedExit)
		device.waitConnectedTo(t, "the place's kept provider", testingFixedIpFailoverBound(), kept)
		if _, placeIds := network.requests(); !slices.Equal(placeIds, []connect.Id{placeId}) {
			t.Fatalf("asked for places %v, want the backup place", placeIds)
		}
	})
}

// A new backup while connected takes effect without a reconnect: the
// connection keeps its fixed exit, and when that exit goes offline it moves
// to the new backup, never the old one.
func TestFixedIpBackupChangedWhileConnectedTakesEffect(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		newBackup := network.addProvider()
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(newBackup)); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(testingFixedIpWindowType, true)
		device.requireStillConnectedTo(t, "the new backup", time.Minute, device.fixedExit)

		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "the new backup", testingFixedIpFailoverBound(), newBackup)
		namedClientIds, _ := network.requests()
		if slices.Contains(namedClientIds, device.backup) {
			t.Fatalf("asked by name for the old backup: %v", namedClientIds)
		}
	})
}

// The backup cleared while connected: when the fixed exit goes offline the
// connection discovers another provider of the destination, as Fixed IP did
// before the backup existed.
func TestFixedIpBackupClearedWhileConnectedFallsBackToDiscovery(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		if err := device.localState.SetFixedIpBackup(nil); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(testingFixedIpWindowType, true)

		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "another provider of the destination", testingFixedIpFailoverBound(), device.other)
		namedClientIds, _ := network.requests()
		if slices.Contains(namedClientIds, device.backup) {
			t.Fatalf("asked by name for the cleared backup: %v", namedClientIds)
		}
	})
}

// Fixed IP turned off while connected ignores the backup: the window grows to
// Web's providers, and losing the former fixed exit never asks for the backup.
func TestFixedIpOffIgnoresTheBackup(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		device.applyProfile(testingFixedIpWindowType, false)
		device.waitConnectedToProviders(t, "web's providers", testingFixedIpReplaceBound(), device.fixedExit, device.other)

		device.loseProvider(device.fixedExit)
		device.waitConnectedToProviders(t, "web's other provider", testingFixedIpFailoverBound(), device.other)
		namedClientIds, placeIds := network.requests()
		if slices.Contains(namedClientIds, device.backup) || 0 < len(placeIds) {
			t.Fatalf("asked by name for %v and for places %v, with Fixed IP off", namedClientIds, placeIds)
		}
	})
}

// A new backup chosen while the connection is on the backup, after an outage
// of ours (owner, 2026-12-08: "a backup change while on the backup switches to
// the new backup now, and the fixed exit's return rule (outage or verdict)
// carries over unchanged"): the connection moves to the new backup at once,
// and the fixed exit is still waited for, so the connection returns to it once
// the platform answers it again.
func TestFixedIpBackupChangedWhileOnTheBackupSwitchesAndReturnsAfterAnOutage(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpFailoverBound(), device.backup)

		newBackup := network.addProvider()
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(newBackup)); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(testingFixedIpWindowType, true)
		device.waitConnectedTo(t, "the new backup", testingFixedIpReplaceBound(), newBackup)

		network.setOnline(device.fixedExit)
		device.waitConnectedTo(t, "the fixed exit again", testingFixedIpReturnBound(), device.fixedExit)
	})
}

// The same after a verdict: the connection moves to the new backup at once,
// and stays on it when the dead fixed exit comes back.
func TestFixedIpBackupChangedWhileOnTheBackupSwitchesAndStaysAfterAVerdict(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		device := newTestingFixedIpConnected(t, network)
		network.killProvider(device.fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpDeadExitBound(), device.backup)

		newBackup := network.addProvider()
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(newBackup)); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(testingFixedIpWindowType, true)
		device.waitConnectedTo(t, "the new backup", testingFixedIpReplaceBound(), newBackup)

		network.setOnline(device.fixedExit)
		device.requireStillConnectedTo(t, "after the dead exit came back", 2*testingFixedIpReturnBound(), newBackup)
	})
}

func newTestingFixedIpPlaceConnected(t *testing.T, network *testingFixedIpNetwork, placeClientIds ...connect.Id) *testingFixedIpPlaceConnected {
	t.Helper()
	fixedExit := network.addProvider()
	other := network.addProvider()
	placeId := connect.NewId()
	network.setPlace(placeId, placeClientIds...)
	network.setDiscovered(fixedExit)
	device := newTestingFixedIpDevice(t, network)
	backupPlace := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{LocationId: newId(placeId)},
		Name:              "backup-place",
		LocationType:      LocationTypeCity,
	}
	if err := device.localState.SetFixedIpBackup(backupPlace); err != nil {
		t.Fatal(err)
	}
	device.applyProfile(testingFixedIpWindowType, true)
	device.connect(t)
	device.waitConnectedTo(t, "the fixed exit", time.Minute, fixedExit)
	network.setDiscovered(fixedExit, other)
	return &testingFixedIpPlaceConnected{
		testingFixedIpDevice: device,
		fixedExit:            fixedExit,
		other:                other,
	}
}

// Owner, 2026-12-08: "Try others there first". The place's first provider is
// answered but fails its evaluation, so the connection tries the place's next
// provider and connects to it, not to discovery's.
func TestFixedIpTriesTheNextProviderOfTheBackupPlace(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		place := testingSortedClientIds(network.addProvider(), network.addProvider())
		network.setUnreachable(place[0])
		device := newTestingFixedIpPlaceConnected(t, network, place...)
		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "the place's second provider", testingFixedIpPlaceTriesBound(), place[1])
	})
}

// Three tries of the place fail, so the connection falls back to discovery,
// and the place's fourth provider is never tried.
func TestFixedIpBackupPlaceFallsBackToDiscoveryAfterItsTries(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		place := testingSortedClientIds(network.addProvider(), network.addProvider(), network.addProvider(), network.addProvider())
		for _, clientId := range place[:3] {
			network.setUnreachable(clientId)
		}
		device := newTestingFixedIpPlaceConnected(t, network, place...)
		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "discovery's provider", testingFixedIpPlaceTriesBound(), device.other)
		// one request of the place for each try
		if _, placeIds := network.requests(); len(placeIds) != 3 {
			t.Fatalf("asked for the place %d times, want three tries", len(placeIds))
		}
	})
}

// A provider of the place the user removed earlier in the connection is
// skipped and is no try: with the place's next two providers failing, the
// third try is the place's last provider, and the connection holds it.
func TestFixedIpBackupPlaceSkipsTheRemovedProviderWithoutCountingIt(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		place := testingSortedClientIds(network.addProvider(), network.addProvider(), network.addProvider(), network.addProvider())
		network.setUnreachable(place[1])
		network.setUnreachable(place[2])
		device := newTestingFixedIpPlaceConnected(t, network, place...)
		device.device.RemoveConnectedProvider(newId(place[0]))
		device.loseFixedExit(t, device.fixedExit)
		device.waitConnectedTo(t, "the place's last provider", testingFixedIpPlaceTriesBound(), place[3])
		if _, placeIds := network.requests(); len(placeIds) != 3 {
			t.Fatalf("asked for the place %d times, want three tries", len(placeIds))
		}
	})
}
