//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_takeout_source.go -- the copy of the core that this app has in itself (sidecar's takeout.go), for an app
// (sidecar_takeout_source_app.go) and for ur.io's page (sidecar_takeout_source_js.go), which say where a copy goes and how
// the person said yes. Without a core of its own an app asks the daemon (sidecar_takeout_source_app.go).

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/urnetwork/sidecar"
)

// The tunables of the source.
type sidecarTakeoutSourceSettings struct {
	// How long a read of the standing or of a place's room may take.
	ReadTimeout time.Duration
	// How long an act may take, with the person's answer to the unlock.
	ActTimeout time.Duration
	// How often a standing that changes and one that doesn't are read again, from a daemon.
	BusyInterval time.Duration
	IdleInterval time.Duration
}

func defaultSidecarTakeoutSourceSettings() *sidecarTakeoutSourceSettings {
	return &sidecarTakeoutSourceSettings{
		ReadTimeout: 60 * time.Second, ActTimeout: 10 * time.Minute, BusyInterval: time.Second, IdleInterval: 15 * time.Second,
	}
}

// See sidecarTakeoutSource.
type sidecarTakeoutCoreSource struct {
	owner    *Sidecar
	settings *sidecarTakeoutSourceSettings
	// the last standing was one that changes by itself
	busy atomic.Bool
}

// The person's readable copy of all they have, for the member signed in to api. It ends with Close, or with the Sidecar;
// the copy goes on.
func (self *Sidecar) OpenTakeoutViewController(api *Api) *SidecarTakeoutViewController {
	source := &sidecarTakeoutCoreSource{owner: self, settings: defaultSidecarTakeoutSourceSettings()}
	return newSidecarTakeoutViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarTakeoutSettings())
}

// The core's copies, nil without a core in this app.
func (self *sidecarTakeoutCoreSource) here() *sidecar.Takeout {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil
	}
	return core.Takeout()
}

// A core tells of each change. A daemon is asked, as is whether there is another one by now.
func (self *sidecarTakeoutCoreSource) follow(ctx context.Context, changed func()) {
	self.followFiles(ctx, changed)
	var followed *sidecar.Takeout
	remove := func() {}
	defer func() { remove() }()
	for {
		takeout := self.here()
		if takeout != followed {
			remove()
			followed, remove = takeout, func() {}
			if takeout != nil {
				remove = takeout.AddCallback(changed)
			}
		}
		changed()
		interval := self.settings.IdleInterval
		if takeout == nil && self.busy.Load() {
			interval = self.settings.BusyInterval
		}
		if sidecarViewWait(ctx, interval) != nil {
			return
		}
	}
}

func (self *sidecarTakeoutCoreSource) standing(ctx context.Context) (*sidecar.TakeoutStanding, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	standing, err := func() (*sidecar.TakeoutStanding, error) {
		if takeout := self.here(); takeout != nil {
			return takeout.Standing(ctx)
		}
		return self.remoteStanding(ctx)
	}()
	if err == nil && standing == nil {
		err = errors.New("takeout: no answer")
	}
	if err != nil {
		return nil, sidecarTakeoutReadErrorOf(err)
	}
	self.busy.Store(standing.State == sidecar.TakeoutCounting || standing.State == sidecar.TakeoutRunning || standing.State == sidecar.TakeoutWaiting)
	return standing, nil
}

// How a standing that wasn't read is told.
func sidecarTakeoutReadErrorOf(err error) error {
	switch id := sidecarTakeoutErrorOf(sidecarTakeoutRefusalOf(err)); id {
	case SidecarTakeoutErrorUnavailable:
		return &sidecarReadError{state: SidecarReadUnavailable, cause: err}
	case SidecarTakeoutErrorPersonOnly:
		return &sidecarReadError{state: SidecarReadNotAllowed, cause: err}
	case SidecarTakeoutErrorLocked:
		return &sidecarReadError{state: SidecarReadLocked, cause: err}
	}
	return err
}

// The core's refusal as the page's, and any other error as it is.
func sidecarTakeoutRefusalOf(err error) error {
	var refused *sidecar.TakeoutError
	if !errors.As(err, &refused) {
		return err
	}
	if refused.Problem == sidecar.TakeoutProblemWord {
		return errSidecarTakeoutAsksWord
	}
	return &sidecarTakeoutRefusal{id: sidecarTakeoutErrorOfProblem(refused.Problem), cause: err}
}

func (self *sidecarTakeoutCoreSource) measure(ctx context.Context) error {
	if takeout := self.here(); takeout != nil {
		self.busy.Store(true)
		takeout.Measure()
		return nil
	}
	self.busy.Store(true)
	return self.remoteMeasure(ctx)
}

func (self *sidecarTakeoutCoreSource) room(ctx context.Context, ask *sidecarTakeoutAsk) (*sidecar.TakeoutRoom, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.ReadTimeout)
	defer cancel()
	takeout := self.here()
	if takeout == nil {
		return self.remoteRoom(ctx, ask)
	}
	place, err := self.placeOf(takeout, ask.place, ask.placeName)
	if err != nil {
		return nil, err
	}
	room, err := takeout.Room(ctx, place, ask.logins)
	return room, sidecarTakeoutRefusalOf(err)
}

func (self *sidecarTakeoutCoreSource) begin(ctx context.Context, ask *sidecarTakeoutAsk) error {
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.ActTimeout)
	defer cancel()
	takeout := self.here()
	if takeout == nil {
		return self.remoteBegin(ctx, ask)
	}
	place, err := self.placeOf(takeout, ask.place, ask.placeName)
	if err != nil {
		return err
	}
	consent, err := self.consent(ctx, takeout, ask, false)
	if err != nil {
		return err
	}
	self.busy.Store(true)
	return sidecarTakeoutRefusalOf(takeout.Begin(ctx, &sidecar.TakeoutArgs{Place: place, Consent: consent, Logins: ask.logins && !self.host().noLogins}))
}

func (self *sidecarTakeoutCoreSource) goOn(ctx context.Context, ask *sidecarTakeoutAsk) error {
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.ActTimeout)
	defer cancel()
	takeout := self.here()
	if takeout == nil {
		return self.remoteGoOn(ctx, ask)
	}
	dir, name := ask.place, ask.placeName
	if dir == "" {
		standing, err := takeout.Standing(ctx)
		if err != nil {
			return sidecarTakeoutRefusalOf(err)
		}
		if standing.Copy == nil {
			return &sidecarTakeoutRefusal{id: SidecarTakeoutErrorFailed}
		}
		dir, name = standing.Copy.PlaceId, standing.Copy.PlaceName
	}
	place, err := self.placeOf(takeout, dir, name)
	if err != nil {
		return err
	}
	consent, err := self.consent(ctx, takeout, ask, true)
	if err != nil {
		return err
	}
	self.busy.Store(true)
	return sidecarTakeoutRefusalOf(takeout.GoOn(ctx, &sidecar.TakeoutArgs{Place: place, Consent: consent}))
}

func (self *sidecarTakeoutCoreSource) cancel(ctx context.Context) error {
	if takeout := self.here(); takeout != nil {
		takeout.Cancel()
		return nil
	}
	return self.remoteCancel(ctx)
}

func (self *sidecarTakeoutCoreSource) clearStopped(ctx context.Context) error {
	if takeout := self.here(); takeout != nil {
		return sidecarTakeoutRefusalOf(takeout.ClearStopped(ctx))
	}
	return self.remoteClear(ctx, true)
}

func (self *sidecarTakeoutCoreSource) clearDone(ctx context.Context) error {
	if takeout := self.here(); takeout != nil {
		return sidecarTakeoutRefusalOf(takeout.ClearDone(ctx))
	}
	return self.remoteClear(ctx, false)
}

// The person's typed yes, in place of an unlock that this device can't ask for (owner decision 1500).
func sidecarTakeoutTyped(word string) (sidecar.TakeoutConsent, error) {
	switch typed := strings.ToLower(strings.TrimSpace(word)); typed {
	case "":
		return "", errSidecarTakeoutAsksWord
	case sidecar.TakeoutWord:
		return sidecar.TakeoutConsentWord, nil
	}
	return "", &sidecarTakeoutRefusal{id: SidecarTakeoutErrorTyped}
}
