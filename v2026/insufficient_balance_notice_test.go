package sdk

// insufficient_balance_notice_test.go -- the quiet time of the out of data
// notice (insufficient_balance_notice.go). The rule replays
// js/test/insufficient_balance_notice_vectors.json, which
// js/test/insufficient_balance_notice.test.ts replays too.

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

type insufficientBalanceNoticeVectors struct {
	QuietTimeMillis int64 `json:"quiet_time_ms"`
	Vectors         []*struct {
		Name       string `json:"name"`
		RemoveTime *int64 `json:"remove_time"`
		Now        int64  `json:"now"`
		Alerts     bool   `json:"alerts"`
	} `json:"vectors"`
}

func loadInsufficientBalanceNoticeVectors(t *testing.T) *insufficientBalanceNoticeVectors {
	t.Helper()
	data, err := os.ReadFile("js/test/insufficient_balance_notice_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := &insufficientBalanceNoticeVectors{}
	if err := json.Unmarshal(data, vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Vectors) == 0 {
		t.Fatal("the vectors are empty")
	}
	return vectors
}

// The TypeScript twin reads the same quiet time.
func TestInsufficientBalanceNoticeQuietTimeDefault(t *testing.T) {
	vectors := loadInsufficientBalanceNoticeVectors(t)
	quietTime := defaultInsufficientBalanceNoticeSettings().QuietTime
	if quietTime != 10*time.Minute || quietTime != time.Duration(vectors.QuietTimeMillis)*time.Millisecond {
		t.Fatalf("quiet time %s, vectors %d ms, want 10m in both", quietTime, vectors.QuietTimeMillis)
	}
}

// Each vector is a notice that goes up, after one that went away or none.
func TestInsufficientBalanceNoticeVectors(t *testing.T) {
	for _, vector := range loadInsufficientBalanceNoticeVectors(t).Vectors {
		quietTime := newInsufficientBalanceNoticeQuietTimeWithSettings(defaultInsufficientBalanceNoticeSettings())
		if vector.RemoveTime != nil {
			removeTime := time.UnixMilli(*vector.RemoveTime)
			quietTime.post(removeTime.Add(-time.Hour))
			quietTime.remove(removeTime)
		}
		if alerts := quietTime.post(time.UnixMilli(vector.Now)); alerts != vector.Alerts {
			t.Errorf("%s: alerts %t, want %t", vector.Name, alerts, vector.Alerts)
		}
	}
}

// A balance that runs dry comes and goes: only the first notice alerts, and each
// return within the quiet time of the last one going away is quiet, however
// long that goes on. Once the notice stays away for the quiet time, the next one
// alerts.
func TestInsufficientBalanceNoticeComesBackQuietly(t *testing.T) {
	quietTime := newInsufficientBalanceNoticeQuietTimeWithSettings(defaultInsufficientBalanceNoticeSettings())
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	if !quietTime.post(base) {
		t.Fatal("the first notice did not alert")
	}
	for i := range 10 {
		at := base.Add(time.Duration(i) * 8 * time.Minute)
		quietTime.remove(at.Add(time.Minute))
		if quietTime.post(at.Add(8 * time.Minute)) {
			t.Fatalf("return %d, 7 minutes after the notice went away, alerted", i+1)
		}
	}
	end := base.Add(80 * time.Minute)
	quietTime.remove(end)
	if !quietTime.post(end.Add(10 * time.Minute)) {
		t.Fatal("a notice 10 minutes after the last one went away did not alert")
	}
}

// Sleep is time since the notice went away. Go's monotonic clock stops in a
// phone's sleep: a notice that went away before an 8 hour night and comes back a
// minute after waking alerts.
func TestInsufficientBalanceNoticeSleepCountsAsTime(t *testing.T) {
	quietTime := newInsufficientBalanceNoticeQuietTimeWithSettings(defaultInsufficientBalanceNoticeSettings())
	base := time.Now()
	quietTime.post(base)
	quietTime.remove(base)
	if !quietTime.post(testSleptReading(t, base, time.Minute, 8*time.Hour)) {
		t.Fatal("a notice back a minute after waking from 8 hours of sleep was quiet")
	}
}

// Only a notice that showed starts a quiet time, and a notice that shows does
// not alert again.
func TestInsufficientBalanceNoticeQuietTimeFollowsTheNotice(t *testing.T) {
	quietTime := newInsufficientBalanceNoticeQuietTimeWithSettings(defaultInsufficientBalanceNoticeSettings())
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	quietTime.remove(base)
	if !quietTime.post(base.Add(time.Minute)) {
		t.Fatal("a remove with no notice up made the next notice quiet")
	}
	if quietTime.post(base.Add(2 * time.Minute)) {
		t.Fatal("a notice that shows alerted again")
	}
}

// A non-positive quiet time turns it off.
func TestInsufficientBalanceNoticeQuietTimeOff(t *testing.T) {
	settings := defaultInsufficientBalanceNoticeSettings()
	settings.QuietTime = 0
	quietTime := newInsufficientBalanceNoticeQuietTimeWithSettings(settings)
	base := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	quietTime.post(base)
	quietTime.remove(base)
	if !quietTime.post(base) {
		t.Fatal("with the quiet time off, a notice back at once was quiet")
	}
}

// The exported calls the apps make, on the real clock.
func TestInsufficientBalanceNoticeQuietTimeExported(t *testing.T) {
	quietTime := NewInsufficientBalanceNoticeQuietTime()
	if !quietTime.Post() {
		t.Fatal("the first notice did not alert")
	}
	quietTime.Remove()
	if quietTime.Post() {
		t.Fatal("a notice back at once alerted")
	}
}
