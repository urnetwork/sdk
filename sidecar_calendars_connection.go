//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendars_connection.go -- over which connection a calendar's server is
// reached (sidecar_calendars_view_controller.go; DESIGN-COMPUTE.md §23.7, Q-CONN-16):
// the network, whose exit's address the server sees and which is chosen ahead, or this
// device's own, where the person says so. The server sees the device's address then, and
// the app says that before anything is asked.
//
// The choice is the calendar's and goes with it to the person's other devices, each of
// which then goes over its own connection. It opens no address on the network at home: a
// server there is reached by its device's private name in the network, over either.

import (
	"github.com/urnetwork/sidecar"
)

// How the check reached the calendar's server (SidecarCalendarAdd.OverId).
const (
	// before a check, and for Google and Microsoft, whose connection has its own way
	SidecarCalendarOverNone = ""
	// the server sees an exit's address
	SidecarCalendarOverNetwork = "network"
	// the server sees this device's own address
	SidecarCalendarOverDevice = "device"
	// it is a device of the person's network, and nothing leaves that
	SidecarCalendarOverPrivate = "private"
)

// Whether the person says over which connection it goes.
func (self *sidecarCalendarAdding) ownWay() bool {
	return self.formId == SidecarCalendarFormCaldav || self.formId == SidecarCalendarFormIcs
}

func (self *sidecarCalendarAdding) egress() sidecar.AclComputeEgress {
	if self.ownWay() && self.ownConnection {
		return sidecar.AclComputeEgressDirect
	}
	return sidecar.AclComputeEgressAuto
}

// Whether the person had it go over each device's own connection.
func (self *sidecarDeskCalendar) ownConnection() bool {
	return self.egress == string(sidecar.AclComputeEgressDirect)
}

func sidecarCalendarOverOf(check *sidecar.CalendarLinkCheck) string {
	switch {
	case check.Private:
		return SidecarCalendarOverPrivate
	case check.Egress == sidecar.AclComputeEgressDirect:
		return SidecarCalendarOverDevice
	case check.Egress != "":
		return SidecarCalendarOverNetwork
	}
	return SidecarCalendarOverNone
}

// Reaches the calendar that is being added over this device's own connection, or over
// the network again. What a check found the other way is let go of. Nothing where
// CanChooseConnection is false.
func (self *SidecarCalendarsViewController) SetOwnConnection(own bool) {
	self.do(func() {
		if adding := self.current().adding; adding == nil || !adding.ownWay() || !self.settings.OwnConnection || adding.ownConnection == own {
			return
		}
		self.sayDetails(func(state *sidecarCalendarsState, adding *sidecarCalendarAdding) { adding.ownConnection = own })
	})
}
