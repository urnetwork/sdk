//go:build sidecar_alone

package alone

// balance_test.go -- the compute balance under the transfer balance (owner decisions 1424 and 1426), as the person sees it:
// the bar in the apps and `ur compute status`. And the hour of storage that the server charges.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

type balance struct {
	app *App
	// nil for ur
	page *View
	// what was used counts for this journey
	spending bool
	// what ur's person read last among the charges, and how the balance stood then
	used           float64
	usedAt         time.Time
	usedForBalance float64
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

// A balance of which the journey needs what was used, too.
func (self *App) OpenSpentBalance() *balance {
	self.t.Helper()
	made := self.OpenBalance()
	made.spending = true
	return made
}

// ur's figures under the names of the bar's. It has no widths. The period is in ur's own answer where the server knows whose device
// it is. On a network that keeps its files itself, what is set aside is what is held, and what was used is the person's to
// read among the charges.
func (self *balance) ofUr() Snapshot {
	self.app.t.Helper()
	status, shown := Snapshot{}, self.app.Ur("compute", "status", "--json")
	if err := json.Unmarshal([]byte(shown), &status); err != nil {
		self.app.t.Fatalf("ur compute status: %v: %s", err, shown)
	}
	status["shown"] = true
	status["storage_shown"] = 0 < status.Number("storage.included_byte_count")
	status["storage_included_byte_count"] = status.Number("storage.included_byte_count")
	status["storage_used_byte_count"] = status.Number("storage.held_byte_count")
	if status.at("period") != nil {
		status["used_nano_usd"], status["set_aside_nano_usd"] = status.Number("period.used_nano_usd"), status.Number("period.set_aside_nano_usd")
		return status
	}
	status["set_aside_nano_usd"] = status.Number("held_nano_usd")
	if self.spending {
		status["used_nano_usd"] = self.usedOfUr(status.Number("balance_nano_usd"))
	}
	return status
}

// The sum of the network's charges, as ur's person reads them. The server takes a few sign-ins a minute, so they are read again
// where the balance moved since, or a while later, and 20 seconds apart at least.
func (self *balance) usedOfUr(balance float64) float64 {
	self.app.t.Helper()
	if since := time.Since(self.usedAt); !self.usedAt.IsZero() && (since < 20*time.Second || since < time.Minute && balance == self.usedForBalance) {
		return self.used
	}
	self.used = 0
	for _, row := range self.app.urCharges(self.app.urReadsSpend("compute", "charges", "--json")) {
		self.used += row.Number("charge.amount_nano_usd")
	}
	self.usedAt, self.usedForBalance = time.Now(), balance
	return self.used
}

// The rows of `ur compute charges --json`, which stand behind the sign-in on the same screen.
func (self *App) urCharges(shown string) []Snapshot {
	self.t.Helper()
	view := Snapshot{}
	_, listed, _ := strings.Cut("\n"+shown, "\n{")
	if err := json.NewDecoder(strings.NewReader("{" + listed)).Decode(&view); err != nil {
		self.t.Fatalf("ur compute charges: %v: %s", err, shown)
	}
	return view.List("charges")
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
				// a balance of nothing is read too
				return slices.Contains([]string{"content", "empty"}, page.Text("read.state")) && !page.Bool("read.refreshing")
			})
		}
		if is(last) {
			return last
		}
	}
	self.app.t.Fatalf("%s waited for %s in the balance, still at %s", self.app.Name, what, last)
	return nil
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
