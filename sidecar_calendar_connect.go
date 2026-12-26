//go:build !ios_extension && !js

// A google or microsoft calendar's connection from the app (DESIGN-COMPUTE §25.13, §15.3; MAILCAL-M13-12): what ur
// calendar link set --google|--microsoft looks for, made by CONN's flow when the person has none
// (sidecar_connections_acts.go), before CheckLink lists the account's calendars through it and SetLink saves the
// person's pick (sidecar_calendar.go):
//
//	Connect(json, listener)  json {"form": "google" | "microsoft", "connection", "label", "egress", "app_link"}: with
//	                         connection, the person's connection of that label, of the form's service, given the
//	                         calendar feature by its own sign-in (Connections().AddFeature); without, a new connection
//	                         of the form's service with the calendar feature alone (Connections().Connect), label,
//	                         egress and app_link as that takes them. The listener hears the end once, in the
//	                         connections' shape ({"connection": {...}, "features_off": [...]}, else {"refusal":
//	                         {"code"}}); the app then calls CheckLink with {"form", "connection": the label it names}
//
// Refused before anything is read: a request that does not read, a form other than google and microsoft, or a
// connection named beside a new one's fields (errSidecarCalendarRequest); then as Connections' acts refuse, with no core
// or no browser seam; then a connection of that label that is not of the form's service, or none, no_connection.
// Each act is the person's in the app's UI, as Connections' are. An app on a desktop's daemon reads the connection there,
// and the daemon runs the sign-in, as Connections' acts are run (sidecar_connections_remote.go). Nothing here runs in the
// VPN extension. Safe for concurrent use.

package sdk

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The connection feature a calendar link's calls take (§25.13's Scopes row), as the root's calendar_oauth_link.go names
// it: an identifier.
const sidecarCalendarConnectionFeature = "calendar"

// Connect's json (see the file header).
type sidecarCalendarConnectRequest struct {
	Form sidecar.CalendarLinkForm `json:"form"`
	// The person's connection to give the calendar feature; none for a new connection.
	Connection string `json:"connection,omitempty"`
	// A new connection's label, exit and Android App Link, as Connections' Connect takes them.
	Label   string                   `json:"label,omitempty"`
	Egress  sidecar.AclComputeEgress `json:"egress,omitempty"`
	AppLink bool                     `json:"app_link,omitempty"`
}

// requestJson read strictly (see the file header); errSidecarCalendarRequest for one that does not read.
func sidecarCalendarConnectOf(requestJson string) (*sidecarCalendarConnectRequest, error) {
	request := &sidecarCalendarConnectRequest{}
	if err := sidecarCalendarDecodeStrict(requestJson, request); err != nil || !request.Form.Oauth() ||
		(request.Connection != "" && (request.Label != "" || request.Egress != "" || request.AppLink)) {
		return nil, errSidecarCalendarRequest
	}
	return request, nil
}

// A new connection's request as Connections' Connect takes it: the form's service, the calendar feature alone.
func (self *sidecarCalendarConnectRequest) connectRequest() *sidecarConnectRequest {
	return &sidecarConnectRequest{Service: string(self.Form), Features: []string{sidecarCalendarConnectionFeature},
		Label: self.Label, Egress: self.Egress, AppLink: self.AppLink}
}

// A google or microsoft calendar's connection, the person's act in the app (see the file header).
func (self *SidecarCalendar) Connect(requestJson string, listener SidecarConnectListener) error {
	return traceWithError(func() error {
		request, err := sidecarCalendarConnectOf(requestJson)
		if err != nil {
			return err
		}
		if self.owner == nil {
			return ErrSidecarComputeNotBuilt
		}
		connections := self.owner.Connections()
		if request.Connection == "" {
			data, err := json.Marshal(request.connectRequest())
			if err != nil {
				return err
			}
			return connections.Connect(string(data), listener)
		}
		// an existing connection: refused as AddFeature refuses before anything is read, then held to the form's service
		var view *sidecar.ConnectionView
		if remote := connections.remote(); remote != nil {
			if connections.host() == nil {
				return errSidecarConnectNoHost
			}
			view, err = sidecarRemoteConnectionView(self.ctx(), remote, request.Connection)
		} else {
			local, _, signInErr := connections.signIn()
			if signInErr != nil {
				return signInErr
			}
			view, err = sidecarConnectionView(self.ctx(), local, request.Connection)
		}
		if errors.Is(err, sidecar.ErrConnectionNotFound) || (err == nil && (view == nil || view.Service != string(request.Form))) {
			return &sidecarCalendarRefusalError{code: sidecar.DaemonCalendarCodeNoConnection}
		}
		if err != nil {
			return err
		}
		return connections.AddFeature(request.Connection, sidecarCalendarConnectionFeature, listener)
	})
}
