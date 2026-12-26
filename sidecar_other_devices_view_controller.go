//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_other_devices_view_controller.go -- Settings > Other devices: the
// person's other devices, and taking one away.
//
// Taking a device away has three steps: whether the person still has it
// (Choose, Answer, SetHeldAt, Preview), what it does (the plan, whole, a window
// at a time), and Revoke. The answer decides whether what the device did since
// still counts, so it is the person's, and it is kept here and in no app: there
// is none until Answer, and without one there is no plan and nothing to sign. A
// device that already went the ordinary way can still be reported as lost or
// stolen, which asks only since when it was gone.
//
// The plan is the core's, for that device and that reason, and signs under its
// id once: Revoke names the version of what was shown, a plan that is not the
// one asked for is not shown, and after an answer that did not come the devices
// are read again and nothing is signed twice.

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarOtherDevicesViewListener interface {
	OtherDevicesViewChanged()
}

// Where taking a device away is (SidecarDeviceRevocation.StepId).
const (
	// the person says whether they still have it
	SidecarRevokeStepReason = "reason"
	// the plan is being made
	SidecarRevokeStepReading = "reading"
	SidecarRevokeStepPlan    = "plan"
	// there is no plan, or it was not signed: RefusalId says why
	SidecarRevokeStepRefused = "refused"
	// it is being signed
	SidecarRevokeStepRevoking = "revoking"
)

// What came of the last revocation (SidecarOtherDevicesSnapshot.OutcomeId).
const (
	SidecarRevokeOutcomeNone = ""
	SidecarRevokeOutcomeDone = "done"
	// signed here, and other admins must sign too: the device is held back until
	// they do
	SidecarRevokeOutcomeCosign = "cosign"
	// signed, and still being sent
	SidecarRevokeOutcomeSending = "sending"
	// no answer came: the list says whether it was taken away
	SidecarRevokeOutcomeUnknown = "unknown"
)

// What a line of a plan does (SidecarRevokeRow.EffectId), in the order shown.
const (
	SidecarRevokeEffectVoid   = "void"
	SidecarRevokeEffectPark   = "park"
	SidecarRevokeEffectReseal = "reseal"
	SidecarRevokeEffectStands = "stands"
	SidecarRevokeEffectKey    = "key"
)

var sidecarRevokeEffectIds = []string{
	SidecarRevokeEffectVoid,
	SidecarRevokeEffectPark,
	SidecarRevokeEffectReseal,
	SidecarRevokeEffectStands,
	SidecarRevokeEffectKey,
}

// One of the person's other devices. Immutable.
type SidecarOtherDeviceRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// "" for one with no name
	Name string `json:"name"`
	// a SidecarDevice* value: live, pending, parked, stale or revoked
	StateId string `json:"state_id"`
	// a web page's
	ReadOnly bool `json:"read_only"`
	// a quick burner
	Ephemeral bool `json:"ephemeral"`
	// the day it was added, 0 for none known. When it was last used is not
	// known: its last key change can be a week old, and a thief moves it.
	AdmittedAtMillis int64 `json:"admitted_at_millis"`
	// it can be taken away, or, where it went the ordinary way, be reported as
	// lost or stolen
	CanRevoke bool `json:"can_revoke"`
}

type SidecarOtherDeviceRowList struct {
	exportedList[*SidecarOtherDeviceRow]
}

func NewSidecarOtherDeviceRowList() *SidecarOtherDeviceRowList {
	return &SidecarOtherDeviceRowList{
		exportedList: *newExportedList[*SidecarOtherDeviceRow](),
	}
}

// See sidecarListRow.
func (self *SidecarOtherDeviceRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarOtherDeviceRow) rowVersion() *int64 {
	return &self.Version
}

// The one that was added last comes last, and one that was taken away before
// every other.
func compareSidecarOtherDeviceRows(a *SidecarOtherDeviceRow, b *SidecarOtherDeviceRow) int {
	place := func(row *SidecarOtherDeviceRow) int {
		if row.StateId == SidecarDeviceRevoked {
			return 0
		}
		return 1
	}
	return cmp.Or(
		cmp.Compare(place(a), place(b)),
		cmp.Compare(a.AdmittedAtMillis, b.AdmittedAtMillis),
	)
}

// One line of a plan. Immutable.
type SidecarRevokeRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarRevokeEffect* value: rows of one come together
	EffectId string `json:"effect_id"`
	// what it is: device, delegation, recovery_binding, key, evs_share, grant and
	// so on
	KindId string `json:"kind_id"`
	Name   string `json:"name"`
	// its id in hex, for one with no name
	IdText string `json:"id_text"`
	// a key that is removed with the device when On, which SetKeyOn changes
	CanChoose bool `json:"can_choose"`
	On        bool `json:"on"`

	place int
}

type SidecarRevokeRowList struct {
	exportedList[*SidecarRevokeRow]
}

func NewSidecarRevokeRowList() *SidecarRevokeRowList {
	return &SidecarRevokeRowList{
		exportedList: *newExportedList[*SidecarRevokeRow](),
	}
}

// See sidecarListRow.
func (self *SidecarRevokeRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarRevokeRow) rowVersion() *int64 {
	return &self.Version
}

// The plan's first line is the newest end of its window.
func compareSidecarRevokeRows(a *SidecarRevokeRow, b *SidecarRevokeRow) int {
	return -cmp.Compare(a.place, b.place)
}

// Taking one device away, as far as it is.
type SidecarDeviceRevocation struct {
	// rises when what is shown changes; Revoke names it
	Version   int64  `json:"version"`
	DeviceKey string `json:"device_key"`
	// "" for a device with no name
	DeviceName string `json:"device_name"`
	// a SidecarRevokeStep* value
	StepId string `json:"step_id"`
	// it already went the ordinary way, and this reports it as lost or stolen:
	// the page has no question, only since when it was gone
	Removed bool `json:"removed"`
	// SidecarRevokeLost for a device the person still has, or
	// SidecarRevokeCompromise for one that is lost or stolen; "" until they
	// answered, with neither shown as chosen
	ReasonId string `json:"reason_id"`
	// compromise: when the person last had it, 0 until they said
	HeldAtMillis int64 `json:"held_at_millis"`
	// compromise: files that the device brought in, when its storage moved, stop opening on every device where the person
	// last had it before this time. A time that nobody chose, such as a picker's first one, is never before it. 0 for a
	// device that brought in none.
	KeepsFromMillis int64 `json:"keeps_from_millis"`
	// they answered all that Preview needs
	CanPreview bool `json:"can_preview"`
	// compromise: where the plan starts, and that entry's time; 0 for none known
	SinceN        int64 `json:"since_n"`
	SinceAtMillis int64 `json:"since_at_millis"`

	// the plan's lines, a window of them, and how many there are of each effect
	List        *SidecarListWindow    `json:"list"`
	Rows        *SidecarRevokeRowList `json:"rows"`
	VoidCount   int64                 `json:"void_count"`
	ParkCount   int64                 `json:"park_count"`
	ResealCount int64                 `json:"reseal_count"`
	StandsCount int64                 `json:"stands_count"`
	KeyCount    int64                 `json:"key_count"`
	KeyOnCount  int64                 `json:"key_on_count"`
	// what no device opens any more once this plan is signed, for good, as the page shows before it asks; a later time,
	// from KeepsFromMillis on, keeps it all. RevokeLosing takes LossId; "" for a plan that loses nothing.
	LostProjectCount int64 `json:"lost_project_count"`
	LostVaultCount   int64 `json:"lost_vault_count"`
	// of agents, programs and mail
	LostOtherCount int64  `json:"lost_other_count"`
	LossId         string `json:"loss_id"`
	// how many admins must sign, this device counting once
	SignatureCount int64 `json:"signature_count"`
	// it asks for the person's fingerprint or key
	AsksPresence bool `json:"asks_presence"`
	// and this device has none to ask for
	NoPresence bool `json:"no_presence"`
	CanRevoke  bool `json:"can_revoke"`

	// why there is no plan, or it was not signed: a SidecarCode* value
	RefusalId string `json:"refusal_id"`
	// the core's own line, "" where it says no more than the id
	RefusalText string `json:"refusal_text"`
	// another device of the person can take it away, where this one can't
	AnotherCanRevoke bool `json:"another_can_revoke"`
}

// The page as it is now.
type SidecarOtherDevicesSnapshot struct {
	Version int64                      `json:"version"`
	Read    *SidecarReadState          `json:"read"`
	List    *SidecarListWindow         `json:"list"`
	Rows    *SidecarOtherDeviceRowList `json:"rows"`
	// the device that is being taken away, nil for none
	Revocation *SidecarDeviceRevocation `json:"revocation"`
	// a SidecarRevokeOutcome* value, and the device it is about
	OutcomeId   string `json:"outcome_id"`
	OutcomeName string `json:"outcome_name"`
}

// Whether the person still has the device they take away, as far as they said.
type sidecarRevokeAsk struct {
	reason       string
	heldAtMillis int64
	sinceN       int64
}

// The ask the plan is made for: a device the person still has has no time.
func (self sidecarRevokeAsk) from(sinceN int64) sidecarRevokeAsk {
	if self.reason == SidecarRevokeLost {
		return sidecarRevokeAsk{reason: self.reason}
	}
	return sidecarRevokeAsk{reason: self.reason, heldAtMillis: self.heldAtMillis, sinceN: sinceN}
}

func (self sidecarRevokeAsk) valid() bool {
	switch self.reason {
	case SidecarRevokeLost:
		return self.heldAtMillis == 0 && self.sinceN == 0
	case SidecarRevokeCompromise:
		return 0 < self.heldAtMillis && 0 <= self.sinceN
	}
	return false
}

// Where the controller reads and signs. Safe for concurrent use.
type sidecarOtherDevicesViewSource interface {
	// tells of each change until ctx ends
	follow(ctx context.Context, changed func())
	// every admitted device of the member, this one with This set
	devices(ctx context.Context) ([]*SidecarDevice, error)
	// the plan, or the refusal in it
	preview(ctx context.Context, device *SidecarDevice, ask sidecarRevokeAsk) *SidecarRevokePlan
	// signs plan, with the keys named by their ids; lossId is the plan's where the person confirmed what it loses
	revoke(ctx context.Context, plan *SidecarRevokePlan, keyIds [][]byte, lossId string) *SidecarResult
	// this device has a key to confirm with
	hasPresence() bool
}

// The Sidecar's events, as a page hears those that may change its devices.
type sidecarOtherDevicesHears func()

func (self sidecarOtherDevicesHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && slices.Contains(sidecarApprovalEventKinds, event.Kind) {
		self()
	}
}

var errSidecarOtherDevices = errors.New("the member's devices do not hold together")

// The member's devices as they were read: this one, and the others by key.
type sidecarOtherDevices struct {
	thisId string
	byKey  map[string]*SidecarDevice
}

// The devices of a read as rows, without this one. An answer in which this
// device is not there once, or two are the same, is no answer.
func sidecarOtherDeviceRowsOf(devices []*SidecarDevice) ([]*SidecarOtherDeviceRow, *sidecarOtherDevices, error) {
	others := &sidecarOtherDevices{byKey: map[string]*SidecarDevice{}}
	rows := []*SidecarOtherDeviceRow{}
	for _, device := range devices {
		if device == nil || device.SidecarId == nil {
			return nil, nil, errSidecarOtherDevices
		}
		key := device.SidecarId.String()
		if others.byKey[key] != nil || key == others.thisId || device.This && others.thisId != "" {
			return nil, nil, errSidecarOtherDevices
		}
		if device.This {
			others.thisId = key
			continue
		}
		copied := *device
		others.byKey[key] = &copied
		rows = append(rows, &SidecarOtherDeviceRow{
			Key:              key,
			Name:             sidecarShownText(device.Name),
			StateId:          device.State,
			ReadOnly:         device.ReadOnly,
			Ephemeral:        device.Ephemeral,
			AdmittedAtMillis: device.AdmittedMillis,
			CanRevoke:        device.State != SidecarDeviceRevoked || sidecarRevokedOrdinary(device),
		})
	}
	if others.thisId == "" {
		return nil, nil, errSidecarOtherDevices
	}
	return rows, others, nil
}

// Whether device was taken away the ordinary way, so that what it did before
// that still counts.
func sidecarRevokedOrdinary(device *SidecarDevice) bool {
	return device.State == SidecarDeviceRevoked &&
		(device.RevokeReason == SidecarRevokeLost || device.RevokeReason == sidecarRevokedRemoved)
}

// Whether one of the others than device can take it away.
func (self *sidecarOtherDevices) anotherCanRevoke(device *SidecarDevice) bool {
	for _, other := range self.byKey {
		if other.SidecarId.String() != device.SidecarId.String() && other.State == SidecarDeviceLive && other.CanApprove {
			return true
		}
	}
	return false
}

// Whether plan is the one that was asked for: of that device and that reason,
// with nothing in it that the reason cannot do. It never holds this device
// back, which the core refuses as REVOKE_PARKS_SELF.
func sidecarRevokePlanFits(plan *SidecarRevokePlan, device *SidecarDevice, thisId string, ask sidecarRevokeAsk) bool {
	if plan.PlanId == nil || plan.SidecarId == nil || plan.SidecarId.String() != device.SidecarId.String() || plan.Reason != ask.reason ||
		plan.Signatures < 1 || plan.SinceN < 0 || plan.Items == nil ||
		plan.Name != "" && device.Name != "" && plan.Name != device.Name {
		return false
	}
	if ask.reason == SidecarRevokeLost && plan.SinceN != 0 ||
		ask.reason == SidecarRevokeCompromise && (plan.SinceN == 0 || ask.sinceN != 0 && plan.SinceN != ask.sinceN) {
		return false
	}
	if plan.LostProjectCount < 0 || plan.LostVaultCount < 0 || plan.LostOtherCount < 0 ||
		(plan.LossId != "") != (0 < plan.LostProjectCount+plan.LostVaultCount+plan.LostOtherCount) ||
		plan.LossId != "" && plan.KeepsFromN <= plan.SinceN {
		return false
	}
	idHex := func(id string) string {
		return strings.ReplaceAll(id, "-", "")
	}
	keyIds := map[string]bool{}
	voidKeyIds := map[string]bool{}
	for _, item := range plan.Items.getAll() {
		if item == nil || item.Kind == "" || len(item.Id) == 0 || !slices.Contains(sidecarRevokeEffectIds, item.Effect) {
			return false
		}
		itemId := hex.EncodeToString(item.Id)
		switch {
		case item.Effect == SidecarRevokeEffectKey:
			if item.Kind != SidecarRevokeEffectKey || keyIds[itemId] {
				return false
			}
			keyIds[itemId] = true
			continue
		case item.Effect == SidecarRevokeEffectVoid && item.Kind == SidecarRevokeEffectKey:
			voidKeyIds[itemId] = true
		case item.Effect == SidecarRevokeEffectPark && item.Kind == "device" && itemId == idHex(thisId):
			return false
		}
		if ask.reason == SidecarRevokeLost &&
			(item.Effect != SidecarRevokeEffectStands || item.Kind != "revocation" || itemId != idHex(device.SidecarId.String())) {
			// a lost device ends alone
			return false
		}
	}
	for keyId := range keyIds {
		if voidKeyIds[keyId] {
			// it is gone with the plan, and cannot be kept
			return false
		}
	}
	return true
}

// A plan's lines, those of one effect together, each key on while the plan can
// remove it: keys go only with the person's presence.
func sidecarRevokeRowsOf(plan *SidecarRevokePlan) []*SidecarRevokeRow {
	items := plan.Items.getAll()
	slices.SortStableFunc(items, func(a *SidecarRevokeItem, b *SidecarRevokeItem) int {
		return cmp.Compare(slices.Index(sidecarRevokeEffectIds, a.Effect), slices.Index(sidecarRevokeEffectIds, b.Effect))
	})
	rows := make([]*SidecarRevokeRow, 0, len(items))
	for i, item := range items {
		chosen := item.Effect == SidecarRevokeEffectKey && plan.Presence
		rows = append(rows, &SidecarRevokeRow{
			Key:       strconv.Itoa(i),
			EffectId:  item.Effect,
			KindId:    item.Kind,
			Name:      sidecarShownText(item.Name),
			IdText:    hex.EncodeToString(item.Id),
			CanChoose: chosen,
			On:        chosen,
			place:     i,
		})
	}
	return rows
}

// The devices as their list's source. Safe for concurrent use.
type sidecarOtherDevicePages struct {
	source sidecarOtherDevicesViewSource

	stateLock sync.Mutex
	rows      []*SidecarOtherDeviceRow
	others    *sidecarOtherDevices
}

func (self *sidecarOtherDevicePages) keep(rows []*SidecarOtherDeviceRow, others *sidecarOtherDevices) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows, self.others = rows, others
}

func (self *sidecarOtherDevicePages) kept() ([]*SidecarOtherDeviceRow, *sidecarOtherDevices) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.rows, self.others
}

// See sidecarListSource. The page's facts are the devices, by key.
func (self *sidecarOtherDevicePages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarOtherDeviceRow]) (*sidecarPage[SidecarOtherDeviceRow], error) {
	rows, others := self.kept()
	if request.from == nil || request.inclusive || others == nil {
		devices, err := self.source.devices(ctx)
		if err != nil {
			return nil, err
		}
		if rows, others, err = sidecarOtherDeviceRowsOf(devices); err != nil {
			return nil, err
		}
		self.keep(rows, others)
	}
	page := sidecarPageOf(rows, request, compareSidecarOtherDeviceRows)
	page.facts = others
	return page, nil
}

// The lines of the plan that is shown as their list's source. Safe for
// concurrent use.
type sidecarRevokeRowPages struct {
	stateLock sync.Mutex
	rows      []*SidecarRevokeRow
}

func (self *sidecarRevokeRowPages) set(rows []*SidecarRevokeRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

// See sidecarListSource.
func (self *sidecarRevokeRowPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarRevokeRow]) (*sidecarPage[SidecarRevokeRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarPageOf(self.rows, request, compareSidecarRevokeRows), nil
}

// One device's revocation inside the state. Immutable.
type sidecarDeviceRevocationState struct {
	device *SidecarDevice
	thisId string
	step   string
	ask    sidecarRevokeAsk
	plan   *SidecarRevokePlan
	// the plan's lines, with the person's choice of its keys
	rows        []*SidecarRevokeRow
	noPresence  bool
	refusalId   string
	refusalText string
}

func (self *sidecarDeviceRevocationState) refuse(refusalId string, text string) {
	self.step = SidecarRevokeStepRefused
	self.refusalId = refusalId
	self.refusalText = ""
	if text != refusalId {
		self.refusalText = sidecarShownText(text)
	}
}

func (self *sidecarDeviceRevocationState) name() string {
	if self.device.Name == "" && self.plan != nil {
		return sidecarShownText(self.plan.Name)
	}
	return sidecarShownText(self.device.Name)
}

func (self *sidecarDeviceRevocationState) canRevoke() bool {
	return self.step == SidecarRevokeStepPlan && self.plan != nil && !self.noPresence
}

type sidecarOtherDevicesViewState struct {
	read   sidecarRead
	window sidecarWindow[SidecarOtherDeviceRow]
	others *sidecarOtherDevices

	revocation        *sidecarDeviceRevocationState
	revocationVersion int64
	planRead          sidecarRead
	planWindow        sidecarWindow[SidecarRevokeRow]

	outcomeId   string
	outcomeName string
}

// Sets what the revocation is now, under a version of its own.
func (self *sidecarOtherDevicesViewState) setRevocation(revocation *sidecarDeviceRevocationState) {
	self.revocation = revocation
	self.revocationVersion += 1
	if revocation == nil || revocation.plan == nil {
		self.planRead = sidecarRead{}
		self.planWindow = sidecarWindow[SidecarRevokeRow]{}
	}
}

// Whether a revocation is being signed.
func (self *sidecarOtherDevicesViewState) revoking() bool {
	return self.revocation != nil && self.revocation.step == SidecarRevokeStepRevoking
}

type SidecarOtherDevicesViewController struct {
	*sidecarView[sidecarOtherDevicesViewState]
	source sidecarOtherDevicesViewSource

	// the goroutine's own
	devices  *sidecarOtherDevicePages
	list     *sidecarList[sidecarOtherDevicesViewState, SidecarOtherDeviceRow]
	planRows *sidecarRevokeRowPages
	planList *sidecarList[sidecarOtherDevicesViewState, SidecarRevokeRow]
	previews sidecarViewAsks
	revokes  sidecarViewSends
}

func newSidecarOtherDevicesViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarOtherDevicesViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarOtherDevicesViewController {
	self := &SidecarOtherDevicesViewController{
		source:   source,
		devices:  &sidecarOtherDevicePages{source: source},
		planRows: &sidecarRevokeRowPages{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarOtherDevicesViewState{}, sidecarViewHooks[sidecarOtherDevicesViewState]{
		member: member,
		left: func(state *sidecarOtherDevicesViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  func() { self.devices.keep(nil, nil) },
		forget: func(state *sidecarOtherDevicesViewState) {
			if state.read.hidden != "" {
				state.others = nil
			}
			if state.revocation != nil && (state.read.hidden != "" || state.revocation.step == SidecarRevokeStepReading) {
				// the plan that was asked for as the page went is not read any more
				state.setRevocation(nil)
			}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarOtherDevicesViewState, SidecarOtherDeviceRow]{
		source:      self.devices,
		settings:    listSettings,
		windowOf:    func(state *sidecarOtherDevicesViewState) *sidecarWindow[SidecarOtherDeviceRow] { return &state.window },
		readOf:      func(state *sidecarOtherDevicesViewState) *sidecarRead { return &state.read },
		compare:     compareSidecarOtherDeviceRows,
		newestFirst: true,
		setFacts:    func(state *sidecarOtherDevicesViewState, facts any) { state.others = facts.(*sidecarOtherDevices) },
	})
	self.planList = newSidecarList(self.sidecarView, sidecarListConfig[sidecarOtherDevicesViewState, SidecarRevokeRow]{
		source:      self.planRows,
		settings:    listSettings,
		windowOf:    func(state *sidecarOtherDevicesViewState) *sidecarWindow[SidecarRevokeRow] { return &state.planWindow },
		readOf:      func(state *sidecarOtherDevicesViewState) *sidecarRead { return &state.planRead },
		compare:     compareSidecarRevokeRows,
		newestFirst: true,
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarOtherDevicesViewController) AddListener(listener SidecarOtherDevicesViewListener) Sub {
	return self.listen(listener.OtherDevicesViewChanged)
}

func (self *SidecarOtherDevicesViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.do(func() { self.list.refresh(false) })
	})
	self.list.open()
}

// Reads the devices again: the person's Retry or pull.
func (self *SidecarOtherDevicesViewController) Refresh() {
	self.do(func() { self.list.refresh(true) })
}

func (self *SidecarOtherDevicesViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarOtherDevicesViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Begins to take the device of key away: the page asks whether the person still
// has it.
func (self *SidecarOtherDevicesViewController) Choose(key string) {
	self.do(func() {
		state := self.current()
		if state.others == nil || state.revoking() {
			return
		}
		device := state.others.byKey[key]
		if device == nil || device.State == SidecarDeviceRevoked && !sidecarRevokedOrdinary(device) {
			return
		}
		self.previews.drop()
		self.change(func(state *sidecarOtherDevicesViewState) {
			state.outcomeId = SidecarRevokeOutcomeNone
			state.outcomeName = ""
			revocation := &sidecarDeviceRevocationState{device: device, thisId: state.others.thisId, step: SidecarRevokeStepReason}
			if sidecarRevokedOrdinary(device) {
				// what is left to say of it is that it was lost or stolen
				revocation.ask.reason = SidecarRevokeCompromise
			}
			state.setRevocation(revocation)
		})
	})
}

// The person's answer: SidecarRevokeLost for a device they still have, or
// SidecarRevokeCompromise for one that is lost or stolen. An app calls it when
// they press the answer, and never for them.
func (self *SidecarOtherDevicesViewController) Answer(reasonId string) {
	if reasonId != SidecarRevokeLost && reasonId != SidecarRevokeCompromise {
		return
	}
	self.answer(func(revocation *sidecarDeviceRevocationState) {
		if !sidecarRevokedOrdinary(revocation.device) {
			revocation.ask.reason = reasonId
		}
	})
}

// When the person last had the device that is lost or stolen.
func (self *SidecarOtherDevicesViewController) SetHeldAt(heldAtMillis int64) {
	if heldAtMillis <= 0 {
		return
	}
	self.answer(func(revocation *sidecarDeviceRevocationState) {
		revocation.ask.heldAtMillis = heldAtMillis
	})
}

func (self *SidecarOtherDevicesViewController) answer(set func(revocation *sidecarDeviceRevocationState)) {
	self.do(func() {
		revocation := self.current().revocation
		if revocation == nil || revocation.step != SidecarRevokeStepReason {
			return
		}
		next := *revocation
		set(&next)
		if next.ask == revocation.ask {
			return
		}
		self.change(func(state *sidecarOtherDevicesViewState) {
			state.setRevocation(&next)
		})
	})
}

// Makes the plan for what the person answered. For one that is lost or stolen
// it can start earlier than the core proposes, at the position sinceN, else 0.
// Without an answer it does nothing.
func (self *SidecarOtherDevicesViewController) Preview(sinceN int64) {
	self.do(func() {
		if revocation := self.current().revocation; revocation != nil && revocation.step == SidecarRevokeStepReason {
			self.preview(revocation.ask.from(sinceN))
		}
	})
}

// Makes the plan again for the same reason, after a refusal.
func (self *SidecarOtherDevicesViewController) PreviewAgain() {
	self.do(func() {
		if state := self.current(); state.revocation != nil {
			self.preview(state.revocation.ask)
		}
	})
}

func (self *SidecarOtherDevicesViewController) preview(ask sidecarRevokeAsk) {
	state := self.current()
	if state.revocation == nil || state.revoking() || !ask.valid() {
		return
	}
	next := sidecarDeviceRevocationState{device: state.revocation.device, thisId: state.revocation.thisId, ask: ask}
	self.change(func(state *sidecarOtherDevicesViewState) {
		reading := next
		reading.step = SidecarRevokeStepReading
		state.setRevocation(&reading)
	})
	sidecarViewAsk(self.sidecarView, &self.previews, func(ctx context.Context) (*SidecarRevokePlan, error) {
		return self.source.preview(ctx, next.device, ask), nil
	}, func(plan *SidecarRevokePlan, err error) {
		switch {
		case err != nil || plan == nil:
			next.refuse(SidecarCodeUnavailable, "")
		case plan.Code != "":
			next.refuse(plan.Code, plan.Message)
		case !sidecarRevokePlanFits(plan, next.device, next.thisId, ask):
			// what it was asked for changed under it
			next.refuse(SidecarCodeRevokeStale, "")
		default:
			next.step = SidecarRevokeStepPlan
			next.plan = plan
			if plan.LossId != "" && next.device.KeepsFilesFromMillis < plan.KeepsFromMillis {
				// it brought in more since the devices were read
				device := *next.device
				device.KeepsFilesFromMillis = plan.KeepsFromMillis
				next.device = &device
			}
			next.rows = sidecarRevokeRowsOf(plan)
			next.noPresence = plan.Presence && !self.source.hasPresence()
			self.planRows.set(next.rows)
		}
		self.change(func(state *sidecarOtherDevicesViewState) {
			state.setRevocation(&next)
		})
		if next.plan != nil {
			self.planList.openNewest()
		}
	})
}

// Whether a key the plan offers is removed with the device.
func (self *SidecarOtherDevicesViewController) SetKeyOn(rowKey string, on bool) {
	self.do(func() {
		revocation := self.current().revocation
		if revocation == nil || revocation.step != SidecarRevokeStepPlan {
			return
		}
		at := slices.IndexFunc(revocation.rows, func(row *SidecarRevokeRow) bool { return row.Key == rowKey })
		if at < 0 || !revocation.rows[at].CanChoose || revocation.rows[at].On == on {
			return
		}
		row := *revocation.rows[at]
		row.On = on
		next := *revocation
		next.rows = slices.Clone(revocation.rows)
		next.rows[at] = &row
		self.planRows.set(next.rows)
		self.change(func(state *sidecarOtherDevicesViewState) {
			state.setRevocation(&next)
		})
		given := row
		self.planList.put(&given)
	})
}

// The plan's next lines, as the app comes near the end of those it shows.
func (self *SidecarOtherDevicesViewController) LoadMorePlan() {
	self.do(self.planList.loadOlder)
}

// The plan's lines before those shown.
func (self *SidecarOtherDevicesViewController) LoadPlanBefore() {
	self.do(self.planList.loadNewer)
}

// Back one step: from the plan or a refusal to the question, with what was
// answered there, and from the question to the devices. While it is being signed
// there is no way back.
func (self *SidecarOtherDevicesViewController) Back() {
	self.do(func() {
		state := self.current()
		if state.revocation == nil || state.revoking() {
			return
		}
		self.previews.drop()
		self.change(func(state *sidecarOtherDevicesViewState) {
			revocation := state.revocation
			if revocation.step == SidecarRevokeStepReason {
				state.setRevocation(nil)
				return
			}
			state.setRevocation(&sidecarDeviceRevocationState{
				device: revocation.device, thisId: revocation.thisId, step: SidecarRevokeStepReason, ask: revocation.ask,
			})
		})
	})
}

// Takes the device away by the plan that the revocation of that version shows.
// The app confirms it first. A plan that loses files is refused with
// SidecarCodeRevokeLosesFiles, and nothing is signed: see RevokeLosing.
func (self *SidecarOtherDevicesViewController) Revoke(revocationVersion int64) {
	self.RevokeLosing(revocationVersion, "")
}

// Revoke for a plan after which files no longer open on any device: lossId is
// the revocation's own. An app calls it once the person confirmed the counts it
// showed, and never for them.
func (self *SidecarOtherDevicesViewController) RevokeLosing(revocationVersion int64, lossId string) {
	self.do(func() {
		state := self.current()
		if state.revocation == nil || state.revocationVersion != revocationVersion || !state.revocation.canRevoke() {
			return
		}
		revocation := *state.revocation
		revocation.refusalId = ""
		keyIds := [][]byte{}
		for _, row := range revocation.rows {
			if row.CanChoose && row.On {
				keyId, _ := hex.DecodeString(row.IdText)
				keyIds = append(keyIds, keyId)
			}
		}
		self.change(func(state *sidecarOtherDevicesViewState) {
			revoking := revocation
			revoking.step = SidecarRevokeStepRevoking
			state.setRevocation(&revoking)
		})
		sidecarViewSend(self.sidecarView, &self.revokes, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.revoke(ctx, revocation.plan, keyIds, lossId), nil
		}, func(result *SidecarResult, err error) {
			self.revoked(&revocation, result, err)
		})
	})
}

// How a result's value begins when other admins must sign too.
const sidecarRevokeCosignPrefix = "authority_pending:"

func (self *SidecarOtherDevicesViewController) revoked(revocation *sidecarDeviceRevocationState, result *SidecarResult, err error) {
	outcomeId := SidecarRevokeOutcomeNone
	next := *revocation
	switch {
	case err != nil || result == nil:
		outcomeId = SidecarRevokeOutcomeUnknown
	case result.Ok && strings.HasPrefix(result.Value, sidecarRevokeCosignPrefix):
		outcomeId = SidecarRevokeOutcomeCosign
	case result.Ok && result.Value == "":
		outcomeId = SidecarRevokeOutcomeSending
	case result.Ok:
		outcomeId = SidecarRevokeOutcomeDone
	case result.Code == SidecarCodeUnavailable:
		// it may have been signed as the connection went
		outcomeId = SidecarRevokeOutcomeUnknown
	case result.Code == SidecarCodeRevokeCancelled:
		// nothing was signed: the plan stands, and the person may try again
		next.refusalId = result.Code
	default:
		next = sidecarDeviceRevocationState{device: revocation.device, thisId: revocation.thisId, ask: revocation.ask}
		next.refuse(result.Code, result.Message)
	}
	self.change(func(state *sidecarOtherDevicesViewState) {
		if outcomeId == SidecarRevokeOutcomeNone {
			state.setRevocation(&next)
			return
		}
		state.outcomeId = outcomeId
		state.outcomeName = revocation.name()
		state.setRevocation(nil)
	})
	self.list.refresh(false)
}

// The outcome's line was seen.
func (self *SidecarOtherDevicesViewController) DismissOutcome() {
	self.do(func() {
		self.change(func(state *sidecarOtherDevicesViewState) {
			state.outcomeId = SidecarRevokeOutcomeNone
			state.outcomeName = ""
		})
	})
}

// The revocation as it is shown, nil for none.
func (self *sidecarOtherDevicesViewState) shown(held *sidecarWindow[SidecarRevokeRow]) *SidecarDeviceRevocation {
	revocation := self.revocation
	if revocation == nil {
		return nil
	}
	shown := &SidecarDeviceRevocation{
		Version:          self.revocationVersion,
		DeviceKey:        revocation.device.SidecarId.String(),
		DeviceName:       revocation.name(),
		StepId:           revocation.step,
		Removed:          sidecarRevokedOrdinary(revocation.device),
		ReasonId:         revocation.ask.reason,
		HeldAtMillis:     revocation.ask.heldAtMillis,
		KeepsFromMillis:  revocation.device.KeepsFilesFromMillis,
		CanPreview:       revocation.step == SidecarRevokeStepReason && revocation.ask.from(0).valid(),
		SinceN:           revocation.ask.sinceN,
		Rows:             NewSidecarRevokeRowList(),
		NoPresence:       revocation.noPresence,
		CanRevoke:        revocation.canRevoke(),
		RefusalId:        revocation.refusalId,
		RefusalText:      revocation.refusalText,
		AnotherCanRevoke: self.others != nil && self.others.anotherCanRevoke(revocation.device),
	}
	shown.List = sidecarListWindowOf(&self.planWindow, held, shown.Rows.Add)
	if plan := revocation.plan; plan != nil {
		shown.SinceN = plan.SinceN
		shown.SinceAtMillis = plan.SinceMillis
		shown.SignatureCount = int64(plan.Signatures)
		shown.AsksPresence = plan.Presence
		shown.LostProjectCount = plan.LostProjectCount
		shown.LostVaultCount = plan.LostVaultCount
		shown.LostOtherCount = plan.LostOtherCount
		shown.LossId = plan.LossId
	}
	for _, row := range revocation.rows {
		switch row.EffectId {
		case SidecarRevokeEffectVoid:
			shown.VoidCount += 1
		case SidecarRevokeEffectPark:
			shown.ParkCount += 1
		case SidecarRevokeEffectReseal:
			shown.ResealCount += 1
		case SidecarRevokeEffectStands:
			shown.StandsCount += 1
		case SidecarRevokeEffectKey:
			shown.KeyCount += 1
			if row.On {
				shown.KeyOnCount += 1
			}
		}
	}
	return shown
}

// The page now, whole.
func (self *SidecarOtherDevicesViewController) GetSnapshot() *SidecarOtherDevicesSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its rows as what changed since the version the app holds.
func (self *SidecarOtherDevicesViewController) GetSnapshotSince(version int64) *SidecarOtherDevicesSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarOtherDeviceRow]
	var heldPlanWindow *sidecarWindow[SidecarRevokeRow]
	if held != nil {
		heldWindow = &held.window
		if held.revocation != nil {
			// without a revocation the app was given no window of its plan
			heldPlanWindow = &held.planWindow
		}
	}
	snapshot := &SidecarOtherDevicesSnapshot{
		Version:     nowVersion,
		Read:        state.read.snapshot(),
		Rows:        NewSidecarOtherDeviceRowList(),
		Revocation:  state.shown(heldPlanWindow),
		OutcomeId:   state.outcomeId,
		OutcomeName: state.outcomeName,
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	return snapshot
}
