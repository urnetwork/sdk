//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_away.go -- a session that went on here while another
// device may have acted in it (DESIGN-COMPUTE.md, 7.10): the names of the devices
// that a run's card tells of, and the person's "Stop asking in this session".

import (
	"bytes"
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// What "Stop asking in this session" is at (SidecarThreadSnapshot.StopAskingId).
const (
	// StopAskingAway can be called
	SidecarThreadStopAskingOffered = "offered"
	SidecarThreadStopAskingAsking  = "asking"
	// it did not go through, and can be called again
	SidecarThreadStopAskingFailed = "failed"
	// Nothing more is asked about that device. The cards in Waiting still are
	SidecarThreadStopAskingStopped = "stopped"
)

// how long the events wait for the devices' names, which only a card needs
const sidecarThreadNamesWait = time.Second

// A source that knows the member's devices by name.
type sidecarThreadDevices interface {
	deviceNames(ctx context.Context) (map[sidecar.Id]string, error)
}

// A source whose agent takes the person's word that a device that was away is
// asked about no more.
type sidecarThreadStopsAsking interface {
	stopAskingAway(ctx context.Context, agentId string) error
}

func sidecarThreadCanStopAsking(source sidecarThreadSource) bool {
	_, ok := source.(sidecarThreadStopsAsking)
	return ok
}

// "Stop asking in this session", the person's own act: what the device of an
// act_offline card may have done is asked about no more, and a standing grant counts
// again. The cards in Waiting still wait for an answer. How it goes is the
// snapshot's StopAskingId, and nothing happens where that is "", asking or stopped.
func (self *SidecarSessionThreadViewController) StopAskingAway() {
	self.do(func() {
		source, ok := self.source.(sidecarThreadStopsAsking)
		state := self.current()
		if !ok || !slices.Contains([]string{SidecarThreadStopAskingOffered, SidecarThreadStopAskingFailed}, state.stopAsking()) {
			return
		}
		runId := state.runId
		setId := func(id string) {
			self.change(func(state *sidecarThreadState) {
				if state.runId == runId {
					state.stopAskingId = id
				}
			})
		}
		setId(SidecarThreadStopAskingAsking)
		sidecarViewSend(self.sidecarView, &self.stopSends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, source.stopAskingAway(ctx, self.agentId)
		}, func(_ struct{}, err error) {
			if err != nil {
				setId(SidecarThreadStopAskingFailed)
				return
			}
			setId(SidecarThreadStopAskingStopped)
		})
	})
}

// See SidecarThreadSnapshot.StopAskingId.
func (self *sidecarThreadState) stopAsking() string {
	if !self.canStopAsking || !self.can().Answer {
		return ""
	}
	isOffline := func(note *SidecarApprovalNote) bool { return note.Id == SidecarApprovalNoteActOffline }
	if !slices.ContainsFunc(self.facts.waiting, func(row *SidecarThreadRow) bool {
		return row.Approval != nil && row.Approval.Warnings != nil && slices.ContainsFunc(row.Approval.Warnings.getAll(), isOffline)
	}) {
		return ""
	}
	return cmp.Or(self.stopAskingId, SidecarThreadStopAskingOffered)
}

// The device that a started agent runs on, false for one here or on a cloud computer.
func (self *sidecarThreadEvent) placeDevice() (sidecar.Id, bool) {
	text, ok := strings.CutPrefix(self.Where, "device:")
	if !ok || self.Type != sidecarThreadEventSpawned {
		return sidecar.Id{}, false
	}
	id, err := sidecar.ParseId(text)
	return id, err == nil
}

// Where a started agent runs, by the name the person gave it: "" for this device. A
// device whose name isn't known has the start of its id.
func (self *sidecarThreadEvent) place() string {
	if name, ok := strings.CutPrefix(self.Where, "enclave:"); ok {
		return sidecarThreadWords(name)
	}
	id, ok := self.placeDevice()
	if !ok {
		return ""
	}
	return cmp.Or(self.deviceNames[id], id.String()[:8])
}

// Puts the devices' names on the events whose page tells of one, and on a started
// agent's that runs on one. Without them the card has the start of the device's id.
func (self *SidecarSessionThreadViewController) nameDevices(ctx context.Context, events []*sidecarThreadEvent) {
	source, ok := self.source.(sidecarThreadDevices)
	kind := []byte(`"` + SidecarApprovalValueDevice + `"`)
	tells := func(event *sidecarThreadEvent) bool {
		_, elsewhere := event.placeDevice()
		return elsewhere || bytes.Contains(event.Page, kind)
	}
	if !ok || !slices.ContainsFunc(events, tells) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarThreadNamesWait)
	defer cancel()
	names, err := source.deviceNames(ctx)
	if err != nil {
		return
	}
	for _, event := range events {
		if tells(event) {
			event.deviceNames = names
		}
	}
}

// See sidecarThreadDevices.
func (self *sidecarHarnessThreadSource) deviceNames(ctx context.Context) (map[sidecar.Id]string, error) {
	core, remote := self.backends()
	if core == nil {
		if remote == nil {
			return nil, errSidecarThreadUnavailable
		}
		return self.daemon.deviceNames(ctx, remote)
	}
	devices, err := core.Devices()
	if err != nil {
		return nil, err
	}
	names := map[sidecar.Id]string{}
	for _, device := range devices {
		names[device.SidecarId] = sidecarShownText(device.Name)
	}
	return names, nil
}

// See sidecarThreadDevices.
func (self *sidecarLinkThreadSource) deviceNames(ctx context.Context) (map[sidecar.Id]string, error) {
	if devices, ok := self.record.(sidecarThreadDevices); ok {
		return devices.deviceNames(ctx)
	}
	return nil, errSidecarThreadUnavailable
}

// See sidecarThreadStopsAsking.
func (self *sidecarHarnessThreadSource) stopAskingAway(ctx context.Context, agentId string) error {
	core, remote := self.backends()
	if core == nil {
		if remote == nil {
			return errSidecarThreadUnavailable
		}
		return self.daemon.stopAskingAway(ctx, remote, agentId)
	}
	harness, err := core.Harness()
	if err != nil {
		return err
	}
	id, err := sidecar.ParseId(agentId)
	if err != nil {
		return err
	}
	return harness.StopAskingAwayActs(ctx, id)
}
