//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// The harnesses as a test says them, counting what is asked. Safe for concurrent use.
type testHarnessesSource struct {
	stateLock sync.Mutex
	calls     []string
	open      SidecarHarnessHere
	answer    *sidecarHarnessesAnswer
	listErr   error
	delay     time.Duration
	keyErr    error
	// the key is read to its end though its ctx ended
	isDeaf    bool
	decideErr error
	watchers  map[int]func()
	watched   int
}

func newTestHarnessesSource(rows ...*SidecarHarnessRow) *testHarnessesSource {
	return &testHarnessesSource{
		open:     SidecarHarnessHere{Status: SidecarHarnessReady, AgentCount: 2},
		answer:   &sidecarHarnessesAnswer{rows: rows, enclavesListed: true},
		watchers: map[int]func(){},
	}
}

func (self *testHarnessesSource) set(change func(source *testHarnessesSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testHarnessesSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testHarnessesSource) here(ctx context.Context) (*SidecarHarnessHere, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	here := self.open
	return &here, nil
}

func (self *testHarnessesSource) list(ctx context.Context) (*sidecarHarnessesAnswer, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "list")
	delay, answer, err := self.delay, self.answer, self.listErr
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	return answer, err
}

func (self *testHarnessesSource) watch(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.watched += 1
	watcher := self.watched
	self.watchers[watcher] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.watchers, watcher)
	})
}

// The device says that its list changed.
func (self *testHarnessesSource) changed() {
	watchers := []func(){}
	self.set(func(source *testHarnessesSource) {
		for _, watcher := range source.watchers {
			watchers = append(watchers, watcher)
		}
	})
	for _, watcher := range watchers {
		watcher()
	}
}

func (self *testHarnessesSource) reviewKey(ctx context.Context) (*sidecarHarnessKeyReview, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "review")
	delay, err := self.delay, self.keyErr
	isDeaf := self.isDeaf
	self.stateLock.Unlock()
	if isDeaf {
		// the core answers though nobody waits any more
		time.Sleep(delay)
	} else if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	decided := false
	return &sidecarHarnessKeyReview{networkId: "network", deviceId: "phone", fingerprint: "SHA256:one", decide: func(ctx context.Context, agreed bool) error {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if decided {
			return errors.New("a review counts once")
		}
		decided = true
		self.calls = append(self.calls, fmt.Sprintf("decide %t", agreed))
		return self.decideErr
	}}, nil
}

type testHarnessesScreen struct {
	*SidecarHarnessesViewController
	t      *testing.T
	source *testHarnessesSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarHarnessesSnapshot]
	rows   sidecarTestHolder[SidecarHarnessRow]
}

type testHarnessesListener struct {
	changed func()
}

func (self *testHarnessesListener) HarnessesChanged() {
	self.changed()
}

func openTestHarnesses(t *testing.T, ownerCtx context.Context, source *testHarnessesSource) *testHarnessesScreen {
	member := &testSessionsMember{}
	self := &testHarnessesScreen{
		SidecarHarnessesViewController: newSidecarHarnessesViewController(ownerCtx, source, member, defaultSidecarViewSettings(), defaultSidecarListSettings()),
		t:                              t,
		source:                         source,
		member:                         member,
	}
	self.app = &sidecarTestApp[SidecarHarnessesSnapshot]{
		t:     t,
		since: self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarHarnessesSnapshot) int64 {
			return snapshot.Version
		},
		apply: func(snapshot *SidecarHarnessesSnapshot) {
			self.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(&testHarnessesListener{changed: self.app.changed})
	self.app.read()
	return self
}

func (self *testHarnessesScreen) settled() *SidecarHarnessesSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	last, _ := self.app.lastSnapshot()
	return last
}

func (self *testHarnessesScreen) keys() string {
	keys := []string{}
	for _, row := range self.rows.rows {
		keys = append(keys, row.Key)
	}
	return strings.Join(keys, " ")
}

func testHarnessRow(key string, name string, status string, agents ...*SidecarHarnessAgentRow) *SidecarHarnessRow {
	kind, _, _ := strings.Cut(key, ":")
	row := &SidecarHarnessRow{Key: key, Kind: kind, Name: name, Status: status, Agents: NewSidecarHarnessAgentRowList()}
	row.Agents.addAll(agents...)
	return row
}

func TestSidecarHarnessesAreReadWhenShownAndWhenTheyChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestHarnessesSource(
			testHarnessRow("enclave:e", "mail", SidecarHarnessStopped),
			testHarnessRow("device:c", "", SidecarHarnessUnknown),
			testHarnessRow("device:b", "studio", SidecarHarnessReady),
			testHarnessRow("device:a", "Desk", SidecarHarnessWorking),
		)
		screen := openTestHarnesses(t, ownerCtx, source)
		if screen.settled(); source.take() != "" {
			t.Fatal("it was read before it shows")
		}
		screen.Start()
		snapshot := screen.settled()
		if screen.keys() != "device:a device:b device:c enclave:e" || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("the rows are %s", screen.keys())
		}
		if snapshot.DeviceCount != 3 || snapshot.EnclaveCount != 1 || snapshot.WorkingCount != 1 || snapshot.ReadyCount != 1 || snapshot.AwayCount != 2 ||
			!snapshot.EnclavesListed || snapshot.Here == nil || snapshot.Here.AgentCount != 2 {
			t.Fatalf("the counts are %+v", *snapshot)
		}
		if calls := source.take(); calls != "list" {
			t.Fatalf("the source was asked %q", calls)
		}

		// a change is read again behind the rows, and only what changed crosses
		desk, crossed := screen.rows.rows[0], screen.rows.addedRowCount
		source.set(func(source *testHarnessesSource) {
			source.delay = time.Second
			source.answer = &sidecarHarnessesAnswer{rows: []*SidecarHarnessRow{
				testHarnessRow("device:a", "Desk", SidecarHarnessWorking),
				testHarnessRow("device:b", "studio", SidecarHarnessNotAnswering),
			}}
			source.open.Status = SidecarHarnessWorking
		})
		source.changed()
		time.Sleep(time.Second / 2)
		if during := screen.app.read(); during.List.Count != 4 || during.Read.State != SidecarReadContent {
			t.Fatalf("while it is read again it shows %d rows, %s", during.List.Count, during.Read.State)
		}
		if snapshot = screen.settled(); screen.keys() != "device:a device:b" || screen.rows.rows[0] != desk || screen.rows.addedRowCount-crossed != 1 {
			t.Fatalf("after a change it shows %s, and %d rows crossed", screen.keys(), screen.rows.addedRowCount-crossed)
		}
		if snapshot.Here.Status != SidecarHarnessWorking || snapshot.EnclavesListed {
			t.Fatalf("after a change it says %+v", *snapshot)
		}

		// hidden, it follows nothing
		screen.Stop()
		screen.settled()
		source.take()
		source.changed()
		if screen.settled(); source.take() != "" || len(source.watchers) != 0 {
			t.Fatal("a hidden screen still reads")
		}
		screen.Start()
		if screen.settled(); source.take() != "list" {
			t.Fatal("a screen shown again is read again")
		}
	})
}

func TestSidecarHarnessesAFailureKeepsTheRowsAndARefusalTakesThem(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestHarnessesSource(testHarnessRow("device:a", "desk", SidecarHarnessReady))
		screen := openTestHarnesses(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		source.set(func(source *testHarnessesSource) { source.listErr = errors.New("no") })
		screen.Retry()
		if snapshot := screen.settled(); screen.keys() != "device:a" || snapshot.Read.Stale != SidecarStaleRefreshFailed || !snapshot.Read.CanRetry {
			t.Fatalf("after a failure it shows %q: %+v", screen.keys(), *snapshot.Read)
		}
		source.set(func(source *testHarnessesSource) {
			source.listErr, source.answer = nil, &sidecarHarnessesAnswer{refused: true}
		})
		screen.Retry()
		snapshot := screen.settled()
		if screen.keys() != "" || snapshot.Read.State != SidecarReadFailed || snapshot.Read.ErrorId != SidecarHarnessErrorRefused || !snapshot.Read.CanRetry ||
			snapshot.DeviceCount != 0 || snapshot.EnclavesListed || snapshot.NoMatch {
			t.Fatalf("after a refusal it shows %q: %+v", screen.keys(), *snapshot.Read)
		}
		source.set(func(source *testHarnessesSource) { source.answer = &sidecarHarnessesAnswer{} })
		screen.Retry()
		if snapshot := screen.settled(); snapshot.Read.State != SidecarReadEmpty || snapshot.Read.ErrorId != "" {
			t.Fatalf("with none it is %+v", *snapshot.Read)
		}
	})
}

func TestSidecarHarnessesAreAnotherMembersNever(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestHarnessesSource(testHarnessRow("device:a", "desk", SidecarHarnessReady))
		screen := openTestHarnesses(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		source.set(func(source *testHarnessesSource) { source.delay = time.Second })
		screen.Retry()
		time.Sleep(time.Second / 2)
		screen.member.leave()
		snapshot := screen.settled()
		if screen.keys() != "" || snapshot.Read.State != SidecarReadNotAllowed || snapshot.Here != nil {
			t.Fatalf("after a sign-out it shows %q: %+v", screen.keys(), *snapshot.Read)
		}
		source.take()
		screen.ReviewKey()
		screen.Retry()
		if screen.settled(); source.take() != "" {
			t.Fatal("a screen of one signed out still asks")
		}
	})
}

func TestSidecarHarnessesSearchAndFilter(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestHarnessesSource(
			testHarnessRow("device:a", "Desk", SidecarHarnessWorking, &SidecarHarnessAgentRow{AgentId: "1", Name: "limiter-fix", Status: SidecarHarnessAgentWorking}),
			testHarnessRow("device:b", "studio", SidecarHarnessReady),
			testHarnessRow("enclave:e", "mail", SidecarHarnessStopped),
		)
		screen := openTestHarnesses(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		source.take()
		for _, c := range []struct {
			filter string
			text   string
			keys   string
		}{
			{"", "dES", "device:a"},
			{"", " limiter", "device:a"},
			{SidecarHarnessFilterAway, "", "enclave:e"},
			{SidecarHarnessFilterReady, "stu", "device:b"},
			{SidecarHarnessFilterWorking, "stu", ""},
			{"", "", "device:a device:b enclave:e"},
		} {
			screen.Search(c.filter, c.text)
			snapshot := screen.settled()
			if screen.keys() != c.keys || snapshot.NoMatch != (c.keys == "") || snapshot.DeviceCount != 2 {
				t.Errorf("%s %q shows %q, no match %t", c.filter, c.text, screen.keys(), snapshot.NoMatch)
			}
		}
		if calls := source.take(); calls != "" {
			t.Errorf("a search asked %q", calls)
		}
	})
}

func TestSidecarHarnessesKeyReviewCountsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestHarnessesSource()
		screen := openTestHarnesses(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		source.take()
		review := func() *SidecarHarnessKey {
			t.Helper()
			screen.ReviewKey()
			screen.ReviewKey()
			key := screen.settled().Key
			if calls := source.take(); calls != "review" || key.State != SidecarHarnessKeyReview || key.Fingerprint != "SHA256:one" || key.DeviceId != "phone" {
				t.Fatalf("a review asked %q and shows %+v", calls, *key)
			}
			return key
		}
		decided := func(state string, calls string) {
			t.Helper()
			key := screen.settled().Key
			if asked := source.take(); asked != calls || key.State != state || state != SidecarHarnessKeyReview && key.Fingerprint != "" {
				t.Fatalf("it asked %q, not %q, and shows %+v", asked, calls, *key)
			}
		}

		// declined, and what was shown then agrees to nothing later
		first := review()
		screen.DecideKey(first.Review, false)
		decided(SidecarHarnessKeyNone, "decide false")
		second := review()
		screen.DecideKey(first.Review, true)
		decided(SidecarHarnessKeyReview, "")

		// a failure needs a new review
		source.set(func(source *testHarnessesSource) { source.decideErr = errors.New("no") })
		screen.DecideKey(second.Review, true)
		screen.DecideKey(second.Review, true)
		decided(SidecarHarnessKeyFailed, "decide true")
		source.set(func(source *testHarnessesSource) { source.decideErr = nil })
		screen.DecideKey(second.Review, true)
		decided(SidecarHarnessKeyFailed, "")

		// leaving the screen declines what it shows, and an answer that comes after shows nothing
		review()
		screen.Stop()
		decided(SidecarHarnessKeyNone, "decide false")
		screen.Start()
		screen.settled()
		source.take()
		source.set(func(source *testHarnessesSource) { source.delay = time.Second })
		screen.ReviewKey()
		time.Sleep(time.Second / 2)
		screen.Stop()
		decided(SidecarHarnessKeyNone, "review")
		source.set(func(source *testHarnessesSource) { source.isDeaf = true })
		screen.Start()
		screen.settled()
		source.take()
		screen.ReviewKey()
		time.Sleep(time.Second / 2)
		screen.Stop()
		time.Sleep(time.Second)
		decided(SidecarHarnessKeyNone, "review, decide false")
		source.set(func(source *testHarnessesSource) { source.delay, source.isDeaf = 0, false })
		screen.Start()
		screen.settled()
		source.take()

		third := review()
		screen.DecideKey(third.Review, true)
		decided(SidecarHarnessKeyRegistered, "decide true")

		source.set(func(source *testHarnessesSource) { source.keyErr = errors.New("no") })
		screen.ReviewKey()
		decided(SidecarHarnessKeyFailed, "review")

		// one that was agreed to as the member left is not registered, and is answered
		source.set(func(source *testHarnessesSource) { source.keyErr = nil })
		last := review()
		screen.member.leave()
		screen.DecideKey(last.Review, true)
		decided(SidecarHarnessKeyNone, "decide false")
	})
}

// It opens with one read and one page however many there are, and one that changes crosses alone.
func TestSidecarHarnessesCostIsTheSameAtEverySize(t *testing.T) {
	byteCounts := map[int]int{}
	for _, count := range []int{100, 10_000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			rows := []*SidecarHarnessRow{}
			for i := range count {
				rows = append(rows, testHarnessRow(fmt.Sprintf("device:%06d", i), fmt.Sprintf("host %06d", i), SidecarHarnessReady))
			}
			source := newTestHarnessesSource(rows...)
			screen := openTestHarnesses(t, ownerCtx, source)
			screen.Start()
			snapshot := screen.settled()
			// all of it, as an app that opens now reads it: the last snapshot may be only a part
			byteCounts[count] = len(sidecarTestJson(t, screen.GetSnapshotSince(0)))
			if calls := source.take(); calls != "list" || len(screen.rows.rows) != 50 || snapshot.List.TotalCount != count || screen.rows.rows[0].Name != "host 000000" {
				t.Fatalf("it opens with %q and %d rows of %d", calls, len(screen.rows.rows), snapshot.List.TotalCount)
			}
			// each read again takes a page more, until the window is full
			for range 4 {
				source.changed()
				screen.settled()
			}
			source.take()
			crossed := screen.rows.addedRowCount
			source.set(func(source *testHarnessesSource) {
				changed := append([]*SidecarHarnessRow{testHarnessRow("device:000000", "host 000000", SidecarHarnessWorking)}, rows[1:]...)
				source.answer = &sidecarHarnessesAnswer{rows: changed, enclavesListed: true}
			})
			source.changed()
			screen.settled()
			if _, byteCount := screen.app.lastSnapshot(); screen.rows.addedRowCount-crossed != 1 || 2*1024 < byteCount {
				t.Errorf("one change of %d sent %d rows, %d bytes", count, screen.rows.addedRowCount-crossed, byteCount)
			}
			source.take()

			// a thousand changes are a few reads and a few calls
			calls := screen.app.calls()
			for range 1000 {
				source.changed()
			}
			screen.settled()
			if reads := strings.Count(source.take(), "list"); reads < 1 || 3 < reads || 6 < screen.app.calls()-calls {
				t.Errorf("a thousand changes read %d times and told the app %d times", reads, screen.app.calls()-calls)
			}
			screen.Close()
			calls = screen.app.calls()
			source.changed()
			if sidecarViewSettle(); screen.app.calls() != calls {
				t.Error("a closed screen was told")
			}
		})
	}
	if byteCounts[100]+64 < byteCounts[10_000] {
		t.Errorf("the first page grew from %d bytes to %d", byteCounts[100], byteCounts[10_000])
	}
}
