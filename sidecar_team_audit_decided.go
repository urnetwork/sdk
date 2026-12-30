//go:build !ios_extension

package sdk

// sidecar_team_audit_decided.go -- beside a Team's audit log, for an Owner: what
// this device took from a shortened log (DESIGN-UI.md's D-UI-144; DESIGN.md §7.9,
// owner decision 1174). A new device checks the network's log against the signed
// records from its first entry on. The records don't hold the settings of their
// time, so for a few signed statements they can't say whether they took effect,
// and the log's own list decides. Each stands here once, with who signed it. It
// is no alarm: none can give anybody a role.

// What was signed (SidecarTeamAuditDecidedRow.KindId).
const (
	SidecarTeamDecidedAddDevice     = "add_device"
	SidecarTeamDecidedConfirmDevice = "confirm_device"
	SidecarTeamDecidedRemoveDevice  = "remove_device"
	SidecarTeamDecidedRemovePerson  = "remove_person"
	SidecarTeamDecidedOther         = "other"
)

// One statement whose outcome this device has from the log's list alone.
type SidecarTeamAuditDecidedRow struct {
	Key string `json:"key"`
	// a SidecarTeamDecided* value
	KindId string `json:"kind_id"`
	// the list says that it counts. Else it says that it doesn't
	Took bool `json:"took"`
	// the device and the person it is about, "" for each it doesn't name. A device's
	// name is "" where the Team's config doesn't hold it any more
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	PersonId   string `json:"person_id"`
	// their address, "" where it isn't known
	PersonName string `json:"person_name"`
	// who signed it; both ids are "" for a recovery key
	SignerDeviceId   string `json:"signer_device_id"`
	SignerDeviceName string `json:"signer_device_name"`
	SignerPersonId   string `json:"signer_person_id"`
	SignerPersonName string `json:"signer_person_name"`
	// who signed the list, and when, in unix milliseconds
	ListDeviceId   string `json:"list_device_id"`
	ListDeviceName string `json:"list_device_name"`
	ListPersonId   string `json:"list_person_id"`
	ListPersonName string `json:"list_person_name"`
	ListMillis     int64  `json:"list_millis"`
}

type SidecarTeamAuditDecidedRowList struct {
	exportedList[*SidecarTeamAuditDecidedRow]
}
