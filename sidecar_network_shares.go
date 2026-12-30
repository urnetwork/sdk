//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_network_shares.go -- what the page of the shares with other networks draws (sidecar_network_shares_view_controller.go):
// devices, services and subnets that this network lets another one use, and what other networks let this one use.
//
// A network's name and a target's name are other people's words: draw them as text.

// Which side of a share this network is (SidecarNetworkShare.SideId). Keep these untyped so gomobile exports them on every
// app platform.
const (
	SidecarNetworkShareSideGiven = "given"
	SidecarNetworkShareSideTaken = "taken"
)

// Where a share stands (SidecarNetworkShare.StateId). One that this version doesn't know stays
// in the list by its network, with what ActIds offers.
const (
	// given: the invite's code works until InviteEndsAtMillis, and nobody entered it
	SidecarNetworkShareStateInvited = "invited"
	// given: another device made the invite, and turns it on
	SidecarNetworkShareStateInvitedElsewhere = "invited_elsewhere"
	// given: the other network accepted; an admin here compares the check number and turns it on
	SidecarNetworkShareStateAccepted = "accepted"
	// given: the other network couldn't take it, for ReasonId
	SidecarNetworkShareStateRefused = "refused"
	// given: it works, until EndsAtMillis. taken: this device may use it, until then
	SidecarNetworkShareStateOn = "on"
	// taken: accepting was cut off; the same code again finishes it
	SidecarNetworkShareStateUnfinished = "unfinished"
	// taken: the other network has to turn it on
	SidecarNetworkShareStateWaiting = "waiting"
	// taken: turned on, and this device hasn't asked to use it
	SidecarNetworkShareStateReady = "ready"
	// nobody ended it, and it carries nothing now, for ReasonId
	SidecarNetworkShareStatePaused = "paused"
	// it is over, for ReasonId
	SidecarNetworkShareStateEnded = "ended"
)

// Why a share is refused, paused or over (SidecarNetworkShare.ReasonId), "" for none.
const (
	SidecarNetworkShareReasonNoRoom   = "no_room"
	SidecarNetworkShareReasonTooLarge = "too_large"
	// paused: this network's plan doesn't have it now
	SidecarNetworkShareReasonOwnPlan = "own_plan"
	// paused: this network may not share now
	SidecarNetworkShareReasonOwnStanding = "own_standing"
	// paused by something in the other network, which isn't told
	SidecarNetworkShareReasonOtherNetwork = "other_network"
	// paused until KeyDeviceName is online
	SidecarNetworkShareReasonRenewal    = "renewal"
	SidecarNetworkShareReasonTime       = "time"
	SidecarNetworkShareReasonEndedThere = "ended_there"
	// ended by this network, while the device that holds its storage was offline: it is over for everybody, and leaves the
	// list by itself once StorageDeviceName is online
	SidecarNetworkShareReasonEndedHere = "ended_here"
	// ended: the person who made or accepted it left the network. paused: they are no admin now, and it goes on once they
	// are again
	SidecarNetworkShareReasonMakerLeft        = "maker_left"
	SidecarNetworkShareReasonAddressesChanged = "addresses_changed"
	SidecarNetworkShareReasonTargetsGone      = "targets_gone"
)

// What a person can do with a share (SidecarNetworkShare.ActIds, Ask).
const (
	SidecarNetworkShareActTurnOn   = "turn_on"
	SidecarNetworkShareActUse      = "use"
	SidecarNetworkShareActEnd      = "end"
	SidecarNetworkShareActWithdraw = "withdraw"
	SidecarNetworkShareActRemove   = "remove"
)

// How long a share that is turned on works (SidecarNetworkShareReview.Lifetimes, SetLifetime).
const (
	SidecarNetworkShareLifetimeHour  = "hour"
	SidecarNetworkShareLifetimeDay   = "day"
	SidecarNetworkShareLifetimeWeek  = "week"
	SidecarNetworkShareLifetimeMonth = "month"
)

// What URnetwork's servers learn by an act (SidecarNetworkShareReview.ServersLearnId): a line of the question, under what
// starts. Never what is shared, its addresses or its ports.
const (
	// that the two networks share, by which devices of this one, and until when
	SidecarNetworkShareServersLearnTurnOn = "turn_on"
	// that this device uses what the other network shares, and until when
	SidecarNetworkShareServersLearnUse = "use"
)

// Why the person can't give and take here (SidecarNetworkSharesSnapshot.BlockedId), "" where MayShare.
const (
	SidecarNetworkSharesBlockedNotAdmin = "not_admin"
	// this device only reads
	SidecarNetworkSharesBlockedDevice = "device"
	SidecarNetworkSharesBlockedPlan   = "plan"
)

// What a target is (SidecarNetworkShareTarget.KindId).
const (
	SidecarNetworkShareKindDevice  = "device"
	SidecarNetworkShareKindService = "service"
	SidecarNetworkShareKindSubnet  = "subnet"
)

// What a code that was entered offers (SidecarNetworkShareLook.StateId). Nothing is accepted in any of them.
const (
	SidecarNetworkShareLookReading = "reading"
	SidecarNetworkShareLookReady   = "ready"
	// wrong, used, withdrawn or too old
	SidecarNetworkShareLookNoCode = "no_code"
	// it is this network's own
	SidecarNetworkShareLookOwn = "own"
	// this network has no free addresses for it, or an address range in it is wider than any network takes
	SidecarNetworkShareLookNoRoom   = "no_room"
	SidecarNetworkShareLookTooLarge = "too_large"
	SidecarNetworkShareLookOffline  = "offline"
)

// What came of the last act (SidecarNetworkShareNotice.OutcomeId).
const (
	SidecarNetworkShareOutcomeInvited   = "invited"
	SidecarNetworkShareOutcomeAccepted  = "accepted"
	SidecarNetworkShareOutcomeOn        = "on"
	SidecarNetworkShareOutcomeUsing     = "using"
	SidecarNetworkShareOutcomeEnded     = "ended"
	SidecarNetworkShareOutcomeWithdrawn = "withdrawn"
	SidecarNetworkShareOutcomeRemoved   = "removed"
	// the share isn't what was shown any more; nothing was done
	SidecarNetworkShareOutcomeChanged = "changed"
	// the person's key or passkey wasn't used; nothing was done
	SidecarNetworkShareOutcomeNotConfirmed = "not_confirmed"
	// this person or device may not; nothing was done
	SidecarNetworkShareOutcomeNotAllowed = "not_allowed"
	SidecarNetworkShareOutcomePlan       = "plan"
	SidecarNetworkShareOutcomeStanding   = "standing"
	SidecarNetworkShareOutcomeNoRoom     = "no_room"
	SidecarNetworkShareOutcomeTooLarge   = "too_large"
	SidecarNetworkShareOutcomeNoCode     = "no_code"
	// the device that holds this network's storage is offline, and what was asked is kept there; nothing was done. Ending a
	// share never needs it
	SidecarNetworkShareOutcomeStorageOffline = "storage_offline"
	// there was no connection; nothing was done
	SidecarNetworkShareOutcomeOffline = "offline"
	// no answer came: the next read shows what became of it
	SidecarNetworkShareOutcomeUnsure = "unsure"
)

// One device, service or subnet of a share, or one that can be shared. Immutable.
type SidecarNetworkShareTarget struct {
	Key string `json:"key"`
	// the device's, the service's or the subnet's own word, "" where the other network's isn't known
	Name string `json:"name"`
	// the device that serves it, "" where the other network's isn't known
	DeviceName string `json:"device_name"`
	// a SidecarNetworkShareKind* value
	KindId string `json:"kind_id"`
	// what the giving network has it under, "" where this device doesn't know
	Address string `json:"address"`
	// "" for every one, or tcp or udp with its ports, such as "443" or "443, 8000-8080"
	Protocol string `json:"protocol"`
	Ports    string `json:"ports"`
	// where this network's devices reach what another one shares, "" for one given
	HereAddress string `json:"here_address"`
	// it is served no more, though the share stands
	IsGone bool `json:"is_gone"`
	// in a draft: it is picked
	IsOn bool `json:"is_on"`
}

type SidecarNetworkShareTargetList struct {
	exportedList[*SidecarNetworkShareTarget]
}

func NewSidecarNetworkShareTargetList() *SidecarNetworkShareTargetList {
	return &SidecarNetworkShareTargetList{exportedList: *newExportedList[*SidecarNetworkShareTarget]()}
}

// One share. Immutable: a change is another value with a higher Version.
type SidecarNetworkShare struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarNetworkShareSide* value
	SideId string `json:"side_id"`
	// where it stands, and why it is refused, paused or over, a SidecarNetworkShareReason* value
	StateId  string `json:"state_id"`
	ReasonId string `json:"reason_id"`
	// the other network, "" while nobody took the invite, and "" for a name that isn't known. The name is only what the
	// server says: draw NetworkId beside it wherever it stands
	NetworkName string                         `json:"network_name"`
	NetworkId   string                         `json:"network_id"`
	Targets     *SidecarNetworkShareTargetList `json:"targets"`
	// when it ends by itself, 0 while it isn't on
	EndsAtMillis int64 `json:"ends_at_millis"`
	// when an open invite's code stops working, 0 for none
	InviteEndsAtMillis int64 `json:"invite_ends_at_millis"`
	// the digits that both people see and compare, "" while nobody accepted
	CheckNumber string `json:"check_number"`
	// for one taken: the device that keeps it going, and when it pauses unless that comes online, 0 while that is far off
	KeyDeviceName string `json:"key_device_name"`
	DueAtMillis   int64  `json:"due_at_millis"`
	// with ended_here: the device that holds this network's storage, "" where its name isn't known
	StorageDeviceName string `json:"storage_device_name"`
	// SidecarNetworkShareAct* values to offer, in this order
	ActIds *StringList `json:"act_ids"`
	// one of them runs
	IsActing bool `json:"is_acting"`
	// with ended_here: what is left of its end asks for the person once more, so the end is offered again
	needsPerson bool
}

type SidecarNetworkShareList struct {
	exportedList[*SidecarNetworkShare]
}

func NewSidecarNetworkShareList() *SidecarNetworkShareList {
	return &SidecarNetworkShareList{exportedList: *newExportedList[*SidecarNetworkShare]()}
}

// A new share while the person picks what is in it.
type SidecarNetworkShareDraft struct {
	// names what is picked, for MakeInvite
	Revision int64 `json:"revision"`
	// what can be shared and has every word of Query, and a SidecarSize* value for how to draw it: SidecarSizeLarge, with
	// the search, also while there is a query. None, with no Query and not IsReading: no device of the network has an address
	// yet, which netshare_none says in the list's place, with what the person does about it
	Candidates *SidecarNetworkShareTargetList `json:"candidates"`
	SizeId     string                         `json:"size_id"`
	Query      string                         `json:"query"`
	// how many are picked, those that Query hides among them
	PickedCount int64 `json:"picked_count"`
	CanMake     bool  `json:"can_make"`
	IsMaking    bool  `json:"is_making"`
	// what can be shared is still read: Candidates says nothing yet
	IsReading bool `json:"is_reading"`
}

// An invite just made. Its code is shown this once and is kept nowhere: Copy marks it as a secret for a clipboard's history.
type SidecarNetworkShareInvite struct {
	// "" on ur.io, whose key origin shows it (InviteCode)
	Code         string                         `json:"code"`
	EndsAtMillis int64                          `json:"ends_at_millis"`
	Targets      *SidecarNetworkShareTargetList `json:"targets"`
}

// What an entered code offers. The other network isn't told of it.
type SidecarNetworkShareLook struct {
	// names what is shown, for Accept
	Revision int64 `json:"revision"`
	// a SidecarNetworkShareLook* value; the rest is there with ready, no_room and too_large
	StateId     string                         `json:"state_id"`
	NetworkName string                         `json:"network_name"`
	NetworkId   string                         `json:"network_id"`
	Targets     *SidecarNetworkShareTargetList `json:"targets"`
	// when the code stops working
	EndsAtMillis int64 `json:"ends_at_millis"`
	IsAccepting  bool  `json:"is_accepting"`
}

// The question before an act.
type SidecarNetworkShareReview struct {
	// names what is asked, for Confirm
	Revision int64 `json:"revision"`
	// a SidecarNetworkShareAct* value
	ActId string               `json:"act_id"`
	Share *SidecarNetworkShare `json:"share"`
	// turn_on alone: SidecarNetworkShareLifetime* values, the shortest first, and the one that is picked. Empty for others
	Lifetimes  *StringList `json:"lifetimes"`
	LifetimeId string      `json:"lifetime_id"`
	// what turn_on is about is still read: Confirm does nothing yet
	IsReading bool `json:"is_reading"`
	// what URnetwork's servers learn by it, a SidecarNetworkShareServersLearn* value, "" for nothing new
	ServersLearnId string `json:"servers_learn_id"`
}

// An act that waits for an approval: open that one as any other. After a yes the page goes on by itself.
type SidecarNetworkShareWaiting struct {
	ApprovalId string `json:"approval_id"`
	ActId      string `json:"act_id"`
	// the share's
	Key string `json:"key"`
}

// What came of the last act.
type SidecarNetworkShareNotice struct {
	// a SidecarNetworkShareOutcome* value
	OutcomeId string `json:"outcome_id"`
	// the act and the share it was about, "" and nil for none
	ActId string               `json:"act_id"`
	Share *SidecarNetworkShare `json:"share"`
}

// What the page draws. At most one of Draft, Invite, Look and Review is there.
type SidecarNetworkSharesSnapshot struct {
	Version int64 `json:"version"`
	// empty while there is no share in either direction
	Read *SidecarReadState `json:"read"`
	// whether to offer a new share and the entry of a code, and why not, a SidecarNetworkSharesBlocked* value
	MayShare  bool   `json:"may_share"`
	BlockedId string `json:"blocked_id"`
	// each in one steady order
	Given      *SidecarNetworkShareList `json:"given"`
	Taken      *SidecarNetworkShareList `json:"taken"`
	GivenCount int64                    `json:"given_count"`
	TakenCount int64                    `json:"taken_count"`
	// the lists lack some: there are more than they hold, or a part can't be read now
	IsCut bool `json:"is_cut"`
	// the share that Select opened, nil for none. SelectedGone: it isn't in the list any more, so leave its page
	Selected     *SidecarNetworkShare `json:"selected"`
	SelectedGone bool                 `json:"selected_gone"`
	// nil for none
	Draft   *SidecarNetworkShareDraft   `json:"draft"`
	Invite  *SidecarNetworkShareInvite  `json:"invite"`
	Look    *SidecarNetworkShareLook    `json:"look"`
	Review  *SidecarNetworkShareReview  `json:"review"`
	Waiting *SidecarNetworkShareWaiting `json:"waiting"`
	Notice  *SidecarNetworkShareNotice  `json:"notice"`
}

type SidecarNetworkSharesListener interface {
	NetworkSharesChanged()
}
