//go:build !ios_extension && !js

// Deterministic storage bar tests: the projection after an authorized read, the reader over Storage()'s status and
// migrations, the controller's answer and listeners over a backend in memory, and both backends' reads (AN-24; ST1).
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The source, destination and repos are synthetic display names.
func storageBarWaitingRead() sidecarStorageBarRead {
	return sidecarStorageBarRead{
		source:          "island",
		heldHere:        true,
		pending:         true,
		repoCount:       2,
		byteCount:       600,
		holderName:      "Test tablet",
		destinationName: "Test store",
	}
}

// Compare every field, including absence of stale names and counters.
func requireStorageBar(t *testing.T, read sidecarStorageBarRead, nowMillis int64, expected sidecarStorageBarAnswer) {
	t.Helper()
	got, ok := read.project(nowMillis)
	if !ok {
		t.Fatal("valid source refused")
	}
	gotJson, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJson, err := json.Marshal(expected)
	if err != nil || string(gotJson) != string(wantJson) {
		t.Fatalf("got %s, want %s", gotJson, wantJson)
	}
}

// The queue is absent from the input. Changing unrelated status fields cannot
// make a migration, even with an old transfer still in the history.
func TestSidecarStorageBarNoPendingMigration(t *testing.T) {
	none := sidecarStorageBarAnswer{Version: 1, Kind: "none", SkippedRepoNames: []string{}}
	requireStorageBar(t, sidecarStorageBarRead{}, 10, none)
	read := storageBarWaitingRead()
	read.byteCount = 0
	requireStorageBar(t, read, 10, none)
	read = storageBarWaitingRead()
	read.pending = false
	read.running = true
	read.movedByteCount = 600
	read.skippedRepoNames = []string{"Test notes"}
	requireStorageBar(t, read, 10, none)
}

// Transferring the last byte is not permission to drop the source from the bar.
func TestSidecarStorageBarWaitsForSourceRelease(t *testing.T) {
	read := storageBarWaitingRead()
	want := sidecarStorageBarAnswer{
		Version: 1, Kind: "waiting", RepoCount: 2, ByteCount: 600,
		HolderName: "Test tablet", DestinationName: "Test store", SkippedRepoNames: []string{},
	}
	requireStorageBar(t, read, 10, want)
	read.running = true
	want.Kind = "moving"
	for _, moved := range []int64{0, 250, 600} {
		read.movedByteCount = moved
		want.MovedByteCount = moved
		requireStorageBar(t, read, 10, want)
	}
	read.running = false
	want.Kind = "waiting"
	want.MovedByteCount = 0
	requireStorageBar(t, read, 10, want)
	read.pending = false
	requireStorageBar(t, read, 10, sidecarStorageBarAnswer{Version: 1, Kind: "none", SkippedRepoNames: []string{}})
}

// A mixed inventory stays actionable. Reordering a list of skipped repos
// makes no change, and preparing a display must leave the reader's list alone.
func TestSidecarStorageBarSkippedUntilMovedOrDeleted(t *testing.T) {
	read := storageBarWaitingRead()
	read.skippedRepoNames = []string{"Test notes"}
	want := sidecarStorageBarAnswer{
		Version: 1, Kind: "waiting", RepoCount: 2, ByteCount: 600,
		HolderName: "Test tablet", DestinationName: "Test store", SkippedRepoNames: []string{"Test notes"},
	}
	requireStorageBar(t, read, 10, want)
	read.skippedRepoNames = []string{"Test notes", "Test files"}
	want.Kind = "skipped"
	want.SkippedRepoNames = []string{"Test files", "Test notes"}
	requireStorageBar(t, read, 10, want)
	if !slices.Equal(read.skippedRepoNames, []string{"Test notes", "Test files"}) {
		t.Fatal("reader's list reordered")
	}
	read.pending = false
	requireStorageBar(t, read, 10, sidecarStorageBarAnswer{Version: 1, Kind: "none", SkippedRepoNames: []string{}})
}

// A device may display its own pending migration. A remote device needs the
// Owner's visibility over an indexer, app-less holder or active hosted grace.
func TestSidecarStorageBarVisibleSources(t *testing.T) {
	for _, c := range []struct {
		source   string
		heldHere bool
		owner    bool
		appLess  bool
		graceEnd int64
		visible  bool
	}{
		{source: "island", heldHere: true, visible: true},
		{source: "network", heldHere: true, visible: true},
		{source: "export", heldHere: true, visible: true},
		{source: "island", owner: true},
		{source: "island", appLess: true},
		{source: "island", appLess: true, owner: true, visible: true},
		{source: "network"},
		{source: "network", owner: true, visible: true},
		{source: "hosted", heldHere: true, graceEnd: 11},
		{source: "hosted", owner: true, graceEnd: 11, visible: true},
		{source: "hosted", owner: true, graceEnd: 10},
		{source: "hosted", owner: true},
	} {
		read := storageBarWaitingRead()
		read.source, read.heldHere, read.owner = c.source, c.heldHere, c.owner
		read.appLessHolder, read.graceEndMillis = c.appLess, c.graceEnd
		want := sidecarStorageBarAnswer{Version: 1, Kind: "none", SkippedRepoNames: []string{}}
		if c.visible {
			want.Kind, want.RepoCount, want.ByteCount = "waiting", 2, 600
			want.HolderName, want.DestinationName = "Test tablet", "Test store"
			if c.source == "hosted" {
				want.HolderName, want.EndsAtMillis = "", 11
			}
		}
		requireStorageBar(t, read, 10, want)
	}
}

// A provider's reserve and grace are distinct from hosted content. Neither
// an outage nor a machine billed directly by a cloud has this countdown.
func TestSidecarStorageBarProviderCountdown(t *testing.T) {
	read := storageBarWaitingRead()
	read.source = "provider"
	read.holderEnclave = true
	read.holderEndMillis = 20
	read.holderProvider = "Test provider"
	none := sidecarStorageBarAnswer{Version: 1, Kind: "none", SkippedRepoNames: []string{}}
	requireStorageBar(t, read, 19, none)
	read.owner = true
	requireStorageBar(t, read, 19, sidecarStorageBarAnswer{
		Version: 1, Kind: "countdown", HolderName: "Test provider", EndsAtMillis: 20, SkippedRepoNames: []string{},
	})
	requireStorageBar(t, read, 20, none)
	read.holderCloud = "gcp"
	requireStorageBar(t, read, 19, none)
	read.holderCloud, read.holderEnclave = "", false
	requireStorageBar(t, read, 19, none)
}

// A callback may read or unsubscribe immediately. Identical visible answers
// do not trigger another notification, including a reordered skipped list.
func TestSidecarStorageBarChangesOnly(t *testing.T) {
	feed := &sidecarStorageBarFeed{}
	defer feed.close()
	publish := func(read sidecarStorageBarRead) {
		next := feed.begin()
		*next = read
		feed.finish(next, true, 10)
	}
	publish(sidecarStorageBarRead{})
	var answers []string
	sub := feed.listen(func() {
		answer, ok := feed.bar(10)
		if !ok {
			t.Fatal("invalidated without a readable bar")
		}
		answers = append(answers, answer)
	})
	publish(sidecarStorageBarRead{})
	read := storageBarWaitingRead()
	publish(read)
	publish(read)
	read.movedByteCount = 50
	publish(read)
	read.running = true
	publish(read)
	read.skippedRepoNames = []string{"Test notes", "Test files"}
	publish(read)
	slices.Reverse(read.skippedRepoNames)
	publish(read)
	publish(sidecarStorageBarRead{})
	sub.Close()
	sub.Close()
	publish(read)
	want := []string{
		`{"v":1,"kind":"waiting","repos":2,"bytes":600,"moved_bytes":0,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":[],"ends_at_millis":0}`,
		`{"v":1,"kind":"moving","repos":2,"bytes":600,"moved_bytes":50,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":[],"ends_at_millis":0}`,
		`{"v":1,"kind":"skipped","repos":2,"bytes":600,"moved_bytes":0,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":["Test files","Test notes"],"ends_at_millis":0}`,
		`{"v":1,"kind":"none","repos":0,"bytes":0,"moved_bytes":0,"holder_name":"","destination_name":"","skipped_repos":[],"ends_at_millis":0}`,
	}
	if !slices.Equal(answers, want) {
		t.Fatalf("unexpected notifications %v", answers)
	}
}

// Delay an old response past a newer read, a failure and eventually logout.
func TestSidecarStorageBarRetiresReads(t *testing.T) {
	feed := &sidecarStorageBarFeed{}
	var notices int
	var watch Sub
	watch = feed.listen(func() {
		notices++
		watch.Close()
	})
	stale := feed.begin()
	*stale = storageBarWaitingRead()
	next := feed.begin()
	feed.finish(next, true, 10)
	feed.finish(stale, true, 10)
	empty, ok := feed.bar(10)
	if !ok || notices != 1 || !strings.Contains(empty, `"kind":"none"`) {
		t.Fatal("a stale completion displaced the newer answer")
	}
	pending := feed.begin()
	*pending = storageBarWaitingRead()
	feed.finish(feed.begin(), false, 10)
	feed.finish(pending, true, 10)
	if answer, ok := feed.bar(10); ok || answer != "" {
		t.Fatal("a failed refresh retained a stale answer")
	}
	last := feed.begin()
	*last = storageBarWaitingRead()
	feed.close()
	feed.finish(last, true, 10)
	if answer, ok := feed.bar(10); ok || answer != "" || feed.begin() != nil || notices != 1 {
		t.Fatal("a closed selection was restored")
	}
}

// The bar cannot rely on an invalidation arriving exactly at the deadline.
func TestSidecarStorageBarMissedExpiry(t *testing.T) {
	feed := &sidecarStorageBarFeed{}
	defer feed.close()
	read := feed.begin()
	*read = storageBarWaitingRead()
	read.source, read.owner, read.graceEndMillis = "hosted", true, 20
	feed.finish(read, true, 10)
	if _, ok := feed.bar(19); !ok {
		t.Fatal("grace expired early")
	}
	if answer, ok := feed.bar(20); ok || answer != "" {
		t.Fatal("an expired grace remained visible")
	}
	if answer, ok := feed.bar(19); ok || answer != "" {
		t.Fatal("a clock correction revived an expired grace")
	}
}

// An incomplete or corrupt read cannot supply the previous holder's data.
func TestSidecarStorageBarInvalidRead(t *testing.T) {
	feed := &sidecarStorageBarFeed{}
	defer feed.close()
	for _, damage := range []func(*sidecarStorageBarRead){
		func(r *sidecarStorageBarRead) { r.source = "unknown" },
		func(r *sidecarStorageBarRead) { r.source = "" },
		func(r *sidecarStorageBarRead) { r.repoCount = 0 },
		func(r *sidecarStorageBarRead) { r.byteCount = -1 },
		func(r *sidecarStorageBarRead) { r.movedByteCount = -1 },
		func(r *sidecarStorageBarRead) { r.running, r.movedByteCount = true, r.byteCount+1 },
		func(r *sidecarStorageBarRead) { r.holderName = "\xff" },
		func(r *sidecarStorageBarRead) { r.skippedRepoNames = []string{" "} },
		func(r *sidecarStorageBarRead) { r.skippedRepoNames = []string{"a", "b", "c"} },
	} {
		first := feed.begin()
		*first = storageBarWaitingRead()
		feed.finish(first, true, 10)
		bad := feed.begin()
		*bad = storageBarWaitingRead()
		damage(bad)
		feed.finish(bad, true, 10)
		if answer, ok := feed.bar(10); ok || answer != "" {
			t.Fatal("malformed read exposed data")
		}
	}
}

// Selection loss must clear an open screen exactly once. A delayed result
// from a different session cannot populate the replacement screen.
func TestSidecarStorageBarSelectionChange(t *testing.T) {
	feed := &sidecarStorageBarFeed{}
	replacement := &sidecarStorageBarFeed{}
	defer replacement.close()
	initial := feed.begin()
	*initial = storageBarWaitingRead()
	feed.finish(initial, true, 10)
	var notices int
	sub := feed.listen(func() {
		notices++
		if answer, ok := feed.bar(10); ok || answer != "" {
			t.Fatal("retired selection still readable")
		}
	})
	late := feed.begin()
	*late = storageBarWaitingRead()
	feed.close()
	feed.close()
	sub.Close()
	next := replacement.begin()
	replacement.finish(late, true, 10)
	if _, ok := replacement.bar(10); ok || notices != 1 {
		t.Fatal("crossed session boundary")
	}
	replacement.finish(next, true, 10)
	if _, ok := replacement.bar(10); !ok {
		t.Fatal("stale result consumed current read")
	}
}

// A refreshed answer can have different bytes or a new label even though
// the same deadline has passed. Only a genuinely later deadline may reopen it.
func TestSidecarStorageBarRefreshAfterClockRollback(t *testing.T) {
	for _, source := range []string{"hosted", "provider"} {
		feed := &sidecarStorageBarFeed{}
		publish := func(now, end, bytes int64, provider string) {
			read := feed.begin()
			*read = storageBarWaitingRead()
			read.source, read.owner, read.byteCount = source, true, bytes
			read.graceEndMillis = end
			read.holderEnclave, read.holderProvider, read.holderEndMillis = true, provider, end
			feed.finish(read, true, now)
		}
		publish(10, 20, 600, "Test provider")
		if _, ok := feed.bar(19); !ok {
			t.Fatal("deadline was not visible before expiry")
		}
		if _, ok := feed.bar(20); ok {
			t.Fatal("deadline remained visible at expiry")
		}
		publish(19, 20, 500, "Renamed provider")
		if answer, ok := feed.bar(19); ok || answer != "" {
			t.Fatalf("%s refresh revived the expired deadline", source)
		}
		publish(19, 21, 500, "Renamed provider")
		if answer, ok := feed.bar(19); !ok || !strings.Contains(answer, `"ends_at_millis":21`) {
			t.Fatalf("%s extension was lost", source)
		}
		feed.close()
	}
}

// A migration as a backend lists it, from a tablet's island to a store, its repos as given.
func testStorageBarMigration(source string, state string, repos ...*SidecarMigrationRepo) *SidecarMigration {
	list := NewSidecarMigrationRepoList()
	list.addAll(repos...)
	return &SidecarMigration{
		MigrationId: NewId(), Reason: "designated", Source: source, SourceName: "Test tablet",
		Destination: SidecarStorageStoreNetwork, DestinationName: "Test store", State: state,
		Choices: NewSidecarDeviceList(), Repos: list, Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList(),
	}
}

// A repo of a migration at step.
func testStorageBarRepo(name string, step sidecar.SidecarMigrationStep, byteCount int64) *SidecarMigrationRepo {
	return &SidecarMigrationRepo{RepoId: NewId(), Name: name, Kind: "general", Step: string(step), ByteCount: byteCount}
}

// The reader's answer as JSON, "" where it refuses.
func testStorageBarOf(status *SidecarStorageStatus, migrations []*SidecarMigration, owner bool, nowMillis int64) string {
	read, ok := sidecarStorageBarReadOf(status, migrations, owner, nowMillis)
	if !ok {
		return ""
	}
	bar, valid := read.project(nowMillis)
	if !valid {
		return ""
	}
	encoded, err := json.Marshal(bar)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// The kind of an answer, "" for none.
func testStorageBarKind(t *testing.T, answer string) string {
	t.Helper()
	if answer == "" {
		return ""
	}
	bar := &sidecarStorageBarAnswer{}
	if err := json.Unmarshal([]byte(answer), bar); err != nil {
		t.Fatalf("%s: %v", answer, err)
	}
	return bar.Kind
}

// A store's whole move up on an Owner's other device, whose own store is the hosted one by the middle of it: the bar goes on
// from its holder's list until the holder says Done (DESIGN-UI ST1), and another person's device shows none.
func TestSidecarStorageBarOfAMoveUpItsHolderReports(t *testing.T) {
	status := &SidecarStorageStatus{Mode: SidecarStorageStoreHosted}
	move := testStorageBarMigration(SidecarStorageStoreNetwork, string(sidecar.SidecarMigrationRunning),
		testStorageBarRepo("moved", sidecar.SidecarMigrationStepFreed, 100), testStorageBarRepo("waits", sidecar.SidecarMigrationStepCopied, 200))
	move.Reason, move.HeldElsewhere, move.SourceName = "upgrade", true, "nas"
	move.Destination, move.DestinationName = SidecarStorageStoreHosted, ""
	migrations := []*SidecarMigration{move}
	if kind := testStorageBarKind(t, testStorageBarOf(status, migrations, true, 10)); kind != sidecarStorageBarMoving {
		t.Errorf("an Owner's phone in the middle of the move shows %q", kind)
	}
	if kind := testStorageBarKind(t, testStorageBarOf(status, migrations, false, 10)); kind != sidecarStorageBarNone {
		t.Errorf("a member's phone in the middle of the move shows %q", kind)
	}
	move.State = string(sidecar.SidecarMigrationDone)
	move.Repos.getAll()[1].Step = string(sidecar.SidecarMigrationStepFreed)
	if kind := testStorageBarKind(t, testStorageBarOf(status, migrations, true, 10)); kind != sidecarStorageBarNone {
		t.Errorf("once the holder says Done the phone shows %q", kind)
	}
}

// Once a plan keeps storage with our servers, the bar offers the move of what a device still holds, by its name and size, on
// the device that holds it and on an Owner's other device (DESIGN-UI ST13), with no move recorded (owner decision 1593). A
// move that runs or waits shows in its place, and with nothing to move, another's device or no such plan there is no line.
func TestSidecarStorageBarOffersTheMoveToAPlansStorage(t *testing.T) {
	const offer = `{"v":1,"kind":"offer","repos":0,"bytes":41000000000,"moved_bytes":0,"holder_name":"nas","destination_name":"","skipped_repos":[],"ends_at_millis":0,"holder_this":true}`
	elsewhere := strings.Replace(offer, `,"holder_this":true`, "", 1)
	status := func(holderThis bool, offered bool, byteCount int64) *SidecarStorageStatus {
		return &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas", HolderThis: holderThis, StoreByteCount: byteCount, CanMoveToHosted: offered}
	}
	const held = int64(41000000000)
	for _, c := range []struct {
		name   string
		status *SidecarStorageStatus
		owner  bool
		want   string
	}{
		{name: "the device that holds it", status: status(true, true, held), want: "offer"},
		{name: "an Owner's other device", status: status(false, true, held), owner: true, want: "offer"},
		{name: "another person's device", status: status(false, true, held), want: "none"},
		{name: "a plan that keeps no storage with us", status: status(true, false, held), owner: true, want: "none"},
		{name: "nothing to move", status: status(true, true, 0), owner: true, want: "none"},
		{name: "a device whose name isn't read yet", status: &SidecarStorageStatus{Mode: SidecarStorageStoreIsland, HolderThis: true, StoreByteCount: held, CanMoveToHosted: true}, want: "none"},
	} {
		answer := testStorageBarOf(c.status, nil, c.owner, 10)
		if kind := testStorageBarKind(t, answer); kind != c.want {
			t.Errorf("%s: the bar shows %q, not %q", c.name, kind, c.want)
		} else if want := map[bool]string{true: offer, false: elsewhere}[c.status.HolderThis]; kind == "offer" && answer != want {
			t.Errorf("%s: the bar reads %s", c.name, answer)
		}
	}
	if !sidecarStorageBarNeedsOwner(status(false, true, held), nil) || sidecarStorageBarNeedsOwner(status(true, true, held), nil) {
		t.Error("an offer of another device's storage asks whether this device is an Owner's, and one of its own doesn't")
	}
	for state, want := range map[sidecar.SidecarMigrationState]string{
		sidecar.SidecarMigrationRunning: sidecarStorageBarMoving, sidecar.SidecarMigrationPaused: sidecarStorageBarWaiting,
	} {
		move := testStorageBarMigration(SidecarStorageStoreNetwork, string(state), testStorageBarRepo("photos", sidecar.SidecarMigrationStepNone, held))
		if kind := testStorageBarKind(t, testStorageBarOf(status(true, true, held), []*SidecarMigration{move}, true, 10)); kind != want {
			t.Errorf("a %s move shows %q, not %q", state, kind, want)
		}
	}

	bar, ok := sidecarShellBarOf(offer)
	if !ok {
		t.Fatal("the shell doesn't read the offer")
	}
	shown := bar.snapshot(1)
	if shown.KindId != "offer" || shown.ActionId != SidecarShellBarActionMove || shown.ScreenId != SidecarShellScreenStorageMove || shown.Lines.Len() != 1 {
		t.Fatalf("the shell shows the offer as %+v", shown)
	}
	if line := shown.Lines.Get(0); line.WordId != "storage_ready" || line.Name != "nas" || line.ByteCount != held {
		t.Errorf("the offer says %+v", line)
	}
	// only the device that holds the store starts its move, so another shows the line without a button
	bar, _ = sidecarShellBarOf(elsewhere)
	if shown := bar.snapshot(2); shown.KindId != "offer" || shown.ActionId != SidecarShellBarActionNone || shown.ScreenId != "" || shown.Lines.Len() != 1 {
		t.Errorf("a device that doesn't hold the store shows the offer as %+v", shown)
	}
}

// ST1's count over the migrations: what is still in the source, a move's progress against its whole, skipped repos
// until a later migration frees them, the newest of a kind, and no line for the write queue alone.
func TestSidecarStorageBarCountsWhatIsStillInTheSource(t *testing.T) {
	island := &SidecarStorageStatus{Mode: sidecarStorageModeIsland, Holder: "Test tablet", HolderThis: true}
	const none = `{"v":1,"kind":"none","repos":0,"bytes":0,"moved_bytes":0,"holder_name":"","destination_name":"","skipped_repos":[],"ends_at_millis":0}`
	for _, c := range []struct {
		name       string
		status     *SidecarStorageStatus
		migrations []*SidecarMigration
		want       string
	}{
		{name: "nothing", status: island, want: none},
		// the write queue is the sync status's, never the bar's
		{name: "queued writes", status: &SidecarStorageStatus{Mode: sidecarStorageModeIsland, HolderThis: true, QueuedCount: 12}, want: none},
		{name: "waiting", status: island, migrations: []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "pending",
			testStorageBarRepo("notes", sidecar.SidecarMigrationStepInventoried, 100), testStorageBarRepo("files", sidecar.SidecarMigrationStepNone, 500))},
			want: `{"v":1,"kind":"waiting","repos":2,"bytes":600,"moved_bytes":0,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":[],"ends_at_millis":0}`},
		// verified is not freed: files stays in the source; the progress counts notes' freed bytes too
		{name: "moving", status: island, migrations: []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "running",
			testStorageBarRepo("notes", sidecar.SidecarMigrationStepFreed, 100), testStorageBarRepo("files", sidecar.SidecarMigrationStepVerified, 200),
			testStorageBarRepo("photos", sidecar.SidecarMigrationStepCopied, 300))},
			want: `{"v":1,"kind":"moving","repos":2,"bytes":600,"moved_bytes":300,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":[],"ends_at_millis":0}`},
		{name: "moving past a skip", status: island, migrations: []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "running",
			testStorageBarRepo("notes", sidecar.SidecarMigrationStepSkipped, 100), testStorageBarRepo("files", sidecar.SidecarMigrationStepCopied, 500))},
			want: `{"v":1,"kind":"moving","repos":2,"bytes":500,"moved_bytes":0,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":["notes"],"ends_at_millis":0}`},
		// a done migration's skipped repo stands, in quieter words
		{name: "skipped", status: island, migrations: []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "done",
			testStorageBarRepo("notes", sidecar.SidecarMigrationStepSkipped, 100), testStorageBarRepo("files", sidecar.SidecarMigrationStepFreed, 500))},
			want: `{"v":1,"kind":"skipped","repos":1,"bytes":100,"moved_bytes":0,"holder_name":"Test tablet","destination_name":"Test store","skipped_repos":["notes"],"ends_at_millis":0}`},
		// every repo moved and freed: the line clears
		{name: "freed", status: island, migrations: []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "running",
			testStorageBarRepo("notes", sidecar.SidecarMigrationStepFreed, 100))}, want: none},
		// a member whose store another device holds, and who holds nothing, sees no line of the holder's
		{name: "holds nothing", status: &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "Test store"}, migrations: func() []*SidecarMigration {
			held := testStorageBarMigration(SidecarStorageStoreNetwork, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100))
			held.HeldElsewhere = true
			return []*SidecarMigration{held}
		}(), want: none},
	} {
		if got := testStorageBarOf(c.status, c.migrations, false, 10); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}

	// the settings and the list of what each device listens on stay without a line: nobody misses them
	settings, listeners := testStorageBarRepo("", sidecar.SidecarMigrationStepSkipped, 100), testStorageBarRepo("", sidecar.SidecarMigrationStepSkipped, 100)
	settings.Kind, listeners.Kind = protocol.RepoKind_REPO_KIND_CONFIG.String(), protocol.RepoKind_REPO_KIND_LISTENERS.String()
	if got := testStorageBarOf(island, []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "done", settings, listeners)}, false, 10); got != none {
		t.Errorf("settings and a listeners list left behind: %s", got)
	}

	// a later migration that frees a skipped repo clears the earlier one's skip
	skippedRepo := testStorageBarRepo("notes", sidecar.SidecarMigrationStepSkipped, 100)
	freedRepo := testStorageBarRepo("notes", sidecar.SidecarMigrationStepFreed, 100)
	freedRepo.RepoId = skippedRepo.RepoId
	earlier := testStorageBarMigration(SidecarStorageStoreIsland, "done", skippedRepo)
	later := testStorageBarMigration(SidecarStorageStoreIsland, "done", freedRepo)
	if got := testStorageBarOf(island, []*SidecarMigration{earlier, later}, false, 10); got != none {
		t.Errorf("a later free: %s", got)
	}
	if got := testStorageBarKind(t, testStorageBarOf(island, []*SidecarMigration{later, earlier}, false, 10)); got != sidecarStorageBarSkipped {
		t.Errorf("an earlier free leaves a later skip: %s", got)
	}

	// of one kind, the newest migration's line
	first := testStorageBarMigration(SidecarStorageStoreIsland, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100))
	second := testStorageBarMigration(SidecarStorageStoreIsland, "paused", testStorageBarRepo("files", sidecar.SidecarMigrationStepCopied, 200))
	second.SourceName = "Test phone"
	if got := testStorageBarOf(island, []*SidecarMigration{first, second}, false, 10); !strings.Contains(got, `"holder_name":"Test phone"`) ||
		testStorageBarKind(t, got) != sidecarStorageBarWaiting {
		t.Errorf("the newest: %s", got)
	}
	// a destination not chosen yet, where one store is offered, is named by it
	open := testStorageBarMigration(SidecarStorageStoreIsland, "clash", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100))
	open.Destination, open.DestinationName = "", ""
	open.Choices.Add(&SidecarDevice{Name: "Test indexer"})
	if got := testStorageBarOf(island, []*SidecarMigration{open}, false, 10); !strings.Contains(got, `"destination_name":"Test indexer"`) {
		t.Errorf("the one choice: %s", got)
	}

	// what does not add up shows no line rather than a wrong one
	for name, migrations := range map[string][]*SidecarMigration{
		"negative bytes": {testStorageBarMigration(SidecarStorageStoreIsland, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, -1))},
		"unknown source": {testStorageBarMigration("elsewhere", "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 1))},
		"overflow": {testStorageBarMigration(SidecarStorageStoreIsland, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 1<<62),
			testStorageBarRepo("files", sidecar.SidecarMigrationStepNone, 1<<62), testStorageBarRepo("photos", sidecar.SidecarMigrationStepNone, 1<<62))},
		"a nameless skip": func() []*SidecarMigration {
			repo := testStorageBarRepo(" ", sidecar.SidecarMigrationStepSkipped, 1)
			repo.Kind = ""
			return []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "done", repo)}
		}(),
	} {
		if got := testStorageBarOf(island, migrations, true, 10); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := testStorageBarOf(nil, nil, true, 10); got != "" {
		t.Errorf("no status: %s", got)
	}
	// a skipped repo with no display name is named by its kind
	unnamed := testStorageBarRepo("", sidecar.SidecarMigrationStepSkipped, 1)
	if got := testStorageBarOf(island, []*SidecarMigration{testStorageBarMigration(SidecarStorageStoreIsland, "done", unnamed)}, false, 10); !strings.Contains(got, `"skipped_repos":["general"]`) {
		t.Errorf("an unnamed skip: %s", got)
	}
}

// ST1's and ST17's Owner lines: a network store holder's migration and a hosted grace on an Owner's device only, the
// countdown on an Owner's device only, and which line wins where several could show.
func TestSidecarStorageBarShowsOwnersLinesToOwnersOnly(t *testing.T) {
	held := testStorageBarMigration(SidecarStorageStoreNetwork, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100))
	held.HeldElsewhere, held.SourceName = true, "Test indexer"
	member := &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "Test indexer"}
	if !sidecarStorageBarNeedsOwner(member, []*SidecarMigration{held}) {
		t.Fatal("a holder's migration needs no Owner")
	}
	if got := testStorageBarKind(t, testStorageBarOf(member, []*SidecarMigration{held}, false, 10)); got != sidecarStorageBarNone {
		t.Fatalf("a member's device: %s", got)
	}
	if got := testStorageBarOf(member, []*SidecarMigration{held}, true, 10); !strings.Contains(got, `"kind":"waiting"`) || !strings.Contains(got, `"holder_name":"Test indexer"`) {
		t.Fatalf("an Owner's device: %s", got)
	}

	// a downgrade's grace: the hosted content, no holder named, ending at the grace's end
	hosted := testStorageBarMigration(SidecarStorageStoreHosted, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100))
	hosted.Reason, hosted.SourceName = "downgrade", ""
	grace := &SidecarStorageStatus{Mode: sidecarStorageModeHosted, GraceKind: "chosen", GraceEndMillis: 40}
	if got := testStorageBarKind(t, testStorageBarOf(grace, []*SidecarMigration{hosted}, false, 10)); got != sidecarStorageBarNone {
		t.Fatalf("a member's grace: %s", got)
	}
	if got := testStorageBarOf(grace, []*SidecarMigration{hosted}, true, 10); got != `{"v":1,"kind":"waiting","repos":1,"bytes":100,"moved_bytes":0,"holder_name":"","destination_name":"Test store","skipped_repos":[],"ends_at_millis":40}` {
		t.Fatalf("an Owner's grace: %s", got)
	}
	if got := testStorageBarKind(t, testStorageBarOf(grace, []*SidecarMigration{hosted}, true, 40)); got != sidecarStorageBarNone {
		t.Fatalf("an ended grace: %s", got)
	}

	// a provider's enclave on its reserve and grace
	enclave := &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "Test enclave", HolderEnclave: true, HolderProvider: "Test provider", HolderEndMillis: 50}
	if !sidecarStorageBarNeedsOwner(enclave, nil) || sidecarStorageBarNeedsOwner(member, nil) {
		t.Fatal("the countdown's need of an Owner")
	}
	if got := testStorageBarKind(t, testStorageBarOf(enclave, nil, false, 10)); got != sidecarStorageBarNone {
		t.Fatalf("a member's countdown: %s", got)
	}
	countdown := `{"v":1,"kind":"countdown","repos":0,"bytes":0,"moved_bytes":0,"holder_name":"Test provider","destination_name":"","skipped_repos":[],"ends_at_millis":50}`
	if got := testStorageBarOf(enclave, nil, true, 10); got != countdown {
		t.Fatalf("an Owner's countdown: %s", got)
	}
	// it wins over content waiting and loses to a move that runs
	waiting := testStorageBarMigration(SidecarStorageStoreIsland, "pending", testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100))
	if got := testStorageBarOf(enclave, []*SidecarMigration{waiting}, true, 10); got != countdown {
		t.Fatalf("countdown and waiting: %s", got)
	}
	moving := testStorageBarMigration(SidecarStorageStoreIsland, "running", testStorageBarRepo("notes", sidecar.SidecarMigrationStepCopied, 100))
	if got := testStorageBarKind(t, testStorageBarOf(enclave, []*SidecarMigration{moving, waiting}, true, 10)); got != sidecarStorageBarMoving {
		t.Fatalf("countdown and moving: %s", got)
	}
	// a cloud machine bills in its own cloud: no countdown
	cloud := *enclave
	cloud.HolderCloud = "gcp"
	if got := testStorageBarKind(t, testStorageBarOf(&cloud, nil, true, 10)); got != sidecarStorageBarNone {
		t.Fatalf("a cloud's: %s", got)
	}
}

// A backend in memory that also says whether this device is an Owner's, counting each ask.
type testStorageOwnerBackend struct {
	*testStorageBackend
	ownerLock sync.Mutex
	owner     bool
	asked     int
}

func (self *testStorageOwnerBackend) ownerDevice(ctx context.Context) bool {
	self.ownerLock.Lock()
	defer self.ownerLock.Unlock()
	self.asked += 1
	return self.owner
}

func (self *testStorageOwnerBackend) setOwner(owner bool) {
	self.ownerLock.Lock()
	defer self.ownerLock.Unlock()
	self.owner = owner
}

func (self *testStorageOwnerBackend) asks() int {
	self.ownerLock.Lock()
	defer self.ownerLock.Unlock()
	return self.asked
}

func (self *testStorageBackend) setMigrations(migrations ...*SidecarMigration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.migrationList = migrations
}

// Records Bar() at each change it hears.
type testStorageBarListener struct {
	storage     *SidecarStorage
	heard       chan string
	answersLock sync.Mutex
	answers     []string
}

func newTestStorageBarListener(storage *SidecarStorage) *testStorageBarListener {
	return &testStorageBarListener{storage: storage, heard: make(chan string, 64)}
}

func (self *testStorageBarListener) OnStorageBarChanged() {
	answer := self.storage.Bar()
	self.answersLock.Lock()
	self.answers = append(self.answers, answer)
	self.answersLock.Unlock()
	self.heard <- answer
}

func (self *testStorageBarListener) kinds(t *testing.T) []string {
	t.Helper()
	self.answersLock.Lock()
	defer self.answersLock.Unlock()
	kinds := []string{}
	for _, answer := range self.answers {
		kinds = append(kinds, testStorageBarKind(t, answer))
	}
	return kinds
}

// Storage().Bar() and AddBarListener over a backend in memory, each read run by the test: the answer follows the
// reads, a listener hears only a change of it, a failed read of the migrations shows no line, and the close is heard once.
func TestSidecarStorageBarFollowsTheStorageAndToldOnlyOfAChange(t *testing.T) {
	backend := newTestStorageBackend()
	storage := newSidecarStorageIdle(context.Background(), backend, nil, testStorageSettings())
	t.Cleanup(storage.close)
	if storage.Bar() != "" {
		t.Fatalf("a bar before any read: %s", storage.Bar())
	}
	listener := newTestStorageBarListener(storage)
	sub := storage.AddBarListener(listener)
	defer sub.Close()

	storage.read()
	if got := testStorageBarKind(t, storage.Bar()); got != sidecarStorageBarNone {
		t.Fatalf("nothing to move: %s", storage.Bar())
	}
	backend.setMigrations(testStorageBarMigration(SidecarStorageStoreIsland, "pending",
		testStorageBarRepo("notes", sidecar.SidecarMigrationStepNone, 100), testStorageBarRepo("files", sidecar.SidecarMigrationStepNone, 500)))
	storage.read()
	// a change the bar does not count: the write queue, the status's other fields, the same read again
	queued := backend.currentStatus()
	queued.QueuedCount, queued.CacheByteCount = 12, 4096
	backend.setStatus(queued)
	storage.read()
	storage.read()
	storage.applyStatus(queued)
	if storage.State() == "" || !strings.Contains(storage.State(), `"queued_count":12`) {
		t.Fatalf("the state did not move: %s", storage.State())
	}
	// the move starts, and its first repo verifies
	backend.setMigrations(testStorageBarMigration(SidecarStorageStoreIsland, "running",
		testStorageBarRepo("notes", sidecar.SidecarMigrationStepVerified, 100), testStorageBarRepo("files", sidecar.SidecarMigrationStepCopied, 500)))
	storage.read()
	if got := storage.Bar(); !strings.Contains(got, `"moved_bytes":100`) || !strings.Contains(got, `"bytes":600`) {
		t.Fatalf("the move: %s", got)
	}
	// the daemon away: no line rather than an old one
	backend.setErr("migrations", errors.New("a test's daemon is away"))
	storage.read()
	if storage.Bar() != "" {
		t.Fatalf("a failed read kept a line: %s", storage.Bar())
	}
	backend.setErr("migrations", nil)
	storage.read()
	storage.close()
	if storage.Bar() != "" {
		t.Fatalf("a closed storage's bar: %s", storage.Bar())
	}
	storage.read()
	want := []string{sidecarStorageBarNone, sidecarStorageBarWaiting, sidecarStorageBarMoving, "", sidecarStorageBarMoving, ""}
	if got := listener.kinds(t); !slices.Equal(got, want) {
		t.Fatalf("heard %v, want %v", got, want)
	}
	// a listener added after the close hears nothing
	late := newTestStorageBarListener(storage)
	storage.AddBarListener(late).Close()
	if storage.AddBarListener(nil) == nil {
		t.Fatal("a nil listener's sub")
	}
}

// The countdown on an Owner's device only, the Owner role asked only while a line needs it, and the countdown's end
// heard with no storage event, on the storage's clock.
func TestSidecarStorageBarCountsDownForAnOwnerUntilItsEnd(t *testing.T) {
	backend := &testStorageOwnerBackend{testStorageBackend: newTestStorageBackend()}
	storage := newSidecarStorageIdle(context.Background(), backend, nil, testStorageSettings())
	t.Cleanup(storage.close)
	nowMillis := int64(1_000)
	storage.now = func() time.Time { return time.UnixMilli(nowMillis) }
	waits := make(chan time.Duration, 4)
	expired := make(chan time.Time)
	storage.after = func(wait time.Duration) <-chan time.Time {
		waits <- wait
		return expired
	}
	listener := newTestStorageBarListener(storage)
	defer storage.AddBarListener(listener).Close()

	// no line needs the role: it is not asked
	storage.read()
	if backend.asks() != 0 {
		t.Fatalf("asked %d times with nothing an Owner sees", backend.asks())
	}
	enclave := &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "Test enclave", HolderEnclave: true, HolderProvider: "Test provider", HolderEndMillis: 5_000}
	backend.setStatus(enclave)
	storage.read()
	if got := testStorageBarKind(t, storage.Bar()); got != sidecarStorageBarNone || backend.asks() != 1 {
		t.Fatalf("a member's device: %s, asked %d", storage.Bar(), backend.asks())
	}
	backend.setOwner(true)
	storage.read()
	if got := storage.Bar(); !strings.Contains(got, `"kind":"countdown"`) || !strings.Contains(got, `"ends_at_millis":5000`) {
		t.Fatalf("an Owner's device: %s", got)
	}
	select {
	case wait := <-waits:
		if wait != 4*time.Second {
			t.Fatalf("waits %s for the end", wait)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("no wait for the countdown's end")
	}
	// a read with the same end sets no second wait
	storage.read()
	// what it heard so far came with the reads, which returned
	for drained := false; !drained; {
		select {
		case <-listener.heard:
		default:
			drained = true
		}
	}
	// the end comes: the listener hears the line go, with no event and no read
	expired <- time.Time{}
	deadline := time.After(testSidecarTimeout)
	for {
		var answer string
		select {
		case answer = <-listener.heard:
		case <-deadline:
			t.Fatalf("the end was never heard: %s", storage.Bar())
		}
		if testStorageBarKind(t, answer) == sidecarStorageBarNone {
			break
		}
	}
	if got := listener.kinds(t); !slices.Equal(got, []string{sidecarStorageBarNone, sidecarStorageBarCountdown, sidecarStorageBarNone}) {
		t.Fatalf("heard %v", got)
	}
	select {
	case wait := <-waits:
		t.Fatalf("a second wait %s", wait)
	default:
	}
}

// The local backend: the core's Storage() answers the bar once it reads, none before enrollment, and the Owner read,
// the core's StorageOwnerDevice, answers no Owner's device while no verified config stands.
func TestSidecarStorageBarLocalIsTheCores(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := openTestStorageLocal(t, world)
	storage := local.Storage()
	if storage == nil {
		t.Fatal("no Storage()")
	}
	listener := newTestStorageBarListener(storage)
	sub := storage.AddBarListener(listener)
	defer sub.Close()
	storage.Refresh()
	deadline := time.After(testSidecarTimeout)
	for storage.Bar() == "" {
		select {
		case <-listener.heard:
		case <-deadline:
			t.Fatalf("no bar: %s", storage.State())
		}
	}
	if got := testStorageBarKind(t, storage.Bar()); got != sidecarStorageBarNone {
		t.Fatalf("before enrollment: %s", storage.Bar())
	}
	if (&sidecarStorageLocalBackend{sidecarStorageMoveRunner: sidecarStorageMoveRunner{local: local.Core()}}).ownerDevice(context.Background()) {
		t.Fatal("an Owner's device with no member scope")
	}
	world.close(t, local)
	if storage.Bar() != "" {
		t.Fatalf("after Close: %s", storage.Bar())
	}
}

// The bar takes the plan's end within its last 14 days, on every device, and a move that
// runs stands before it.
func TestStorageBarPlanEnd(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	day := 24 * time.Hour.Milliseconds()
	for _, c := range []struct {
		deletesAtMillis int64
		kindId          string
		endsAtMillis    int64
	}{
		{now + 15*day, "none", 0}, {now + 13*day, "plan_end", now + 13*day}, {now - day, "plan_end", 0}, {0, "none", 0},
	} {
		read, ok := sidecarStorageBarReadOf(&SidecarStorageStatus{PlanEndId: "kept", PlanEndDeletesAtMillis: c.deletesAtMillis}, nil, false, now)
		if !ok {
			t.Fatal("the bar did not read")
		}
		bar := sidecarStorageBarAnswer{Kind: sidecarStorageBarNone}
		if read.source != "" {
			bar, _ = read.project(now)
		}
		connect.AssertEqual(t, c.kindId, bar.Kind)
		connect.AssertEqual(t, c.endsAtMillis, bar.EndsAtMillis)
	}
}
