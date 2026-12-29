//go:build !ios_extension

package sdk

import (
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// The page of move as an app draws it: tone, key and the button's act, in their order.
func testMoveWords(move *SidecarStorageMove) (lines []string, buttons []string) {
	for _, list := range []**StringList{&move.TrashNames, &move.ReconnectNames, &move.DepositingNames, &move.ReaderNames} {
		if *list == nil {
			*list = NewStringList()
		}
	}
	if move.Devices == nil {
		move.Devices = NewSidecarStorageMoveDeviceRowList()
	}
	if move.Left == nil {
		move.Left = NewSidecarStorageMoveLeftRowList()
	}
	move.setWords(false)
	for _, line := range move.Lines.getAll() {
		lines = append(lines, strings.TrimPrefix(line.ToneId+" "+line.WordId, " "))
	}
	for _, button := range move.Buttons.getAll() {
		buttons = append(buttons, button.ActionId)
	}
	return
}

// A move of sam-phone's island to nas, with what change makes of it.
func testMigration(state string, change func(migration *SidecarMigration)) *SidecarMigration {
	migration := &SidecarMigration{
		MigrationId: NewId(), Reason: "designated", State: state, Driver: true,
		Source: SidecarStorageStoreIsland, SourceName: "sam-phone",
		Destination: SidecarStorageStoreNetwork, DestinationId: NewId(), DestinationName: "nas",
		Choices: NewSidecarDeviceList(), Repos: NewSidecarMigrationRepoList(), Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList(),
		RoomByteCount: -1,
	}
	if change != nil {
		change(migration)
	}
	return migration
}

// The same move later, with what change makes of it.
func testMigrationLater(migration *SidecarMigration, change func(migration *SidecarMigration)) *SidecarMigration {
	later := *migration
	later.Repos = NewSidecarMigrationRepoList()
	for _, repo := range migration.Repos.getAll() {
		next := *repo
		later.Repos.Add(&next)
	}
	later.Clashes = NewSidecarMigrationClashList()
	for _, clash := range migration.Clashes.getAll() {
		next := *clash
		later.Clashes.Add(&next)
	}
	change(&later)
	return &later
}

func testMoveRepo(name string, step string, byteCount int64) *SidecarMigrationRepo {
	return &SidecarMigrationRepo{RepoId: NewId(), Name: name, Kind: "REPO_KIND_GENERAL", Step: step, Admin: true, ByteCount: byteCount, ObjectCount: 1, Finished: step == "freed" || step == "skipped"}
}

// What one device alone means and when our copy goes stand before the yes, on every way to
// a device; and a way that can't be taken offers no yes.
func TestStorageMoveWordsBeforeTheYes(t *testing.T) {
	here := &SidecarStorageMovePlace{ThisDevice: true, Phone: true}
	there := &SidecarStorageMovePlace{Key: "a", Name: "Desk"}
	for _, c := range []struct {
		name    string
		move    *SidecarStorageMove
		lines   []string
		buttons []string
	}{
		{
			name: "home, on a phone",
			move: &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionHome, To: here, ByteCount: 5, RemainingMillis: 9, KeepOpen: true, CanStart: true},
			lines: []string{"title storage_home_row", "storage_home_offer_size", "storage_home_offer_time", "storage_move_offer_keep_open",
				"caution storage_home_offer_one_copy", "storage_home_second_copy", "storage_home_offer_reach_phone", "storage_home_offer_proof"},
			buttons: []string{"start", "leave"},
		},
		{
			name: "to another device",
			move: &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionDevice, To: there, ByteCount: 5, CanStart: true},
			lines: []string{"title storage_device_row", "storage_device_offer_size", "storage_move_open_there",
				"caution storage_device_offer_one_copy", "storage_home_second_copy", "storage_device_offer_reach", "storage_home_offer_proof"},
			buttons: []string{"start", "leave"},
		},
		{
			name:    "no device chosen",
			move:    &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionDevice, CanStart: true},
			lines:   []string{"title storage_device_row", "storage_device_choose"},
			buttons: []string{"start", "leave"},
		},
		{
			name:    "the plan runs",
			move:    &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionHome, To: here, BlockedId: SidecarStorageMoveBlockedPlan},
			lines:   []string{"title storage_home_row", "storage_home_blocked_plan"},
			buttons: []string{"refresh"},
		},
		{
			name: "to a cloud computer",
			move: &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionEnclave, To: &SidecarStorageMovePlace{Key: "b", Name: "Cloud", Enclave: true}, CanStart: true},
			lines: []string{"title storage_device_row", "storage_device_offer_enclave_keep_on", "storage_device_offer_enclave_restart",
				"caution storage_device_offer_enclave", "caution storage_device_offer_enclave_locks",
				"caution storage_device_offer_enclave_two_devices", "storage_home_offer_proof"},
			buttons: []string{"start", "open_devices", "open_export", "leave"},
		},
		{
			name: "to a cloud computer that the storage has to leave again",
			move: &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionEnclave, To: &SidecarStorageMovePlace{Key: "b", Name: "Cloud", Enclave: true, EndsAtMillis: 7}, CanStart: true},
			lines: []string{"title storage_device_row", "storage_device_offer_enclave_keep_on", "storage_device_offer_enclave_restart",
				"caution storage_device_offer_enclave", "caution storage_device_offer_enclave_locks",
				"caution storage_device_offer_enclave_two_devices", "caution storage_device_offer_enclave_ends", "storage_home_offer_proof"},
			buttons: []string{"start", "open_devices", "open_export", "leave"},
		},
		{
			// out of a cloud computer: it comes here first, and one yes is enough
			name:    "to our servers by way of this device",
			move:    &SidecarStorageMove{DirectionId: SidecarStorageMoveDirectionDevice, To: &SidecarStorageMovePlace{Key: "s", StoreId: SidecarStorageStoreHosted}, ByteCount: 5, KeepOpen: true, CanStart: true},
			lines:   []string{"title storage_move_title", "storage_home_offer_size", "storage_device_offer_servers", "storage_move_offer_keep_open", "storage_home_offer_proof"},
			buttons: []string{"start", "leave"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.move.StepId = SidecarStorageMoveStepOffer
			lines, buttons := testMoveWords(c.move)
			connect.AssertEqual(t, c.lines, lines)
			connect.AssertEqual(t, c.buttons, buttons)
			// a day by which the storage has to leave again is a question of its own, with the day in it
			asked, endsMillis := []string{}, int64(0)
			if c.move.To != nil {
				endsMillis = c.move.To.EndsAtMillis
			}
			for _, line := range c.move.Buttons.Get(0).ConfirmLines.getAll() {
				asked = append(asked, line.WordId)
				connect.AssertEqual(t, endsMillis, line.AtMillis)
			}
			want := []string{}
			if 0 < endsMillis {
				want = []string{"storage_device_offer_enclave_ends_title", "storage_device_offer_enclave_ends"}
			}
			connect.AssertEqual(t, want, asked)
		})
	}
	for _, c := range []struct {
		want string
		move *SidecarStorageMove
	}{
		{"caution storage_home_offer_admin", &SidecarStorageMove{StepId: SidecarStorageMoveStepOffer, DirectionId: SidecarStorageMoveDirectionHome,
			To: &SidecarStorageMovePlace{ThisDevice: true, JoinsAdmins: true}, CanStart: true}},
		{"caution storage_device_offer_admin", &SidecarStorageMove{StepId: SidecarStorageMoveStepOffer, DirectionId: SidecarStorageMoveDirectionDevice,
			To: &SidecarStorageMovePlace{Key: "a", Name: "Desk", JoinsAdmins: true}, CanStart: true}},
		{"caution storage_home_offer_admin", &SidecarStorageMove{StepId: SidecarStorageMoveStepReview, JoinsAdmins: true, CanStart: true}},
	} {
		if lines, _ := testMoveWords(c.move); !slices.Contains(lines, c.want) {
			t.Errorf("a move that makes a device an admin for good doesn't say so before the yes: %v, not %s", lines, c.want)
		}
	}
	names := NewStringList()
	names.Add("photos")
	up := &SidecarStorageMove{
		StepId: SidecarStorageMoveStepOffer, ReasonId: sidecarMigrationUpgrade, DirectionId: SidecarStorageMoveDirectionUp, WholeArrivalNames: names, CanStart: true,
	}
	if lines, _ := testMoveWords(up); !slices.Contains(lines, "card storage_move_whole_arrival") {
		t.Errorf("a move up that a folder waits for doesn't say so before the yes: %v", lines)
	}
	move := &SidecarStorageMove{StepId: SidecarStorageMoveStepOffer, DirectionId: SidecarStorageMoveDirectionDevice, CanStart: true}
	testMoveWords(move)
	if start := move.Buttons.Get(0); start.Enabled {
		t.Error("a move with no device chosen can be started")
	}
}

// A folder that is checked at its destination is named while its source is freed, with where
// that is: this device, or another one by its name.
func TestStorageMoveWordsNameTheFolderBeingFreed(t *testing.T) {
	there := &SidecarStorageMovePlace{Key: "a", Name: "sam-phone", StoreId: SidecarStorageStoreIsland}
	for _, c := range []struct {
		name   string
		from   *SidecarStorageMovePlace
		state  string
		wordId string
	}{
		{"copied from this device", &SidecarStorageMovePlace{ThisDevice: true, Name: "sam-laptop"}, SidecarStorageMoveRepoMoving, "storage_move_now"},
		{"freed on this device", &SidecarStorageMovePlace{ThisDevice: true, Name: "sam-laptop"}, SidecarStorageMoveRepoFreeing, "storage_move_freeing_here"},
		{"freed here, without a name", &SidecarStorageMovePlace{StoreId: SidecarStorageStoreIsland}, SidecarStorageMoveRepoFreeing, "storage_move_freeing_here"},
		{"freed on another device", there, SidecarStorageMoveRepoFreeing, "storage_move_freeing"},
		{"freed with us", &SidecarStorageMovePlace{StoreId: SidecarStorageStoreHosted}, SidecarStorageMoveRepoFreeing, "storage_move_freeing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			move := &SidecarStorageMove{
				StepId: SidecarStorageMoveStepMoving, DirectionId: SidecarStorageMoveDirectionUp, ReasonId: sidecarMigrationUpgrade,
				From: c.from, To: &SidecarStorageMovePlace{StoreId: SidecarStorageStoreHosted}, NowRepoName: "notes", NowRepoState: c.state,
			}
			lines, _ := testMoveWords(move)
			connect.AssertEqual(t, "title "+c.wordId, lines[0])
			connect.AssertEqual(t, "notes", move.Lines.Get(0).Name)
		})
	}
	lines, _ := testMoveWords(&SidecarStorageMove{
		StepId: SidecarStorageMoveStepMoving, DirectionId: SidecarStorageMoveDirectionUp, NowRepoName: "notes", NowRepoState: SidecarStorageMoveRepoFreeing,
	})
	connect.AssertEqual(t, "title storage_move_clearing", lines[0])
}

// Under way: what is done or waited for, that everything stays where it is until the check,
// and only what the person can do now.
func TestStorageMoveWordsUnderWay(t *testing.T) {
	to := &SidecarStorageMovePlace{ThisDevice: true}
	own := func(edit func(move *SidecarStorageMove)) *SidecarStorageMove {
		move := &SidecarStorageMove{
			StepId: SidecarStorageMoveStepMoving, DirectionId: SidecarStorageMoveDirectionHome, To: to, ByteCount: 10, MovedByteCount: 4,
		}
		edit(move)
		return move
	}
	kept, progress := "quiet storage_move_kept_until", "progress storage_move_device_progress"
	for _, c := range []struct {
		name    string
		move    *SidecarStorageMove
		lines   []string
		buttons []string
	}{
		{"copying", own(func(move *SidecarStorageMove) {
			move.PhaseId, move.CanPause, move.CanCancel = SidecarStorageMovePhaseFetch, true, true
		}), []string{"title storage_move_copying", progress, kept}, []string{"pause", "cancel"}},
		{"changing over", own(func(move *SidecarStorageMove) { move.PhaseId = SidecarStorageMovePhaseArrive }),
			[]string{"title storage_move_changing_over", progress, kept}, nil},
		{"the old copy goes", own(func(move *SidecarStorageMove) { move.PhaseId = SidecarStorageMovePhaseClear }),
			[]string{"title storage_move_clearing"}, nil},
		{"its new place is silent", own(func(move *SidecarStorageMove) {
			move.To, move.DirectionId = &SidecarStorageMovePlace{Name: "nas"}, SidecarStorageMoveDirectionDevice
			move.PhaseId, move.WaitsForId, move.NotHere = SidecarStorageMovePhaseArrive, SidecarStorageMoveWaitsForDevice, true
		}), []string{"waiting storage_device_wait", progress, kept, "quiet storage_move_place_lost"}, []string{"open_copies"}},
		{"its new place is silent before anything went over", own(func(move *SidecarStorageMove) {
			move.To, move.DirectionId = &SidecarStorageMovePlace{Name: "nas"}, SidecarStorageMoveDirectionDevice
			move.PhaseId, move.WaitsForId, move.NotHere = SidecarStorageMovePhaseFetch, SidecarStorageMoveWaitsForDevice, true
		}), []string{"waiting storage_device_wait", progress, kept}, nil},
		{"the device it comes from is silent", own(func(move *SidecarStorageMove) {
			move.From, move.PhaseId, move.WaitsForId = &SidecarStorageMovePlace{Name: "nas"}, SidecarStorageMovePhaseFetch, SidecarStorageMoveWaitsForDevice
		}), []string{"waiting storage_device_wait", progress, kept}, nil},
		{"a full disk", own(func(move *SidecarStorageMove) { move.WaitsForId = SidecarStorageMoveWaitsForRoom }),
			[]string{"waiting storage_move_wait_room", progress, kept}, nil},
		{"stopped", own(func(move *SidecarStorageMove) {
			move.StepId, move.CanResume, move.SupportId = SidecarStorageMoveStepFailed, true, "failed"
		}), []string{"title storage_move_stopped", progress, kept}, []string{"resume", "open_support"}},
		{"up, waiting for credit", &SidecarStorageMove{
			StepId: SidecarStorageMoveStepMoving, DirectionId: SidecarStorageMoveDirectionUp, ReasonId: sidecarMigrationUpgrade,
			WaitsForId: SidecarStorageMoveWaitsForCredit, NeedNanoUsd: 1,
		}, []string{"waiting storage_move_wait_credit"}, []string{"open_credit"}},
		{"up again, waiting for a plan", &SidecarStorageMove{
			StepId: SidecarStorageMoveStepMoving, DirectionId: SidecarStorageMoveDirectionUp, ReasonId: sidecarMigrationUpgrade,
			WaitsForId: SidecarStorageMoveWaitsForPayment, CanCancel: true,
		}, []string{"waiting storage_move_wait_payment"}, []string{"open_payment", "open_takeout", "cancel"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, buttons := testMoveWords(c.move)
			connect.AssertEqual(t, c.lines, lines)
			connect.AssertEqual(t, c.buttons, buttons)
			for _, line := range c.move.Lines.getAll() {
				if line.WordId == "storage_move_wait_credit" {
					connect.AssertEqual(t, int64(10_000_000), line.NanoUsd)
				}
				if line.WordId == "storage_device_wait" {
					connect.AssertEqual(t, "nas", line.Name)
				}
			}
		})
	}
}

// Going on without a lost device is asked with everything that is gone, in red, and staying
// is what the question proposes.
func TestStorageMoveWordsWithoutTheDevice(t *testing.T) {
	move := &SidecarStorageMove{
		StepId: SidecarStorageMoveStepLost, DirectionId: SidecarStorageMoveDirectionUp, ReasonId: sidecarMigrationUpgrade,
		NotHere: true, DoneByName: "Desk", HeardAtMillis: 7, LostChanges: true, WaitsForId: SidecarStorageMoveWaitsForDevice,
	}
	testMoveWords(move)
	i := slices.IndexFunc(move.Buttons.getAll(), func(button *SidecarStorageButton) bool {
		return button.ActionId == SidecarStorageActionGoOnWithout
	})
	if i < 0 {
		t.Fatal("no way on")
	}
	button := move.Buttons.Get(i)
	words := []string{}
	for _, line := range button.ConfirmLines.getAll() {
		words = append(words, line.WordId)
	}
	connect.AssertEqual(t, []string{"storage_move_lost_title", "storage_move_lost_body", "storage_move_lost_gone", "storage_move_lost_changes"}, words)
	connect.AssertEqual(t, true, button.Danger)
	connect.AssertEqual(t, "storage_move_lost_wait", button.StayWordId)

	// the removal signs the device's app out too, where the core says so
	for hintId, wordId := range map[string]string{SidecarSignOutHintEnds: "other_device_signs_out", SidecarSignOutHintUnless: "other_device_signs_out_unless"} {
		signsOut := &SidecarStorageMove{
			StepId: SidecarStorageMoveStepLost, DirectionId: SidecarStorageMoveDirectionUp, ReasonId: sidecarMigrationUpgrade,
			NotHere: true, DoneByName: "Desk", HeardAtMillis: 7, SignOutHintId: hintId, WaitsForId: SidecarStorageMoveWaitsForDevice,
		}
		testMoveWords(signsOut)
		words := []string{}
		for _, button := range signsOut.Buttons.getAll() {
			for _, line := range button.ConfirmLines.getAll() {
				words = append(words, line.WordId)
			}
		}
		connect.AssertEqual(t, []string{"storage_move_lost_title", "storage_move_lost_body", wordId, "storage_move_lost_gone"}, words)
	}
}
