//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_access.go -- a teammate's request for a project, as Pending
// approvals shows it: who asks and on which device, for which project, to do
// what, until when, and what they have there already. One person has one access
// to a project, so an approval replaces what stands: the page says so, and until
// when. The person who decides may give less time than was asked, never more, and
// no other access than was asked.

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a request for a project asks. The names of the person and of their device
// are the network's own. The project's name and Reason are what people wrote.
type SidecarApprovalAccess struct {
	// the address of who asks, and their device's name; "" where the network has none
	PersonName string `json:"person_name"`
	DeviceName string `json:"device_name"`
	// a SidecarAccessTarget* value, and a project's name; "" for one that is not shown
	TargetKindId string `json:"target_kind_id"`
	ProjectName  string `json:"project_name"`
	// a SidecarAccess* value
	AccessId string `json:"access_id"`
	// it is for the device that asks alone, and not for all of the person's
	OneDevice bool `json:"one_device"`
	// when the access that was asked for ends, in unix milliseconds; 0 for until
	// it is taken back
	AskedUntilMillis int64  `json:"asked_until_millis"`
	Reason           string `json:"reason"`
	// the hours to choose from that are less than was asked, the fewest first, and
	// the one chosen, 0 for as long as was asked
	HourChoices *Int64List `json:"hour_choices"`
	Hours       int64      `json:"hours"`
	// the person has access there already, which an approval ends: what it is, and
	// until when, 0 for until it is taken back
	Replaces            bool   `json:"replaces"`
	ReplacesAccessId    string `json:"replaces_access_id"`
	ReplacesUntilMillis int64  `json:"replaces_until_millis"`
	// they would have less than now: for less time, or to look only
	ReplacesMore bool `json:"replaces_more"`
}

// What a page of a request shows beside its SidecarApprovalAccess: the ids, which are for support where a name says
// it, and what people wrote.
type sidecarApprovalAccessFacts struct {
	targetText  string
	subjectText string
	filedById   string
	ports       []string
	tainted     bool
	reasons     []string
}

// Shows a teammate's request: its access and, for what draws fields alone, the same as fields.
func (self *SidecarApprovalDetail) showAccess(access *SidecarApprovalAccess, facts *sidecarApprovalAccessFacts) {
	if self.DeviceName == "" {
		self.DeviceName = access.DeviceName
	}
	self.Subject = access.ProjectName
	// the ids are for support where the names say it
	add := func(labelId string, name string, idText string) {
		if name == "" {
			self.addField(labelId, idText)
			return
		}
		self.addField(labelId, name)
		self.SupportFields.addText(labelId, idText)
	}
	add(SidecarApprovalFieldTarget, access.ProjectName, facts.targetText)
	self.addField(SidecarApprovalFieldAccess, access.AccessId)
	self.addField(SidecarApprovalFieldPorts, strings.Join(facts.ports, ", "))
	add(SidecarApprovalFieldFor, access.PersonName, facts.subjectText)
	self.addField(SidecarApprovalFieldFiledBy, facts.filedById)
	if access.AskedUntilMillis != 0 {
		self.addField(SidecarApprovalFieldUntil, strconv.FormatInt(access.AskedUntilMillis, 10))
	}
	if facts.tainted {
		self.addField(SidecarApprovalFieldTainted, "true")
	}
	for _, reason := range facts.reasons {
		self.addField(SidecarApprovalFieldReason, reason)
		access.Reason = sidecarShownText(reason)
	}
	self.Access = access
}

// A SidecarAccessTargetRepo, whose file some js builds do not have.
const sidecarAccessTargetRepo = "repo"

// The hours that asking and approving offer.
var sidecarAccessHours = []int64{1, 24, 7 * 24, 30 * 24}

// The hours that end before untilMillis, all of them where that is 0.
func sidecarAccessHoursBefore(untilMillis int64, now time.Time) []int64 {
	return slices.DeleteFunc(slices.Clone(sidecarAccessHours), func(hours int64) bool {
		return untilMillis != 0 && untilMillis <= sidecarAccessUntil(hours, now)
	})
}

func sidecarAccessUntil(hours int64, now time.Time) int64 {
	return now.Add(time.Duration(hours) * time.Hour).UnixMilli()
}

// Whether an access until untilMillis, 0 for until it is taken back, is over
// before one until otherMillis is.
func sidecarAccessEndsBefore(untilMillis int64, otherMillis int64) bool {
	return untilMillis != 0 && (otherMillis == 0 || untilMillis < otherMillis)
}

// A value of its own for an app, with the choice that stands. nil for nil.
func (self *SidecarApprovalAccess) copied(hours int64, now time.Time) *SidecarApprovalAccess {
	if self == nil {
		return nil
	}
	copied := *self
	copied.Hours = hours
	copied.HourChoices = NewInt64List()
	copied.HourChoices.addAll(sidecarAccessHoursBefore(self.AskedUntilMillis, now)...)
	untilMillis := self.AskedUntilMillis
	if hours != 0 {
		untilMillis = sidecarAccessUntil(hours, now)
	}
	copied.ReplacesMore = self.Replaces && (sidecarAccessEndsBefore(untilMillis, self.ReplacesUntilMillis) ||
		sidecarAccessRank(self.AccessId) < sidecarAccessRank(self.ReplacesAccessId))
	return &copied
}

// How much an access of a project allows, as its values spell it. The exported
// ones are of the core's file, which some js builds do not have.
const (
	sidecarAccessLook    = "reader"
	sidecarAccessChange  = "writer"
	sidecarAccessDeposit = "deposit"
)

func sidecarAccessRank(accessId string) int {
	switch accessId {
	case sidecarAccessChange:
		return 2
	case sidecarAccessLook:
		return 1
	}
	return 0
}

// Gives the access that is open for hours, one of its HourChoices, 0 for as long
// as was asked. Nothing for a detail that is not the one shown now.
func (self *SidecarApprovalsViewController) SetAccessHours(detailVersion int64, hours int64) {
	self.do(func() {
		self.change(func(state *sidecarApprovalsViewState) {
			detail := state.detail()
			if detail == nil || detail.Version != detailVersion || detail.Access == nil || detail.Access.Hours == hours || state.decidingId != "" ||
				hours != 0 && !slices.Contains(detail.Access.HourChoices.getAll(), hours) {
				return
			}
			state.accessHours = hours
			state.openVersion += 1
		})
	})
}
