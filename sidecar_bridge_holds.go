//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_holds.go -- what is on each device of Account › Bridge beside its
// endpoints (DESIGN-UI.md's BR1 and BR2): its harnesses, its running Go apps, and
// for an enclave of this person's what it is, runs on and costs. And New enclave,
// which makes one more on the terms of the last in one tap.
//
// Everything here is an id, a number or somebody's own words. The apps have the
// text.

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// What a row of the list names beside a device's address (SidecarBridgeHold.KindId).
const (
	SidecarBridgeHoldHarness = "harness"
	// a public name
	SidecarBridgeHoldName = "name"
	// the device is an enclave of this person's
	SidecarBridgeHoldEnclave = "enclave"
)

// Where an enclave is (SidecarBridgeDeviceRow.EnclaveStateId,
// SidecarBridgeEnclave.StateId).
const (
	SidecarBridgeEnclaveStarting = "starting"
	SidecarBridgeEnclaveRunning  = "running"
	SidecarBridgeEnclaveStopping = "stopping"
	SidecarBridgeEnclaveStopped  = "stopped"
	SidecarBridgeEnclaveFailed   = "failed"
	// nobody could be asked
	SidecarBridgeEnclaveUnknown = "unknown"
)

// A harness that asks the person something (SidecarBridgeHarness.StatusId, beside
// T2's SidecarHarness* values).
const SidecarBridgeHarnessWaiting = "waiting"

// What a harness's row opens in Bot (SidecarBridgeHarness.OpenId), "" for a row
// that is no button.
const (
	// the session RunId of the agent AgentId at HarnessKey (T1)
	SidecarBridgeOpenRun = "run"
	// the harnesses, at the row HarnessKey (T2)
	SidecarBridgeOpenAgents = "agents"
	// the run AttachedRunId of a connected harness (T19)
	SidecarBridgeOpenAttached = "attached"
	// the list of those (T19)
	SidecarBridgeOpenAttachedRuns = "attached_runs"
	// the sessions of the row, which Sessions has
	SidecarBridgeOpenSessions = "sessions"
)

// Why New enclave opens the form for a new machine instead
// (SidecarBridgeNewEnclave.WhyFormId).
const (
	// the person has made none yet
	SidecarBridgeFormFirst = "first"
	// the price went up
	SidecarBridgeFormPrice = "price"
	// what the seller says of itself changed
	SidecarBridgeFormDisclosure = "disclosure"
	// the seller has no such machine now
	SidecarBridgeFormNoMachine = "no_machine"
	// the balance wouldn't last the day
	SidecarBridgeFormBalance = "balance"
	// the seller's privacy tier is off
	SidecarBridgeFormTier = "tier"
	// the terms couldn't be read
	SidecarBridgeFormUnread = "unread"
)

// Where a tap on New enclave is (SidecarBridgeNewEnclave.StateId), "" for ready.
const (
	// this device asks the person
	SidecarBridgeMakeConfirming = "confirming"
	// another device of the person's is to answer
	SidecarBridgeMakeWaiting = "waiting"
	// see ErrorId
	SidecarBridgeMakeFailed = "failed"
)

// One thing on a device.
type SidecarBridgeHold struct {
	// a SidecarBridgeHold* value
	KindId string `json:"kind_id"`
	// the harness's name or the public name. "" for an enclave, and for the
	// device's own harness
	Text string `json:"text"`
}

type SidecarBridgeHoldList struct {
	exportedList[*SidecarBridgeHold]
}

// One harness of the device whose page is open.
type SidecarBridgeHarness struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// "" for the device's own
	Name string `json:"name"`
	// its session's or its project's name, other people's words
	Text string `json:"text"`
	// SidecarBridgeHarnessWaiting, or a SidecarHarness* status
	StatusId string `json:"status_id"`
	// how many sessions it has, however many agents each has
	AgentCount int `json:"agent_count"`
	// its company's privacy tier, "" for none
	TierId string `json:"tier_id"`
	// a SidecarBridgeOpen* value, with what it names
	OpenId        string `json:"open_id"`
	HarnessKey    string `json:"harness_key"`
	AgentId       string `json:"agent_id"`
	RunId         string `json:"run_id"`
	AttachedRunId string `json:"attached_run_id"`
	// those of a connected harness that has more than one, each a row of its own with its Text; empty otherwise
	Sessions *SidecarBridgeHarnessList `json:"sessions"`
}

type SidecarBridgeHarnessList struct {
	exportedList[*SidecarBridgeHarness]
}

// The enclave that the device whose page is open is.
type SidecarBridgeEnclave struct {
	Id      string `json:"id"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	// a SidecarBridgeEnclave* value
	StateId string `json:"state_id"`
	// why it is stopped or stopping, "" where nothing says it: a SidecarBridgeStop*
	// value. After a hold ended nothing starts it by itself
	StopCause  string `json:"stop_cause"`
	Machine    string `json:"machine"`
	SellerName string `json:"seller_name"`
	ProviderId string `json:"provider_id"`
	// the seller's privacy tier, "" for none, and whether that is off
	TierId  string `json:"tier_id"`
	TierOff bool   `json:"tier_off"`
	// whose machine it is: "cathedral", or "" where the seller's name says it
	HolderId string `json:"holder_id"`
	// 0 for not known
	HourNanoUsd int64 `json:"hour_nano_usd"`
	CanStop     bool  `json:"can_stop"`
	// "", SidecarBridgeStepConfirm, SidecarBridgeStepWorking or
	// SidecarBridgeStepFailed
	StopStepId string `json:"stop_step_id"`
	// It can be deleted, one that failed or was stopped too, and what is asked first:
	// the same values. One of the two questions is open at most
	CanDelete    bool   `json:"can_delete"`
	DeleteStepId string `json:"delete_step_id"`
	// Its machine is still there, so what its agents haven't sent elsewhere is lost
	// with it. Otherwise only its name and settings are
	DeleteLosesWork bool `json:"delete_loses_work"`
	// why the stop or the deletion failed: a SidecarComputeError* value, "" for none
	ErrorId string `json:"error_id"`
	// Whether its agents may use the person's own provider keys, null for a person who has
	// none and for an enclave that has no such switch
	ProviderKeys *SidecarBridgeProviderKeys `json:"provider_keys"`
	// Its way to the internet, null while it doesn't run and for one that has none of
	// the person's to choose
	Internet *SidecarBridgeInternet `json:"internet"`
}

// Why an enclave stopped (SidecarBridgeEnclave.StopCause). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarBridgeStopPerson  = "person"
	SidecarBridgeStopRun     = "run"
	SidecarBridgeStopBalance = "balance"
	SidecarBridgeStopLoss    = "loss"
	// URnetwork holds the network's compute now: Start is refused, and the page
	// offers support in its place. What was synced is still there
	SidecarBridgeStopHold = "hold"
)

// New enclave, under the list. What a tap spends stands beside it.
type SidecarBridgeNewEnclave struct {
	// what MakeEnclave takes: it rises with every change of what stands here
	Version int64 `json:"version"`
	// a tap makes an enclave on what follows. Otherwise it opens the form
	OneTap     bool   `json:"one_tap"`
	Name       string `json:"name"`
	Machine    string `json:"machine"`
	SellerName string `json:"seller_name"`
	ProviderId string `json:"provider_id"`
	TierId     string `json:"tier_id"`
	HolderId   string `json:"holder_id"`
	// the seller's price now
	HourNanoUsd int64 `json:"hour_nano_usd"`
	// what the tap sets aside at once for 30 days, 0 for nothing
	MonthNanoUsd int64 `json:"month_nano_usd"`
	// the page of the privacy tiers comes first. It goes on by itself once that
	// is accepted
	NeedsTiers bool `json:"needs_tiers"`
	// "" or a SidecarBridgeMake* value
	StateId string `json:"state_id"`
	// a SidecarBridgeForm* value, for the form that OpenForm opens
	WhyFormId string `json:"why_form_id"`
	// rises when the form is to open
	OpenForm int64 `json:"open_form"`
	// the key of the row that the last tap made, "" for none
	MadeKey string `json:"made_key"`
	// a SidecarComputeError* value, "" for none
	ErrorId string `json:"error_id"`
}

// How many things a row of the list names of a device before it counts the rest.
const sidecarBridgeHoldCount = 2

// A harness on a device as it was read, or one session of a connected harness, which are one row by its name. Two are
// the same when they are equal.
type sidecarBridgeHarness struct {
	// given by count: its own, and that of the row of all the sessions of its harness there
	version    int64
	rowVersion int64
	// the device's sidecar id, or an enclave's own key
	deviceKey string
	// its own among its device's
	key string
	// "" for the device's own
	name          string
	text          string
	statusId      string
	agentCount    int
	tierId        string
	openId        string
	harnessKey    string
	agentId       string
	runId         string
	attachedRunId string
	// when it last said something, unix milliseconds, 0 for not known
	usedMillis int64
}

// Whether the device's row names it: a connected harness, or the device's own once
// it has agents. An enclave is one harness, which its row says of itself.
func (self *sidecarBridgeHarness) held() bool {
	return self.name != "" || 0 < self.agentCount
}

// The more used one first: what asks the person, what works, then by when it last
// said something.
func compareSidecarBridgeHarnesses(a sidecarBridgeHarness, b sidecarBridgeHarness) int {
	busy := func(harness *sidecarBridgeHarness) int {
		switch harness.statusId {
		case SidecarBridgeHarnessWaiting:
			return 2
		case SidecarHarnessWorking:
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(busy(&b), busy(&a)), cmp.Compare(b.usedMillis, a.usedMillis), strings.Compare(a.name, b.name), strings.Compare(a.key, b.key))
}

func (self *sidecarBridgeHarness) row() *SidecarBridgeHarness {
	return &SidecarBridgeHarness{
		Key: self.key, Version: self.version, Name: self.name, Text: self.text, StatusId: self.statusId, AgentCount: self.agentCount,
		TierId: self.tierId, OpenId: self.openId, HarnessKey: self.harnessKey, AgentId: self.agentId, RunId: self.runId,
		AttachedRunId: self.attachedRunId, Sessions: &SidecarBridgeHarnessList{},
	}
}

// The rows of a device's page: one for each harness, in the order of its first session. harnesses are as
// compareSidecarBridgeHarnesses has them, the busiest first.
func sidecarBridgeHarnessRowsOf(harnesses []sidecarBridgeHarness) []*SidecarBridgeHarness {
	rows := []*SidecarBridgeHarness{}
	sessionsOf := map[string][]*sidecarBridgeHarness{}
	for i := range harnesses {
		if name := harnesses[i].name; name != "" {
			sessionsOf[name] = append(sessionsOf[name], &harnesses[i])
		}
	}
	for i := range harnesses {
		harness := &harnesses[i]
		sessions := sessionsOf[harness.name]
		switch {
		case harness.name == "":
			rows = append(rows, harness.row())
			continue
		case sessions[0] != harness:
			continue
		}
		row := harness.row()
		row.Key, row.Version, row.AgentCount = "attached:"+harness.name, harness.rowVersion, len(sessions)
		if 1 < len(sessions) {
			row.Text, row.AttachedRunId, row.OpenId = "", "", SidecarBridgeOpenSessions
			for _, session := range sessions {
				row.Sessions.Add(session.row())
				if session.statusId == SidecarHarnessReady && row.StatusId == SidecarHarnessNotAnswering {
					row.StatusId = SidecarHarnessReady
				}
				if session.tierId != row.TierId {
					// each session says its own
					row.TierId = ""
				}
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// A Go app that runs on a device.
type sidecarBridgeGoApp struct {
	deviceId string
	name     string
	// when it started, unix milliseconds
	usedMillis int64
}

// An enclave of this person's as its card has it. Two are the same when they are
// equal.
type sidecarBridgeCard struct {
	// given by count
	version int64
	id      string
	// of its admitted device, "" before that
	sidecarId   string
	incarnation int64
	name        string
	// a SidecarBridgeEnclave* value
	stateId     string
	stopCause   string
	machine     string
	providerId  string
	tierId      string
	tierOff     bool
	hourNanoUsd int64
	address     string
	privateName string
	canStop     bool
	canDelete   bool
	// agents work on it, so its ports can get public names
	forAgents bool
	// it runs, and its way to the internet is this person's to choose
	hasInternet bool
}

// Whether a machine stands behind it, or may: nobody can say that one that doesn't
// answer is gone. Nor that one that failed is: its seller may have stopped it while its
// agents worked, and keep it until our server has it deleted. One that was never let
// into the network has no sidecar, and held no work.
func (self *sidecarBridgeCard) hasMachine() bool {
	return self.sidecarId != "" && self.stateId != SidecarBridgeEnclaveStopped
}

// The key of an enclave's row, which is the same one from the tap that makes it on.
func sidecarBridgeEnclaveKey(id string) string {
	return "enclave:" + id
}

// Whether the enclave becomes something else by itself, so its card is read again.
func (self *sidecarBridgeCard) moves() bool {
	return self.stateId == SidecarBridgeEnclaveStarting || self.stateId == SidecarBridgeEnclaveStopping
}

// What is on the devices, each part read by itself. Immutable: a part that was read
// is another slice.
type sidecarBridgeHoldings struct {
	// of the devices' and enclaves' own
	harnesses []sidecarBridgeHarness
	// the connected ones
	attached []sidecarBridgeHarness
	goApps   []sidecarBridgeGoApp
	cards    []sidecarBridgeCard
	// this device can give its ports public names
	publishesHere bool
}

// Gives each harness and enclave its version: the one it has in held where it is the
// same there, and otherwise one above last. It answers the last one given.
func (self *sidecarBridgeHoldings) count(held *sidecarBridgeHoldings, last int64) int64 {
	harnessesOf := func(harnesses []sidecarBridgeHarness, heldHarnesses []sidecarBridgeHarness) []sidecarBridgeHarness {
		byKey := map[string]*sidecarBridgeHarness{}
		for i := range heldHarnesses {
			byKey[heldHarnesses[i].deviceKey+"/"+heldHarnesses[i].key] = &heldHarnesses[i]
		}
		counted := slices.Clone(harnesses)
		for i := range counted {
			harness := &counted[i]
			harness.version = 0
			harness.rowVersion = 0
			if same := byKey[harness.deviceKey+"/"+harness.key]; same != nil {
				harness.version, harness.rowVersion = same.version, same.rowVersion
				if *harness == *same {
					continue
				}
			}
			last += 1
			harness.version = last
		}
		return counted
	}
	self.harnesses, self.attached = harnessesOf(self.harnesses, held.harnesses), harnessesOf(self.attached, held.attached)
	// a row of several sessions is another one when one of them is, comes or goes
	partsOf := func(harnesses []sidecarBridgeHarness) (map[string][]string, map[string]int64) {
		parts, versions := map[string][]string{}, map[string]int64{}
		for i := range harnesses {
			harness := &harnesses[i]
			key := harness.deviceKey + "/" + harness.name
			parts[key] = append(parts[key], fmt.Sprintf("%d %s", harness.version, harness.key))
			versions[key] = harness.rowVersion
		}
		for _, sessions := range parts {
			slices.Sort(sessions)
		}
		return parts, versions
	}
	heldParts, heldVersions := partsOf(held.attached)
	parts, versions := partsOf(self.attached)
	for i := range self.attached {
		key := self.attached[i].deviceKey + "/" + self.attached[i].name
		if _, given := parts[key]; given {
			versions[key] = heldVersions[key]
			if !slices.Equal(parts[key], heldParts[key]) {
				last += 1
				versions[key] = last
			}
			delete(parts, key)
		}
		self.attached[i].rowVersion = versions[key]
	}
	self.cards = slices.Clone(self.cards)
	for i := range self.cards {
		card := &self.cards[i]
		card.version = 0
		if same := held.card(card.id); same != nil {
			card.version = same.version
			if *card == *same {
				continue
			}
		}
		last += 1
		card.version = last
	}
	return last
}

func (self *sidecarBridgeHoldings) equal(other *sidecarBridgeHoldings) bool {
	return slices.Equal(self.harnesses, other.harnesses) && slices.Equal(self.attached, other.attached) &&
		slices.Equal(self.goApps, other.goApps) && slices.Equal(self.cards, other.cards)
}

func (self *sidecarBridgeHoldings) card(id string) *sidecarBridgeCard {
	for i := range self.cards {
		if self.cards[i].id == id {
			return &self.cards[i]
		}
	}
	return nil
}

// Whether an enclave is on its way to another state.
func (self *sidecarBridgeHoldings) moves() bool {
	return slices.ContainsFunc(self.cards, func(card sidecarBridgeCard) bool { return card.moves() })
}

// The answer with what is on its devices. A device that has something is another
// value, and the rest are the answer's own. The person's enclaves come after their
// devices, by name, each once: at its device's row, or as one of its own while the
// network does not list it. The answer itself where there is nothing.
func (self *sidecarBridgeAnswer) with(holdings *sidecarBridgeHoldings) *sidecarBridgeAnswer {
	if len(holdings.harnesses)+len(holdings.attached)+len(holdings.goApps)+len(holdings.cards) == 0 && !holdings.publishesHere {
		return self
	}
	joined := *self
	joined.Devices = make([]*sidecarBridgeDevice, 0, len(self.Devices)+len(holdings.cards))
	joined.placeOf = make(map[string]int, len(self.Devices)+2*len(holdings.cards))
	held := map[string]*sidecarBridgeDevice{}
	// a device's own copy, by its sidecar id
	of := func(sidecarId string) *sidecarBridgeDevice {
		device := held[sidecarId]
		if device == nil && sidecarId != "" {
			if listed := self.device(sidecarId); listed != nil {
				copied := *listed
				device = &copied
				held[sidecarId] = device
			}
		}
		return device
	}
	if holdings.publishesHere {
		for _, device := range self.Devices {
			if device.Whose == sidecarBridgeThisDevice {
				of(device.Sidecar).publishes = true
			}
		}
	}
	enclaves := make([]*sidecarBridgeDevice, 0, len(holdings.cards))
	byKey := map[string]*sidecarBridgeDevice{}
	isEnclave := map[string]bool{}
	for i := range holdings.cards {
		card := &holdings.cards[i]
		device := of(card.sidecarId)
		if device == nil || device.enclave != nil {
			device = &sidecarBridgeDevice{Name: card.name, PrivateName: card.privateName, Address: card.address, Whose: sidecarBridgeTagged}
		} else {
			isEnclave[card.sidecarId] = true
			// the network has no name for it yet, and its person has
			device.Name = cmp.Or(device.Name, card.name)
		}
		device.key, device.enclave = sidecarBridgeEnclaveKey(card.id), card
		byKey[device.key] = device
		enclaves = append(enclaves, device)
	}
	for _, harness := range slices.Concat(holdings.harnesses, holdings.attached) {
		device := byKey[harness.deviceKey]
		if device == nil {
			device = of(harness.deviceKey)
		}
		if device != nil {
			device.harnesses = append(device.harnesses, harness)
		}
	}
	for _, goApp := range holdings.goApps {
		if device := of(goApp.deviceId); device != nil {
			device.goApps = append(device.goApps, goApp.name)
		}
	}
	add := func(device *sidecarBridgeDevice) {
		slices.SortStableFunc(device.harnesses, compareSidecarBridgeHarnesses)
		joined.placeOf[device.key] = len(joined.Devices)
		if device.Sidecar != "" {
			joined.placeOf[device.Sidecar] = len(joined.Devices)
		}
		joined.Devices = append(joined.Devices, device)
	}
	slices.SortStableFunc(enclaves, func(a *sidecarBridgeDevice, b *sidecarBridgeDevice) int {
		return cmp.Or(strings.Compare(a.enclave.name, b.enclave.name), strings.Compare(a.key, b.key))
	})
	addEnclaves := sync.OnceFunc(func() {
		for _, device := range enclaves {
			add(device)
		}
	})
	for _, device := range self.Devices {
		if isEnclave[device.Sidecar] {
			continue
		}
		if device.Whose != sidecarBridgeThisDevice && device.Whose != sidecarBridgeOwn {
			addEnclaves()
		}
		if copied := held[device.Sidecar]; copied != nil {
			device = copied
		}
		add(device)
	}
	addEnclaves()
	return &joined
}

// What the row names beside the device's address, and how many more there are: an
// enclave says that it is one, then the harnesses in their order, then the public
// names.
func (self *sidecarBridgeDevice) holds() (*SidecarBridgeHoldList, int) {
	list, more := &SidecarBridgeHoldList{}, 0
	add := func(kind string, text string) {
		if list.Len() < sidecarBridgeHoldCount {
			list.Add(&SidecarBridgeHold{KindId: kind, Text: text})
		} else {
			more += 1
		}
	}
	if self.enclave != nil {
		add(SidecarBridgeHoldEnclave, "")
	}
	// two sessions of one harness are named once
	harnessNames := map[string]bool{}
	for i := range self.harnesses {
		harness := &self.harnesses[i]
		if harness.held() && (self.enclave == nil || harness.name != "") && !harnessNames[harness.name] {
			harnessNames[harness.name] = true
			add(SidecarBridgeHoldHarness, harness.name)
		}
	}
	names := map[string]bool{}
	for i := range self.shown {
		if name := sidecarViewLine(self.shown[i].Name); self.shown[i].section == SidecarBridgeSectionPublic && name != "" && !names[name] {
			names[name] = true
			add(SidecarBridgeHoldName, name)
		}
	}
	return list, more
}

// Whether the device's ports can get public names, a SidecarBridgePublishName*
// value: those of this computer where it can, of a running enclave for agents, and of
// another of the person's that has a harness, which is there with ur or a Mac's app.
// That one is asked, and may say that it gives none.
func (self *sidecarBridgeDevice) publishNameId() string {
	switch {
	case !sidecarTlsSignInReachesOthers:
	case self.enclave != nil && !self.enclave.forAgents:
		// the network's mail alone
	case self.enclave != nil && self.enclave.stateId != SidecarBridgeEnclaveRunning:
		return SidecarBridgePublishNameEnclave
	case self.enclave != nil:
		return SidecarBridgePublishNameCan
	case self.publishes, self.Whose == sidecarBridgeOwn && slices.ContainsFunc(self.harnesses, func(harness sidecarBridgeHarness) bool {
		return harness.key == sidecarBridgeOwnHarness
	}):
		return SidecarBridgePublishNameCan
	}
	return ""
}

// Sets what the row says of what is on the device.
func (self *sidecarBridgeDevice) addHolds(row *SidecarBridgeDeviceRow) {
	row.Holds, row.HoldsMoreCount = self.holds()
	row.GoApps = NewStringList()
	for _, name := range self.goApps {
		if row.GoApps.Len() < sidecarBridgeHoldCount {
			row.GoApps.Add(name)
		} else {
			row.GoAppsMoreCount += 1
		}
	}
	if self.enclave != nil {
		row.EnclaveStateId, row.TierId, row.TierOff = self.enclave.stateId, self.enclave.tierId, self.enclave.tierOff
	}
}
