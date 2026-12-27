//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_core_values.go -- the core's values as the bound ones, for each build
// that has a core in its own process.

import (
	"errors"
	"fmt"
	"time"

	"github.com/urnetwork/sidecar"
)

// The storage's status, with the counts that a remote and a js listener have too.
func sidecarStorageStatusOf(state *sidecar.SidecarStorageState) *SidecarStorageStatus {
	if state == nil {
		return nil
	}
	storage := &sidecarControlEventStorage{
		Mode:            state.ShownMode(),
		Holder:          state.Holder,
		HolderId:        sidecarIdOf(state.HolderId),
		HolderThis:      state.HolderThis,
		HolderEnclave:   state.HolderEnclave,
		HolderProvider:  state.HolderProvider,
		HolderEndMs:     sidecarMillisOf(state.HolderEnd),
		HolderCloud:     state.HolderCloud,
		HolderAccount:   state.HolderAccount,
		GraceKind:       state.GraceKind,
		GraceReason:     state.GraceReason,
		GraceEndMs:      sidecarMillisOf(state.GraceEnd),
		GraceWarningMs:  sidecarMillisOf(state.GraceWarning),
		Clearable:       state.Clearable,
		Backup:          state.Backup,
		BackupRecovery:  state.BackupRecovery,
		StoreBytes:      state.StoreBytes,
		CapBytes:        state.CapBytes,
		DiskBytes:       state.DiskBytes,
		FreeBytes:       state.FreeBytes,
		Full:            state.Full,
		Format2:         state.Format2,
		Format2Purge:    state.Format2Purge,
		Format2Drop:     state.Format2Drop,
		CacheBytes:      state.CacheBytes,
		CacheCapBytes:   state.CacheCapBytes,
		Queued:          state.Queued,
		QueueWaits:      string(state.QueueWaits),
		Conflicts:       state.Conflicts,
		Left:            state.Left,
		Refused:         state.Refused,
		RefusedRepo:     state.RefusedRepo,
		RefusedPath:     state.RefusedPath,
		RefusedCode:     state.RefusedCode,
		MovingRepo:      state.MovingRepo,
		MovingWait:      state.MovingWait,
		ImportExportMs:  sidecarMillisOf(state.ImportExport),
		ImportKept:      state.ImportKept,
		ImportUnkept:    state.ImportUnkept,
		NotOpen:         state.NotOpen,
		HolderReachable: state.HolderReachable,
		HolderRestored:  state.HolderRestored,
		HolderUnasked:   state.HolderUnasked,
		MigrationBytes:  state.MigrationBytes,
		Migrations:      state.Migrations,
		Migration:       state.Migration,
		Paired:          state.Paired,
		PairingPending:  state.PairingPending,
		Switching:       state.Switching,
		SwitchingWaits:  state.SwitchingWaits,
		FinishingWrites: state.FinishingWrites,
		HostedBytes:     state.HostedBytes,
		IncludedBytes:   state.IncludedBytes,
		CanMoveToHosted: state.CanMoveToHosted,
		CanMoveHome:     state.CanMoveHome,
		MoveVersion:     state.MoveVersion,
		Apart:           state.Apart,
		JoinStage:       string(state.JoinStage),
		JoinHolder:      state.JoinHolder,
		JoinHolderKind:  state.JoinHolderKind,
		JoinOpens:       state.JoinOpens,
		JoinStays:       state.JoinStays,
		CopiesOffered:   state.CopiesOffered,
		Copies:          state.Copies,
		Restored:        state.Restored,
	}
	if !state.RestoredExport.IsZero() {
		storage.RestoredMs = state.RestoredExport.UnixMilli()
	}
	if end := state.PlanEnd; end != nil {
		storage.PlanEnd = &sidecarControlPlanEnd{State: end.State, EndTime: end.EndTime, DeleteTime: end.DeleteTime, Chosen: end.Chosen, ByteCount: end.ByteCount}
	}
	return storage.boundStatus()
}

// The bound id of a core id, nil for nil.
func sidecarIdOf(id *sidecar.Id) *Id {
	if id == nil {
		return nil
	}
	return newId([16]byte(*id))
}

// Unix milliseconds, 0 for the zero time.
func sidecarMillisOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// A copy, nil for none.
func sidecarBytesOf(value []byte) []byte {
	if len(value) == 0 {
		return nil
	}
	return append([]byte{}, value...)
}

// The bound event of a core event.
func newSidecarEventOf(event *sidecar.SidecarEvent) *SidecarEvent {
	bound := &SidecarEvent{
		Kind:                string(event.Kind),
		Generation:          event.Generation,
		State:               string(event.State),
		Reason:              string(event.Reason),
		IdleLocked:          event.IdleLocked,
		GroupId:             sidecarIdOf(event.GroupId),
		SidecarId:           sidecarIdOf(event.SidecarId),
		RepoId:              sidecarIdOf(event.RepoId),
		RefId:               sidecarIdOf(event.RefId),
		Path:                event.Path,
		DropId:              sidecarIdOf(event.DropId),
		DropState:           string(event.DropState),
		NotBeforeMillis:     sidecarMillisOf(event.NotBefore),
		SearchAlarm:         string(event.SearchAlarm),
		RequestId:           sidecarIdOf(event.RequestId),
		Outcome:             event.Outcome,
		SendId:              sidecarIdOf(event.SendId),
		ApprovalId:          sidecarIdOf(event.ApprovalId),
		HeadAlarm:           string(event.HeadAlarm),
		FirstEvidence:       sidecarBytesOf(event.Evidence[0]),
		SecondEvidence:      sidecarBytesOf(event.Evidence[1]),
		EvsAlarm:            string(event.EvsAlarm),
		EvsAlarmDetail:      string(event.EvsAlarmDetail),
		Version:             int64(event.Version),
		PushId:              sidecarIdOf(event.PushId),
		Count:               int64(event.Count),
		VerifiedSinceMillis: sidecarMillisOf(event.VerifiedSince),
		RecordAlarm:         string(event.RecordAlarm),
		BridgeAlarm:         string(event.BridgeAlarm),
		DnsAlarm:            string(event.DnsAlarm),
		CtAlarm:             string(event.CtAlarm),
		MailReceiverAlarm:   string(event.MailReceiverAlarm),
		AuthFeatures:        event.AuthFeatures.String(),
		DisclosureId:        event.DisclosureId,
		Storage:             sidecarStorageStatusOf(event.Storage),
	}
	if erasure := event.Erasure; erasure != nil {
		bound.Erasure = sidecarErasureOf(erasure)
	}
	return bound
}

// The bound erasure of the core's.
func sidecarErasureOf(erasure *sidecar.SidecarErasure) *SidecarErasure {
	bound := &SidecarErasure{
		ErasureId:       newId([16]byte(erasure.ErasureId)),
		State:           erasure.State,
		ObjectsLeft:     erasure.ObjectsLeft,
		BytesLeft:       erasure.BytesLeft,
		UnreachedMillis: sidecarMillisOf(erasure.Unreached),
		NextTryMillis:   sidecarMillisOf(erasure.NextTry),
		FinishMillis:    sidecarMillisOf(erasure.Finish),
		Path:            erasure.Path,
		ErasedAtMillis:  sidecarMillisOf(erasure.ErasedAt),
		HoldersKnown:    erasure.HoldersKnown,
	}
	if erasure.EraserSidecarId != (sidecar.Id{}) {
		bound.EraserSidecarId = newId([16]byte(erasure.EraserSidecarId))
	}
	if 0 < len(erasure.Holders) {
		bound.Holders = sidecarErasureHoldersOf(erasure.Holders)
	}
	return bound
}

// The bound holders of the core's.
func sidecarErasureHoldersOf(holders []*sidecar.SidecarErasureHolder) *SidecarErasureHolderList {
	list := NewSidecarErasureHolderList()
	for _, holder := range holders {
		list.Add(&SidecarErasureHolder{
			SidecarId:      newId([16]byte(holder.SidecarId)),
			MemberId:       sidecarIdOf(holder.MemberId),
			LastSyncMillis: sidecarMillisOf(holder.LastSync),
			Removed:        holder.Removed,
		})
	}
	return list
}

// The prefix of a result's Value while an outward action waits for a decision, before the approval's id (§18.5's
// gate). A format value: apps read it.
const sidecarApprovalPendingPrefix = "approval_pending:"

// The id of a refused enrollment: the sidecar here is another member's of the network than the sign-in's. Trying again
// changes nothing.
const SidecarErrorOtherMember = "other_member"

// The id of a refused enrollment: the network is a Team that isn't paid for yet, and this would be its first device.
// Nothing is set up, and trying again once the Team plan is bought works.
const SidecarErrorTeamUnpaid = sidecar.SidecarApiCodeTeamUnpaid

// The id of an enrollment refused because a URnetwork app or browser extension on this computer keeps the account's
// sign-in where other programs read it. The message says which, and to update it. Trying again then works.
const SidecarErrorHostStore = sidecar.SidecarHostCredentialStoreRefused

// The code of an outward action that the network's approval gate refused is this and the reason, one of the core's
// SidecarRefusal* values: action_denied where a person said no, action_expired, action_spent, action_cancelled,
// action_policy where the network doesn't allow it here, action_not_ready where this device can't ask yet and trying
// again helps, and action_refused for anything else. Nothing was done.
const SidecarErrorActionPrefix = "action_"

const (
	SidecarErrorActionDenied   = SidecarErrorActionPrefix + sidecar.SidecarRefusalDenied
	SidecarErrorActionExpired  = SidecarErrorActionPrefix + sidecar.SidecarRefusalExpired
	SidecarErrorActionPolicy   = SidecarErrorActionPrefix + sidecar.SidecarRefusalPolicy
	SidecarErrorActionNotReady = SidecarErrorActionPrefix + sidecar.SidecarRefusalNotReady
	SidecarErrorActionRefused  = SidecarErrorActionPrefix + sidecar.SidecarRefusalRefused
)

// Whether err is that refusal, from the core in this process or over the daemon.
func sidecarHostStoreRefused(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrSidecarHostCredentialStore) ||
		errors.As(err, &refusal) && refusal.Reason == sidecar.SidecarHostCredentialStoreRefused
}

// A call's result from what the core answered: value on success; approval_pending:<id> when the core's gate
// (Sidecar.Authorize) holds the action for a person, so no wrapper adds a second check; a refusal's code where it
// has one. A pending action is not Ok: it has not happened.
func sidecarResultOf(value string, err error) *SidecarResult {
	if err == nil {
		return &SidecarResult{Ok: true, Value: value}
	}
	var pending *sidecar.ApprovalPendingError
	if errors.As(err, &pending) {
		return &SidecarResult{
			Value:   sidecarApprovalPendingPrefix + pending.ApprovalId.String(),
			Message: fmt.Sprintf("approval %s is pending", pending.ApprovalId),
		}
	}
	var revokeErr *sidecar.DeviceRevokeError
	if errors.As(err, &revokeErr) {
		return &SidecarResult{Code: revokeErr.Code, Message: revokeErr.Error()}
	}
	if errors.Is(err, sidecar.ErrSidecarOtherMember) {
		return &SidecarResult{Code: SidecarErrorOtherMember, Message: err.Error()}
	}
	if sidecar.SidecarTeamUnpaid(err) || errors.Is(err, errSidecarRemotePairTeamUnpaid) {
		return &SidecarResult{Code: SidecarErrorTeamUnpaid, Message: err.Error()}
	}
	if sidecarHostStoreRefused(err) {
		return &SidecarResult{Code: SidecarErrorHostStore, Message: err.Error()}
	}
	var mintRefusal *sidecarChildMintRefusal
	if errors.As(err, &mintRefusal) {
		return &SidecarResult{Code: mintRefusal.code, Message: mintRefusal.message}
	}
	if errors.Is(err, errSidecarRemoteNoMethod) {
		return &SidecarResult{Code: SidecarErrorUnsupported, Message: "the ur daemon this app uses does not do this yet: update it"}
	}
	if refusal := sidecar.SidecarRefusalIdOf(err); refusal != "" {
		return &SidecarResult{Code: SidecarErrorActionPrefix + refusal, Message: err.Error()}
	}
	return &SidecarResult{Message: err.Error()}
}

// An API refusal, including the stable code an app uses to distinguish it.
type sidecarChildMintRefusal struct {
	code    string
	message string
	// the limit it met, nil where the server names none
	limit *sidecar.QuotaRefusal
}

func (self *sidecarChildMintRefusal) Error() string {
	return self.message
}
