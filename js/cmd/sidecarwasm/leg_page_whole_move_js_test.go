//go:build js && wasm && sidecar_page && sidecar_page_whole && sidecar_testhooks

// The whole move of a browser's own storage to a plan's hosted store, in the program that ur.io runs for it: its settings,
// its engines, its state in the browser's database, which is the fake one of test/fake_indexeddb.mjs here, and its disk,
// which is the fake private file system of test/fake_opfs.mjs, against the real evs and gkm of sidecartest/enginenet. The
// program is ended at every barrier of the move once, as a closed tab ends it, and the next one goes on from the record.
// Synthetic values only. Which of the two programs a start runs, and that two tabs run one between them, is worker.js's
// (mmm's sidecar.ur.io/tests/page-programs.test.mjs).

package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/sidecartest"
	"github.com/urnetwork/sidecar/sidecartest/enginenet"
)

// One thread runs the browser, our servers and the test, so everything takes several times as long as a phone's test does.
const testPageMoveTimeout = 9 * time.Minute

// How often the open page asks for the move again, by the test's clock. Each look counts every object of every repo and
// wakes the move, on the thread that the move itself needs.
const testPageMoveLookInterval = 5 * time.Second

type testPageMove struct {
	t         *testing.T
	ctx       context.Context
	net       *sidecartest.Net
	api       *sidecartest.FakeApi
	engines   *enginenet.Engines
	networkId sidecar.Id
	// the browser's disk of this person in this network
	disk     string
	instance *sidecartest.TestInstance
	// the start runs ur.io's first program, which opens no store itself
	first bool

	running *sidecar.Sidecar
	evs     *sidecar.EvsClient
}

func newTestPageMove(t *testing.T) *testPageMove {
	t.Helper()
	testFakeOpfs(t)
	ctx, cancel := context.WithTimeout(t.Context(), testPageMoveTimeout)
	t.Cleanup(cancel)
	net := sidecartest.NewNet(ctx, nil)
	t.Cleanup(net.Close)
	api, err := net.Api()
	if err != nil {
		t.Fatal(err)
	}
	memberId := sidecar.NewId()
	self := &testPageMove{t: t, ctx: ctx, net: net, api: api, networkId: sidecar.NewId()}
	self.disk = sidecar.SidecarInstanceForMember(self.networkId, memberId)
	api.SetPersonalOwner(self.networkId, memberId)
	// the network's storage is on its own devices, so the api has no log of it, and takes one only by the move
	api.SetLocalStore(self.networkId, true)
	settings := enginenet.DefaultEnginesSettings()
	settings.FollowBeforeExchange = true
	self.engines = enginenet.NewEngines(t, net, settings)
	self.engines.OpenNetwork(self.networkId)
	self.instance, err = net.StartInstance("browser", &sidecartest.TestInstanceArgs{
		// the browser's own store, so that the move asks nothing of a store that a browser's can't do
		Backend:    newIndexedDbStoreBackend(testIndexedDb(t)),
		Foreground: sidecar.SidecarForegroundSettings{ForegroundOnly: true},
		Settings: func() *sidecar.SidecarSettings {
			settings := newPageSettings()
			applyPageStore(settings, self.disk, true)
			if self.first {
				settings.Connect.StorageEngines = nil
			}
			return settings
		},
		Start: func(running *sidecar.Sidecar) error {
			setPageMetered(running, false)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(self.instance.Close)
	return self
}

func (self *testPageMove) limits(tier string, hosted bool) {
	self.net.Fakes().Quota.SetLimits(connect.Id(self.networkId), &sidecar.QuotaLimits{
		Tier: tier, Limits: map[string]int64{}, StorageHosted: &hosted, StorageMoveOpen: tier != "free",
	})
}

// Lets time pass for the waits between a component's tries, until the function it answers is called.
func (self *testPageMove) passTime() (stop func()) {
	ctx, cancel := context.WithCancel(self.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			self.net.Clock().Advance(50 * time.Millisecond)
			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// Opens the network's clients as the page does, and waits for its configuration.
func (self *testPageMove) open(when string) {
	self.t.Helper()
	self.running = self.instance.Sidecar(self.networkId)
	self.running.SetForeground(true)
	replica, err := self.running.OpenFullPageMemberReplica(self.ctx)
	if err != nil {
		self.t.Fatalf("%s: %v", when, err)
	}
	stop := self.passTime()
	defer stop()
	if _, err := self.running.ConfigFollower().WaitStanding(self.ctx); err != nil {
		self.t.Fatalf("%s: the network doesn't stand: %v (%+v, %+v)", when, err, self.running.ConfigFollower().Status(), self.running.StorageStatus())
	}
	self.evs = replica.Evs()
}

// The tab closes, and the person opens ur.io again.
func (self *testPageMove) startAgain(when string) {
	self.t.Helper()
	self.running.Close()
	if err := self.instance.Restart(); err != nil {
		self.t.Fatalf("%s: %v", when, err)
	}
	self.open(when)
}

func (self *testPageMove) pause(when string) {
	self.t.Helper()
	select {
	case <-self.ctx.Done():
		self.t.Fatalf("%s: %v (%s; %+v)", when, self.ctx.Err(), self.standing(), self.running.StorageStatus())
	case <-time.After(20 * time.Millisecond):
	}
}

// Where each move is, for a wait that ran out: its stage, what its run waits for, and each repo's step.
func (self *testPageMove) standing() string {
	engine := self.running.StorageMigrations()
	if engine == nil {
		return "no moves are read"
	}
	migrations, err := engine.List()
	if err != nil {
		return err.Error()
	}
	told := []string{fmt.Sprintf("%d moves", len(migrations))}
	for _, migration := range migrations {
		told = append(told, fmt.Sprintf("%s at %s, its run %+v", migration.State, migration.Stage, self.running.StorageMoves().View(migration.MigrationId)))
		for _, repo := range migration.Repos {
			told = append(told, fmt.Sprintf("repo %s of kind %s at %q %s", repo.RepoId, repo.Kind, repo.Step, repo.Error))
		}
	}
	return strings.Join(told, "; ")
}

// The person starts their network in this browser alone, as the page's first setup does.
func (self *testPageMove) startNetwork() {
	self.t.Helper()
	running, err := self.instance.AddSidecarIn(self.networkId, nil)
	if err != nil {
		self.t.Fatal(err)
	}
	self.running = running
	running.SetForeground(true)
	stop := self.passTime()
	defer stop()
	for {
		if mode, open := running.NetworkStartStore(); mode == sidecar.StorageModeIsland && open {
			break
		}
		if err := running.StorageOpenError(); err != nil {
			self.t.Fatalf("the browser's store: %v", err)
		}
		self.pause("the browser's store")
	}
	replica, err := running.OpenFullPageMemberReplica(self.ctx)
	if err != nil {
		self.t.Fatal(err)
	}
	if err := running.StartNetwork(self.ctx, sidecar.SidecarActConfirmed, func(context.Context) (*sidecar.SidecarAuthClientResult, error) {
		return nil, sidecar.ErrSidecarEnrolled
	}); err != nil {
		self.t.Fatalf("the start of the network: %v", err)
	}
	if _, err := running.ConfigFollower().WaitStanding(self.ctx); err != nil {
		self.t.Fatalf("the first setup: %v (%+v, %+v)", err, running.ConfigFollower().Status(), running.StorageStatus())
	}
	self.evs = replica.Evs()
}

func (self *testPageMove) write(repoId sidecar.Id, path string) {
	self.t.Helper()
	content := []byte("the text of " + path)
	if _, err := self.evs.Repo(repoId).Write(self.ctx, &sidecar.EvsWriteArgs{Path: path, Content: bytes.NewReader(content), Size: int64(len(content))}); err != nil {
		self.t.Fatalf("the write of %s: %v", path, err)
	}
}

func (self *testPageMove) read(repoId sidecar.Id, path string, when string) {
	self.t.Helper()
	var held bytes.Buffer
	if _, err := self.evs.Repo(repoId).ReadHead(self.ctx, &sidecar.EvsReadArgs{Path: path, Fresh: true}, &held); err != nil {
		self.t.Fatalf("%s: the read of %s: %v", when, path, err)
	}
	if held.String() != "the text of "+path {
		self.t.Fatalf("%s: read back %q", when, held.String())
	}
}

// How many versions of the repo's refs our servers have.
func (self *testPageMove) hosted(repoId sidecar.Id) (versions uint64) {
	self.t.Helper()
	heads, err := self.engines.RefHeads(self.ctx, repoId)
	if err != nil {
		self.t.Fatal(err)
	}
	for _, head := range heads {
		versions += head.GetVersion()
	}
	return versions
}

// Every file of the browser's disk whose path names the repo.
func (self *testPageMove) left(repoId sidecar.Id) (paths []string) {
	files := testFakeOpfs(self.t).Call("files", "")
	for i := range files.Length() {
		if path := files.Index(i).String(); strings.Contains(path, sidecar.EvsKeyId(repoId)) {
			paths = append(paths, path)
		}
	}
	return paths
}

func TestABrowsersStorageMovesWholeWithAStopAtEveryBarrier(t *testing.T) {
	page := newTestPageMove(t)
	page.limits("free", false)
	page.startNetwork()
	if status := page.running.StorageStatus(); !status.HolderThis || !status.HolderReachable {
		t.Fatalf("the browser doesn't hold its own storage: %+v", status)
	}
	if moves := page.running.StorageMoves(); moves.NeedsMover() || moves.MoverDone() || moves.HeldByteCount() <= 0 {
		t.Fatalf("before the plan: needs %t, done %t, %d bytes", moves.NeedsMover(), moves.MoverDone(), moves.HeldByteCount())
	}
	page.startAgain("the first start")
	created, err := page.evs.CreateRepo(page.ctx, &sidecar.EvsCreateRepoArgs{Kind: protocol.RepoKind_REPO_KIND_GENERAL})
	if err != nil {
		t.Fatalf("a repo of the browser's: %v", err)
	}
	repoId := created.RepoId()
	page.write(repoId, "before.txt")
	if versions := page.hosted(repoId); versions != 0 {
		t.Fatalf("our servers have %d versions of the browser's repo before the move", versions)
	}
	if len(page.left(repoId)) == 0 {
		t.Fatal("no file of the browser's disk names the repo, so an emptied store could not be told")
	}

	// the person pays for a plan that keeps its files with our servers, whose word on that follows the log's arrival
	page.api.SetStorageMoves(page.networkId, &sidecar.StorageServedMoves{Log: sidecar.StorageServedLogDevices, Files: sidecar.StorageServedFilesGo})
	page.limits("pro", false)
	adopted := func() bool {
		_, state, _ := page.api.LogMove(page.networkId)
		return state == "adopted"
	}
	page.api.SetLogMoveGate(func(step string, after bool) bool {
		if after && step == "adopt" && adopted() {
			page.limits("pro", true)
			page.api.SetStorageMoves(page.networkId, &sidecar.StorageServedMoves{Log: sidecar.StorageServedLogHosted, Files: sidecar.StorageServedFilesGo})
		}
		return true
	})
	t.Cleanup(func() { page.api.SetLogMoveGate(nil) })

	// each barrier of each repo holds the run once, until the test has read at it and ended the program
	type stopAt struct {
		key  string
		goOn chan struct{}
	}
	hold, end := context.WithCancel(page.ctx)
	t.Cleanup(end)
	stops := make(chan *stopAt)
	seen := map[string]bool{}
	sidecar.SetTestHooks(&sidecar.TestHooks{Barrier: func(name string, key string) {
		if name != "storage_upgrade.barrier" {
			return
		}
		at := &stopAt{key: key, goOn: make(chan struct{})}
		select {
		case stops <- at:
		case <-hold.Done():
			return
		}
		select {
		case <-at.goOn:
		case <-hold.Done():
		}
	}})
	t.Cleanup(func() { sidecar.SetTestHooks(nil) })
	// nothing of a repo may go from the browser before our servers have it
	kept := func(when string) {
		t.Helper()
		if len(page.left(repoId)) == 0 && page.hosted(repoId) == 0 {
			t.Fatalf("%s: the repo is neither in the browser nor with our servers", when)
		}
	}
	// a program that starts anywhere in it is the larger one again
	needed := func(when string) {
		t.Helper()
		if moves := page.running.StorageMoves(); !moves.NeedsMover() || moves.MoverDone() {
			t.Fatalf("%s: needs %t, done %t (%+v)", when, moves.NeedsMover(), moves.MoverDone(), moves.Unfinished())
		}
	}

	stop := page.passTime()
	defer func() { stop() }()
	var look *sidecar.StorageTeamLook
	for {
		look, err = page.running.StorageMoves().Look(page.ctx)
		if err == nil && look != nil && look.Blocked == "" {
			break
		}
		page.pause("the look at what would move")
	}
	started, err := page.running.StorageMoves().Start(page.ctx, look.MigrationId, sidecar.SidecarActConfirmed, nil)
	if err != nil {
		t.Fatalf("the yes to the move: %v", err)
	}

	// the emptied store waits 20 seconds, and then 10 minutes for requests that are still on their way (§11.12)
	const emptiedWait = 20*time.Second + 10*time.Minute
	var emptiedAt, lookedAt time.Time
	began, waited := time.Now(), 0
	for done := false; !done; {
		select {
		case at := <-stops:
			if seen[at.key] {
				close(at.goOn)
				continue
			}
			seen[at.key] = true
			t.Logf("%s after %s", at.key, time.Since(began).Round(time.Second))
			if strings.HasPrefix(at.key, string(sidecar.StorageMigrateBarrierFree)+" ") {
				emptiedAt = page.net.Clock().Now()
			}
			kept(at.key)
			needed(at.key)
			page.read(repoId, "before.txt", at.key)
			page.running.Close()
			close(at.goOn)
			// open passes the time itself
			stop()
			page.startAgain(at.key)
			needed("started again at " + at.key)
			// the page that opens asks at once
			lookedAt = time.Time{}
			stop = page.passTime()
			continue
		default:
		}
		if adopted() {
			// our servers hear of the log's new entries
			if err := page.engines.Sync(page.ctx, page.networkId); err != nil {
				t.Fatal(err)
			}
		}
		kept("the move")
		// the page is open, and asks again
		if now := page.net.Clock().Now(); testPageMoveLookInterval <= now.Sub(lookedAt) {
			lookedAt = now
			_, _ = page.running.StorageMoves().Look(page.ctx)
		}
		if engine := page.running.StorageMigrations(); engine != nil {
			migration, err := engine.Get(started.MigrationId)
			switch {
			case err != nil:
				t.Fatalf("the move's record: %v", err)
			case migration.State == sidecar.SidecarMigrationFailed:
				t.Fatalf("the move ended at %s: %s", migration.Stage, migration.Error)
			}
			done = migration.State == sidecar.SidecarMigrationDone
			if migration.Stage == sidecar.StorageMoveStageCleaning {
				gone := done || len(page.left(repoId)) == 0
				if wait := page.net.Clock().Now().Sub(emptiedAt); wait < emptiedWait {
					if gone {
						t.Fatalf("the emptied store was gone %s after its last repo moved, before the %s", wait, emptiedWait)
					}
					waited += 1
				}
				page.net.Clock().Advance(300 * time.Millisecond)
			}
		}
		page.pause("the move")
	}
	for _, barrier := range []sidecar.StorageMigrateBarrier{
		sidecar.StorageMigrateBarrierCopy, sidecar.StorageMigrateBarrierFinal, sidecar.StorageMigrateBarrierVerify,
		sidecar.StorageMigrateBarrierActivate, sidecar.StorageMigrateBarrierFree,
	} {
		if !seen[string(barrier)+" "+repoId.String()] {
			t.Errorf("the move of the browser's repo didn't pass %s (%v)", barrier, seen)
		}
	}
	if waited == 0 {
		t.Error("the emptied store was never seen in its wait")
	}
	if left := page.left(repoId); len(left) != 0 {
		t.Errorf("the browser still has the repo: %v", left)
	}
	for !page.running.StorageMoves().MoverDone() {
		page.pause("the end of what needs the larger program")
	}

	// from here on the first program serves the person again, from our servers alone
	stop()
	page.first = true
	page.startAgain("the first program after the move")
	stop = page.passTime()
	if page.running.StorageMoves().NeedsMover() {
		t.Error("the first program would ask for the larger one again")
	}
	page.read(repoId, "before.txt", "the first program after the move")
	page.write(repoId, "after.txt")
	page.read(repoId, "after.txt", "the first program after the move")
}
