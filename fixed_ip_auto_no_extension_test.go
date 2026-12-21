//go:build !ios_extension

// The tests of fixed_ip_auto_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of fixed_ip_auto_test.go
// builds there.
package sdk

import (
	"testing"
	"time"
)

// On the composed path: a device in Auto with Fixed IP holds exactly one exit
// of its destination, and moves to the backup when that exit goes offline,
// as Web's Fixed IP does.
func TestAutoFixedIpHoldsOneExitAndMovesToTheBackup(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		fixedExit := network.addProvider()
		backup := network.addProvider()
		other := network.addProvider()
		network.setDiscovered(fixedExit)

		device := newTestingFixedIpDevice(t, network)
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(backup)); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(WindowTypeAuto, true)
		device.connect(t)
		device.waitConnectedTo(t, "the fixed exit", time.Minute, fixedExit)
		// discovery has another provider: Auto's Fixed IP keeps its one exit
		network.setDiscovered(fixedExit, other)
		device.requireStillConnectedTo(t, "one exit", time.Minute, fixedExit)

		device.loseFixedExit(t, fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpFailoverBound(), backup)
	})
}
