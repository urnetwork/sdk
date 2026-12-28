//go:build !ios_extension && !js && !sidecar_http

package sdk

// Rules of single screens that every app reads from the sdk.

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The storage bar's sentence has every name that it needs, or another one is said.
func TestSidecarShellBarSaysWhatItCanName(t *testing.T) {
	for _, c := range []struct {
		name string
		bar  sidecarShellBarState
		want string
	}{
		{"nothing", sidecarShellBarState{kindId: "none"}, "none"},
		{"waiting", sidecarShellBarState{kindId: "waiting", repoCount: 2, holderName: "Studio", destinationName: "Mac"}, "waiting"},
		{"waiting for nothing", sidecarShellBarState{kindId: "waiting", holderName: "Studio", destinationName: "Mac"}, "outside"},
		{"waiting for nobody known", sidecarShellBarState{kindId: "waiting", repoCount: 2, destinationName: "Mac"}, "outside"},
		{"waiting for no place known", sidecarShellBarState{kindId: "waiting", repoCount: 2, holderName: "Studio"}, "outside"},
		{"skipped", sidecarShellBarState{kindId: "skipped", holderName: "Studio", skippedRepoNames: []string{"atlas"}}, "skipped"},
		{"skipped without a name", sidecarShellBarState{kindId: "skipped", holderName: "Studio"}, "outside"},
		{"an end", sidecarShellBarState{kindId: "countdown", holderName: "Studio"}, "countdown"},
		{"an end of nobody known", sidecarShellBarState{kindId: "countdown"}, "ends"},
		{"moving", sidecarShellBarState{kindId: "moving"}, "moving"},
	} {
		if kindId := c.bar.saidKindId(); kindId != c.want {
			t.Errorf("%s: %s, not %s", c.name, kindId, c.want)
		}
	}
	const day = int64(24 * 60 * 60 * 1000)
	for _, c := range []struct{ ends, now, want int64 }{
		{0, 5, 0}, {10 * day, 9*day + 1, 1}, {10 * day, 9 * day, 1}, {10 * day, 9*day - 1, 2}, {10 * day, 11 * day, 1}, {10 * day, 3 * day, 7},
	} {
		if days := sidecarShellDaysLeft(c.ends, c.now); days != c.want {
			t.Errorf("%d from %d: %d days, not %d", c.ends, c.now, days, c.want)
		}
	}
}

// What a choice about a conflict is called, what it asks first and what is lost by it.
func TestSidecarStorageConflictChoices(t *testing.T) {
	all := []string{SidecarStorageConflictTakeMine, SidecarStorageConflictTakeTheirs, SidecarStorageConflictTakeBoth, SidecarStorageConflictTakeDelete}
	there := &sidecarStorageConflictTheirs{version: 4}
	says := func(found *sidecarStorageConflictFound) string {
		said := []string{}
		for _, choice := range found.choices().getAll() {
			line := choice.TakeId + "/" + choice.LabelId + "/" + choice.AsksId
			for _, mark := range []struct {
				is   bool
				name string
			}{{choice.Danger, "danger"}, {choice.MayBeTwice, "twice"}, {choice.KeepsNoOldVersions, "versionless"}, {choice.TheirsUnseen, "unseen"}} {
				if mark.is {
					line += " " + mark.name
				}
			}
			said = append(said, line)
		}
		return strings.Join(said, "\n")
	}
	line := func(takeId string, labelId string, asksId string, marks ...string) string {
		return strings.Join(append([]string{takeId + "/" + labelId + "/" + asksId}, marks...), " ")
	}
	for _, c := range []struct {
		name  string
		found *sidecarStorageConflictFound
		want  []string
	}{
		{"both changed it", &sidecarStorageConflictFound{takes: all, theirs: there}, []string{
			line(SidecarStorageConflictTakeMine, SidecarStorageConflictTakeMine, SidecarStorageConflictAsksKeep),
			line(SidecarStorageConflictTakeTheirs, SidecarStorageConflictTakeTheirs, SidecarStorageConflictAsksTake, "danger"),
			line(SidecarStorageConflictTakeBoth, SidecarStorageConflictTakeBoth, ""),
			line(SidecarStorageConflictTakeDelete, SidecarStorageConflictTakeDelete, SidecarStorageConflictAsksDelete, "danger"),
		}},
		{"deleted here", &sidecarStorageConflictFound{takes: all[:2], removed: true, theirs: &sidecarStorageConflictTheirs{version: 4, versionless: true}}, []string{
			line(SidecarStorageConflictTakeMine, SidecarStorageConflictLabelKeepDeleted, SidecarStorageConflictAsksKeepDeleted, "danger", "versionless"),
			line(SidecarStorageConflictTakeTheirs, SidecarStorageConflictLabelKeepFile, ""),
		}},
		{"deleted there", &sidecarStorageConflictFound{takes: all[:1], theirs: &sidecarStorageConflictTheirs{version: 4, removed: true}}, []string{
			line(SidecarStorageConflictTakeMine, SidecarStorageConflictLabelBringBack, ""),
		}},
		// theirs can't be read now: nothing is written over it, and taking it says that nobody saw it
		{"theirs unread", &sidecarStorageConflictFound{takes: all[:2]}, []string{
			line(SidecarStorageConflictTakeTheirs, SidecarStorageConflictTakeTheirs, SidecarStorageConflictAsksTake, "danger", "unseen"),
		}},
		{"nobody knows whether it arrived", &sidecarStorageConflictFound{takes: []string{SidecarStorageConflictTakeAgain}, reason: SidecarStorageConflictReasonUncertain}, []string{
			line(SidecarStorageConflictTakeAgain, SidecarStorageConflictTakeAgain, "", "twice"),
		}},
		{"a deletion that was refused", &sidecarStorageConflictFound{takes: []string{SidecarStorageConflictTakeAgain, SidecarStorageConflictTakeDelete}, removed: true, reason: SidecarStorageConflictReasonNoRoom}, []string{
			line(SidecarStorageConflictTakeAgain, SidecarStorageConflictTakeAgain, ""),
			line(SidecarStorageConflictTakeDelete, SidecarStorageConflictLabelForget, ""),
		}},
	} {
		if said, want := says(c.found), strings.Join(c.want, "\n"); said != want {
			t.Errorf("%s:\n%s\nnot\n%s", c.name, said, want)
		}
	}
}

// The folder that was picked is the start of the copy, once its room is known, and a copy that needs more of the person
// waits for them.
func TestSidecarTakeoutBeginsWithTheFolder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		begun := func(screen *testTakeoutScreen) string {
			sidecarViewSettle()
			begun := ""
			for _, call := range strings.Split(screen.source.take(), ", ") {
				if strings.HasPrefix(call, "begin") {
					begun += call
				}
			}
			return begun
		}
		open := func() *testTakeoutScreen {
			screen := openTestTakeout(t, ownerCtx)
			screen.Start()
			begun(screen)
			t.Cleanup(screen.Close)
			return screen
		}
		screen := open()
		screen.ChoosePlaceAndBegin("", "", false, "")
		connect.AssertEqual(t, begun(screen), "")
		screen.ChoosePlaceAndBegin("/disk", "", false, "")
		if said := begun(screen); !strings.HasPrefix(said, "begin /disk|/disk false") {
			t.Fatalf("begun with %q", said)
		}
		connect.AssertEqual(t, screen.GetSnapshot().WillBegin, false)

		screen = open()
		screen.ChoosePlaceAndBegin("/disk", "", true, "")
		if said := begun(screen); !strings.HasPrefix(said, "begin /disk|/disk true") {
			t.Fatalf("with the logins: %q", said)
		}

		// no room for it
		screen = open()
		screen.source.set(func(source *testTakeoutSource) { source.free = 1 })
		screen.ChoosePlaceAndBegin("/disk", "", false, "")
		connect.AssertEqual(t, begun(screen), "")
		connect.AssertEqual(t, screen.GetSnapshot().WillBegin, false)
	})
}

// A guest, the store Pro was bought in and every renewal are the account's to say. A store that can't say whether it renews
// counts as one that does.
func TestSidecarComputePlansAccountOf(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	later := now.Add(9 * 24 * time.Hour)
	details := &SubscriptionDetailsResult{Subscriptions: NewSubscriptionDetailList()}
	for _, detail := range []*SubscriptionDetail{
		{Store: "stripe", Cadence: "yearly", EndTime: later.Format(time.RFC3339), AutoRenew: true, AutoRenewKnown: true},
		{Store: "Apple ", Cadence: "yearly", EndTime: later.Format(time.RFC3339)},
		{Store: "google", Cadence: "yearly", EndTime: later.Format(time.RFC3339), AutoRenewKnown: true},
		{Store: "google", Cadence: "yearly", EndTime: now.Add(-time.Hour).Format(time.RFC3339), AutoRenew: true, AutoRenewKnown: true},
		{Store: "gift", EndTime: later.Format(time.RFC3339)},
	} {
		details.Subscriptions.Add(detail)
	}
	account := sidecarComputePlansAccountOf(false, &SubscriptionBalanceResult{CurrentSubscription: &Subscription{Store: " Apple"}}, details, now.UnixMilli())
	if account.guest != SidecarComputeGuestNo || account.proStore != "apple" || !account.renewalsRead {
		t.Fatalf("%+v", account)
	}
	connect.AssertEqual(t, account.renewals, []sidecarComputeProRenewal{
		{market: sidecarComputeMarketStripe, renewMillis: later.UnixMilli()}, {market: sidecarComputeMarketApple, renewMillis: later.UnixMilli()},
	})
	for name, account := range map[string]*sidecarComputePlansAccount{
		"by the sign-in":  sidecarComputePlansAccountOf(true, nil, nil, now.UnixMilli()),
		"by the balance":  sidecarComputePlansAccountOf(false, &SubscriptionBalanceResult{Guest: true}, nil, now.UnixMilli()),
		"by both of them": sidecarComputePlansAccountOf(true, &SubscriptionBalanceResult{Guest: true}, nil, now.UnixMilli()),
	} {
		if account.guest != SidecarComputeGuestYes || account.renewalsRead || account.proStore != "" || len(account.renewals) != 0 {
			t.Errorf("a guest %s: %+v", name, account)
		}
	}
}

// Coming back to the app reads again what an open sheet shows, and nothing where none is open.
func TestSidecarComputePlansReadAgainAtTheReturn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		plans := openTestComputePlans(ownerCtx, t, ClientDistributionWeb, source)
		read := func() int { return source.counted("tiers") + source.counted("balance") }
		// a read is off the controller's goroutine, so that has ended too before it is counted
		synctest.Wait()
		before := read()
		plans.vc.Returned()
		synctest.Wait()
		connect.AssertEqual(t, read(), before)
		plans.vc.Open(SidecarComputeSheetPlans, "")
		synctest.Wait()
		before = read()
		plans.vc.Returned()
		synctest.Wait()
		if read() == before {
			t.Error("an open sheet keeps its old numbers")
		}
	})
}

func TestSidecarNanoUsdInCents(t *testing.T) {
	const cent = 10_000_000
	for nanoUsd, want := range map[int64]int64{0: 0, -cent: -cent, 1: cent, cent: cent, cent + 1: 2 * cent, 300*cent - 1: 300 * cent} {
		if got := sidecarNanoUsdInCents(nanoUsd); got != want {
			t.Errorf("%d is %d, not %d", nanoUsd, got, want)
		}
	}
}

// The foot of a model's tuning has one act, and a quieter one where a person may start anew instead.
func TestSidecarModelTuningActs(t *testing.T) {
	result, used, other := &SidecarTuningResult{TuningId: "a"}, &SidecarTuningInUse{TuningId: "a"}, &SidecarTuningInUse{TuningId: "b"}
	for _, c := range []struct {
		name          string
		snapshot      SidecarModelTuningSnapshot
		first, second string
	}{
		{"nothing to do", SidecarModelTuningSnapshot{}, "", ""},
		{"never tuned", SidecarModelTuningSnapshot{CanOpenStart: true}, SidecarTuningActBegin, ""},
		{"running", SidecarModelTuningSnapshot{State: SidecarTuningRunning, CanOpenStart: true}, SidecarTuningActStop, ""},
		{"paused", SidecarModelTuningSnapshot{State: SidecarTuningPaused, CanGoOn: true, CanOpenStart: true}, SidecarTuningActGoOn, SidecarTuningActBegin},
		{"paused for good", SidecarModelTuningSnapshot{State: SidecarTuningPaused, CanOpenStart: true}, SidecarTuningActBegin, ""},
		{"better", SidecarModelTuningSnapshot{State: SidecarTuningBetter, Result: result, InUse: other, CanOpenStart: true}, SidecarTuningActUse, SidecarTuningActBegin},
		{"better and in use", SidecarModelTuningSnapshot{State: SidecarTuningBetter, Result: result, InUse: used, CanOpenStart: true}, SidecarTuningActBegin, ""},
	} {
		c.snapshot.setActs()
		if c.snapshot.FirstActId != c.first || c.snapshot.SecondActId != c.second {
			t.Errorf("%s: %q and %q, not %q and %q", c.name, c.snapshot.FirstActId, c.snapshot.SecondActId, c.first, c.second)
		}
	}
}

// Only what needs the person marks a key.
func TestSidecarProviderKeyAsks(t *testing.T) {
	for name, c := range map[string]struct {
		change func(key *sidecar.ProviderKeyView)
		want   int
	}{
		"in order":               {func(key *sidecar.ProviderKeyView) {}, 0},
		"waiting":                {func(key *sidecar.ProviderKeyView) { key.State = sidecar.ProviderKeyViewWaiting }, 0},
		"refused":                {func(key *sidecar.ProviderKeyView) { key.State = sidecar.ProviderKeyViewRefused }, 1},
		"another device's words": {func(key *sidecar.ProviderKeyView) { key.Unconfirmed = &sidecar.ProviderKeyUnconfirmedView{} }, 1},
		"on a removed device too": {func(key *sidecar.ProviderKeyView) {
			key.State, key.FormerSidecarIds = sidecar.ProviderKeyViewRefused, []sidecar.Id{sidecar.NewId()}
		}, 2},
		"typed again replaces it": {func(key *sidecar.ProviderKeyView) {
			key.State, key.FormerSidecarIds = sidecar.ProviderKeyViewTypeAgain, []sidecar.Id{sidecar.NewId()}
		}, 1},
	} {
		key := testProviderKeyView("anthropic", "")
		c.change(key)
		if row := sidecarProviderKeyRowOf(key, ""); row.AsksCount != c.want {
			t.Errorf("%s: %d, not %d, of %v", name, row.AsksCount, c.want, row.Notices.getAll())
		}
	}
}

type testKeptTask struct {
	*testModelsSource
	task string
}

func (self *testKeptTask) lastTask() string {
	return self.task
}

func (self *testKeptTask) keepTask(task string) {
	self.task = task
}

// The picker opens with the kind of work that was looked at last, and one for a program or another choice with its own.
func TestSidecarModelPickerOpensWithTheLastTask(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testKeptTask{testModelsSource: newTestModelsSource()}
		open := func(scope *sidecarModelScope) *SidecarModelPickerViewController {
			vc := newSidecarModelPickerViewController(ownerCtx, source, scope, defaultSidecarModelPickerSettings())
			t.Cleanup(vc.Close)
			vc.Start()
			synctest.Wait()
			return vc
		}
		personal := &sidecarModelScope{use: SidecarModelUsePersonal}
		vc := open(personal)
		connect.AssertEqual(t, vc.GetSnapshot().Task, SidecarModelTaskChat)
		vc.SetTask(SidecarModelTaskBuild)
		synctest.Wait()
		connect.AssertEqual(t, source.task, SidecarModelTaskBuild)
		connect.AssertEqual(t, open(personal).GetSnapshot().Task, SidecarModelTaskBuild)
		connect.AssertEqual(t, open(&sidecarModelScope{use: SidecarModelUseProgram}).GetSnapshot().Task, SidecarModelTaskChat)
		source.task = "a kind of another version"
		connect.AssertEqual(t, open(personal).GetSnapshot().Task, SidecarModelTaskChat)
	})
}
