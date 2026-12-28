//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_records_data.go -- the mail records of a network's domains
// (DESIGN-UI.md B21, B22, TM10, TM11) as their screens show them: what a record is
// for, whether it is right, which of them the person may copy, and what changed.
// The rules are the core's checked facts (sidecar_mail_records.go) and nothing is
// taken for set or verified that a check did not find so.

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a record is for (SidecarMailDnsRecord.PurposeId). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailRecordDelivery  = "delivery"
	SidecarMailRecordEncrypted = "encrypted_delivery"
	SidecarMailRecordSender    = "sender_checks"
	SidecarMailRecordSigning   = "signing"
	SidecarMailRecordPolicy    = "policy"
	SidecarMailRecordSecure    = "secure_delivery"
	SidecarMailRecordReports   = "tls_reports"
)

// How a record stands (SidecarMailDnsRecord.StateId, SidecarMailDnsEvent.ActionId
// of a check). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarMailRecordSet        = "set"
	SidecarMailRecordMissing    = "missing"
	SidecarMailRecordUnexpected = "unexpected"
	SidecarMailRecordChecking   = "checking"
	// nothing to do for it
	SidecarMailRecordNote = "note"
	// the check did not reach it, or says what this app does not know
	SidecarMailRecordUnreachable = "unreachable"
	SidecarMailRecordUnknown     = "unknown"
)

// What a domain asks for (SidecarMailDomainRow.PromptId). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailDomainSet = "set"
	// FixCount records need a fix
	SidecarMailDomainFix = "fix"
	// only the device Device holds what is missing
	SidecarMailDomainOnDevice = "another_device"
	// an Owner or Admin can fix it
	SidecarMailDomainAskAdmin = "ask_admin"
	SidecarMailDomainChecking = "checking"
	// URnetwork is fixing it
	SidecarMailDomainOurs = "ours"
	// it left the network: its records are to be removed at its DNS host
	SidecarMailDomainRemove  = "remove"
	SidecarMailDomainUnknown = "unknown"
)

// What happened to a record (SidecarMailDnsEvent.ActionId), beside the states a
// check found. Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarMailRecordEventFixed = "fixed"
	// URnetwork manages the policy, at Stage
	SidecarMailRecordEventManaged  = "managed"
	SidecarMailRecordEventStopped  = "stopped"
	SidecarMailRecordEventReplaced = "replaced"
	// it is held at Stage
	SidecarMailRecordEventHeld     = "held"
	SidecarMailRecordEventWeakened = "weakened"
	SidecarMailRecordEventUnsigned = "bogus"
)

// Why the policy is not stepped up (SidecarMailPolicy.HoldId). Keep these untyped
// so gomobile exports them on every app platform.
const (
	SidecarMailPolicyHoldNone = ""
	// HoldCount messages from HoldNetwork were not signed
	SidecarMailPolicyHoldUnsigned = "unsigned"
	SidecarMailPolicyHoldReplaced = "replaced"
	SidecarMailPolicyHoldChecking = "checking"
	SidecarMailPolicyHoldReports  = "reports"
)

// One record. Its names and values are shown left to right, and copied as they
// are.
type SidecarMailDnsRecord struct {
	Key       string `json:"key"`
	Version   int64  `json:"version"`
	PurposeId string `json:"purpose_id"`
	StateId   string `json:"state_id"`
	Owner     string `json:"owner"`
	Type      string `json:"type"`
	// what it should be, a value to a line, and what is there, "" where that is
	// the same or nothing
	Want string `json:"want"`
	Have string `json:"have"`
	// the person sets it at the domain's DNS host, so offer Copy
	CanCopy bool `json:"can_copy"`
}

func (self *SidecarMailDnsRecord) rowKey() string {
	return self.Key
}

func (self *SidecarMailDnsRecord) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailDnsRecordList struct {
	exportedList[*SidecarMailDnsRecord]
}

func NewSidecarMailDnsRecordList() *SidecarMailDnsRecordList {
	return &SidecarMailDnsRecordList{
		exportedList: *newExportedList[*SidecarMailDnsRecord](),
	}
}

// One thing that happened to a record of the domain.
type SidecarMailDnsEvent struct {
	PurposeId string `json:"purpose_id"`
	Owner     string `json:"owner"`
	Type      string `json:"type"`
	// a SidecarMailRecordEvent* value, or the SidecarMailRecord* state a check found
	ActionId string `json:"action_id"`
	// none, quarantine or reject, "" for none
	Stage      string `json:"stage"`
	TimeMillis int64  `json:"time_millis"`
}

type SidecarMailDnsEventList struct {
	exportedList[*SidecarMailDnsEvent]
}

func NewSidecarMailDnsEventList() *SidecarMailDnsEventList {
	return &SidecarMailDnsEventList{
		exportedList: *newExportedList[*SidecarMailDnsEvent](),
	}
}

type sidecarDeskRecord struct {
	owner string
	kind  string
	state string
	want  string
	have  string
	// names the key pair that a replacement puts back, "" for a plain fix
	replacement string
}

type sidecarDeskRecordEvent struct {
	owner      string
	kind       string
	action     string
	timeMillis int64
}

// One domain as it was checked last. Immutable.
type sidecarDeskDomain struct {
	// with no dot at its end
	domain         string
	kind           string
	prompt         string
	device         string
	checkedMillis  int64
	departedMillis int64
	management     string
	stage          string
	sinceMillis    int64
	hold           string
	records        []*sidecarDeskRecord
	events         []*sidecarDeskRecordEvent
}

// The records of every domain at one read. Immutable.
type sidecarDeskRecords struct {
	domains []*sidecarDeskDomain
	// of a preview: what applying it changes, and what names it, "" for none
	fixes    []string
	reviewId string
}

func (self *sidecarDeskRecords) domain(name string) *sidecarDeskDomain {
	if self != nil {
		for _, domain := range self.domains {
			if domain.domain == name {
				return domain
			}
		}
	}
	return nil
}

func (self *sidecarDeskRecord) problem() bool {
	switch self.state {
	case "missing", "wrong", "bogus", "unreachable":
		return true
	}
	return false
}

// How the core writes the change that fixes it.
func (self *sidecarDeskRecord) change() string {
	return self.owner + " " + self.kind + "  " + self.have + " → " + self.want
}

func sidecarMailRecordStateOf(state string) string {
	switch state {
	case "ok":
		return SidecarMailRecordSet
	case "missing":
		return SidecarMailRecordMissing
	case "wrong", "bogus":
		return SidecarMailRecordUnexpected
	case "propagating":
		return SidecarMailRecordChecking
	case "by_design", "note":
		return SidecarMailRecordNote
	case "unreachable":
		return SidecarMailRecordUnreachable
	}
	return SidecarMailRecordUnknown
}

func sidecarMailRecordPurposeOf(owner string, kind string) string {
	switch {
	case kind == "MX":
		return SidecarMailRecordDelivery
	case kind == "TLSA":
		return SidecarMailRecordEncrypted
	case strings.HasPrefix(owner, "_dmarc."):
		return SidecarMailRecordPolicy
	case strings.HasPrefix(owner, "_domainkey.") || strings.Contains(owner, "._domainkey."):
		return SidecarMailRecordSigning
	case strings.HasPrefix(owner, "_smtp._tls."):
		return SidecarMailRecordReports
	case strings.HasPrefix(owner, "_mta-sts.") || strings.HasPrefix(owner, "mta-sts."):
		return SidecarMailRecordSecure
	case kind == "TXT":
		return SidecarMailRecordSender
	}
	return SidecarMailRecordDelivery
}

func (self *sidecarDeskRecord) row(key string, canCopy bool) *SidecarMailDnsRecord {
	row := &SidecarMailDnsRecord{
		Key: key, PurposeId: sidecarMailRecordPurposeOf(self.owner, self.kind), StateId: sidecarMailRecordStateOf(self.state),
		Owner: self.owner, Type: self.kind, Want: self.want, CanCopy: canCopy,
	}
	if self.have != self.want {
		row.Have = self.have
	}
	return row
}

// A name for each of records, by what it is of. Two of one name and type, as a
// zone may hold, are told apart by their order.
func sidecarMailRecordKeys(records []*sidecarDeskRecord) []string {
	seen := map[string]int{}
	keys := make([]string, 0, len(records))
	for _, record := range records {
		key := record.owner + " " + record.kind
		seen[key] += 1
		if 1 < seen[key] {
			key += " " + strconv.Itoa(seen[record.owner+" "+record.kind])
		}
		keys = append(keys, key)
	}
	return keys
}

func (self *sidecarDeskDomain) custom() bool {
	return self.kind == "custom"
}

func (self *sidecarDeskDomain) departed() bool {
	return self.departedMillis != 0
}

func (self *sidecarDeskDomain) fixCount() int {
	count := 0
	for _, record := range self.records {
		if record.problem() {
			count += 1
		}
	}
	return count
}

func (self *sidecarDeskDomain) promptId() string {
	if self.departed() {
		return SidecarMailDomainRemove
	}
	switch self.prompt {
	case "hidden":
		if 0 < self.fixCount() {
			// nothing is asked of the person, and yet a record isn't as it should be: it is
			// checked again, and is not said to be set
			return SidecarMailDomainChecking
		}
		return SidecarMailDomainSet
	case "fix":
		return SidecarMailDomainFix
	case "another_device":
		return SidecarMailDomainOnDevice
	case "ask_admin":
		return SidecarMailDomainAskAdmin
	case "checking":
		return SidecarMailDomainChecking
	case "ours":
		return SidecarMailDomainOurs
	}
	return SidecarMailDomainUnknown
}

// A fix of its records is this person's to approve, here.
func (self *sidecarDeskDomain) canFix() bool {
	return self.promptId() == SidecarMailDomainFix && !self.custom()
}

// The domains to say something of. While the network says that mail is off, its own
// names have no records yet: turning mail on sets them.
func (self *sidecarDeskRecords) shown(mail string) []*sidecarDeskDomain {
	if self == nil {
		return nil
	}
	if mail != SidecarNetworkMailOff {
		return self.domains
	}
	return slices.DeleteFunc(slices.Clone(self.domains), func(domain *sidecarDeskDomain) bool {
		return !domain.custom() && !domain.departed()
	})
}

// Only the person can go on with it.
func (self *sidecarDeskDomain) needsPerson() bool {
	switch self.promptId() {
	case SidecarMailDomainFix, SidecarMailDomainRemove:
		return true
	}
	return false
}

// A custom domain whose mail the person may set up and change.
func (self *sidecarDeskDomain) canChange(admin bool) bool {
	return admin && self.custom() && !self.departed() && self.prompt != "ask_admin"
}

// Its host does not point the mail names at URnetwork yet.
func (self *sidecarDeskDomain) needsDelegation() bool {
	return slices.ContainsFunc(self.records, func(record *sidecarDeskRecord) bool {
		return record.problem() && (record.kind == "NS" || record.kind == "CNAME") && !strings.HasPrefix(record.owner, "_dmarc.")
	})
}

// The MX can be set along with the rest: there is none, so no provider's is
// replaced, and no receiver of the domain's own checks its hosts strictly.
func (self *sidecarDeskDomain) canIncludeDelivery() bool {
	if !self.custom() || self.departed() {
		return false
	}
	var delivery []*sidecarDeskRecord
	for _, record := range self.records {
		switch {
		case (record.kind == "A" || record.kind == "AAAA") && record.owner == "mta-sts."+self.domain+".":
			return false
		case record.kind == "MX" && record.owner == self.domain+".":
			delivery = append(delivery, record)
		}
	}
	return len(delivery) == 1 && delivery[0].state == "missing" && strings.TrimSpace(delivery[0].have) == "" &&
		strings.HasPrefix(delivery[0].want, "10 mx.")
}

// The person may copy the record to their DNS host. One of the delegation waits
// for the approval of its host, which hostReady says there is.
func (self *sidecarDeskDomain) canCopy(record *sidecarDeskRecord, admin bool, hostReady bool) bool {
	switch {
	case !admin || !self.custom():
		return false
	case self.departed():
		return true
	case self.prompt == "ask_admin":
		return false
	case record.owner == self.domain+"." && (record.kind == "MX" || record.kind == "TXT"), record.owner == "_dmarc."+self.domain+".":
		return true
	}
	return hostReady
}

// What happened to its records in the last while, as the core lists it, newest
// first. What was done to the policy is an Owner's or Admin's to see.
func (self *sidecarDeskDomain) eventRows(admin bool, now time.Time, settings *sidecarMailRecordsSettings) *SidecarMailDnsEventList {
	rows := NewSidecarMailDnsEventList()
	if self.departed() {
		return rows
	}
	checks := map[string]int{}
	for _, event := range self.events {
		if event.timeMillis <= 0 || now.UnixMilli() < event.timeMillis || event.timeMillis < now.Add(-settings.EventWait).UnixMilli() {
			continue
		}
		row := &SidecarMailDnsEvent{
			PurposeId: sidecarMailRecordPurposeOf(event.owner, event.kind), Owner: event.owner, Type: event.kind, TimeMillis: event.timeMillis,
		}
		action, stage, _ := strings.Cut(event.action, ".")
		policy := self.canChange(admin) && event.owner == "_dmarc."+self.domain+"."
		switch action {
		case "repair":
			row.ActionId = SidecarMailRecordEventFixed
		case "check":
			key := event.owner + " " + event.kind
			checks[key] += 1
			if self.checkedMillis < event.timeMillis || settings.RecordEventCount < checks[key] {
				continue
			}
			switch stage {
			case "dmarc_weakened":
				if !policy {
					continue
				}
				row.ActionId = SidecarMailRecordEventWeakened
			case "bogus":
				row.ActionId = SidecarMailRecordEventUnsigned
			default:
				row.ActionId = sidecarMailRecordStateOf(stage)
			}
		default:
			if !policy {
				continue
			}
			row.Stage = stage
			switch action {
			case "manage", "step", "resume":
				row.ActionId = SidecarMailRecordEventManaged
			case "leave", "stop":
				row.ActionId = SidecarMailRecordEventStopped
			case "removed", "changed":
				row.ActionId = SidecarMailRecordEventReplaced
			case "reports", "unsigned":
				row.ActionId = SidecarMailRecordEventHeld
			default:
				continue
			}
		}
		rows.Add(row)
	}
	return rows
}

// The hold of a managed policy, in parts.
func sidecarMailPolicyHoldOf(hold string) (id string, count int, network string) {
	parts := strings.Split(hold, " ")
	switch {
	case hold == "":
		return SidecarMailPolicyHoldNone, 0, ""
	case len(parts) == 3 && parts[0] == "unsigned":
		count, _ = strconv.Atoi(parts[1])
		return SidecarMailPolicyHoldUnsigned, count, parts[2]
	case hold == "removed":
		return SidecarMailPolicyHoldReplaced, 0, ""
	case hold == "cache":
		return SidecarMailPolicyHoldChecking, 0, ""
	}
	return SidecarMailPolicyHoldReports, 0, ""
}

// The changes of a preview that show, in place of those it lists in the core's
// words: nil where the two are not the same, so what would be applied is not what
// shows.
func (self *sidecarDeskRecords) changes() []*sidecarDeskRecord {
	changes := []*sidecarDeskRecord{}
	texts := []string{}
	for _, domain := range self.domains {
		if domain.promptId() != SidecarMailDomainFix {
			continue
		}
		for _, record := range domain.records {
			if text := record.change(); record.problem() && record.replacement == "" && slices.Contains(self.fixes, text) {
				changes = append(changes, record)
				texts = append(texts, text)
			}
		}
	}
	fixes := slices.Clone(self.fixes)
	slices.Sort(fixes)
	slices.Sort(texts)
	if len(fixes) == 0 || !slices.Equal(fixes, texts) {
		return nil
	}
	return changes
}

// The keys that a preview would put back, each approved by itself.
func (self *sidecarDeskRecords) replacements() []*sidecarDeskRecord {
	records := []*sidecarDeskRecord{}
	for _, domain := range self.domains {
		if domain.promptId() == SidecarMailDomainFix {
			for _, record := range domain.records {
				if record.replacement != "" {
					records = append(records, record)
				}
			}
		}
	}
	return records
}
