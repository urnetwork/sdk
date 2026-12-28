//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

func testMoveButton(move *SidecarStorageMove, actionId string) *SidecarStorageButton {
	for _, button := range move.Buttons.getAll() {
		if button.ActionId == actionId {
			return button
		}
	}
	return nil
}

// To another device: nothing can be started before one is chosen, a device that is away can
// be looked at and not taken, and a press that was drawn for another choice does nothing.
// What was started is shown from then on, is taken back while it can be, and isn't once
// the change-over has begun.
func TestStorageDeviceMoveGoesWhereThePersonChose(t *testing.T) {
	deskId, nasId := NewId(), NewId()
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		offer := newSidecarMigrationOffer()
		offer.Reason, offer.Source, offer.Destination = "", SidecarStorageStoreNetwork, SidecarStorageStoreNetwork
		offer.places = []*sidecarMigrationPlace{{ClientId: deskId, Name: "desk"}, {ClientId: nasId, Name: "nas", Blocked: "away"}}
		page.source.set(func() { page.source.offer = offer })
		page.LookForDevice()
		page.LookForHome()
		shown := page.settled().Move
		connect.AssertEqual(t, page.source.lookDirectionId, SidecarStorageMoveDirectionDevice)
		connect.AssertEqual(t, page.source.lookCount, 1)
		connect.AssertEqual(t, shown.StepId, SidecarStorageMoveStepOffer)
		connect.AssertEqual(t, shown.Places.Len(), 2)
		connect.AssertEqual(t, testMoveButton(shown, SidecarStorageActionStart).Enabled, false)

		page.ChoosePlace(nasId.String())
		away := page.settled().Move
		connect.AssertEqual(t, away.To.Key, nasId.String())
		connect.AssertEqual(t, away.CanStart, false)
		page.Press(away.PlanVersion, away.Key, SidecarStorageActionStart)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.ChoosePlace(deskId.String())
		chosen := page.settled().Move
		connect.AssertEqual(t, testMoveButton(chosen, SidecarStorageActionStart).Enabled, true)
		page.Press(away.PlanVersion, chosen.Key, SidecarStorageActionStart)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		running := testMigration("running", func(migration *SidecarMigration) {
			migration.Reason, migration.Direction, migration.Phase = "store_moved", SidecarStorageMoveDirectionDevice, SidecarStorageMovePhaseFetch
			migration.Source, migration.DestinationId, migration.DestinationName, migration.CanCancel = SidecarStorageStoreNetwork, deskId, "desk", true
			migration.Repos.Add(testMoveRepo("notes", "", 10))
		})
		page.source.set(func() {
			page.source.then = func() { page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{running}} }
		})
		page.Press(chosen.PlanVersion, chosen.Key, SidecarStorageActionStart)
		moving := page.settled().Move
		connect.AssertEqual(t, page.source.acts, []string{"start " + deskId.String()})
		connect.AssertEqual(t, moving.StepId, SidecarStorageMoveStepMoving)
		connect.AssertEqual(t, moving.CanCancel, true)

		page.source.set(func() { page.source.then = nil })
		page.Press(moving.PlanVersion, moving.Key, SidecarStorageActionCancel)
		page.settled()
		connect.AssertEqual(t, page.source.acts[1:], []string{"cancel"})

		page.source.show(testMigrationLater(running, func(migration *SidecarMigration) {
			migration.Phase, migration.CanCancel = SidecarStorageMovePhaseCheck, false
		}))
		checked := page.settled().Move
		connect.AssertEqual(t, checked.CanCancel || checked.CanPause, false)
		page.Press(checked.PlanVersion, checked.Key, SidecarStorageActionCancel)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 2)
	})
}

// Home: this device is the one place, chosen already, and while the plan runs the page says
// that instead of a button to start.
func TestStorageHomeMoveNeedsNoChoice(t *testing.T) {
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		offer := newSidecarMigrationOffer()
		offer.Reason, offer.Source, offer.Destination = "", SidecarStorageStoreHosted, SidecarStorageStoreNetwork
		offer.places = []*sidecarMigrationPlace{{ClientId: NewId(), Name: "phone", This: true, Phone: true}}
		offer.Blocked = SidecarStorageMoveBlockedPlan
		page.source.set(func() { page.source.offer = offer })
		page.LookForHome()
		shown := page.settled().Move
		connect.AssertEqual(t, page.source.lookDirectionId, SidecarStorageMoveDirectionHome)
		connect.AssertEqual(t, shown.CanStart, false)
		connect.AssertEqual(t, testMoveButton(shown, SidecarStorageActionStart) == nil, true)
		connect.AssertEqual(t, slices.ContainsFunc(shown.Lines.getAll(), func(line *SidecarStorageLine) bool {
			return line.WordId == "storage_home_blocked_plan"
		}), true)
	})
}
