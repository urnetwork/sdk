//go:build !ios_extension

package sdk

// sidecar_mail_indexer_notice.go -- what every member is told of a cloud computer
// that receives the network's mail (DESIGN-COMPUTE.md §11.10): on the mail
// indexer's screen for as long as there is one, and on Burner's home until the
// person said Got it on this device.
//
//   - It stands from the moment one was set up, in a Team 24 hours before that
//     computer receives anything, and whether or not it ever answered.
//   - It says who can read the mail there. No app calls that computer genuine,
//     checked or secure: this device only knows that the one that answers is the
//     one that an Owner or Admin let in (AnsweredAtMillis).
//   - Owners and Admins are told again each time it was started on a new computer,
//     and by which device.

// Who can read the mail of a computer beside the network (SidecarMailIndexerNotice.Readers and
// SidecarComputeLaunchTerms.MailReaders), "" for nobody that is known of. An app
// says it with a warning's look, never smaller than the text beside it.
const (
	// burner_indexer_readers_cathedral
	SidecarMailReadersCathedral = "cathedral"
)

// Whether this member lets the indexer read and search their saved mail
// (SidecarMailIndexerSnapshot.SavedMail), "" while that isn't known.
const (
	SidecarMailSavedShared    = "shared"
	SidecarMailSavedNotShared = "not_shared"
)

// A cloud computer that receives the network's mail. Immutable.
type SidecarMailIndexerNotice struct {
	// names this notice, for DismissIndexerNotice: another one after a new computer was set up, for Owners and Admins after
	// each new start too
	Key       string `json:"key"`
	EnclaveId string `json:"enclave_id"`
	// cathedral, and what the screens call it
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	// a SidecarMailReaders* value
	Readers string `json:"readers"`
	// who set it up: this person, or a member's name and their device's, "" where they aren't known
	SetUpByMe     bool   `json:"set_up_by_me"`
	SetUpBy       string `json:"set_up_by"`
	SetUpByDevice string `json:"set_up_by_device"`
	SetUpAtMillis int64  `json:"set_up_at_millis"`
	// from when it receives everybody's new mail, and that it does now
	ReceivesFromMillis int64 `json:"receives_from_millis"`
	Receiving          bool  `json:"receiving"`
	// for an Owner or Admin alone: it was started again on a new computer, by this device. "" for no name
	Restarted       bool   `json:"restarted"`
	StartedByDevice string `json:"started_by_device"`
	// when it last answered this device, 0 for never. It says which computer answers, and nothing of what runs there
	AnsweredAtMillis int64 `json:"answered_at_millis"`
}
