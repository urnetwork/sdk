//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tiers_snapshot.go -- what the page "Who can read your work" draws,
// and the ids of the privacy tiers, which every screen with a model, a provider or
// an enclave names on its rows.

import (
	"github.com/urnetwork/sidecar"
)

// The id of a tier as the core says it, "" for none or for one that this version
// does not know.
func sidecarModelTierIdOf(tier sidecar.ModelTier) string {
	if tier.Valid() {
		return string(tier)
	}
	return ""
}

// The less private of two tiers by their ids. With one that nothing says there is
// no pill: half a pair does not speak for it.
func sidecarModelTierLower(tierId string, otherId string) string {
	if tierId == "" || otherId == "" {
		return ""
	}
	return string(sidecar.ModelTier(tierId).Lower(sidecar.ModelTier(otherId)))
}

// Why a tier's switch can't be changed (SidecarModelTierRow.LockId).
const (
	SidecarModelTierLockNone = ""
	// an admin turned the tier off for the network: LockByName and LockMillis
	SidecarModelTierLockNetwork = "network"
	// it is the only one left on
	SidecarModelTierLockLast = "last_on"
)

// What a company of a tier is (SidecarModelTierCompanyRow.KindId).
const (
	SidecarModelTierCompanyModel   = "model"
	SidecarModelTierCompanyEnclave = "enclave"
	SidecarModelTierCompanySearch  = "search"
	// a plan of the person's own with it
	SidecarModelTierCompanyPlan = "plan"
	// a harness of the person's own that takes tasks
	SidecarModelTierCompanyHarness = "harness"
	// the models that run on the person's own devices
	SidecarModelTierCompanyOwnDevice = "own_device"
	// the person's own provider keys, whichever company each is of
	SidecarModelTierCompanyKey = "key"
	// an enclave in the person's own account with it
	SidecarModelTierCompanyOwnCloud = "own_cloud"
)

// Why a company of a tier that is on isn't used (SidecarModelTierCompanyRow.OffId).
const (
	SidecarModelTierCompanyOffNone = ""
	// who holds its machines isn't known, and nothing shows yet that this network may
	// use such machines: it may be billed in the EEA or the UK
	SidecarModelTierCompanyOffRegion = "region"
)

// The acts an error is of (SidecarModelTiersSnapshot.ErrorAct).
const (
	SidecarModelTiersActAccept = "accept"
	SidecarModelTiersActSet    = "set"
)

// One company of a tier. Immutable.
type SidecarModelTierCompanyRow struct {
	// OpenCompany's
	Key string `json:"key"`
	// as the signed policy names it
	Name string `json:"name"`
	// a SidecarModelTierCompany* value
	KindId string `json:"kind_id"`
	// it joined the tier since the person last had the page open
	IsNew bool `json:"is_new"`
	// a SidecarModelTierCompanyOff* value
	OffId   string `json:"off_id"`
	CanOpen bool   `json:"can_open"`
}

type SidecarModelTierCompanyRowList struct {
	exportedList[*SidecarModelTierCompanyRow]
}

func NewSidecarModelTierCompanyRowList() *SidecarModelTierCompanyRowList {
	return &SidecarModelTierCompanyRowList{exportedList: *newExportedList[*SidecarModelTierCompanyRow]()}
}

// One tier with its switch. Immutable.
type SidecarModelTierRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarModelTier* value
	TierId string `json:"tier_id"`
	// what the tier means, whole, as the signed policy says it in Locale
	Text string `json:"text"`
	// it may be used: the person has it on, and so has the network
	On        bool `json:"on"`
	CanChange bool `json:"can_change"`
	// the person's change of it is being saved
	Changing bool `json:"changing"`
	// a SidecarModelTierLock* value, and for the network's who set it, "" for not
	// known, and when, 0 for not known
	LockId     string                          `json:"lock_id"`
	LockByName string                          `json:"lock_by_name"`
	LockMillis int64                           `json:"lock_millis"`
	Companies  *SidecarModelTierCompanyRowList `json:"companies"`
}

type SidecarModelTierRowList struct {
	exportedList[*SidecarModelTierRow]
}

func NewSidecarModelTierRowList() *SidecarModelTierRowList {
	return &SidecarModelTierRowList{exportedList: *newExportedList[*SidecarModelTierRow]()}
}

// The company that is open, with its whole disclosure.
type SidecarModelTierCompanyPage struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	KindId string `json:"kind_id"`
	TierId string `json:"tier_id"`
	// nil until it is read, which Read tells of. It asks nothing here: the page is
	// what is accepted
	Read *SidecarReadState      `json:"read"`
	Text *SidecarDisclosureText `json:"text"`
}

// The page as it is now. Immutable.
type SidecarModelTiersSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// all three, in order, none before they were read
	Tiers *SidecarModelTierRowList `json:"tiers"`
	// how many are off, for the person or by the network
	TiersOffCount int `json:"tiers_off_count"`
	// the page's title, and what a model may read, below the tiers, as the signed
	// policy says them
	Title string `json:"title"`
	Note  string `json:"note"`
	// the language of the page's texts
	Locale string `json:"locale"`

	// Accept names it. It rises when the texts change
	TextVersion int64 `json:"text_version"`
	// the page as it stands is accepted, here or on another device: a page that was
	// opened over an act closes
	Accepted bool `json:"accepted"`
	// it waits for the person's Continue, and this device can take it
	CanAccept bool `json:"can_accept"`
	Accepting bool `json:"accepting"`
	// the texts are others than those the person accepted or was reading: say so
	Changed bool `json:"changed"`

	// the company that is open, nil for none
	Company *SidecarModelTierCompanyPage `json:"company"`

	// the last act that was not done, and a SidecarModelError* value
	ErrorAct string `json:"error_act"`
	ErrorId  string `json:"error_id"`
}

// The page now. From memory, on any thread.
func (self *SidecarModelTiersViewController) GetSnapshot() *SidecarModelTiersSnapshot {
	return self.GetSnapshotSince(0)
}

// The same: nothing here is long enough to send in parts.
func (self *SidecarModelTiersViewController) GetSnapshotSince(heldVersion int64) *SidecarModelTiersSnapshot {
	state, version, _ := self.since(heldVersion)
	return state.snapshot(version)
}

func (self *sidecarModelTiersState) snapshot(version int64) *SidecarModelTiersSnapshot {
	snapshot := &SidecarModelTiersSnapshot{
		Version: version, Read: self.read.snapshot(), Tiers: NewSidecarModelTierRowList(), TextVersion: self.textVersion,
		Changed: self.changed, Accepting: self.accepting, ErrorAct: self.errorAct, ErrorId: self.errorId,
	}
	page := self.page
	if page == nil {
		return snapshot
	}
	snapshot.Tiers.addAll(self.rows...)
	for _, row := range self.rows {
		if !row.On {
			snapshot.TiersOffCount += 1
		}
	}
	snapshot.Title, snapshot.Note, snapshot.Locale = sidecarShownText(page.Title), sidecarShownText(page.Note), page.Text.Locale
	snapshot.Accepted = page.Accepted
	snapshot.CanAccept = page.CanAccept && !page.Accepted && !self.accepting
	if company := self.company; company != nil {
		snapshot.Company = &SidecarModelTierCompanyPage{
			Key: company.row.Key, Name: company.row.Name, KindId: company.row.KindId, TierId: company.tierId, Read: company.read.snapshot(), Text: company.text,
		}
	}
	return snapshot
}

// The rows of the tiers from what is held, without their versions.
func (self *sidecarModelTiersState) tierRows() []*SidecarModelTierRow {
	rows := []*SidecarModelTierRow{}
	if self.page == nil {
		return rows
	}
	onCount := 0
	for _, tier := range self.page.Tiers {
		if self.on(tier) {
			onCount += 1
		}
	}
	for _, tier := range self.page.Tiers {
		id := string(tier.Tier)
		_, changing := self.changing[tier.Tier]
		row := &SidecarModelTierRow{
			Key: id, TierId: id, Text: sidecarShownText(tier.Text), On: self.on(tier), Changing: changing,
			Companies: NewSidecarModelTierCompanyRowList(),
		}
		switch {
		case tier.NetworkOff:
			row.LockId, row.LockByName, row.LockMillis = SidecarModelTierLockNetwork, sidecarShownText(tier.NetworkOffBy), max(tier.NetworkOffAtMs, 0)
		case row.On && onCount == 1:
			row.LockId = SidecarModelTierLockLast
		}
		row.CanChange = self.page.CanSet && row.LockId == SidecarModelTierLockNone
		for _, company := range tier.Companies {
			row.Companies.Add(self.companyRow(tier, company))
		}
		rows = append(rows, row)
	}
	return rows
}

func (self *sidecarModelTiersState) companyRow(tier *sidecar.ModelTierState, company *sidecar.ModelTierCompany) *SidecarModelTierCompanyRow {
	row := &SidecarModelTierCompanyRow{
		// a company may do more than one thing, and in more than one tier
		Key: string(tier.Tier) + "\n" + company.Kind + "\n" + company.DisclosureId, Name: sidecarShownText(company.Name), KindId: company.Kind,
		IsNew: self.news[company.DisclosureId], CanOpen: true,
	}
	if company.OffRule != "" {
		row.OffId = SidecarModelTierCompanyOffRegion
	}
	return row
}
