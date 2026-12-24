//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_storage_restore_view_source_js.go -- "Restore from an export" over the core
// of ur.io's page Worker (sidecar's storage_recover_alone_act.go), whose store is the
// browser's own. The picked files stay where the browser has them: the page's holder
// opens them as a folder by the name it gave them, and they are read as the core asks,
// each held to the export's signed list again at the restore.

import (
	"context"
	"errors"
	"sync"

	"github.com/urnetwork/sidecar"
)

type sidecarStorageRestorePageSource struct {
	owner *Sidecar
	files *sidecarPageViewFiles

	stateLock sync.Mutex
	// what was checked last, nil for none, and the end of a restore that reads it
	offer *sidecar.StorageImportOffer
	stop  context.CancelFunc
}

// Opens "Restore from an export".
func (self *Sidecar) OpenStorageRestoreViewController(api *Api) *SidecarStorageRestoreViewController {
	return newSidecarStorageRestoreViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarStorageRestorePageSource{owner: self, files: self.pageFiles.ofView()},
		defaultSidecarViewSettings(),
	)
}

func (self *sidecarStorageRestorePageSource) follow(ctx context.Context, changed func()) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return
	}
	remove := core.AddEventCallback(func(event sidecar.SidecarEvent) {
		if event.Storage != nil || event.Kind == sidecar.SidecarEventNetworkStart {
			changed()
		}
	})
	context.AfterFunc(ctx, remove)
}

func (self *sidecarStorageRestorePageSource) reading(ctx context.Context) (*sidecarStorageRestoreReading, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	phase, status, err := core.StorageRestoreAloneStatus(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarStorageRestoreReadingOf(phase, status), nil
}

func sidecarStorageRestoreReadingOf(phase sidecar.StorageRestoreAlonePhase, status *sidecar.StorageAloneStatus) *sidecarStorageRestoreReading {
	switch phase {
	case sidecar.StorageRestoreAloneReady:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady}
	case sidecar.StorageRestoreAloneStopped:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped}
	case sidecar.StorageRestoreAloneLocked:
	default:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}
	}
	switch {
	case status.Admitted:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreAdmitted}
	case status.Lapsed:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreLapsed}
	case status.AdmitsAt == nil || status.LapsesAt == nil:
		return &sidecarStorageRestoreReading{stateId: SidecarStorageRestoreUnfiled}
	}
	return &sidecarStorageRestoreReading{
		stateId: SidecarStorageRestoreWaiting, admitsAt: *status.AdmitsAt, lapsesAt: *status.LapsesAt,
	}
}

func (self *sidecarStorageRestorePageSource) check(ctx context.Context, file string) (*SidecarStorageRestoreExport, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	self.letGo()
	folder, err := self.files.openFolder(file)
	if err != nil {
		return nil, err
	}
	offer, err := core.StorageImport(ctx, folder, sidecar.SidecarActConfirmed)
	if err != nil {
		return nil, err
	}
	summary := offer.AloneSummary()
	if ctx.Err() != nil || summary == nil {
		offer.Reader.Close()
		return nil, errors.Join(ctx.Err(), sidecar.ErrStorageExportInvalid)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.offer = offer
	export := sidecarStorageRestoreExportOf(summary)
	admitsAt, lapsesAt := core.StorageRestoreAloneTimes()
	export.AdmitsAtMillis, export.LapsesAtMillis = admitsAt.UnixMilli(), lapsesAt.UnixMilli()
	return export, nil
}

func sidecarStorageRestoreExportOf(summary *sidecar.StorageImportAloneSummary) *SidecarStorageRestoreExport {
	export := &SidecarStorageRestoreExport{
		TimeMillis:  summary.Time.UnixMilli(),
		Devices:     NewSidecarStorageRestoreDeviceList(),
		MemberCount: int64(summary.MemberCount),
		HasCode:     summary.HasCode,
	}
	for _, device := range summary.Devices {
		export.Devices.Add(&SidecarStorageRestoreDevice{
			SidecarId:      device.SidecarId.String(),
			AdmittedMillis: device.AdmittedTime.UnixMilli(),
			Ephemeral:      device.Ephemeral,
			Tagged:         device.Tagged,
		})
	}
	return export
}

func (self *sidecarStorageRestorePageSource) restore(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	core, _ := self.owner.viewBackends()
	if core == nil {
		return errSidecarViewUnavailable
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	self.stateLock.Lock()
	offer := self.offer
	self.stop = cancel
	self.stateLock.Unlock()
	if offer == nil {
		// the page let go of the files
		return errSidecarViewUnavailable
	}
	_, err := core.StorageRestoreAlone(ctx, offer, code, sidecar.SidecarActConfirmed)
	return err
}

func (self *sidecarStorageRestorePageSource) goOn(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	core, _ := self.owner.viewBackends()
	if core == nil {
		return errSidecarViewUnavailable
	}
	_, err := core.StorageRestoreAloneGoOn(ctx, code, sidecar.SidecarActConfirmed, nil)
	return err
}

// Drops what was checked and stops a restore that reads it.
func (self *sidecarStorageRestorePageSource) letGo() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.stop != nil {
		self.stop()
		self.stop = nil
	}
	if self.offer != nil {
		self.offer.Reader.Close()
		self.offer = nil
	}
}

func (self *sidecarStorageRestorePageSource) close() {
	self.letGo()
	self.files.close()
}

func (self *sidecarStorageRestorePageSource) errorId(err error) string {
	return sidecarStorageRestoreErrorOf(err)
}

// The id of err. Which files were damaged is not said.
func sidecarStorageRestoreErrorOf(err error) string {
	switch {
	case err == nil:
		return SidecarStorageRestoreErrorNone
	case errors.Is(err, sidecar.ErrStorageRecoverCodeUnknown), errors.Is(err, sidecar.ErrSidecarRecoveryUnbound),
		errors.Is(err, sidecar.ErrSidecarRecoveryOtherCode):
		return SidecarStorageRestoreErrorWordsOther
	case errors.Is(err, sidecar.ErrStorageRecoverCodeReplaced):
		return SidecarStorageRestoreErrorWordsReplaced
	case errors.Is(err, sidecar.ErrStorageRecoverNoCode):
		return SidecarStorageRestoreErrorNoWords
	case errors.Is(err, sidecar.ErrStorageRecoverMembers):
		return SidecarStorageRestoreErrorMembers
	case errors.Is(err, sidecar.ErrStorageRecoverIndexer):
		return SidecarStorageRestoreErrorIndexer
	case errors.Is(err, sidecar.ErrStorageRecoverKnown):
		return SidecarStorageRestoreErrorKnown
	case errors.Is(err, sidecar.ErrStorageRecoverInUse), errors.Is(err, sidecar.ErrStorageHeld), errors.Is(err, sidecar.ErrStorageRecoveryOther):
		return SidecarStorageRestoreErrorInUse
	case errors.Is(err, sidecar.ErrStorageExportInvalid):
		return SidecarStorageRestoreErrorFiles
	case errors.Is(err, sidecar.ErrStorageDiskFull):
		return SidecarStorageRestoreErrorNoRoom
	}
	return SidecarStorageRestoreErrorRetry
}
