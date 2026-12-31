//go:build !ios_extension && !sidecar_page

package sdk

import (
	"strings"
)

// "Stay on this exit" on the provider-locations screen: reconnect to one
// provider of the current connection, by its client id, so new connections keep
// that provider's IP address. A client id location is dialed directly
// (connect's fixed destination: nothing is discovered and nothing replaces it),
// and it is not a network peer, so the provider keeps carrying the traffic as
// the public exit it already is. The rows are the user's own current exits, so
// this pins one of them; it is not a way to browse all providers.
//
// On a row reached through an extender the stay pins the extender too
// (connect EXTENDER.md K10, the user's decision of 2026-10-22): the location
// carries its address (ConnectLocation.ExtenderIp), and the provider is then
// reached through that extender and nothing else. The offer pins the row's
// first extender (across a migration's two, the lower address), and only when
// the device keeps a pin (Device.GetSupportsExtenderPin): an older device
// process would drop it, so it is offered the plain stay. A stay made before
// the pin, or while the provider was direct, keeps saying it stays and is not
// offered the pin.

// What a provider row shows for "Stay on this exit" (StayOnExit.State).
const (
	StayOnExitNone string = "none"
	// the selected row offers the action
	StayOnExitOffer string = "offer"
	// the connection already stays on this provider, selected or not
	StayOnExitStaying string = "staying"
)

// What a provider row shows for "Stay on this exit".
type StayOnExit struct {
	// one of StayOnExit*
	State string
	// the extender the stay goes through: for an offer, the row's extender the
	// stay would pin; for a stay, the one it pinned. "" for none.
	ExtenderIp string
}

// GetStayOnExit returns what the provider's row shows for "Stay on this exit":
// the selected row offers it, and the provider the connection already stays on
// says so, selected or not.
func (self *ProviderLocationsViewController) GetStayOnExit(clientId string) *StayOnExit {
	row, selectedClientId := self.stayRow(clientId)
	return stayOnExitFor(
		idTextOf(strings.TrimSpace(clientId)),
		row,
		selectedClientId,
		self.device.GetConnectLocation(),
		self.device.GetSupportsExtenderPin(),
	)
}

// GetStayOnExitLocation returns the location "Stay on this exit" connects to
// for the provider's row: the provider alone, by client id, as a public exit
// (not a network peer), named by its short client id and its place, and
// through the extender its offer pins. A row's menu may offer the stay on any
// provider of the window, so this does not need the row selected. nil when the
// connection already stays on the provider or it is not in the window. The app
// connects to it through its usual connect gate.
func (self *ProviderLocationsViewController) GetStayOnExitLocation(clientId string) *ConnectLocation {
	clientId = idTextOf(strings.TrimSpace(clientId))
	row, _ := self.stayRow(clientId)
	// as the row's offer would be with the row selected
	stay := stayOnExitFor(
		clientId,
		row,
		clientId,
		self.device.GetConnectLocation(),
		self.device.GetSupportsExtenderPin(),
	)
	if stay.State != StayOnExitOffer || row == nil {
		return nil
	}
	return stayOnExitLocation(row, stay.ExtenderIp)
}

// GetStayingExtenderIp returns the extender the current location's stay pins,
// "" for none: the screen says it waits for the exit through it while the exit
// is not connected.
func (self *ProviderLocationsViewController) GetStayingExtenderIp() string {
	_, extenderIp := stayingExit(self.device.GetConnectLocation())
	return extenderIp
}

// The provider's row in the window, nil when it is not there, and the
// selected client id.
func (self *ProviderLocationsViewController) stayRow(clientId string) (*ConnectedProviderLocation, string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	var row *ConnectedProviderLocation
	if id, err := ParseId(strings.TrimSpace(clientId)); err == nil {
		if i, ok := self.window.index[id.String()]; ok {
			row = self.window.order[i]
		}
	}
	return row, self.selectedClientId
}

// The client id the location stays on and the extender it pins: only a client
// id location (a stayed exit or a network peer) stays on one, and only it
// carries a pin.
func stayingExit(location *ConnectLocation) (clientId string, extenderIp string) {
	if location == nil || location.ConnectLocationId == nil || location.ConnectLocationId.ClientId == nil {
		return "", ""
	}
	return location.ConnectLocationId.ClientId.String(), strings.TrimSpace(location.ExtenderIp)
}

// The stay decision. `row` is the provider's row in the window, nil when it is
// not there; an offer needs it.
func stayOnExitFor(
	clientId string,
	row *ConnectedProviderLocation,
	selectedClientId string,
	stayingLocation *ConnectLocation,
	pinsExtender bool,
) *StayOnExit {
	stay := &StayOnExit{
		State: StayOnExitNone,
	}
	if clientId == "" {
		return stay
	}
	stayingClientId, stayingExtenderIp := stayingExit(stayingLocation)
	if stayingClientId != "" && strings.EqualFold(clientId, stayingClientId) {
		stay.State = StayOnExitStaying
		stay.ExtenderIp = stayingExtenderIp
		return stay
	}
	if row != nil && selectedClientId != "" && strings.EqualFold(clientId, selectedClientId) {
		stay.State = StayOnExitOffer
		if pinsExtender {
			stay.ExtenderIp = firstExtenderIp(row.ExtenderIps)
		}
	}
	return stay
}

// The first of a row's comma separated extender addresses (K1 sorts them), ""
// for none.
func firstExtenderIp(extenderIps string) string {
	for _, extenderIp := range strings.Split(extenderIps, ",") {
		if extenderIp = strings.TrimSpace(extenderIp); extenderIp != "" {
			return extenderIp
		}
	}
	return ""
}

// The location a stay on the row connects to, through `extenderIp` alone when
// set.
func stayOnExitLocation(row *ConnectedProviderLocation, extenderIp string) *ConnectLocation {
	return &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{
			ClientId: row.ClientId,
		},
		Name:        stayOnExitName(row),
		City:        row.City,
		Region:      row.Region,
		Country:     row.Country,
		CountryCode: row.CountryCode,
		NetworkPeer: false,
		ExtenderIp:  extenderIp,
	}
}

// "018f…5c6d · Berlin, Germany": the short client id, which is what makes the
// location one provider, then the city (or the region) and the country. The id
// comes first so a narrow drawer trims the place rather than the id. Just the
// short id when the server does not know where the provider is.
func stayOnExitName(row *ConnectedProviderLocation) string {
	shortId := ""
	if row.ClientId != nil {
		shortId = ShortClientId(row.ClientId.String())
	}
	if !row.HasLocation {
		return shortId
	}
	var parts []string
	if row.City != "" {
		parts = append(parts, row.City)
	} else if row.Region != "" {
		parts = append(parts, row.Region)
	}
	if row.Country != "" {
		parts = append(parts, row.Country)
	}
	if len(parts) == 0 {
		return shortId
	}
	return shortId + " · " + strings.Join(parts, ", ")
}

// ShortClientId returns "018f…5c6d", the first and last four characters of a
// client id, the form a client id location is named by. A short id is returned
// as it is.
func ShortClientId(clientId string) string {
	id := []rune(strings.TrimSpace(clientId))
	if len(id) <= 12 {
		return string(id)
	}
	return string(id[:4]) + "…" + string(id[len(id)-4:])
}
