//go:build !ios_extension && !js

package sdk

import (
	"slices"
	"testing"
)

// Every value that says that a computer can't ask comes with a way on, and no other does.
func TestSidecarUnlockWaysWhereThisComputerCantAsk(t *testing.T) {
	listed := func(ways *StringList) []string {
		values := []string{}
		for i := range ways.Len() {
			values = append(values, ways.Get(i))
		}
		return values
	}
	for reason, errorId := range sidecarUnlockIds {
		cantAsk := SidecarUnlockKindOf(errorId) == SidecarUnlockKindCannotAsk
		ways := listed(SidecarUnlockWays(errorId, false))
		if cantAsk != (0 < len(ways)) || cantAsk && ways[len(ways)-1] != SidecarUnlockWayBrowser {
			t.Errorf("%s: %v", reason, ways)
		}
		if paired := listed(SidecarUnlockWays(errorId, true)); cantAsk && (paired[0] != SidecarUnlockWayDevice || !slices.Equal(paired[1:], ways)) {
			t.Errorf("%s with another device: %v", reason, paired)
		}
	}
	if ways := listed(SidecarUnlockWays(SidecarUnlockNotSetUp, false)); !slices.Equal(ways, []string{SidecarUnlockWayPassword, SidecarUnlockWayKey, SidecarUnlockWayBrowser}) {
		t.Errorf("an account with no password: %v", ways)
	}
	if ways := listed(SidecarUnlockWays("", true)); len(ways) != 0 {
		t.Errorf("no unlock: %v", ways)
	}
}
