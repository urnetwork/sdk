//go:build !ios_extension && (!js || sidecar_page)

// SidecarMail's vault calls (§15.8, §15.9's app seams, §18.5; SDK-M8-04, wired by sdk-mail-wiring): GetVaultEntries
// and GetUsedAt(entry), with the one entry, field-wise update and deletion the book makes (sidecar_mail_book.go), each
// a thin mapping onto the core's MailClient, which owns every rule:
//
//	readers   only the owner's consented devices read entries or their Used at (§8.5, §15.8): the core refuses any
//	          other device, which answers MAIL_NOT_CONSENTED. Where the app holds the vault itself an entry crosses
//	          with its password and notes, for the person's own reveal, copy and autofill on that device (§18.15's
//	          app work), and without its TOTP secret, whose codes the core computes (GetOneTimeCodes); no secret is
//	          logged (I-7)
//	update    changes only the fields it names, inside the vault's own compare-and-swap
//	          (MailClient.UpdateVaultEntry): the TOTP secret, which no app reads back, stays unless the update sets or
//	          clears one, and the password it replaces joins the entry's history
//	delete    shreds every version of the entry (owner decision 61)
//	passkey   an entry crosses with its passkey's public parts, the credential id, rp id, user handle and name and
//	          when it was made, and never its private key, which stays in the core (sidecar_mail_passkeys.go)
//
// On the remote backend each is a Confirm method of the daemon's (cli's daemon_mail.go: mail.vault.ls, .get, .put,
// .rm and .used_at), sent confirmed, the bound call being the person's act in the app's UI: no MCP session, hook or
// unconfirmed control call reaches the vault (D-CORE-13, QD-673). An entry crosses there with which secrets it holds
// and none of them: one at a time leaves the daemon, after the computer's unlock (sidecar_mail_secret.go; owner
// decision 1102). Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/base64"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The daemon's vault methods, as cli's daemon_mail.go names them.
const (
	sidecarControlMethodMailVaultList   = "mail.vault.ls"
	sidecarControlMethodMailVaultGet    = "mail.vault.get"
	sidecarControlMethodMailVaultPut    = "mail.vault.put"
	sidecarControlMethodMailVaultRemove = "mail.vault.rm"
	sidecarControlMethodMailVaultUsedAt = "mail.vault.used_at"
)

// One vault entry (§15.8's VaultEntry) as an app reads it. json in the C ABI and js.
type SidecarVaultEntry struct {
	EntryId *Id `json:"entry_id"`
	// The id, group or burner address it was made for.
	Address  string `json:"address,omitempty"`
	Title    string `json:"title,omitempty"`
	Username string `json:"username,omitempty"`
	// The person's own password, for autofill on this consented device (the file's comment). Never logged. It and the
	// notes are empty where ur daemon holds the vault, which says only that it has them.
	Password    string      `json:"password,omitempty"`
	HasPassword bool        `json:"has_password,omitempty"`
	Urls        *StringList `json:"urls,omitempty"`
	Notes       string      `json:"notes,omitempty"`
	HasNotes    bool        `json:"has_notes,omitempty"`
	// The entry holds a TOTP secret, whose codes GetOneTimeCodes answers; the secret stays in the core.
	HasTotp       bool  `json:"has_totp,omitempty"`
	CreatedMillis int64 `json:"created_millis,omitempty"`
	UpdatedMillis int64 `json:"updated_millis,omitempty"`
	// live or burned (§15.9).
	State string `json:"state"`
	// The entry holds its site's passkey (§15.8), whose private key stays in the core. Its public parts follow:
	// the credential id and the relying party's user handle, each base64url without padding, the rp id, the user
	// name and when it was made; all empty where it holds none.
	HasPasskey           bool   `json:"has_passkey,omitempty"`
	PasskeyCredentialId  string `json:"passkey_credential_id,omitempty"`
	PasskeyRpId          string `json:"passkey_rp_id,omitempty"`
	PasskeyUserHandle    string `json:"passkey_user_handle,omitempty"`
	PasskeyUserName      string `json:"passkey_user_name,omitempty"`
	PasskeyCreatedMillis int64  `json:"passkey_created_millis,omitempty"`
}

// The vault's entries.
type SidecarVaultEntryList struct {
	exportedList[*SidecarVaultEntry]
}

// An empty list.
func NewSidecarVaultEntryList() *SidecarVaultEntryList {
	return &SidecarVaultEntryList{
		exportedList: *newExportedList[*SidecarVaultEntry](),
	}
}

// One GetVaultEntries call's terminal answer. json in the C ABI and js.
type SidecarVaultEntries struct {
	Ok      bool                   `json:"ok"`
	Entries *SidecarVaultEntryList `json:"entries,omitempty"`
	Code    string                 `json:"code,omitempty"`
	Message string                 `json:"message,omitempty"`
}

// Answers a GetVaultEntries call once.
type SidecarVaultEntriesCallback connect.ApiCallback[*SidecarVaultEntries]

// One registrable domain an entry's address got mail from (§15.8's used_at). json in the C ABI and js.
type SidecarUsedAt struct {
	// The sender's eTLD+1.
	RegistrableDomain string `json:"registrable_domain"`
	FirstMillis       int64  `json:"first_millis"`
	LastMillis        int64  `json:"last_millis"`
}

// An entry's Used at.
type SidecarUsedAtList struct {
	exportedList[*SidecarUsedAt]
}

// An empty list.
func NewSidecarUsedAtList() *SidecarUsedAtList {
	return &SidecarUsedAtList{
		exportedList: *newExportedList[*SidecarUsedAt](),
	}
}

// One GetUsedAt call's terminal answer. json in the C ABI and js.
type SidecarUsedAtResult struct {
	Ok      bool               `json:"ok"`
	UsedAt  *SidecarUsedAtList `json:"used_at,omitempty"`
	Code    string             `json:"code,omitempty"`
	Message string             `json:"message,omitempty"`
}

// Answers a GetUsedAt call once.
type SidecarUsedAtCallback connect.ApiCallback[*SidecarUsedAtResult]

// Every vault entry that stands, by creation time (§15.8), on an owner's consented device alone.
func (self *SidecarMail) GetVaultEntries(callback SidecarVaultEntriesCallback) {
	trace(func() {
		sidecarMailFillAnswer(self, func(ctx context.Context) *SidecarVaultEntries {
			refuse := func(err error) *SidecarVaultEntries {
				return &SidecarVaultEntries{Code: sidecarMailCodeOf(err), Message: err.Error()}
			}
			if err := self.callErr(); err != nil {
				return refuse(err)
			}
			entries, err := self.backend.vaultEntries(ctx)
			if err != nil {
				return refuse(err)
			}
			list := NewSidecarVaultEntryList()
			list.addAll(entries...)
			return &SidecarVaultEntries{Ok: true, Entries: list}
		}, connect.ApiCallback[*SidecarVaultEntries](callback))
	})
}

// The registrable domains entryId's address got mail from, with first and last times (§15.8's used_at).
func (self *SidecarMail) GetUsedAt(entryId *Id, callback SidecarUsedAtCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarUsedAtResult {
			refuse := func(err error) *SidecarUsedAtResult {
				return &SidecarUsedAtResult{Code: sidecarMailCodeOf(err), Message: err.Error()}
			}
			if err := self.callErr(); err != nil {
				return refuse(err)
			}
			if entryId == nil {
				return &SidecarUsedAtResult{Code: sidecarMailCodeInvalid, Message: "Used at names a vault entry"}
			}
			usedAt, err := self.backend.usedAt(ctx, sidecar.Id(entryId.id))
			if err != nil {
				return refuse(err)
			}
			list := NewSidecarUsedAtList()
			list.addAll(usedAt...)
			return &SidecarUsedAtResult{Ok: true, UsedAt: list}
		}, connect.ApiCallback[*SidecarUsedAtResult](callback))
	})
}

// The bound entry of the core's, without its TOTP secret, earlier passwords or passkey's private key.
func sidecarVaultEntryOf(entry *protocol.VaultEntry) *SidecarVaultEntry {
	bound := &SidecarVaultEntry{
		Address:       entry.GetAddress(),
		Title:         entry.GetTitle(),
		Username:      entry.GetUsername(),
		Password:      entry.GetPassword(),
		HasPassword:   entry.GetPassword() != "",
		Urls:          NewStringList(),
		Notes:         entry.GetNotes(),
		HasNotes:      entry.GetNotes() != "",
		HasTotp:       0 < len(entry.GetTotp().GetSecret()),
		CreatedMillis: sidecarMailMillisOf(entry.GetCreated()),
		UpdatedMillis: sidecarMailMillisOf(entry.GetUpdated()),
		State:         sidecarVaultEntryStateOf(entry.GetState()),
	}
	if entryId, err := sidecar.IdFromBytes(entry.GetEntryId()); err == nil {
		bound.EntryId = newId([16]byte(entryId))
	}
	bound.Urls.addAll(entry.GetUrls()...)
	if passkey := entry.GetPasskey(); passkey != nil {
		bound.HasPasskey = true
		bound.PasskeyCredentialId = sidecarMailPasskeyText(passkey.GetCredentialId())
		bound.PasskeyRpId = passkey.GetRpId()
		bound.PasskeyUserHandle = sidecarMailPasskeyText(passkey.GetUserHandle())
		bound.PasskeyUserName = passkey.GetUserName()
		bound.PasskeyCreatedMillis = sidecarMailMillisOf(passkey.GetCreated())
	}
	return bound
}

// A state's word: live, burned, or unknown for one this sdk does not know.
func sidecarVaultEntryStateOf(state protocol.VaultEntryState) string {
	switch state {
	case protocol.VaultEntryState_VAULT_ENTRY_LIVE:
		return "live"
	case protocol.VaultEntryState_VAULT_ENTRY_BURNED:
		return "burned"
	}
	return "unknown"
}

// A TOTP algorithm's word, as the daemon's mail.vault.put takes it: sha1, sha256 or sha512, "" for none.
func sidecarVaultTotpAlgorithmWord(algorithm protocol.VaultTotpAlgorithm) string {
	switch algorithm {
	case protocol.VaultTotpAlgorithm_VAULT_TOTP_SHA1:
		return "sha1"
	case protocol.VaultTotpAlgorithm_VAULT_TOTP_SHA256:
		return "sha256"
	case protocol.VaultTotpAlgorithm_VAULT_TOTP_SHA512:
		return "sha512"
	}
	return ""
}

// The bound Used at of the core's.
func sidecarUsedAtsOf(usedAts []*protocol.VaultUsedAt) []*SidecarUsedAt {
	bound := []*SidecarUsedAt{}
	for _, use := range usedAts {
		bound = append(bound, &SidecarUsedAt{
			RegistrableDomain: use.GetRegistrableDomain(),
			FirstMillis:       sidecarMailMillisOf(use.GetFirst()),
			LastMillis:        sidecarMailMillisOf(use.GetLast()),
		})
	}
	return bound
}

// base64url without padding.
func sidecarMailPasskeyText(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

// See sidecarMailBackend: MailClient.VaultEntries.
func (self *sidecarMailCoreBackend) vaultEntries(ctx context.Context) ([]*SidecarVaultEntry, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	ctx, finish, check, err := self.client.ForegroundFillReadContext(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	entries, err := self.client.VaultEntries(ctx)
	if err != nil {
		return nil, err
	}
	bound := []*SidecarVaultEntry{}
	for _, entry := range entries {
		bound = append(bound, sidecarVaultEntryOf(entry))
	}
	if err := check(); err != nil {
		return nil, err
	}
	return bound, nil
}

// See sidecarMailBackend: MailClient.VaultEntry.
func (self *sidecarMailCoreBackend) vaultEntry(ctx context.Context, entryId sidecar.Id) (*SidecarVaultEntry, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	ctx, finish, check, err := self.client.ForegroundFillReadContext(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	entry, err := self.client.VaultEntry(ctx, entryId)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	bound := sidecarVaultEntryOf(entry)
	if err := check(); err != nil {
		return nil, err
	}
	return bound, nil
}

// See sidecarMailBackend: MailClient.UpdateVaultEntry.
func (self *sidecarMailCoreBackend) updateVaultEntry(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (*SidecarVaultEntry, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	entry, err := self.client.UpdateVaultEntry(ctx, update)
	if err != nil {
		return nil, err
	}
	return sidecarVaultEntryOf(entry), nil
}

// See sidecarMailBackend: MailClient.DeleteVaultEntry.
func (self *sidecarMailCoreBackend) deleteVaultEntry(ctx context.Context, entryId sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.DeleteVaultEntry(ctx, entryId)
}

// See sidecarMailBackend: MailClient.UsedAt.
func (self *sidecarMailCoreBackend) usedAt(ctx context.Context, entryId sidecar.Id) ([]*SidecarUsedAt, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	usedAts, err := self.client.UsedAt(ctx, entryId)
	if err != nil {
		return nil, err
	}
	return sidecarUsedAtsOf(usedAts), nil
}

// The vault methods' params and replies, as cli's daemon_mail.go names them; the daemon reads params strictly.
type sidecarControlMailEntryParams struct {
	Network string `json:"network,omitempty"`
	EntryId *Id    `json:"entry_id,omitempty"`
}

type sidecarControlMailVaultPutParams struct {
	Network   string                       `json:"network,omitempty"`
	EntryId   *Id                          `json:"entry_id,omitempty"`
	Address   *string                      `json:"address,omitempty"`
	Title     *string                      `json:"title,omitempty"`
	Username  *string                      `json:"username,omitempty"`
	Password  *string                      `json:"password,omitempty"`
	Rotate    bool                         `json:"rotate,omitempty"`
	Urls      *[]string                    `json:"urls,omitempty"`
	Notes     *string                      `json:"notes,omitempty"`
	Totp      *sidecarControlMailVaultTotp `json:"totp,omitempty"`
	ClearTotp bool                         `json:"clear_totp,omitempty"`
}

type sidecarControlMailVaultTotp struct {
	Secret    []byte `json:"secret"`
	Algorithm string `json:"algorithm"`
	Digits    uint32 `json:"digits"`
	Period    uint32 `json:"period"`
}

type sidecarControlMailVaultEntry struct {
	EntryId     *Id      `json:"entry_id"`
	Address     string   `json:"address,omitempty"`
	Title       string   `json:"title,omitempty"`
	Username    string   `json:"username,omitempty"`
	Urls        []string `json:"urls,omitempty"`
	HasPassword bool     `json:"has_password,omitempty"`
	HasNotes    bool     `json:"has_notes,omitempty"`
	HasTotp     bool     `json:"has_totp,omitempty"`
	CreatedMs   int64    `json:"created_ms,omitempty"`
	UpdatedMs   int64    `json:"updated_ms,omitempty"`
	State       string   `json:"state"`
	// The passkey's public parts (cli's urMailVaultPasskey).
	Passkey *sidecarControlMailVaultPasskey `json:"passkey,omitempty"`
}

type sidecarControlMailVaultPasskey struct {
	CredentialId []byte `json:"credential_id"`
	RpId         string `json:"rp_id"`
	UserHandle   []byte `json:"user_handle"`
	UserName     string `json:"user_name,omitempty"`
	CreatedMs    int64  `json:"created_ms,omitempty"`
}

type sidecarControlMailVaultListReply struct {
	Entries []*sidecarControlMailVaultEntry `json:"entries"`
}

type sidecarControlMailVaultEntryReply struct {
	Entry *sidecarControlMailVaultEntry `json:"entry"`
}

type sidecarControlMailUsedAt struct {
	RegistrableDomain string `json:"registrable_domain"`
	FirstMs           int64  `json:"first_ms"`
	LastMs            int64  `json:"last_ms"`
}

type sidecarControlMailUsedAtReply struct {
	UsedAt []*sidecarControlMailUsedAt `json:"used_at"`
}

// The bound entry of a daemon's reply.
func (self *sidecarControlMailVaultEntry) bound() *SidecarVaultEntry {
	urls := NewStringList()
	urls.addAll(self.Urls...)
	bound := &SidecarVaultEntry{
		EntryId: self.EntryId, Address: self.Address, Title: self.Title, Username: self.Username, HasPassword: self.HasPassword,
		Urls: urls, HasNotes: self.HasNotes, HasTotp: self.HasTotp, CreatedMillis: self.CreatedMs, UpdatedMillis: self.UpdatedMs,
		State: self.State,
	}
	if passkey := self.Passkey; passkey != nil {
		bound.HasPasskey = true
		bound.PasskeyCredentialId = sidecarMailPasskeyText(passkey.CredentialId)
		bound.PasskeyRpId = passkey.RpId
		bound.PasskeyUserHandle = sidecarMailPasskeyText(passkey.UserHandle)
		bound.PasskeyUserName = passkey.UserName
		bound.PasskeyCreatedMillis = passkey.CreatedMs
	}
	return bound
}

// See sidecarMailBackend: mail.vault.ls, sent confirmed (the file's comment).
func (self *sidecarMailRemoteBackend) vaultEntries(ctx context.Context) ([]*SidecarVaultEntry, error) {
	reply := &sidecarControlMailVaultListReply{}
	if err := self.remote.call(ctx, sidecarControlMethodMailVaultList, &sidecarControlMailParams{Network: self.network()}, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read vault entries through its daemon")
	}
	entries := []*SidecarVaultEntry{}
	for _, entry := range reply.Entries {
		if entry != nil {
			entries = append(entries, entry.bound())
		}
	}
	return entries, nil
}

// See sidecarMailBackend: mail.vault.get, sent confirmed.
func (self *sidecarMailRemoteBackend) vaultEntry(ctx context.Context, entryId sidecar.Id) (*SidecarVaultEntry, error) {
	reply := &sidecarControlMailVaultEntryReply{}
	params := &sidecarControlMailEntryParams{Network: self.network(), EntryId: newId([16]byte(entryId))}
	if err := self.remote.call(ctx, sidecarControlMethodMailVaultGet, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read a vault entry through its daemon")
	}
	if reply.Entry == nil {
		return nil, sidecar.ErrMailVaultEntryAbsent
	}
	return reply.Entry.bound(), nil
}

// See sidecarMailBackend: mail.vault.put, sent confirmed, carrying only the fields the update names. On a session of its own,
// as a send is and as mail.vault.rm below, since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) updateVaultEntry(ctx context.Context, update *sidecar.MailVaultEntryUpdate) (*SidecarVaultEntry, error) {
	params := &sidecarControlMailVaultPutParams{
		Network: self.network(), Address: update.Address, Title: update.Title, Username: update.Username,
		Password: update.Password, Rotate: update.Rotate, Urls: update.Urls, Notes: update.Notes, ClearTotp: update.ClearTotp,
	}
	if update.EntryId != (sidecar.Id{}) {
		params.EntryId = newId([16]byte(update.EntryId))
	}
	if totp := update.Totp; totp != nil {
		params.Totp = &sidecarControlMailVaultTotp{
			Secret: totp.GetSecret(), Algorithm: sidecarVaultTotpAlgorithmWord(totp.GetAlgorithm()), Digits: totp.GetDigits(), Period: totp.GetPeriod(),
		}
	}
	reply := &sidecarControlMailVaultEntryReply{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailVaultPut, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "write a vault entry through its daemon")
	}
	if reply.Entry == nil {
		return nil, sidecar.ErrMailVaultEntryAbsent
	}
	return reply.Entry.bound(), nil
}

// See sidecarMailBackend: mail.vault.rm, sent confirmed.
func (self *sidecarMailRemoteBackend) deleteVaultEntry(ctx context.Context, entryId sidecar.Id) error {
	params := &sidecarControlMailEntryParams{Network: self.network(), EntryId: newId([16]byte(entryId))}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailVaultRemove, params, true, nil); err != nil {
		return sidecarMailRemoteErr(err, "delete a vault entry through its daemon")
	}
	return nil
}

// See sidecarMailBackend: mail.vault.used_at, sent confirmed.
func (self *sidecarMailRemoteBackend) usedAt(ctx context.Context, entryId sidecar.Id) ([]*SidecarUsedAt, error) {
	reply := &sidecarControlMailUsedAtReply{}
	params := &sidecarControlMailEntryParams{Network: self.network(), EntryId: newId([16]byte(entryId))}
	if err := self.remote.call(ctx, sidecarControlMethodMailVaultUsedAt, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read Used at through its daemon")
	}
	usedAts := []*SidecarUsedAt{}
	for _, use := range reply.UsedAt {
		if use != nil {
			usedAts = append(usedAts, &SidecarUsedAt{RegistrableDomain: use.RegistrableDomain, FirstMillis: use.FirstMs, LastMillis: use.LastMs})
		}
	}
	return usedAts, nil
}
