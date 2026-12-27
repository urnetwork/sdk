//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_assistants_cloud.go -- the person's cloud computers on the page Assistants (owner decision 1613). One serves
// assistants by the same rules as a computer of their own: off until the person turns it on, and each assistant approved by
// itself. It has no screen, so any device of the person's turns it on: a phone and a browser too. The switch asks that
// computer, which files a request for its address, and the yes under Approvals is what turns it on. When the computer stops,
// its assistants are gone, and its next start is turned off again.

import (
	"context"
	"errors"
	"maps"
	"time"
)

const (
	// of a cloud computer: the request to turn it on waits under Approvals (SidecarAssistantsHere.StateId)
	SidecarAssistantsAsked = "asked"

	// a cloud computer without internet access (SidecarAssistantsHere.RefusalId)
	SidecarAssistantsRefusedNoInternet = "no_internet"
	// a cloud computer that doesn't answer now
	SidecarAssistantsRefusedUnreachable = "unreachable"

	// the request to turn a cloud computer on waits under Approvals (SidecarAssistantsNotice.Id)
	SidecarAssistantsNoticeAsked = "asked"

	// it runs on Cathedral, where others can run commands on it (SidecarAssistantsReview.WarningId)
	SidecarAssistantsWarningCathedral = "cathedral"
)

// How often the page asks a cloud computer again while it waits for a yes, sets its address up or takes new assistants.
const sidecarAssistantsCloudInterval = 5 * time.Second

// One cloud computer of the person's that runs now. Immutable.
type SidecarAssistantsCloud struct {
	// names it for AskTurnOnCloud, AskTurnOffCloud and ConnectCloud
	Key string `json:"key"`
	// as an assistant's DeviceId has it. Another one after each start
	DeviceId string `json:"device_id"`
	// the person's own name for it
	Name string `json:"name"`
	// never nil. Its buttons are off while ActId runs
	Status *SidecarAssistantsHere `json:"status"`
	// what runs for its switch, a SidecarAssistantsAct* value
	ActId string `json:"act_id"`

	isCathedral bool
}

type SidecarAssistantsCloudList struct {
	exportedList[*SidecarAssistantsCloud]
}

func NewSidecarAssistantsCloudList() *SidecarAssistantsCloudList {
	return &SidecarAssistantsCloudList{exportedList: *newExportedList[*SidecarAssistantsCloud]()}
}

func (self *SidecarAssistantsCloud) copied() *SidecarAssistantsCloud {
	if self == nil {
		return nil
	}
	copied, status := *self, *self.Status
	copied.Status = &status
	return &copied
}

func (self *sidecarAssistantsState) cloudOf(key string) *SidecarAssistantsCloud {
	for _, cloud := range self.reading.clouds {
		if key != "" && cloud.Key == key {
			return cloud
		}
	}
	return nil
}

// cloud with what runs for it.
func (self *sidecarAssistantsState) shownCloud(cloud *SidecarAssistantsCloud) *SidecarAssistantsCloud {
	shown := cloud.copied()
	if shown.ActId = self.cloudActIds[cloud.Key]; shown.ActId != "" || self.read.hidden != "" {
		shown.Status.CanTurnOn, shown.Status.CanTurnOff, shown.Status.CanConnect = false, false, false
	}
	return shown
}

// Whether the question for the switch of the cloud computer key can stand now.
func (self *sidecarAssistantsState) asksCloud(actId string, key string) bool {
	cloud := self.cloudOf(key)
	if cloud == nil || self.cloudActIds[key] != "" {
		return false
	}
	switch actId {
	case SidecarAssistantsActTurnOn:
		return cloud.Status.CanTurnOn
	case SidecarAssistantsActTurnOff:
		return cloud.Status.CanTurnOff
	}
	return false
}

// Asks before the cloud computer key serves assistants.
func (self *SidecarAssistantsViewController) AskTurnOnCloud(key string) {
	if key != "" {
		self.ask(SidecarAssistantsActTurnOn, key)
	}
}

// Asks before the cloud computer key stops serving, which removes every assistant of it at once. One that still waits for
// the person's yes takes its request back.
func (self *SidecarAssistantsViewController) AskTurnOffCloud(key string) {
	if key != "" {
		self.ask(SidecarAssistantsActTurnOff, key)
	}
}

// Connect for the cloud computer key.
func (self *SidecarAssistantsViewController) ConnectCloud(key string) {
	self.do(func() {
		if cloud := self.current().cloudOf(key); cloud != nil && cloud.Status.CanConnect {
			self.turnCloud(SidecarAssistantsActConnect, cloud)
		}
	})
}

// Turns the switch of cloud, or has it take requests.
func (self *SidecarAssistantsViewController) turnCloud(actId string, cloud *SidecarAssistantsCloud) {
	key := cloud.Key
	if self.current().cloudActIds[key] != "" {
		return
	}
	run := func(actId string) func(state *sidecarAssistantsState) {
		return func(state *sidecarAssistantsState) {
			actIds := maps.Clone(state.cloudActIds)
			if actIds == nil {
				actIds = map[string]string{}
			}
			if actIds[key] = actId; actId == "" {
				delete(actIds, key)
			}
			state.cloudActIds = actIds
		}
	}
	self.change(func(state *sidecarAssistantsState) {
		run(actId)(state)
		state.notice = nil
	})
	sidecarViewSend(self.sidecarView, &self.turns, func(ctx context.Context) (string, error) {
		return self.source.turnCloud(ctx, key, actId)
	}, func(noticeId string, err error) {
		switch {
		case err != nil:
			noticeId = SidecarAssistantsNoticeUnanswered
		case noticeId == "" && actId == SidecarAssistantsActTurnOff:
			noticeId = SidecarAssistantsNoticeTurnedOff
		}
		self.change(func(state *sidecarAssistantsState) {
			run("")(state)
			if noticeId != "" && !errors.Is(err, errSidecarViewLeft) {
				state.notice = &SidecarAssistantsNotice{Id: noticeId, Cloud: cloud}
			}
		})
		self.readAnew()
	})
}

// Reads the page again soon while a cloud computer is on its way, which nothing tells of.
func (self *SidecarAssistantsViewController) lookAgain(clouds []*SidecarAssistantsCloud) {
	if self.isLooking {
		return
	}
	waits := false
	for _, cloud := range clouds {
		switch cloud.Status.StateId {
		case SidecarAssistantsAsked, SidecarAssistantsConnecting, SidecarAssistantsTaking:
			waits = true
		}
	}
	if !waits {
		return
	}
	self.isLooking = true
	go func() {
		if sidecarViewWait(self.ctx, sidecarAssistantsCloudInterval) != nil {
			return
		}
		self.do(func() {
			self.isLooking = false
			if !self.stopped {
				self.reader.ask(false)
			}
		})
	}()
}
