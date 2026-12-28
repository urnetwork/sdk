//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_restore_view_source.go -- "Restore from an export" over the core in
// this process (sidecar's storage_recover_alone_run.go), whose store is the app's own.
// The core runs one check or restore at a time and keeps what it found, so a page that
// opens again shows what runs. How a page names the picked folder is the host's:
//
//	an app   by its path, or as its own folder seam takes it (Sidecar.SetStorageFolders,
//	         the Export's too). A restore goes on without its page
//	ur.io    by the name the page's holder gave the picked files, which go with the
//	         page, and a restore that reads them stops then
//
// The picked files stay where they are. They are read as the core asks, each held to
// the export's signed list again at the restore.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

type sidecarStorageRestoreCoreSource struct {
	owner    *Sidecar
	folderOf func(file string) (sidecar.StorageFolder, error)
	// lets go of the picked files, nil for a host whose files stay when the page goes
	letFilesGo func()
}

// This device's run, nil without a core here or a store of its own.
func (self *sidecarStorageRestoreCoreSource) run() (*sidecar.Sidecar, *sidecar.StorageRestoreAloneRun) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, nil
	}
	return core, core.StorageRestoreAloneRun()
}

func (self *sidecarStorageRestoreCoreSource) follow(ctx context.Context, changed func()) {
	core, run := self.run()
	if core == nil {
		return
	}
	context.AfterFunc(ctx, core.AddEventCallback(func(event sidecar.SidecarEvent) {
		switch event.Kind {
		case sidecar.SidecarEventStorage, sidecar.SidecarEventNetworkStart, sidecar.SidecarEventState, sidecar.SidecarEventWaiting:
			changed()
		}
	}))
	if run != nil {
		context.AfterFunc(ctx, run.AddCallback(changed))
	}
}

func (self *sidecarStorageRestoreCoreSource) reading(ctx context.Context) (*sidecarStorageRestoreReading, error) {
	core, run := self.run()
	switch {
	case core == nil:
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	case run == nil:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}, nil
	}
	standing, err := run.Standing(ctx)
	switch {
	case errors.Is(err, sidecar.ErrSidecarNoIdentity):
		// not set up: there is no store to restore into yet
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}, nil
	case err != nil:
		return nil, err
	}
	return sidecarStorageRestoreReadingOf(standing), nil
}

func sidecarStorageRestoreReadingOf(standing *sidecar.StorageRestoreAloneStanding) *sidecarStorageRestoreReading {
	reading := &sidecarStorageRestoreReading{
		stateId:        sidecarStorageRestoreStateOf(standing.Phase, standing.Alone),
		actId:          string(standing.Run.Act),
		doneByteCount:  standing.Run.Progress.DoneByteCount,
		totalByteCount: standing.Run.Progress.TotalByteCount,
		export:         sidecarStorageRestoreExportOf(standing.Run.Export),
		err:            standing.Run.Err,
		errActId:       string(standing.Run.ErrAct),
	}
	if reading.stateId == SidecarStorageRestoreWaiting {
		reading.admitsAt, reading.lapsesAt = *standing.Alone.AdmitsAt, *standing.Alone.LapsesAt
	}
	if standing.Unfinished != nil {
		reading.stoppedExportAt, reading.stoppedByteCount = standing.Unfinished.ExportTime, standing.Unfinished.WrittenByteCount
	}
	return reading
}

func sidecarStorageRestoreStateOf(phase sidecar.StorageRestoreAlonePhase, status *sidecar.StorageAloneStatus) string {
	switch phase {
	case sidecar.StorageRestoreAloneReady:
		return SidecarStorageRestoreReady
	case sidecar.StorageRestoreAloneStopped:
		return SidecarStorageRestoreStopped
	case sidecar.StorageRestoreAloneLocked:
	default:
		return SidecarStorageRestoreNone
	}
	switch {
	case status == nil:
		return SidecarStorageRestoreNone
	case status.Admitted && status.NeedsNewCode:
		return SidecarStorageRestoreNewCode
	case status.Admitted:
		return SidecarStorageRestoreAdmitted
	case status.Lapsed:
		return SidecarStorageRestoreLapsed
	case status.AdmitsAt == nil || status.LapsesAt == nil:
		return SidecarStorageRestoreUnfiled
	}
	return SidecarStorageRestoreWaiting
}

func sidecarStorageRestoreExportOf(checked *sidecar.StorageRestoreAloneExport) *SidecarStorageRestoreExport {
	if checked == nil {
		return nil
	}
	export := &SidecarStorageRestoreExport{
		TimeMillis:     checked.Summary.Time.UnixMilli(),
		Devices:        NewSidecarStorageRestoreDeviceList(),
		MemberCount:    int64(checked.Summary.MemberCount),
		HasCode:        checked.Summary.HasCode,
		ByteCount:      checked.ByteCount,
		NeedByteCount:  checked.Room.NeedByteCount,
		FreeByteCount:  checked.Room.FreeByteCount,
		HasRoom:        checked.Room.Fits(),
		AdmitsAtMillis: checked.AdmitsAt.UnixMilli(),
		LapsesAtMillis: checked.LapsesAt.UnixMilli(),
	}
	for _, device := range checked.Summary.Devices {
		export.Devices.Add(&SidecarStorageRestoreDevice{
			SidecarId:      device.SidecarId.String(),
			AdmittedMillis: device.AdmittedTime.UnixMilli(),
			Ephemeral:      device.Ephemeral,
			Tagged:         device.Tagged,
		})
		if !device.Ephemeral && !device.Tagged {
			export.SignOutHintId = SidecarSignOutHintEnds
		}
	}
	return export
}

func (self *sidecarStorageRestoreCoreSource) check(ctx context.Context, file string) (*SidecarStorageRestoreExport, error) {
	_, run := self.run()
	if run == nil {
		return nil, errSidecarViewUnavailable
	}
	folder, err := self.folderOf(file)
	if err != nil {
		return nil, err
	}
	if err := run.Check(folder, sidecar.SidecarActConfirmed); err != nil {
		return nil, err
	}
	if err := run.Wait(ctx); err != nil {
		return nil, err
	}
	return sidecarStorageRestoreExportOf(run.State().Export), nil
}

func (self *sidecarStorageRestoreCoreSource) restore(ctx context.Context, code *sidecar.RecoveryCode) error {
	_, run := self.run()
	if run == nil {
		code.Erase()
		return errSidecarViewUnavailable
	}
	if err := run.Restore(ctx, code, sidecar.SidecarActConfirmed); err != nil {
		return err
	}
	return run.Wait(ctx)
}

func (self *sidecarStorageRestoreCoreSource) await(ctx context.Context) error {
	if _, run := self.run(); run != nil {
		return run.Wait(ctx)
	}
	return nil
}

func (self *sidecarStorageRestoreCoreSource) goOn(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	core, _ := self.run()
	if core == nil {
		return errSidecarViewUnavailable
	}
	// this device has no presence key yet, so the log asks for none
	_, err := core.StorageRestoreAloneGoOn(ctx, code, sidecar.SidecarActConfirmed, nil)
	return err
}

func (self *sidecarStorageRestoreCoreSource) otherHolder(ctx context.Context) (SidecarStorageOtherHolder, error) {
	return self.owner.storageOtherHolder(ctx)
}

func (self *sidecarStorageRestoreCoreSource) holderLost(ctx context.Context, key string) error {
	return self.owner.storageHolderLost(ctx, key)
}

func (self *sidecarStorageRestoreCoreSource) giveUp(ctx context.Context) error {
	_, run := self.run()
	if run == nil {
		return errSidecarViewUnavailable
	}
	return run.GiveUp(ctx, sidecar.SidecarActConfirmed)
}

func (self *sidecarStorageRestoreCoreSource) cancel() {
	if _, run := self.run(); run != nil {
		run.Cancel()
	}
}

func (self *sidecarStorageRestoreCoreSource) leave(closed bool, holds bool) (kept bool) {
	if self.letFilesGo == nil && !closed {
		return true
	}
	if _, run := self.run(); run != nil && holds {
		if self.letFilesGo == nil {
			run.LetGo()
		} else {
			run.End()
		}
	}
	if self.letFilesGo != nil {
		self.letFilesGo()
	}
	return false
}

func (self *sidecarStorageRestoreCoreSource) errorId(err error) string {
	return sidecarStorageRestoreErrorOf(err)
}

// The id of err, the core's own (sidecar's StorageRestoreAloneReasonOf). A run that somebody cancelled is no error.
func sidecarStorageRestoreErrorOf(err error) string {
	if errors.Is(err, context.Canceled) {
		return SidecarStorageRestoreErrorNone
	}
	return sidecar.StorageRestoreAloneReasonOf(err)
}

// What the app host says of reading: SidecarWaitingRestore while there is nothing to do but wait,
// SidecarWaitingRestoreWords while the person has something to do, "" for a restore that hasn't begun or is over.
func sidecarStorageRestoreWaitOf(reading *sidecarStorageRestoreReading) string {
	switch {
	case reading.actId == SidecarStorageRestoreActRestore, reading.stateId == SidecarStorageRestoreWaiting:
		return SidecarWaitingRestore
	case reading.begun():
		return SidecarWaitingRestoreWords
	}
	return ""
}
