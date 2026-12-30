//go:build !ios_extension && !js

// Storage().Bar() and AddBarListener (AN-24; DESIGN-UI.md ST1 and ST17; §11.13.1's bar row; owner decision 816): the
// migration bar's own answer, the one line above every tab, so an app's shell never reduces State() itself. Bar()
// answers JSON at once, never waiting on the core or the daemon:
//
//	{"v": 1, "kind": "none" | "waiting" | "moving" | "skipped" | "countdown" | "plan_end" | "offer", "repos", "bytes", "moved_bytes",
//	 "holder_name", "destination_name", "skipped_repos": [...], "ends_at_millis", "holder_this"}
//
//	waiting    repos and bytes still in the source, on holder_name's device, not yet in destination_name's store:
//	           "3 repos, 1.2 GB on sam-phone aren't on nas yet"; a hosted source in its grace names no holder and
//	           ends at the grace's end
//	moving     a move runs: bytes is the move's total, its repos not skipped with the freed ones, and moved_bytes those
//	           of them the destination verified, never more than bytes: "Moving to nas: 0.4 of 1.2 GB"; repos is still
//	           those in the source
//	skipped    every repo left is one the person skipped, each named in skipped_repos: "notes is still only on
//	           sam-phone"; waiting and moving name theirs too
//	countdown  on an Owner's device, a provider's indexer enclave holds the store on its reserve and grace: holder_name
//	           the provider, ends_at_millis when its volume is deleted (ST17)
//	plan_end   our servers delete the files of a plan that ended within 14 days, at ends_at_millis, 0 once the day has
//	           come (SidecarStoragePlanEnd); every device of the network shows it
//	offer      the network's plan keeps storage with our servers and holder_name's device still holds bytes of it: "Your
//	           hosted storage is ready. Move 41 GB from nas." (ST13). Nothing is recorded or moved before the person starts
//	           it (owner decision 1593), so it stands with no migration, until the move runs. holder_this, left out when
//	           false: this device is that one, which alone can start the move
//	none       nothing outside the network's current store
//
// "" is no answer: before the first read, while the last read of the status or the migrations failed, and past a
// countdown's or a grace's end until the next read. One line shows: a move that runs, else an Owner's countdown, else
// content waiting, else what the plan offers to move, else skipped repos; of one kind, the newest migration's.
//
// It counts what is in the source until the destination verified it and the source freed it, never the write queue,
// which the sync status counts (ST2; Q-UI-58), as the core's bar does (storage_migrate_pending.go): a repo a later
// migration freed no longer stands for an earlier one's skip. Which migrations a device sees is the backend's:
// storage.migrations and StorageMigrationEngine.List answer those this device's records hold and, for a device whose
// store another holds, that holder's. Of them a device shows those whose source it holds, and an Owner's device also a
// network store holder's and a hosted store's in its grace (ST1, ST12), and an offer shows on the same devices.
// AddBarListener's listener hears each change of Bar(), after a read, a storage event or an act, and at a countdown's or
// a grace's end; never an unchanged answer.
//
// Whether this device is an Owner's is the core's one rule, §7.9's "an Owner's device" in the newest verified config
// (QD-1877): locally Sidecar.StorageOwnerDevice, remotely storage.status's owner_device; read only while a line needs
// it. No answer reads as no Owner's, failing closed. No write queue, cache, credential or identifier enters the answer.
//
// Incomplete: no migration row says its holder runs no app, so an island or an export held elsewhere shows only on its
// holder (ST1's app-less holder, failing closed). The core raises no downgrade's or lapse's migration yet (only a
// designation proposes one), so a grace shows no line until it does. Book().State's and Inbox().Status's receiver
// (AN-16's Burner part) is not built here. The js leg has no Storage().
package sdk

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// Hears Bar() change: Bar answers anew. On a Go thread, so hop to the UI's.
type SidecarStorageBarListener interface {
	OnStorageBarChanged()
}

// The bar's kinds and its countdown's source, as Bar answers them.
const (
	sidecarStorageBarNone      = "none"
	sidecarStorageBarWaiting   = "waiting"
	sidecarStorageBarMoving    = "moving"
	sidecarStorageBarSkipped   = "skipped"
	sidecarStorageBarCountdown = "countdown"
	sidecarStorageBarProvider  = "provider"
	sidecarStorageBarPlanEnd   = "plan_end"
	sidecarStorageBarOffer     = "offer"
	// Bar's format.
	sidecarStorageBarVersion = 1
)

// The source counts include a skipped repo until moved or deleted and a
// transferred repo until the verified copy has displaced its source. The
// current holder of the network store need not hold the migration source.
type sidecarStorageBarRead struct {
	source           string
	heldHere         bool
	owner            bool
	appLessHolder    bool
	pending          bool
	running          bool
	repoCount        int64
	byteCount        int64
	movedByteCount   int64
	holderName       string
	destinationName  string
	skippedRepoNames []string
	graceEndMillis   int64

	// The provider's deadline is distinct from a hosted downgrade or lapse.
	holderEnclave   bool
	holderCloud     string
	holderProvider  string
	holderEndMillis int64
}

// The versioned answer to the app. A list with no entries encodes as [].
type sidecarStorageBarAnswer struct {
	Version          int32    `json:"v"`
	Kind             string   `json:"kind"`
	RepoCount        int64    `json:"repos"`
	ByteCount        int64    `json:"bytes"`
	MovedByteCount   int64    `json:"moved_bytes"`
	HolderName       string   `json:"holder_name"`
	DestinationName  string   `json:"destination_name"`
	SkippedRepoNames []string `json:"skipped_repos"`
	EndsAtMillis     int64    `json:"ends_at_millis"`
	// offer: this device holds the store, and so can start its move
	HolderThis bool `json:"holder_this,omitempty"`
}

// Only the storage reader selects a source. An empty source means no
// migration. "provider" selects the Owner's separate reserve countdown.
func (self *sidecarStorageBarRead) project(nowMillis int64) (sidecarStorageBarAnswer, bool) {
	none := sidecarStorageBarAnswer{Version: sidecarStorageBarVersion, Kind: sidecarStorageBarNone, SkippedRepoNames: []string{}}
	switch self.source {
	case "":
		return none, !self.pending
	case sidecarStorageBarProvider:
		if !self.owner || !self.holderEnclave || self.holderCloud != "" ||
			self.holderEndMillis <= 0 || self.holderEndMillis <= nowMillis {
			return none, true
		}
		if strings.TrimSpace(self.holderProvider) == "" || !utf8.ValidString(self.holderProvider) {
			return none, false
		}
		countdown := none
		countdown.Kind = sidecarStorageBarCountdown
		countdown.HolderName = self.holderProvider
		countdown.EndsAtMillis = self.holderEndMillis
		return countdown, true
	case sidecarStorageBarPlanEnd:
		if self.graceEndMillis <= 0 || sidecarStoragePlanEndBarDays*24*time.Hour.Milliseconds() < self.graceEndMillis-nowMillis {
			return none, true
		}
		ending := none
		ending.Kind, ending.ByteCount = sidecarStorageBarPlanEnd, self.byteCount
		if nowMillis < self.graceEndMillis {
			ending.EndsAtMillis = self.graceEndMillis
		}
		return ending, true
	case sidecarStorageBarOffer:
		// its sentence names the device, so until the network's config told the name the storage's page alone offers the move
		if !self.heldHere && !self.owner || self.byteCount <= 0 || strings.TrimSpace(self.holderName) == "" {
			return none, true
		}
		if !utf8.ValidString(self.holderName) {
			return none, false
		}
		offer := none
		offer.Kind, offer.ByteCount, offer.HolderName, offer.HolderThis = sidecarStorageBarOffer, self.byteCount, self.holderName, self.heldHere
		return offer, true
	case SidecarStorageStoreHosted:
		if !self.owner || self.graceEndMillis <= 0 || self.graceEndMillis <= nowMillis {
			return none, true
		}
	case SidecarStorageStoreNetwork, SidecarStorageStoreIsland, SidecarStorageStoreExport:
		if !self.heldHere && !(self.owner && (self.source == SidecarStorageStoreNetwork || self.appLessHolder)) {
			return none, true
		}
	default:
		return none, false
	}
	if !self.pending || self.byteCount == 0 {
		return none, true
	}

	skipped := int64(len(self.skippedRepoNames))
	if self.repoCount <= 0 || self.byteCount < 0 || self.movedByteCount < 0 || self.movedByteCount > self.byteCount ||
		skipped > self.repoCount || !utf8.ValidString(self.holderName) || !utf8.ValidString(self.destinationName) {
		return none, false
	}
	for _, name := range self.skippedRepoNames {
		if strings.TrimSpace(name) == "" || !utf8.ValidString(name) {
			return none, false
		}
	}
	bar := none
	bar.Kind = sidecarStorageBarWaiting
	bar.RepoCount = self.repoCount
	bar.ByteCount = self.byteCount
	bar.HolderName = self.holderName
	bar.DestinationName = self.destinationName
	if self.source == SidecarStorageStoreHosted {
		bar.HolderName = ""
		bar.EndsAtMillis = self.graceEndMillis
	}
	if skipped > 0 {
		bar.SkippedRepoNames = slices.Clone(self.skippedRepoNames)
		slices.Sort(bar.SkippedRepoNames)
	}
	if skipped == self.repoCount {
		bar.Kind = sidecarStorageBarSkipped
	} else if self.running {
		bar.Kind = sidecarStorageBarMoving
		bar.MovedByteCount = self.movedByteCount
	}
	return bar, true
}

// Which line wins where several could show: a move, the end of what our servers keep, an Owner's countdown, content
// waiting, what the plan offers to move, skipped repos.
func sidecarStorageBarRank(kind string) int {
	switch kind {
	case sidecarStorageBarMoving:
		return 6
	case sidecarStorageBarPlanEnd:
		return 5
	case sidecarStorageBarCountdown:
		return 4
	case sidecarStorageBarWaiting:
		return 3
	case sidecarStorageBarOffer:
		return 2
	case sidecarStorageBarSkipped:
		return 1
	}
	return 0
}

// The bar's line from the storage as last read, as of nowMillis: false where it cannot be answered, a status never
// read or a migration that does not add up, so no wrong line shows. migrations is oldest first, as both backends list.
func sidecarStorageBarReadOf(status *SidecarStorageStatus, migrations []*SidecarMigration, owner bool, nowMillis int64) (sidecarStorageBarRead, bool) {
	if status == nil {
		return sidecarStorageBarRead{}, false
	}
	candidates := []sidecarStorageBarRead{}
	for i, pending := range sidecarStorageBarPending(migrations) {
		if len(pending) == 0 {
			continue
		}
		read, ok := sidecarStorageBarReadOfMigration(migrations[i], pending, status, owner)
		if !ok {
			return sidecarStorageBarRead{}, false
		}
		candidates = append(candidates, read)
	}
	if status.HolderEnclave && 0 < status.HolderEndMillis {
		candidates = append(candidates, sidecarStorageBarRead{
			source: sidecarStorageBarProvider, owner: owner, holderEnclave: true, holderCloud: status.HolderCloud,
			holderProvider: status.HolderProvider, holderEndMillis: status.HolderEndMillis,
		})
	}
	if status.PlanEndId == SidecarStoragePlanEndKept {
		candidates = append(candidates, sidecarStorageBarRead{
			source: sidecarStorageBarPlanEnd, graceEndMillis: status.PlanEndDeletesAtMillis, byteCount: status.PlanEndByteCount,
		})
	}
	if status.CanMoveToHosted {
		candidates = append(candidates, sidecarStorageBarRead{
			source: sidecarStorageBarOffer, heldHere: status.HolderThis, owner: owner, byteCount: status.StoreByteCount, holderName: status.Holder,
		})
	}
	chosen, chosenRank := sidecarStorageBarRead{}, 0
	for _, candidate := range candidates {
		bar, valid := candidate.project(nowMillis)
		if !valid {
			return sidecarStorageBarRead{}, false
		}
		// the newer of one kind: the list is oldest first
		if rank := sidecarStorageBarRank(bar.Kind); 0 < rank && chosenRank <= rank {
			chosen, chosenRank = candidate, rank
		}
	}
	return chosen, true
}

// Whether a line could need this device's Owner role: a countdown, a hosted grace's migration, or a migration or an
// offer of a store another device holds.
func sidecarStorageBarNeedsOwner(status *SidecarStorageStatus, migrations []*SidecarMigration) bool {
	if status != nil && (status.HolderEnclave && 0 < status.HolderEndMillis || status.CanMoveToHosted && !status.HolderThis) {
		return true
	}
	for _, migration := range migrations {
		if migration != nil && (migration.HeldElsewhere || migration.Source == SidecarStorageStoreHosted) {
			return true
		}
	}
	return false
}

// A migration's repos, never nil ones.
func sidecarStorageBarRepos(migration *SidecarMigration) []*SidecarMigrationRepo {
	repos := []*SidecarMigrationRepo{}
	if migration == nil || migration.Repos == nil {
		return repos
	}
	for _, repo := range migration.Repos.getAll() {
		if repo != nil {
			repos = append(repos, repo)
		}
	}
	return repos
}

// Each migration's repos still in its source, as the core's bar counts them (storageMigrationPending): every repo not
// freed of a migration not done, and every skipped one that keeps the bar until a later migration frees it.
func sidecarStorageBarPending(migrations []*SidecarMigration) [][]*SidecarMigrationRepo {
	freed, skipped := string(sidecar.SidecarMigrationStepFreed), string(sidecar.SidecarMigrationStepSkipped)
	freedAfter := map[[16]byte]int{}
	for i, migration := range migrations {
		for _, repo := range sidecarStorageBarRepos(migration) {
			if repo.Step == freed && repo.RepoId != nil {
				freedAfter[repo.RepoId.id] = i
			}
		}
	}
	pending := make([][]*SidecarMigrationRepo, len(migrations))
	for i, migration := range migrations {
		if migration == nil {
			continue
		}
		for _, repo := range sidecarStorageBarRepos(migration) {
			switch {
			case repo.Step == freed:
				continue
			case repo.Step == skipped:
				if !sidecar.SidecarMigrationKindKeepsBar(protocol.RepoKind(protocol.RepoKind_value[repo.Kind])) {
					continue
				}
				if repo.RepoId != nil {
					if later, ok := freedAfter[repo.RepoId.id]; ok && i < later {
						continue
					}
				}
			case migration.State == string(sidecar.SidecarMigrationDone):
				continue
			}
			pending[i] = append(pending[i], repo)
		}
	}
	return pending
}

// Whether the destination verified a repo (§11.13.1's verify row): its step at verification or past it.
func sidecarStorageBarVerified(step string) bool {
	switch sidecar.SidecarMigrationStep(step) {
	case sidecar.SidecarMigrationStepVerified, sidecar.SidecarMigrationStepActivated, sidecar.SidecarMigrationStepFreeing,
		sidecar.SidecarMigrationStepDelivering, sidecar.SidecarMigrationStepFreed:
		return true
	}
	return false
}

// a plus b, false where either is negative or the sum overflows.
func sidecarStorageBarAdd(a int64, b int64) (int64, bool) {
	if a < 0 || b < 0 || math.MaxInt64-a < b {
		return 0, false
	}
	return a + b, true
}

// One migration's line from its repos still in the source: false where a count does not add up or a skipped repo has
// no name to show.
func sidecarStorageBarReadOfMigration(migration *SidecarMigration, pending []*SidecarMigrationRepo, status *SidecarStorageStatus, owner bool) (sidecarStorageBarRead, bool) {
	skippedStep := string(sidecar.SidecarMigrationStepSkipped)
	read := sidecarStorageBarRead{
		source: migration.Source, heldHere: !migration.HeldElsewhere, owner: owner, pending: true,
		// before the files of a move to our servers, which wait for the person or their payment, nothing on the bar moves
		running:    (migration.Running || migration.State == string(sidecar.SidecarMigrationRunning)) && migration.PartId == "",
		repoCount:  int64(len(pending)),
		holderName: migration.SourceName, destinationName: migration.DestinationName,
		graceEndMillis: migration.GraceEndMillis, skippedRepoNames: []string{},
	}
	if read.graceEndMillis <= 0 {
		read.graceEndMillis = status.GraceEndMillis
	}
	if read.destinationName == "" && migration.Choices != nil && migration.Choices.Len() == 1 {
		if only := migration.Choices.Get(0); only != nil {
			read.destinationName = only.Name
		}
	}
	var ok bool
	for _, repo := range pending {
		if read.byteCount, ok = sidecarStorageBarAdd(read.byteCount, repo.ByteCount); !ok {
			return sidecarStorageBarRead{}, false
		}
		if repo.Step == skippedStep {
			name := repo.Name
			if strings.TrimSpace(name) == "" {
				name = repo.Kind
			}
			// a name that is blank still reaches the projection, which refuses it
			read.skippedRepoNames = append(read.skippedRepoNames, name)
		}
	}
	if read.running && len(read.skippedRepoNames) < len(pending) {
		// a move's progress: its whole, freed repos included, and what of it the destination verified
		read.byteCount = 0
		for _, repo := range sidecarStorageBarRepos(migration) {
			if repo.Step == skippedStep {
				continue
			}
			if read.byteCount, ok = sidecarStorageBarAdd(read.byteCount, repo.ByteCount); !ok {
				return sidecarStorageBarRead{}, false
			}
			if sidecarStorageBarVerified(repo.Step) {
				if read.movedByteCount, ok = sidecarStorageBarAdd(read.movedByteCount, repo.ByteCount); !ok {
					return sidecarStorageBarRead{}, false
				}
			}
		}
	}
	return read, true
}

// An individual registration, so adding the same callback twice is safe.
type sidecarStorageBarWatch struct {
	notify func()
}

// Owned by one storage session. Safe for concurrent reads, subscriptions
// and refreshes. A zero value has no authenticated answer yet. Notifications
// carry no data and run outside the lock on the publishing caller.
type sidecarStorageBarFeed struct {
	stateLock      sync.Mutex
	closed         bool
	current        *sidecarStorageBarRead
	answer         string
	endsAtMillis   int64
	observedMillis int64
	watches        map[*sidecarStorageBarWatch]bool
}

// Return a unique read for this refresh. A later refresh supersedes it
// immediately, including when the newer read eventually fails.
func (self *sidecarStorageBarFeed) begin() *sidecarStorageBarRead {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil
	}
	self.current = &sidecarStorageBarRead{}
	return self.current
}

// An empty answer means unavailable. A missed expiry event must never
// prolong the display of an expired grace or provider countdown.
func (self *sidecarStorageBarFeed) bar(nowMillis int64) (string, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.observedMillis = max(self.observedMillis, nowMillis)
	if self.answer == "" || (self.endsAtMillis > 0 && self.endsAtMillis <= self.observedMillis) {
		return "", false
	}
	return self.answer, true
}

// Bind an invalidation callback. Subscribe before reading the current bar.
func (self *sidecarStorageBarFeed) listen(notify func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || notify == nil {
		return newSub(func() {})
	}
	if self.watches == nil {
		self.watches = map[*sidecarStorageBarWatch]bool{}
	}
	watch := &sidecarStorageBarWatch{notify: notify}
	self.watches[watch] = true
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.watches, watch)
	})
}

// Complete once on the storage reader's worker. On a failed read discard
// the old answer. Neither stale reads nor changes to unrelated status fields
// may wake a listener. Answers the deadline of the answer that stands after
// it, 0 for none, so the caller can wake at it.
func (self *sidecarStorageBarFeed) finish(read *sidecarStorageBarRead, ok bool, nowMillis int64) int64 {
	if read == nil {
		return 0
	}
	var answer string
	var endsAtMillis int64
	if ok {
		if bar, valid := read.project(nowMillis); valid {
			if encoded, err := json.Marshal(bar); err == nil {
				answer = string(encoded)
				endsAtMillis = bar.EndsAtMillis
			}
		}
	}
	var standing int64
	watches := func() []*sidecarStorageBarWatch {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		standing = self.endsAtMillis
		if self.current != read {
			return nil
		}
		self.current = nil
		// A refresh can race an expiry read or follow a clock correction.
		// Changing the progress or label cannot extend the deadline.
		self.observedMillis = max(self.observedMillis, nowMillis)
		if endsAtMillis > 0 && endsAtMillis <= self.observedMillis {
			answer = ""
			endsAtMillis = 0
		}
		if self.answer == answer {
			return nil
		}
		self.answer = answer
		self.endsAtMillis = endsAtMillis
		standing = endsAtMillis
		return slices.Collect(maps.Keys(self.watches))
	}()
	for _, watch := range watches {
		self.stateLock.Lock()
		active := self.watches[watch]
		self.stateLock.Unlock()
		if active {
			watch.notify()
		}
	}
	return standing
}

// Retire this selection permanently. Announce loss of the last answer
// after discarding all data, even if a previous read is still in flight.
func (self *sidecarStorageBarFeed) close() {
	watches := func() map[*sidecarStorageBarWatch]bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		var watches map[*sidecarStorageBarWatch]bool
		if self.answer != "" {
			watches = self.watches
		}
		self.closed = true
		self.current = nil
		self.answer = ""
		self.endsAtMillis = 0
		self.watches = nil
		return watches
	}()
	for watch := range watches {
		watch.notify()
	}
}

// The bar's answer now, as the file's header says: "" while none stands. Never waits on the core or the daemon.
func (self *SidecarStorage) Bar() string {
	bar, _ := traceWithReturn(func() string {
		answer, _ := self.bar.bar(self.now().UnixMilli())
		return answer
	})
	return bar
}

// Calls listener with each change of Bar() until the answer closes or the storage closes; on a Go thread. Subscribe
// before reading Bar().
func (self *SidecarStorage) AddBarListener(listener SidecarStorageBarListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil {
			return newSub(func() {})
		}
		return self.bar.listen(func() {
			trace(listener.OnStorageBarChanged)
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Starts the bar's read of the state as it stands, no earlier than floorMillis. Called with stateLock held, so reads
// begin in the state's order and a later one retires an earlier one still finishing; nil once the bar closed.
func (self *SidecarStorage) beginBarWithLock(floorMillis int64) (*sidecarStorageBarRead, bool, int64) {
	read := self.bar.begin()
	if read == nil {
		return nil, false, 0
	}
	nowMillis := max(self.now().UnixMilli(), floorMillis)
	for _, part := range self.state.Unavailable {
		if part.Part == sidecarStoragePartStatus || part.Part == sidecarStoragePartMigrations {
			// the last read of a part the bar counts from failed: no answer rather than an old one
			return read, false, nowMillis
		}
	}
	chosen, ok := sidecarStorageBarReadOf(self.state.Status, self.state.Migrations, self.barOwner, nowMillis)
	*read = chosen
	return read, ok, nowMillis
}

// Finishes a read beginBarWithLock started, outside stateLock, and wakes at the deadline of the answer that stands.
func (self *SidecarStorage) finishBar(read *sidecarStorageBarRead, ok bool, nowMillis int64) {
	if read == nil {
		return
	}
	self.expireBarAt(self.bar.finish(read, ok, nowMillis), nowMillis)
}

// Reads the bar again once endsAtMillis passes, so its listeners hear a countdown or a grace end even with no storage
// event; one wait for each deadline.
func (self *SidecarStorage) expireBarAt(endsAtMillis int64, nowMillis int64) {
	if endsAtMillis <= 0 {
		return
	}
	self.stateLock.Lock()
	if self.ctx.Err() != nil || self.barExpiryMillis == endsAtMillis {
		self.stateLock.Unlock()
		return
	}
	self.barExpiryMillis = endsAtMillis
	self.stateLock.Unlock()
	wait := time.Duration(max(endsAtMillis-nowMillis, 0)) * time.Millisecond
	go func() {
		select {
		case <-self.ctx.Done():
			return
		case <-self.after(wait):
		}
		self.stateLock.Lock()
		if self.barExpiryMillis == endsAtMillis {
			self.barExpiryMillis = 0
		}
		self.stateLock.Unlock()
		// the wait ended, so the deadline has passed whatever the clock says
		self.updateAt(endsAtMillis, func(*sidecarStorageState) {})
	}()
}

// A backend that can say whether this device is an Owner's, for the bar's Owner lines.
type sidecarStorageOwnerReader interface {
	ownerDevice(ctx context.Context) bool
}

// Whether a read's status and migrations need the Owner role, and its answer where they do: false where they do not,
// where the backend cannot say, or where a part did not read.
func (self *SidecarStorage) readBarOwner(ctx context.Context, status *SidecarStorageStatus, migrations []*SidecarMigration) bool {
	reader, ok := self.backend.(sidecarStorageOwnerReader)
	if !ok || status == nil || !sidecarStorageBarNeedsOwner(status, migrations) {
		return false
	}
	return reader.ownerDevice(ctx)
}

// See sidecarStorageOwnerReader: the core's answer (Sidecar.StorageOwnerDevice), false while no verified config stands.
func (self *sidecarStorageLocalBackend) ownerDevice(ctx context.Context) bool {
	return self.local.StorageOwnerDevice()
}

// See sidecarStorageOwnerReader: storage.status's owner_device, a plain read; false where the daemon does not answer.
func (self *sidecarStorageRemoteBackend) ownerDevice(ctx context.Context) bool {
	reply := &sidecarControlStorageReply{}
	if err := self.remote.call(ctx, sidecarControlMethodStorageStatus, &sidecarControlStorageParams{Network: self.network()}, false, reply); err != nil {
		return false
	}
	return reply.Refusal == nil && reply.OwnerDevice
}
