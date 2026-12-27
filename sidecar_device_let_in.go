//go:build !ios_extension

package sdk

// sidecar_device_let_in.go -- what let a device into the network, as its row in the
// network's log says: a person, an auth key that lets devices in without a question, or
// nothing but the network's own beginning (DESIGN.md §7.8 and §7.9).
//
// The log says it, so no server can. A key's name is the Team's own words, and is there
// only while the network's config still has it.

// How a device came in (SidecarDeviceLetIn.WayId).
const (
	// it made the network
	SidecarLetInFirst = "first"
	// the person let it in from another device of theirs
	SidecarLetInOwn = "own"
	// somebody of the Team let it in
	SidecarLetInPerson = "person"
	// an auth key that lets devices in without a question
	SidecarLetInKey = "key"
)

// What let a device in.
type SidecarDeviceLetIn struct {
	// a SidecarLetIn* value
	WayId string `json:"way_id"`
	// person and key: who let it in or made the key, "" where no name is known: other
	// people's words
	Person string `json:"person"`
	// key: what the Team calls the key, "" for none, and the role that its devices take
	KeyName string `json:"key_name"`
	Role    string `json:"role"`
	// unix milliseconds
	AtMillis int64 `json:"at_millis"`
	// key: the key can still let devices in
	KeyStands bool `json:"key_stands"`
}
