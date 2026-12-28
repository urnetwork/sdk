package sdk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// pointsLeaderboardTestServer serves a three-page leaderboard for "points"
// and a one-page leaderboard for "blocks", remembers every request and can
// answer a cursor with `restart`.
type pointsLeaderboardTestServer struct {
	lock                  sync.Mutex
	requests              []GetPointsLeaderboardArgs
	restart               map[string]bool
	fail                  bool
	epochMetricsAvailable bool
}

func (self *pointsLeaderboardTestServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stats/points-leaderboard" {
			http.NotFound(w, r)
			return
		}
		var args GetPointsLeaderboardArgs
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		self.lock.Lock()
		self.requests = append(self.requests, args)
		fail := self.fail
		restart := self.restart[args.Cursor]
		epochMetricsAvailable := self.epochMetricsAvailable
		self.lock.Unlock()

		if fail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		if restart {
			json.NewEncoder(w).Encode(map[string]any{"rows": []any{}, "restart": true, "total_ranked": 3})
			return
		}

		row := func(i int, name string, anonymous bool) map[string]any {
			return map[string]any{
				"network_id":         fmt.Sprintf("00000000-0000-0000-0000-%012d", i),
				"network_name":       name,
				"emoji_tag":          "🐬",
				"anonymous":          anonymous,
				"total_points":       float64(1000-i) * 1234.6,
				"blocks_with_points": 10 - i,
				"streak":             5 - i,
				"longest_streak":     9,
				"rank_points":        i,
				"rank_blocks":        i + 1,
				"rank_streak":        i + 2,
			}
		}
		result := map[string]any{
			"total_ranked":            3,
			"latest_epoch":            57,
			"snapshot_time":           "2026-09-03T00:00:00Z",
			"epoch_metrics_available": epochMetricsAvailable,
		}
		switch {
		case args.Sort == PointsLeaderboardSortPoints && args.Cursor == "":
			result["rows"] = []any{row(1, "alpha", false), row(2, "", true)}
			result["next_cursor"] = "c1"
			result["me"] = map[string]any{
				"network_id": "00000000-0000-0000-0000-000000000099", "network_name": "me", "anonymous": false,
				"total_points": 42.4, "rank_points": 37, "points_leaderboard_public": true,
			}
		case args.Sort == PointsLeaderboardSortPoints && args.Cursor == "c1":
			result["rows"] = []any{row(3, "gamma", false)}
			result["next_cursor"] = "c2"
		case args.Sort == PointsLeaderboardSortPoints && args.Cursor == "c2":
			result["rows"] = []any{}
		case args.Sort == PointsLeaderboardSortBlocks:
			result["rows"] = []any{row(7, "blocks-first", false)}
		case args.Sort == PointsLeaderboardSortStreak:
			// deliberately out of order: the view controller must sort them
			result["rows"] = []any{row(3, "three", false), row(1, "one", false), row(2, "two", false)}
		default:
			result["rows"] = []any{}
		}
		json.NewEncoder(w).Encode(result)
	})
}

func (self *pointsLeaderboardTestServer) requestCount() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return len(self.requests)
}

type pointsLeaderboardTestListener struct {
	changed chan struct{}
}

func (self *pointsLeaderboardTestListener) PointsLeaderboardChanged() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// waitFor polls the condition through the listener's change signal.
func waitForPointsLeaderboard(t *testing.T, listener *pointsLeaderboardTestListener, condition func() bool) {
	t.Helper()
	deadline := time.After(testingScaled(5 * time.Second))
	for !condition() {
		select {
		case <-listener.changed:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatal("timeout waiting for the leaderboard state")
		}
	}
}

func TestPointsLeaderboardMeJson(t *testing.T) {
	me := &PointsLeaderboardMe{}
	if err := json.Unmarshal([]byte(`{"network_id":"00000000-0000-0000-0000-000000000001","anonymous":true,"total_points":5,"points_leaderboard_public":true}`), me); err != nil {
		t.Fatal(err)
	}
	if me.Row == nil || !me.Row.Anonymous || me.Row.TotalPoints != 5 || !me.PointsLeaderboardPublic {
		t.Fatalf("me = %+v", me)
	}
	out, err := json.Marshal(me)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if back["points_leaderboard_public"] != true || back["anonymous"] != true {
		t.Fatalf("round trip = %s", out)
	}
}

// pointsLeaderboardWindowServer serves a leaderboard of `total` networks at
// positions 1..total with the server's seek and two-way cursor rules
// (server/controller/points_leaderboard_controller.go pointsLeaderboardPager):
// cursors are "f:<position>" (the page after) and "b:<position>" (the page
// before). It remembers every request.
type pointsLeaderboardWindowServer struct {
	lock     sync.Mutex
	total    int64
	requests []GetPointsLeaderboardArgs
	// answer this cursor with `restart` once
	restartOnce string
}

func (self *pointsLeaderboardWindowServer) handler() http.Handler {
	row := func(pos int64) map[string]any {
		return map[string]any{
			"network_id":         fmt.Sprintf("00000000-0000-0000-0000-%012d", pos),
			"network_name":       fmt.Sprintf("net-%d", pos),
			"emoji_tag":          "🐬",
			"anonymous":          false,
			"total_points":       float64(self.total-pos+1) * 100,
			"blocks_with_points": 1,
			"streak":             1,
			"longest_streak":     1,
			"rank_points":        pos,
			"rank_blocks":        pos,
			"rank_streak":        pos,
			"position":           pos,
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var args GetPointsLeaderboardArgs
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		self.lock.Lock()
		self.requests = append(self.requests, args)
		restart := self.restartOnce != "" && self.restartOnce == args.Cursor
		if restart {
			self.restartOnce = ""
		}
		total := self.total
		self.lock.Unlock()

		result := map[string]any{"total_ranked": total, "latest_epoch": 3, "epoch_metrics_available": true}
		if restart {
			result["rows"] = []any{}
			result["restart"] = true
			json.NewEncoder(w).Encode(result)
			return
		}
		limit := int64(args.Limit)
		rows := []any{}
		var first, last int64
		switch {
		case strings.HasPrefix(args.Cursor, "b:"):
			var before int64
			fmt.Sscanf(args.Cursor, "b:%d", &before)
			first = before - limit
			if first < 1 {
				first = 1
			}
			last = before - 1
		default:
			var after int64
			if strings.HasPrefix(args.Cursor, "f:") {
				fmt.Sscanf(args.Cursor, "f:%d", &after)
			} else if args.SeekRank > 0 {
				seek := args.SeekRank
				if seek > total {
					seek = total
				}
				after = seek - 1
			}
			first = after + 1
			last = after + limit
			if last > total {
				last = total
			}
		}
		for pos := first; pos <= last; pos++ {
			rows = append(rows, row(pos))
		}
		result["rows"] = rows
		if len(rows) > 0 {
			if first > 1 {
				result["prev_cursor"] = fmt.Sprintf("b:%d", first)
			}
			if last < total {
				result["next_cursor"] = fmt.Sprintf("f:%d", last)
			}
		}
		json.NewEncoder(w).Encode(result)
	})
}
