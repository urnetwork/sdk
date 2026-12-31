//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The functions of this package that make a screen's error of another. Each keeps what says that a vault or a storage
// can't be used now, as its cause or as it is, or the screen would say another thing of it: that there is none, that the
// person may not see it, or no more than that it failed. One that is in none of the lists fails, so that whoever writes
// it decides.
//
// It is no complete check. It sees the package's functions that take an error and answer an error alone. A method, a
// function that answers a value and an error, and an error made in the middle of another function are for whoever writes
// or reads them.
func TestAScreensErrorKeepsWhatItWasMadeOf(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	core := local.Core()
	// the way to a device that answers nothing
	silent := &sidecarHarnessCaller{call: func(context.Context, *sidecarManagedHarness, string, any) (*sidecar.HarnessRemoteReply, error) {
		return nil, sidecar.ErrRemoteHarnessUnavailable
	}}
	keeping := map[string]func(err error) error{
		"sidecarAgentInstructionsCoreError":  sidecarAgentInstructionsCoreError,
		"sidecarAgentInstructionsWriteError": func(err error) error { return sidecarAgentInstructionsWriteError(err, true) },
		"sidecarAgentSettingsReadError":      sidecarAgentSettingsReadError,
		"sidecarAgentSettingsWriteError":     sidecarAgentSettingsWriteError,
		"sidecarAgentsReadError":             sidecarAgentsReadError,
		"sidecarAppUnlockRefusalOf":          sidecarAppUnlockRefusalOf,
		"sidecarAttachedReadError":           sidecarAttachedReadError,
		"sidecarAttachedWriteError":          func(err error) error { return sidecarAttachedWriteError(err, true) },
		"sidecarBotWriteError": func(err error) error {
			return sidecarBotWriteError(&SidecarHarness{harness: &sidecar.Harness{}}, err)
		},
		"sidecarBridgePageError":              sidecarBridgePageError,
		"sidecarCalendarOfferErrorOf":         sidecarCalendarOfferErrorOf,
		"sidecarCalendarRefusedOf":            sidecarCalendarRefusedOf,
		"sidecarCloudReadErr":                 sidecarCloudReadErr,
		"sidecarCloudRefusalOf":               sidecarCloudRefusalOf,
		"sidecarComputeErrorOf":               sidecarComputeErrorOf,
		"sidecarConnectedAppsChangeError":     func(err error) error { return sidecarConnectedAppsChangeError("", err) },
		"sidecarConnectionsReadErr":           sidecarConnectionsReadErr,
		"sidecarDaemonSignOutErr":             sidecarDaemonSignOutErr,
		"sidecarDirectLinksReadError":         sidecarDirectLinksReadError,
		"sidecarDisclosureAckError":           sidecarDisclosureAckError,
		"sidecarGoAppsActErrorOf":             sidecarGoAppsActErrorOf,
		"sidecarGoAppsReadErrorOf":            sidecarGoAppsReadErrorOf,
		"sidecarHarnessLinkError":             sidecarHarnessLinkError,
		"sidecarOldVersionsReadError":         sidecarOldVersionsReadError,
		"sidecarStorageRepositoriesReadError": func(err error) error { return sidecarStorageRepositoriesReadError(nil, err) },
		"sidecarHarnessMemoryError":           sidecarHarnessMemoryError,
		"sidecarHarnessWorkError":             sidecarHarnessWorkError,
		"sidecarKeysLostDaemonErr":            sidecarKeysLostDaemonErr,
		"sidecarLeftOpenReadError":            sidecarLeftOpenReadError,
		"sidecarLettingInErrOf":               sidecarLettingInErrOf,
		"sidecarEnclaveRefusalOf":             sidecarEnclaveRefusalOf,
		"sidecarFileLinkEnded":                sidecarFileLinkEnded,
		"sidecarFixedError":                   func(err error) error { return sidecarFixedError(errSidecarOtherDeviceUnavailable, err) },
		"sidecarMailReadErrorOf":              sidecarMailReadErrorOf,
		"sidecarMailReadErrorOfCode":          func(err error) error { return sidecarMailReadErrorOfCode("MAIL_FAILED", err) },
		"sidecarMailRefusalOf":                sidecarMailRefusalOf,
		"sidecarMailTeamReadErrorOf":          sidecarMailTeamReadErrorOf,
		"sidecarMailTeamRefusalOf":            sidecarMailTeamRefusalOf,
		"sidecarMailNotDone":                  sidecarMailNotDone,
		"sidecarMailPartError":                func(err error) error { return sidecarMailPartError(local.ctx, err) },
		"sidecarMailRemoteErr":                func(err error) error { return sidecarMailRemoteErr(err, "list") },
		"sidecarMailStoreError":               sidecarMailStoreError,
		"sidecarNetworkShareFiled":            func(err error) error { return sidecarNetworkShareFiled(nil, err) },
		"sidecarPersonalPlanActError":         sidecarPersonalPlanActError,
		"sidecarPersonalPlansReadError":       sidecarPersonalPlansReadError,
		"sidecarPlanControlError":             sidecarPlanControlError,
		"sidecarPresenceKeyRemoteErrOf":       sidecarPresenceKeyRemoteErrOf,
		"sidecarProgramRunError": func(err error) error {
			// what a daemon refused, else this device's own core's answer: a link that broke is neither
			var refusal *sidecarControlError
			return sidecarProgramRunError(err, errors.As(err, &refusal))
		},
		"sidecarProgramsActed":             sidecarProgramsActed,
		"sidecarProgramsReadError":         sidecarProgramsReadError,
		"sidecarProviderKeyActError":       sidecarProviderKeyActError,
		"sidecarProviderKeyDraftError":     sidecarProviderKeyDraftError,
		"sidecarProviderKeysReadError":     sidecarProviderKeysReadError,
		"sidecarPublishNameHereError":      sidecarPublishNameHereError,
		"sidecarPublishNameUnavailable":    func(err error) error { return sidecarPublishNameUnavailable("", err) },
		"sidecarRecordEraseRemoteError":    sidecarRecordEraseRemoteError,
		"sidecarRecoveryDaemonErr":         sidecarRecoveryDaemonErr,
		"sidecarRemoteError":               sidecarRemoteError,
		"sidecarRemoteKnown":               func(err error) error { return sidecarRemoteKnown(err, sidecar.ErrThreadVaultUnavailable) },
		"sidecarRemoteReviewError":         sidecarRemoteReviewError,
		"sidecarRepositoryFoldersActError": func(err error) error { return sidecarRepositoryFoldersActError(err, true) },
		"sidecarSecretReadError":           sidecarSecretReadError,
		"sidecarSessionContinueRefusal":    sidecarSessionContinueRefusal,
		"sidecarSessionEndedErr":           func(err error) error { return sidecarSessionEndedErr(nil, err) },
		"sidecarSessionErrorOf":            sidecarSessionErrorOf,
		"sidecarSetUpAppFailure":           sidecarSetUpAppFailure,
		"sidecarSignOutError":              sidecarSignOutError,
		"sidecarSkillLibraryActErrorOf":    sidecarSkillLibraryActErrorOf,
		"sidecarSkillLibraryDaemonError":   sidecarSkillLibraryDaemonError,
		"sidecarStorageLocalErr":           sidecarStorageLocalErr,
		"sidecarStorageLocalErrLeft":       sidecarStorageLocalErrLeft,
		"sidecarStoragePairingErr":         sidecarStoragePairingErr,
		"sidecarStorageServedError":        sidecarStorageServedError,
		"sidecarSupportReadError":          sidecarSupportReadError,
		"sidecarTakeoutReadErrorOf":        sidecarTakeoutReadErrorOf,
		"sidecarTakeoutRefusalOf":          sidecarTakeoutRefusalOf,
		"sidecarTeamAccessError":           sidecarTeamAccessError,
		"sidecarTeamAgentActError":         func(err error) error { return sidecarTeamAgentActError(err, true) },
		"sidecarTeamAskError":              func(err error) error { return sidecarTeamAskError(err, SidecarTeamErrorUnknown) },
		"sidecarTeamGroupsError":           sidecarTeamGroupsError,
		"sidecarTeamGroupsSignError":       sidecarTeamGroupsSignError,
		"sidecarTeamKeyUnlockErr":          sidecarTeamKeyUnlockErr,
		"sidecarTeamProjectActError":       func(err error) error { return sidecarTeamProjectActError(err, true) },
		"sidecarTeamRemoteApprovalErr":     func(err error) error { return sidecarTeamRemoteApprovalErr(err, "what the daemon says beside it") },
		"sidecarTeamRemoteMemberErr":       sidecarTeamRemoteMemberErr,
		"sidecarTeamRoleError":             sidecarTeamRoleError,
		"sidecarTeamRolesOnError":          sidecarTeamRolesOnError,
		"sidecarTeamRulesError":            sidecarTeamRulesError,
		"sidecarTeamRulesSaveError":        sidecarTeamRulesSaveError,
		"sidecarTeamSignError":             sidecarTeamSignError,
		"sidecarThreadLocalError":          func(err error) error { return sidecarThreadLocalError(core, err) },
		"sidecarTlsSignInThereFailed":      func(err error) error { return sidecarTlsSignInThereFailed(t.Context(), silent, "", err) },
		"sidecarTuningError":               sidecarTuningError,
		"sidecarTuningThereError":          func(err error) error { return sidecarTuningThereError(err, func() string { return "" }) },
		"sidecarViewFailureOf":             func(err error) error { return sidecarViewFailureOf(local.ctx, err) },
	}
	const server = "the server failed, and no store of the person's"
	others := map[string]string{
		"sidecarComputeApiActError":    server,
		"sidecarComputeApiReadError":   server,
		"sidecarComputeBarReadError":   server,
		"sidecarComputeCreditsError":   server,
		"sidecarComputePaygoError":     server,
		"sidecarComputePlansActError":  server,
		"sidecarComputePlansReadError": server,
		"sidecarComputeReadJson":       server,
		"sidecarComputeRefundError":    server,
		"sidecarTeamAnswerOf":          server,
		"sidecarTeamDeletionError":     server,
		"sidecarTeamJoinError":         server,
		"sidecarTeamReadError":         server,
		"sidecarTeamRefuseError":       server,
		"sidecarTeamWaitsError":        server,
		"sidecarTeamWriteError":        server,
		"sidecarMailNotStarted":        "it says that nothing was sent to the daemon, and what a daemon answered stays as it is",
		"sidecarStorageFailureOfCore":  "it is what tells",
		"sidecarComputeTierRefusal":    "nil for any error but the two refusals of a tier, and what asked goes on with its own",
		"sidecarTeamSeatsError":        "nil for any error but the refusal of a paid seat, and what asked goes on with its own",
		"linuxServiceRootError":        "the system's installer failed, and no store of the person's",
		"sidecarAppUnlockErrOf":        "the system's own prompt failed, and no store of the person's",
		"sidecarComputeRoomRefusal":    "nil for any error but the two refusals of a start's room, and what asked goes on with its own",
		"sidecarSshRefusal":            "a refused review says no more than that it was refused, and nothing of a paired host's is passed on",
		"sidecarSshUnlockRefusal":      "it says why the person's computer stayed locked, and nothing else of a paired host's is passed on",
	}

	fileSet, files := testSidecarSources(t)
	leg := build.Default
	for name, file := range files {
		if built, err := leg.MatchFile(".", name); err != nil || !built {
			continue
		}
		for _, declared := range file.Decls {
			function, ok := declared.(*ast.FuncDecl)
			if !ok || function.Recv != nil || !testMakesAnErrorOfAnother(function.Type) {
				continue
			}
			if keeping[function.Name.Name] == nil && others[function.Name.Name] == "" {
				t.Errorf("%s: %s makes an error of another. Keep it as the cause and put the function in this test's list", fileSet.Position(function.Pos()), function.Name.Name)
			}
		}
	}

	// what these two answer for an error of their own
	for _, one := range []struct {
		name string
		of   error
		id   string
	}{
		{name: "sidecarSkillLibraryActErrorOf", of: sidecar.ErrSkillsUnavailable, id: SidecarViewNotBuilt},
		{name: "sidecarSkillLibraryDaemonError", of: errSidecarRemoteNoMethod, id: SidecarViewUpdateRequired},
		{name: "sidecarSkillLibraryDaemonError", of: sidecar.ErrSkillsPersonOnly, id: SidecarSkillLibraryErrorNotAllowed},
	} {
		var readError *sidecarReadError
		if err := keeping[one.name](one.of); !errors.Is(err, one.of) || !errors.As(err, &readError) || readError.id != one.id {
			t.Errorf("%s makes %v of %v, not %s of it", one.name, err, one.of, one.id)
		}
	}

	for name, errorOf := range keeping {
		for _, of := range []error{
			sidecar.ErrStorageStoreUnreachable, sidecar.ErrEvsHolderOffline, sidecar.ErrSidecarActNoAuthority, sidecar.ErrThreadVaultUnavailable,
			sidecar.ErrProgramVaultUnavailable, sidecar.ErrHarnessConfigNoVault, sidecar.ErrRecordVaultNotReady, sidecar.ErrRecordVaultKeyWaiting,
			fmt.Errorf("%w: %w", sidecar.ErrAgentsUnavailable, sidecar.ErrEvsNoConfig),
		} {
			if err := errorOf(fmt.Errorf("list: %w", of)); !errors.Is(err, of) && !errors.Is(of, err) {
				t.Errorf("%s makes %v of %v", name, err, of)
			}
		}
		for _, message := range []string{"your storage is moving", sidecar.ErrThreadVaultUnavailable.Error(), sidecar.ErrEvsHolderOffline.Error()} {
			refusal := &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: message, Reason: SidecarStorageSwitching}
			if err := errorOf(refusal); sidecarVaultWaiting(err) != SidecarStorageSwitching {
				t.Errorf("%s makes %v of a daemon's %q", name, err, message)
			}
		}
	}
}

// Whether a function of type of takes an error, and answers an error alone.
func testMakesAnErrorOfAnother(of *ast.FuncType) bool {
	isError := func(field *ast.Field) bool {
		name, ok := field.Type.(*ast.Ident)
		return ok && name.Name == "error"
	}
	if of.Results == nil || len(of.Results.List) != 1 || !isError(of.Results.List[0]) {
		return false
	}
	for _, field := range of.Params.List {
		if isError(field) {
			return true
		}
	}
	return false
}

// A button's answer has a code and no error. It says why too, where the call's own code says no more than that it can't be
// done now, and never where it may have been done.
func TestACodedAnswerSaysThatTheStorageIsMoving(t *testing.T) {
	ctx := withSidecarStorageFailure(t.Context(), nil, nil)
	moving := &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: "x", Reason: SidecarStorageSwitching}
	lost := fmt.Errorf("%w: %w", sidecar.ErrRecordVaultKeyWaiting, context.DeadlineExceeded)

	result := sidecarSearchResultOf(ctx, moving)
	connect.AssertEqual(t, []string{SidecarStorageSwitching, "your storage is moving"}, []string{result.Code, result.Message})
	connect.AssertEqual(t, SidecarVaultKeyWaiting, sidecarSearchResultOf(ctx, sidecar.ErrRecordVaultKeyWaiting).Code)
	connect.AssertEqual(t, SidecarSearchCodeUnavailable, sidecarSearchResultOf(ctx, lost).Code)
	connect.AssertEqual(t, SidecarSearchCodeInvalid, sidecarSearchResultOf(ctx, fmt.Errorf("%w: %w", errSidecarSearchQuery, moving)).Code)

	recovered := func(recovery *sidecar.SidecarRecovery, err error) string {
		code, codeErr := sidecar.NewRecoveryCode(rand.Reader)
		if codeErr != nil {
			t.Fatal(codeErr)
		}
		return runSidecarAppRecovery(ctx, code, func(context.Context, *sidecar.RecoveryCode) (*sidecar.SidecarRecovery, error) {
			return recovery, err
		}).Code
	}
	connect.AssertEqual(t, SidecarStorageSwitching, recovered(nil, moving))
	connect.AssertEqual(t, SidecarVaultKeyWaiting, recovered(nil, fmt.Errorf("%w: %w", sidecar.ErrSidecarActNoAuthority, sidecar.ErrRecordVaultKeyWaiting)))
	connect.AssertEqual(t, SidecarCodeRecoveryRetry, recovered(nil, lost))
	connect.AssertEqual(t, SidecarCodeRecoveryRefused, recovered(nil, fmt.Errorf("%w: %w", sidecar.ErrSidecarRecoveryRefused, moving)))
	// it was begun, so what is told is how far it came
	connect.AssertEqual(t, SidecarCodeRecoveryRetry, recovered(&sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending}, moving))

	storage := &SidecarStorage{settings: defaultSidecarStorageSettings()}
	view := &sidecarStorageView{sidecarStorageState: sidecarStorageState{Unavailable: []*sidecarStorageUnavailable{storage.unavailableOf(sidecarStoragePartStatus, moving)}}}
	connect.AssertEqual(t, SidecarStorageSwitching, sidecarVaultWaiting(view.readError(sidecarStoragePartStatus)))
}

// What a save that failed is told as, where a screen has a fixed id for each: the reason, and what it was before for any
// other failure.
func TestASaveThatFailedSaysThatTheStorageIsMoving(t *testing.T) {
	for name, problemOf := range map[string]func(err error) string{
		SidecarMemoryFailed + " memory":             sidecarMemoryFailedReason,
		SidecarAgentErrorFailed + " agent":          sidecarAgentSettingsErrorOf,
		SidecarAgentInstructionsOther + " text":     sidecarAgentInstructionsReason,
		SidecarModelErrorFailed + " model":          sidecarModelErrorOf,
		SidecarPersonalPlanErrorFailed + " account": sidecarPersonalPlanErrorOf,
	} {
		connect.AssertEqual(t, SidecarStorageSwitching, problemOf(&sidecarControlError{Reason: SidecarStorageSwitching}))
		connect.AssertEqual(t, SidecarVaultKeyWaiting, problemOf(fmt.Errorf("save: %w", sidecar.ErrRecordVaultKeyWaiting)))
		if problem := problemOf(errors.New("another")); problem != "failed" {
			t.Errorf("%s: %s", name, problem)
		}
	}
}

// A person's memory is unavailable where they have no vault, and only on its way where it isn't made yet.
func TestMemoryTellsAVaultOnItsWayFromNone(t *testing.T) {
	stateOf := func(err error) []string {
		read := sidecarRead{}
		read.fail(sidecarHarnessMemoryError(err), time.Time{})
		return []string{read.snapshot().State, read.snapshot().ErrorId}
	}
	connect.AssertEqual(t, []string{SidecarReadUnavailable, ""}, stateOf(sidecar.ErrHarnessConfigNoVault))
	connect.AssertEqual(t, []string{SidecarReadFailed, SidecarVaultNotReady}, stateOf(errors.Join(sidecar.ErrRecordVaultNotReady, sidecar.ErrHarnessConfigNoVault)))
	connect.AssertEqual(t, []string{SidecarReadFailed, SidecarVaultOtherDevice}, stateOf(errors.Join(sidecar.ErrRecordVaultOtherDevice, sidecar.ErrHarnessConfigNoVault)))
	connect.AssertEqual(t, []string{SidecarReadFailed, SidecarStorageSwitching}, stateOf(errors.Join(&sidecar.StorageSwitchingError{}, sidecar.ErrHarnessConfigNoVault)))
}
