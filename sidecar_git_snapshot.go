//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_git_snapshot.go -- what Settings > Agents > Git and sign-ins shows of
// git outside URnetwork (sidecar_git_view_controller.go), as an app draws it.
// Every value here is immutable.
//
// A private key goes into the controller and never comes out: a snapshot has its
// public half.

// What is being done (SidecarGitSnapshot.ActId). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarGitActNone             = ""
	SidecarGitActSetPerson        = "set_person"
	SidecarGitActSaveKey          = "save_key"
	SidecarGitActRemoveKey        = "remove_key"
	SidecarGitActAddHost          = "add_host"
	SidecarGitActRemoveHost       = "remove_host"
	SidecarGitActAddRepository    = "add_repository"
	SidecarGitActRemoveRepository = "remove_repository"
	// the person's cloud computers may use a repository, or may not any more
	SidecarGitActSetRepositoryCloud = "set_repository_cloud"
)

// What adding a host or a repository waits for (SidecarGitAsk.Id), with the
// call that answers it. CancelAsk leaves each of them.
const (
	// the host's port is one that only this device's own connection reaches, and
	// the host may then see this device's own address: AllowOwnConnection
	SidecarGitAskOwnConnection = "own_connection"
	// the host shows this key, for the person to compare: ConfirmHost
	SidecarGitAskHostKey = "host_key"
	// there is no key yet: MakeKey or BringKey, for a further one, goes on with it
	SidecarGitAskNoKey = "no_key"
	// there are several keys: ChooseKey
	SidecarGitAskKey = "key"
)

// Why the page asks for the name on the person's commits (SidecarGitSnapshot.AskPersonId).
const (
	SidecarGitAskPersonNone = ""
	// a repository is on the list, and a commit there needs the name
	SidecarGitAskPersonRepository = "repository"
	// an agent's commit on this device was refused because there is none: Bot asks
	// for it too
	SidecarGitAskPersonCommit = "commit"
)

// Where the address of Suggested stands in Burner (SidecarGitSnapshot.AddressId):
// a host sends a check to it, so it must receive mail.
const (
	// nobody knows, or there is no such address to speak of
	SidecarGitAddressUnknown = ""
	// it receives mail
	SidecarGitAddressThere = "there"
	// it isn't made yet: SetPerson makes it, where the person wants that
	SidecarGitAddressFree = "free"
	// this network has no mail yet, so it receives none
	SidecarGitAddressNotReady = "not_ready"
)

// How the last act went (SidecarGitSnapshot.NoticeId).
const (
	SidecarGitNoticeNone        = ""
	SidecarGitNoticePersonSaved = "person_saved"
	// the name and address are saved, and the address couldn't be made: the person
	// makes it in Burner
	SidecarGitNoticePersonNoAddress = "person_no_address"
	// NewKey goes to a host now, by its public half
	SidecarGitNoticeKeySaved = "key_saved"
	// NewKey goes to its hosts anew, and the old one still stands there
	SidecarGitNoticeKeyReplaced = "key_replaced"
	SidecarGitNoticeKeyRemoved  = "key_removed"
	SidecarGitNoticeHostAdded   = "host_added"
	SidecarGitNoticeHostIsThere = "host_is_there"
	SidecarGitNoticeHostRemoved = "host_removed"
	// NewKey is the key made on the way, which its host doesn't know yet; nil
	// where there was one
	SidecarGitNoticeRepositoryAdded   = "repository_added"
	SidecarGitNoticeRepositoryKey     = "repository_key"
	SidecarGitNoticeRepositoryRemoved = "repository_removed"
	// nothing changed; RefusalId says why
	SidecarGitNoticeRefused = "refused"
	// the answer was lost, so nobody knows whether it was done: the page was read
	// again, and the person looks
	SidecarGitNoticeCheck = "check"
)

// Why something was refused (SidecarGitSnapshot.RefusalId and OffId), or a
// repository doesn't open (SidecarGitRepository.BlockedId): the core's codes, and
// the last two of the page's own. On ur.io RefusalId is SidecarSaveNoKey or
// SidecarSaveNotConfirmed too, where the passkey didn't confirm it.
const (
	SidecarGitRefusedNone            = ""
	SidecarGitRefusedAddress         = "address"
	SidecarGitRefusedAddressNotSsh   = "address_not_ssh"
	SidecarGitRefusedCantRead        = "cant_read"
	SidecarGitRefusedDevice          = "device"
	SidecarGitRefusedHostChanged     = "host_changed"
	SidecarGitRefusedHostKnown       = "host_known"
	SidecarGitRefusedHostUnknown     = "host_unknown"
	SidecarGitRefusedKeyNotPrivate   = "key_not_private"
	SidecarGitRefusedKeyPassphrase   = "key_passphrase"
	SidecarGitRefusedKeyPublic       = "key_public"
	SidecarGitRefusedKeyWeak         = "key_weak"
	SidecarGitRefusedMaxCount        = "max_count"
	SidecarGitRefusedName            = "name"
	SidecarGitRefusedNetwork         = "network"
	SidecarGitRefusedNoKey           = "no_key"
	SidecarGitRefusedNotEnrolled     = "not_enrolled"
	SidecarGitRefusedNotFound        = "not_found"
	SidecarGitRefusedOff             = "off"
	SidecarGitRefusedOwnConnection   = "own_connection"
	SidecarGitRefusedOwnOff          = "own_connection_off"
	SidecarGitRefusedOwnUnneeded     = "own_connection_unneeded"
	SidecarGitRefusedPolicyUnread    = "policy_unread"
	SidecarGitRefusedUnavailable     = "unavailable"
	SidecarGitRefusedUnreachable     = "unreachable"
	SidecarGitRefusedWhichKey        = "which_key"
	SidecarGitRefusedWrongPassphrase = "key_wrong_passphrase"
	// only a connection of the device's own reaches the host's port, and ur.io's page
	// can have none: an app has to be used
	SidecarGitRefusedOwnNever = "own_connection_never"
	// the key's copy for this device comes from another one of the person's
	SidecarGitRefusedKeyWaiting = "key_waiting"
	// anything else, a newer daemon's reason among it
	SidecarGitRefusedFailed = "failed"
)

// The name and address on the person's commits.
type SidecarGitPerson struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// A key by its kind and fingerprint, as a host's own page writes them.
type SidecarGitFingerprint struct {
	// a name such as Ed25519
	TypeName string `json:"type_name"`
	// shown whole
	Text string `json:"text"`

	// the kind as SSH names it
	kind string
}

type SidecarGitFingerprintList struct {
	exportedList[*SidecarGitFingerprint]
}

func NewSidecarGitFingerprintList() *SidecarGitFingerprintList {
	return &SidecarGitFingerprintList{
		exportedList: *newExportedList[*SidecarGitFingerprint](),
	}
}

// One of the person's SSH keys.
type SidecarGitKey struct {
	Key string `json:"key"`
	// "" where the person gave none
	Name string `json:"name"`
	// this version can't read it, so it opens nothing here, has no other field,
	// and can only be removed
	Unread bool `json:"unread"`
	// the line to add at a host, to copy as it is; it is no secret
	PublicLine  string                 `json:"public_line"`
	Fingerprint *SidecarGitFingerprint `json:"fingerprint"`
	// the person brought it, so it may be in use elsewhere too
	Brought       bool  `json:"brought"`
	SavedAtMillis int64 `json:"saved_at_millis"`
	// this device has its copy; else another of the person's devices gives it one
	Here bool `json:"here"`
	// the devices that had it and are the person's no more, "" for one whose name
	// isn't known. While there is one the key needs a new one in its place
	FormerDeviceNames *StringList `json:"former_device_names"`
	// what stops opening without it, and the hosts of those
	RepositoryNames *StringList `json:"repository_names"`
	HostNames       *StringList `json:"host_names"`
}

type SidecarGitKeyList struct {
	exportedList[*SidecarGitKey]
}

func NewSidecarGitKeyList() *SidecarGitKeyList {
	return &SidecarGitKeyList{
		exportedList: *newExportedList[*SidecarGitKey](),
	}
}

// One git host.
type SidecarGitHost struct {
	// with its port where its addresses name one
	Name string `json:"name"`
	// its keys come with the app, so it is always listed and can't be removed
	Known bool `json:"known"`
	// its own page for adding a key, "" for none known
	KeysPageUrl  string                     `json:"keys_page_url"`
	Fingerprints *SidecarGitFingerprintList `json:"fingerprints"`
	// when the person confirmed it, 0 for a known one
	ConfirmedAtMillis int64 `json:"confirmed_at_millis"`
	// only this device's own connection reaches its port, and the person allowed
	// that; AddHost with its name asks for it again
	NeedsOwnConnection bool `json:"needs_own_connection"`
	OwnConnection      bool `json:"own_connection"`
	// what stops opening without it
	RepositoryNames *StringList `json:"repository_names"`
}

type SidecarGitHostList struct {
	exportedList[*SidecarGitHost]
}

func NewSidecarGitHostList() *SidecarGitHostList {
	return &SidecarGitHostList{
		exportedList: *newExportedList[*SidecarGitHost](),
	}
}

// One repository that the person's agents may use.
type SidecarGitRepository struct {
	// its host and path, which a screen never cuts
	Name     string `json:"name"`
	Address  string `json:"address"`
	HostName string `json:"host_name"`
	// the row of the key that opens it, and that key's name
	KeyKey          string `json:"key_key"`
	KeyName         string `json:"key_name"`
	AllowedAtMillis int64  `json:"allowed_at_millis"`
	// agents on the person's cloud computers may use it too (SetRepositoryCloudComputers)
	CloudComputers bool `json:"cloud_computers"`
	// why this device can't open it as things stand here, a SidecarGitRefused*
	// value; "" for nothing known against it. The host may still refuse the key
	BlockedId string `json:"blocked_id"`
}

type SidecarGitRepositoryList struct {
	exportedList[*SidecarGitRepository]
}

func NewSidecarGitRepositoryList() *SidecarGitRepositoryList {
	return &SidecarGitRepositoryList{
		exportedList: *newExportedList[*SidecarGitRepository](),
	}
}

// A question on the way of what is added.
type SidecarGitAsk struct {
	// a SidecarGitAsk* value
	Id       string `json:"id"`
	HostName string `json:"host_name"`
	// the repository that is added, "" for the host alone
	RepositoryName string `json:"repository_name"`
	// the key the host shows now, for SidecarGitAskHostKey; nil otherwise
	Fingerprint *SidecarGitFingerprint `json:"fingerprint"`
}

// What the page draws.
type SidecarGitSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// why no agent can use a host outside URnetwork here now, a
	// SidecarGitRefused* value; "" where it can. The rest still shows
	OffId string `json:"off_id"`
	// false on a device that can't use a key, which shows everything and offers no
	// change
	CanChange bool `json:"can_change"`
	// nil until the person set it. Suggested then fills in the form, and is nil
	// where there is nothing to offer, as in a team
	Person    *SidecarGitPerson `json:"person"`
	Suggested *SidecarGitPerson `json:"suggested"`
	// a SidecarGitAddress* value for Suggested's address, while the person has none
	// or has that one
	AddressId string `json:"address_id"`
	// a SidecarGitAskPerson* value: whether to ask for the name now, and why
	AskPersonId  string                    `json:"ask_person_id"`
	Keys         *SidecarGitKeyList        `json:"keys"`
	Hosts        *SidecarGitHostList       `json:"hosts"`
	Repositories *SidecarGitRepositoryList `json:"repositories"`
	// entries beside the unread keys that this version can't read
	UnreadCount int `json:"unread_count"`

	// a SidecarGitAct* value, and the row it is about, "" for none
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// nil while nothing is asked
	Ask *SidecarGitAsk `json:"ask"`

	// a SidecarGitNotice* value, with the name of what it is about
	NoticeId   string `json:"notice_id"`
	NoticeName string `json:"notice_name"`
	// where NewKey goes, "" for a key that no host is named for
	NoticeHostName string `json:"notice_host_name"`
	RefusalId      string `json:"refusal_id"`
	// the key that a changed host shows now, nil otherwise
	NoticeFingerprint *SidecarGitFingerprint `json:"notice_fingerprint"`
	// the key that the notice is about, for its public half; nil for none
	NewKey *SidecarGitKey `json:"new_key"`
}
