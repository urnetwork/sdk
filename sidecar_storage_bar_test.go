//go:build !ios_extension && !js

// Deterministic storage bar tests at the boundary after an authorized read.
// Both storage backends still need to prove how they supply those facts.
package sdk

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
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
