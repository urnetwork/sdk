//go:build !sidecar_page

package sdk

import (
	"bytes"
	"cmp"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// ConnectedProviderLocation is one currently connected (routing-eligible)
// window provider with its location and connected-since time.
//
// The connected-since time is stamped by the device hosting the window when
// the provider becomes routing-eligible. It survives network changes, resets
// on a destination change or same-provider reconnect, and providers rotate
// out at the window's max client lifetime (~60 min), so durations top out
// around there. A viewer on another device computes duration against its own
// clock, so cross-device clock skew shifts displayed durations.
type ConnectedProviderLocation struct {
	// note gomobile does not support struct composition

	// ClientId is the egress provider's client id (the destination tail) —
	// the id that identifies the provider to the user.
	ClientId    *Id
	Country     string
	CountryCode string
	Region      string
	City        string
	// region centroid
	RegionLat float64
	RegionLon float64
	// city centroid
	CityLat float64
	CityLon float64
	// HasLocation is false when the provider's location is unknown: the
	// user's own fixed peers, restored window identities, and older servers.
	HasLocation          bool
	HasRegionCoordinates bool
	HasCityCoordinates   bool
	// ConnectedSinceMillis is the unix millis when the provider became
	// routing-eligible in the window. 0 when unknown (an older device peer).
	// The ui derives the connected duration from this and ticks it locally.
	ConnectedSinceMillis int64
	// IpFamily is the provider's address-family category: IpFamilyDualstack,
	// IpFamilyV4Only or IpFamilyV6Only. A legacy provider (an older server or
	// device peer, a fixed peer) reads as v4-only.
	IpFamily string
	// IpFamilyLabel is the short display form of IpFamily: IpFamilyLabelBoth,
	// IpFamilyLabelV4 or IpFamilyLabelV6, for the provider rows.
	IpFamilyLabel string
	// ExtenderIps are the extender addresses carrying this client's live
	// platform transports to the provider right now (EXTENDER.md K1), comma
	// separated in canonical form, because gomobile binds no string slice:
	// empty over a direct or p2p route, one address through an extender, and
	// briefly two across a transport migration. The same values the provider's
	// grid point carries, so the provider rows and the connect grid agree.
	ExtenderIps string
	// ExtenderColorHexes are the colors of those addresses (K3), comma
	// separated in the SAME order, so an app pairs the two lists by index and
	// never recomputes a color itself.
	ExtenderColorHexes string
}

type ConnectedProviderLocationList struct {
	exportedList[*ConnectedProviderLocation]
}

func NewConnectedProviderLocationList() *ConnectedProviderLocationList {
	return &ConnectedProviderLocationList{
		exportedList: *newExportedList[*ConnectedProviderLocation](),
	}
}

// fired whenever the connected provider set or its locations may have
// changed. Consumers re-read `Device.GetConnectedProviderLocations`.
type ConnectedProviderLocationChangeListener interface {
	ConnectedProviderLocationsChanged()
}

// deriveConnectedProviderLocations maps the monitor's retained events — the
// currently tracked window providers — to the exported list: active
// (routing-eligible) providers only, sorted oldest-connected first, unknown
// connected-since last, egress client id as the tiebreak.
func deriveConnectedProviderLocations(providerEvents map[connect.Id]*connect.ProviderEvent) *ConnectedProviderLocationList {
	providerId := func(event *connect.ProviderEvent) connect.Id {
		if event.EgressClientId != (connect.Id{}) {
			return event.EgressClientId
		}
		// events from an older device peer lack the egress id
		return event.ClientId
	}
	connectedSinceMillis := func(event *connect.ProviderEvent) int64 {
		if event.EventTime.IsZero() {
			return 0
		}
		return event.EventTime.UnixMilli()
	}

	active := []*connect.ProviderEvent{}
	for _, providerEvent := range providerEvents {
		if providerEvent != nil && providerEvent.State.IsActive() {
			active = append(active, providerEvent)
		}
	}
	slices.SortFunc(active, func(a, b *connect.ProviderEvent) int {
		aSince := connectedSinceMillis(a)
		bSince := connectedSinceMillis(b)
		if aSince == 0 {
			aSince = math.MaxInt64
		}
		if bSince == 0 {
			bSince = math.MaxInt64
		}
		if c := cmp.Compare(aSince, bSince); c != 0 {
			return c
		}
		aId := providerId(a)
		bId := providerId(b)
		if c := bytes.Compare(aId[:], bId[:]); c != 0 {
			return c
		}
		// a provider in two windows has an event of each window client
		return bytes.Compare(a.ClientId[:], b.ClientId[:])
	})

	locations := NewConnectedProviderLocationList()
	for _, providerEvent := range active {
		location := &ConnectedProviderLocation{
			ClientId:             newId(providerId(providerEvent)),
			ConnectedSinceMillis: connectedSinceMillis(providerEvent),
			IpFamily:             ipFamilyValue(providerEvent.IpFamily),
			IpFamilyLabel:        ipFamilyLabel(providerEvent.IpFamily),
		}
		location.ExtenderIps, location.ExtenderColorHexes = extenderIpsAndColorHexes(
			providerEvent.ExtenderIps,
		)
		if l := providerEvent.Location; l != nil {
			location.HasLocation = true
			location.Country = l.Country
			location.CountryCode = l.CountryCode
			location.Region = l.Region
			location.City = l.City
			if c := l.RegionCoordinates; c != nil {
				location.HasRegionCoordinates = true
				location.RegionLat = c.Lat
				location.RegionLon = c.Lon
			}
			if c := l.CityCoordinates; c != nil {
				location.HasCityCoordinates = true
				location.CityLat = c.Lat
				location.CityLon = c.Lon
			}
		}
		locations.Add(location)
	}
	return locations
}

// ColorHex is the provider's dot color: its country's color when its location
// is known, else the stable per-client color, the same rule on every platform.
func (self *ConnectedProviderLocation) ColorHex() string {
	if self == nil {
		return ""
	}
	if self.HasLocation && self.CountryCode != "" {
		return GetColorHex(self.CountryCode)
	}
	if self.ClientId != nil {
		return GetColorHex(self.ClientId.String())
	}
	return ""
}

// The providers the user removed from the window (Device.RemoveConnectedProvider),
// kept out of the connected provider locations until the window reports them
// gone (support inbox 10222). The window drops a removed client asynchronously,
// and the removal tells the provider location listeners at once, so the screen
// re-read the list while the provider was still active and the row it had just
// removed came back for a second or two, until the provider's Removed event.
//
// A held provider is released when the window's events no longer report it
// active, so a provider the same connection dials again later (a fixed
// destination redials its peer) shows again, and after MaxHoldDuration in any
// case, so a Removed event that never arrives cannot hide a provider for good.
// A new connection releases them all. Safe for concurrent use.
type removedProviderHold struct {
	settings *removedProviderHoldSettings

	stateLock sync.Mutex
	// egress client id -> when it was held
	heldTimes map[connect.Id]time.Time
}

type removedProviderHoldSettings struct {
	// The longest a removed provider is hidden while the window still reports
	// it active. A window reaps a removed client within a second or two; a
	// minute leaves room for a slow window and the device rpc. Non-positive
	// holds until the window reports the provider gone.
	MaxHoldDuration time.Duration
}

func defaultRemovedProviderHoldSettings() *removedProviderHoldSettings {
	return &removedProviderHoldSettings{
		MaxHoldDuration: 60 * time.Second,
	}
}

func newRemovedProviderHold(settings *removedProviderHoldSettings) *removedProviderHold {
	return &removedProviderHold{
		settings:  settings,
		heldTimes: map[connect.Id]time.Time{},
	}
}

func (self *removedProviderHold) hold(clientId connect.Id, now time.Time) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.heldTimes[clientId] = now
}

func (self *removedProviderHold) release(clientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.heldTimes, clientId)
}

func (self *removedProviderHold) releaseAll() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.heldTimes)
}

// Releases the held providers the events no longer report active, and the
// ones held past MaxHoldDuration.
func (self *removedProviderHold) observe(providerEvents map[connect.Id]*connect.ProviderEvent, now time.Time) {
	active := map[connect.Id]bool{}
	for _, providerEvent := range providerEvents {
		if providerEvent == nil || !providerEvent.State.IsActive() {
			continue
		}
		active[providerEvent.ClientId] = true
		if providerEvent.EgressClientId != (connect.Id{}) {
			active[providerEvent.EgressClientId] = true
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for clientId, heldTime := range self.heldTimes {
		expired := 0 < self.settings.MaxHoldDuration && self.settings.MaxHoldDuration <= now.Sub(heldTime)
		if !active[clientId] || expired {
			delete(self.heldTimes, clientId)
		}
	}
}

// The locations without the held providers, as a new list.
func (self *removedProviderHold) visible(locations []*ConnectedProviderLocation, now time.Time) *ConnectedProviderLocationList {
	visible := NewConnectedProviderLocationList()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, location := range locations {
		if location != nil && location.ClientId != nil {
			if heldTime, held := self.heldTimes[location.ClientId.toConnectId()]; held {
				if self.settings.MaxHoldDuration <= 0 || now.Sub(heldTime) < self.settings.MaxHoldDuration {
					continue
				}
			}
		}
		visible.Add(location)
	}
	return visible
}

// The window's connected provider locations as the screen shows them: the
// held providers left out, once the events released the ones that are gone.
func (self *removedProviderHold) connectedProviderLocations(
	providerEvents map[connect.Id]*connect.ProviderEvent,
	now time.Time,
) *ConnectedProviderLocationList {
	self.observe(providerEvents, now)
	return self.visible(deriveConnectedProviderLocations(providerEvents).getAll(), now)
}
