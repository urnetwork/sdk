//go:build sidecar_alone

package alone

// balance_test.go -- the compute balance under the transfer balance (owner decisions 1424 and 1426), as the person sees it:
// the bar in the apps and `ur compute status`. And the hour of storage that the server charges.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

type balance struct {
	app *App
	// nil for ur
	page *View
}

func (self *App) OpenBalance() *balance {
	self.t.Helper()
	made := &balance{app: self}
	switch self.Name {
	case "ur":
	case "browser":
		made.page = self.Open("ComputeBar")
	default:
		made.page = self.Open("SidecarComputeBar")
	}
	return made
}

// ur's figures under the names of the bar's. It has no widths.
func (self *balance) ofUr() Snapshot {
	self.app.t.Helper()
	status, shown := Snapshot{}, self.app.Ur("compute", "status", "--json")
	if err := json.Unmarshal([]byte(shown), &status); err != nil {
		self.app.t.Fatalf("ur compute status: %v: %s", err, shown)
	}
	status["used_nano_usd"], status["shown"] = status.Number("period.used_nano_usd"), true
	return status
}

// Reads the balance again until it is as is says, as a person pulls the page down.
func (self *balance) Await(what string, is func(now Snapshot) bool) Snapshot {
	self.app.t.Helper()
	last := Snapshot{}
	for end := time.Now().Add(waitTimeout); time.Now().Before(end); time.Sleep(2 * time.Second) {
		if self.page == nil {
			last = self.ofUr()
		} else {
			self.page.Act("Refresh")
			last = self.page.Await("the balance", func(page Snapshot) bool {
				return page.Text("read.state") == "content" && !page.Bool("read.refreshing")
			})
		}
		if is(last) {
			return last
		}
	}
	self.app.t.Fatalf("%s waited for %s in the balance, still at %s", self.app.Name, what, last)
	return nil
}

// The app shows no balance, also after the person pulls the page down. Answers what the network's apps have asked of compute in all.
func (self *balance) requireNone() (asked int) {
	self.app.t.Helper()
	if self.page == nil {
		if shown, err := self.app.ur.enter(self.app.t.Context(), nil, "compute", "status"); err == nil {
			self.app.t.Errorf("ur shows a balance to an account outside the beta: %s", shown)
		}
	} else {
		self.page.Act("Refresh")
		time.Sleep(3 * time.Second)
		if now := self.page.Await("the bar to go", func(page Snapshot) bool { return !page.Bool("shown") }); now.Number("available_nano_usd") != 0 {
			self.app.t.Errorf("%s holds a balance that it doesn't show: %s", self.app.Name, now)
		}
	}
	return len(self.app.world.computeAsked(self.app.t, self.app.NetworkId))
}

// The credits are there, and no more of them a while later.
func (self *balance) requireStays(nanoUsd int64) {
	self.app.t.Helper()
	is := func(now Snapshot) bool { return now.Number("available_nano_usd") == float64(nanoUsd) }
	self.Await(fmt.Sprintf("a balance of %d", nanoUsd), is)
	time.Sleep(3 * time.Second)
	if now := self.Await("the balance a while later", func(Snapshot) bool { return true }); !is(now) {
		self.app.t.Errorf("%s's balance of %d became %s", self.app.Name, nanoUsd, now)
	}
}

func (self *balance) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

// The money adds up to all that was added, and the bar's parts fill it.
func (self *balance) requireWhole(now Snapshot, credited int64) {
	self.app.t.Helper()
	if sum := now.Number("used_nano_usd") + now.Number("set_aside_nano_usd") + now.Number("available_nano_usd"); sum != float64(credited) {
		self.app.t.Errorf("%s's balance of %d adds up to %v: %s", self.app.Name, credited, sum, now)
	}
	if self.page == nil {
		return
	}
	points := 0.0
	for _, part := range []string{"storage_used", "storage_left", "used", "set_aside", "available"} {
		points += now.Number(part + "_points")
	}
	if points != 10_000 {
		self.app.t.Errorf("%s's bar is filled to %v of 10000: %s", self.app.Name, points, now)
	}
}

// What an hour of storage took: what lay above the network's included amount, and its price.
type storageHour struct {
	AboveByteCount int64 `json:"above_byte_count"`
	HourNanoUsd    int64 `json:"hour_nano_usd"`
}

func (self *World) storageHour(t *testing.T, networkId string) *storageHour {
	t.Helper()
	hour := &storageHour{}
	if err := json.Unmarshal([]byte(self.ask(t, "/storage/hour", url.Values{"network_id": {networkId}})), hour); err != nil {
		t.Fatal(err)
	}
	return hour
}

// The network's plan includes byteCount from now on, so that few files are above it.
func (self *World) includeStorage(t *testing.T, networkId string, byteCount int64) {
	t.Helper()
	self.ask(t, "/storage/included", url.Values{"network_id": {networkId}, "byte_count": {fmt.Sprint(byteCount)}})
}

// Words of about byteCount that no compression makes small.
func randomWords(byteCount int) string {
	text := strings.Builder{}
	for text.Len() < byteCount {
		text.WriteString(rand.Text())
		text.WriteByte(' ')
	}
	return text.String()
}
