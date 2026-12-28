//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_view_rules.go -- the person's own cloud as its screens show it
// (DESIGN-UI.md CL1 to CL10): what each cloud can make for what they came for,
// and a machine there.

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode"
)

// The clouds.
const (
	SidecarCloudGoogle = "gcp"
	SidecarCloudAmazon = "aws"
)

// What a cloud can make.
const (
	SidecarCloudKindIndexer        = "indexer"
	SidecarCloudKindIndexerEnclave = "indexer_enclave"
	SidecarCloudKindAgentsEnclave  = "agents_enclave"
)

// What the person came for (Sidecar.OpenCloudSetupViewController).
const (
	SidecarCloudForAny = ""
	// Burner's indexer setup
	SidecarCloudForIndexer = "indexer"
	// Storage's store indexer
	SidecarCloudForStore = "store"
	// a remote harness
	SidecarCloudForAgents = "agents"
)

// How a machine stands (SidecarCloudMachine.StateId).
const (
	SidecarCloudMachineCreating = "creating"
	SidecarCloudMachineRunning  = "running"
	SidecarCloudMachineStopping = "stopping"
	SidecarCloudMachineStopped  = "stopped"
	SidecarCloudMachineStarting = "starting"
	SidecarCloudMachineDeleted  = "deleted"
	// ErrorId says why
	SidecarCloudMachineFailed = "failed"
)

// The steps of making one, in their order (SidecarCloudMachine.StepId).
const (
	SidecarCloudMakeInvite    = "invite"
	SidecarCloudMakeCreate    = "create"
	SidecarCloudMakeBoot      = "boot"
	SidecarCloudMakeEnroll    = "enroll"
	SidecarCloudMakeEvidence  = "evidence"
	SidecarCloudMakeAdmit     = "admit"
	SidecarCloudMakeDesignate = "designate"
)

// Refusals the app has words for (ErrorId).
const (
	SidecarCloudErrorNotOffered = "CLOUD_NOT_OFFERED"
	// this version names not everything that computer needs yet: the page shows it as a cloud that can't be set up
	SidecarCloudErrorNotReleased = "CLOUD_NOT_RELEASED"
	// this device is not signed in to that cloud
	SidecarCloudErrorSignIn = "CLOUD_SIGN_IN"
	// Google ended the sign-in before what it was for was done, as it does with all of them once a set-up on another device
	// is over. Nothing was lost: signing in again goes on
	SidecarCloudErrorSignInEnded = "CLOUD_SIGN_IN_ENDED"
	// the network's store is on it: move or export it first
	SidecarCloudErrorHoldsStore = "CLOUD_HOLDS_STORE"
	// the machine did not join in time
	SidecarCloudErrorEnroll = "CLOUD_ENROLL"
	// the device that joined is not the machine that was made
	SidecarCloudErrorConsole = "CLOUD_CONSOLE"
	// its device is revoked before it is deleted
	SidecarCloudErrorRevokeFirst = "CLOUD_REVOKE_FIRST"
	// the enclave's evidence did not hold: it is never approved
	SidecarCloudErrorEvidence = "CLOUD_EVIDENCE"
	// an enclave's privacy tier is off, by the person or their network
	SidecarCloudErrorTierOff = "CLOUD_TIER_OFF"
	// the plan has no room for one more device now
	SidecarCloudErrorDeviceLimit = "CLOUD_DEVICE_LIMIT"
	// this device's key was removed in the cloud's console
	SidecarCloudErrorAccessRemoved = "CLOUD_ACCESS_REMOVED"
	// a removed device wrote the machine down, and nobody has checked it since
	SidecarCloudErrorUnchecked = "CLOUD_UNCHECKED"
	// the person denied the machine
	SidecarCloudErrorDenied = "CLOUD_DENIED"
	// no browser here to sign in with
	SidecarCloudErrorNoBrowser = "no_browser"
	// another sign-in was begun on this device, which ended this one
	SidecarCloudErrorReplaced = "CLOUD_REPLACED"
	// the app is signed in as another member than the one this computer's ur
	// belongs to
	SidecarCloudErrorOtherMember = "CLOUD_OTHER_MEMBER"
	// the sign-in was to another project or account than the one the computer is in, and nothing was changed
	SidecarCloudErrorOtherAccount = "CLOUD_OTHER_ACCOUNT"
	// ur would not sign in to it here
	SidecarCloudErrorRefused = "refused"
	// ur did not answer, and nothing was begun. SidecarErrorUnsupported is an ur
	// that has no such sign-in yet
	SidecarCloudErrorUnavailable = "unavailable"
)

// What a cloud can make here, with where.
type SidecarCloudKind struct {
	Id        string      `json:"id"`
	RegionIds *StringList `json:"region_ids"`
}

type SidecarCloudKindList struct {
	exportedList[*SidecarCloudKind]
}

func NewSidecarCloudKindList() *SidecarCloudKindList {
	return &SidecarCloudKindList{
		exportedList: *newExportedList[*SidecarCloudKind](),
	}
}

// One cloud with what it can make for what the person came for. Immutable.
type SidecarCloudOffer struct {
	CloudId string                `json:"cloud_id"`
	Kinds   *SidecarCloudKindList `json:"kinds"`
	SizeIds *StringList           `json:"size_ids"`
}

type SidecarCloudOfferList struct {
	exportedList[*SidecarCloudOffer]
}

func NewSidecarCloudOfferList() *SidecarCloudOfferList {
	return &SidecarCloudOfferList{
		exportedList: *newExportedList[*SidecarCloudOffer](),
	}
}

func (self *SidecarCloudOffer) kind(kindId string) *SidecarCloudKind {
	kinds := self.Kinds.getAll()
	i := slices.IndexFunc(kinds, func(kind *SidecarCloudKind) bool { return kind.Id == kindId })
	if i < 0 {
		return nil
	}
	return kinds[i]
}

// A machine in the person's own cloud. Immutable. What is not known is "" or 0,
// and is left out.
type SidecarCloudMachine struct {
	// what its acts and its page name
	Key     string `json:"key"`
	CloudId string `json:"cloud_id"`
	// the project or the account it is billed to
	AccountName   string `json:"account_name"`
	RegionId      string `json:"region_id"`
	KindId        string `json:"kind_id"`
	SizeId        string `json:"size_id"`
	DiskByteCount int64  `json:"disk_byte_count"`
	// tdx or sev-snp for an enclave, which says who vouches for it
	ConfidentialId string `json:"confidential_id"`
	// a SidecarModelTier* value for an enclave, "" for another machine and where
	// nothing says one, and whether that tier is off, so that it gets no new work
	TierId  string `json:"tier_id"`
	TierOff bool   `json:"tier_off"`
	// a SidecarCloudMachine* state
	StateId string `json:"state_id"`
	// a SidecarCloudMake* step while it is made, and the one that failed
	StepId string `json:"step_id"`
	// why the cloud stopped it, in its own words
	ReasonText string `json:"reason_text"`
	// the device it is, once it joined
	SidecarId string `json:"sidecar_id"`
	// the network's store is on its disk
	HoldsStore bool `json:"holds_store"`
	// millionths of a US dollar a month at the cloud's list prices
	MonthlyMicros int64  `json:"monthly_micros"`
	ErrorId       string `json:"error_id"`
	ErrorText     string `json:"error_text"`
	// a machine whose making was cut off, as when the app was closed: what was made
	// of it stays in the person's cloud, and may cost money there, until they delete
	// it. An enclave's can't go on after that. Its state is failed. It is listed from the network's own record, so
	// it also shows while the cloud can't be read, and goes once Delete went through
	IsUnfinished bool `json:"is_unfinished"`

	// only a removed device wrote this machine down, and nobody has checked it
	// since: it may still run and cost money. Its state is failed. Its cloud, region,
	// account and kind are that device's words, and nothing here can start, stop,
	// resize or delete it: ConsoleUrl, where it isn't empty, is the cloud's own page
	// of it, and Forget takes it off the list
	IsUnchecked bool `json:"is_unchecked"`
	// the device that wrote it, its name "" where none is known, and when
	ByDeviceId   string `json:"by_device_id"`
	ByDeviceName string `json:"by_device_name"`
	ByTimeMillis int64  `json:"by_time_millis"`
	// that device had taken it off the list, as after a delete
	ByDeviceRemoved bool   `json:"by_device_removed"`
	ConsoleUrl      string `json:"console_url"`

	// what it consists of in the person's cloud, those that cost money first; empty
	// for one that nothing was begun for
	Parts *SidecarCloudPartList `json:"parts"`
	// it is the network's sealed indexer: its delete ends that too, so that another
	// one can be set up, and the question says so
	EndsIndexer bool `json:"ends_indexer"`

	// its step waits for the person's answer to a request (WaitsForApproval)
	asks bool
}

// One cloud as the wizard lists it.
type sidecarCloudListed struct {
	cloudId       string
	kindIds       []string
	kindRegionIds map[string][]string
	sizeIds       []string
	signsIn       bool
}

// The wizard's list is not of its form: nothing of it is shown.
var errSidecarCloudListed = errors.New("cloud setup: the clouds are not of their form")

// The person left the cloud's sign-in, of which nothing is said.
var errSidecarCloudLeft = errors.New("cloud setup: the sign-in was left")

var sidecarCloudIds = []string{SidecarCloudGoogle, SidecarCloudAmazon}

var sidecarCloudKindIds = []string{SidecarCloudKindIndexer, SidecarCloudKindIndexerEnclave, SidecarCloudKindAgentsEnclave}

// AWS runs enclaves in US East (Ohio) and Europe (Ireland) alone
// (DESIGN-COMPUTE.md §11.3), which the screens say.
var sidecarCloudAmazonEnclaveRegionIds = []string{"us-east-2", "eu-west-1"}

func sidecarCloudIsEnclave(kindId string) bool {
	return kindId == SidecarCloudKindIndexerEnclave || kindId == SidecarCloudKindAgentsEnclave
}

// The clouds as shown for what the person came for. A list with anything out of
// its form is refused whole, before anything of it is left out.
func sidecarCloudOffersOf(listed []sidecarCloudListed, purposeId string) ([]*SidecarCloudOffer, error) {
	cloudIds := []string{}
	for _, cloud := range listed {
		if !slices.Contains(sidecarCloudIds, cloud.cloudId) || !sidecarCloudIdsHold(cloud.kindIds) || !sidecarCloudIdsHold(cloud.sizeIds) {
			return nil, errSidecarCloudListed
		}
		cloudIds = append(cloudIds, cloud.cloudId)
		for _, kindId := range cloud.kindIds {
			if !slices.Contains(sidecarCloudKindIds, kindId) {
				return nil, errSidecarCloudListed
			}
		}
		for kindId, regionIds := range cloud.kindRegionIds {
			if !slices.Contains(sidecarCloudKindIds, kindId) || !sidecarCloudIdsHold(regionIds) {
				return nil, errSidecarCloudListed
			}
			if cloud.cloudId == SidecarCloudAmazon && sidecarCloudIsEnclave(kindId) &&
				slices.ContainsFunc(regionIds, func(regionId string) bool { return !slices.Contains(sidecarCloudAmazonEnclaveRegionIds, regionId) }) {
				return nil, errSidecarCloudListed
			}
		}
	}
	if !sidecarCloudIdsHold(cloudIds) {
		return nil, errSidecarCloudListed
	}

	offers := []*SidecarCloudOffer{}
	for _, cloudId := range sidecarCloudIds {
		i := slices.Index(cloudIds, cloudId)
		// nothing starts at Google without this device's own sign-in
		if i < 0 || len(listed[i].sizeIds) == 0 || cloudId == SidecarCloudGoogle && !listed[i].signsIn {
			continue
		}
		offer := &SidecarCloudOffer{CloudId: cloudId, Kinds: NewSidecarCloudKindList(), SizeIds: NewStringList()}
		offer.SizeIds.addAll(listed[i].sizeIds...)
		for _, kindId := range sidecarCloudKindIds {
			regionIds := listed[i].kindRegionIds[kindId]
			if !slices.Contains(listed[i].kindIds, kindId) || len(regionIds) == 0 || !sidecarCloudIsFor(kindId, purposeId) {
				continue
			}
			kind := &SidecarCloudKind{Id: kindId, RegionIds: NewStringList()}
			kind.RegionIds.addAll(regionIds...)
			offer.Kinds.Add(kind)
		}
		if offer.Kinds.Len() != 0 {
			offers = append(offers, offer)
		}
	}
	return offers, nil
}

func sidecarCloudIsFor(kindId string, purposeId string) bool {
	switch purposeId {
	case SidecarCloudForIndexer, SidecarCloudForStore:
		return kindId != SidecarCloudKindAgentsEnclave
	case SidecarCloudForAgents:
		return kindId == SidecarCloudKindAgentsEnclave
	}
	return true
}

// Whether ids are each once, and each a name to show.
func sidecarCloudIdsHold(ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] || strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl) {
			return false
		}
		seen[id] = true
	}
	return true
}

// A region with what the machine costs there and how far it is.
type SidecarCloudRegion struct {
	Id string `json:"id"`
	// 0 until the regions were compared
	HourNanoUsd int64 `json:"hour_nano_usd"`
	// 0 beside a price on ur.io too, which can't tell it
	RoundTripMicros int64 `json:"round_trip_micros"`
	// the cheapest of those near enough
	Preferred bool `json:"preferred"`
}

type SidecarCloudRegionList struct {
	exportedList[*SidecarCloudRegion]
}

func NewSidecarCloudRegionList() *SidecarCloudRegionList {
	return &SidecarCloudRegionList{
		exportedList: *newExportedList[*SidecarCloudRegion](),
	}
}

// How far a region may be to be preferred for its price (DESIGN-COMPUTE.md
// §6.6.1).
const sidecarCloudNearMicros = 50 * 1000

// The regions compared, the cheapest first. Regions that are not all of those
// offered, or that contradict each other, are none.
func sidecarCloudRegionsOf(regions []*SidecarCloudRegion, offeredIds []string) []*SidecarCloudRegion {
	if len(regions) != len(offeredIds) || len(regions) == 0 {
		return nil
	}
	if !slices.ContainsFunc(regions, func(region *SidecarCloudRegion) bool { return region == nil || region.RoundTripMicros != 0 }) {
		return sidecarCloudRegionPricesOf(regions, offeredIds)
	}
	ids := []string{}
	var preferred *SidecarCloudRegion
	for i, region := range regions {
		if region == nil || !slices.Contains(offeredIds, region.Id) || region.HourNanoUsd <= 0 || region.RoundTripMicros <= 0 ||
			0 < i && region.HourNanoUsd < regions[i-1].HourNanoUsd {
			return nil
		}
		if preferred == nil && region.RoundTripMicros <= sidecarCloudNearMicros {
			preferred = region
		}
		ids = append(ids, region.Id)
	}
	if !sidecarCloudIdsHold(ids) || slices.ContainsFunc(regions, func(region *SidecarCloudRegion) bool { return region.Preferred != (region == preferred) }) {
		return nil
	}
	return regions
}

// The regions with their prices alone, the cheapest first and those without one last, none preferred.
func sidecarCloudRegionPricesOf(regions []*SidecarCloudRegion, offeredIds []string) []*SidecarCloudRegion {
	ids := []string{}
	for _, region := range regions {
		if !slices.Contains(offeredIds, region.Id) || region.HourNanoUsd < 0 || region.Preferred {
			return nil
		}
		ids = append(ids, region.Id)
	}
	if !sidecarCloudIdsHold(ids) || !slices.ContainsFunc(regions, func(region *SidecarCloudRegion) bool { return region.HourNanoUsd != 0 }) {
		return nil
	}
	priced := slices.Clone(regions)
	slices.SortStableFunc(priced, func(a *SidecarCloudRegion, b *SidecarCloudRegion) int {
		if (a.HourNanoUsd == 0) != (b.HourNanoUsd == 0) {
			return cmp.Compare(b.HourNanoUsd, a.HourNanoUsd)
		}
		return cmp.Compare(a.HourNanoUsd, b.HourNanoUsd)
	})
	return priced
}

// How a step of making a machine stands (SidecarCloudMake.StateId).
const (
	SidecarCloudMakeDone    = "done"
	SidecarCloudMakeCurrent = "current"
	SidecarCloudMakeWaiting = "waiting"
	SidecarCloudMakeFailed  = "failed"
)

// One step of making a machine.
type SidecarCloudMake struct {
	Id      string `json:"id"`
	StateId string `json:"state_id"`
}

type SidecarCloudMakeList struct {
	exportedList[*SidecarCloudMake]
}

func NewSidecarCloudMakeList() *SidecarCloudMakeList {
	return &SidecarCloudMakeList{
		exportedList: *newExportedList[*SidecarCloudMake](),
	}
}

// The steps of making machine as they stand. Only an enclave has evidence to
// check.
func sidecarCloudMakesOf(machine *SidecarCloudMachine) []*SidecarCloudMake {
	stateId := SidecarCloudMakeDone
	makes := []*SidecarCloudMake{}
	for _, id := range []string{
		SidecarCloudMakeInvite, SidecarCloudMakeCreate, SidecarCloudMakeBoot, SidecarCloudMakeEnroll,
		SidecarCloudMakeEvidence, SidecarCloudMakeAdmit, SidecarCloudMakeDesignate,
	} {
		if id == SidecarCloudMakeEvidence && !sidecarCloudIsEnclave(machine.KindId) {
			continue
		}
		step := &SidecarCloudMake{Id: id, StateId: stateId}
		if id == machine.StepId {
			step.StateId = SidecarCloudMakeCurrent
			if machine.StateId == SidecarCloudMachineFailed {
				step.StateId = SidecarCloudMakeFailed
			}
			stateId = SidecarCloudMakeWaiting
		}
		makes = append(makes, step)
	}
	return makes
}

// The disk a machine is given at first, in GiB: twice the store it will hold, in
// tens, for the store to grow.
func sidecarCloudDiskOf(storeByteCount int64) int64 {
	const gib = 1 << 30
	need := (2*max(storeByteCount, 0) + gib - 1) / gib
	return min(max((need+9)/10*10, SidecarCloudDiskMinGib), SidecarCloudDiskMaxGib)
}

// How big a machine's disk may be, in GiB.
const (
	SidecarCloudDiskMinGib = 10
	SidecarCloudDiskMaxGib = 16 * 1024
)
