//go:build !ios_extension && (!js || sidecar_page)

// The person's calendar links and events for the apps, never a link's secret (DESIGN-COMPUTE §15.3, §23). Created as a
// shell by CSURF-M11-01, with its type and its constructor; MAILCAL's tasks add its methods here. The links' part is
// MAILCAL-M13-04's, over the local core's calendar save in process (the root's calendar_save.go), or, on the remote
// backend, over ur daemon's calendar.link methods (calendar_daemon.go), so a desktop app shows what its daemon keeps and
// both answer the same JSON:
//
//	Links()           the member's links, JSON: each one's repo id, label, form, provider host, calendar, writable,
//	                  default, egress, zone and a private name's marks; never a secret, a user name or an ics address's
//	                  path or query; remote: calendar.link.ls
//	LinksForMember(expectedMemberId)
//	                  the same views on a native Sidecar when the expected member matches its verified admission
//	                  and the read's identity stays current. The daemon's legacy Links call remains available
//	AddListener(expectedMemberId, listener)
//	                  native link change notifications for the verified member's current client generation
//	                  (sidecar_calendar_links_listener.go); remote: not built, ErrSidecarComputeNotBuilt, nothing sent
//	CheckLink(json)   what the calendar settings' save sheet shows before anything is written, JSON: the calendars the
//	                  credential reaches with their summaries ("Personal (Fastmail): reads and adds events"), each host
//	                  reached, what else the credential opens, what to ask the provider for instead, a private name's key
//	                  to pin (needs_pin), and the words of what a link is and who holds it; remote: calendar.link.check
//	SetLink(json)     the link saved through the same check, the person's own act in the app's UI after the sheet
//	                  showed the check, its secret from the app's secure field (§23.6); remote: the Confirm method
//	                  calendar.link.set, sent confirmed
//	RemoveLink(label) the link removed, its repo deleted, the person's act; remote: calendar.link.rm, confirmed
//	SetDefault(label) the link made the default for new events, the person's act; remote: calendar.link.default
//	LinksToReplace(json) the links a revoked device or a leaving member leaves to replace (§23.6's A lost device),
//	                  JSON; remote: calendar.link.replace
//	Reconcile(approvalId, index, applied)
//	                  the person's answer to a calendar write its provider could not settle after a lost answer
//	                  (§23.9, MAILCAL-M13-07), from the event's card: applied records it done, else it is sent once
//	                  more under the same approval; a refusal answers an error naming its code, reconcile_required
//	                  where no uncertain event of that approval and index waits; remote: the Confirm method
//	                  calendar.reconcile, sent confirmed, its name and params the sdk's own, since the daemon's file
//	                  builds on desktop legs alone
//
// The json CheckLink and SetLink take: {"label", "form" (caldav, ics, google or microsoft), "address" (caldav: the URL or
// host the person typed), "username", "secret" (caldav's app password, ics's address; none for google and microsoft,
// whose tokens are their connection's), "egress" (auto or direct), "pin" (the key the person confirmed), "calendar" (the
// URL of the calendar the person picked, or for google and microsoft its id), "default", "connection" (google and
// microsoft: the label of the connection the link names; none takes the only one carrying the calendar feature)}. A
// refusal reads, for the JSON answers, as {"refusal": {"code"}, "check"?}, and for the error answers as an error naming
// the code alone: §23.11's codes (link_rejected, address_refused, unreachable...) and the store's (unconfirmed,
// max_count, not_found, refused for a read_only device, invalid, no_connection for google and microsoft with no single
// connection carrying the calendar feature, incomplete while a pin or a calendar waits on the person, its check beside).
// The screens that bind it are the calendar settings and the add sheet (DESIGN-UI.md's B18, events added to the linked
// calendar).
//
// Connect, a google or microsoft calendar's connection made or given the calendar feature by CONN's flow, is
// sidecar_calendar_connect.go's (MAILCAL-M13-12); List, the person's events, is sidecar_calendar_list.go's
// (MAILCAL-M13-10).
// Calendar writes ship with no Undo (the owner's S-REACH-9, QD-1662): the person fixes a mistake in their calendar app.
// Nothing here runs in the VPN extension. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's calendar link methods, as calendar_daemon.go names them.
const (
	sidecarControlMethodCalendarLinkLs      = sidecar.DaemonMethodCalendarLinkLs
	sidecarControlMethodCalendarLinkMember  = sidecar.DaemonMethodCalendarLinkMember
	sidecarControlMethodCalendarLinkCheck   = sidecar.DaemonMethodCalendarLinkCheck
	sidecarControlMethodCalendarLinkSet     = sidecar.DaemonMethodCalendarLinkSet
	sidecarControlMethodCalendarLinkRm      = sidecar.DaemonMethodCalendarLinkRm
	sidecarControlMethodCalendarLinkDefault = sidecar.DaemonMethodCalendarLinkDefault
	sidecarControlMethodCalendarLinkReplace = sidecar.DaemonMethodCalendarLinkReplace
	// the root's DaemonMethodCalendarReconcile, which only the desktop legs build; a wire test holds the two alike
	sidecarControlMethodCalendarReconcile = "calendar.reconcile"
)

// calendar.reconcile's params, as the root's DaemonCalendarReconcileParams, which only the desktop legs build, writes
// them.
type sidecarCalendarReconcileParams struct {
	Network    string `json:"network,omitempty"`
	ApprovalId string `json:"approval_id"`
	Index      int64  `json:"index"`
	Applied    bool   `json:"applied,omitempty"`
}

var (
	// What Calendar answers with neither a local core nor a remote backend: a closed Sidecar.
	errSidecarCalendarNoCore = errors.New("calendar: this Sidecar has no core, local or remote")
	// A request the method cannot take; the text names no value it held.
	errSidecarCalendarRequest = errors.New("calendar: the request is malformed")
)

// The person's calendar links and events for the apps, never a link's secret. Made once per Sidecar, at Calendar()'s
// first call; safe for concurrent use.
type SidecarCalendar struct {
	// the Sidecar's ctx and backends, which its methods call
	args *sidecarComputeArgs
	// the native refresh for the member and generation its listeners admitted
	linkListeners *sidecarCalendarLinksListeners
	// the Sidecar, whose Connections Connect runs CONN's flow through; nil in a test's wrapper
	owner *Sidecar
}

// The wrapper over args, for owner. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarCalendar(args *sidecarComputeArgs, owner *Sidecar) *SidecarCalendar {
	return &SidecarCalendar{args: args, linkListeners: newSidecarCalendarLinksListeners(), owner: owner}
}

// A refusal answered with a code, for the methods that answer no JSON: its text names the code alone.
type sidecarCalendarRefusalError struct {
	code string
}

func (self *sidecarCalendarRefusalError) Error() string {
	return "calendar refused: " + self.code
}

// The link json CheckLink and SetLink take (see the file header).
type sidecarCalendarLinkRequest struct {
	Label    string                   `json:"label"`
	Form     sidecar.CalendarLinkForm `json:"form"`
	Address  string                   `json:"address,omitempty"`
	Username string                   `json:"username,omitempty"`
	Secret   string                   `json:"secret"`
	Egress   sidecar.AclComputeEgress `json:"egress,omitempty"`
	Pin      string                   `json:"pin,omitempty"`
	Calendar string                   `json:"calendar,omitempty"`
	Default  bool                     `json:"default,omitempty"`
	// google, microsoft: the connection's label.
	Connection string `json:"connection,omitempty"`
}

// A request's json read strictly: a secret for caldav and ics, none for google and microsoft; an error names nothing
// of it.
func sidecarCalendarLinkRequestOf(requestJson string) (*sidecarCalendarLinkRequest, error) {
	request := &sidecarCalendarLinkRequest{}
	if err := sidecarCalendarDecodeStrict(requestJson, request); err != nil || request.Label == "" ||
		(request.Secret == "") != request.Form.Oauth() {
		return nil, errSidecarCalendarRequest
	}
	return request, nil
}

// json into v, refusing fields v does not name.
func sidecarCalendarDecodeStrict(text string, v any) error {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v)
}

// The local core, or the remote backend to call; one of them.
func (self *SidecarCalendar) backend() (*sidecar.Sidecar, sidecarBackend, error) {
	switch {
	case self.args.local != nil:
		return self.args.local, nil, nil
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarCalendarNoCore
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarCalendar) ctx() context.Context {
	if self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// The code a local answer's error carries, the daemon's own codes for the store's errors; empty for none.
func sidecarCalendarRefusalCode(err error) string {
	return sidecar.CalendarLinkRefusalCode(err)
}

// A local answer as JSON: the value, a refusal reply where err carries a code, or the error.
func sidecarCalendarJson(value any, err error) (string, error) {
	if code := sidecarCalendarRefusalCode(err); code != "" {
		reply := &sidecar.DaemonCalendarRefusalReply{Refusal: &sidecar.DaemonCalendarRefusal{Code: code}}
		if saved, ok := value.(*sidecar.CalendarLinkSaveResult); ok && saved != nil {
			reply.Check = saved.Check
		}
		value = reply
	} else if err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// A list of this device's own core as JSON. While the device still starts it waits for the list, whose member and store
// are not known until then (sidecar_view_starting.go).
func (self *SidecarCalendar) localJson(list func(ctx context.Context) ([]*sidecar.CalendarLinkView, error)) (answer string, err error) {
	sidecarReadStarted(self.ctx(), func(ctx context.Context) error {
		links, failure := list(ctx)
		answer, err = sidecarCalendarJson(links, failure)
		return failure
	})
	return
}

// A remote call's answer as JSON, as the daemon wrote it.
func (self *SidecarCalendar) remoteJson(ctx context.Context, remote sidecarBackend, method string, params any, confirmed bool) (string, error) {
	var result json.RawMessage
	if err := remote.call(ctx, method, params, confirmed, &result); err != nil {
		return "", err
	}
	return string(result), nil
}

// An answer's refusal as an error, nil where it is none.
func sidecarCalendarAnswerError(answer string) error {
	reply := &sidecar.DaemonCalendarRefusalReply{}
	if json.Unmarshal([]byte(answer), reply) == nil && reply.Refusal != nil && reply.Refusal.Code != "" {
		return &sidecarCalendarRefusalError{code: reply.Refusal.Code}
	}
	return nil
}

// The network the remote backend's calls name.
func sidecarCalendarNetwork(remote sidecarBackend) string {
	return sidecarSupportNetwork(remote)
}

// The member's links, JSON (see the file header).
func (self *SidecarCalendar) Links() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			return self.remoteJson(self.ctx(), remote, sidecarControlMethodCalendarLinkLs, &sidecar.DaemonCalendarParams{Network: sidecarCalendarNetwork(remote)}, false)
		}
		return self.localJson(local.CalendarLinks)
	})
}

// Lists an expected member's redacted links. An identity mismatch answers the calendar refusal JSON. A malformed
// member ID, or a daemon that does not serve the member's list, answers an error.
func (self *SidecarCalendar) LinksForMember(expectedMemberId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		memberId, err := sidecar.ParseId(expectedMemberId)
		if err != nil || memberId == (sidecar.Id{}) {
			return "", errSidecarCalendarRequest
		}
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			// never the list with no member, which an older daemon has
			answer, err := self.remoteJson(self.ctx(), remote, sidecarControlMethodCalendarLinkMember,
				&sidecar.DaemonCalendarMemberParams{Network: sidecarCalendarNetwork(remote), MemberId: memberId}, false)
			return answer, sidecarRemoteError(err)
		}
		return self.localJson(func(ctx context.Context) ([]*sidecar.CalendarLinkView, error) {
			return local.CalendarLinksForMember(ctx, memberId)
		})
	})
}

// The daemon's params for a request on remote.
func sidecarCalendarLinkParams(remote sidecarBackend, request *sidecarCalendarLinkRequest) *sidecar.DaemonCalendarLinkParams {
	return &sidecar.DaemonCalendarLinkParams{
		Network:    sidecarCalendarNetwork(remote),
		Label:      request.Label,
		Form:       request.Form,
		Address:    request.Address,
		Username:   request.Username,
		Secret:     request.Secret,
		Egress:     request.Egress,
		Pin:        request.Pin,
		Calendar:   request.Calendar,
		Default:    request.Default,
		Connection: request.Connection,
	}
}

// The core's args for a request, its secret a copy the caller clears.
func sidecarCalendarLinkArgs(request *sidecarCalendarLinkRequest) *sidecar.CalendarLinkCheckArgs {
	return &sidecar.CalendarLinkCheckArgs{
		Label:      request.Label,
		Form:       request.Form,
		Address:    request.Address,
		Username:   request.Username,
		Secret:     []byte(request.Secret),
		Egress:     request.Egress,
		Pin:        request.Pin,
		Calendar:   request.Calendar,
		Default:    request.Default,
		Connection: request.Connection,
	}
}

// What the save sheet shows before anything is written, JSON (see the file header).
func (self *SidecarCalendar) CheckLink(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request, err := sidecarCalendarLinkRequestOf(requestJson)
		if err != nil {
			return "", err
		}
		return self.checkLink(self.ctx(), request)
	})
}

// See CheckLink: request's, until ctx ends.
func (self *SidecarCalendar) checkLink(ctx context.Context, request *sidecarCalendarLinkRequest) (string, error) {
	local, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		return self.remoteJson(ctx, remote, sidecarControlMethodCalendarLinkCheck, sidecarCalendarLinkParams(remote, request), false)
	}
	args := sidecarCalendarLinkArgs(request)
	defer clear(args.Secret)
	return sidecarCalendarJson(local.CheckCalendarLink(ctx, args))
}

// Saves the link the person confirmed in the app's UI, through the same check (see the file header).
func (self *SidecarCalendar) SetLink(requestJson string) error {
	return traceWithError(func() error {
		request, err := sidecarCalendarLinkRequestOf(requestJson)
		if err != nil {
			return err
		}
		return self.setLink(self.ctx(), request)
	})
}

// See SetLink.
func (self *SidecarCalendar) setLink(ctx context.Context, request *sidecarCalendarLinkRequest) error {
	local, remote, err := self.backend()
	if err != nil {
		return err
	}
	if remote != nil {
		// the Confirm method, sent confirmed: the person saved it in the app's UI
		answer, err := self.remoteJson(ctx, remote, sidecarControlMethodCalendarLinkSet, sidecarCalendarLinkParams(remote, request), true)
		if err != nil {
			return err
		}
		return sidecarCalendarAnswerError(answer)
	}
	args := sidecarCalendarLinkArgs(request)
	defer clear(args.Secret)
	err = self.linkListeners.mutate(func() error {
		_, err := local.SaveCalendarLink(ctx, args, true)
		return err
	})
	if code := sidecarCalendarRefusalCode(err); code != "" {
		return &sidecarCalendarRefusalError{code: code}
	}
	return err
}

// Removes the link label names, the person's act in the app's UI (see the file header).
func (self *SidecarCalendar) RemoveLink(label string) error {
	return traceWithError(func() error {
		if label == "" {
			return errSidecarCalendarRequest
		}
		local, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			answer, err := self.remoteJson(self.ctx(), remote, sidecarControlMethodCalendarLinkRm,
				&sidecar.DaemonCalendarLabelParams{Network: sidecarCalendarNetwork(remote), Label: label}, true)
			if err != nil {
				return err
			}
			return sidecarCalendarAnswerError(answer)
		}
		err = self.linkListeners.mutate(func() error {
			_, err := local.RemoveCalendarLink(self.ctx(), label, true)
			return err
		})
		if code := sidecarCalendarRefusalCode(err); code != "" {
			return &sidecarCalendarRefusalError{code: code}
		}
		return err
	})
}

// Makes the link label names the default for new events, the person's act in the app's UI (see the file header).
func (self *SidecarCalendar) SetDefault(label string) error {
	return traceWithError(func() error {
		if label == "" {
			return errSidecarCalendarRequest
		}
		local, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			answer, err := self.remoteJson(self.ctx(), remote, sidecarControlMethodCalendarLinkDefault,
				&sidecar.DaemonCalendarLabelParams{Network: sidecarCalendarNetwork(remote), Label: label}, true)
			if err != nil {
				return err
			}
			return sidecarCalendarAnswerError(answer)
		}
		err = self.linkListeners.mutate(func() error {
			_, err := local.SetDefaultCalendarLink(self.ctx(), label, true)
			return err
		})
		if code := sidecarCalendarRefusalCode(err); code != "" {
			return &sidecarCalendarRefusalError{code: code}
		}
		return err
	})
}

// What LinksToReplace takes, JSON: a revoked device's id and when, an enclave incarnation's end, or a leaving member.
type sidecarCalendarReplaceRequest struct {
	RevokedSidecarId        string `json:"revoked_sidecar_id,omitempty"`
	RevokedAtMs             int64  `json:"revoked_at_ms,omitempty"`
	EnclaveIncarnationEnded bool   `json:"enclave_incarnation_ended,omitempty"`
	LeavingMember           bool   `json:"leaving_member,omitempty"`
}

// The links a revocation or a leaving member leaves to replace, JSON (see the file header).
func (self *SidecarCalendar) LinksToReplace(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarCalendarReplaceRequest{}
		if err := sidecarCalendarDecodeStrict(requestJson, request); err != nil {
			return "", errSidecarCalendarRequest
		}
		params := &sidecar.DaemonCalendarReplaceParams{RevokedAtMs: request.RevokedAtMs,
			EnclaveIncarnationEnded: request.EnclaveIncarnationEnded, LeavingMember: request.LeavingMember}
		if request.RevokedSidecarId != "" {
			revoked, err := sidecar.ParseId(request.RevokedSidecarId)
			if err != nil {
				return "", errSidecarCalendarRequest
			}
			params.RevokedSidecarId = &revoked
		}
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			params.Network = sidecarCalendarNetwork(remote)
			return self.remoteJson(self.ctx(), remote, sidecarControlMethodCalendarLinkReplace, params, false)
		}
		args := &sidecar.CalendarReplaceArgs{RevokedSidecarId: params.RevokedSidecarId,
			EnclaveIncarnationEnded: params.EnclaveIncarnationEnded, LeavingMember: params.LeavingMember}
		if 0 < params.RevokedAtMs {
			args.RevokedAt = time.UnixMilli(params.RevokedAtMs)
		}
		return sidecarCalendarJson(local.CalendarLinksToReplace(self.ctx(), args))
	})
}

// The person's answer to an uncertain calendar write, from its event's card (see the file header): applied records it
// done, otherwise it is sent once more under the same approval. A refusal answers an error naming its code alone,
// reconcile_required where no uncertain event of that approval and index waits.
func (self *SidecarCalendar) Reconcile(approvalId string, index int64, applied bool) error {
	approvalId = idTextOf(approvalId)
	return traceWithError(func() error {
		// an index no event holds, which a narrower one would read as another event's
		if _, err := sidecar.ParseId(approvalId); err != nil || index < 0 || math.MaxUint32 < index {
			return errSidecarCalendarRequest
		}
		local, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			// the Confirm method, sent confirmed: the person answered on the event's card
			answer, err := self.remoteJson(self.ctx(), remote, sidecarControlMethodCalendarReconcile, &sidecarCalendarReconcileParams{
				Network: sidecarCalendarNetwork(remote), ApprovalId: approvalId, Index: index, Applied: applied}, true)
			if err != nil {
				return err
			}
			return sidecarCalendarAnswerError(answer)
		}
		component, err := local.CalendarComponent()
		if err != nil {
			return err
		}
		parsed, _ := sidecar.ParseId(approvalId)
		_, err = component.Reconcile(self.ctx(), &sidecar.CalendarReconcileArgs{ApprovalId: parsed, Index: uint32(index),
			Applied: applied, Confirmed: true})
		if errors.Is(err, sidecar.ErrCalendarReconcileNotUncertain) {
			return &sidecarCalendarRefusalError{code: string(sidecar.CalendarCodeReconcileRequired)}
		}
		return err
	})
}
