//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// sidecar_passkey_windows_desk.go -- Windows 11's own question for a passkey, which the
// Windows app answers from Burner's logins (sidecar DESIGN.md §15.8). The app is a COM
// server for it: it reads Windows' request with webauthn.dll, and everything else is here.
//
//	who asked    SidecarWindowsPasskeyVerified, before the app reads a field of the
//	             request: every program can call the app, and Windows signs what it asks
//	Create       a new passkey. It goes to the site's login of the same user name, where
//	             there is one without a passkey, else to a new login, which goes again
//	             where no passkey came of it
//	SignIn       an assertion by the passkey that Windows named or the site has. Where the
//	             person has more than one there, the app asks them which
//	the person   ur asks them to unlock this computer for each, with the site and the
//	             account in its prompt. That is the verification that the answer tells the
//	             site of. Where the vault isn't behind such a prompt nothing is answered
//	ur.io        an approval key proves that a person approved, apart from the computer
//	             that asked. A passkey of ur.io's in Burner would be in that computer's
//	             hands, so none is made or used here
//	Changes      what Windows has listed of the logins, for its own list of accounts, and
//	             what it should have. The app asks only while the person has Burner turned
//	             on in Windows' settings
//
// One question at a time, as Windows' own dialog has it. Nothing here is logged: not a
// site, an account or a credential.

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// What became of a question.
const (
	SidecarWindowsPasskeyDone = "done"
	// the person said no, or Windows took the question back
	SidecarWindowsPasskeyCancelled = "cancelled"
	// the site excludes a passkey that Burner has
	SidecarWindowsPasskeyHeld = "held"
	// Burner has none that fits
	SidecarWindowsPasskeyNone = "none"
	// a kind of key, or a site, that Burner has no passkeys for
	SidecarWindowsPasskeyUnsupported = "unsupported"
	// another question is open
	SidecarWindowsPasskeyBusy = "busy"
	// ErrorId says why
	SidecarWindowsPasskeyFailed = "failed"
)

const (
	// COSE's ES256, the one kind of key that the vault makes
	sidecarWindowsPasskeyEs256 = -7
	// what a request may name of each, as the vault's own bounds (MailPasskeySettings)
	sidecarWindowsPasskeyMaxCredentialCount = 1024
	sidecarWindowsPasskeyMaxAlgorithmCount  = 256
	// a login that was made for a passkey and isn't needed goes within this
	sidecarWindowsPasskeyDropTimeout = 30 * time.Second
)

// Whether Windows signed request for this app's plugin: publicKey is what webauthn.dll
// answers for it, and request the whole of what was signed.
func SidecarWindowsPasskeyVerified(publicKey []byte, request []byte, signature []byte) bool {
	return sidecar.VerifyWindowsPasskeyRequest(publicKey, request, signature) == nil
}

// What the plugin tells Windows of itself as it is added, in CTAP2's encoding and in hex.
func SidecarWindowsPasskeyInfo() string {
	return hex.EncodeToString(sidecar.WindowsPasskeyAuthenticatorInfo())
}

// What Windows asks, as the app read it from a request that is Windows' own. One
// goroutine fills it, before it is asked.
type SidecarWindowsPasskeyRequest struct {
	rpId           string
	clientDataHash []byte
	userHandle     []byte
	userName       string
	credentialIds  [][]byte
	algorithms     []int
	noPresence     bool
	window         int64
}

// A request of the relying party's id and the SHA-256 of the client data.
func NewSidecarWindowsPasskeyRequest(rpId string, clientDataHash []byte) *SidecarWindowsPasskeyRequest {
	return &SidecarWindowsPasskeyRequest{rpId: rpId, clientDataHash: slices.Clone(clientDataHash)}
}

// Whom a new passkey is for.
func (self *SidecarWindowsPasskeyRequest) SetUser(handle []byte, name string) {
	self.userHandle, self.userName = slices.Clone(handle), name
}

// A credential that the site excludes from a new passkey, or allows for a sign-in.
func (self *SidecarWindowsPasskeyRequest) AddCredential(id []byte) {
	if len(self.credentialIds) <= sidecarWindowsPasskeyMaxCredentialCount {
		self.credentialIds = append(self.credentialIds, slices.Clone(id))
	}
}

// A kind of key that the site takes, by its COSE number.
func (self *SidecarWindowsPasskeyRequest) AddAlgorithm(algorithm int) {
	if len(self.algorithms) <= sidecarWindowsPasskeyMaxAlgorithmCount {
		self.algorithms = append(self.algorithms, algorithm)
	}
}

// The request asks for an answer that no person gives, which Burner never gives.
func (self *SidecarWindowsPasskeyRequest) SetWithoutPerson() {
	self.noPresence = true
}

// The window that asks, Windows' HWND, which the person's prompt for this question opens over: 0, as without a call, for
// the app's own. The app sees to it that the window is there.
func (self *SidecarWindowsPasskeyRequest) SetWindow(handle int64) {
	self.window = handle
}

// "" for a request that can be asked, else what becomes of it.
func (self *SidecarWindowsPasskeyRequest) outcome() string {
	if self == nil || self.noPresence || sidecar.MailPasskeyApproves(self.rpId) {
		return SidecarWindowsPasskeyUnsupported
	}
	if len(self.clientDataHash) != 32 || sidecarWindowsPasskeyMaxCredentialCount < len(self.credentialIds) || sidecarWindowsPasskeyMaxAlgorithmCount < len(self.algorithms) {
		return SidecarWindowsPasskeyFailed
	}
	return ""
}

// Whether entry's passkey is of the request's site.
func (self *SidecarWindowsPasskeyRequest) isOf(entry *SidecarVaultEntry) bool {
	return sidecarWindowsPasskeyLive(entry) && entry.HasPasskey && entry.PasskeyRpId == self.rpId
}

func (self *SidecarWindowsPasskeyRequest) names(entry *SidecarVaultEntry) bool {
	id, err := sidecarMailPasskeyBytesOf(entry.PasskeyCredentialId)
	return err == nil && len(id) != 0 && slices.ContainsFunc(self.credentialIds, func(named []byte) bool { return slices.Equal(named, id) })
}

// The answer to a question. What the app hands to Windows is there with
// SidecarWindowsPasskeyDone alone, and in hex: the C interface returns no bytes.
type SidecarWindowsPasskeyReply struct {
	outcome           string
	errorId           string
	credentialId      []byte
	authenticatorData []byte
	signature         []byte
	userHandle        []byte
}

// A SidecarWindowsPasskey* value.
func (self *SidecarWindowsPasskeyReply) Outcome() string { return self.outcome }

// Why it failed, "" for no reason of its own.
func (self *SidecarWindowsPasskeyReply) ErrorId() string { return self.errorId }

func (self *SidecarWindowsPasskeyReply) CredentialId() string {
	return hex.EncodeToString(self.credentialId)
}

func (self *SidecarWindowsPasskeyReply) AuthenticatorData() string {
	return hex.EncodeToString(self.authenticatorData)
}

// Of a sign-in, in ASN.1.
func (self *SidecarWindowsPasskeyReply) Signature() string {
	return hex.EncodeToString(self.signature)
}

func (self *SidecarWindowsPasskeyReply) UserHandle() string {
	return hex.EncodeToString(self.userHandle)
}

// Asks the person which of their accounts at a site they sign in with.
type SidecarWindowsPasskeyChooser interface {
	// The place of the one they chose in accounts, or less than 0 for none. Never log
	// either.
	ChooseAccount(rpId string, accounts *StringList) int
}

// Called when Changes may answer something else. The call says nothing more, and comes on
// a Go thread.
type SidecarWindowsPasskeysListener interface {
	WindowsPasskeysChanged()
}

// A passkey as Windows lists it. The ids are in hex. Never logged.
type SidecarWindowsPasskeyCredential struct {
	CredentialId string `json:"credential_id"`
	RpId         string `json:"rp_id"`
	UserHandle   string `json:"user_handle"`
	UserName     string `json:"user_name"`
}

type SidecarWindowsPasskeyCredentialList struct {
	exportedList[*SidecarWindowsPasskeyCredential]
}

func NewSidecarWindowsPasskeyCredentialList() *SidecarWindowsPasskeyCredentialList {
	return &SidecarWindowsPasskeyCredentialList{exportedList: *newExportedList[*SidecarWindowsPasskeyCredential]()}
}

// What to take out of Windows' list, and then what to put into it.
type SidecarWindowsPasskeyChanges struct {
	Remove *SidecarWindowsPasskeyCredentialList `json:"remove"`
	Add    *SidecarWindowsPasskeyCredentialList `json:"add"`
}

// What answers Windows.
type sidecarWindowsPasskeySource interface {
	sidecarViewMember
	unlocksItself() bool
	listen(book func(), inbox func()) Sub
	readQuickLogins(ctx context.Context) ([]*SidecarVaultEntry, error)
	makePasskeyLogin(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (sidecar.Id, error)
	dropPasskeyLogin(ctx context.Context, entryId sidecar.Id) error
	// each waits for the person's unlock
	makePasskey(ctx context.Context, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error)
	usePasskey(ctx context.Context, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error)
}

// Answers Windows for the member signed in to the app. Its calls wait, Create and SignIn
// for the person, so none is for a UI thread. Safe for concurrent use.
type SidecarWindowsPasskeys struct {
	ctx    context.Context
	source sidecarWindowsPasskeySource

	stateLock sync.Mutex
	// the question that is open, "" for none
	operation string
	end       context.CancelFunc
	// the one that was taken back last, should that come before the question
	ended string
}

// For the member signed in to api, for as long as they are.
func (self *Sidecar) OpenWindowsPasskeys(api *Api) *SidecarWindowsPasskeys {
	_, source := self.mailDeskOf(api)
	return newSidecarWindowsPasskeys(self.ctx, source)
}

func newSidecarWindowsPasskeys(ctx context.Context, source sidecarWindowsPasskeySource) *SidecarWindowsPasskeys {
	return &SidecarWindowsPasskeys{ctx: ctx, source: source}
}

func (self *SidecarWindowsPasskeys) AddListener(listener SidecarWindowsPasskeysListener) Sub {
	return self.source.listen(listener.WindowsPasskeysChanged, func() {})
}

// Runs one question under Windows' name for it, unless one is open.
func (self *SidecarWindowsPasskeys) ask(request *SidecarWindowsPasskeyRequest, operation string,
	answer func(ctx context.Context) (*SidecarWindowsPasskeyReply, error)) *SidecarWindowsPasskeyReply {
	if outcome := request.outcome(); outcome != "" {
		return &SidecarWindowsPasskeyReply{outcome: outcome}
	}
	if operation == "" {
		return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyFailed}
	}
	ctx, cancel := context.WithCancel(self.ctx)
	defer cancel()
	refused := func() string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ended == operation {
			return SidecarWindowsPasskeyCancelled
		}
		if self.operation != "" {
			return SidecarWindowsPasskeyBusy
		}
		self.operation, self.end = operation, cancel
		return ""
	}()
	if refused != "" {
		return &SidecarWindowsPasskeyReply{outcome: refused}
	}
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.operation, self.end = "", nil
	}()
	defer askSidecarInAppOver(request.window)()
	if !self.source.current() || !self.source.unlocksItself() {
		// nobody is signed in, or nothing here asks the person
		return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyFailed, errorId: sidecarMailCodeUnavailable}
	}
	reply, err := answer(ctx)
	switch {
	case ctx.Err() != nil:
		return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyCancelled}
	case err == nil && !self.source.current():
		return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyFailed, errorId: sidecarMailCodeUnavailable}
	case err == nil:
		return reply
	}
	code := sidecarMailPasskeyCodeOf(err)
	switch {
	case SidecarUnlockKindOf(code) == SidecarUnlockKindQuiet:
		return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyCancelled}
	case code == sidecarMailCodePasskeyAbsent:
		return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyNone}
	}
	return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyFailed, errorId: code}
}

// Windows took a question back, which may be before it is asked here.
func (self *SidecarWindowsPasskeys) Cancel(operation string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if operation == "" {
		return
	}
	self.ended = operation
	if self.operation == operation {
		self.end()
	}
}

// Makes a passkey, as the file's comment has it. operation is Windows' name for the
// question, which Cancel takes.
func (self *SidecarWindowsPasskeys) Create(request *SidecarWindowsPasskeyRequest, operation string) *SidecarWindowsPasskeyReply {
	return self.ask(request, operation, func(ctx context.Context) (*SidecarWindowsPasskeyReply, error) {
		if !slices.Contains(request.algorithms, sidecarWindowsPasskeyEs256) {
			return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyUnsupported}, nil
		}
		entries, err := self.source.readQuickLogins(ctx)
		if err != nil {
			return nil, err
		}
		var login *SidecarVaultEntry
		for _, entry := range entries {
			if request.isOf(entry) && request.names(entry) {
				return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyHeld}, nil
			}
			if login == nil && request.userName != "" && sidecarWindowsPasskeyLive(entry) && !entry.HasPasskey && entry.Urls != nil &&
				strings.EqualFold(cmp.Or(entry.Username, entry.Address), request.userName) && sidecar.MailPasskeySiteHolds(entry.Urls.getAll(), request.rpId) {
				login = entry
			}
		}
		args := &sidecar.MailPasskeyCreateArgs{
			RpId: request.rpId, UserHandle: request.userHandle, UserName: request.userName, Client: sidecar.MailPasskeyClient{ClientDataHash: request.clientDataHash},
		}
		made := login == nil
		if made {
			urls := []string{"https://" + request.rpId}
			update := &sidecar.MailVaultEntryUpdate{Title: &request.rpId, Username: &request.userName, Urls: &urls}
			if args.EntryId, err = self.source.makePasskeyLogin(ctx, update); err != nil {
				return nil, err
			}
		} else {
			args.EntryId = sidecar.Id(login.EntryId.id)
		}
		registration, err := self.source.makePasskey(ctx, args)
		if err != nil {
			if made {
				// it was made for this passkey alone, and Windows' cancelling must not keep it
				dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sidecarWindowsPasskeyDropTimeout)
				defer cancel()
				err = errors.Join(err, self.source.dropPasskeyLogin(dropCtx, args.EntryId))
			}
			return nil, err
		}
		return &SidecarWindowsPasskeyReply{
			outcome: SidecarWindowsPasskeyDone, credentialId: registration.CredentialId.Bytes(), authenticatorData: registration.AuthenticatorData,
			userHandle: registration.UserHandle,
		}, nil
	})
}

// Signs in with a passkey, as the file's comment has it.
func (self *SidecarWindowsPasskeys) SignIn(request *SidecarWindowsPasskeyRequest, operation string, chooser SidecarWindowsPasskeyChooser) *SidecarWindowsPasskeyReply {
	return self.ask(request, operation, func(ctx context.Context) (*SidecarWindowsPasskeyReply, error) {
		entries, err := self.source.readQuickLogins(ctx)
		if err != nil {
			return nil, err
		}
		fits := slices.DeleteFunc(slices.Clone(entries), func(entry *SidecarVaultEntry) bool {
			return !request.isOf(entry) || len(request.credentialIds) != 0 && !request.names(entry)
		})
		if len(fits) == 0 {
			return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyNone}, nil
		}
		chosen := 0
		if 1 < len(fits) {
			if chooser == nil {
				return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyFailed}, nil
			}
			accounts := sidecarWindowsPasskeyAccounts(fits)
			if chosen = chooser.ChooseAccount(request.rpId, accounts); chosen < 0 || len(fits) <= chosen {
				return &SidecarWindowsPasskeyReply{outcome: SidecarWindowsPasskeyCancelled}, nil
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		credentialId, err := sidecarMailPasskeyBytesOf(fits[chosen].PasskeyCredentialId)
		if err != nil {
			return nil, err
		}
		assertion, err := self.source.usePasskey(ctx, &sidecar.MailPasskeyAssertionArgs{
			EntryId: sidecar.Id(fits[chosen].EntryId.id), RpId: request.rpId, Client: sidecar.MailPasskeyClient{ClientDataHash: request.clientDataHash},
			// the one that was named, should the login have got another meanwhile
			AllowCredentialIds: [][]byte{credentialId},
		})
		if err != nil {
			return nil, err
		}
		return &SidecarWindowsPasskeyReply{
			outcome: SidecarWindowsPasskeyDone, credentialId: assertion.CredentialId.Bytes(), authenticatorData: assertion.AuthenticatorData,
			signature: assertion.Signature, userHandle: assertion.UserHandle,
		}, nil
	})
}

// What a person knows each login by, sorted with them; the login's title too where two have one user name.
func sidecarWindowsPasskeyAccounts(entries []*SidecarVaultEntry) *StringList {
	nameOf := func(entry *SidecarVaultEntry) string {
		return sidecarMailLine(cmp.Or(entry.PasskeyUserName, entry.Username, entry.Address, entry.Title, entry.PasskeyRpId))
	}
	slices.SortStableFunc(entries, func(a *SidecarVaultEntry, b *SidecarVaultEntry) int {
		return strings.Compare(strings.ToLower(nameOf(a)), strings.ToLower(nameOf(b)))
	})
	counts := map[string]int{}
	for _, entry := range entries {
		counts[nameOf(entry)] += 1
	}
	accounts := NewStringList()
	for _, entry := range entries {
		name := nameOf(entry)
		if title := sidecarMailLine(entry.Title); 1 < counts[name] && title != "" && title != name {
			name += " (" + title + ")"
		}
		accounts.Add(name)
	}
	return accounts
}

// What to change in Windows' list, which holds held; nil where the logins can't be read
// now, and the list stays as it is.
func (self *SidecarWindowsPasskeys) Changes(held *SidecarWindowsPasskeyCredentialList) *SidecarWindowsPasskeyChanges {
	if !self.source.current() {
		return nil
	}
	entries, err := self.source.readQuickLogins(self.ctx)
	if err != nil || !self.source.current() {
		return nil
	}
	want := map[string]*SidecarWindowsPasskeyCredential{}
	order := []string{}
	for _, entry := range entries {
		credential := sidecarWindowsPasskeyCredentialOf(entry)
		if credential != nil && want[credential.CredentialId] == nil {
			want[credential.CredentialId] = credential
			order = append(order, credential.CredentialId)
		}
	}
	changes := &SidecarWindowsPasskeyChanges{Remove: NewSidecarWindowsPasskeyCredentialList(), Add: NewSidecarWindowsPasskeyCredentialList()}
	stays := map[string]bool{}
	if held != nil {
		for _, credential := range held.getAll() {
			if credential == nil {
				continue
			}
			if wanted := want[credential.CredentialId]; wanted != nil && *wanted == *credential && !stays[credential.CredentialId] {
				stays[credential.CredentialId] = true
				continue
			}
			changes.Remove.Add(credential)
		}
	}
	for _, id := range order {
		if !stays[id] {
			changes.Add.Add(want[id])
		}
	}
	return changes
}

// nil for a login that has no passkey for Windows' list. Windows takes none without a
// user, whose name is then the site's.
func sidecarWindowsPasskeyCredentialOf(entry *SidecarVaultEntry) *SidecarWindowsPasskeyCredential {
	if !sidecarWindowsPasskeyLive(entry) || !entry.HasPasskey || entry.PasskeyRpId == "" || sidecar.MailPasskeyApproves(entry.PasskeyRpId) {
		return nil
	}
	credentialId, idErr := sidecarMailPasskeyBytesOf(entry.PasskeyCredentialId)
	userHandle, userErr := sidecarMailPasskeyBytesOf(entry.PasskeyUserHandle)
	if idErr != nil || userErr != nil || len(credentialId) == 0 || len(userHandle) == 0 {
		return nil
	}
	return &SidecarWindowsPasskeyCredential{
		CredentialId: hex.EncodeToString(credentialId), RpId: entry.PasskeyRpId, UserHandle: hex.EncodeToString(userHandle),
		UserName: sidecarMailLine(cmp.Or(entry.PasskeyUserName, entry.Username, entry.Address, entry.PasskeyRpId)),
	}
}

func sidecarWindowsPasskeyLive(entry *SidecarVaultEntry) bool {
	return entry != nil && entry.EntryId != nil && entry.State == sidecarDeskCategoryLive
}

// See sidecarWindowsPasskeySource.
func (self *sidecarMailOwnerSource) makePasskeyLogin(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (sidecar.Id, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (sidecar.Id, error) {
		entry, err := mail.backend.updateVaultEntry(ctx, update)
		if err != nil {
			return sidecar.Id{}, err
		}
		if entry == nil || entry.EntryId == nil {
			return sidecar.Id{}, errSidecarMailUnavailable
		}
		return sidecar.Id(entry.EntryId.id), nil
	})
}

// See sidecarWindowsPasskeySource.
func (self *sidecarMailOwnerSource) dropPasskeyLogin(ctx context.Context, entryId sidecar.Id) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		return true, mail.backend.deleteVaultEntry(ctx, entryId)
	})
	return err
}

// The vault behind ur's prompt and whose it must be, for as long as a person takes.
func sidecarWindowsPasskeyVault[T any](self *sidecarMailOwnerSource, ctx context.Context,
	use func(ctx context.Context, vault sidecarMailPasskeyBackend, memberId sidecar.Id) (T, error)) (T, error) {
	var none T
	mail, err := self.mail(ctx)
	if err != nil {
		return none, err
	}
	secrets, person, ok := self.daemonVault(mail)
	vault, passkeys := secrets.(sidecarMailPasskeyBackend)
	if !ok || !passkeys || person.memberId == (sidecar.Id{}) {
		return none, errSidecarMailUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarMailRevealTimeout)
	defer cancel()
	return use(ctx, vault, person.memberId)
}

// See sidecarWindowsPasskeySource.
func (self *sidecarMailOwnerSource) makePasskey(ctx context.Context, args *sidecar.MailPasskeyCreateArgs) (*sidecar.MailPasskeyRegistration, error) {
	return sidecarWindowsPasskeyVault(self, ctx, func(ctx context.Context, vault sidecarMailPasskeyBackend, memberId sidecar.Id) (*sidecar.MailPasskeyRegistration, error) {
		registration, err := vault.createPasskey(ctx, memberId, args)
		if err == nil {
			if mail := self.owner.GetMail(); mail != nil {
				mail.Book().change()
			}
		}
		return registration, err
	})
}

// See sidecarWindowsPasskeySource.
func (self *sidecarMailOwnerSource) usePasskey(ctx context.Context, args *sidecar.MailPasskeyAssertionArgs) (*sidecar.MailPasskeyAssertion, error) {
	return sidecarWindowsPasskeyVault(self, ctx, func(ctx context.Context, vault sidecarMailPasskeyBackend, memberId sidecar.Id) (*sidecar.MailPasskeyAssertion, error) {
		return vault.passkeyAssertion(ctx, memberId, args)
	})
}
