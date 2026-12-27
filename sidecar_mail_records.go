//go:build !ios_extension && (!js || sidecar_page)

// Burner shows the checked DNS records of one network. A preview belongs
// to that handle and is consumed once. Replacing a key is a separate action.
package sdk

import (
	"context"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The checked public record. Replacement binds a separate on-device approval.
type SidecarMailRecord struct {
	Owner       string `json:"owner"`
	Type        string `json:"type"`
	State       string `json:"state"`
	Reason      string `json:"reason"`
	Want        string `json:"want"`
	Have        string `json:"have"`
	FixedBy     string `json:"fixed_by,omitempty"`
	Fixed       int64  `json:"fixed,omitempty"`
	Replacement string `json:"replacement,omitempty"`
}

// The records in the checked domain, in server order.
type SidecarMailRecordList struct {
	exportedList[*SidecarMailRecord]
}

// An empty list for native bindings.
func NewSidecarMailRecordList() *SidecarMailRecordList {
	return &SidecarMailRecordList{exportedList: *newExportedList[*SidecarMailRecord]()}
}

// The prompt and its action come from the checked facts on this device.
type SidecarMailDomain struct {
	Departed   int64                        `json:"departed,omitempty"`
	Management string                       `json:"management,omitempty"`
	Stage      string                       `json:"stage,omitempty"`
	Since      int64                        `json:"since,omitempty"`
	Hold       string                       `json:"hold,omitempty"`
	History    *SidecarMailRecordChangeList `json:"history,omitempty"`
	Domain     string                       `json:"domain"`
	Kind       string                       `json:"kind"`
	Prompt     string                       `json:"prompt"`
	Device     string                       `json:"device"`
	Checked    int64                        `json:"checked"`
	Records    *SidecarMailRecordList       `json:"records"`
}

// The network's mail domains in stable order.
type SidecarMailDomainList struct {
	exportedList[*SidecarMailDomain]
}

// An empty domain list for native bindings.
func NewSidecarMailDomainList() *SidecarMailDomainList {
	return &SidecarMailDomainList{exportedList: *newExportedList[*SidecarMailDomain]()}
}

// One detached snapshot for the settings, preview and status line.
type SidecarMailRecords struct {
	Version    int64                  `json:"version"`
	Ok         bool                   `json:"ok"`
	Code       string                 `json:"code,omitempty"`
	Message    string                 `json:"message,omitempty"`
	Domains    *SidecarMailDomainList `json:"domains"`
	Fixes      *StringList            `json:"fixes"`
	CanApply   bool                   `json:"can_apply"`
	ShowPrompt bool                   `json:"show_prompt"`
}

// Receives one read, preview or change result.
type SidecarMailRecordsCallback connect.ApiCallback[*SidecarMailRecords]

// Shared by a bound core and the control connection to a desktop.
type sidecarMailRecordsBackend interface {
	mailRecords(context.Context, *sidecar.MailRecordsRequest) (*sidecar.MailRecords, error)
}

// Direct calls keep the local key checks on this device.
func (self *sidecarMailCoreBackend) mailRecords(ctx context.Context, request *sidecar.MailRecordsRequest) (*sidecar.MailRecords, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.MailRecords(ctx, request)
}

// The remote control never returns or receives a private key.
func (self *sidecarMailRemoteBackend) mailRecords(ctx context.Context, request *sidecar.MailRecordsRequest) (*sidecar.MailRecords, error) {
	var result *sidecar.MailRecords
	request.Network = self.network()
	change := request.Action == "apply" || request.Action == "replace"
	method := "mail.records"
	if change {
		method = "mail.records.fix"
	}
	if err := self.remote.call(ctx, method, request, change, &result); err != nil {
		return nil, sidecarMailRemoteErr(err, "mail records through the daemon")
	}
	return result, nil
}

// A preview can be spent only by this handle. A stale one also fails
// against the mailbox's current DNS observations at the time of approval.
func (self *SidecarMail) records(action, approval string, reviewed int64, callback SidecarMailRecordsCallback) {
	sidecarMailAnswer(self, func(ctx context.Context) *SidecarMailRecords {
		request := &sidecar.MailRecordsRequest{Action: action, Preview: approval}
		if action == "apply" || action == "preview" {
			self.stateLock.Lock()
			if action == "preview" {
				self.recordsPreview = ""
				self.recordsPreviewVersion = 0
			} else if reviewed == 0 || reviewed > 0 && reviewed == self.recordsPreviewVersion {
				request.Preview = self.recordsPreview
				self.recordsPreview = ""
				self.recordsPreviewVersion = 0
			}
			self.stateLock.Unlock()
		}
		backend, ok := self.backend.(sidecarMailRecordsBackend)
		err := self.callErr()
		if err == nil && !ok {
			err = errSidecarMailUnavailable
		}
		if err == nil && (action == "apply" || action == "replace") && request.Preview == "" {
			err = sidecar.ErrMailRecordsApproval
		}
		var result *sidecar.MailRecords
		if err == nil {
			result, err = backend.mailRecords(ctx, request)
			if err == nil && result == nil {
				err = errSidecarMailReadEmpty
			}
		}
		self.stateLock.Lock()
		self.recordsVersion++
		version := self.recordsVersion
		if err == nil && action == "preview" {
			self.recordsPreview = result.Preview
			self.recordsPreviewVersion = version
		}
		self.stateLock.Unlock()
		answer := &SidecarMailRecords{Version: version, Domains: NewSidecarMailDomainList(), Fixes: NewStringList()}
		if err != nil {
			failure := sidecarMailResultOf("", err)
			answer.Code, answer.Message = failure.Code, failure.Message
			return answer
		}
		answer.Ok = true
		answer.CanApply = action == "preview" && result.Preview != ""
		answer.Fixes.addAll(result.Fixes...)
		for _, domain := range result.Domains {
			item := &SidecarMailDomain{Domain: domain.Domain, Kind: domain.Kind, Prompt: domain.Prompt, Device: domain.Device, Checked: domain.Checked, Records: NewSidecarMailRecordList()}
			item.Departed, item.Management, item.Stage = domain.Departed, domain.Management, domain.Stage
			item.Since, item.Hold, item.History = domain.Since, domain.Hold, NewSidecarMailRecordChangeList()
			for _, entry := range domain.History {
				if entry == nil {
					continue
				}
				item.History.Add(&SidecarMailRecordChange{Owner: entry.Owner, Type: entry.Type, Action: entry.Action, Time: entry.Time})
			}
			if domain.Prompt != "hidden" {
				answer.ShowPrompt = true
			}
			for _, row := range domain.Records {
				item.Records.Add(&SidecarMailRecord{Owner: row.Owner, Type: row.Type, State: row.State, Reason: row.Reason, Want: row.Want, Have: row.Have, FixedBy: row.FixedBy, Fixed: row.Fixed, Replacement: row.Replacement})
			}
			answer.Domains.Add(item)
		}
		return answer
	}, connect.ApiCallback[*SidecarMailRecords](callback))
}

// Read the last result, optionally scheduling a check when stale.
func (self *SidecarMail) GetMailRecords(check bool, callback SidecarMailRecordsCallback) {
	action := "read"
	if check {
		action = "refresh"
	}
	self.records(action, "", 0, callback)
}

// Explicit Check now. The server throttles duplicate requests.
func (self *SidecarMail) CheckMailRecords(callback SidecarMailRecordsCallback) {
	self.records("check", "", 0, callback)
}

// Preview changes first. Apply only after this device's explicit approval.
func (self *SidecarMail) FixMailRecords(preview bool, callback SidecarMailRecordsCallback) {
	action := "apply"
	if preview {
		action = "preview"
	}
	self.records(action, "", 0, callback)
}

// A separate approval for the exact before/after key pair shown to its owner.
func (self *SidecarMail) ReplaceMailRecordKey(replacement string, callback SidecarMailRecordsCallback) {
	self.records("replace", replacement, 0, callback)
}

// Apply the fixes reviewed on this screen. A different preview on the same handle retires the older offer.
func (self *SidecarMail) ApplyReviewedMailRecords(version int64, callback SidecarMailRecordsCallback) {
	if version <= 0 {
		version = -1
	}
	self.records("apply", "", version, callback)
}

// One visible repair or managed-policy event. Owner is the public record name.
type SidecarMailRecordChange struct {
	Owner  string `json:"owner"`
	Type   string `json:"type"`
	Action string `json:"action"`
	Time   int64  `json:"time"`
}

// The recent fixes of this domain, with no audit actor or request identifiers.
type SidecarMailRecordChangeList struct {
	exportedList[*SidecarMailRecordChange]
}

// An empty change list for native callers.
func NewSidecarMailRecordChangeList() *SidecarMailRecordChangeList {
	return &SidecarMailRecordChangeList{exportedList: *newExportedList[*SidecarMailRecordChange]()}
}
