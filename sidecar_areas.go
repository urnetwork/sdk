//go:build !ios_extension && !js

// Which of the app's areas are open on this network while its Sidecar runs (AN-25), beside AN-2's network-level answer
// before any enrollment (Api.GetSidecarAvailability, api_sidecar_availability.go):
//
//	Areas()              {"v": 1, "areas": [{"area", "state", "reason", "gates"}]} for burner, bot, support, compute,
//	                     team, bridge, connected_apps and storage, in that order, each open, off or not_built: the
//	                     core's gates (the root's sidecar_areas.go), with burner's read from this SDK's own mail
//	                     attachment (GetComponentState), the one GetMail wraps. An area answered open is one whose calls
//	                     pass their gates. One off says why in reason, a code, for an app to show as unavailable; one
//	                     not_built has no surface in this SDK, for an app to show as coming. gates names the design's
//	                     gates that hold an area, G-SUP-service among them. Open never means that forwarding is on: the
//	                     bridge area opens the Bridge screens, and only EnableBridge turns forwarding on
//	AddAreasListener(l)  OnAreasChanged(areasJson) once for each change of Areas' answer after it is added: a component
//	                     attaching, support's state moving, the core's lifecycle moving
//
// An app adds the listener first and reads Areas after: a change before the read is in it, and one after it is told.
// Each listener runs on a goroutine of its own, under none of the Sidecar's locks, so it may call back into the
// Sidecar; none starts after Close returns, though one already running finishes. A closed Sidecar answers no areas and
// calls nothing. Nothing here runs in the VPN extension, and nothing opens a surface: no wrapper is made, and the
// core alone is read. The tab bar's badges (sidecar_badges.go) follow their counts with the same loop.
//
// A Sidecar attached to ur daemon asks the daemon's core (areas), so Areas waits for it, no longer than ReadTimeout.
// Its listener asks at each state event and every BadgesRefreshInterval, and hears its first answer too, since adding
// it waits for none. A daemon that has no such method answers unsupported, which a listener never hears.

package sdk

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// ur daemon's areas, as sidecar.DaemonMethodAreas names it (sidecar/daemon_areas.go);
// TestSidecarAreasMethodMatchesUr holds it to that source.
const sidecarControlMethodAreas = "areas"

type sidecarControlAreasParams struct {
	Network string `json:"network,omitempty"`
}

// GetComponentState's reason for a component this SDK has no factory for.
const sidecarComponentReasonNotBuilt = "not_built"

// A listener for this Sidecar's areas: each change of Areas' answer, as its JSON.
type SidecarAreasListener interface {
	OnAreasChanged(areasJson string)
}

// The tunables of the areas' and the badges' answers and of their listeners.
type sidecarAreasSettings struct {
	// How long Badges waits for a count the core reads from its store, and Areas and Badges for a daemon's answer.
	ReadTimeout time.Duration
	// How often a badges listener reads the counts again with no hint of a change, for a change no hint tells, as mail
	// marked read on another device, and an areas listener asks a daemon again; zero or less reads only at the hints.
	BadgesRefreshInterval time.Duration
}

// The defaults: the mail inbox's own call bound and refresh cadence (sidecar_mail.go), whose count the burner badge
// shows.
func defaultSidecarAreasSettings() *sidecarAreasSettings {
	mail := defaultSidecarMailSettings()
	return &sidecarAreasSettings{ReadTimeout: mail.CallTimeout, BadgesRefreshInterval: mail.InboxRefreshInterval}
}

// The areas as this Sidecar gates them now, as versioned JSON (the file's comment).
func (self *Sidecar) Areas() (string, error) {
	return traceWithReturnError(func() (string, error) {
		view, err := self.areas()
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(view)
		return string(encoded), err
	})
}

// The view: none once closed, the core's on the local backend with burner's gate from this SDK's mail attachment, and
// the daemon's on the remote one.
func (self *Sidecar) areas() (*sidecar.SidecarAreasView, error) {
	local, remote, closed := self.areasBackends()
	switch {
	case closed || remote == nil && local == nil:
		return &sidecar.SidecarAreasView{Version: sidecar.SidecarAreasViewVersion, Areas: []*sidecar.SidecarAreaView{}}, nil
	case remote != nil:
		ctx, cancel := context.WithTimeout(self.badgesCtx(), defaultSidecarAreasSettings().ReadTimeout)
		defer cancel()
		view := &sidecar.SidecarAreasView{}
		params := &sidecarControlAreasParams{Network: sidecarSupportNetwork(remote)}
		if err := sidecarRemoteCall(ctx, remote, sidecarControlMethodAreas, params, false, view); err != nil {
			return nil, err
		}
		return view, nil
	}
	view := local.Areas()
	state, reason := self.componentState("mail")
	return sidecarAreasWithMail(view, state, reason), nil
}

// The backends under the same lock that closes the Sidecar, and whether it has closed.
func (self *Sidecar) areasBackends() (*sidecar.Sidecar, sidecarBackend, bool) {
	if self == nil {
		return nil, nil, true
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	closed := self.closed || (self.ctx != nil && self.ctx.Err() != nil)
	return self.local, self.remote, closed
}

// view with burner's gate read from this SDK's mail attachment, which GetMail wraps: unchanged while attached,
// not_built where this SDK builds no mail, and otherwise off with the attachment's reason, unless the core holds it
// off for a reason of its own, as the lifecycle's, which stays.
func sidecarAreasWithMail(view *sidecar.SidecarAreasView, mailState string, mailReason string) *sidecar.SidecarAreasView {
	for _, area := range view.Areas {
		if area.Area != sidecar.SidecarAreaBurner || mailState == sidecarComponentStateAttached {
			continue
		}
		switch {
		case mailReason == sidecarComponentReasonNotBuilt:
			area.State, area.Reason = sidecar.SidecarAreaNotBuilt, mailReason
		case area.State == sidecar.SidecarAreaOpen || area.Reason == sidecar.SidecarAreaReasonNotAttached:
			area.State, area.Reason = sidecar.SidecarAreaOff, mailReason
		}
	}
	return view
}

// Adds listener for the areas until Close on the answer (the file's comment). On a closed Sidecar the listener is
// never called.
func (self *Sidecar) AddAreasListener(listener SidecarAreasListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		local, remote, closed := self.areasBackends()
		if listener == nil || closed || remote == nil && local == nil || self.events == nil {
			return newSub(func() {})
		}
		wake := newSidecarAreasWake()
		removes := []func(){self.events.addListener(&sidecarAreasStateWake{wake: wake})}
		if self.componentsNotify != nil {
			removes = append(removes, self.componentsNotify.add(wake))
		}
		read := func(ctx context.Context) string {
			view, err := self.areas()
			if err != nil {
				return ""
			}
			encoded, err := json.Marshal(view)
			if err != nil {
				return ""
			}
			return string(encoded)
		}
		if remote != nil {
			return self.follow(&sidecarAreasFollow{
				read:     read,
				wake:     wake,
				interval: defaultSidecarAreasSettings().BadgesRefreshInterval,
				after:    time.After,
				tell:     listener.OnAreasChanged,
				waits:    true,
			}, removes)
		}
		changed := func() <-chan struct{} {
			client, err := local.Support()
			if err != nil {
				return nil
			}
			_, changed := client.StateChange()
			return changed
		}
		return self.follow(&sidecarAreasFollow{
			read:    read,
			changed: changed,
			wake:    wake,
			tell:    listener.OnAreasChanged,
			after:   time.After,
		}, removes)
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Starts follow on a goroutine of its own until the Sidecar's Close or the answer's Close, which also calls each of
// removes once. Its baseline is read here, so a change after this returns is told; one that waits has none, and tells
// its first answer.
func (self *Sidecar) follow(follow *sidecarAreasFollow, removes []func()) Sub {
	ctx, cancel := context.WithCancel(self.events.ctx)
	if !follow.waits {
		follow.told = follow.read(ctx)
	}
	go connect.HandleError(func() { follow.run(ctx) })
	var once sync.Once
	return newSub(func() {
		once.Do(func() {
			cancel()
			for _, remove := range removes {
				remove()
			}
		})
	})
}

// One listener's follow of an answer: read again at each wake, at each close of the channel changed answered before
// the read, and every interval when positive, telling each answer that differs from the last one told.
type sidecarAreasFollow struct {
	// The answer now, "" where it cannot be read, which is never told.
	read func(ctx context.Context) string
	// A channel that closes at the next change of what read reads, nil for none; taken before each read, so no change
	// between them is lost.
	changed func() <-chan struct{}
	wake    sidecarAreasWake
	// Zero or less: no timed read.
	interval time.Duration
	after    func(wait time.Duration) <-chan time.Time
	tell     func(answer string)
	// read asks a daemon, so the caller who adds the listener must not wait for it.
	waits bool
	// The last answer told, or the baseline.
	told string
}

// Reads and tells until ctx ends, each call guarded: a listener that panics loses its own call, never the app.
func (self *sidecarAreasFollow) run(ctx context.Context) {
	for {
		var changed <-chan struct{}
		if self.changed != nil {
			changed = self.changed()
		}
		if answer := self.read(ctx); answer != "" && answer != self.told {
			self.told = answer
			if ctx.Err() != nil {
				return
			}
			trace(func() { self.tell(answer) })
		}
		var wait <-chan time.Time
		if 0 < self.interval {
			wait = self.after(self.interval)
		}
		select {
		case <-ctx.Done():
			return
		case <-self.wake:
		case <-changed:
		case <-wait:
		}
	}
}

// A follow's wake: an offer with zero wait, so it may be made under any lock, and at most one waiting. It hears the
// components listener's attachments (sidecar_component_state.go).
type sidecarAreasWake chan struct{}

// A wake with room for the one offer that waits.
func newSidecarAreasWake() sidecarAreasWake {
	return make(sidecarAreasWake, 1)
}

// Marks a change with zero wait.
func (self sidecarAreasWake) offer() {
	select {
	case self <- struct{}{}:
	default:
	}
}

// See SidecarComponentsListener.
func (self sidecarAreasWake) OnComponentsChanged() {
	self.offer()
}

// The core's lifecycle events as a follow's wake: a state event offers it, every other kind nothing.
type sidecarAreasStateWake struct {
	wake sidecarAreasWake
}

// See SidecarEventListener.
func (self *sidecarAreasStateWake) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventState) {
		self.wake.offer()
	}
}
