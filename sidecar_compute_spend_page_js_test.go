//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

// The core's answers of what was spent, by model and by agent.
type testComputeSpendPage struct {
	stateLock sync.Mutex
	answers   map[string]string
	left      bool
	asked     []string
}

func (self *testComputeSpendPage) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testComputeSpendPage) spend(ctx context.Context, by string) (*sidecarComputeSpend, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked = append(self.asked, by)
	if answer, ok := self.answers[by]; ok {
		return sidecarComputeSpendOf(answer, nil)
	}
	return nil, errors.New("no answer")
}

func (self *testComputeSpendPage) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

const testComputeSpendPageDays = `"days":["2026-12-07","2026-12-08"],"first_charge_day":"2026-11-20"`

func newTestComputeSpendPage(t *testing.T) (*testComputeSpendPage, *SidecarComputeSpendViewController) {
	t.Helper()
	page := &testComputeSpendPage{answers: map[string]string{
		"model": `{` + testComputeSpendPageDays + `,"lines":[
			{"service":"inference","total":{"amount_nano_usd":9000000000,"count":3},"days":[{"amount_nano_usd":1000000000,"count":1},{"amount_nano_usd":2000000000,"count":1}]},
			{"service":"web_search","total":{"amount_nano_usd":60000000,"count":12,"units":{"searches":12}},"days":[null,{"amount_nano_usd":20000000,"count":4,"units":{"searches":4}}]}]}`,
		"agent": `{` + testComputeSpendPageDays + `,"lines":[]}`,
	}}
	spend := newSidecarComputeSpendViewController(t.Context(), page, defaultSidecarViewSettings())
	t.Cleanup(spend.Close)
	return page, spend
}

// The page opens with the recent days. All since the first charge is in the same
// answer, so choosing it asks for nothing.
func TestSidecarComputeSpendPageShowsTheDaysOrAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		page, spend := newTestComputeSpendPage(t)
		spend.Start()
		synctest.Wait()
		recent := spend.GetSnapshot()
		if recent.Read.State != SidecarReadContent || recent.Window != SidecarComputeWindowRecent || recent.SpendNanoUsd != 3_020_000_000 ||
			recent.SpendDayCount != 2 || recent.FirstChargeDay != "2026-11-20" {
			t.Fatalf("the recent days are %+v, read %+v", recent, recent.Read)
		}
		days := recent.Days.getAll()
		if len(days) != 2 || days[0].AmountNanoUsd != 1_000_000_000 || days[1].Day != "2026-12-08" || days[1].AmountNanoUsd != 2_020_000_000 {
			t.Errorf("the bars are %+v", days)
		}
		spend.SetWindow("a year")
		spend.SetWindow(SidecarComputeWindowAll)
		synctest.Wait()
		all := spend.GetSnapshot()
		if all.Window != SidecarComputeWindowAll || all.SpendNanoUsd != 9_060_000_000 || all.Services.Len() != 3 {
			t.Errorf("all is %+v", all)
		}
		slices.Sort(page.asked)
		if !slices.Equal(page.asked, []string{"agent", "model"}) {
			t.Errorf("it asked for %v", page.asked)
		}
	})
}

// A read that failed says so, and Retry reads both again. The agents' failure hides
// nothing of the rest.
func TestSidecarComputeSpendPageSaysWhatWasNotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		page, spend := newTestComputeSpendPage(t)
		model, agent := page.answers["model"], page.answers["agent"]
		page.set(func() { clear(page.answers) })
		spend.Start()
		synctest.Wait()
		if snapshot := spend.GetSnapshot(); snapshot.Read.State != SidecarReadFailed || !snapshot.Read.CanRetry || snapshot.AgentRead.State != SidecarReadFailed {
			t.Fatalf("read %+v, the agents %+v", snapshot.Read, snapshot.AgentRead)
		}
		page.set(func() { page.answers["model"] = model })
		spend.Refresh()
		synctest.Wait()
		if snapshot := spend.GetSnapshot(); snapshot.Read.State != SidecarReadContent || snapshot.AgentRead.State != SidecarReadFailed {
			t.Errorf("read %+v, the agents %+v", snapshot.Read, snapshot.AgentRead)
		}
		page.set(func() { page.answers["agent"] = agent })
		spend.Refresh()
		synctest.Wait()
		if snapshot := spend.GetSnapshot(); snapshot.AgentRead.State != SidecarReadEmpty && snapshot.AgentRead.State != SidecarReadContent {
			t.Errorf("the agents %+v", snapshot.AgentRead)
		}
	})
}

// Whoever signs out takes the amounts along.
func TestSidecarComputeSpendPageEndsWithItsMember(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		page, spend := newTestComputeSpendPage(t)
		spend.Start()
		synctest.Wait()
		page.set(func() { page.left = true })
		if snapshot := spend.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.SpendNanoUsd != 0 || snapshot.Days.Len() != 0 {
			t.Errorf("after the sign-out %+v, read %+v", snapshot, snapshot.Read)
		}
	})
}
