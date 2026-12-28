//go:build !ios_extension && (!js || sidecar_page)

// Burner's address book (DESIGN-UI.md's Burner screens B1, B2, B6, B8, B9 and B15 to B17; DESIGN.md §15.6, §15.7,
// §15.8, §15.9, §18.5; UI-HANDOFF.md section 5.4's sdk-mail-wiring): the view controller those screens bind, made once
// per SidecarMail, so once per Sidecar (SidecarMail.Book), over SidecarMail's backend: the core's MailClient in process,
// or on the remote backend ur daemon's methods that call the same MailClient calls, so a desktop app shows what its
// daemon holds and both answer the same JSON. Every structure is JSON text, as gomobile binds strings, int64, bool,
// errors and listener interfaces alone.
//
//	State()                  the book: where the mail lives (sidecar_mail_place.go), and on a Community device that
//	                         is not paired with the receiver only that, "Mail is on <receiver>" with Pair and Set up a
//	                         store indexer offered in place of every list below (D-SDK-41; DESIGN-UI.md's B1, B2, B8),
//	                         while a paired device whose receiver is away reads what it kept, each part it did not
//	                         keep unavailable with EVS_HOLDER_OFFLINE; the receiver coverage and its copy; the network's admin, id and agent
//	                         addresses, each with whether it delivers to this member; the groups, each with its
//	                         members and whether this device manages it; the member's preferences on addresses
//	                         and groups; the categories, this member's burners each
//	                         with its state and the vault entries under its label; the vault entries of no burner; the
//	                         network's people; and the parts that could not be read, each with its MAIL_ code. A
//	                         rotated category is one category under its current label, with current_address and
//	                         address_history, each address it has had oldest first with its label, state, when it
//	                         was rotated and when it stops receiving (ends_at_ms), and the sites of every one of
//	                         them, so a site still at an earlier address is one to update (B13). It
//	                         carries no password, note, TOTP secret or code: Entry and Codes answer those on request.
//	                         A selection change during a remote read leaves the book unavailable
//	AddListener(listener)    OnBookChanged once an action through the book changed something, and once a refresh,
//	                         every BookRefreshInterval while a listener is held, reads a State other than the one last
//	                         answered, a change another device made among them; on a Go thread, so hop to the UI's
//	CheckAddress(localPart)  whether <localPart>@<net>.<root> may be made: shaped as §15.8 says, not reserved, not
//	                         taken (B2's, B9's and B15's Available)
//	CreateAddress(json)      {"local_part"}: an id into this member's mailbox (B2's Create your address, B9's Add
//	                         inbox), an outward action
//	SetInboxSettings(json)   {"address", "display_name", "in_all_inboxes", "notify"}: changes the given fields for
//	                         one inbox (B9). An empty name uses its address. Omitted fields keep their values
//	DeleteAddress(json)      {"local_part", "expected_repo_id"}: removes an id or group address (B16) through the
//	                         approval gate. A group's repo and mail stay with its members
//	CreateGroup(json)        {"local_part", "display_name", "private", "member_ids"}: creates the group's address and
//	                         repo, returns repo_id and uses that repo for each initial member (B15)
//	AddGroupMembers(json)    {"group", "member_ids", "expected_repo_id"}: each one's record and reader grant (B17)
//	RemoveGroupMember(json)  {"group", "member_id", "expected_repo_id"}: the record, then the RepoRevoke (B16)
//	CreateCategory(json)     {"site"}: a burner and its site's vault entry (B8's new category), an outward action
//	PauseCategory(json)      {"address", "paused"}: a burner, by address or label, paused or resumed (B6)
//	BurnCategory(json)       {"address"}: a burner burned for good (B6)
//	RotateAddress(json)      {"address", "stop_now"}: a category's address rotated (B13; §15.9's Rotation, AN-10): a
//	                         new label drawn as a new burner's is, the name before the @ kept, an outward action as
//	                         CreateCategory is. The old address keeps receiving into the category's inbox for 30 days
//	                         (the core's MailBurnerSettings.RotationKeep), or stops now, and then burns, its mail
//	                         kept; answers the new address and label, previous_address and ends_at_ms. The same
//	                         rotation asked again answers the one that stands
//	CreateAdminInbox()       the network's admin@, made, finished, moved to a Team or repaired, a person's confirmed act
//	                         (sidecar_mail_admin.go); State's admin_inbox says how far it is and whether it may be here
//	Entry(entryId)           one vault entry with its password and notes, never its TOTP secret (B6's site card),
//	                         and its passkey's public parts, {"credential_id", "rp_id", "user_handle", "user_name",
//	                         "created_millis"}, never its private key. Where ur daemon holds the vault it says which of
//	                         them the entry has, and one at a time comes after the computer's unlock
//	                         (sidecar_mail_secret.go)
//	PutEntry(json)           {"entry_id", "address", "title", "username", "password", "urls", "notes", "totp",
//	                         "clear_totp", "rotate"}: only the fields given change, an empty one included; no entry_id
//	                         makes an entry (B6's edits, B8's login for an existing category). totp is
//	                         {"secret_base32", "algorithm", "digits", "period"}, every field given (RFC 6238; the core
//	                         defaults none). rotate says the password given replaces the site's (B7): the old one is
//	                         also written into the entry's notes, on a line of its own under today's date
//	DeleteEntry(entryId)     shreds the entry's every version (owner decision 61)
//	Codes(sinceMillis)       the one-time codes, newest first (B1's and B6's live code); the app reads them again at
//	                         each one's expires_millis, since State does not change with them. ur daemon answers
//	                         mail's alone: a login's own takes the computer's unlock
//	UsedAt(entryId)          the domains the entry's address got mail from
//	GeneratePassword(json)   {"policy": {"length", "classes"}}: {"password"}, a fresh draw from the system generator
//	                         (B7's preview and redraw; AN-9), the classes from lowercase, uppercase, digits and
//	                         symbols, each covered, within the core's MailSettings' Password bounds; the owner's
//	                         consented device's alone, on the local backend only: the remote one answers
//	                         unavailable (sidecar_mail_book_password.go), and a desktop app's screens draw through
//	                         the daemon (sidecar_mail_secret.go). It writes nothing, so no listener hears of it
//	CreatePasskey(json)      a site's passkey and its WebAuthn registration, and GetPasskeyAssertion(json) its
//	                         signature: sidecar_mail_passkeys.go (AN-8); State's sites say has_passkey
//
// A supplied expected_repo_id must match the selected group's repo. Omission keeps the address-only call.
// An action answers {"ok": true, ...} with what it made; {"ok": false, "code", "message"} for a refusal, using
// SidecarMail's codes, including group_changed for a stale group. For an outward action §5.4's gate holds, it answers
// {"ok": false, "approval_id"}, which the app shows as waiting on another approval-capable device. An action's error
// is for a request that does not parse, and State's is for a mail that has closed. The vault's calls, the codes and inbox
// preferences are the owner's consented devices' alone. The remote backend confirms each of these calls.
//
// What the screens still lack (sdk-mail-wiring's report): unread counts and every message list (sdk-mail-read);
// people's names and invitations (the server's member routes, sdk-team-surface); and DESIGN-UI.md's newer Burner rules:
// per-site cards with their notes and category notes and Rotate's password history (sdk-ui-mail-cards), the dated
// line with the old address that B13 puts in a category's notes among them, which no core record holds yet
// (address_history carries the address and its date meanwhile): State's categories and sites keep room for them. Passkeys are sidecar_mail_passkeys.go's. Nothing here logs an address, a password, a code or a
// secret (I-7, I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// A listener of the book.
type SidecarMailBookListener interface {
	// The book changed: State answers anew.
	OnBookChanged()
}

// Burner's address book (the file's comment). Safe for concurrent use.
type SidecarMailBook struct {
	mail *SidecarMail

	stateLock sync.Mutex
	listeners map[*sidecarMailBookListen]bool
	// the refresh's end while a listener is held, nil while none is
	refreshCancel context.CancelFunc
	// takes one change an action made, which the refresh tells the listeners
	changed chan struct{}
	// the hash of the State last answered or refreshed, so a refresh tells only a change
	stateSha256 [32]byte
	// the refresh's wait, time.After but where a test drives it
	after func(d time.Duration) <-chan time.Time
}

// One AddListener's listener.
type sidecarMailBookListen struct {
	listener SidecarMailBookListener
}

// What the book's request parsing refuses: the text names no value the request held.
var errSidecarMailBookRequest = errors.New("mail book: the request is malformed")

// Burner's address book for this mail, made at the first call and the same one at every call after.
func (self *SidecarMail) Book() *SidecarMailBook {
	book, _ := traceWithReturn(func() *SidecarMailBook {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.book == nil {
			self.book = &SidecarMailBook{mail: self, listeners: map[*sidecarMailBookListen]bool{}, changed: make(chan struct{}, 1), after: time.After}
		}
		return self.book
	})
	return book
}

// The book's offers on a device the receiver's mail is not reachable from: Pair, Storage().Pairings()' (D-SDK-40),
// and Set up a store indexer, where Storage().CanSetUpMailStore says that this device may (sidecarMailStoreOffer): an
// Owner's, once the devices' files can move into it (DESIGN-UI.md's B1, B2, B8; D-UI-14; owner decision 1473). Format
// values: apps read them.
const (
	sidecarMailBookOfferPair         = "pair"
	sidecarMailBookOfferStoreIndexer = "store_indexer"
)

// Where the mail lives (sidecar_mail_place.go) as the book shows it: the place, a line of copy, and the offers.
type sidecarMailBookPlace struct {
	Mode               string `json:"mode"`
	ReceiverId         *Id    `json:"receiver_id,omitempty"`
	ReceiverClientId   *Id    `json:"receiver_client_id,omitempty"`
	Receiver           string `json:"receiver,omitempty"`
	ReceiverOnline     bool   `json:"receiver_online"`
	OfflineSinceMillis int64  `json:"offline_since_millis,omitempty"`
	// paired: "Live from <receiver>", or "<receiver> is offline" while it is away; elsewhere: "Mail is on <receiver>",
	// or with none listed "Mail is on another of your devices, offline". A receiver whose name the core did not read
	// is "another of your devices", which the app replaces with the name it resolves by receiver_client_id; "" for
	// store and off.
	Copy string `json:"copy,omitempty"`
	// elsewhere's offers, in the order the screens show them; none otherwise.
	Offers []string `json:"offers,omitempty"`
}

// The book's place of place; offersStore: this device may make another one the network's storage.
func sidecarMailBookPlaceOf(place *SidecarMailPlace, offersStore bool) *sidecarMailBookPlace {
	bound := &sidecarMailBookPlace{
		Mode: place.Mode, ReceiverId: place.ReceiverId, ReceiverClientId: place.ReceiverClientId, Receiver: place.Receiver,
		ReceiverOnline: place.ReceiverOnline, OfflineSinceMillis: place.OfflineSinceMillis,
	}
	name := place.Receiver
	if name == "" {
		name = "another of your devices"
	}
	switch place.Mode {
	case SidecarMailPlacePaired:
		bound.Copy = "Live from " + name
		if !place.ReceiverOnline {
			bound.Copy = name + " is offline"
		}
	case SidecarMailPlaceElsewhere:
		bound.Copy = "Mail is on " + name
		if place.ReceiverId == nil {
			bound.Copy = "Mail is on another of your devices, offline"
		}
		bound.Offers = []string{sidecarMailBookOfferPair}
		if offersStore {
			bound.Offers = append(bound.Offers, sidecarMailBookOfferStoreIndexer)
		}
	}
	return bound
}

// The book's state (the file's comment): every part of it in JSON, and each part that could not be read named in
// unavailable.
type sidecarMailBookState struct {
	// Where the mail lives; nil on a backend that cannot tell, which predates remote mail.
	Place        *sidecarMailBookPlace     `json:"place,omitempty"`
	Coverage     string                    `json:"coverage"`
	CoverageCopy string                    `json:"coverage_copy,omitempty"`
	Addresses    []*sidecarMailBookAddress `json:"addresses"`
	// The network's admin@ inbox (sidecar_mail_admin.go); nil on a backend that cannot tell and in a network without mail.
	AdminInbox *sidecarMailBookAdminInbox `json:"admin_inbox,omitempty"`
	Groups     []*sidecarMailBookGroup    `json:"groups"`
	Categories []*sidecarMailBookCategory `json:"categories"`
	// The vault entries under no burner: an id's or a group's (R-MAIL-4).
	Entries     []*sidecarMailBookSite        `json:"entries"`
	People      []*sidecarMailBookPerson      `json:"people"`
	Unavailable []*sidecarMailBookUnavailable `json:"unavailable,omitempty"`
}

// One admin, id or agent address.
type sidecarMailBookAddress struct {
	Address string `json:"address"`
	// admin, id or agent.
	Kind string `json:"kind"`
	// A receiver takes its mail: its creator's grant stands.
	Known bool `json:"known"`
	// It delivers to this device's member's mailbox, or it is a Team's admin@, which this device reads: it is one of the
	// person's inboxes.
	Mine bool `json:"mine"`
	*sidecar.MailInboxPreference
}

// One group.
type sidecarMailBookGroup struct {
	Address   string `json:"address"`
	LocalPart string `json:"local_part"`
	RepoId    *Id    `json:"repo_id,omitempty"`
	Known     bool   `json:"known"`
	// This device may add and remove its members and delete it.
	Manages bool                     `json:"manages"`
	Members []*sidecarMailBookMember `json:"members"`
	*sidecar.MailInboxPreference
}

// One member of a group, with the addresses the network's people list gives it.
type sidecarMailBookMember struct {
	MemberId  *Id      `json:"member_id"`
	Me        bool     `json:"me,omitempty"`
	Addresses []string `json:"addresses"`
}

// One category: one of this member's burners, with the vault entries under its label, or a rotated category's chain
// of burners under its current label.
type sidecarMailBookCategory struct {
	Label string `json:"label"`
	// <label>.<net>.<root>, where the network's zone is known.
	Domain string `json:"domain,omitempty"`
	// Its sites' entries' addresses, each <name>@<label>.<net>.<root>, an earlier label's included.
	Addresses     []string               `json:"addresses"`
	State         string                 `json:"state"`
	Replying      bool                   `json:"replying,omitempty"`
	CreatedMillis int64                  `json:"created_millis,omitempty"`
	Sites         []*sidecarMailBookSite `json:"sites"`
	// <name>@<label>.<net>.<root>, where the core keeps the name and the zone is known (§15.9's Rotation).
	CurrentAddress string `json:"current_address,omitempty"`
	// Each address the category has had, oldest first, the current one last (B6, B13, B14).
	AddressHistory []*sidecarMailBookCategoryAddress `json:"address_history"`
	// every label of the chain, for the sites' and the inbox's joins
	labels []string
}

// One address a category has had (AN-10).
type sidecarMailBookCategoryAddress struct {
	// <name>@<label>.<net>.<root>, where the name and the zone are known.
	Address string `json:"address,omitempty"`
	Label   string `json:"label"`
	Current bool   `json:"current"`
	// live, paused or burned.
	State string `json:"state"`
	// When it was rotated, and when it stops receiving and burns, ms since the epoch; neither for the current one.
	RotatedMillis int64 `json:"rotated_millis,omitempty"`
	EndsAtMs      int64 `json:"ends_at_ms,omitempty"`
}

// One vault entry without its secrets: which of a password, notes and a TOTP it holds, never their values.
type sidecarMailBookSite struct {
	EntryId       *Id      `json:"entry_id,omitempty"`
	Address       string   `json:"address,omitempty"`
	Title         string   `json:"title,omitempty"`
	Username      string   `json:"username,omitempty"`
	Urls          []string `json:"urls"`
	HasPassword   bool     `json:"has_password"`
	HasNotes      bool     `json:"has_notes"`
	HasTotp       bool     `json:"has_totp"`
	HasPasskey    bool     `json:"has_passkey"`
	CreatedMillis int64    `json:"created_millis,omitempty"`
	UpdatedMillis int64    `json:"updated_millis,omitempty"`
	State         string   `json:"state"`
}

// One of the network's people.
type sidecarMailBookPerson struct {
	MemberId *Id `json:"member_id"`
	// owner, admin, network_admin, it_admin, billing_admin, auditor or member.
	Role      string   `json:"role"`
	Me        bool     `json:"me,omitempty"`
	Addresses []string `json:"addresses"`
}

// A part of the state that could not be read.
type sidecarMailBookUnavailable struct {
	// coverage, addresses, admin_inbox, groups, categories, vault or people.
	Part    string `json:"part"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	// what Code and Message were made of, which is in no JSON
	err error
}

// One vault entry for Entry and PutEntry, with its password and notes where the app holds the vault itself. ur daemon
// says only that it has them (sidecar_mail_secret.go).
type sidecarMailBookEntry struct {
	EntryId       *Id      `json:"entry_id,omitempty"`
	Address       string   `json:"address,omitempty"`
	Title         string   `json:"title,omitempty"`
	Username      string   `json:"username,omitempty"`
	Password      string   `json:"password,omitempty"`
	Urls          []string `json:"urls"`
	Notes         string   `json:"notes,omitempty"`
	HasPassword   bool     `json:"has_password"`
	HasNotes      bool     `json:"has_notes"`
	HasTotp       bool     `json:"has_totp"`
	CreatedMillis int64    `json:"created_millis,omitempty"`
	UpdatedMillis int64    `json:"updated_millis,omitempty"`
	State         string   `json:"state"`
	// The site's passkey's public parts; none where the entry holds none.
	Passkey *sidecarMailBookEntryPasskey `json:"passkey,omitempty"`
}

// An entry's passkey without its private key, which stays in the core: the credential id and user handle in
// base64url without padding.
type sidecarMailBookEntryPasskey struct {
	CredentialId  string `json:"credential_id"`
	RpId          string `json:"rp_id"`
	UserHandle    string `json:"user_handle"`
	UserName      string `json:"user_name,omitempty"`
	CreatedMillis int64  `json:"created_millis,omitempty"`
}

// What an action answers (the file's comment); each action fills the fields it names.
type sidecarMailBookAnswer struct {
	Ok      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	// The approval an outward action waits on.
	ApprovalId *Id `json:"approval_id,omitempty"`
	// CheckAddress's, CreateAddress's and CreateCategory's address; CheckAddress's verdict.
	Address   string `json:"address,omitempty"`
	Available *bool  `json:"available,omitempty"`
	// The mailbox repo returned by CreateGroup.
	RepoId *Id `json:"repo_id,omitempty"`
	// taken, reserved or invalid, for an address that is not available.
	Reason string `json:"reason,omitempty"`
	// CreateCategory's burner, and RotateAddress's new label.
	Label string `json:"label,omitempty"`
	// RotateAddress's: the address replaced, and when it stops receiving and burns, ms since the epoch.
	PreviousAddress string `json:"previous_address,omitempty"`
	EndsAtMs        int64  `json:"ends_at_ms,omitempty"`
	EntryId         *Id    `json:"entry_id,omitempty"`
	CoverageCopy    string `json:"coverage_copy,omitempty"`
	NoVaultEntry    bool   `json:"no_vault_entry,omitempty"`
	// Entry's and PutEntry's entry.
	Entry *sidecarMailBookEntry `json:"entry,omitempty"`
	// CreateGroup's and AddGroupMembers' members, each added or refused.
	Added  []*Id                        `json:"added,omitempty"`
	Failed []*sidecarMailBookMemberFail `json:"failed,omitempty"`
	// Codes' and UsedAt's lists.
	Codes  []*SidecarOneTimeCode `json:"codes,omitempty"`
	UsedAt []*SidecarUsedAt      `json:"used_at,omitempty"`
}

// A member a group action could not add, and why.
type sidecarMailBookMemberFail struct {
	MemberId   *Id    `json:"member_id"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	ApprovalId *Id    `json:"approval_id,omitempty"`
}

// The answer to an action that ended in err: done, the approval it waits on, or its refusal.
func sidecarMailBookAnswerOf(err error) *sidecarMailBookAnswer {
	if err == nil {
		return &sidecarMailBookAnswer{Ok: true}
	}
	var pending *sidecar.ApprovalPendingError
	if errors.As(err, &pending) {
		return &sidecarMailBookAnswer{ApprovalId: newId([16]byte(pending.ApprovalId))}
	}
	return &sidecarMailBookAnswer{Code: sidecarMailCodeOf(err), Message: err.Error()}
}

// value as JSON text.
func sidecarMailBookJson(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// requestJson into request, strictly: a field it does not name refuses.
func sidecarMailBookDecode(requestJson string, request any) error {
	decoder := json.NewDecoder(strings.NewReader(requestJson))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil {
		return fmt.Errorf("%w: %w", errSidecarMailBookRequest, err)
	}
	return nil
}

// A call's context within CallTimeout of the call's own work (sidecar_config_save.go), or the mail's own error once it is
// closed.
func (self *SidecarMailBook) callCtx() (context.Context, context.CancelFunc, error) {
	return self.callCtxWithin(self.mail.settings.CallTimeout)
}

func (self *SidecarMailBook) callCtxWithin(timeout time.Duration) (context.Context, context.CancelFunc, error) {
	if err := self.mail.callErr(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := sidecar.WithRequestTimeout(self.mail.ctx, nil, timeout)
	return ctx, cancel, nil
}

// Runs an action and answers it as JSON, telling the listeners once it changed something.
func (self *SidecarMailBook) act(action func(ctx context.Context) *sidecarMailBookAnswer) (string, error) {
	return self.actWithin(self.mail.settings.CallTimeout, action)
}

// act for one that signs signatures statements, each of which may stop for the person's presence check: a group's many
// members each keep their own time.
func (self *SidecarMailBook) actSigned(signatures int, action func(ctx context.Context) *sidecarMailBookAnswer) (string, error) {
	return self.actWithin(self.mail.signTimeout(signatures), action)
}

func (self *SidecarMailBook) actWithin(timeout time.Duration, action func(ctx context.Context) *sidecarMailBookAnswer) (string, error) {
	ctx, cancel, err := self.callCtxWithin(timeout)
	if err != nil {
		return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
	}
	defer cancel()
	answer := action(ctx)
	if answer.Ok || 0 < len(answer.Added) {
		self.change()
	}
	return sidecarMailBookJson(answer)
}

// Tells the refresh an action changed the book, dropping the word if one is waiting already.
func (self *SidecarMailBook) change() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// The book now (the file's comment), as JSON.
func (self *SidecarMailBook) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, cancel, err := self.callCtx()
		if err != nil {
			return "", err
		}
		defer cancel()
		_, encoded, err := self.answered(ctx)
		return string(encoded), err
	})
}

// The book now, and as JSON. It is the last one answered, so the refresh tells what changes from it.
func (self *SidecarMailBook) answered(ctx context.Context) (*sidecarMailBookState, []byte, error) {
	state := self.read(ctx)
	encoded, err := json.Marshal(state)
	if err != nil {
		return nil, nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stateSha256 = sha256.Sum256(encoded)
	return state, encoded, nil
}

// Reads every part of the state, each part the backend refuses named in Unavailable rather than failing the rest.
func (self *SidecarMailBook) read(ctx context.Context) *sidecarMailBookState {
	backend := self.mail.backend
	var pinned *sidecarMailRemoteBackend
	var selectionErr error
	if remote, ok := backend.(*sidecarMailRemoteBackend); ok {
		selection, err := remote.inboxSettingsSelection(ctx)
		selectionErr = err
		if err == nil {
			pinned = &sidecarMailRemoteBackend{remote: remote.remote, bookSelection: &selection}
			backend = pinned
		}
	}
	emptyState := func() *sidecarMailBookState {
		return &sidecarMailBookState{
			Coverage:     SidecarReceiverCoverageForegroundOnly,
			CoverageCopy: sidecar.MailCoverageCopy(sidecar.MailCoverageForegroundOnly),
			Addresses:    []*sidecarMailBookAddress{},
			Groups:       []*sidecarMailBookGroup{},
			Categories:   []*sidecarMailBookCategory{},
			Entries:      []*sidecarMailBookSite{},
			People:       []*sidecarMailBookPerson{},
		}
	}
	state := emptyState()
	unavailable := func(part string, err error) {
		err = sidecarMailPartError(ctx, err)
		state.Unavailable = append(state.Unavailable, &sidecarMailBookUnavailable{Part: part, Code: sidecarMailCodeOf(err), Message: err.Error(), err: err})
	}

	place, err := sidecarMailPlaceOf(ctx, backend)
	var notLanded *sidecarMailNotLandedError
	switch {
	case err == nil:
		offer, ok := backend.(sidecarMailStoreOffer)
		state.Place = sidecarMailBookPlaceOf(place, ok && place.Mode == SidecarMailPlaceElsewhere && offer.offersStore(ctx))
	case errors.As(err, &notLanded):
		// a backend that predates remote mail: its mail is where it always was
	default:
		unavailable("place", err)
	}
	if state.Place != nil && state.Place.Mode == SidecarMailPlaceElsewhere {
		// the receiver's mail is not this device's to read: the place, its copy and its offers stand in for every list
		if pinned != nil && pinned.networkSelection() != *pinned.bookSelection {
			state = emptyState()
			unavailable("book", errSidecarMailUnavailable)
		}
		return state
	}

	coverage, err := backend.receiverCoverage(ctx)
	switch {
	case err != nil:
		unavailable("coverage", err)
		coverage = SidecarReceiverCoverageForegroundOnly
	case coverage != SidecarReceiverCoverageIndexer && coverage != SidecarReceiverCoverageNone:
		// a value this sdk does not know claims no indexer
		coverage = SidecarReceiverCoverageForegroundOnly
	}
	state.Coverage = coverage
	state.CoverageCopy = sidecar.MailCoverageCopy(sidecar.MailCoverage(coverage))

	people, err := backend.people(ctx)
	if err != nil {
		unavailable("people", err)
	}
	mine := map[string]bool{}
	addressesByMember := map[[16]byte][]string{}
	for _, person := range people {
		state.People = append(state.People, &sidecarMailBookPerson{
			MemberId: person.memberId, Role: person.role, Me: person.me, Addresses: append([]string{}, person.addresses...),
		})
		addressesByMember[person.memberId.id] = person.addresses
		if person.me {
			for _, address := range person.addresses {
				mine[address] = true
			}
		}
	}

	aliases, err := backend.aliases(ctx)
	if err != nil {
		unavailable("addresses", err)
	}
	zone := sidecarMailBookZoneOf(aliases)
	for _, alias := range aliases {
		switch alias.Kind {
		case "admin", "id", "agent":
		default:
			continue
		}
		state.Addresses = append(state.Addresses, &sidecarMailBookAddress{Address: alias.Address, Kind: alias.Kind, Known: alias.Known, Mine: mine[alias.Address]})
	}
	if err == nil {
		if err := readSidecarMailBookAdminInbox(ctx, backend, state); err != nil {
			unavailable("admin_inbox", err)
		}
	}

	groups, err := backend.groups(ctx)
	if err != nil {
		unavailable("groups", err)
	}
	for _, group := range groups {
		bound := &sidecarMailBookGroup{
			Address: group.address, LocalPart: group.localPart, RepoId: group.repoId, Known: group.known, Manages: group.manages,
			Members: []*sidecarMailBookMember{},
		}
		for _, memberId := range group.memberIds {
			member := &sidecarMailBookMember{MemberId: memberId, Addresses: append([]string{}, addressesByMember[memberId.id]...)}
			for _, person := range people {
				if person.memberId.id == memberId.id {
					member.Me = person.me
				}
			}
			bound.Members = append(bound.Members, member)
		}
		state.Groups = append(state.Groups, bound)
	}

	burners, err := backend.burners(ctx)
	if err != nil {
		unavailable("categories", err)
	}
	state.Categories = sidecarMailBookCategoriesOf(burners, zone)

	entries, err := backend.vaultEntries(ctx)
	if err != nil {
		unavailable("vault", err)
	}
	for _, entry := range entries {
		site := sidecarMailBookSiteOf(entry)
		category := sidecarMailBookCategoryOf(state.Categories, entry.Address, zone)
		if category == nil {
			state.Entries = append(state.Entries, site)
			continue
		}
		category.Sites = append(category.Sites, site)
		if entry.Address != "" && !slices.Contains(category.Addresses, entry.Address) {
			category.Addresses = append(category.Addresses, entry.Address)
		}
	}
	if settings, ok := backend.(sidecarMailInboxSettingsBackend); ok {
		var preferences map[string]*sidecar.MailInboxPreference
		if selectionErr == nil {
			preferences, selectionErr = settings.inboxSettings(ctx)
		}
		if selectionErr != nil {
			unavailable("inbox_settings", selectionErr)
		} else {
			defaults := &sidecar.MailInboxPreference{InAllInboxes: true, Notify: true}
			forAddress := func(address string) *sidecar.MailInboxPreference {
				if preference := preferences[strings.ToLower(address)]; preference != nil {
					return preference
				}
				return defaults
			}
			for _, address := range state.Addresses {
				address.MailInboxPreference = forAddress(address.Address)
			}
			for _, group := range state.Groups {
				group.MailInboxPreference = forAddress(group.Address)
			}
		}
	}
	if pinned != nil && pinned.networkSelection() != *pinned.bookSelection {
		state = emptyState()
		unavailable("book", errSidecarMailUnavailable)
	}
	return state
}

// The network's zone, <net>.<root>, as its own addresses spell it: the shortest domain among its admin, id, agent and
// group addresses, since a Team scope's sit a label deeper (§15.8's Scoped row) and a bounce address's under b.; ""
// with none.
func sidecarMailBookZoneOf(aliases []*SidecarAlias) string {
	zone := ""
	for _, alias := range aliases {
		switch alias.Kind {
		case "admin", "id", "agent", "group":
		default:
			continue
		}
		if _, domain, ok := strings.Cut(strings.ToLower(alias.Address), "@"); ok && domain != "" && (zone == "" || len(domain) < len(zone)) {
			zone = domain
		}
	}
	return zone
}

// The category whose burner's domain address is under, nil for none: <name>@<label>.<zone>, or, where the zone is
// not known or names no burner's domain, any domain whose first label is a burner's, since a burner's label is its
// own (§15.9: never reissued, and no DNS owner or client name takes the word-number form).
func sidecarMailBookCategoryOf(categories []*sidecarMailBookCategory, address string, zone string) *sidecarMailBookCategory {
	_, domain, ok := strings.Cut(strings.ToLower(address), "@")
	if !ok {
		return nil
	}
	labelsOf := func(category *sidecarMailBookCategory) []string {
		if len(category.labels) == 0 {
			return []string{category.Label}
		}
		return category.labels
	}
	if zone != "" {
		for _, category := range categories {
			for _, label := range labelsOf(category) {
				if domain == label+"."+zone {
					return category
				}
			}
		}
	}
	for _, category := range categories {
		for _, label := range labelsOf(category) {
			if strings.HasPrefix(domain, label+".") {
				return category
			}
		}
	}
	return nil
}

// The categories of burners (§15.9's Rotation, AN-10): one per chain of labels, under the label with no successor its
// chain reaches, its address history oldest first. A label whose chain leaves burners or loops stands alone.
func sidecarMailBookCategoriesOf(burners []*sidecarMailBurnerInfo, zone string) []*sidecarMailBookCategory {
	byLabel := map[string]*sidecarMailBurnerInfo{}
	for _, burner := range burners {
		byLabel[burner.label] = burner
	}
	// the chain a current label heads, walked back through each predecessor that names it as its successor
	chainOf := func(current *sidecarMailBurnerInfo) []*sidecarMailBurnerInfo {
		chain := []*sidecarMailBurnerInfo{current}
		for step := 0; step < len(burners); step += 1 {
			previous := byLabel[chain[0].predecessor]
			if previous == nil || previous.successor != chain[0].label || slices.Contains(chain, previous) {
				break
			}
			chain = append([]*sidecarMailBurnerInfo{previous}, chain...)
		}
		return chain
	}
	addressOf := func(name string, label string) string {
		if name == "" || zone == "" {
			return ""
		}
		return name + "@" + label + "." + zone
	}
	categories := []*sidecarMailBookCategory{}
	inChain := map[string]bool{}
	for _, burner := range burners {
		if next := byLabel[burner.successor]; next != nil && next.predecessor == burner.label {
			// an earlier address of a category, shown under its current label
			continue
		}
		chain := chainOf(burner)
		category := &sidecarMailBookCategory{
			Label: burner.label, Addresses: []string{}, State: burner.state, Replying: burner.replying, CreatedMillis: burner.createdMillis,
			Sites: []*sidecarMailBookSite{}, AddressHistory: []*sidecarMailBookCategoryAddress{},
		}
		if zone != "" {
			category.Domain = burner.label + "." + zone
		}
		name := ""
		for index := len(chain) - 1; 0 <= index && name == ""; index -= 1 {
			name = chain[index].name
		}
		category.CurrentAddress = addressOf(name, burner.label)
		for _, link := range chain {
			inChain[link.label] = true
			category.labels = append(category.labels, link.label)
			linkName := link.name
			if linkName == "" {
				linkName = name
			}
			category.AddressHistory = append(category.AddressHistory, &sidecarMailBookCategoryAddress{
				Address: addressOf(linkName, link.label), Label: link.label, Current: link == burner, State: link.state,
				RotatedMillis: link.rotatedMillis, EndsAtMs: link.endsMillis,
			})
		}
		categories = append(categories, category)
	}
	for _, burner := range burners {
		if !inChain[burner.label] {
			// a predecessor whose successor's chain did not reach back to it: a category of its own
			categories = append(categories, &sidecarMailBookCategory{
				Label: burner.label, Addresses: []string{}, State: burner.state, Replying: burner.replying, CreatedMillis: burner.createdMillis,
				Sites: []*sidecarMailBookSite{}, AddressHistory: []*sidecarMailBookCategoryAddress{{
					Address: addressOf(burner.name, burner.label), Label: burner.label, Current: true, State: burner.state,
					RotatedMillis: burner.rotatedMillis, EndsAtMs: burner.endsMillis,
				}},
				labels: []string{burner.label},
			})
		}
	}
	return categories
}

// An entry without its secrets.
func sidecarMailBookSiteOf(entry *SidecarVaultEntry) *sidecarMailBookSite {
	site := &sidecarMailBookSite{
		EntryId: entry.EntryId, Address: entry.Address, Title: entry.Title, Username: entry.Username, Urls: []string{},
		HasPassword: entry.HasPassword, HasNotes: entry.HasNotes, HasTotp: entry.HasTotp, HasPasskey: entry.HasPasskey,
		CreatedMillis: entry.CreatedMillis, UpdatedMillis: entry.UpdatedMillis, State: entry.State,
	}
	if entry.Urls != nil {
		site.Urls = append(site.Urls, entry.Urls.getAll()...)
	}
	return site
}

// An entry with its password and notes where it holds them.
func sidecarMailBookEntryOf(entry *SidecarVaultEntry) *sidecarMailBookEntry {
	bound := &sidecarMailBookEntry{
		EntryId: entry.EntryId, Address: entry.Address, Title: entry.Title, Username: entry.Username, Password: entry.Password,
		Urls: []string{}, Notes: entry.Notes, HasPassword: entry.HasPassword, HasNotes: entry.HasNotes, HasTotp: entry.HasTotp,
		CreatedMillis: entry.CreatedMillis, UpdatedMillis: entry.UpdatedMillis, State: entry.State,
	}
	if entry.Urls != nil {
		bound.Urls = append(bound.Urls, entry.Urls.getAll()...)
	}
	if entry.HasPasskey {
		bound.Passkey = &sidecarMailBookEntryPasskey{
			CredentialId: entry.PasskeyCredentialId, RpId: entry.PasskeyRpId, UserHandle: entry.PasskeyUserHandle,
			UserName: entry.PasskeyUserName, CreatedMillis: entry.PasskeyCreatedMillis,
		}
	}
	return bound
}

// Adds listener (the file's comment); the Sub removes it. The first listener starts the refresh and the last one's
// removal ends it.
func (self *SidecarMailBook) AddListener(listener SidecarMailBookListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		if listener == nil || self.mail.callErr() != nil {
			return newSub(func() {})
		}
		listen := &sidecarMailBookListen{listener: listener}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.listeners[listen] = true
			if self.refreshCancel == nil {
				ctx, cancel := context.WithCancel(self.mail.ctx)
				self.refreshCancel = cancel
				go connect.HandleError(func() { self.refresh(ctx) })
			}
		}()
		var once sync.Once
		return newSub(func() {
			once.Do(func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				delete(self.listeners, listen)
				if len(self.listeners) == 0 && self.refreshCancel != nil {
					self.refreshCancel()
					self.refreshCancel = nil
				}
			})
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Tells the listeners of each change until ctx ends: one an action made at once, and every BookRefreshInterval a State
// read that differs from the last one answered. A non-positive interval refreshes only after actions.
func (self *SidecarMailBook) refresh(ctx context.Context) {
	for {
		var wait <-chan time.Time
		if interval := self.mail.settings.BookRefreshInterval; 0 < interval {
			wait = self.after(interval)
		}
		select {
		case <-ctx.Done():
			return
		case <-self.changed:
			self.tell(ctx)
		case <-wait:
			readCtx, cancel := context.WithTimeout(ctx, self.mail.settings.CallTimeout)
			encoded, err := json.Marshal(self.read(readCtx))
			cancel()
			if err != nil || ctx.Err() != nil {
				continue
			}
			stateSha256 := sha256.Sum256(encoded)
			moved := func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if self.stateSha256 == stateSha256 {
					return false
				}
				self.stateSha256 = stateSha256
				return true
			}()
			if moved {
				self.tell(ctx)
			}
		}
	}
}

// Calls each listener's OnBookChanged, no lock held, unless ctx ended.
func (self *SidecarMailBook) tell(ctx context.Context) {
	listeners := func() []SidecarMailBookListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		listeners := []SidecarMailBookListener{}
		for listen := range self.listeners {
			listeners = append(listeners, listen.listener)
		}
		return listeners
	}()
	for _, listener := range listeners {
		if ctx.Err() != nil {
			return
		}
		connect.HandleError(listener.OnBookChanged)
	}
}

// Whether <localPart>@<net>.<root> may be made (the file's comment), answered with the address it would be.
// A check changes nothing, so it tells no listener.
func (self *SidecarMailBook) CheckAddress(localPart string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, cancel, err := self.callCtx()
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		defer cancel()
		address, available, reason, err := self.checkAddress(ctx, localPart)
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		return sidecarMailBookJson(&sidecarMailBookAnswer{Ok: true, Address: address, Available: &available, Reason: reason})
	})
}

// Whether an id may be made of localPart: its whole address, "" where the network has none to spell it under, and
// taken, reserved or invalid where it may not.
func (self *SidecarMailBook) checkAddress(ctx context.Context, localPart string) (address string, available bool, reason string, err error) {
	aliases, err := self.mail.backend.aliases(ctx)
	if err != nil {
		return "", false, "", err
	}
	if zone := sidecarMailBookZoneOf(aliases); zone != "" {
		address = localPart + "@" + zone
	}
	switch err := sidecar.ValidateNewMailLocalPart(localPart); {
	case errors.Is(err, sidecar.ErrMailLocalPartReserved):
		return address, false, "reserved", nil
	case err != nil:
		return address, false, "invalid", nil
	case address == "":
		// no address of the network to spell it under: mail is not on, which the creation itself answers
	case slices.ContainsFunc(aliases, func(alias *SidecarAlias) bool { return strings.EqualFold(alias.Address, address) }):
		return address, false, "taken", nil
	}
	return address, true, "", nil
}

// CreateAddress's request.
type sidecarMailBookAddressRequest struct {
	LocalPart string `json:"local_part"`
}

// An id into this member's mailbox (the file's comment).
func (self *SidecarMailBook) CreateAddress(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookAddressRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil || request.LocalPart == "" {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			alias, err := self.mail.backend.createAlias(ctx, request.LocalPart)
			if err != nil {
				return sidecarMailBookAnswerOf(err)
			}
			return &sidecarMailBookAnswer{Ok: true, Address: alias.Address}
		})
	})
}

// Changes one inbox's personal preferences (B9), answering {"ok":true} or the usual mail refusal.
func (self *SidecarMailBook) SetInboxSettings(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecar.MailInboxPreferenceUpdate{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, request) != nil || request.Address == "" {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			backend, ok := self.mail.backend.(sidecarMailInboxSettingsBackend)
			if !ok {
				return sidecarMailBookAnswerOf(errSidecarMailNotLanded("change inbox settings"))
			}
			err := backend.setInboxSettings(ctx, request)
			if err == nil && request.InAllInboxes != nil {
				self.mail.Inbox().change()
			}
			return sidecarMailBookAnswerOf(err)
		})
	})
}

// DeleteAddress's request. Omission of ExpectedRepoId also serves ordinary aliases.
type sidecarMailBookDeleteAddressRequest struct {
	LocalPart      string                 `json:"local_part"`
	ExpectedRepoId sidecarMailGroupRepoId `json:"expected_repo_id"`
}

// An id's or a group's address removed (the file's comment).
func (self *SidecarMailBook) DeleteAddress(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookDeleteAddressRequest{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, request) != nil || request.LocalPart == "" {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			return sidecarMailBookAnswerOf(self.mail.backend.deleteAddress(ctx, request.LocalPart, sidecar.Id(request.ExpectedRepoId)))
		})
	})
}

// CreateGroup's request.
type sidecarMailBookGroupRequest struct {
	LocalPart   string `json:"local_part"`
	DisplayName string `json:"display_name,omitempty"`
	Private     bool   `json:"private,omitempty"`
	MemberIds   []*Id  `json:"member_ids,omitempty"`
}

// The group's address and repo, then each member's way in (the file's comment): a member the core refuses is named in
// failed, and the group stands all the same.
func (self *SidecarMailBook) CreateGroup(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookGroupRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil || request.LocalPart == "" || slices.Contains(request.MemberIds, nil) {
			return "", errSidecarMailBookRequest
		}
		return self.actSigned(1+len(request.MemberIds), func(ctx context.Context) *sidecarMailBookAnswer {
			repoId, err := self.mail.backend.createGroup(ctx, request.LocalPart, request.DisplayName, request.Private)
			if err != nil {
				return sidecarMailBookAnswerOf(err)
			}
			answer := sidecarMailBookAddMembers(request.MemberIds, func(memberId sidecar.Id) error {
				if repoId == (sidecar.Id{}) {
					return errSidecarMailNotLanded("add initial group members (creation answered no group repo)")
				}
				return self.mail.backend.addGroupMember(ctx, request.LocalPart, repoId, memberId)
			})
			if repoId != (sidecar.Id{}) {
				answer.RepoId = newId([16]byte(repoId))
			}
			answer.Ok = true
			return answer
		})
	})
}

// AddGroupMembers' request.
type sidecarMailBookMembersRequest struct {
	Group          string                 `json:"group"`
	ExpectedRepoId sidecarMailGroupRepoId `json:"expected_repo_id"`
	MemberIds      []*Id                  `json:"member_ids"`
}

// Each member's record and reader grant (the file's comment): ok once every one is in.
func (self *SidecarMailBook) AddGroupMembers(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookMembersRequest{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, request) != nil || request.Group == "" || len(request.MemberIds) == 0 ||
			slices.Contains(request.MemberIds, nil) {
			return "", errSidecarMailBookRequest
		}
		return self.actSigned(len(request.MemberIds), func(ctx context.Context) *sidecarMailBookAnswer {
			answer := sidecarMailBookAddMembers(request.MemberIds, func(memberId sidecar.Id) error {
				return self.mail.backend.addGroupMember(ctx, request.Group, sidecar.Id(request.ExpectedRepoId), memberId)
			})
			answer.Ok = len(answer.Failed) == 0
			return answer
		})
	})
}

// Adds members in order, naming each added and each refused.
func sidecarMailBookAddMembers(memberIds []*Id, add func(memberId sidecar.Id) error) *sidecarMailBookAnswer {
	answer := &sidecarMailBookAnswer{}
	for _, memberId := range memberIds {
		err := add(sidecar.Id(memberId.id))
		if err == nil {
			answer.Added = append(answer.Added, memberId)
			continue
		}
		refused := sidecarMailBookAnswerOf(err)
		answer.Failed = append(answer.Failed, &sidecarMailBookMemberFail{MemberId: memberId, Code: refused.Code, Message: refused.Message, ApprovalId: refused.ApprovalId})
	}
	return answer
}

// RemoveGroupMember's request.
type sidecarMailBookMemberRequest struct {
	Group          string                 `json:"group"`
	ExpectedRepoId sidecarMailGroupRepoId `json:"expected_repo_id"`
	MemberId       *Id                    `json:"member_id"`
}

// The member out of the group's record, then its reader grant revoked (the file's comment).
func (self *SidecarMailBook) RemoveGroupMember(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookMemberRequest{}
		if !json.Valid([]byte(requestJson)) || sidecarMailBookDecode(requestJson, request) != nil || request.Group == "" || request.MemberId == nil {
			return "", errSidecarMailBookRequest
		}
		return self.actSigned(1, func(ctx context.Context) *sidecarMailBookAnswer {
			err := self.mail.backend.removeGroupMember(ctx, request.Group, sidecar.Id(request.ExpectedRepoId), sidecar.Id(request.MemberId.id))
			return sidecarMailBookAnswerOf(err)
		})
	})
}

// CreateCategory's request.
type sidecarMailBookCategoryRequest struct {
	Site string `json:"site"`
}

// A burner and its site's vault entry (the file's comment): CreateBurner's answer as the book's.
func (self *SidecarMailBook) CreateCategory(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookCategoryRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil || request.Site == "" {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			burner := self.mail.createBurner(ctx, request.Site)
			answer := &sidecarMailBookAnswer{
				Ok: burner.Ok, Code: burner.Code, Message: burner.Message, Address: burner.Address, Label: burner.Label,
				EntryId: burner.EntryId, CoverageCopy: burner.CoverageCopy, NoVaultEntry: burner.NoVaultEntry,
			}
			if approvalId, ok := strings.CutPrefix(burner.Value, sidecarApprovalPendingPrefix); ok {
				if parsed, err := sidecar.ParseId(approvalId); err == nil {
					answer.ApprovalId = newId([16]byte(parsed))
				}
			}
			return answer
		})
	})
}

// RotateAddress's request.
type sidecarMailBookRotateRequest struct {
	// The category's current address, or its label.
	Address string `json:"address"`
	StopNow bool   `json:"stop_now,omitempty"`
}

// A category's address rotated (the file's comment): an outward action, which may answer approval_id.
func (self *SidecarMailBook) RotateAddress(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookRotateRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil || request.Address == "" {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			backend, ok := self.mail.backend.(sidecarMailRotateBackend)
			if !ok {
				return sidecarMailBookAnswerOf(errSidecarMailNotLanded("rotate a category's address"))
			}
			rotated, err := backend.rotateBurner(ctx, request.Address, request.StopNow)
			if err != nil {
				return sidecarMailBookAnswerOf(err)
			}
			return &sidecarMailBookAnswer{
				Ok: true, Address: rotated.address, Label: rotated.label, PreviousAddress: rotated.previousAddress, EndsAtMs: rotated.endsMillis,
			}
		})
	})
}

// PauseCategory's and BurnCategory's request.
type sidecarMailBookBurnerRequest struct {
	// The burner's address, or its label.
	Address string `json:"address"`
	Paused  bool   `json:"paused,omitempty"`
}

// A burner paused or resumed (the file's comment).
func (self *SidecarMailBook) PauseCategory(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookBurnerRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil || request.Address == "" {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			return sidecarMailBookAnswerOf(self.mail.backend.pauseBurner(ctx, request.Address, request.Paused))
		})
	})
}

// A burner burned for good (the file's comment).
func (self *SidecarMailBook) BurnCategory(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookBurnerRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil || request.Address == "" || request.Paused {
			return "", errSidecarMailBookRequest
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			return sidecarMailBookAnswerOf(self.mail.backend.burn(ctx, request.Address))
		})
	})
}

// The entry id entryId spells, or the request's refusal.
func sidecarMailBookEntryIdOf(entryId string) (sidecar.Id, error) {
	parsed, err := sidecar.ParseId(entryId)
	if err != nil || parsed == (sidecar.Id{}) {
		return sidecar.Id{}, errSidecarMailBookRequest
	}
	return parsed, nil
}

// One vault entry with its password and notes (the file's comment).
func (self *SidecarMailBook) Entry(entryId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		parsed, err := sidecarMailBookEntryIdOf(entryId)
		if err != nil {
			return "", err
		}
		ctx, cancel, err := self.callCtx()
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		defer cancel()
		entry, err := self.mail.backend.vaultEntry(ctx, parsed)
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		return sidecarMailBookJson(&sidecarMailBookAnswer{Ok: true, Entry: sidecarMailBookEntryOf(entry)})
	})
}

// PutEntry's request: each field left out keeps what the entry holds (the file's comment).
type sidecarMailBookPutRequest struct {
	EntryId   *Id                         `json:"entry_id,omitempty"`
	Address   *string                     `json:"address,omitempty"`
	Title     *string                     `json:"title,omitempty"`
	Username  *string                     `json:"username,omitempty"`
	Password  *string                     `json:"password,omitempty"`
	Rotate    bool                        `json:"rotate,omitempty"`
	Urls      *[]string                   `json:"urls,omitempty"`
	Notes     *string                     `json:"notes,omitempty"`
	Totp      *sidecarMailBookTotpRequest `json:"totp,omitempty"`
	ClearTotp bool                        `json:"clear_totp,omitempty"`
}

// A new one-time auth: the secret as an authenticator app's key shows it, base32 without padding or spaces, and every
// other field given.
type sidecarMailBookTotpRequest struct {
	SecretBase32 string `json:"secret_base32"`
	// sha1, sha256 or sha512.
	Algorithm string `json:"algorithm"`
	Digits    uint32 `json:"digits"`
	// Seconds.
	Period uint32 `json:"period"`
}

// The update the request names, or the request's refusal: a one-time auth both set and cleared, one with a secret
// that does not decode or an algorithm no word names.
func (self *sidecarMailBookPutRequest) update() (*sidecar.MailVaultEntryUpdate, error) {
	update := &sidecar.MailVaultEntryUpdate{
		Address: self.Address, Title: self.Title, Username: self.Username, Password: self.Password, Rotate: self.Rotate, Notes: self.Notes,
		Urls: self.Urls, ClearTotp: self.ClearTotp,
	}
	if self.EntryId != nil {
		update.EntryId = sidecar.Id(self.EntryId.id)
	}
	if self.Totp == nil {
		return update, nil
	}
	if self.ClearTotp {
		return nil, errSidecarMailBookRequest
	}
	secretText := strings.ToUpper(strings.ReplaceAll(self.Totp.SecretBase32, " ", ""))
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(secretText, "="))
	if err != nil || len(secret) == 0 {
		return nil, errSidecarMailBookRequest
	}
	algorithm := protocol.VaultTotpAlgorithm_VAULT_TOTP_ALGORITHM_UNSPECIFIED
	switch self.Totp.Algorithm {
	case "sha1":
		algorithm = protocol.VaultTotpAlgorithm_VAULT_TOTP_SHA1
	case "sha256":
		algorithm = protocol.VaultTotpAlgorithm_VAULT_TOTP_SHA256
	case "sha512":
		algorithm = protocol.VaultTotpAlgorithm_VAULT_TOTP_SHA512
	default:
		return nil, errSidecarMailBookRequest
	}
	update.Totp = &protocol.VaultTotp{Secret: secret, Algorithm: algorithm, Digits: self.Totp.Digits, Period: self.Totp.Period}
	return update, nil
}

// Changes only the fields the request gives, or makes an entry (the file's comment).
func (self *SidecarMailBook) PutEntry(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarMailBookPutRequest{}
		if err := sidecarMailBookDecode(requestJson, request); err != nil {
			return "", err
		}
		update, err := request.update()
		if err != nil {
			return "", err
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			entry, err := self.mail.backend.updateVaultEntry(ctx, update)
			if err != nil {
				return sidecarMailBookAnswerOf(err)
			}
			return &sidecarMailBookAnswer{Ok: true, EntryId: entry.EntryId, Entry: sidecarMailBookEntryOf(entry)}
		})
	})
}

// Shreds the entry's every version (the file's comment).
func (self *SidecarMailBook) DeleteEntry(entryId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		parsed, err := sidecarMailBookEntryIdOf(entryId)
		if err != nil {
			return "", err
		}
		return self.act(func(ctx context.Context) *sidecarMailBookAnswer {
			return sidecarMailBookAnswerOf(self.mail.backend.deleteVaultEntry(ctx, parsed))
		})
	})
}

// The one-time codes since sinceMillis, 0 for all the core keeps, newest first (the file's comment).
func (self *SidecarMailBook) Codes(sinceMillis int64) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, cancel, err := self.callCtx()
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		defer cancel()
		codes, err := self.mail.backend.oneTimeCodes(ctx, sidecarMailSinceOf(sinceMillis))
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		return sidecarMailBookJson(&sidecarMailBookAnswer{Ok: true, Codes: append([]*SidecarOneTimeCode{}, codes...)})
	})
}

// The domains entryId's address got mail from (the file's comment).
func (self *SidecarMailBook) UsedAt(entryId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		parsed, err := sidecarMailBookEntryIdOf(entryId)
		if err != nil {
			return "", err
		}
		ctx, cancel, err := self.callCtx()
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		defer cancel()
		usedAt, err := self.mail.backend.usedAt(ctx, parsed)
		if err != nil {
			return sidecarMailBookJson(sidecarMailBookAnswerOf(err))
		}
		return sidecarMailBookJson(&sidecarMailBookAnswer{Ok: true, UsedAt: append([]*SidecarUsedAt{}, usedAt...)})
	})
}
