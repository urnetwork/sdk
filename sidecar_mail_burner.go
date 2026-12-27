//go:build !ios_extension && (!js || sidecar_page)

// SidecarMail's burner and one-time-code calls (§15.9's app seams, §18.5; SDK-M8-04, wired by sdk-mail-wiring):
// CreateBurner(site), Burn(address) and GetOneTimeCodes(since), with the pause, resume and listing the book makes
// (sidecar_mail_book.go), each a thin mapping onto the core's MailClient, which owns every rule:
//
//	burner     a burner is <name>@<blabel>.<net>.<root> under the wildcard MX, created only once the core's gate passes
//	           (an I-8 outward action, approval_pending:<id> until then), with a vault entry for its site; before the
//	           first burner the core hands back §15.9's foreground-only copy while coverage is foreground-only or none,
//	           which CoverageCopy carries for the app to show, and it never refuses for coverage (owner decision 12).
//	           A burner made whose vault entry was not written answers Ok with NoVaultEntry: the same site made again
//	           finishes it, since a use draws one label (MailClient.CreateBurner)
//	burn       local (owner decision 32): receivers answer 550 5.1.1 for the label from then on, the label is never
//	           reissued and its vault entry reads burned. Burn takes the burner's address or its label (a reading of
//	           §15.9's Burn(id)). Pause answers the same, reversibly
//	codes      GetOneTimeCodes(since) merges the vault's TOTP and the mailbox index's one_time_code
//	           (MailClient.OneTimeCodes), newest first; a device that may not read the vault gets the mail codes alone
//
// A category's rotation (§15.9's Rotation, AN-10) is the book's RotateAddress over rotateBurner, MailClient.RotateBurner,
// an outward action as a creation is.
//
// The remote backend calls ur burner's methods (cli's cmd_burner.go): burner.create unconfirmed, since the daemon's gate
// holds it for I-8 and no word of the app's stands in for that; burner.burn, burner.rotate and burner.pause, Confirm
// methods, sent confirmed, the bound call being the person's act in the app's UI (owner decision 1171), and a rotation
// still held by the gate; burner.ls, plain. mail.codes is a Confirm method (cli's daemon_mail.go), since its TOTP codes
// come from vault secrets, sent confirmed as the vault's are. A code is never logged (I-7). Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// ur burner's methods and mail.codes, as cli's cmd_burner.go and daemon_mail.go name them.
const (
	sidecarControlMethodBurnerCreate = "burner.create"
	sidecarControlMethodBurnerList   = "burner.ls"
	sidecarControlMethodBurnerBurn   = "burner.burn"
	sidecarControlMethodBurnerPause  = "burner.pause"
	sidecarControlMethodBurnerRotate = "burner.rotate"
	sidecarControlMethodMailCodes    = "mail.codes"
)

// The words a code's source takes (SidecarOneTimeCode.Source). Format values: apps read them.
const (
	// A TOTP the core computed from a vault entry's secret.
	sidecarOneTimeCodeSourceVault = "vault"
	// A code the index took from a message.
	sidecarOneTimeCodeSourceMail = "mail"
)

// What a backend's CreateBurner made.
type sidecarMailBurnerCreated struct {
	address string
	label   string
	entryId *Id
	// §15.9's foreground-only copy for a first burner while coverage is foreground-only or none, else empty
	coverageCopy string
	// the burner stands but its vault entry was not written
	noVaultEntry bool
}

// One of this member's burners as a backend lists it.
type sidecarMailBurnerInfo struct {
	label string
	// live, paused or burned
	state         string
	replying      bool
	createdMillis int64
	// §15.9's Rotation: the name its category's address keeps, "" for none kept; the labels before and after it in
	// its category, "" for none; once rotated, when, and when it stops receiving and burns, ms since the epoch
	name          string
	predecessor   string
	successor     string
	rotatedMillis int64
	endsMillis    int64
}

// What a backend's rotation made (MailClient.RotateBurner).
type sidecarMailBurnerRotated struct {
	// the category's new address and label, the ones it replaced, and when the old one stops receiving and burns
	address         string
	label           string
	previousAddress string
	previousLabel   string
	endsMillis      int64
}

// One CreateBurner's terminal answer. json in the C ABI and js.
type SidecarBurner struct {
	// The burner was made.
	Ok bool `json:"ok"`
	// <name>@<blabel>.<net>.<root>, and its label.
	Address string `json:"address,omitempty"`
	Label   string `json:"label,omitempty"`
	// The vault entry made for its site.
	EntryId *Id `json:"entry_id,omitempty"`
	// The burner was made but its vault entry was not written: making it again for the same site writes it.
	NoVaultEntry bool `json:"no_vault_entry,omitempty"`
	// §15.9's foreground-only copy, for the app to show with the first burner while coverage is foreground-only or
	// none; empty otherwise. It never stops the burner (owner decision 12).
	CoverageCopy string `json:"coverage_copy,omitempty"`
	// approval_pending:<id> while the core's gate holds the creation for a person (§18.5's gate).
	Value string `json:"value,omitempty"`
	// A MAIL_ code, for a refusal.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Answers a CreateBurner once.
type SidecarBurnerCallback connect.ApiCallback[*SidecarBurner]

// One one-time code (§15.9's GetOneTimeCodes). json in the C ABI and js.
type SidecarOneTimeCode struct {
	Code string `json:"code"`
	// vault, a TOTP the core computed, or mail, a code the index took from a message.
	Source string `json:"source"`
	// The vault entry, or the message's address, it belongs to.
	EntryId *Id    `json:"entry_id,omitempty"`
	Address string `json:"address,omitempty"`
	// A mail code's message, and its month as yyyymm, which a message read names (MailClient.Read).
	MessageId *Id   `json:"message_id,omitempty"`
	Month     int32 `json:"month,omitempty"`
	// When it was made or received, and when it stops being good, 0 for unknown.
	TimeMillis    int64 `json:"time_millis,omitempty"`
	ExpiresMillis int64 `json:"expires_millis,omitempty"`
}

// One-time codes, newest first.
type SidecarOneTimeCodeList struct {
	exportedList[*SidecarOneTimeCode]
}

// An empty list.
func NewSidecarOneTimeCodeList() *SidecarOneTimeCodeList {
	return &SidecarOneTimeCodeList{
		exportedList: *newExportedList[*SidecarOneTimeCode](),
	}
}

// One GetOneTimeCodes call's terminal answer. json in the C ABI and js.
type SidecarOneTimeCodes struct {
	Ok      bool                    `json:"ok"`
	Codes   *SidecarOneTimeCodeList `json:"codes,omitempty"`
	Code    string                  `json:"code,omitempty"`
	Message string                  `json:"message,omitempty"`
}

// Answers a GetOneTimeCodes call once.
type SidecarOneTimeCodesCallback connect.ApiCallback[*SidecarOneTimeCodes]

// Makes a burner for site, a registrable domain or a url the person signs up at (§15.9): the answer names its address,
// label and vault entry, and for a first burner while coverage is foreground-only or none the copy to show. An outward
// action, so it comes back approval_pending:<id> in Value while the gate holds it.
func (self *SidecarMail) CreateBurner(site string, callback SidecarBurnerCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarBurner {
			return self.createBurner(ctx, site)
		}, connect.ApiCallback[*SidecarBurner](callback))
	})
}

// CreateBurner's answer, on the caller's goroutine.
func (self *SidecarMail) createBurner(ctx context.Context, site string) *SidecarBurner {
	refuse := func(result *SidecarResult) *SidecarBurner {
		return &SidecarBurner{Value: result.Value, Code: result.Code, Message: result.Message}
	}
	if err := self.callErr(); err != nil {
		return refuse(sidecarMailResultOf("", err))
	}
	if site == "" {
		return refuse(sidecarMailInvalid("a burner is made for a site"))
	}
	created, err := self.backend.createBurner(ctx, site)
	if err != nil {
		return refuse(sidecarMailResultOf("", err))
	}
	burner := &SidecarBurner{
		Ok: true, Address: created.address, Label: created.label, EntryId: created.entryId, CoverageCopy: created.coverageCopy,
		NoVaultEntry: created.noVaultEntry,
	}
	if created.noVaultEntry {
		burner.Message = "the burner was made but its vault entry was not written: make it again for the same site to write it"
	}
	return burner
}

// Burns the burner at address, or named by its label (§15.9): receivers answer 550 5.1.1 for its label from then on,
// the label is never reissued, and its vault entry reads burned. DNS then refuses the label's mail for good, so it
// bounces with every device off; a device that is offline has that published once it is back.
func (self *SidecarMail) Burn(address string, callback SidecarResultCallback) {
	trace(func() {
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			if err := self.callErr(); err != nil {
				return sidecarMailResultOf("", err)
			}
			if address == "" {
				return sidecarMailInvalid("burn names a burner's address")
			}
			return sidecarMailResultOf("", self.backend.burn(ctx, address))
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// The one-time codes made or received since sinceMillis, 0 for all the core keeps, newest first: the vault's TOTP and
// the codes the index took from mail (§15.9).
func (self *SidecarMail) GetOneTimeCodes(sinceMillis int64, callback SidecarOneTimeCodesCallback) {
	trace(func() {
		sidecarMailFillAnswer(self, func(ctx context.Context) *SidecarOneTimeCodes {
			refuse := func(err error) *SidecarOneTimeCodes {
				return &SidecarOneTimeCodes{Code: sidecarMailCodeOf(err), Message: err.Error()}
			}
			if err := self.callErr(); err != nil {
				return refuse(err)
			}
			codes, err := self.backend.oneTimeCodes(ctx, sidecarMailSinceOf(sinceMillis))
			if err != nil {
				return refuse(err)
			}
			list := NewSidecarOneTimeCodeList()
			list.addAll(codes...)
			return &SidecarOneTimeCodes{Ok: true, Codes: list}
		}, connect.ApiCallback[*SidecarOneTimeCodes](callback))
	})
}

// The time since names, zero for 0 or less: every code the core keeps.
func sidecarMailSinceOf(sinceMillis int64) time.Time {
	if 0 < sinceMillis {
		return time.UnixMilli(sinceMillis)
	}
	return time.Time{}
}

// Milliseconds since the epoch as an int64, the largest for one past it.
func sidecarMailMillisOf(millis uint64) int64 {
	return int64(min(millis, uint64(1<<63-1)))
}

// A burner state's word: live, paused, burned, or unknown for one this sdk does not know.
func sidecarMailBurnerStateOf(state protocol.MailBurnerState) string {
	switch state {
	case protocol.MailBurnerState_MAIL_BURNER_LIVE:
		return "live"
	case protocol.MailBurnerState_MAIL_BURNER_PAUSED:
		return "paused"
	case protocol.MailBurnerState_MAIL_BURNER_BURNED:
		return "burned"
	}
	return "unknown"
}

// A code's source word for the core's or the daemon's: a TOTP's is vault.
func sidecarOneTimeCodeSourceOf(source string) string {
	if source == string(sidecar.MailOneTimeCodeTotp) {
		return sidecarOneTimeCodeSourceVault
	}
	return source
}

// The bound code of the core's.
func sidecarOneTimeCodeOf(code *sidecar.MailOneTimeCode) *SidecarOneTimeCode {
	bound := &SidecarOneTimeCode{Code: code.Code, Source: sidecarOneTimeCodeSourceOf(string(code.Source)), Address: code.Address}
	if code.EntryId != (sidecar.Id{}) {
		bound.EntryId = newId([16]byte(code.EntryId))
	}
	if code.MessageId != (sidecar.Id{}) {
		bound.MessageId = newId([16]byte(code.MessageId))
		bound.Month = int32(code.Month)
	}
	if !code.Time.IsZero() {
		bound.TimeMillis = code.Time.UnixMilli()
	}
	if !code.Until.IsZero() {
		bound.ExpiresMillis = code.Until.UnixMilli()
	}
	return bound
}

// See sidecarMailBackend: MailClient.CreateBurner, whose ErrMailBurnerNoVaultEntry comes with the burner made.
func (self *sidecarMailCoreBackend) createBurner(ctx context.Context, site string) (*sidecarMailBurnerCreated, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	created, err := self.client.CreateBurner(sidecarMailPersonActs(ctx), &sidecar.MailBurnerCreateArgs{Site: site})
	noVaultEntry := false
	switch {
	case errors.Is(err, sidecar.ErrMailBurnerNoVaultEntry) && created != nil:
		noVaultEntry = true
	case err != nil:
		return nil, err
	case created == nil:
		return nil, sidecar.ErrMailUnbound
	}
	answer := &sidecarMailBurnerCreated{address: created.Address, label: created.Label, coverageCopy: created.CoverageCopy, noVaultEntry: noVaultEntry}
	if created.EntryId != (sidecar.Id{}) {
		answer.entryId = newId([16]byte(created.EntryId))
	}
	return answer, nil
}

// See sidecarMailBackend: MailClient.Burn.
func (self *sidecarMailCoreBackend) burn(ctx context.Context, address string) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.Burn(ctx, address)
}

// See sidecarMailBackend: MailClient.PauseBurner.
func (self *sidecarMailCoreBackend) pauseBurner(ctx context.Context, address string, paused bool) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.PauseBurner(ctx, address, paused)
}

// See sidecarMailBackend: MailClient.Burners.
func (self *sidecarMailCoreBackend) burners(ctx context.Context) ([]*sidecarMailBurnerInfo, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	infos, err := self.client.Burners(ctx)
	if err != nil {
		return nil, err
	}
	burners := []*sidecarMailBurnerInfo{}
	for _, info := range infos {
		burners = append(burners, &sidecarMailBurnerInfo{
			label: info.Label, state: sidecarMailBurnerStateOf(info.State), replying: info.Replying, createdMillis: sidecarMailMillisOf(info.CreatedMillis),
			name: info.Name, predecessor: info.Predecessor, successor: info.Successor,
			rotatedMillis: sidecarMailMillisOf(info.RotatedMillis), endsMillis: sidecarMailMillisOf(info.EndsMillis),
		})
	}
	return burners, nil
}

// See sidecarMailRotateBackend: MailClient.RotateBurner.
func (self *sidecarMailCoreBackend) rotateBurner(ctx context.Context, address string, stopNow bool) (*sidecarMailBurnerRotated, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	rotated, err := self.client.RotateBurner(sidecarMailPersonActs(ctx), &sidecar.MailBurnerRotateArgs{Address: address, StopNow: stopNow})
	if err != nil {
		return nil, err
	}
	return &sidecarMailBurnerRotated{
		address: rotated.Address, label: rotated.Label, previousAddress: rotated.PreviousAddress, previousLabel: rotated.PreviousLabel,
		endsMillis: sidecarMailMillisOf(rotated.EndsMillis),
	}, nil
}

// See sidecarMailBackend: MailClient.MailedOneTimeCodes.
func (self *sidecarMailCoreBackend) mailedCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	codes, err := self.client.MailedOneTimeCodes(ctx, since)
	if err != nil {
		return nil, err
	}
	bound := []*SidecarOneTimeCode{}
	for _, code := range codes {
		bound = append(bound, sidecarOneTimeCodeOf(code))
	}
	return bound, nil
}

// See sidecarMailBackend: MailClient.OneTimeCodes.
func (self *sidecarMailCoreBackend) oneTimeCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	ctx, finish, check, err := self.client.ForegroundFillReadContext(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	codes, err := self.client.OneTimeCodes(ctx, since)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	bound := []*SidecarOneTimeCode{}
	for _, code := range codes {
		bound = append(bound, sidecarOneTimeCodeOf(code))
	}
	if err := check(); err != nil {
		return nil, err
	}
	return bound, nil
}

// ur burner's params and replies, as cli's cmd_burner.go names them; the daemon reads params strictly.
type sidecarControlBurnerParams struct {
	Network string `json:"network,omitempty"`
	Site    string `json:"site,omitempty"`
	Burner  string `json:"burner,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
	StopNow bool   `json:"stop_now,omitempty"`
}

type sidecarControlBurnerReply struct {
	Address      string `json:"address,omitempty"`
	Label        string `json:"label,omitempty"`
	EntryId      *Id    `json:"entry_id,omitempty"`
	CoverageCopy string `json:"coverage_copy,omitempty"`
	ApprovalId   *Id    `json:"approval_id,omitempty"`
	NoVaultEntry bool   `json:"no_vault_entry,omitempty"`
	// burner.rotate's
	PreviousAddress string `json:"previous_address,omitempty"`
	PreviousLabel   string `json:"previous_label,omitempty"`
	EndsMs          int64  `json:"ends_ms,omitempty"`
}

type sidecarControlBurnerItem struct {
	Label       string `json:"label"`
	State       string `json:"state"`
	Replying    bool   `json:"replying,omitempty"`
	CreatedMs   int64  `json:"created_ms"`
	Name        string `json:"name,omitempty"`
	Predecessor string `json:"predecessor,omitempty"`
	Successor   string `json:"successor,omitempty"`
	RotatedMs   int64  `json:"rotated_ms,omitempty"`
	EndsMs      int64  `json:"ends_ms,omitempty"`
}

type sidecarControlBurnerListReply struct {
	Burners []*sidecarControlBurnerItem `json:"burners"`
}

// mail.codes' params and reply, as cli's daemon_mail.go names them.
type sidecarControlMailCodesParams struct {
	Network string `json:"network,omitempty"`
	SinceMs int64  `json:"since_ms,omitempty"`
}

type sidecarControlMailCode struct {
	Code      string `json:"code"`
	Source    string `json:"source"`
	Address   string `json:"address,omitempty"`
	MessageId *Id    `json:"message_id,omitempty"`
	Month     uint32 `json:"month,omitempty"`
	TimeMs    int64  `json:"time_ms,omitempty"`
}

type sidecarControlMailCodesReply struct {
	Codes []*sidecarControlMailCode `json:"codes"`
}

// See sidecarMailBackend: burner.create, unconfirmed: the daemon's gate holds it for I-8, answered with the approval it
// waits on; a burner whose vault entry was not written comes with no_vault_entry. On a session of its own, as a send is and
// as each of burner's writes below, since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) createBurner(ctx context.Context, site string) (*sidecarMailBurnerCreated, error) {
	reply := &sidecarControlBurnerReply{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodBurnerCreate, &sidecarControlBurnerParams{Network: self.network(), Site: site}, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "make burners through its daemon")
	}
	if reply.ApprovalId != nil {
		return nil, &sidecar.ApprovalPendingError{ApprovalId: sidecar.Id(reply.ApprovalId.id)}
	}
	if reply.Address == "" {
		return nil, errSidecarMailNotLanded("make burners through its daemon (it answered no burner)")
	}
	return &sidecarMailBurnerCreated{
		address: reply.Address, label: reply.Label, entryId: reply.EntryId, coverageCopy: reply.CoverageCopy, noVaultEntry: reply.NoVaultEntry,
	}, nil
}

// See sidecarMailBackend: burner.burn, a Confirm method, sent confirmed: the bound call is the person's act in the
// app's UI.
func (self *sidecarMailRemoteBackend) burn(ctx context.Context, address string) error {
	params := &sidecarControlBurnerParams{Network: self.network(), Burner: address}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodBurnerBurn, params, true, &sidecarControlBurnerReply{}); err != nil {
		return sidecarMailRemoteErr(err, "burn burners through its daemon")
	}
	return nil
}

// See sidecarMailBackend: burner.pause, local, and a Confirm method: a paused address refuses the person's mail.
func (self *sidecarMailRemoteBackend) pauseBurner(ctx context.Context, address string, paused bool) error {
	params := &sidecarControlBurnerParams{Network: self.network(), Burner: address, Paused: paused}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodBurnerPause, params, true, &sidecarControlBurnerReply{}); err != nil {
		return sidecarMailRemoteErr(err, "pause burners through its daemon")
	}
	return nil
}

// See sidecarMailBackend: burner.ls.
func (self *sidecarMailRemoteBackend) burners(ctx context.Context) ([]*sidecarMailBurnerInfo, error) {
	reply := &sidecarControlBurnerListReply{}
	if err := self.remote.call(ctx, sidecarControlMethodBurnerList, &sidecarControlBurnerParams{Network: self.network()}, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list burners through its daemon")
	}
	burners := []*sidecarMailBurnerInfo{}
	for _, item := range reply.Burners {
		if item == nil || item.Label == "" {
			continue
		}
		burners = append(burners, &sidecarMailBurnerInfo{
			label: item.Label, state: item.State, replying: item.Replying, createdMillis: item.CreatedMs,
			name: item.Name, predecessor: item.Predecessor, successor: item.Successor, rotatedMillis: item.RotatedMs, endsMillis: item.EndsMs,
		})
	}
	return burners, nil
}

// See sidecarMailRotateBackend: burner.rotate, a Confirm method, since it ends an address. The daemon's gate may still
// hold it for I-8, answered with the approval it waits on.
func (self *sidecarMailRemoteBackend) rotateBurner(ctx context.Context, address string, stopNow bool) (*sidecarMailBurnerRotated, error) {
	reply := &sidecarControlBurnerReply{}
	params := &sidecarControlBurnerParams{Network: self.network(), Burner: address, StopNow: stopNow}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodBurnerRotate, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "rotate burners through its daemon")
	}
	if reply.ApprovalId != nil {
		return nil, &sidecar.ApprovalPendingError{ApprovalId: sidecar.Id(reply.ApprovalId.id)}
	}
	if reply.Address == "" || reply.Label == "" {
		return nil, errSidecarMailNotLanded("rotate burners through its daemon (it answered no address)")
	}
	return &sidecarMailBurnerRotated{
		address: reply.Address, label: reply.Label, previousAddress: reply.PreviousAddress, previousLabel: reply.PreviousLabel, endsMillis: reply.EndsMs,
	}, nil
}

// See sidecarMailBackend: mail.codes, without what a login makes.
func (self *sidecarMailRemoteBackend) mailedCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error) {
	codes, err := self.oneTimeCodes(ctx, since)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(codes, func(code *SidecarOneTimeCode) bool {
		return code.Source != sidecarOneTimeCodeSourceMail
	}), nil
}

// See sidecarMailBackend: mail.codes, a Confirm method, sent confirmed, as the vault's calls are. They are the codes
// mail brought: a login's own takes the computer's unlock (sidecar_mail_secret.go).
func (self *sidecarMailRemoteBackend) oneTimeCodes(ctx context.Context, since time.Time) ([]*SidecarOneTimeCode, error) {
	params := &sidecarControlMailCodesParams{Network: self.network()}
	if !since.IsZero() {
		params.SinceMs = since.UnixMilli()
	}
	reply := &sidecarControlMailCodesReply{}
	if err := self.remote.call(ctx, sidecarControlMethodMailCodes, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read one-time codes through its daemon")
	}
	codes := []*SidecarOneTimeCode{}
	for _, code := range reply.Codes {
		if code == nil || code.Code == "" {
			continue
		}
		codes = append(codes, &SidecarOneTimeCode{
			Code: code.Code, Source: sidecarOneTimeCodeSourceOf(code.Source), Address: code.Address,
			MessageId: code.MessageId, Month: int32(code.Month), TimeMillis: code.TimeMs,
		})
	}
	return codes, nil
}
