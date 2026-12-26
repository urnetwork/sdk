//go:build !ios_extension && !sdk_mobile_bind && (!js || sidecar_page)

package sdk

// sidecar_mail_receiving_view_controller.go -- receiving the network's mail in
// this browser, on ur.io's Burner page (sidecar DESIGN.md §15.5, D-SOCK-18;
// owner decision 1150): where it stands, and the person's press for it. The yes
// and the no are the approvals channel's, which shows the request ApprovalId
// names. The permission has no end, so StopReceiving is what gives it back.
//
// A browser asks once. After a no, or a request that nobody answered, only the
// person's press asks again.

import (
	"context"
	"errors"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarMailReceivingListener interface {
	MailReceivingChanged()
}

// Where receiving stands (SidecarMailReceivingSnapshot.StateId).
const (
	// nothing to say: the person has no address, or mail is off
	SidecarMailReceivingNone = ""
	// this browser receives while its page is open
	SidecarMailReceivingOn = "on"
	// another device receives. Where StopReceiving is offered, this browser is
	// let too, and takes over once that one is off
	SidecarMailReceivingElsewhere = "elsewhere"
	// nobody is known to receive
	SidecarMailReceivingOff = "off"
	// Ask is out
	SidecarMailReceivingAsking = "asking"
	// the request ApprovalId waits for the person
	SidecarMailReceivingAsked = "asked"
	// allowed, and not receiving yet: the first time its key stands in DNS for
	// ten minutes before senders are let in
	SidecarMailReceivingStarting = "starting"
	// as off, after a no
	SidecarMailReceivingDenied = "denied"
	// as off, after a request nobody answered
	SidecarMailReceivingExpired = "expired"
)

// What becomes of mail that comes while the page is closed
// (SidecarMailReceivingSnapshot.AwayId).
const (
	// senders try again for some days
	SidecarMailReceivingAwayRetry = "retry"
	// another device receives it
	SidecarMailReceivingAwayDevice = "device"
)

// Why the last Ask or the receiver itself went no further
// (SidecarMailReceivingSnapshot.ErrorId).
const (
	SidecarMailReceivingErrorNone    = ""
	SidecarMailReceivingErrorOffline = "offline"
	SidecarMailReceivingErrorFailed  = "failed"
	// the network's rules let this browser neither receive nor ask to
	SidecarMailReceivingErrorRefused = "refused"
)

// What the page shows of it now.
type SidecarMailReceivingSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarMailReceiving* value
	StateId string `json:"state_id"`
	// Ask is offered, and StopReceiving
	CanAsk  bool `json:"can_ask"`
	CanStop bool `json:"can_stop"`
	// the request's card in the approvals channel, and when it lapses, in unix
	// milliseconds; "" and 0 for none
	ApprovalId   string `json:"approval_id"`
	EndsAtMillis int64  `json:"ends_at_millis"`
	// while it is starting, when mail comes in, in unix milliseconds: until then
	// senders try again. 0 where that isn't known
	StartsAtMillis int64 `json:"starts_at_millis"`
	// the person's first address and how many they have. "" where all of them
	// are burners
	Address      string `json:"address"`
	AddressCount int64  `json:"address_count"`
	// the device that receives, "" where its name isn't known
	ReceiverName string `json:"receiver_name"`
	// this browser, as the request's text writes it
	DeviceId string `json:"device_id"`
	// a SidecarMailReceivingAway* value
	AwayId string `json:"away_id"`
	// this browser receives while no device that stays on does, and stops once
	// one does. False on Community, whose one receiver is its store's holder
	TakesTurns bool `json:"takes_turns"`
	// a SidecarMailReceivingError* value
	ErrorId string `json:"error_id"`
}

// Receiving as the core has it.
type sidecarMailReceivingReading struct {
	// the network has mail
	networkOn    bool
	address      string
	addressCount int64
	deviceId     string
	// a press would receive or ask
	canReceive bool
	// another device is known to receive
	elsewhere    bool
	receiverName string
	takesTurns   bool

	// this browser's receiver
	running      bool
	serving      bool
	problem      bool
	refused      bool
	lapsed       bool
	approvalId   string
	endsAtMillis int64
	// 0 where it serves, or isn't known
	startsAtMillis int64
}

// Whether this browser is let receive, and only waits.
func (self *sidecarMailReceivingReading) waits() bool {
	return self.running && !self.serving && !self.refused && self.approvalId == ""
}

func (self *sidecarMailReceivingReading) stateId() string {
	switch {
	case !self.networkOn || self.addressCount == 0:
		return SidecarMailReceivingNone
	case self.serving:
		return SidecarMailReceivingOn
	case self.approvalId != "":
		return SidecarMailReceivingAsked
	case self.elsewhere:
		// a browser waits its turn (sidecar mail_receiver_yield.go)
		return SidecarMailReceivingElsewhere
	case self.waits():
		return SidecarMailReceivingStarting
	case self.refused:
		return SidecarMailReceivingDenied
	case self.lapsed:
		return SidecarMailReceivingExpired
	}
	return SidecarMailReceivingOff
}

// Where the controller reads and asks. Safe for concurrent use.
type sidecarMailReceivingSource interface {
	// calls changed when this browser's receiver says something new, until ctx
	// ends
	follow(ctx context.Context, changed func())
	read(ctx context.Context) (*sidecarMailReceivingReading, error)
	// receives here, or asks a person to let it.
	// errSidecarMailReceivingRefused where it may do neither
	ask(ctx context.Context) error
	// receives here no more, and gives the permission back
	stop(ctx context.Context) error
}

var errSidecarMailReceivingRefused = errors.New("receiving mail here is refused")

type sidecarMailReceivingState struct {
	read    sidecarRead
	reading sidecarMailReceivingReading
	asking  bool
	ending  bool
	errorId string
}

type sidecarMailReceivingSettings struct {
	// How often the page reads again while it is shown. This browser's own
	// receiver tells of its changes, and nothing tells of another device's. A
	// minute, as often as a receiver reads the network's own mail status.
	RefreshInterval time.Duration
}

func defaultSidecarMailReceivingSettings() *sidecarMailReceivingSettings {
	return &sidecarMailReceivingSettings{
		RefreshInterval: 1 * time.Minute,
	}
}

type SidecarMailReceivingViewController struct {
	*sidecarView[sidecarMailReceivingState]
	source   sidecarMailReceivingSource
	settings *sidecarMailReceivingSettings
	told     sidecarViewFold

	// the goroutine's own
	reader *sidecarReader[sidecarMailReceivingState, *sidecarMailReceivingReading]
	asks   sidecarViewSends
}

func newSidecarMailReceivingViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarMailReceivingSource,
	settings *sidecarMailReceivingSettings,
	viewSettings *sidecarViewSettings,
) *SidecarMailReceivingViewController {
	self := &SidecarMailReceivingViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarMailReceivingState{}, sidecarViewHooks[sidecarMailReceivingState]{
		member: member,
		left: func(state *sidecarMailReceivingState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		forget: func(state *sidecarMailReceivingState) {
			if state.read.hidden != "" {
				state.reading = sidecarMailReceivingReading{}
			}
		},
	})
	self.reader = &sidecarReader[sidecarMailReceivingState, *sidecarMailReceivingReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailReceivingState) *sidecarRead { return &state.read },
		read:   source.read,
		set: func(state *sidecarMailReceivingState, reading *sidecarMailReceivingReading) bool {
			state.reading = *reading
			return false
		},
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarMailReceivingViewController) AddListener(listener SidecarMailReceivingListener) Sub {
	return self.listen(listener.MailReceivingChanged)
}

func (self *SidecarMailReceivingViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	again := func() {
		self.told.do(self.do, func() {
			if ctx.Err() == nil {
				self.reader.ask(false)
			}
		})
	}
	go self.source.follow(ctx, again)
	go func() {
		for sidecarViewWait(ctx, self.settings.RefreshInterval) == nil {
			again()
		}
	}()
	self.reader.ask(false)
}

// Reads it again: the person's Retry.
func (self *SidecarMailReceivingViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// The person's press to receive in this browser.
func (self *SidecarMailReceivingViewController) Ask() {
	self.do(func() {
		if state := self.current(); !state.canAsk() {
			return
		}
		self.change(func(state *sidecarMailReceivingState) {
			state.asking, state.errorId = true, SidecarMailReceivingErrorNone
		})
		sidecarViewSend(self.sidecarView, &self.asks, func(ctx context.Context) (bool, error) {
			return true, self.source.ask(ctx)
		}, func(asked bool, err error) {
			self.change(func(state *sidecarMailReceivingState) {
				state.asking, state.errorId = false, sidecarMailReceivingErrorOf(err)
			})
			self.reader.ask(false)
		})
	})
}

// The person's press to receive in this browser no more, at once and until they
// press Ask again. Other devices go on receiving.
func (self *SidecarMailReceivingViewController) StopReceiving() {
	self.do(func() {
		if state := self.current(); !state.canStop() {
			return
		}
		self.change(func(state *sidecarMailReceivingState) {
			state.ending, state.errorId = true, SidecarMailReceivingErrorNone
		})
		sidecarViewSend(self.sidecarView, &self.asks, func(ctx context.Context) (bool, error) {
			return true, self.source.stop(ctx)
		}, func(stopped bool, err error) {
			self.change(func(state *sidecarMailReceivingState) {
				state.ending, state.errorId = false, sidecarMailReceivingErrorOf(err)
			})
			self.reader.ask(false)
		})
	})
}

func (self *sidecarMailReceivingState) canStop() bool {
	if self.ending || self.asking || !self.read.answered {
		return false
	}
	return self.reading.stateId() == SidecarMailReceivingOn || self.reading.waits()
}

func (self *sidecarMailReceivingState) canAsk() bool {
	if self.asking || self.ending || !self.read.answered || !self.reading.canReceive {
		return false
	}
	switch self.reading.stateId() {
	case SidecarMailReceivingOff, SidecarMailReceivingDenied, SidecarMailReceivingExpired:
		return true
	case SidecarMailReceivingElsewhere:
		return !self.reading.waits()
	}
	return false
}

func sidecarMailReceivingErrorOf(err error) string {
	switch {
	case err == nil:
		return SidecarMailReceivingErrorNone
	case errors.Is(err, errSidecarMailReceivingRefused):
		return SidecarMailReceivingErrorRefused
	case sidecarIsOffline(err):
		return SidecarMailReceivingErrorOffline
	}
	return SidecarMailReceivingErrorFailed
}

// The page now.
func (self *SidecarMailReceivingViewController) GetSnapshot() *SidecarMailReceivingSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, for an app that holds version.
func (self *SidecarMailReceivingViewController) GetSnapshotSince(version int64) *SidecarMailReceivingSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarMailReceivingSnapshot{
		Version: nowVersion,
		Read:    state.read.snapshot(),
		ErrorId: state.errorId,
	}
	reading := &state.reading
	stateId := reading.stateId()
	if stateId == SidecarMailReceivingNone {
		return snapshot
	}
	snapshot.StateId = stateId
	snapshot.CanAsk = state.canAsk()
	snapshot.CanStop = state.canStop()
	snapshot.Address = reading.address
	snapshot.AddressCount = reading.addressCount
	snapshot.DeviceId = reading.deviceId
	snapshot.TakesTurns = reading.takesTurns
	snapshot.AwayId = SidecarMailReceivingAwayRetry
	if reading.elsewhere {
		snapshot.AwayId = SidecarMailReceivingAwayDevice
		snapshot.ReceiverName = sidecarShownName(reading.receiverName)
	}
	if stateId == SidecarMailReceivingStarting && !state.asking {
		snapshot.StartsAtMillis = reading.startsAtMillis
	}
	switch {
	case state.asking:
		snapshot.StateId = SidecarMailReceivingAsking
	case stateId == SidecarMailReceivingAsked:
		snapshot.ApprovalId = reading.approvalId
		snapshot.EndsAtMillis = reading.endsAtMillis
	case stateId == SidecarMailReceivingStarting && reading.problem && state.errorId == SidecarMailReceivingErrorNone:
		snapshot.ErrorId = SidecarMailReceivingErrorFailed
	}
	return snapshot
}
