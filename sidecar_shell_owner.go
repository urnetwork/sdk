//go:build !ios_extension && !js

// What the shell reads of the app's Sidecar: the badges (AN-26), the areas (AN-25) and the storage's migration bar
// (AN-24) with its status lines (ST2). The remote backend answers the storage alone; its badges and areas are unknown to the shell, which draws no
// count and lets each area's own screen say why it is off.

package sdk

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

func newSidecarShellOwner(owner *Sidecar) sidecarShellOwner {
	return &sidecarShellCoreOwner{owner: owner}
}

// api's list says what this device is called.
func sidecarShellNames(owner *Sidecar, api *Api) {
	owner.thisName.readFrom(api)
}

type sidecarShellCoreOwner struct {
	owner *Sidecar
}

// See sidecarShellOwner.
func (self *sidecarShellCoreOwner) listen(changed sidecarShellChanged) []Sub {
	hears := &sidecarShellHears{owner: self.owner, changed: changed}
	subs := []Sub{newSub(hears.close), self.owner.AddBadgesListener(hears), self.owner.AddAreasListener(hears)}
	hears.followBar()
	if self.owner.events != nil {
		subs = append(subs, newSub(self.owner.events.addListener(hears)))
	}
	ctx, cancel := context.WithCancel(self.owner.Support().ctx())
	(&sidecarStorageCoreSource{owner: self.owner}).follow(ctx, func() {
		changed.sync()
		// a tier that is known now, or another one, is another answer
		changed.warning()
	})
	return append(subs, newSub(cancel))
}

// See sidecarShellOwner.
func (self *sidecarShellCoreOwner) unread(ctx context.Context) (sidecarShellUnread, error) {
	reply, err := self.owner.badges(ctx, defaultSidecarAreasSettings())
	if err != nil {
		return sidecarShellUnread{}, err
	}
	return sidecarShellUnreadOf(reply), nil
}

// See sidecarShellOwner.
func (self *sidecarShellCoreOwner) areas(ctx context.Context) ([]SidecarShellArea, error) {
	view, err := self.owner.areas()
	if err != nil {
		return nil, err
	}
	return sidecarShellAreasOf(view), nil
}

// See sidecarShellOwner: no answer before the storage opens, while its last read failed, and past a countdown's end.
func (self *sidecarShellCoreOwner) bar(ctx context.Context) (sidecarShellBarState, bool) {
	storage := self.owner.Storage()
	if storage == nil {
		return sidecarShellBarState{}, false
	}
	return sidecarShellBarOf(storage.Bar())
}

// See sidecarShellOwner.
func (self *sidecarShellCoreOwner) sync(ctx context.Context) (SidecarShellSync, bool) {
	storage := self.owner.Storage()
	if storage == nil {
		return SidecarShellSync{}, false
	}
	return sidecarShellSyncOf(storage.view().Status)
}

// See sidecarShellOwner.
func (self *sidecarShellCoreOwner) joinOpens() bool {
	storage := self.owner.Storage()
	if storage == nil {
		return false
	}
	status := storage.view().Status
	return status != nil && status.JoinOpens
}

// See sidecarShellOwner. The remote backend's status doesn't say it yet.
func (self *sidecarShellCoreOwner) warning() string {
	local, _, closed := self.owner.areasBackends()
	if local == nil || closed {
		return SidecarShellWarningNone
	}
	switch local.OnlyDevice() {
	case sidecar.SidecarOnlyDeviceAccess:
		return SidecarShellWarningOnlyDevice
	case sidecar.SidecarOnlyDeviceStore:
		return SidecarShellWarningOnlyStore
	case sidecar.SidecarOnlyDeviceEnclave:
		return SidecarShellWarningOnlyEnclave
	}
	return SidecarShellWarningNone
}

// See sidecarShellOwner.
func (self *sidecarShellCoreOwner) standing(ctx context.Context) (sidecarShellStanding, error) {
	standing, err := (&sidecarUpdateOwnerSource{owner: self.owner}).standing(ctx)
	if err != nil {
		return sidecarShellStanding{}, err
	}
	return sidecarShellStanding{updateRequired: standing.updateRequired, deviceLimit: sidecarLimitTextOf(standing.deviceLimit, time.Now())}, nil
}

// The status lines for status; false for one that is not read yet.
func sidecarShellSyncOf(status *SidecarStorageStatus) (SidecarShellSync, bool) {
	if status == nil {
		return SidecarShellSync{}, false
	}
	shown := SidecarShellSync{StateId: SidecarShellSyncNone, FullHolderName: sidecarStorageFullHolder(status)}
	shown.FullHere = shown.FullHolderName != "" && status.HolderThis
	if sync := sidecarStorageSyncOf(status); sync != nil {
		shown.StateId, shown.HolderName, shown.QueuedCount = sync.StateId, sync.HolderName, sync.QueuedCount
	}
	return shown, true
}

// Hears a Sidecar for the shell. Its storage opens once the evs component attaches, which the areas tell of, so the
// bar is followed from then.
type sidecarShellHears struct {
	owner   *Sidecar
	changed sidecarShellChanged

	stateLock sync.Mutex
	barSub    Sub
	closed    bool
}

func (self *sidecarShellHears) OnBadgesChanged(badgesJson string) {
	reply := &sidecarBadgesReply{}
	if err := json.Unmarshal([]byte(badgesJson), reply); err == nil {
		self.changed.unread(sidecarShellUnreadOf(reply))
	}
}

func (self *sidecarShellHears) OnAreasChanged(areasJson string) {
	view := &sidecar.SidecarAreasView{}
	if err := json.Unmarshal([]byte(areasJson), view); err == nil {
		self.changed.areas(sidecarShellAreasOf(view))
	}
	if self.followBar() {
		self.changed.bar()
	}
}

// See SidecarEventListener.
func (self *sidecarShellHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventOnlyDevice) {
		self.changed.warning()
	}
	(&sidecarUpdateHears{changed: self.changed.update}).SidecarEventReceived(event)
}

func (self *sidecarShellHears) OnStorageBarChanged() {
	self.changed.bar()
}

// Follows the bar once there is a storage to follow; whether it began to now.
func (self *sidecarShellHears) followBar() bool {
	storage := self.owner.Storage()
	if storage == nil {
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.barSub != nil {
		return false
	}
	self.barSub = storage.AddBarListener(self)
	return true
}

func (self *sidecarShellHears) close() {
	barSub := func() Sub {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		barSub := self.barSub
		self.barSub = nil
		return barSub
	}()
	if barSub != nil {
		barSub.Close()
	}
}

// The badges as the shell keeps them: a count the reply leaves out is unknown.
func sidecarShellUnreadOf(reply *sidecarBadgesReply) sidecarShellUnread {
	unread := sidecarShellUnread{}
	if reply.BurnerUnread != nil {
		unread.burner = sidecarShellCount{
			known:   true,
			count:   *reply.BurnerUnread,
			partial: reply.BurnerUnreadComplete != nil && !*reply.BurnerUnreadComplete,
		}
	}
	if reply.SupportUnread != nil {
		unread.support = sidecarShellCount{known: true, count: *reply.SupportUnread}
	}
	return unread
}

// The areas as the shell shows them; a state this build does not know reads unknown.
func sidecarShellAreasOf(view *sidecar.SidecarAreasView) []SidecarShellArea {
	areas := []SidecarShellArea{}
	for _, area := range view.Areas {
		if area == nil {
			continue
		}
		stateId := SidecarShellAreaUnknown
		switch area.State {
		case SidecarShellAreaOpen, SidecarShellAreaOff, SidecarShellAreaNotBuilt:
			stateId = area.State
		}
		areas = append(areas, SidecarShellArea{Id: area.Area, StateId: stateId, ReasonId: area.Reason})
	}
	return areas
}

// The bar Bar answered; false for "", which is no answer.
func sidecarShellBarOf(barJson string) (sidecarShellBarState, bool) {
	answer := &sidecarStorageBarAnswer{}
	if barJson == "" || json.Unmarshal([]byte(barJson), answer) != nil || answer.Version != sidecarStorageBarVersion {
		return sidecarShellBarState{}, false
	}
	return sidecarShellBarState{
		kindId:           answer.Kind,
		repoCount:        answer.RepoCount,
		byteCount:        answer.ByteCount,
		movedByteCount:   answer.MovedByteCount,
		holderName:       answer.HolderName,
		destinationName:  answer.DestinationName,
		skippedRepoNames: answer.SkippedRepoNames,
		endsAtMillis:     answer.EndsAtMillis,
		holderThis:       answer.HolderThis,
	}, true
}
