//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// The SDK validates every row from the local daemon. A reviewer does not add
// amber and a grouped problem counts once, regardless of its reporting runs.
func testingNetworkMenuThreads(t *testing.T) sidecar.ThreadReview {
	t.Helper()
	const day = 24 * 60 * 60 * 1000
	row := func(letter, kind, waits string, age int64, amber bool) *sidecar.ThreadReviewRow {
		id := strings.Repeat(letter, 32)
		return &sidecar.ThreadReviewRow{
			HarnessThreadView: sidecar.HarnessThreadView{Id: id, Kind: kind, State: "open", WaitsOn: waits, Title: "private title"},
			Revision:          id, AgeMillis: age, Amber: amber}
	}
	return sidecar.ThreadReview{Cursor: strings.Repeat("1", 64), Questions: 2, Work: 3, Amber: true,
		Groups: []sidecar.ThreadReviewGroup{
			{Kind: "waiting", Name: "Waiting on you", Rows: []*sidecar.ThreadReviewRow{row("1", "question", "person", day, false)}},
			{Kind: "repository", Name: "private repository", Rows: []*sidecar.ThreadReviewRow{row("2", "question", "person", day, false),
				row("3", "work", "person", 8*day, true), row("4", "work", "person", day, false)}},
			{Kind: "others", Name: "Waiting on others", Rows: []*sidecar.ThreadReviewRow{row("5", "work", "reviewer", 9*day, false)}},
		}}
}

// Replacing an opening must revoke every prior callback, even for equal counts.
func TestNetworkMenuThreadsFromRecord(t *testing.T) {
	api := newTestingNetworkMenuApi(t, NewId(), testingNetworkMenuNetworkJwt)
	server := &testingNetworkMenuServer{}
	server.install(t, api)
	updates := make(chan func(networkMenuThreads), 1)
	settings := defaultNetworkMenuSettings()
	settings.followThreads = func(ctx context.Context, publish func(networkMenuThreads)) { updates <- publish }
	vc := newNetworkMenuViewController(api.ctx, api, nil, nil, settings)
	defer vc.Close()
	if s := vc.GetSnapshot(); s.ThreadsState != "" || s.ThreadVersion != 0 {
		t.Fatal("indicator escaped a closed menu")
	}
	vc.MenuOpened()
	publish := <-updates
	if s := vc.GetSnapshot(); s.ThreadsState != NetworkMenuThreadsLoading {
		t.Fatal("unread counts presented as empty")
	}
	review := testingNetworkMenuThreads(t)
	read := func() networkMenuThreads {
		text, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		return networkMenuThreadCounts(string(text))
	}
	publish(read())
	shown := vc.GetSnapshot()
	if shown.ThreadsState != NetworkMenuThreadsReady || !shown.ThreadAmber || shown.ThreadQuestions != 2 ||
		shown.ThreadWork != 3 || shown.ThreadProblems != 0 || shown.ThreadVersion == 0 {
		t.Fatal("wrong indicator", shown)
	}
	public, err := json.Marshal(shown)
	if err != nil || strings.Contains(string(public), "private") || strings.Contains(string(public), review.Cursor) {
		t.Fatal("private material in D1")
	}
	branch := review.Groups[1].Rows[1]
	branch.AgeMillis, branch.Amber, review.Amber = 0, false, false
	review.Cursor = strings.Repeat("2", 64)
	publish(read())
	changed := vc.GetSnapshot()
	if changed.ThreadAmber || changed.ThreadWork != 3 || changed.ThreadVersion <= shown.ThreadVersion {
		t.Fatal("new commit did not clear amber")
	}
	review.Cursor = strings.Repeat("3", 64)
	publish(read())
	if vc.GetSnapshot().ThreadVersion <= changed.ThreadVersion {
		t.Fatal("unseen work retained the previous click")
	}
	review.Groups[0].Rows = append(review.Groups[0].Rows, branch)
	publish(read())
	if s := vc.GetSnapshot(); s.ThreadsState != NetworkMenuThreadsUnavailable || s.ThreadWork != 0 || s.ThreadAmber {
		t.Fatal("duplicate read retained counts")
	}
	review = testingNetworkMenuThreads(t)
	review.Groups[2].Rows[0].Amber = true
	publish(read())
	if vc.GetSnapshot().ThreadsState != NetworkMenuThreadsUnavailable {
		t.Fatal("reviewer raised amber")
	}
	review = testingNetworkMenuThreads(t)
	for _, group := range review.Groups {
		for _, item := range group.Rows {
			item.State = "dropped"
			item.Amber = false
		}
	}
	review.Work, review.Questions, review.Amber = 0, 0, false
	publish(read())
	if s := vc.GetSnapshot(); s.ThreadsState != NetworkMenuThreadsReady || s.ThreadAmber || s.ThreadWork+s.ThreadQuestions+s.ThreadProblems != 0 {
		t.Fatal("quiet zero disappeared")
	}
	vc.MenuClosed()
	vc.MenuOpened()
	next := <-updates
	review = testingNetworkMenuThreads(t)
	publish(read())
	if s := vc.GetSnapshot(); s.ThreadsState != NetworkMenuThreadsLoading || s.ThreadAmber || s.ThreadVersion != 0 {
		t.Fatal("old callback entered a new account")
	}
	next(read())
	vc.MenuClosed()
	next(read())
	if s := vc.GetSnapshot(); s.ThreadsState != "" || s.ThreadAmber || s.ThreadVersion != 0 {
		t.Fatal("stale counts after dismissal")
	}
}

// The menu's counts and its kept folders come together in one readout, whichever is read first. The folders are read at
// once, at news and in a while, one failure alone isn't told, and an opening that ended reads no more.
func TestNetworkMenuReadsKeptWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		shown := networkMenuThreads{}
		readout := &networkMenuThreadReadout{publish: func(now networkMenuThreads) { shown = now }, now: networkMenuThreads{state: NetworkMenuThreadsLoading}}
		kept, keptErr, reads := 0, errors.New("not looked into yet"), 0
		news := make(chan struct{}, 1)
		readout.noneHeld(true)
		go followNetworkMenuKept(ctx, func(ctx context.Context) (int, error) {
			reads += 1
			return kept, keptErr
		}, news, readout.kept)
		says := func(what string, wait time.Duration, want networkMenuThreads, nothingLeft bool) {
			t.Helper()
			time.Sleep(wait)
			synctest.Wait()
			want.noneHeld = true
			if shown != want || shown.nothingLeft() != nothingLeft {
				t.Errorf("%s: %+v, nothing left %t", what, shown, shown.nothingLeft())
			}
		}
		says("one failure", 0, networkMenuThreads{state: NetworkMenuThreadsLoading}, false)
		readout.counts(networkMenuThreads{state: NetworkMenuThreadsReady})
		news <- struct{}{}
		says("the counts, before the folders", time.Second, networkMenuThreads{state: NetworkMenuThreadsReady}, false)
		says("a second failure", 3*time.Second, networkMenuThreads{state: NetworkMenuThreadsReady, keptId: SidecarLeftOpenKeptUnread}, false)
		keptErr = nil
		says("read, and nothing", 3*time.Second, networkMenuThreads{state: NetworkMenuThreadsReady, keptId: SidecarLeftOpenKeptNone}, true)
		kept = 2
		readout.counts(networkMenuThreads{state: NetworkMenuThreadsUnavailable})
		news <- struct{}{}
		says("kept, by news", 0, networkMenuThreads{state: NetworkMenuThreadsUnavailable, keptId: SidecarLeftOpenKeptWork, keptCount: 2}, false)
		kept = 0
		readout.counts(networkMenuThreads{state: NetworkMenuThreadsReady, work: 1})
		says("gone, in a while", 16*time.Second, networkMenuThreads{state: NetworkMenuThreadsReady, work: 1, keptId: SidecarLeftOpenKeptNone}, false)
		readout.counts(networkMenuThreads{state: NetworkMenuThreadsReady})
		says("nothing", 0, networkMenuThreads{state: NetworkMenuThreadsReady, keptId: SidecarLeftOpenKeptNone}, true)
		readout.noneHeld(false)
		if shown.nothingLeft() {
			t.Error("nothing left while a message waits")
		}
		cancel()
		synctest.Wait()
		reads = 0
		time.Sleep(time.Minute)
		if reads != 0 {
			t.Errorf("%d reads after the opening", reads)
		}
	})
}
