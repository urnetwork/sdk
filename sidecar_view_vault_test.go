//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The core's errors, as a read of this device's own meets them and as a daemon answers them.
func testVaultWaitingErrors() map[string][]error {
	refusal := func(reason string) error {
		return newSidecarControlError(&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "refused", Data: &sidecar.DaemonRpcErrorData{Reason: reason}})
	}
	return map[string][]error{
		SidecarVaultNotReady: {
			fmt.Errorf("list: %w", errors.Join(sidecar.ErrRecordVaultNotReady, sidecar.ErrProgramVaultUnavailable)),
			refusal(sidecar.RecordVaultWaitingNotReady),
		},
		SidecarVaultOtherDevice: {
			fmt.Errorf("list: %w", errors.Join(sidecar.ErrRecordVaultOtherDevice, sidecar.ErrThreadVaultUnavailable)),
			refusal(sidecar.RecordVaultWaitingOtherDevice),
		},
		SidecarVaultKeyWaiting: {
			fmt.Errorf("list: %w", errors.Join(sidecar.ErrRecordVaultKeyWaiting, sidecar.ErrGkmUnavailable, sidecar.ErrGkmKeyMissing)),
			refusal(sidecar.RecordVaultWaitingKey),
		},
		SidecarVaultKeyNoDevice: {
			fmt.Errorf("list: %w", errors.Join(sidecar.ErrRecordVaultKeyNoDevice, sidecar.ErrGkmUnavailable, sidecar.ErrGkmKeyMissing)),
			refusal(sidecar.RecordVaultWaitingKeyNoDevice),
		},
		// what the change of stores comes of goes on being said beside it, a vault's reason too
		SidecarStorageSwitching: {
			fmt.Errorf("list: %w", errors.Join(&sidecar.StorageSwitchingError{}, sidecar.ErrStorageStoreUnreachable)),
			errors.Join(&sidecar.StorageSwitchingError{}, sidecar.ErrRecordVaultNotReady, sidecar.ErrHarnessConfigNoVault),
			refusal(sidecar.StorageSwitching),
		},
		SidecarStorageSwitchingWaits: {
			errors.Join(&sidecar.StorageSwitchingError{Waits: true}, sidecar.ErrProgramVaultUnavailable),
			refusal(sidecar.StorageSwitchingWaits),
		},
	}
}

// While the storage waits for a device, a read and a review name it, on one line, by what the Sidecar holds. Without its
// name the reason stands alone, and no other reason names one. The first error stays in what is told.
func TestStorageThatMovesNamesTheDeviceItWaitsFor(t *testing.T) {
	holderId, strangerId := sidecar.NewId(), sidecar.NewId()
	ctx := withSidecarStorageFailure(t.Context(), nil, func(deviceId string) string {
		return map[string]string{holderId.String(): "Studio\nMac"}[deviceId]
	})
	refusal := func(reason string, holderId *sidecar.Id) error {
		return newSidecarControlError(&sidecar.DaemonRpcError{
			Code: sidecar.DaemonRpcFailed, Message: "refused", Data: &sidecar.DaemonRpcErrorData{Reason: reason, HolderId: holderId},
		})
	}
	for _, check := range []struct {
		err  error
		id   string
		name string
	}{
		{err: &sidecar.StorageSwitchingError{Waits: true, HolderId: &holderId}, id: SidecarStorageSwitchingWaits, name: "Studio Mac"},
		{err: refusal(sidecar.StorageSwitchingWaits, &holderId), id: SidecarStorageSwitchingWaits, name: "Studio Mac"},
		{err: &sidecar.StorageSwitchingError{Waits: true, HolderId: &strangerId}, id: SidecarStorageSwitchingWaits},
		{err: refusal(sidecar.StorageSwitchingWaits, &strangerId), id: SidecarStorageSwitchingWaits},
		{err: refusal(sidecar.StorageSwitchingWaits, nil), id: SidecarStorageSwitchingWaits},
		{err: &sidecar.StorageSwitchingError{HolderId: &holderId}, id: SidecarStorageSwitching},
		{err: refusal(sidecar.StorageSwitching, &holderId), id: SidecarStorageSwitching},
		{err: refusal(sidecar.RecordVaultWaitingKey, &holderId), id: SidecarVaultKeyWaiting},
	} {
		// also where a source says that there is none
		for _, failure := range []error{check.err, &sidecarReadError{state: SidecarReadUnavailable, id: "other", cause: check.err}} {
			_, err := sidecarViewCall(ctx, func(ctx context.Context) (bool, error) { return false, failure })
			connect.AssertEqual(t, true, errors.Is(err, failure) && errors.Is(err, check.err))
			read := sidecarRead{}
			connect.AssertEqual(t, false, read.fail(err, time.Time{}))
			connect.AssertEqual(t, SidecarReadState{
				State: SidecarReadFailed, Stale: SidecarStaleNone, CanRetry: true, ErrorId: check.id, ErrorDeviceName: check.name,
			}, *read.snapshot())
			read.begin(true)
			connect.AssertEqual(t, []string{"", ""}, []string{read.snapshot().ErrorId, read.snapshot().ErrorDeviceName})
			connect.AssertEqual(t, check.id, sidecarReviewProblem(err, SidecarReviewProblemActFailed))
			connect.AssertEqual(t, check.id, sidecarErrorIdOf(err))
			connect.AssertEqual(t, check.name, sidecarStorageDeviceName(err))
		}
	}
}

// A send whose answer was lost may have arrived. No reason stands in its place, which would read as if nothing had
// happened.
func TestSendWithoutAnAnswerSaysNoReason(t *testing.T) {
	lost := &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcTimeout, Message: "the call timed out"}
	ctx := withSidecarStorageFailure(t.Context(), nil, nil)
	for _, failure := range []error{
		context.DeadlineExceeded, context.Canceled, errSidecarRemoteClosed, newSidecarControlError(lost),
		fmt.Errorf("%w: %w", sidecar.ErrBridgeFileUncertain, sidecar.ErrRecordVaultNotReady),
		fmt.Errorf("%w: %w", sidecar.ErrEvsGitOutcomePending, sidecar.ErrRecordVaultKeyWaiting),
	} {
		_, err := sidecarViewCall(ctx, func(ctx context.Context) (bool, error) { return false, failure })
		connect.AssertEqual(t, SidecarReviewProblemActFailed, sidecarReviewProblem(err, SidecarReviewProblemActFailed))
	}
}

// Every controller opened with a Sidecar is told what a failure comes of, and gets the failure back as it was where
// nothing moves.
func TestSidecarTellsWhatAFailureComesOf(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	for _, ctx := range []context.Context{local.ctx, local.Support().ctx()} {
		_, ok := ctx.Value(sidecarViewFailureKey{}).(func(err error) error)
		connect.AssertEqual(t, true, ok)
		for _, failure := range []error{errors.New("another"), sidecar.ErrProgramVaultUnavailable} {
			_, err := sidecarViewCall(ctx, func(ctx context.Context) (bool, error) { return false, failure })
			connect.AssertEqual(t, true, err == failure)
		}
	}
}

// While the vault can't be used yet a read says which device is needed, and can be asked again. Nothing that is shown goes.
func TestReadSaysThatTheVaultIsNotMadeYet(t *testing.T) {
	for id, errs := range testVaultWaitingErrors() {
		for _, err := range errs {
			read := sidecarRead{}
			connect.AssertEqual(t, false, read.fail(err, time.Time{}))
			connect.AssertEqual(t, SidecarReadState{State: SidecarReadFailed, Stale: SidecarStaleNone, CanRetry: true, ErrorId: id}, *read.snapshot())
			connect.AssertEqual(t, id, sidecarErrorIdOf(err))

			read.answer(false)
			read.fail(err, time.UnixMilli(1))
			connect.AssertEqual(t, SidecarReadState{State: SidecarReadContent, Stale: SidecarStaleRefreshFailed, CanRetry: true, UpdatedAtMillis: 1, ErrorId: id}, *read.snapshot())

			read.answer(false)
			connect.AssertEqual(t, "", read.snapshot().ErrorId)
		}
	}
}

// Every other failure keeps the state and the id it had: a vault that refuses this device, a daemon's refusal with no
// reason or one this version doesn't know, and no daemon at all.
func TestReadOfOtherFailuresNamesNoVault(t *testing.T) {
	for _, err := range []error{
		sidecar.ErrProgramVaultUnavailable,
		// the key server wasn't reached, which no device of theirs mends
		sidecar.ErrGkmUnavailable,
		errors.New("your private storage is still being set up"),
		&sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrRecordVaultNotReady.Error()},
		&sidecarControlError{Code: sidecar.DaemonRpcFailed, Reason: "vault_elsewhere"},
		errSidecarRemoteOffline,
	} {
		read := sidecarRead{}
		read.fail(err, time.Time{})
		connect.AssertEqual(t, []string{SidecarReadFailed, ""}, []string{read.snapshot().State, read.snapshot().ErrorId})
	}
	read := sidecarRead{}
	read.fail(&sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}, time.Time{})
	connect.AssertEqual(t, []string{SidecarReadUnavailable, SidecarViewNotReady}, []string{read.snapshot().State, read.snapshot().ErrorId})
}

// A review or an act that has nowhere to keep what it makes says so too, and not that what was entered is wrong.
func TestReviewSaysThatTheVaultIsNotMadeYet(t *testing.T) {
	for id, errs := range testVaultWaitingErrors() {
		for _, err := range errs {
			connect.AssertEqual(t, id, sidecarReviewProblem(err, SidecarReviewProblemRefused))
			connect.AssertEqual(t, id, sidecarReviewProblem(err, SidecarReviewProblemActFailed))
		}
	}
	connect.AssertEqual(t, SidecarReviewProblemOffline, sidecarReviewProblem(errSidecarRemoteOffline, SidecarReviewProblemRefused))
	connect.AssertEqual(t, SidecarReviewProblemRefused, sidecarReviewProblem(
		&sidecarReadError{id: "refused", cause: errSidecarRemoteOffline}, SidecarReviewProblemRefused))
	connect.AssertEqual(t, SidecarReviewProblemNotAllowed, sidecarReviewProblem(
		&sidecarReadError{state: SidecarReadNotAllowed, cause: sidecar.ErrRecordVaultNotReady}, SidecarReviewProblemRefused))
}

// A Sidecar's views have both from its ctx: the keychain they open again, and what tells why the storage fails.
func TestSidecarsContextHasTheKeychainAndTheStoragesReason(t *testing.T) {
	owner := newTestSidecarWorld(t).open(t)
	if sidecarViewUserOf(owner.ctx) == nil {
		t.Error("no keychain is in the Sidecar's ctx")
	}
	if tells, _ := owner.ctx.Value(sidecarViewFailureKey{}).(func(err error) error); tells == nil {
		t.Error("nothing in the Sidecar's ctx tells why the storage fails")
	}
}

// A decision that the vault or the storage can't take now says what it waits for, by what the call's Sidecar tells too.
// The page's own refusals stay what they are, and a lost answer names nothing: the decision may stand.
func TestSidecarApprovalAnswerNamesWhatTheVaultWaitsFor(t *testing.T) {
	refusal := func(reason string) error {
		return newSidecarControlError(&sidecar.DaemonRpcError{
			Code: sidecar.DaemonRpcFailed, Message: "refused", Data: &sidecar.DaemonRpcErrorData{Reason: reason},
		})
	}
	telling := context.WithValue(t.Context(), sidecarViewFailureKey{}, func(err error) error {
		return errors.Join(err, &sidecar.StorageSwitchingError{})
	})
	for _, check := range []struct {
		ctx       context.Context
		err       error
		outcomeId string
		reasonId  string
	}{
		{t.Context(), fmt.Errorf("decide: %w", &sidecar.StorageSwitchingError{}), SidecarApprovalsOutcomeRefused, SidecarStorageSwitching},
		{t.Context(), refusal(sidecar.StorageSwitchingWaits), SidecarApprovalsOutcomeRefused, SidecarStorageSwitchingWaits},
		{telling, sidecar.ErrSidecarActNoAuthority, SidecarApprovalsOutcomeRefused, SidecarStorageSwitching},
		{telling, errSidecarApprovalDecided, SidecarApprovalsOutcomeChanged, ""},
		{telling, errSidecarPresenceRefused, SidecarApprovalsOutcomePresence, ""},
		{telling, sidecar.ErrSidecarApprovalAuthority, SidecarApprovalsOutcomeNotHere, ""},
		{t.Context(), context.DeadlineExceeded, SidecarApprovalsOutcomeUnknown, ""},
		{t.Context(), errSidecarRemoteClosed, SidecarApprovalsOutcomeUnknown, ""},
	} {
		answer := sidecarApprovalAnswerOf(sidecarApprovalsResultIn(check.ctx, "", check.err))
		if answer.outcomeId != check.outcomeId || answer.reasonId != check.reasonId {
			t.Errorf("%v: %+v", check.err, answer)
		}
	}
}
