//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_standing_approvals_view_controller.go -- Settings > Approvals > Lasting approvals: everything the person
// approved that lasts, whichever computer it was for and whichever device they approved it on, each with Take back, and
// what was taken back. One of the person's own devices or the network's admin alone can end some of it: the row says which.
//
// Every name in a row is somebody else's word: draw it as text.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// What was approved (SidecarStandingApproval.KindId). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// a program's shared link
	SidecarStandingKindProgramShare = "program_share"
	// a program's schedule
	SidecarStandingKindProgramSchedule = "program_schedule"
	// a git repository that the person's agents may use
	SidecarStandingKindRepository = "repository"
	// "Always finish work in this repository"
	SidecarStandingKindAlwaysFinish = "always_finish"
	// one yes for several uses of one action, which ActionId names
	SidecarStandingKindTemplate = "template"
	// a device's listener on a name
	SidecarStandingKindListen = "listen"
	// a name that a device publishes to the internet
	SidecarStandingKindPublish = "publish"
	// a device's way to a port of another one
	SidecarStandingKindForward = "forward"
	// a device's way to a subnet through another one
	SidecarStandingKindRoute = "route"
	// a device's shell on another one
	SidecarStandingKindDevice = "device_access"
	// another network's way to something of this one, or this one's to theirs
	SidecarStandingKindNetwork = "network_share"
	// any other right of a device
	SidecarStandingKindAccess = "access"
	// a port or a subnet of a device that the network's other devices reach
	SidecarStandingKindExpose = "expose"
	// how a device reaches the internet, EgressModeId; Take back sets it to automatic, and asks for one more yes
	SidecarStandingKindEgress = "egress"
	// a group's mail address, whose members read what comes to it; Take back deletes it, and asks for one more yes
	SidecarStandingKindGroupAddress = "group_address"
	// a higher spending limit of the agent ForAgentId, for a PeriodId; Name is the limit
	SidecarStandingKindSpendingLimit = "spending_limit"
	// one device's mail to a domain whose mail server can't be authenticated; Name is the domain
	SidecarStandingKindMailServer = "mail_server"
	// an assistant outside URnetwork, such as Claude, that uses the network through the computer DeviceId until
	// ExpiresAtMillis; Name is what it calls itself. Settings > Agents > Assistants shows these alone
	// (SidecarAssistantsViewController)
	SidecarStandingKindAssistant = "assistant"
)

// How a device reaches the internet by an approval (SidecarStandingApproval.EgressModeId).
const (
	// through the network's own devices alone
	SidecarStandingEgressExits = "exits"
	// not at all
	SidecarStandingEgressNone = "none"
)

// What a higher limit is for (SidecarStandingApproval.PeriodId).
const (
	SidecarStandingPeriodDay   = "day"
	SidecarStandingPeriodMonth = "month"
)

// The groups a list of 13 to 100 is drawn in, in this order, and the filters of a longer one
// (SidecarStandingApproval.GroupId, SetFilter).
const (
	SidecarStandingGroupPrograms     = "programs"
	SidecarStandingGroupRepositories = "repositories"
	SidecarStandingGroupRepeated     = "repeated"
	SidecarStandingGroupDevices      = "devices"
	SidecarStandingGroupNetworks     = "networks"
	SidecarStandingGroupAssistants   = "assistants"
)

var sidecarStandingGroupIds = []string{
	SidecarStandingGroupAssistants, SidecarStandingGroupPrograms, SidecarStandingGroupRepositories, SidecarStandingGroupRepeated,
	SidecarStandingGroupDevices, SidecarStandingGroupNetworks,
}

// Why this device doesn't offer Take back on a row (SidecarStandingApproval.BlockedId), "" where it does.
const (
	// it is taken back on another device of the person's: EndsOnDeviceName
	SidecarStandingBlockedElsewhere = "elsewhere"
	// an admin of the network takes it back
	SidecarStandingBlockedAdmin = "admin"
	// this device may take nothing back, such as one that only reads
	SidecarStandingBlockedDevice = "device"
	// another person of the Team approved it, and takes it back
	SidecarStandingBlockedApprover = "approver"
)

// What came of the last Take back (SidecarStandingNotice.OutcomeId).
const (
	// it ended: the next use is asked about, or refused
	SidecarStandingOutcomeDone = "done"
	// it ended, and the history doesn't say so yet
	SidecarStandingOutcomeDoneUntold = "done_untold"
	// it stands until the person says yes to one more request, which waits under Approvals now; it ends with that yes
	SidecarStandingOutcomeAsks = "asks"
	// it had ended already
	SidecarStandingOutcomeGone = "gone"
	// another device or person takes it back; nothing changed
	SidecarStandingOutcomeElsewhere = "elsewhere"
	// this device may take nothing back; nothing changed
	SidecarStandingOutcomeDevice = "device"
	// it can't be read now, so nothing was taken back
	SidecarStandingOutcomeUnread = "unread"
	// there was no connection; nothing changed
	SidecarStandingOutcomeOffline = "offline"
	// the person's key or passkey wasn't used; nothing changed
	SidecarStandingOutcomeNotConfirmed = "not_confirmed"
	// this browser has no passkey for it; nothing changed
	SidecarStandingOutcomeNoKey = "no_key"
	// no answer came. The next read settles it, as done or still_there
	SidecarStandingOutcomeUnsure = "unsure"
	// no answer came, and it stands still: offer Take back again
	SidecarStandingOutcomeStillThere = "still_there"
)

// One approval that lasts. Immutable: a change is another value with a higher Version.
type SidecarStandingApproval struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarStandingKind* value, or one that this version doesn't know: draw it as another approval, with Take back
	KindId string `json:"kind_id"`
	// a SidecarStandingGroup* value
	GroupId string `json:"group_id"`
	// the program, the repository, the socket or the host it is for; "" where this device can't tell
	Name string `json:"name"`
	// the host of a shared link, "" for none
	HostName string `json:"host_name"`
	// the action that a template repeats, a request's ActionId (SidecarApprovalDetail)
	ActionId  string `json:"action_id"`
	ProgramId string `json:"program_id"`
	// the computer it was approved for, "" for none on record
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// the device that access goes to, "" for none
	TargetDeviceId   string `json:"target_device_id"`
	TargetDeviceName string `json:"target_device_name"`
	// the other network of a share, "" for none
	NetworkId string `json:"network_id"`
	// who asked, "" for the person themselves or for nobody on record. AgentName is "" for an agent that isn't open here
	AgentId   string `json:"agent_id"`
	AgentName string `json:"agent_name"`
	RunId     string `json:"run_id"`
	// the agent whose limit it is, "" for none, and the limit's SidecarStandingPeriod* value
	ForAgentId   string `json:"for_agent_id"`
	ForAgentName string `json:"for_agent_name"`
	PeriodId     string `json:"period_id"`
	// a SidecarStandingEgress* value, "" for every other kind
	EgressModeId string `json:"egress_mode_id"`
	// it was asked for in a run that had read content from outside
	Tainted bool `json:"tainted"`
	// the device the person approved it on, and when; "" and 0 where nothing on record says so
	ApprovedOnDeviceId   string `json:"approved_on_device_id"`
	ApprovedOnDeviceName string `json:"approved_on_device_name"`
	ApprovedAtMillis     int64  `json:"approved_at_millis"`
	// it was approved on the computer that asked, with the key held there
	ApprovedWithOwnKey bool `json:"approved_with_own_key"`
	// when it ends by itself; 0 for one that lasts until it is taken back
	ExpiresAtMillis int64 `json:"expires_at_millis"`
	// a template's uses and those left; 0 for every other kind
	UseCount     int64 `json:"use_count"`
	UseLeftCount int64 `json:"use_left_count"`
	// agents on the person's cloud computers may use the repository too
	CloudComputers bool `json:"cloud_computers"`
	// what an assistant may do, false and "" for every other kind: the parts it reads, whether it may also change things
	// there, and where its sign-in returned to, which is a site, "this computer" or an app such as cursor://
	ReadsFiles    bool   `json:"reads_files"`
	ReadsMail     bool   `json:"reads_mail"`
	ReadsSessions bool   `json:"reads_sessions"`
	ReadsNetwork  bool   `json:"reads_network"`
	MayChange     bool   `json:"may_change"`
	AssistantSite string `json:"assistant_site"`
	// whether to offer Take back, and why not: a SidecarStandingBlocked* value, "" while it is offered or runs
	CanTakeBack      bool   `json:"can_take_back"`
	BlockedId        string `json:"blocked_id"`
	EndsOnDeviceName string `json:"ends_on_device_name"`
	// Take back runs
	IsTakingBack bool `json:"is_taking_back"`
	// what came of the last Take back here that left it standing, a SidecarStandingOutcome* value; "" for none
	OutcomeId string `json:"outcome_id"`
}

type SidecarStandingApprovalList struct {
	exportedList[*SidecarStandingApproval]
}

func NewSidecarStandingApprovalList() *SidecarStandingApprovalList {
	return &SidecarStandingApprovalList{exportedList: *newExportedList[*SidecarStandingApproval]()}
}

// One that was taken back, by which device and when.
type SidecarStandingApprovalEnded struct {
	Key           string                   `json:"key"`
	Approval      *SidecarStandingApproval `json:"approval"`
	EndedOnId     string                   `json:"ended_on_id"`
	EndedOnName   string                   `json:"ended_on_name"`
	EndedAtMillis int64                    `json:"ended_at_millis"`
}

type SidecarStandingApprovalEndedList struct {
	exportedList[*SidecarStandingApprovalEnded]
}

func NewSidecarStandingApprovalEndedList() *SidecarStandingApprovalEndedList {
	return &SidecarStandingApprovalEndedList{exportedList: *newExportedList[*SidecarStandingApprovalEnded]()}
}

// How many approvals of a group stand, whatever the filter and the search.
type SidecarStandingApprovalGroup struct {
	GroupId string `json:"group_id"`
	Count   int64  `json:"count"`
}

type SidecarStandingApprovalGroupList struct {
	exportedList[*SidecarStandingApprovalGroup]
}

func NewSidecarStandingApprovalGroupList() *SidecarStandingApprovalGroupList {
	return &SidecarStandingApprovalGroupList{exportedList: *newExportedList[*SidecarStandingApprovalGroup]()}
}

// The question before an approval is taken back.
type SidecarStandingApprovalReview struct {
	// names what is asked about, for Confirm
	Revision string                   `json:"revision"`
	Approval *SidecarStandingApproval `json:"approval"`
}

// What came of the last Take back.
type SidecarStandingNotice struct {
	// a SidecarStandingOutcome* value
	OutcomeId string                   `json:"outcome_id"`
	Approval  *SidecarStandingApproval `json:"approval"`
}

// What the page draws.
type SidecarStandingApprovalsSnapshot struct {
	Version int64 `json:"version"`
	// empty when nothing stands, also while Ended has rows. A list that can't be read whole is never empty
	Read *SidecarReadState `json:"read"`
	// how many stand, and a SidecarSize* value for how to draw them: SidecarSizeLarge, with the filters and the search, also
	// while one of them is on
	ApprovalCount int64  `json:"approval_count"`
	SizeId        string `json:"size_id"`
	// the groups that have any, and the one that FilterId names, in their order
	Groups *SidecarStandingApprovalGroupList `json:"groups"`
	// the group and the words that are shown alone, "" for all
	FilterId string `json:"filter_id"`
	Query    string `json:"query"`
	// how many match both, and the first of them: the newest first, and by group at SidecarSizeMedium. More when LoadMore
	// shows more
	MatchCount    int64                        `json:"match_count"`
	Approvals     *SidecarStandingApprovalList `json:"approvals"`
	MoreApprovals bool                         `json:"more_approvals"`
	// the SidecarStandingKind* values that can't be read now: the list says nothing about them
	UnreadKindIds *StringList `json:"unread_kind_ids"`
	// older approvals stand than the list can hold: ApprovalCount is the least
	IsCut bool `json:"is_cut"`
	// those taken back that match the filter and the search, the newest first
	Ended      *SidecarStandingApprovalEndedList `json:"ended"`
	EndedCount int64                             `json:"ended_count"`
	MoreEnded  bool                              `json:"more_ended"`
	// the approval that Select opened, nil for none. SelectedGone: it isn't in the list any more, so leave its page
	Selected     *SidecarStandingApproval `json:"selected"`
	SelectedGone bool                     `json:"selected_gone"`
	// nil for none
	Review *SidecarStandingApprovalReview `json:"review"`
	Notice *SidecarStandingNotice         `json:"notice"`
}

type SidecarStandingApprovalsListener interface {
	StandingApprovalsChanged()
}

// The tunables of the page.
type sidecarStandingApprovalsSettings struct {
	View *sidecarViewSettings
	// How many approvals each LoadMore shows. A list that is drawn in groups is always whole (SidecarSizeMedium).
	PageCount int
	// How many of those taken back each LoadMoreEnded shows.
	EndedPageCount int
}

func defaultSidecarStandingApprovalsSettings() *sidecarStandingApprovalsSettings {
	return &sidecarStandingApprovalsSettings{
		View:           defaultSidecarViewSettings(),
		PageCount:      sidecarSizeMediumCount,
		EndedPageCount: 20,
	}
}

// What one read found. Its rows have no Version yet, and are only read.
type sidecarStandingReading struct {
	// the newest first
	approvals     []*SidecarStandingApproval
	ended         []*SidecarStandingApprovalEnded
	unreadKindIds []string
	isCut         bool
}

// Where the approvals are. Safe for concurrent use.
type sidecarStandingApprovalsSource interface {
	// calls changed, on any goroutine, for what may have changed the list
	follow(changed func()) Sub
	read(ctx context.Context) (*sidecarStandingReading, error)
	// takes back what stands under key, as the person's own act: they confirmed it on the screen. A
	// SidecarStandingOutcome* value for what came of it. An error is an answer that did not come
	takeBack(ctx context.Context, key string) (outcomeId string, err error)
}

type sidecarStandingApprovalsState struct {
	read sidecarRead
	// immutable rows: one that didn't change is the same value
	approvals     []*SidecarStandingApproval
	ended         []*SidecarStandingApprovalEnded
	unreadKindIds []string
	isCut         bool

	filterId   string
	query      string
	shown      int
	endedShown int

	selectedKey string
	// as it was last read, and that it isn't in the list any more
	selected     *SidecarStandingApproval
	selectedGone bool
	review       *SidecarStandingApproval
	notice       *SidecarStandingNotice
}

// The page's controller. Safe for concurrent use.
type SidecarStandingApprovalsViewController struct {
	*sidecarView[sidecarStandingApprovalsState]
	source   sidecarStandingApprovalsSource
	settings *sidecarStandingApprovalsSettings

	// the rest is the view's goroutine's
	news   sidecarViewPace
	reader sidecarReader[sidecarStandingApprovalsState, *sidecarStandingReading]
	takes  sidecarViewSends
	// the versions given so far
	versionCount int64
	// those whose Take back runs, and what came of it where that left them standing, by key
	taking   map[string]bool
	outcomes map[string]string
}

func newSidecarStandingApprovalsViewController(
	ownerCtx context.Context,
	source sidecarStandingApprovalsSource,
	member sidecarViewMember,
	settings *sidecarStandingApprovalsSettings,
) *SidecarStandingApprovalsViewController {
	self := &SidecarStandingApprovalsViewController{
		source:   source,
		settings: settings,
		taking:   map[string]bool{},
		outcomes: map[string]string{},
	}
	opening := sidecarStandingApprovalsState{shown: settings.PageCount, endedShown: settings.EndedPageCount}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, opening, sidecarViewHooks[sidecarStandingApprovalsState]{
		member: member,
		left: func(state *sidecarStandingApprovalsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.follow, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		stop: func() { self.reader.drop() },
		forget: func(state *sidecarStandingApprovalsState) {
			// a question isn't answered by whoever opens the page next
			state.review = nil
			if state.read.hidden != "" {
				state.approvals, state.ended, state.unreadKindIds, state.isCut = nil, nil, nil, false
				state.selected, state.notice = nil, nil
			}
		},
	})
	self.reader = sidecarReader[sidecarStandingApprovalsState, *sidecarStandingReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarStandingApprovalsState) *sidecarRead { return &state.read },
		read:   source.read,
		set:    self.set,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStandingApprovalsViewController) AddListener(listener SidecarStandingApprovalsListener) Sub {
	return self.listen(listener.StandingApprovalsChanged)
}

// Sets an answer in state. For the state's change.
func (self *SidecarStandingApprovalsViewController) set(state *sidecarStandingApprovalsState, reading *sidecarStandingReading) (empty bool) {
	held := map[string]*SidecarStandingApproval{}
	for _, approval := range state.approvals {
		held[approval.Key] = approval
	}
	approvals := make([]*SidecarStandingApproval, 0, len(reading.approvals))
	stands := map[string]*SidecarStandingApproval{}
	isRead := map[string]bool{}
	for _, read := range reading.approvals {
		isRead[read.Key] = true
	}
	for key, outcomeId := range self.outcomes {
		if !isRead[key] {
			delete(self.outcomes, key)
		} else if outcomeId == SidecarStandingOutcomeUnsure {
			self.outcomes[key] = SidecarStandingOutcomeStillThere
		}
	}
	for _, read := range reading.approvals {
		if stands[read.Key] != nil {
			// a key names one row, so what is taken back is what was shown
			continue
		}
		approval := self.settled(read, held[read.Key])
		stands[approval.Key] = approval
		approvals = append(approvals, approval)
	}
	state.approvals, state.unreadKindIds, state.isCut = approvals, reading.unreadKindIds, reading.isCut
	heldEnded := map[string]*SidecarStandingApprovalEnded{}
	for _, ended := range state.ended {
		heldEnded[ended.Key] = ended
	}
	state.ended = make([]*SidecarStandingApprovalEnded, 0, len(reading.ended))
	for _, ended := range reading.ended {
		if held := heldEnded[ended.Key]; held != nil && sidecarViewEqual(held, ended) {
			ended = held
		}
		state.ended = append(state.ended, ended)
	}
	if state.review != nil {
		// the question is about what stands now, under a new Revision where it changed
		state.review = stands[state.review.Key]
		if state.review != nil && !state.review.CanTakeBack {
			state.review = nil
		}
	}
	state.selectNow(true)
	if notice := state.notice; notice != nil && notice.OutcomeId == SidecarStandingOutcomeUnsure && !slices.Contains(reading.unreadKindIds, notice.Approval.KindId) {
		if stands[notice.Approval.Key] != nil {
			state.notice = &SidecarStandingNotice{OutcomeId: SidecarStandingOutcomeStillThere, Approval: notice.Approval}
		} else if !reading.isCut {
			state.notice = &SidecarStandingNotice{OutcomeId: SidecarStandingOutcomeDone, Approval: notice.Approval}
		}
	}
	return len(approvals) == 0 && len(reading.unreadKindIds) == 0 && !reading.isCut
}

// read as the page has it: with its Take back where that runs, and the held value itself when nothing changed.
func (self *SidecarStandingApprovalsViewController) settled(read *SidecarStandingApproval, held *SidecarStandingApproval) *SidecarStandingApproval {
	next := *read
	next.IsTakingBack = self.taking[read.Key]
	next.CanTakeBack = read.BlockedId == "" && !next.IsTakingBack
	next.OutcomeId = self.outcomes[read.Key]
	if held != nil {
		next.Version = held.Version
		if next == *held {
			return held
		}
	}
	self.versionCount += 1
	next.Version = self.versionCount
	return &next
}

// Reads the list again: the person's Retry or pull.
func (self *SidecarStandingApprovalsViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Shows one group alone, a SidecarStandingGroup* value, "" for all.
func (self *SidecarStandingApprovalsViewController) SetFilter(groupId string) {
	self.do(func() {
		if groupId != "" && !slices.Contains(sidecarStandingGroupIds, groupId) || self.current().filterId == groupId {
			return
		}
		self.change(func(state *sidecarStandingApprovalsState) {
			state.filterId = groupId
			state.shown, state.endedShown = self.settings.PageCount, self.settings.EndedPageCount
		})
	})
}

// Shows those that have every word of query in a name, "" for all.
func (self *SidecarStandingApprovalsViewController) SetQuery(query string) {
	self.do(func() {
		if self.current().query == query {
			return
		}
		self.change(func(state *sidecarStandingApprovalsState) {
			state.query = query
			state.shown, state.endedShown = self.settings.PageCount, self.settings.EndedPageCount
		})
	})
}

func (self *SidecarStandingApprovalsViewController) LoadMore() {
	self.do(func() {
		self.change(func(state *sidecarStandingApprovalsState) {
			if state.shown < len(state.approvals) {
				state.shown += self.settings.PageCount
			}
		})
	})
}

func (self *SidecarStandingApprovalsViewController) LoadMoreEnded() {
	self.do(func() {
		self.change(func(state *sidecarStandingApprovalsState) {
			if state.endedShown < len(state.ended) {
				state.endedShown += self.settings.EndedPageCount
			}
		})
	})
}

// Opens the page of one approval, "" to leave it.
func (self *SidecarStandingApprovalsViewController) Select(key string) {
	self.do(func() {
		self.change(func(state *sidecarStandingApprovalsState) {
			if state.selectedKey != key {
				state.selectedKey, state.selected = key, nil
			}
			state.selectNow(state.read.answered)
		})
	})
}

// Finds the opened approval in the list, which was answered once or not. While its kind can't be read it stays as it was.
// For the state's change.
func (self *sidecarStandingApprovalsState) selectNow(answered bool) {
	approval := self.approvalOf(self.selectedKey)
	if approval == nil && self.selected != nil && slices.Contains(self.unreadKindIds, self.selected.KindId) {
		return
	}
	self.selected = approval
	self.selectedGone = self.selectedKey != "" && approval == nil && answered
}

// Asks before the approval of key is taken back.
func (self *SidecarStandingApprovalsViewController) AskTakeBack(key string) {
	self.do(func() {
		approval := self.current().approvalOf(key)
		if approval == nil || !approval.CanTakeBack {
			return
		}
		if self.outcomes[key] != "" {
			delete(self.outcomes, key)
			approval = self.renew(key)
		}
		self.change(func(state *sidecarStandingApprovalsState) { state.review, state.notice = approval, nil })
	})
}

// Leaves the question with nothing done.
func (self *SidecarStandingApprovalsViewController) CancelReview() {
	self.do(func() {
		self.change(func(state *sidecarStandingApprovalsState) { state.review = nil })
	})
}

func (self *SidecarStandingApprovalsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarStandingApprovalsState) { state.notice = nil })
	})
}

// Takes back what the open question asks about, by its Revision. Nothing for another one: the approval changed since,
// and the question is about what it is now.
func (self *SidecarStandingApprovalsViewController) Confirm(revision string) {
	self.do(func() {
		approval := self.current().review
		if approval == nil || approval.revision() != revision || self.taking[approval.Key] {
			return
		}
		key := approval.Key
		self.taking[key] = true
		self.renew(key)
		self.change(func(state *sidecarStandingApprovalsState) { state.review = nil })
		sidecarViewSend(self.sidecarView, &self.takes, func(ctx context.Context) (string, error) {
			return self.source.takeBack(ctx, key)
		}, func(outcomeId string, err error) {
			delete(self.taking, key)
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			if err != nil {
				outcomeId = SidecarStandingOutcomeUnsure
			}
			ended := outcomeId == SidecarStandingOutcomeDone || outcomeId == SidecarStandingOutcomeDoneUntold || outcomeId == SidecarStandingOutcomeGone
			if !ended {
				self.outcomes[key] = outcomeId
				self.renew(key)
			}
			self.change(func(state *sidecarStandingApprovalsState) {
				state.notice = &SidecarStandingNotice{OutcomeId: outcomeId, Approval: approval}
				if !ended {
					return
				}
				state.approvals = slices.DeleteFunc(slices.Clone(state.approvals), func(approval *SidecarStandingApproval) bool { return approval.Key == key })
				state.read.empty = len(state.approvals) == 0 && len(state.unreadKindIds) == 0 && !state.isCut
				if state.selectedKey == key {
					state.selected, state.selectedGone = nil, true
				}
			})
			// a read from now on: one that began before may still have it
			if !self.stopped {
				self.reader.drop()
				self.reader.ask(false)
			}
		})
	})
}

// Shows the row of key with what became of its Take back. The row, nil for none.
func (self *SidecarStandingApprovalsViewController) renew(key string) *SidecarStandingApproval {
	self.change(func(state *sidecarStandingApprovalsState) {
		i := slices.IndexFunc(state.approvals, func(approval *SidecarStandingApproval) bool { return approval.Key == key })
		if i < 0 {
			return
		}
		state.approvals = slices.Clone(state.approvals)
		state.approvals[i] = self.settled(state.approvals[i], state.approvals[i])
		state.selectNow(true)
	})
	return self.current().approvalOf(key)
}

// Names what a question asks about: another row of the same key is another question.
func (self *SidecarStandingApproval) revision() string {
	return self.Key + "@" + strconv.FormatInt(self.Version, 10)
}

func (self *sidecarStandingApprovalsState) approvalOf(key string) *SidecarStandingApproval {
	for _, approval := range self.approvals {
		if key != "" && approval.Key == key {
			return approval
		}
	}
	return nil
}

// Whether a row of the filter has every one of words.
func (self *SidecarStandingApproval) matches(filterId string, words []string) bool {
	if filterId != "" && self.GroupId != filterId {
		return false
	}
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(strings.Join([]string{
		self.Name, self.HostName, self.ActionId, self.DeviceName, self.TargetDeviceName, self.AgentName, self.ApprovedOnDeviceName, self.NetworkId, self.AssistantSite,
	}, "\n"))
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
}

// The group a kind is drawn in. One that this version doesn't know is among the devices' rights, which it can only add to.
func sidecarStandingGroupOf(kindId string) string {
	switch kindId {
	case SidecarStandingKindProgramShare, SidecarStandingKindProgramSchedule:
		return SidecarStandingGroupPrograms
	case SidecarStandingKindRepository, SidecarStandingKindAlwaysFinish:
		return SidecarStandingGroupRepositories
	case SidecarStandingKindTemplate:
		return SidecarStandingGroupRepeated
	case SidecarStandingKindNetwork:
		return SidecarStandingGroupNetworks
	case SidecarStandingKindAssistant:
		return SidecarStandingGroupAssistants
	}
	return SidecarStandingGroupDevices
}

// The page as it is now, never nil.
func (self *SidecarStandingApprovalsViewController) GetSnapshot() *SidecarStandingApprovalsSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version)
}

func (self *sidecarStandingApprovalsState) snapshot(version int64) *SidecarStandingApprovalsSnapshot {
	snapshot := &SidecarStandingApprovalsSnapshot{
		Version:       version,
		Read:          self.read.snapshot(),
		ApprovalCount: int64(len(self.approvals)),
		SizeId:        sidecarSizeOf(len(self.approvals)),
		Groups:        NewSidecarStandingApprovalGroupList(),
		FilterId:      self.filterId,
		Query:         self.query,
		Approvals:     NewSidecarStandingApprovalList(),
		UnreadKindIds: NewStringList(),
		IsCut:         self.isCut,
		Ended:         NewSidecarStandingApprovalEndedList(),
		Selected:      self.selected.copied(),
		SelectedGone:  self.selectedGone,
	}
	snapshot.UnreadKindIds.addAll(self.unreadKindIds...)
	words := strings.Fields(strings.ToLower(self.query))
	groupApprovals := map[string][]*SidecarStandingApproval{}
	matched := []*SidecarStandingApproval{}
	groupCounts := map[string]int64{}
	for _, approval := range self.approvals {
		groupCounts[approval.GroupId] += 1
		if approval.matches(self.filterId, words) {
			matched = append(matched, approval)
			groupApprovals[approval.GroupId] = append(groupApprovals[approval.GroupId], approval)
		}
	}
	if self.filterId != "" || self.query != "" {
		// a list that shrank keeps what the person needs to see all of it again
		snapshot.SizeId = SidecarSizeLarge
	}
	if snapshot.SizeId == SidecarSizeMedium {
		matched = matched[:0]
		for _, groupId := range sidecarStandingGroupIds {
			matched = append(matched, groupApprovals[groupId]...)
		}
	}
	for _, groupId := range sidecarStandingGroupIds {
		if count := groupCounts[groupId]; 0 < count || groupId == self.filterId {
			snapshot.Groups.Add(&SidecarStandingApprovalGroup{GroupId: groupId, Count: count})
		}
	}
	snapshot.MatchCount = int64(len(matched))
	for _, approval := range matched[:min(self.shown, len(matched))] {
		snapshot.Approvals.Add(approval.copied())
	}
	snapshot.MoreApprovals = self.shown < len(matched)
	for _, ended := range self.ended {
		if !ended.Approval.matches(self.filterId, words) {
			continue
		}
		snapshot.EndedCount += 1
		if snapshot.EndedCount <= int64(self.endedShown) {
			shown := *ended
			shown.Approval = ended.Approval.copied()
			snapshot.Ended.Add(&shown)
		}
	}
	snapshot.MoreEnded = int64(self.endedShown) < snapshot.EndedCount
	if self.review != nil {
		snapshot.Review = &SidecarStandingApprovalReview{Revision: self.review.revision(), Approval: self.review.copied()}
	}
	if self.notice != nil {
		snapshot.Notice = &SidecarStandingNotice{OutcomeId: self.notice.OutcomeId, Approval: self.notice.Approval.copied()}
	}
	return snapshot
}

// A value of its own for an app, which could write to it. nil for nil.
func (self *SidecarStandingApproval) copied() *SidecarStandingApproval {
	if self == nil {
		return nil
	}
	copied := *self
	return &copied
}
