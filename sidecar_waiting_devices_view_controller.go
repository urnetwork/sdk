//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_waiting_devices_view_controller.go -- the group "Waiting for approval" of
// Other devices: devices of the network that were set up and that its log doesn't
// name, and the request of the one the person chose (DESIGN.md 5.6, H1).
//
//   - The server says which devices there are, and nobody signed that. So a row
//     never says whose it is, and nothing is let in here: Open has the core read the
//     device's own binding and answers the request's id, for the page that compares
//     the number (SidecarTeamWaitingViewController).
//   - What the log names is never listed. Where that can't be told, nothing is.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Why Open led to no request (SidecarWaitingDevicesSnapshot.ErrorId).
const (
	// another device was faster
	SidecarWaitingDeviceApproved = "approved"
	// it isn't in the account's list any more
	SidecarWaitingDeviceGone = "gone"
	// an Owner, Admin or IT admin has to approve it
	SidecarWaitingDeviceOther = "other_approver"
	// what the server says of the device isn't what the device signed
	SidecarWaitingDeviceUnproven = "unproven"
	SidecarWaitingDeviceOffline  = "offline"
	SidecarWaitingDeviceFailed   = "failed"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarWaitingDevicesViewListener interface {
	WaitingDevicesChanged()
}

// One device that waits. Immutable.
type SidecarWaitingDeviceRow struct {
	// its sidecar_id
	Key string `json:"key"`
	// as the account's list has it, "" for one with no name
	Name            string `json:"name"`
	CreatedAtMillis int64  `json:"created_at_millis"`
	// it calls itself a browser, which the row says. What counts for the yes is what the device signed
	// (SidecarTeamWaitingRequest.BrowserNoteId)
	Browser bool `json:"browser"`
}

type SidecarWaitingDeviceRowList struct {
	exportedList[*SidecarWaitingDeviceRow]
}

func NewSidecarWaitingDeviceRowList() *SidecarWaitingDeviceRowList {
	return &SidecarWaitingDeviceRowList{
		exportedList: *newExportedList[*SidecarWaitingDeviceRow](),
	}
}

// The group as it is now. It is drawn while it has a row, an error or a request.
type SidecarWaitingDevicesSnapshot struct {
	Version int64 `json:"version"`
	// the newest first, at most SidecarWaitingDevicesMax
	Rows *SidecarWaitingDeviceRowList `json:"rows"`
	// the row whose request is being opened, "" for none
	OpeningKey string `json:"opening_key"`
	// the request that was opened, and the key of its device: show its page (SidecarTeamWaitingViewController.OpenDevice), then
	// call Shown
	ApprovalId  string `json:"approval_id"`
	ApprovalKey string `json:"approval_key"`
	// why the last press led nowhere, and the name of that device
	ErrorId   string `json:"error_id"`
	ErrorName string `json:"error_name"`
}

// More rows than a person sets up at once. The rest follow as these are let in.
const SidecarWaitingDevicesMax = 50

// Where the group's calls go. Safe for concurrent use.
type sidecarWaitingDevicesSource interface {
	// tells of each change until ctx ends
	follow(ctx context.Context, changed func())
	devices(ctx context.Context) ([]*SidecarWaitingDeviceRow, error)
	// the request's id
	open(ctx context.Context, sidecarId string) (string, error)
}

type sidecarWaitingDevicesState struct {
	rows       []*SidecarWaitingDeviceRow
	openingKey string
	approvalId string
	// of approvalId's device
	approvalKey string
	errorId     string
	errorName   string
}

// The controller. Safe for concurrent use.
type SidecarWaitingDevicesViewController struct {
	*sidecarView[sidecarWaitingDevicesState]
	source   sidecarWaitingDevicesSource
	settings *sidecarWaitingDevicesSettings

	// the goroutine's own
	reads sidecarViewAsks
	opens sidecarViewAsks
}

type sidecarWaitingDevicesSettings struct {
	// How often a group that is shown asks for new devices, which nothing tells of.
	ReadInterval time.Duration
}

func defaultSidecarWaitingDevicesSettings() *sidecarWaitingDevicesSettings {
	return &sidecarWaitingDevicesSettings{ReadInterval: 20 * time.Second}
}

func newSidecarWaitingDevicesViewController(
	ctx context.Context,
	source sidecarWaitingDevicesSource,
	member sidecarViewMember,
	settings *sidecarWaitingDevicesSettings,
) *SidecarWaitingDevicesViewController {
	self := &SidecarWaitingDevicesViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarWaitingDevicesState{}, sidecarViewHooks[sidecarWaitingDevicesState]{
		member: member,
		start: func() {
			followCtx, cancel := context.WithCancel(self.ctx)
			self.keep(newSub(cancel))
			self.source.follow(followCtx, func() { self.do(func() { self.readIn(0) }) })
			// a request asked for before the page was hidden is asked for again by the person
			self.change(func(state *sidecarWaitingDevicesState) { state.openingKey = "" })
			self.readIn(0)
		},
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarWaitingDevicesViewController) AddListener(listener SidecarWaitingDevicesViewListener) Sub {
	return self.listen(listener.WaitingDevicesChanged)
}

// Reads the devices again, as when the person pulls the page down.
func (self *SidecarWaitingDevicesViewController) Refresh() {
	self.do(func() { self.readIn(0) })
}

func (self *SidecarWaitingDevicesViewController) readIn(wait time.Duration) {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) ([]*SidecarWaitingDeviceRow, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return nil, err
		}
		return self.source.devices(ctx)
	}, func(rows []*SidecarWaitingDeviceRow, err error) {
		if err == nil {
			// a failed read leaves what was shown: opening one asks again what is true
			self.change(func(state *sidecarWaitingDevicesState) { state.rows = rows[:min(len(rows), SidecarWaitingDevicesMax)] })
		}
		self.readIn(self.settings.ReadInterval)
	})
}

// Opens the request of the row with key. ApprovalId has it then.
func (self *SidecarWaitingDevicesViewController) Open(key string) {
	self.do(func() {
		at := slices.IndexFunc(self.current().rows, func(row *SidecarWaitingDeviceRow) bool { return row.Key == key })
		if at < 0 || self.current().openingKey != "" {
			return
		}
		name := self.current().rows[at].Name
		self.change(func(state *sidecarWaitingDevicesState) {
			*state = sidecarWaitingDevicesState{rows: state.rows, openingKey: key}
		})
		sidecarViewAsk(self.sidecarView, &self.opens, func(ctx context.Context) (string, error) {
			return self.source.open(ctx, key)
		}, func(approvalId string, err error) {
			self.change(func(state *sidecarWaitingDevicesState) {
				state.openingKey, state.approvalId, state.approvalKey = "", approvalId, key
				if err != nil {
					state.approvalId, state.approvalKey, state.errorId, state.errorName = "", "", sidecarWaitingDeviceErrorOf(err), name
				}
			})
			if err != nil {
				self.readIn(0)
			}
		})
	})
}

// The app shows the request's page, or the person read why there is none.
func (self *SidecarWaitingDevicesViewController) Shown() {
	self.do(func() {
		self.change(func(state *sidecarWaitingDevicesState) {
			*state = sidecarWaitingDevicesState{rows: state.rows, openingKey: state.openingKey}
		})
	})
}

// The snapshot now, always whole: the group is short.
func (self *SidecarWaitingDevicesViewController) GetSnapshot() *SidecarWaitingDevicesSnapshot {
	state, version, _ := self.since(0)
	rows := NewSidecarWaitingDeviceRowList()
	rows.addAll(state.rows...)
	return &SidecarWaitingDevicesSnapshot{
		Version: version, Rows: rows, OpeningKey: state.openingKey, ApprovalId: state.approvalId, ApprovalKey: state.approvalKey,
		ErrorId: state.errorId, ErrorName: state.errorName,
	}
}

func sidecarWaitingDeviceErrorOf(err error) string {
	is := func(target error) bool {
		var refusal *sidecarControlError
		return errors.Is(err, target) || errors.As(err, &refusal) && strings.Contains(refusal.Message, target.Error())
	}
	var status *sidecar.SidecarApiError
	switch {
	case is(sidecar.ErrSidecarAdmissionSettled):
		return SidecarWaitingDeviceApproved
	case is(sidecar.ErrSidecarApprovalNotEligible):
		return SidecarWaitingDeviceOther
	case is(sidecar.ErrSidecarAdmissionIdentity):
		return SidecarWaitingDeviceUnproven
	case errors.As(err, &status) && status.Status == http.StatusNotFound:
		return SidecarWaitingDeviceGone
	case is(sidecar.ErrSidecarActNoAuthority), is(sidecar.ErrSidecarNoIdentity), errors.Is(err, errSidecarApprovalsUnavailable):
		return SidecarWaitingDeviceFailed
	}
	return SidecarWaitingDeviceOffline
}

type sidecarWaitingDevicesAppSource struct {
	owner *Sidecar
	api   *Api
	// who the page was opened for, whose devices alone this one lets in
	person sidecarViewPerson
}

// The devices that wait in the network of the person signed in to api. Close it with the page.
func (self *Sidecar) OpenWaitingDevicesViewController(api *Api) *SidecarWaitingDevicesViewController {
	source := &sidecarWaitingDevicesAppSource{owner: self, api: api}
	member := newSidecarViewMember(self, api)
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		source.person = signedIn.person
	}
	return newSidecarWaitingDevicesViewController(self.ctx, source, member, defaultSidecarWaitingDevicesSettings())
}

func (self *sidecarWaitingDevicesAppSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarOtherDevicesHears(changed)).Close)
}

func (self *sidecarWaitingDevicesAppSource) devices(ctx context.Context) ([]*SidecarWaitingDeviceRow, error) {
	named, err := self.named(ctx)
	if err != nil {
		return nil, err
	}
	clients, err := self.api.readNetworkClients(ctx, self.api.networkCredential())
	if err != nil {
		return nil, err
	}
	return sidecarWaitingDeviceRowsOf(clients.Clients.getAll(), named), nil
}

// Which devices the network's log names. A daemon says so of the member's own alone, which are all in a personal network.
// In a Team its admins read who waits on the Team's page.
func (self *sidecarWaitingDevicesAppSource) named(ctx context.Context) (func(sidecarId sidecar.Id) bool, error) {
	if local, _ := self.owner.backends(); local != nil {
		return func(sidecarId sidecar.Id) bool {
			named, known := local.NamesDevice(sidecarId)
			return named || !known
		}, nil
	}
	approvals := self.owner.GetApprovals()
	if approvals == nil || self.person.memberId != self.person.userId {
		return func(sidecar.Id) bool { return true }, nil
	}
	ctx, cancel := context.WithTimeout(ctx, approvals.settings.ReadTimeout)
	defer cancel()
	devices, err := approvals.backend.devices(ctx)
	if err != nil {
		return nil, err
	}
	return func(sidecarId sidecar.Id) bool {
		return slices.ContainsFunc(devices, func(device *SidecarDevice) bool {
			return device != nil && device.SidecarId != nil && sidecar.Id(device.SidecarId.id) == sidecarId
		})
	}, nil
}

// The devices of clients that named doesn't know, the newest first, a browser marked as one. A quick burner is a browser that
// asks for one mailbox for a while (ur approve burner) and no device to let in: it is left out, and the core opens no
// request for it either.
func sidecarWaitingDeviceRowsOf(clients []*NetworkClientInfo, named func(sidecarId sidecar.Id) bool) []*SidecarWaitingDeviceRow {
	rows := []*SidecarWaitingDeviceRow{}
	for _, client := range clients {
		if client == nil || client.SidecarIds == nil ||
			client.DeviceSpec == sidecarBrowserDeviceSpec && client.DeviceDescription == sidecarBurnerDescription {
			continue
		}
		for _, sidecarId := range client.SidecarIds.getAll() {
			if sidecarId == nil || named(sidecar.Id(sidecarId.id)) {
				continue
			}
			row := &SidecarWaitingDeviceRow{Key: sidecarId.String(), Name: sidecarShownText(sidecarNameOfClient(client)), Browser: client.DeviceSpec == sidecarBrowserDeviceSpec}
			if client.CreateTime != nil {
				row.CreatedAtMillis = client.CreateTime.UnixMilli()
			}
			rows = append(rows, row)
		}
	}
	slices.SortStableFunc(rows, func(a *SidecarWaitingDeviceRow, b *SidecarWaitingDeviceRow) int {
		return int(max(-1, min(1, b.CreatedAtMillis-a.CreatedAtMillis)))
	})
	return rows
}

// What ur.io's browser calls itself when it signs in, and what it says a quick burner is, which a person can't rename
// (mmm/sidecar.ur.io's loader).
const (
	sidecarBrowserDeviceSpec = "browser"
	sidecarBurnerDescription = "Quick burner"
)

func (self *sidecarWaitingDevicesAppSource) open(ctx context.Context, sidecarId string) (string, error) {
	approvals := self.owner.GetApprovals()
	id, err := sidecar.ParseId(sidecarId)
	if approvals == nil || err != nil {
		return "", errSidecarApprovalsUnavailable
	}
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, approvals.settings.CallTimeout)
	defer cancel()
	approvalId, err := approvals.openAdmission(ctx, id, self.person.memberId)
	if err != nil {
		return "", err
	}
	return approvalId.String(), nil
}
