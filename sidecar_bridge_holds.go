//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_holds.go -- what is on each device of Account › Bridge beside its
// endpoints (DESIGN-UI.md's BR1 and BR2): its harnesses, its running Go apps, and
// for an enclave of this person's what it is, runs on and costs. And New enclave,
// which makes one more on the terms of the last in one tap.
//
// Everything here is an id, a number or somebody's own words. The apps have the
// text.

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
	// of the device's own
	AgentCount int `json:"agent_count"`
	// its company's privacy tier, "" for none
	TierId string `json:"tier_id"`
	// a SidecarBridgeOpen* value, with what it names
	OpenId        string `json:"open_id"`
	HarnessKey    string `json:"harness_key"`
	AgentId       string `json:"agent_id"`
	RunId         string `json:"run_id"`
	AttachedRunId string `json:"attached_run_id"`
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
	StateId    string `json:"state_id"`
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
	// a SidecarComputeError* value, "" for none
	ErrorId string `json:"error_id"`
}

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
