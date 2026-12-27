//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_waiting_devices_view_controller_test.go -- the devices that wait, over a network a test answers for: which are
// listed, and that choosing one opens its request once and approves nothing.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type testWaitingDevicesSource struct {
	stateLock sync.Mutex
	calls     []string
	rows      []*SidecarWaitingDeviceRow
	readErr   error
	openErr   error
	changed   func()
	// holds a request back until it is closed
	hold chan struct{}
}

func (self *testWaitingDevicesSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testWaitingDevicesSource) called() string {
	calls := ""
	self.set(func() { calls, self.calls = strings.Join(self.calls, " "), nil })
	return calls
}

func (self *testWaitingDevicesSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
}

func (self *testWaitingDevicesSource) devices(ctx context.Context) ([]*SidecarWaitingDeviceRow, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "read")
	return self.rows, self.readErr
}

func (self *testWaitingDevicesSource) open(ctx context.Context, sidecarId string) (string, error) {
	var hold chan struct{}
	self.set(func() { self.calls, hold = append(self.calls, "open:"+sidecarId), self.hold })
	if hold != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-hold:
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.openErr != nil {
		return "", self.openErr
	}
	return "request-of-" + sidecarId, nil
}

type testWaitingDevicesView struct {
	*SidecarWaitingDevicesViewController
}

// The rows' names, then what the last press did.
func (self *testWaitingDevicesView) shown() string {
	sidecarViewSettle()
	snapshot := self.GetSnapshot()
	words := []string{}
	for _, row := range snapshot.Rows.getAll() {
		words = append(words, row.Name)
	}
	for _, word := range []string{snapshot.OpeningKey, snapshot.ApprovalId, snapshot.ApprovalKey, snapshot.ErrorId, snapshot.ErrorName} {
		if word != "" {
			words = append(words, "|", word)
		}
	}
	return strings.Join(words, " ")
}

func openTestWaitingDevicesView(ownerCtx context.Context, source *testWaitingDevicesSource) *testWaitingDevicesView {
	settings := defaultSidecarWaitingDevicesSettings()
	settings.ReadInterval = time.Hour
	view := &testWaitingDevicesView{newSidecarWaitingDevicesViewController(ownerCtx, source, &testTeamMember{}, settings)}
	view.Start()
	return view
}

func TestSidecarWaitingDevicesOpensOneRequestAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingDevicesSource{hold: make(chan struct{}), rows: []*SidecarWaitingDeviceRow{{Key: "a", Name: "Pixel"}, {Key: "b", Name: "Mac"}}}
		view := openTestWaitingDevicesView(ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "Pixel Mac")
		connect.AssertEqual(t, source.called(), "read")
		view.Open("c")
		view.Open("a")
		view.Open("a")
		view.Open("b")
		connect.AssertEqual(t, view.shown(), "Pixel Mac | a")
		connect.AssertEqual(t, source.called(), "open:a")
		close(source.hold)
		connect.AssertEqual(t, view.shown(), "Pixel Mac | request-of-a | a")
		view.Shown()
		connect.AssertEqual(t, view.shown(), "Pixel Mac")
		// a device that was let in goes, and a read that failed takes nothing away
		source.set(func() { source.rows = source.rows[1:] })
		source.changed()
		connect.AssertEqual(t, view.shown(), "Mac")
		source.set(func() { source.rows, source.readErr = nil, errors.New("no route") })
		view.Refresh()
		connect.AssertEqual(t, view.shown(), "Mac")
		view.Close()
	})
}

// The page was hidden while a request was being opened: nothing opens by itself when it is shown again.
func TestSidecarWaitingDevicesForgetsAPressWhenHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingDevicesSource{hold: make(chan struct{}), rows: []*SidecarWaitingDeviceRow{{Key: "a", Name: "Pixel"}}}
		view := openTestWaitingDevicesView(ownerCtx, source)
		view.shown()
		view.Open("a")
		connect.AssertEqual(t, view.shown(), "Pixel | a")
		view.Stop()
		sidecarViewSettle()
		close(source.hold)
		view.Start()
		connect.AssertEqual(t, view.shown(), "Pixel")
		view.Close()
	})
}

func TestSidecarWaitingDevicesSaysWhyThereIsNoRequest(t *testing.T) {
	for _, test := range []struct {
		err   error
		shown string
	}{
		{err: sidecar.ErrSidecarAdmissionSettled, shown: "approved"},
		{err: &sidecarControlError{Message: "admission: " + sidecar.ErrSidecarAdmissionSettled.Error()}, shown: "approved"},
		{err: sidecar.ErrSidecarApprovalNotEligible, shown: "other_approver"},
		{err: sidecar.ErrSidecarAdmissionIdentity, shown: "unproven"},
		{err: &sidecar.SidecarApiError{Status: http.StatusNotFound}, shown: "gone"},
		{err: sidecar.ErrSidecarActNoAuthority, shown: "failed"},
		{err: errors.New("no route"), shown: "offline"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testWaitingDevicesSource{openErr: test.err, rows: []*SidecarWaitingDeviceRow{{Key: "a", Name: "Pixel"}}}
			view := openTestWaitingDevicesView(ownerCtx, source)
			view.shown()
			view.Open("a")
			connect.AssertEqual(t, view.shown(), "Pixel | "+test.shown+" | Pixel")
			connect.AssertEqual(t, source.called(), "read open:a read")
			view.Close()
		})
	}
}

// Every device the log names is left out, a removed one too, and so are clients that hold no sidecar and quick burners. A
// browser is listed as one (lead's decision 1550).
func TestSidecarWaitingDevicesAreThoseTheLogDoesNotName(t *testing.T) {
	ids := []*Id{NewId(), NewId(), NewId(), NewId()}
	listOf := func(ids ...*Id) *IdList {
		list := NewIdList()
		list.addAll(ids...)
		return list
	}
	at := func(ms int64) *Time { return newTime(time.UnixMilli(ms)) }
	rows := sidecarWaitingDeviceRowsOf([]*NetworkClientInfo{
		nil,
		{DeviceName: "no sidecar", CreateTime: at(9)},
		{DeviceName: "let in", SidecarIds: listOf(ids[0]), CreateTime: at(8)},
		{DeviceDescription: "Pixel 11", SidecarIds: listOf(ids[1]), CreateTime: at(5)},
		{DeviceDescription: "Pixel 11", DeviceName: "Phone\u202e", SidecarIds: listOf(ids[2], ids[0]), CreateTime: at(7)},
		{DeviceDescription: "Chrome on Mac", DeviceSpec: "browser", SidecarIds: listOf(ids[3]), CreateTime: at(9)},
		{DeviceDescription: "Quick burner", DeviceName: "Mine", DeviceSpec: "browser", SidecarIds: listOf(NewId()), CreateTime: at(9)},
	}, func(sidecarId sidecar.Id) bool { return sidecarId == sidecar.Id(ids[0].id) })
	connect.AssertEqual(t, len(rows), 3)
	connect.AssertEqual(t, rows[0], &SidecarWaitingDeviceRow{Key: ids[3].String(), Name: "Chrome on Mac", CreatedAtMillis: 9, Browser: true})
	connect.AssertEqual(t, rows[1], &SidecarWaitingDeviceRow{Key: ids[2].String(), Name: sidecarShownText("Phone\u202e"), CreatedAtMillis: 7})
	connect.AssertEqual(t, rows[2], &SidecarWaitingDeviceRow{Key: ids[1].String(), Name: "Pixel 11", CreatedAtMillis: 5})
}
