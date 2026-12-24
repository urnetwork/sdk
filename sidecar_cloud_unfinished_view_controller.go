//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_unfinished_view_controller.go -- that an enclave whose making was
// cut off is left in the person's own cloud, for a page elsewhere, such as Bot's
// first. It asks no cloud. The machines' page deletes it.

import (
	"context"
	"slices"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarCloudUnfinishedViewListener interface {
	CloudUnfinishedViewChanged()
}

type SidecarCloudUnfinishedSnapshot struct {
	Version int64 `json:"version"`
	// each opens on the machines' page by its Key; empty for none, and until they are read
	Machines *SidecarCloudMachineList `json:"machines"`
	// how many there are: a line for them only where it isn't 0
	UnfinishedCount int `json:"unfinished_count"`
}

// Safe for concurrent use.
type sidecarCloudUnfinishedViewSource interface {
	// from the network's own record, asking no cloud
	unfinished(ctx context.Context) ([]*SidecarCloudMachine, error)
}

type sidecarCloudUnfinishedViewState struct {
	read     sidecarRead
	machines []*SidecarCloudMachine
}

type SidecarCloudUnfinishedViewController struct {
	*sidecarView[sidecarCloudUnfinishedViewState]
	reader *sidecarReader[sidecarCloudUnfinishedViewState, []*SidecarCloudMachine]
}

func newSidecarCloudUnfinishedViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarCloudUnfinishedViewSource,
	settings *sidecarViewSettings,
) *SidecarCloudUnfinishedViewController {
	self := &SidecarCloudUnfinishedViewController{}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarCloudUnfinishedViewState{}, sidecarViewHooks[sidecarCloudUnfinishedViewState]{
		member: member,
		left: func(state *sidecarCloudUnfinishedViewState) {
			state.machines = nil
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() { self.reader.ask(false) },
	})
	self.reader = &sidecarReader[sidecarCloudUnfinishedViewState, []*SidecarCloudMachine]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCloudUnfinishedViewState) *sidecarRead { return &state.read },
		read:   source.unfinished,
		set: func(state *sidecarCloudUnfinishedViewState, machines []*SidecarCloudMachine) bool {
			state.machines = slices.Clone(machines)
			return len(machines) == 0
		},
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarCloudUnfinishedViewController) AddListener(listener SidecarCloudUnfinishedViewListener) Sub {
	return self.listen(listener.CloudUnfinishedViewChanged)
}

// Reads them again: each time the page shows, such as after the machines' page
// closed.
func (self *SidecarCloudUnfinishedViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

func (self *SidecarCloudUnfinishedViewController) GetSnapshot() *SidecarCloudUnfinishedSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarCloudUnfinishedSnapshot{
		Version:         version,
		Machines:        NewSidecarCloudMachineList(),
		UnfinishedCount: len(state.machines),
	}
	snapshot.Machines.addAll(state.machines...)
	return snapshot
}
