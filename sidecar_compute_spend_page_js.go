//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_compute_spend_page_js.go -- where the network's credits went, on ur.io's
// Compute balance (DESIGN-UI T7). The service says it by model and by agent to a
// device that was let in and to no one else, so the core of the page's Worker
// reads it. The balance beside it is read with the person's own sign-in
// (sidecar_compute_view_source_api.go), which a browser that isn't set up has too.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type SidecarComputeSpendListener interface {
	// The snapshot changed. Called on a Go thread.
	ComputeSpendChanged()
}

type sidecarComputeSpendSource interface {
	sidecarViewMember
	// by is model or agent.
	spend(ctx context.Context, by string) (*sidecarComputeSpend, error)
}

type sidecarComputeSpendState struct {
	window     string
	modelRead  sidecarRead
	modelSpend *sidecarComputeSpend
	agentRead  sidecarRead
	agentSpend *sidecarComputeSpend
}

// What was spent, by its window. It is safe for concurrent use.
type SidecarComputeSpendViewController struct {
	*sidecarView[sidecarComputeSpendState]

	models sidecarReader[sidecarComputeSpendState, *sidecarComputeSpend]
	agents sidecarReader[sidecarComputeSpendState, *sidecarComputeSpend]
}

// Opens the spending of the network that this browser was let into.
func (self *Sidecar) OpenComputeSpendViewController() *SidecarComputeSpendViewController {
	return newSidecarComputeSpendViewController(self.ctx, newSidecarComputeSpendPageSource(self), defaultSidecarViewSettings())
}

func newSidecarComputeSpendViewController(ctx context.Context, source sidecarComputeSpendSource, settings *sidecarViewSettings) *SidecarComputeSpendViewController {
	self := &SidecarComputeSpendViewController{}
	self.sidecarView = newSidecarView(ctx, settings, sidecarComputeSpendState{
		window: SidecarComputeWindowRecent,
	}, sidecarViewHooks[sidecarComputeSpendState]{
		member: source,
		left: func(state *sidecarComputeSpendState) {
			state.modelRead.hidden, state.modelSpend = SidecarReadNotAllowed, nil
			state.agentRead.hidden, state.agentSpend = SidecarReadNotAllowed, nil
		},
		start: func() { self.read(false) },
	})
	readerOf := func(
		by string,
		readOf func(state *sidecarComputeSpendState) *sidecarRead,
		spendOf func(state *sidecarComputeSpendState) **sidecarComputeSpend,
	) sidecarReader[sidecarComputeSpendState, *sidecarComputeSpend] {
		return sidecarReader[sidecarComputeSpendState, *sidecarComputeSpend]{
			view:   self.sidecarView,
			readOf: readOf,
			read: func(ctx context.Context) (*sidecarComputeSpend, error) {
				return source.spend(ctx, by)
			},
			set: func(state *sidecarComputeSpendState, spend *sidecarComputeSpend) bool {
				*spendOf(state) = spend
				return spend.firstChargeDay == "" && len(spend.lines) == 0
			},
		}
	}
	self.models = readerOf("model",
		func(state *sidecarComputeSpendState) *sidecarRead { return &state.modelRead },
		func(state *sidecarComputeSpendState) **sidecarComputeSpend { return &state.modelSpend })
	self.agents = readerOf("agent",
		func(state *sidecarComputeSpendState) *sidecarRead { return &state.agentRead },
		func(state *sidecarComputeSpendState) **sidecarComputeSpend { return &state.agentSpend })
	return self
}

func (self *SidecarComputeSpendViewController) AddListener(listener SidecarComputeSpendListener) Sub {
	return self.listen(listener.ComputeSpendChanged)
}

func (self *SidecarComputeSpendViewController) read(asked bool) {
	self.models.ask(asked)
	self.agents.ask(asked)
}

// Reads it again, for the person's Retry, and once the page's balance moved.
func (self *SidecarComputeSpendViewController) Refresh() {
	self.do(func() { self.read(true) })
}

// Shows the recent days, or all since the first charge (SidecarComputeWindow*).
// Both are in the answer already.
func (self *SidecarComputeSpendViewController) SetWindow(window string) {
	self.do(func() {
		if window != SidecarComputeWindowRecent && window != SidecarComputeWindowAll {
			return
		}
		self.change(func(state *sidecarComputeSpendState) { state.window = window })
	})
}

// The spending at one moment, with the names that SidecarComputeViewSnapshot has
// for it. Money is in nano-USD. Immutable.
type SidecarComputeSpendSnapshot struct {
	// Rises at every change, and is never 0.
	Version int64 `json:"version"`

	// The read of the totals, the days, the services and the models.
	Read *SidecarReadState `json:"read"`
	// SidecarComputeWindow*
	Window        string `json:"window"`
	SpendDayCount int    `json:"spend_day_count"`
	// The UTC day the totals run from, YYYY-MM-DD, "" before any charge.
	FirstChargeDay       string                        `json:"first_charge_day"`
	SpendNanoUsd         int64                         `json:"spend_nano_usd"`
	SpendRefundedNanoUsd int64                         `json:"spend_refunded_nano_usd"`
	SavedNanoUsd         int64                         `json:"saved_nano_usd"`
	Days                 *SidecarComputeSpendDayList   `json:"days"`
	Services             *SidecarComputeServiceRowList `json:"services"`
	Models               *SidecarComputeSpendRowList   `json:"models"`

	AgentRead *SidecarReadState           `json:"agent_read"`
	Agents    *SidecarComputeSpendRowList `json:"agents"`
	// The agents' amounts are of the recent days, also in the other window.
	AgentsRecentOnly bool `json:"agents_recent_only"`
}

func (self *SidecarComputeSpendViewController) GetSnapshot() *SidecarComputeSpendSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version)
}

func (self *sidecarComputeSpendState) snapshot(version int64) *SidecarComputeSpendSnapshot {
	snapshot := &SidecarComputeSpendSnapshot{
		Version: version, Read: self.modelRead.snapshot(), Window: self.window,
		Days: NewSidecarComputeSpendDayList(), Services: NewSidecarComputeServiceRowList(), Models: NewSidecarComputeSpendRowList(),
		AgentRead: self.agentRead.snapshot(), Agents: NewSidecarComputeSpendRowList(),
	}
	if spend := self.modelSpend; spend != nil {
		figures := spend.figures(self.window)
		snapshot.SpendNanoUsd, snapshot.SpendRefundedNanoUsd = figures.amountNanoUsd, figures.refundedNanoUsd
		snapshot.SpendDayCount = len(spend.days)
		snapshot.FirstChargeDay = spend.firstChargeDay
		if self.window == SidecarComputeWindowRecent {
			snapshot.SavedNanoUsd = spend.savedNanoUsd
		}
		spend.addTo(snapshot.Days, snapshot.Services, snapshot.Models, self.window)
	}
	if spend := self.agentSpend; spend != nil {
		snapshot.Agents.addRows(spend.lines, self.window)
		snapshot.AgentsRecentOnly = self.window == SidecarComputeWindowAll && spend.recentOnly()
	}
	return snapshot
}

type sidecarComputeSpendPageSource struct {
	sidecarViewMember
	owner *Sidecar
}

func newSidecarComputeSpendPageSource(owner *Sidecar) *sidecarComputeSpendPageSource {
	return &sidecarComputeSpendPageSource{sidecarViewMember: newSidecarViewMember(owner, nil), owner: owner}
}

func (self *sidecarComputeSpendPageSource) spend(ctx context.Context, by string) (*sidecarComputeSpend, error) {
	client, err := self.owner.pageComputeClient()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	word, err := client.SpendRecentJSON(ctx, sidecar.ComputeSpendBy(by))
	return sidecarComputeSpendOf(word, err)
}

// The compute client of the page's own core.
func (self *Sidecar) pageComputeClient() (*sidecar.ComputeClient, error) {
	core, _ := self.viewBackends()
	if core == nil {
		return nil, errSidecarComputeNoCore
	}
	return core.ComputeClient()
}
