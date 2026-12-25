//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tiers_view_controller.go -- the page "Who can read your work"
// (DESIGN-THIRD-PASS entry 6): the three privacy tiers as the signed policy has
// them, the companies of each, and a switch for each. It is shown once before
// anything of the person's leaves their devices for a model, a provider or an
// enclave, where Accept is the permission for all of them, and again from
// Settings > Models.
//
// The core decides everything here: the tier of a company, whether the page was
// accepted, what the network turned off and what may be used where the network is
// billed. The page shows what it says and never fills a gap in it.
//
// Accept names the texts that were shown. When the policy changes them under the
// person, the new ones show, TextVersion rises, and a tap meant for the old ones
// does nothing. A switch that was changed first is saved first: a run that waits
// for the page must not start with a tier that the person just turned off.

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

type SidecarModelTiersViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ModelTiersViewChanged()
}

// Where the page is read and changed.
type sidecarModelTiersSource interface {
	sidecarViewMember
	page(ctx context.Context) (*sidecar.ModelTiersPage, error)
	// Sets which tiers the person has on, all of them at once.
	set(ctx context.Context, change *sidecar.InferModelsChange) error
	// The person accepts the page's texts as they were shown.
	accept(ctx context.Context, shown *sidecar.ComputeDisclosureView) error
	// The person has the page open, which ends its marks of what is new.
	opened(ctx context.Context, shown *sidecar.ComputeDisclosureView) error
	// A company's whole disclosure.
	disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error)
	// changed is called when the policy, an acknowledgment or the settings did.
	listen(changed func()) Sub
}

// What the core said of the tiers does not hold together, so nothing of it is
// shown: a tier that is missing must not look like one that is off.
var errSidecarModelTiers = errors.New("models: the privacy tiers are incomplete")

// The company that is open. Immutable.
type sidecarModelTierCompany struct {
	tierId       string
	row          *SidecarModelTierCompanyRow
	disclosureId string
	read         sidecarRead
	text         *SidecarDisclosureText
}

type sidecarModelTiersState struct {
	read sidecarRead
	page *sidecar.ModelTiersPage
	rows []*SidecarModelTierRow
	// what the person set and is not saved yet, or not read back
	changing map[sidecar.ModelTier]bool
	// the companies that were new when the page opened: their marks stay while it
	// is open, though opening it ended them
	news map[string]bool

	textVersion int64
	changed     bool
	accepting   bool

	company *sidecarModelTierCompany

	errorAct string
	errorId  string
}

// Whether a tier may be used, as the person set it last.
func (self *sidecarModelTiersState) on(tier *sidecar.ModelTierState) bool {
	if tier.NetworkOff {
		return false
	}
	if on, changing := self.changing[tier.Tier]; changing {
		return on
	}
	return tier.On
}

func (self *sidecarModelTiersState) clearError() {
	self.errorAct, self.errorId = "", ""
}

// The page of the privacy tiers. It is safe for concurrent use.
type SidecarModelTiersViewController struct {
	*sidecarView[sidecarModelTiersState]

	source sidecarModelTiersSource

	// the rest is the view's goroutine's
	reader     sidecarReader[sidecarModelTiersState, *sidecar.ModelTiersPage]
	rowVersion int64
	// the changes of the switches and the acceptance, one after another
	sends sidecarViewSends
	// changes that are out
	sendCount int
	// the texts whose acceptance waits for the changes before it, by their
	// TextVersion, 0 for none
	acceptNext int64
	opens      sidecarViewSends
	// the core was told that the page is open, since it was
	told      bool
	companies sidecarViewAsks
}

// Opens the page, with its texts in locale, the app's language as a tag ("pt-BR").
func (self *Sidecar) OpenModelTiersViewController(api *Api, locale string) *SidecarModelTiersViewController {
	return newSidecarModelTiersViewController(self.ctx, newSidecarModelTiersSource(self, api, locale), defaultSidecarViewSettings())
}

func newSidecarModelTiersViewController(ctx context.Context, source sidecarModelTiersSource, settings *sidecarViewSettings) *SidecarModelTiersViewController {
	self := &SidecarModelTiersViewController{source: source}
	self.sidecarView = newSidecarView(ctx, settings, sidecarModelTiersState{}, sidecarViewHooks[sidecarModelTiersState]{
		member: source,
		left: func(state *sidecarModelTiersState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop: func() {
			// the marks were seen
			self.told = false
			self.change(func(state *sidecarModelTiersState) {
				state.news = nil
			})
		},
	})
	self.reader = sidecarReader[sidecarModelTiersState, *sidecar.ModelTiersPage]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelTiersState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecar.ModelTiersPage, error) {
			page, err := source.page(ctx)
			if err != nil {
				return nil, err
			}
			return page, sidecarCheckModelTiers(page)
		},
		set: func(state *sidecarModelTiersState, page *sidecar.ModelTiersPage) bool {
			state.follow(page)
			return false
		},
		done: func(err error) {
			self.show()
			if err == nil {
				self.tell()
			}
		},
	}
	return self
}

// Checks the page as the core or its daemon gave it: each tier once, in the order
// shown, with a text and companies that can be named and opened.
func sidecarCheckModelTiers(page *sidecar.ModelTiersPage) error {
	tiers := sidecar.ModelTiersAll()
	if page == nil || page.Text == nil || page.Text.Id != sidecar.ComputeDisclosureIdModelTiers || page.Text.Version == 0 || page.Text.Locale == "" ||
		page.Title == "" || page.Note == "" || len(page.Tiers) != len(tiers) {
		return errSidecarModelTiers
	}
	for i, tier := range page.Tiers {
		if tier == nil || tier.Tier != tiers[i] || tier.Text == "" {
			return errSidecarModelTiers
		}
		for _, company := range tier.Companies {
			if company == nil || company.DisclosureId == "" || company.Name == "" && company.Kind != SidecarModelTierCompanyOwnDevice && company.Kind != SidecarModelTierCompanyKey {
				return errSidecarModelTiers
			}
		}
	}
	return nil
}

// The page with the person's switches as they are saved now.
func sidecarModelTiersWith(page *sidecar.ModelTiersPage, saved map[sidecar.ModelTier]bool) *sidecar.ModelTiersPage {
	next := *page
	next.Tiers = slices.Clone(page.Tiers)
	for i, tier := range next.Tiers {
		if on, isSaved := saved[tier.Tier]; isSaved {
			changed := *tier
			changed.On = on
			next.Tiers[i] = &changed
		}
	}
	return &next
}

// Whether two pages say the same to the person: what they accept, whichever
// companies joined or left since.
func sidecarSameModelTiersText(page *sidecar.ModelTiersPage, other *sidecar.ModelTiersPage) bool {
	same := page.Text.Version == other.Text.Version && page.Text.Revision == other.Text.Revision && page.Text.Locale == other.Text.Locale &&
		page.Title == other.Title && page.Note == other.Note
	for i, tier := range page.Tiers {
		same = same && tier.Text == other.Tiers[i].Text
	}
	return same
}

// Takes a page that was read.
func (self *sidecarModelTiersState) follow(page *sidecar.ModelTiersPage) {
	switch {
	case self.page == nil:
		self.textVersion += 1
		// an earlier page was accepted, and says less now
		self.changed = !page.Accepted && 0 < page.Text.Acknowledged
	case !sidecarSameModelTiersText(self.page, page):
		self.textVersion += 1
		self.changed = !page.Accepted
	}
	if page.Accepted {
		self.changed = false
	}
	self.page = page
	news := maps.Clone(self.news)
	for _, tier := range page.Tiers {
		for _, company := range tier.Companies {
			if company.New {
				if news == nil {
					news = map[string]bool{}
				}
				news[company.DisclosureId] = true
			}
		}
	}
	self.news = news
}

func (self *SidecarModelTiersViewController) AddListener(listener SidecarModelTiersViewListener) Sub {
	return self.listen(listener.ModelTiersViewChanged)
}

func (self *SidecarModelTiersViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(func() {
			self.reader.ask(false)
		})
	}))
	self.reader.ask(false)
	if self.current().company != nil {
		self.readCompany()
	}
}

// Makes the rows from what is held. A row that did not change stays the same
// value.
func (self *SidecarModelTiersViewController) show() {
	state := self.current()
	rows := state.tierRows()
	for i, row := range rows {
		index := slices.IndexFunc(state.rows, func(held *SidecarModelTierRow) bool { return held.Key == row.Key })
		if 0 <= index {
			row.Version = state.rows[index].Version
			if reflect.DeepEqual(row, state.rows[index]) {
				rows[i] = state.rows[index]
				continue
			}
		}
		self.rowVersion += 1
		row.Version = self.rowVersion
	}
	self.change(func(state *sidecarModelTiersState) {
		state.rows = rows
	})
}

// Tells the core once that the person has the page open. When it can't be told
// the marks of what is new are there the next time too.
func (self *SidecarModelTiersViewController) tell() {
	page := self.current().page
	if self.told || self.stopped || page == nil || !slices.ContainsFunc(page.Tiers, func(tier *sidecar.ModelTierState) bool {
		return slices.ContainsFunc(tier.Companies, func(company *sidecar.ModelTierCompany) bool { return company.New })
	}) {
		return
	}
	self.told = true
	sidecarViewSend(self.sidecarView, &self.opens, func(ctx context.Context) (bool, error) {
		return true, self.source.opened(ctx, page.Text)
	}, func(bool, error) {})
}

// Reads the page again, for the person's Retry or pull.
func (self *SidecarModelTiersViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		if company := self.current().company; company != nil && company.text == nil {
			self.readCompany()
		}
	})
}

// Takes back what the last act said.
func (self *SidecarModelTiersViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarModelTiersState) {
			state.clearError()
		})
	})
}

// Turns a tier (SidecarModelTier*) on or off for the person, on all their devices.
// It shows at once, and goes back when it was not saved.
func (self *SidecarModelTiersViewController) SetTier(tierId string, on bool) {
	self.do(func() {
		state := self.current()
		index := slices.IndexFunc(state.rows, func(row *SidecarModelTierRow) bool { return row.TierId == tierId })
		if index < 0 || !state.rows[index].CanChange || state.rows[index].On == on || state.accepting {
			return
		}
		tier := sidecar.ModelTier(tierId)
		self.change(func(state *sidecarModelTiersState) {
			state.clearError()
			changing := maps.Clone(state.changing)
			if changing == nil {
				changing = map[sidecar.ModelTier]bool{}
			}
			changing[tier] = on
			state.changing = changing
		})
		self.show()
		self.sendCount += 1
		change := &sidecar.InferModelsChange{Tiers: self.current().chosen()}
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.set(ctx, change)
		}, func(_ bool, err error) {
			self.sendCount -= 1
			self.change(func(state *sidecarModelTiersState) {
				if err != nil {
					state.errorAct, state.errorId = SidecarModelTiersActSet, sidecarModelErrorOf(err)
				}
				if self.sendCount == 0 {
					if err == nil && state.page != nil {
						// it is so until the page is read again
						state.page = sidecarModelTiersWith(state.page, state.changing)
					}
					if err == nil && state.errorAct == SidecarModelTiersActSet {
						// the last change says every switch, one that wasn't saved before too
						state.clearError()
					}
					state.changing = nil
				}
			})
			self.show()
			if self.sendCount == 0 {
				self.reader.ask(false)
			}
			self.acceptAfter(err)
		})
	})
}

// The tiers the person has on, those that the network turned off as they left
// them: the network's word ends one day, and theirs stands then.
func (self *sidecarModelTiersState) chosen() *[]sidecar.ModelTier {
	chosen := []sidecar.ModelTier{}
	for _, tier := range self.page.Tiers {
		on := tier.On
		if changed, changing := self.changing[tier.Tier]; changing {
			on = changed
		}
		if on {
			chosen = append(chosen, tier.Tier)
		}
	}
	return &chosen
}

// Accepts the page as it was shown, by its TextVersion: the person's permission
// for every tier that is on.
func (self *SidecarModelTiersViewController) Accept(textVersion int64) {
	self.do(func() {
		state := self.current()
		if state.page == nil || !state.page.CanAccept || state.page.Accepted || state.accepting {
			return
		}
		if state.textVersion != textVersion {
			self.change(func(state *sidecarModelTiersState) {
				state.changed = true
			})
			return
		}
		self.change(func(state *sidecarModelTiersState) {
			state.clearError()
			state.accepting = true
		})
		if 0 < self.sendCount {
			self.acceptNext = textVersion
			return
		}
		self.accept()
	})
}

// Goes on with an acceptance that waited for the switches. One that was not saved
// ends it, and so do texts that changed meanwhile: the page shows what is on and
// what it says now, and the person says it again.
func (self *SidecarModelTiersViewController) acceptAfter(err error) {
	if self.acceptNext == 0 || err == nil && 0 < self.sendCount {
		return
	}
	isShown := self.acceptNext == self.current().textVersion
	self.acceptNext = 0
	if err != nil || !isShown {
		self.change(func(state *sidecarModelTiersState) {
			state.accepting = false
		})
		return
	}
	self.accept()
}

func (self *SidecarModelTiersViewController) accept() {
	state := self.current()
	if state.page == nil {
		// the member left meanwhile
		return
	}
	shown, textVersion := state.page.Text, state.textVersion
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, self.source.accept(ctx, shown)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarModelTiersState) {
			state.accepting = false
			switch {
			case errors.Is(err, sidecar.ErrDisclosureChanged):
				state.changed = true
			case err != nil:
				state.errorAct, state.errorId = SidecarModelTiersActAccept, sidecarModelErrorOf(err)
			case state.page != nil && state.textVersion == textVersion:
				page := *state.page
				page.Accepted, page.CanAccept = true, false
				state.page = &page
				state.changed = false
			}
		})
		self.show()
		// one whose answer was lost may have been saved, which the page says
		self.reader.ask(false)
	})
}

// Opens a company (SidecarModelTierCompanyRow.Key) with its whole disclosure.
func (self *SidecarModelTiersViewController) OpenCompany(key string) {
	self.do(func() {
		page := self.current().page
		if page == nil {
			return
		}
		for _, tier := range page.Tiers {
			for _, company := range tier.Companies {
				row := self.current().companyRow(tier, company)
				if row.Key != key || !row.CanOpen {
					continue
				}
				self.change(func(state *sidecarModelTiersState) {
					state.company = &sidecarModelTierCompany{tierId: string(tier.Tier), row: row, disclosureId: company.DisclosureId}
				})
				self.readCompany()
				return
			}
		}
	})
}

func (self *SidecarModelTiersViewController) CloseCompany() {
	self.do(func() {
		self.companies.drop()
		self.change(func(state *sidecarModelTiersState) {
			state.company = nil
		})
	})
}

func (self *SidecarModelTiersViewController) readCompany() {
	key, disclosureId := self.current().company.row.Key, self.current().company.disclosureId
	set := func(set func(company *sidecarModelTierCompany)) {
		self.change(func(state *sidecarModelTiersState) {
			if state.company == nil || state.company.row.Key != key {
				return
			}
			company := *state.company
			set(&company)
			state.company = &company
		})
	}
	set(func(company *sidecarModelTierCompany) {
		company.read.begin(true)
	})
	sidecarViewAsk(self.sidecarView, &self.companies, func(ctx context.Context) (*SidecarDisclosureText, error) {
		return self.source.disclosure(ctx, disclosureId)
	}, func(text *SidecarDisclosureText, err error) {
		set(func(company *sidecarModelTierCompany) {
			if err != nil {
				if company.read.fail(err, time.Time{}) {
					company.text = nil
				}
				return
			}
			company.read.answer(false)
			company.text = text
		})
	})
}
