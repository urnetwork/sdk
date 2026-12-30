//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// What another member keeps is said before the yes and at the end, by whose it is, where it stays and until when, on
// every way of the storage; and another person among them is another yes.
func TestStorageMoveSaysWhatOnlyItsOwnerCanMove(t *testing.T) {
	stays := []*sidecarMigrationStay{{Name: "Kim"}, {Name: "Jo"}, {Name: "Jo"}, {Name: "old laptop", Device: true}, {Name: "Alex", NoDevice: true}}
	deleteTime := time.UnixMilli(1_900_000_000_000)
	reading := func(change func(migration *SidecarMigration)) *sidecarMoveReading {
		offer := newSidecarMigrationOffer()
		offer.Reason, offer.Direction, offer.Source = "", SidecarStorageMoveDirectionHome, SidecarStorageStoreHosted
		offer.places = []*sidecarMigrationPlace{{ClientId: NewId(), Name: "desk", This: true, Stays: stays}}
		offer.setStays(nil, &deleteTime)
		change(offer)
		if len(offer.places) == 1 {
			offer = offer.withPlace(offer.places[0].ClientId.String())
		}
		return newSidecarMoveReading(&sidecarMovesReading{}, offer)
	}
	said := func(move *SidecarStorageMove) []string {
		lines, _ := testMoveWords(move)
		return slices.DeleteFunc(lines, func(line string) bool {
			return !strings.Contains(line, "storage_stays_") && !strings.HasSuffix(line, "_admin")
		})
	}

	home := reading(func(migration *SidecarMigration) {})
	connect.AssertEqual(t, said(&home.move), []string{
		"caution storage_stays_people", "caution storage_stays_devices", "caution storage_stays_lost", "caution storage_stays_until",
	})
	connect.AssertEqual(t, home.move.StaysNames.getAll(), []string{"Kim", "Jo"})
	connect.AssertEqual(t, home.move.StaysDeviceNames.getAll(), []string{"old laptop"})
	connect.AssertEqual(t, home.move.StaysLostNames.getAll(), []string{"Alex"})
	connect.AssertEqual(t, home.move.StaysDeletesAtMillis, deleteTime.UnixMilli())
	other := reading(func(migration *SidecarMigration) { migration.places[0].Stays = stays[:1] })
	connect.AssertEqual(t, home.plan == other.plan, false)
	none := reading(func(migration *SidecarMigration) { migration.places[0].Stays = nil })
	connect.AssertEqual(t, len(said(&none.move)), 0)
	unnamed := reading(func(migration *SidecarMigration) {
		migration.places[0].Stays = []*sidecarMigrationStay{{Name: "Kim"}, {}}
	})
	connect.AssertEqual(t, said(&unnamed.move)[0], "caution storage_stays_people_unnamed")

	up := reading(func(migration *SidecarMigration) {
		migration.Reason, migration.Direction, migration.places = sidecarMigrationUpgrade, SidecarStorageMoveDirectionUp, nil
		migration.Source, migration.SourceName, migration.joinsAdmins = SidecarStorageStoreNetwork, "nas", true
		migration.setStays(stays[:1], nil)
	})
	connect.AssertEqual(t, said(&up.move), []string{"caution storage_home_offer_admin", "caution storage_stays_people_device", "storage_stays_keep_on"})
	for _, line := range up.move.Lines.getAll() {
		if line.WordId == "storage_stays_people_device" {
			connect.AssertEqual(t, line.Name, "nas")
			connect.AssertEqual(t, line.Names.getAll(), []string{"Kim"})
		}
	}
}

// What a member's own device brings by itself is no question and can't be stopped halfway.
func TestStorageMoveShowsTheMembersOwnPart(t *testing.T) {
	part := testMigration("running", func(migration *SidecarMigration) {
		migration.Reason, migration.Direction, migration.Phase = "store_moved", SidecarStorageMoveDirectionPart, SidecarStorageMovePhaseClear
		migration.Source, migration.DestinationId, migration.DestinationName = SidecarStorageStoreHosted, NewId(), "nas"
		migration.Repos.Add(testMoveRepo("mail", "", 10))
	})
	now := newSidecarMoveReading(&sidecarMovesReading{}, part)
	lines, buttons := testMoveWords(&now.move)
	connect.AssertEqual(t, lines[0], "title storage_part_moving")
	connect.AssertEqual(t, now.move.Lines.Get(0).Name, "nas")
	connect.AssertEqual(t, slices.Contains(buttons, SidecarStorageActionPause) || slices.Contains(buttons, SidecarStorageActionCancel), false)
	done := newSidecarMoveReading(&sidecarMovesReading{}, testMigrationLater(part, func(migration *SidecarMigration) {
		migration.State, migration.Destination, migration.DestinationId, migration.DestinationName = "done", SidecarStorageStoreHosted, nil, ""
	}))
	lines, buttons = testMoveWords(&done.move)
	connect.AssertEqual(t, lines, []string{"good storage_part_done_urnetwork"})
	connect.AssertEqual(t, buttons, []string{SidecarStorageActionLeave})
}
